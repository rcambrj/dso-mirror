package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"
)

func BenchmarkViewerPhases(b *testing.B) {
	// An RGB565 graticule with a repeating trace, independent of hardware.
	raw := make([]byte, frameSize)
	for x := range width {
		for y := range height {
			var pixel uint16
			if x%80 == 0 || y%48 == 0 {
				pixel = 0x3186
			}
			if y == 190+x%101 {
				pixel = 0x07ff
			}
			binary.LittleEndian.PutUint16(raw[(y*width+x)*2:], pixel)
		}
	}
	var runs []byte
	for i := 0; i < len(raw); {
		color := binary.LittleEndian.Uint16(raw[i:])
		n := 1
		for n < 65535 && i+2*n < len(raw) && binary.LittleEndian.Uint16(raw[i+2*n:]) == color {
			n++
		}
		runs = binary.LittleEndian.AppendUint16(runs, uint16(n))
		runs = binary.LittleEndian.AppendUint16(runs, color)
		i += 2 * n
	}
	packed, err := gzipUpload(runs)
	if err != nil {
		b.Fatal(err)
	}
	payload := base64.StdEncoding.AppendEncode(nil, packed)
	b.Run("receive", func(b *testing.B) {
		var armor, inflate time.Duration
		for b.Loop() {
			var sample frameTiming
			if _, err := decodePayload(payload, &sample); err != nil {
				b.Fatal(err)
			}
			armor += sample.armor
			inflate += sample.inflate
		}
		b.ReportMetric(float64(armor.Nanoseconds())/float64(b.N), "ns/base64")
		b.ReportMetric(float64(inflate.Nanoseconds())/float64(b.N), "ns/inflate")
	})
	b.Run("publish_changed", func(b *testing.B) {
		var v viewer
		other := bytes.Clone(raw)
		other[0] ^= 0xff
		frame, next := raw, other
		for b.Loop() {
			if err := v.publish(1, frame, true); err != nil {
				b.Fatal(err)
			}
			frame, next = next, frame
		}
	})
	b.Run("publish_unchanged", func(b *testing.B) {
		var v viewer
		if err := v.publish(1, raw, true); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			if err := v.publish(2, raw, true); err != nil {
				b.Fatal(err)
			}
		}
	})
}
