package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	width     = 800
	height    = 480
	frameSize = width * height * 2
	maxRuns   = width * height * 4
)

func receive(r io.Reader, tag string, limit int, onReady func(), request func(int) error, save func(int, []byte) error, timing *frameTiming) (int, error) {
	s := bufio.NewScanner(r)
	// BusyBox and GNU base64 wrap at 76 columns. Also allow an unwrapped
	// payload, but cap the scanner and the total size of each frame.
	// Allow for gzip overhead on incompressible frames, but bound wire input
	// independently of the uncompressed size check.
	const rleLimit = maxRuns*9/8 + 64
	encSize := base64.StdEncoding.EncodedLen(rleLimit)
	s.Buffer(make([]byte, 4096), encSize+4096)
	prefix := tag + " "
	var payload []byte
	var uu, uuStarted, uuEnded bool
	ready, requested := false, false
	var consoleTail string
	n := 0
	var sent time.Time
	requestNext := func() error {
		if limit > 0 && n >= limit {
			return nil
		}
		if timing != nil {
			sent = time.Now()
		}
		if err := request(n + 1); err != nil {
			return fmt.Errorf("request frame %d: %w", n+1, err)
		}
		requested = true
		return nil
	}
	complete := func() error {
		var sample frameTiming
		var measured *frameTiming
		if timing != nil {
			sample.reply = time.Since(sent)
			measured = &sample
		}
		data, err := decodePayload(payload, measured)
		if err != nil {
			return fmt.Errorf("frame %d: %w", n+1, err)
		}
		var start time.Time
		if timing != nil {
			start = time.Now()
		}
		if err := save(n+1, data); err != nil {
			return fmt.Errorf("output frame %d: %w", n+1, err)
		}
		if timing != nil {
			timing.count++
			timing.reply += sample.reply
			timing.armor += sample.armor
			timing.inflate += sample.inflate
			timing.output += time.Since(start)
		}
		return nil
	}
	for s.Scan() {
		line := s.Bytes()
		if marker, ok := strings.CutPrefix(string(line), prefix); ok {
			kind, format, _ := strings.Cut(marker, " ")
			switch {
			case strings.HasPrefix(marker, "ERROR "):
				return n, fmt.Errorf("scope: %s", strings.TrimPrefix(marker, "ERROR "))
			case marker == "READY" && !ready:
				ready = true
				onReady()
				if err := requestNext(); err != nil {
					return n, err
				}
			case kind == "RLE" && (format == strconv.Itoa(frameSize)+" B64" || format == strconv.Itoa(frameSize)+" UU") && requested && payload == nil:
				requested = false
				payload = make([]byte, 0, 32*1024)
				uu, uuStarted, uuEnded = strings.HasSuffix(marker, " UU"), false, false
			case marker == "END" && payload != nil:
				if uu && !uuEnded {
					return n, fmt.Errorf("frame %d: missing uuencode trailer", n+1)
				}
				if err := complete(); err != nil {
					return n, err
				}
				n++
				payload = nil
				if err := requestNext(); err != nil {
					return n, err
				}
			case marker == "DONE "+strconv.Itoa(n) && ready && payload == nil:
				if n == 0 {
					return n, fmt.Errorf("scope reached the time limit before capturing a frame")
				}
				return n, nil
			default:
				return n, fmt.Errorf("unexpected scope marker %q", marker)
			}
			continue
		}
		if payload != nil {
			if uu {
				switch {
				case !uuStarted:
					if !bytes.HasPrefix(line, []byte("begin-base64 ")) || !bytes.HasSuffix(line, []byte(" frame")) {
						return n, fmt.Errorf("frame %d: invalid uuencode header: %.160q", n+1, line)
					}
					uuStarted = true
					continue
				case bytes.Equal(line, []byte("====")) && !uuEnded:
					uuEnded = true
					continue
				case uuEnded:
					if len(line) != 0 {
						return n, fmt.Errorf("frame %d: unexpected data after uuencode trailer", n+1)
					}
					continue
				}
			}
			if len(payload)+len(line) > encSize {
				return n, fmt.Errorf("frame %d exceeds the encoded size limit", n+1)
			}
			payload = append(payload, line...)
		} else if !ready {
			// Retain the end of the command echo and any startup diagnostics.
			if len(line) > 512 {
				line = line[len(line)-512:]
			}
			consoleTail += string(line) + "\n"
			if len(consoleTail) > 512 {
				consoleTail = consoleTail[len(consoleTail)-512:]
			}
		}
	}
	err := s.Err()
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	if !ready {
		return n, fmt.Errorf("scope streamer did not start: %w (console tail: %q)", err, strings.TrimSpace(consoleTail))
	}
	return n, fmt.Errorf("read scope stream: %w", err)
}

func decodePayload(payload []byte, timing *frameTiming) ([]byte, error) {
	var start time.Time
	if timing != nil {
		start = time.Now()
	}
	packed, err := base64.StdEncoding.Strict().AppendDecode(nil, payload)
	if timing != nil {
		timing.armor = time.Since(start)
		start = time.Now()
	}
	if err != nil {
		return nil, fmt.Errorf("invalid base64 payload: %w", err)
	}
	source := bytes.NewReader(packed)
	z, err := gzip.NewReader(source)
	if err != nil {
		return nil, fmt.Errorf("invalid gzip payload: %w", err)
	}
	defer z.Close()
	z.Multistream(false)
	runs, err := io.ReadAll(io.LimitReader(z, maxRuns+1))
	if err != nil {
		return nil, fmt.Errorf("invalid gzip payload: %w", err)
	}
	if len(runs) > maxRuns {
		return nil, fmt.Errorf("RGB565 run data exceeds the decoded size limit")
	}
	if source.Len() != 0 {
		return nil, fmt.Errorf("unexpected data after gzip member")
	}
	raw, err := decodeRuns(runs)
	if err != nil {
		return nil, err
	}
	if timing != nil {
		timing.inflate = time.Since(start)
	}
	return raw, nil
}

func decodeRuns(runs []byte) ([]byte, error) {
	if len(runs)%4 != 0 || len(runs) > maxRuns {
		return nil, fmt.Errorf("invalid RGB565 run data length %d", len(runs))
	}
	raw := make([]byte, frameSize)
	var pos int
	for i := 0; i < len(runs); i += 4 {
		count := int(binary.LittleEndian.Uint16(runs[i:]))
		end := pos + count*2
		if count == 0 || end > len(raw) {
			return nil, fmt.Errorf("invalid RGB565 run length %d at pixel %d", count, pos/2)
		}
		for ; pos < end; pos += 2 {
			raw[pos], raw[pos+1] = runs[i+2], runs[i+3]
		}
	}
	if pos != len(raw) {
		return nil, fmt.Errorf("RGB565 runs cover %d of %d pixels", pos/2, len(raw)/2)
	}
	return raw, nil
}

func savePNG(dir string, n int, raw []byte, swap bool) error {
	f, err := os.CreateTemp(dir, ".frame-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = writePNG(f, raw, swap)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, fmt.Sprintf("frame-%05d.png", n)))
}

func writePNG(w io.Writer, raw []byte, swap bool) error {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < width*height; i++ {
		p := binary.LittleEndian.Uint16(raw[i*2:])
		r, g, b := uint8(p>>11), uint8(p>>5)&63, uint8(p)&31
		if swap {
			r, b = b, r
		}
		img.Pix[i*4] = r<<3 | r>>2
		img.Pix[i*4+1] = g<<2 | g>>4
		img.Pix[i*4+2] = b<<3 | b>>2
		img.Pix[i*4+3] = 255
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return enc.Encode(w, img)
}
