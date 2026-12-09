package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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
			packed, err := exec.Command(helper, fb).Output()
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodePayload(base64.StdEncoding.AppendEncode(nil, packed), nil)
			if err != nil || !bytes.Equal(got, raw) {
				t.Fatalf("round trip: %v, got %d bytes", err, len(got))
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
		})
	}
}

func TestRejectMalformedRuns(t *testing.T) {
	oversize := bytes.Repeat([]byte{0xff, 0xff, 0, 0}, 6)
	for _, runs := range [][]byte{{1}, {0, 0, 1, 1}, {1, 0, 1, 1}, oversize} {
		if _, err := decodeRuns(runs); err == nil {
			t.Errorf("accepted malformed runs %x", runs)
		}
	}
}
