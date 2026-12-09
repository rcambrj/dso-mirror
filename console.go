package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

func prepareConsole(ctx context.Context, w io.Writer, source *serialReader, reader *bufio.Reader, user string) error {
	wait := func(afterLogin bool) (string, error) {
		deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		source.ctx = deadline
		return consolePrompt(reader, afterLogin)
	}
	if err := writeConsole(w, ""); err != nil {
		return err
	}
	prompt, err := wait(false)
	if err != nil {
		return fmt.Errorf("wait for scope console prompt: %w", err)
	}
	if prompt == "login" && user != "" {
		if err := writeConsole(w, user); err != nil {
			return err
		}
		prompt, err = wait(true)
		if err != nil {
			return fmt.Errorf("wait for scope shell after login: %w", err)
		}
	}
	switch prompt {
	case "login":
		return errors.New("scope is at its login prompt and automatic login is disabled")
	case "password":
		return errors.New("scope requested a password; log in with a serial terminal and rerun from an idle shell")
	case "continuation":
		return errors.New("scope shell is waiting for the rest of an unfinished command; return it to its main prompt or reboot the scope and retry")
	}
	return nil
}

// Getty and shell prompts typically don't end in a newline.
func consolePrompt(r *bufio.Reader, afterLogin bool) (string, error) {
	line := make([]byte, 0, 512)
	for {
		b, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		if b == '\r' || b == '\n' || len(line) == cap(line) {
			line = line[:0]
		}
		if b == '\r' || b == '\n' {
			continue
		}
		line = append(line, b)
		switch {
		case !afterLogin && bytes.HasSuffix(line, []byte("login:")):
			return "login", nil
		case bytes.HasSuffix(line, []byte("Password:")) || bytes.HasSuffix(line, []byte("password:")):
			return "password", nil
		case bytes.HasSuffix(line, []byte("# ")) || bytes.HasSuffix(line, []byte("$ ")):
			return "shell", nil
		case bytes.Equal(line, []byte("> ")):
			return "continuation", nil
		}
	}
}

func probeHelperDecoder(ctx context.Context, w io.Writer, source *serialReader, reader *bufio.Reader, tag string) (helperDecoder, error) {
	deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	source.ctx = deadline
	// Round-trip a known payload rather than assuming any particular applet
	// syntax is supported by this BusyBox build.
	marker := tag + " HELPER "
	cmd := `if dso_probe=$(printf '%s\n' T0s= | base64 -d 2>/dev/null) && [ "$dso_probe" = OK ]; then dso_decoder=B64; ` +
		`elif dso_probe=$(printf '%s\n' 'begin-base64 600 payload' T0s= '====' | uudecode -o - 2>/dev/null) && [ "$dso_probe" = OK ]; then dso_decoder=UU; else dso_decoder=OCTAL; fi; ` +
		`printf '\n%s%s\n' ` + shellQuote(marker) + ` "$dso_decoder"; unset dso_probe dso_decoder`
	if err := writeConsole(w, cmd); err != nil {
		return "", err
	}
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return "", err
		}
		value, ok := strings.CutPrefix(strings.TrimRight(string(line), "\r\n"), marker)
		if ok {
			return helperDecoder(value), nil
		}
	}
}

func scriptChunks(tag, script string) []struct{ command, ack string } {
	// Send complete shell commands so loss between lines can't strand the shell
	// in a heredoc. Pack each acknowledged write by its quoted wire length,
	// leaving room below BusyBox's 1024-byte line limit (including the CR).
	const lineLimit = 960
	escaped := strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(script)
	var chunks []struct{ command, ack string }
	for len(escaped) > 0 {
		assignment := "dso_script="
		if len(chunks) != 0 {
			assignment += `"$dso_script"`
		}
		ack := fmt.Sprintf("%s UPLOAD %d", tag, len(chunks)+1)
		suffix := `; printf '\n%s\n' ` + shellQuote(ack)
		budget := lineLimit - len(assignment) - len(suffix) - 3 // two quotes and CR
		size := 0
		for size < len(escaped) {
			cost := 1
			if escaped[size] == '\'' {
				cost = 4 // shellQuote replaces ' with '\''
			}
			if cost > budget {
				break
			}
			budget -= cost
			size++
		}
		command := assignment + shellQuote(escaped[:size]) + suffix
		chunks = append(chunks, struct{ command, ack string }{command, ack})
		escaped = escaped[size:]
	}
	return chunks
}

func uploadScopeScript(ctx context.Context, w io.Writer, source *serialReader, reader *bufio.Reader, tag, script string) error {
	chunks := scriptChunks(tag, script)
	deadline, cancel := context.WithTimeout(ctx, max(5*time.Second, time.Duration(len(chunks))*time.Second))
	defer cancel()
	source.ctx = deadline
	for i, chunk := range chunks {
		if err := writeConsole(w, chunk.command); err != nil {
			return fmt.Errorf("send streamer chunk %d: %w", i+1, err)
		}
		for {
			line, err := reader.ReadSlice('\n')
			if err != nil {
				return fmt.Errorf("wait for scope to acknowledge streamer chunk %d: %w", i+1, err)
			}
			if strings.TrimRight(string(line), "\r\n") == chunk.ack {
				break
			}
		}
	}
	return nil
}
