package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed viewer.html
var viewerHTML string

// Leave time to send the response within the server's write timeout.
const frameWait = 1500 * time.Millisecond

type viewer struct {
	mu      sync.Mutex
	image   []byte
	etag    string
	seq     int
	latency time.Duration
	state   string
	changed chan struct{}
}

func (v *viewer) publish(seq int, raw []byte, swap bool, requestedAt time.Time) error {
	var image bytes.Buffer
	if err := writePNG(&image, raw, swap); err != nil {
		return err
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(image.Bytes()))
	v.mu.Lock()
	v.image, v.etag, v.seq = image.Bytes(), etag, seq
	v.latency = time.Since(requestedAt)
	v.notifyLocked()
	v.mu.Unlock()
	return nil
}

func (v *viewer) notifyLocked() {
	if v.changed != nil {
		close(v.changed)
		v.changed = nil
	}
}

func (v *viewer) fail() {
	v.mu.Lock()
	v.state = "failed"
	v.notifyLocked()
	v.mu.Unlock()
}

func (v *viewer) serveFrame(w http.ResponseWriter, r *http.Request) {
	after := -1 // A plain snapshot request never waits.
	if value := r.URL.Query().Get("after"); value != "" {
		var err error
		after, err = strconv.Atoi(value)
		if err != nil || after < 0 {
			http.Error(w, "invalid frame number", http.StatusBadRequest)
			return
		}
	}
	v.mu.Lock()
	if after == v.seq && v.state == "capturing" {
		if v.changed == nil {
			v.changed = make(chan struct{})
		}
		changed := v.changed
		v.mu.Unlock()
		timer := time.NewTimer(frameWait)
		defer timer.Stop()
		select {
		case <-changed:
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
		v.mu.Lock()
	}
	image, etag, seq, state, latency := v.image, v.etag, v.seq, v.state, v.latency
	v.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Capture-State", state)
	if after >= 0 || image != nil {
		w.Header().Set("X-Frame-Number", strconv.Itoa(seq))
	}
	if image == nil || after == seq {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Capture-Latency-Ms", strconv.FormatInt(latency.Round(time.Millisecond).Milliseconds(), 10))
	http.ServeContent(w, r, "frame.png", time.Time{}, bytes.NewReader(image))
}

func (v *viewer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(viewerHTML))
	})
	mux.HandleFunc("GET /frame.png", v.serveFrame)
	return mux
}

func serveViewer(ctx context.Context, address string, swap bool, capture func(context.Context, frameOutput) error) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen for web viewer: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v := &viewer{state: "capturing"}
	server := &http.Server{
		Handler:           v.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
		cancel()
	}()
	fmt.Printf("Web viewer: http://%s/\n", listener.Addr())
	captureErr := capture(ctx, func(seq int, raw []byte, requestedAt time.Time) error {
		return v.publish(seq, raw, swap, requestedAt)
	})
	if captureErr != nil {
		v.fail()
	}
	v.mu.Lock()
	haveFrame := v.image != nil
	v.mu.Unlock()
	if captureErr != nil && haveFrame && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "Capture stopped: %v\n", captureErr)
		fmt.Println("Showing the final frame; press Ctrl+C to exit.")
		<-ctx.Done()
	}
	_ = server.Close()
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve web viewer: %w", err)
	}
	if errors.Is(captureErr, context.Canceled) {
		return nil
	}
	return captureErr
}
