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

type viewer struct {
	mu    sync.RWMutex
	image []byte
	raw   []byte // immutable framebuffer, available for duplicate detection
	etag  string
	seq   int
	state string
}

func (v *viewer) publish(seq int, raw []byte, swap bool) error {
	v.mu.Lock()
	if bytes.Equal(v.raw, raw) {
		v.seq = seq
		v.mu.Unlock()
		return nil
	}
	v.mu.Unlock()
	var image bytes.Buffer
	if err := writePNG(&image, raw, swap); err != nil {
		return err
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(image.Bytes()))
	v.mu.Lock()
	v.image, v.raw, v.etag, v.seq = image.Bytes(), bytes.Clone(raw), etag, seq
	v.mu.Unlock()
	return nil
}

func (v *viewer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(viewerHTML))
	})
	mux.HandleFunc("GET /frame.png", func(w http.ResponseWriter, r *http.Request) {
		v.mu.RLock()
		image, etag, seq, state := v.image, v.etag, v.seq, v.state
		v.mu.RUnlock()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Capture-State", state)
		if image == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Frame-Number", strconv.Itoa(seq))
		http.ServeContent(w, r, "frame.png", time.Time{}, bytes.NewReader(image))
	})
	return mux
}

func serveViewer(ctx context.Context, address string, swap bool, capture func(context.Context, func(int, []byte) error) error) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen for web viewer: %w", err)
	}
	defer listener.Close()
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
	captureErr := capture(ctx, func(seq int, raw []byte) error { return v.publish(seq, raw, swap) })
	v.mu.Lock()
	haveFrame := v.image != nil
	v.state = "complete"
	if captureErr != nil {
		v.state = "failed"
	}
	v.mu.Unlock()
	if haveFrame && ctx.Err() == nil {
		if captureErr != nil {
			fmt.Fprintf(os.Stderr, "Capture stopped: %v\n", captureErr)
		}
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
