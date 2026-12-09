package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A pipe to sh doesn't translate carriage returns like the scope's TTY.
type shellInput struct{ io.Writer }

func (w shellInput) Write(p []byte) (int, error) {
	return io.WriteString(w.Writer, strings.ReplaceAll(string(p), "\r", "\n"))
}

func TestScopeCommandToPNG(t *testing.T) {
	t.Run("complete", func(t *testing.T) { testScopeCommand(t, false) })
	t.Run("receiver_stops", func(t *testing.T) { testScopeCommand(t, true) })
}

func testScopeCommand(t *testing.T, stopRequesting bool) {
	for _, app := range []string{"sh", "dd", "gzip", "mktemp", "mkfifo", "sleep"} {
		if _, err := exec.LookPath(app); err != nil {
			t.Skipf("%s is needed for the shell integration test; use nix develop", app)
		}
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("virtual_size", []byte("800,480\n"))
	write("stride", []byte("1600\n"))
	write("bits_per_pixel", []byte("16\n"))
	write("pan", []byte("0,0\n"))
	clock := write("uptime", []byte("122.44 0.12\n"))
	raw := make([]byte, frameSize)
	// BGR byte order on the wire becomes a yellow pixel on the panel.
	binary.LittleEndian.PutUint16(raw[:2], 0x07ff)
	fb := write("scope's fake framebuffer", raw)
	tag := "DSO-TEST"
	limit := 2
	if stopRequesting {
		limit++
	}
	cmd := scopeCommand(tag, limit, 3, 1, fb, dir, clock)
	for _, chunk := range scriptChunks(tag) {
		if strings.ContainsAny(chunk.command, "\r\n") || len(chunk.command) >= 1024 {
			t.Fatal("scope command lines must fit the BusyBox line editor")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	shell := exec.CommandContext(ctx, "sh", "-s")
	in, err := shell.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := shell.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	shell.Stderr = shell.Stdout
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = shell.Wait() }()
	source := &serialReader{port: out}
	reader := bufio.NewReader(source)
	if err := uploadScopeScript(ctx, shellInput{in}, source, reader, tag); err != nil {
		t.Fatal(err)
	}
	// Restore the read context after the upload deadline ends.
	source.ctx = ctx
	if err := writeConsole(shellInput{in}, cmd); err != nil {
		t.Fatal(err)
	}
	wire := io.MultiReader(strings.NewReader(cmd+"\r\n"), reader)
	requests := 0
	n, err := receive(wire, tag, limit, func() {}, func(n int) error {
		requests++
		if stopRequesting && requests == limit {
			// Simulate a vanished receiver without closing the console's stdin.
			return nil
		}
		return requestFrame(ctx, shellInput{in}, tag, n)
	}, func(n int, data []byte) error {
		if !bytes.Equal(data, raw) {
			return fmt.Errorf("frame payload differs from framebuffer")
		}
		return savePNG(dir, n, data, true)
	})
	if stopRequesting {
		if err == nil || !strings.Contains(err.Error(), "receiver did not request the next frame") {
			t.Fatalf("expected receiver timeout, got %v", err)
		}
	} else if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if n != 2 || requests != limit {
		t.Fatalf("received %d frames: %v", n, err)
	}
	if err := writeConsole(shellInput{in}, `printf '%s\n' back-in-shell`); err != nil {
		t.Fatal(err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "back-in-shell\n" {
		t.Fatalf("shell did not resume: %q, %v", line, err)
	}
	f, err := os.Open(filepath.Join(dir, "frame-00002.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Size(); got.X != 800 || got.Y != 480 {
		t.Fatalf("PNG dimensions: %v", got)
	}
	if got := color.RGBAModel.Convert(img.At(0, 0)); got != (color.RGBA{R: 255, G: 255, A: 255}) {
		t.Fatalf("first pixel: %v, want opaque yellow", got)
	}
}

func TestRejectTruncatedFrame(t *testing.T) {
	wire := "TEST READY\nTEST NEXT 1\nTEST FRAME 768000 B64\nAAAA\nTEST END\nTEST DONE 1\n"
	n, err := receive(strings.NewReader(wire), "TEST", 1, func() {}, func(int) error { return nil }, func(int, []byte) error {
		t.Fatal("truncated frame reached the PNG writer")
		return nil
	})
	if n != 0 || err == nil || !strings.Contains(err.Error(), "invalid gzip payload") {
		t.Fatalf("received %d frames: %v", n, err)
	}
}

func TestConsolePromptsWithoutNewline(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Welcome\r\nDSO login: ", "login"},
		{"Password: ", "password"},
		{"/ # ", "shell"},
		{"\r\n> ", "continuation"},
	} {
		got, err := consolePrompt(bufio.NewReader(strings.NewReader(tc.input)), false)
		if err != nil || got != tc.want {
			t.Errorf("consolePrompt(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
}

func TestUploadStopsWithoutAcknowledgement(t *testing.T) {
	var written strings.Builder
	// An echoed command isn't an acknowledgement, even if it mentions the marker.
	source := &serialReader{port: strings.NewReader("printf '\\n%s\\n' 'DSO-TEST UPLOAD 1'\r\n")}
	err := uploadScopeScript(context.Background(), &written, source, bufio.NewReader(source), "DSO-TEST")
	if err == nil || !strings.Contains(err.Error(), "acknowledge streamer chunk 1") {
		t.Fatalf("expected an acknowledgement error, got %v", err)
	}
	if got := strings.Count(written.String(), "\r"); got != 1 {
		t.Fatalf("sent %d chunks without an acknowledgement, want 1", got)
	}
}
