package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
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
	helper := buildHostHelper(t)
	t.Run("frame_limit", func(t *testing.T) { testScopeCommand(t, 4, 0, 4, false, helper, "") })
	t.Run("time_limit", func(t *testing.T) { testScopeCommand(t, 0, 1, 2, false, helper, "") })
	t.Run("receiver_timeout", func(t *testing.T) { testScopeCommand(t, 0, 0, 3, true, helper, "") })
	t.Run("octal_upload", func(t *testing.T) { testScopeCommand(t, 2, 0, 2, false, helper, helperOctal) })
}

func testScopeCommand(t *testing.T, limit, seconds, wantFrames int, stopRequesting bool, helper []byte, decoder helperDecoder) {
	apps := []string{"sh", "gzip", "mktemp", "sleep"}
	for _, app := range apps {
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
	raw := make([]byte, frameSize)
	// BGR byte order on the wire becomes a yellow pixel on the panel.
	binary.LittleEndian.PutUint16(raw[:2], 0x07ff)
	fb := write("scope's fake framebuffer", raw)
	snapshot := func(n int) []byte {
		data := bytes.Clone(raw)
		data[len(data)-1] = byte((n - 1) % 2)
		return data
	}
	tag := "DSO-TEST"
	cmd := scopeCommand(tag, limit, seconds, 1, fb, dir)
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
	if decoder == "" {
		decoder, err = probeHelperDecoder(ctx, shellInput{in}, source, reader, tag)
		if err != nil {
			t.Fatal(err)
		}
	}
	script, err := embedNativeHelper(helper, scopeScript, decoder)
	if err != nil {
		t.Fatal(err)
	}
	chunks := scriptChunks("DSO-XXXXXXXXXXXXXXXX", script)
	t.Logf("streamer upload: %d acknowledged writes", len(chunks))
	for _, chunk := range chunks {
		if strings.ContainsAny(chunk.command, "\r\n") || len(chunk.command)+1 > 960 {
			t.Fatal("scope command lines must fit the BusyBox line editor")
		}
	}
	if err := uploadScopeScript(ctx, shellInput{in}, source, reader, tag, script); err != nil {
		t.Fatal(err)
	}
	// Restore the read context after the upload deadline ends.
	source.ctx = ctx
	if err := writeConsole(shellInput{in}, cmd); err != nil {
		t.Fatal(err)
	}
	var transcript bytes.Buffer
	wire := io.TeeReader(io.MultiReader(strings.NewReader(cmd+"\r\n"), reader), &transcript)
	requests := 0
	timing := &frameTiming{}
	snapshotPath := filepath.Join(dir, "snapshot.png")
	n, err := receive(wire, tag, limit, func() {}, func(n int) error {
		requests++
		if (stopRequesting || seconds > 0) && n == 2*wantFrames {
			// Simulate a vanished receiver without closing the console's stdin.
			return nil
		}
		if n > 1 && n%2 == 1 {
			// Even requests see the previous image. Change a single pixel
			// on odd requests, including a return to the original image.
			if err := os.WriteFile(fb, snapshot((n+1)/2), 0600); err != nil {
				return err
			}
		}
		return requestFrame(ctx, shellInput{in}, tag, n)
	}, func(n int, data []byte) error {
		if !bytes.Equal(data, snapshot(n)) {
			return fmt.Errorf("frame payload differs from framebuffer")
		}
		if n == 2 {
			return savePNG(snapshotPath, data, true)
		}
		return nil
	}, timing)
	if stopRequesting {
		if err == nil || !strings.Contains(err.Error(), "receiver did not request the next frame") {
			t.Fatalf("expected receiver timeout, got %v", err)
		}
	} else if err != nil {
		t.Fatalf("capture: %v", err)
	}
	wantRequests := 2*wantFrames - 1
	if limit == 0 {
		wantRequests++
	}
	if n != wantFrames || requests != wantRequests {
		t.Fatalf("received %d frames after %d requests: %v", n, requests, err)
	}
	if timing.count != n || timing.unchanged != n-1 {
		t.Fatalf("timed %d frames and skipped %d duplicates, want %d and %d", timing.count, timing.unchanged, n, n-1)
	}
	if got := strings.Count(transcript.String(), "\n"+tag+" RLE "); got != wantFrames {
		t.Fatalf("received %d full-frame markers, want %d", got, wantFrames)
	}
	if err := writeConsole(shellInput{in}, `printf '%s\n' back-in-shell`); err != nil {
		t.Fatal(err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "back-in-shell\n" {
		t.Fatalf("shell did not resume: %q, %v", line, err)
	}
	f, err := os.Open(snapshotPath)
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

func TestReceiveOverlapsOutputAndStopsOnFailure(t *testing.T) {
	var runs []byte
	for left := frameSize / 2; left > 0; {
		n := min(left, 65535)
		runs = binary.LittleEndian.AppendUint32(runs, uint32(n))
		left -= n
	}
	packed, err := gzipUpload(runs)
	if err != nil {
		t.Fatal(err)
	}
	frame := "TEST RLE 768000 B64\n" + base64.StdEncoding.EncodeToString(packed) + "\nTEST END\n"
	wire := "TEST READY 2\n" + frame + frame + "TEST DONE 2\n"
	requested := make(chan struct{})
	outputErr := errors.New("test output failure")
	requests := 0
	n, err := receive(strings.NewReader(wire), "TEST", 0, func() {}, func(seq int) error {
		requests++
		if seq == 2 {
			close(requested)
		}
		return nil
	}, func(seq int, _ []byte) error {
		if seq != 1 {
			return fmt.Errorf("published frame %d after the output failure", seq)
		}
		select {
		case <-requested:
			return outputErr
		case <-time.After(time.Second):
			return errors.New("next request did not overlap output")
		}
	}, nil)
	if n != 0 || requests != 2 || !errors.Is(err, outputErr) || !strings.Contains(err.Error(), "output frame 1") {
		t.Fatalf("saved %d frames after %d requests: %v", n, requests, err)
	}
}

func TestRejectTruncatedFrame(t *testing.T) {
	wire := "TEST READY 2\nTEST RLE 768000 B64\nAAAA\nTEST END\nTEST DONE 1\n"
	n, err := receive(strings.NewReader(wire), "TEST", 1, func() {}, func(int) error { return nil }, func(int, []byte) error {
		t.Fatal("truncated frame reached the PNG writer")
		return nil
	}, nil)
	if n != 0 || err == nil || !strings.Contains(err.Error(), "invalid gzip payload") {
		t.Fatalf("received %d frames: %v", n, err)
	}
}

func TestPackedStreamerRejectsCorruptArchive(t *testing.T) {
	if _, err := exec.LookPath("gzip"); err != nil {
		t.Skip("gzip is needed for the shell integration test")
	}
	zipped, err := gzipUpload([]byte("printf 'should not execute\\n'\n"))
	if err != nil {
		t.Fatal(err)
	}
	zipped[len(zipped)-8] ^= 1 // corrupt the gzip CRC, leaving the script intact
	script, err := packedStreamer(zipped, helperOctal)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", script, "dso-mirror", "DSO-TEST").CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("DSO-TEST ERROR cannot unpack streamer\n")) || bytes.Contains(out, []byte("should not execute")) {
		t.Fatalf("corrupt upload: %q, %v", out, err)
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
	err := uploadScopeScript(context.Background(), &written, source, bufio.NewReader(source), "DSO-TEST", scopeScript)
	if err == nil || !strings.Contains(err.Error(), "acknowledge streamer chunk 1") {
		t.Fatalf("expected an acknowledgement error, got %v", err)
	}
	if got := strings.Count(written.String(), "\r"); got != 1 {
		t.Fatalf("sent %d chunks without an acknowledgement, want 1", got)
	}
}
