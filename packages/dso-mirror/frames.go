package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	width     = 800
	height    = 480
	frameSize = width * height * 2
	maxRuns   = width * height * 4
)

// raw is valid until the output callback returns.
type frameOutput func(seq int, raw []byte, requestedAt time.Time) error

func receive(r io.Reader, tag string, snapshot bool, onReady func(), request func(int) error, save frameOutput, timing *frameTiming) (saved int, err error) {
	s := bufio.NewScanner(r)
	// The helper wraps base64 at 1024 columns. Cap the scanner and the
	// total size of each frame.
	// Allow for gzip overhead on incompressible frames, but bound wire input
	// independently of the uncompressed size check.
	const rleLimit = maxRuns*9/8 + 64
	encSize := base64.StdEncoding.EncodedLen(rleLimit)
	s.Buffer(make([]byte, 4096), encSize+4096)
	prefix := tag + " "
	var payload []byte
	var payloadBuf []byte
	var decoder frameDecoder
	var pixels [2][]byte
	ready, requested := false, false
	var consoleTail string
	n, seq := 0, 0
	var sent time.Time
	// At most one frame is being published while the next travels over USB.
	// Reap it before starting another publish and before returning, even on a
	// stream error, so the count and timing only include completed outputs.
	result := make(chan error, 1)
	pending := false
	waitOutput := func() error {
		if !pending {
			return nil
		}
		pending = false
		if err := <-result; err != nil {
			return err
		}
		saved++
		return nil
	}
	defer func() {
		if outputErr := waitOutput(); outputErr != nil {
			err = errors.Join(err, outputErr)
		}
	}()
	requestNext := func() error {
		if snapshot && n == 1 {
			return nil
		}
		sent = time.Now()
		seq++
		if err := request(seq); err != nil {
			return fmt.Errorf("request snapshot %d: %w", seq, err)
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
		slot := n % len(pixels)
		if pixels[slot] == nil {
			pixels[slot] = make([]byte, frameSize)
		}
		// Decode into the other buffer while the previous frame is publishing.
		data := pixels[slot]
		err := decoder.decode(payload, data, measured)
		if err != nil {
			return fmt.Errorf("frame %d: %w", n+1, err)
		}
		if err := waitOutput(); err != nil {
			return err
		}
		pending = true
		go func(seq int, requestedAt time.Time) {
			var start time.Time
			if timing != nil {
				start = time.Now()
			}
			if err := save(seq, data, requestedAt); err != nil {
				result <- fmt.Errorf("output frame %d: %w", seq, err)
				return
			}
			if timing != nil {
				timing.reply += sample.reply
				timing.armor += sample.armor
				timing.inflate += sample.inflate
				timing.output += time.Since(start)
			}
			result <- nil
		}(n+1, sent)
		return nil
	}
	for s.Scan() {
		line := s.Bytes()
		if marker, ok := strings.CutPrefix(string(line), prefix); ok {
			kind, format, _ := strings.Cut(marker, " ")
			switch {
			case strings.HasPrefix(marker, "ERROR "):
				return saved, fmt.Errorf("scope: %s", strings.TrimPrefix(marker, "ERROR "))
			case marker == "READY 2" && !ready:
				ready = true
				onReady()
				if err := requestNext(); err != nil {
					return saved, err
				}
			case marker == "SAME" && requested && n > 0:
				if timing != nil {
					timing.unchanged++
				}
				if err := waitOutput(); err != nil {
					return saved, err
				}
				if err := requestNext(); err != nil {
					return saved, err
				}
			case kind == "RLE" && format == "768000 B64" && requested:
				requested = false
				if payloadBuf == nil {
					payloadBuf = make([]byte, 0, 32*1024)
				}
				payload = payloadBuf[:0]
			case marker == "END" && payload != nil:
				if err := complete(); err != nil {
					return saved, err
				}
				n++
				payloadBuf, payload = payload, nil
				if err := requestNext(); err != nil {
					return saved, err
				}
			case marker == "DONE 1" && snapshot && n == 1:
				return saved, nil
			default:
				return saved, fmt.Errorf("unexpected scope marker %q", marker)
			}
			continue
		}
		if payload != nil {
			if len(payload)+len(line) > encSize {
				return saved, fmt.Errorf("frame %d exceeds the encoded size limit", n+1)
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
	err = s.Err()
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	if !ready {
		return saved, fmt.Errorf("scope streamer did not start: %w (console tail: %q)", err, strings.TrimSpace(consoleTail))
	}
	return saved, fmt.Errorf("read scope stream: %w", err)
}

type frameDecoder struct {
	packed []byte
	source bytes.Reader
	gzip   *gzip.Reader
	runs   bytes.Buffer
}

func (d *frameDecoder) decode(payload, raw []byte, timing *frameTiming) error {
	var start time.Time
	if timing != nil {
		start = time.Now()
	}
	packed, err := base64.StdEncoding.Strict().AppendDecode(d.packed[:0], payload)
	if timing != nil {
		timing.armor = time.Since(start)
		start = time.Now()
	}
	if err != nil {
		return fmt.Errorf("invalid base64 payload: %w", err)
	}
	d.packed = packed
	d.source.Reset(packed)
	if d.gzip == nil {
		d.gzip, err = gzip.NewReader(&d.source)
	} else {
		err = d.gzip.Reset(&d.source)
	}
	if err != nil {
		return fmt.Errorf("invalid gzip payload: %w", err)
	}
	d.gzip.Multistream(false)
	d.runs.Reset()
	_, err = d.runs.ReadFrom(io.LimitReader(d.gzip, maxRuns+1))
	if err != nil {
		return fmt.Errorf("invalid gzip payload: %w", err)
	}
	if d.runs.Len() > maxRuns {
		return fmt.Errorf("RGB565 run data exceeds the decoded size limit")
	}
	if d.source.Len() != 0 {
		return fmt.Errorf("unexpected data after gzip member")
	}
	if err := decodeRuns(d.runs.Bytes(), raw); err != nil {
		return err
	}
	if timing != nil {
		timing.inflate = time.Since(start)
	}
	return nil
}

func decodeRuns(runs, raw []byte) error {
	if len(runs)%4 != 0 || len(runs) > maxRuns {
		return fmt.Errorf("invalid RGB565 run data length %d", len(runs))
	}
	var pos int
	for i := 0; i < len(runs); i += 4 {
		count := int(binary.LittleEndian.Uint16(runs[i:]))
		end := pos + count*2
		if count == 0 || end > len(raw) {
			return fmt.Errorf("invalid RGB565 run length %d at pixel %d", count, pos/2)
		}
		if count >= 4 {
			pixel := uint64(binary.LittleEndian.Uint16(runs[i+2:]))
			quad := pixel * 0x0001000100010001
			for ; pos <= end-8; pos += 8 {
				binary.LittleEndian.PutUint64(raw[pos:], quad)
			}
		}
		for ; pos < end; pos += 2 {
			raw[pos], raw[pos+1] = runs[i+2], runs[i+3]
		}
	}
	if pos != len(raw) {
		return fmt.Errorf("RGB565 runs cover %d of %d pixels", pos/2, len(raw)/2)
	}
	return nil
}

func savePNG(path string, raw []byte, swap bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".frame-*.tmp")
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
	return os.Rename(f.Name(), path)
}

type pngScratch struct {
	img    *image.RGBA
	buffer *png.EncoderBuffer
}

func (s *pngScratch) Get() *png.EncoderBuffer  { return s.buffer }
func (s *pngScratch) Put(b *png.EncoderBuffer) { s.buffer = b }

var pngScratchPool = sync.Pool{New: func() any {
	return &pngScratch{img: image.NewRGBA(image.Rect(0, 0, width, height))}
}}

func writePNG(w io.Writer, raw []byte, swap bool) error {
	scratch := pngScratchPool.Get().(*pngScratch)
	defer pngScratchPool.Put(scratch)
	img := scratch.img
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
	enc := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: scratch}
	return enc.Encode(w, img)
}
