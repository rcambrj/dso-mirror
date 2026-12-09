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

func scriptChunks(tag string) []struct{ command, ack string } {
	// Send complete shell commands so loss between lines can't strand the shell
	// in a heredoc. Keep writes short and wait for each acknowledgement.
	escaped := strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(scopeScript)
	var chunks []struct{ command, ack string }
	for len(escaped) > 0 {
		size := min(640, len(escaped))
		assignment := "dso_script="
		if len(chunks) != 0 {
			assignment += `"$dso_script"`
		}
		ack := fmt.Sprintf("%s UPLOAD %d", tag, len(chunks)+1)
		command := assignment + shellQuote(escaped[:size]) + `; printf '\n%s\n' ` + shellQuote(ack)
		chunks = append(chunks, struct{ command, ack string }{command, ack})
		escaped = escaped[size:]
	}
	return chunks
}

func uploadScopeScript(ctx context.Context, w io.Writer, source *serialReader, reader *bufio.Reader, tag string) error {
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	source.ctx = deadline
	for i, chunk := range scriptChunks(tag) {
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
