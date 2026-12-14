package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEmbeddedNativeHelper(t *testing.T) {
	if err := validateNativeHelper(nativeHelper); err != nil {
		t.Fatal(err)
	}
}

func buildHostHelper(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("requires a C compiler")
	}
	path := filepath.Join(t.TempDir(), "frame-helper")
	if output, err := exec.Command("cc", "-O2", "-Wall", "-Wextra", "-Werror", "-o", path, "native/frame.c").CombinedOutput(); err != nil {
		t.Fatalf("compile host helper: %v\n%s", err, output)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNativeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	helper, fb := filepath.Join(dir, "helper"), filepath.Join(dir, "raw")
	if err := os.WriteFile(helper, buildHostHelper(t), 0700); err != nil {
		t.Fatal(err)
	}
	for _, screen := range []string{"solid", "graticule", "noise"} {
		t.Run(screen, func(t *testing.T) {
			raw := make([]byte, frameSize)
			rng := rand.New(rand.NewPCG(1, 2))
			for i := 0; i < width*height; i++ {
				x, y := i%width, i/width
				color := uint16(0)
				switch screen {
				case "graticule":
					if x%80 == 0 || y%48 == 0 {
						color = 0x3186
					}
					if y == 190+x%101 {
						color = 0x07ff
					}
				case "noise":
					color = uint16(rng.Uint32())
				}
				binary.LittleEndian.PutUint16(raw[2*i:], color)
			}
			if err := os.WriteFile(fb, raw, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(helper, fb, "TEST", "1", "5")
			cmd.Stdin = strings.NewReader("# TEST NEXT 1\n")
			wire, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			header, trailer := []byte("\nTEST READY 2\n\nTEST RLE 768000 B64\n"), []byte("\nTEST END\n\nTEST DONE 1\n")
			if !bytes.HasPrefix(wire, header) || !bytes.HasSuffix(wire, trailer) {
				t.Fatal("missing frame markers")
			}
			wire = bytes.TrimSuffix(bytes.TrimPrefix(wire, header), trailer)
			got := make([]byte, frameSize)
			var decoder frameDecoder
			err = decoder.decode(wire, got, nil)
			if err != nil || !bytes.Equal(got, raw) {
				t.Fatalf("round trip: %v, got %d bytes", err, len(got))
			}
			for _, line := range bytes.Split(wire, []byte("\n")) {
				if len(line) > 1024 || len(line)%4 != 0 {
					t.Fatalf("invalid base64 line length: %d", len(line))
				}
			}
			packed, err := base64.StdEncoding.DecodeString(string(wire))
			if err != nil {
				t.Fatal(err)
			}
			var baseline bytes.Buffer
			z, err := gzip.NewWriterLevel(&baseline, gzip.BestSpeed)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := z.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			t.Logf("native: %d bytes; raw Go gzip level 1: %d bytes (before base64)", len(packed), baseline.Len())
			if screen == "noise" {
				t.Run("blocked_writer", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, helper, fb, "TEST", "1", "1")
					cmd.Stdin = strings.NewReader("# TEST NEXT 1\n")
					pipe, err := cmd.StdoutPipe()
					if err != nil {
						t.Fatal(err)
					}
					defer pipe.Close()
					if err := cmd.Run(); err == nil {
						t.Fatal("helper finished writing to an undrained pipe")
					}
					if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGALRM {
						t.Fatalf("expected frame deadline, got %v", cmd.ProcessState)
					}
				})
			}
		})
	}
}

func TestRejectMalformedRuns(t *testing.T) {
	oversize := bytes.Repeat([]byte{0xff, 0xff, 0, 0}, 6)
	for _, runs := range [][]byte{{1}, {0, 0, 1, 1}, {1, 0, 1, 1}, oversize} {
		if err := decodeRuns(runs, make([]byte, frameSize)); err == nil {
			t.Errorf("accepted malformed runs %x", runs)
		}
	}
}
