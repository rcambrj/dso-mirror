package main

import (
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestViewerServesLatestFrame(t *testing.T) {
	v := &viewer{state: "capturing"}
	h := v.handler()
	get := func(path, etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	if res := get("/", ""); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "<title>Hantek DSO2000</title>") {
		t.Fatalf("viewer page: status %d", res.Code)
	}
	if res := get("/frame.png", ""); res.Code != http.StatusNoContent || res.Header().Get("X-Capture-State") != "capturing" {
		t.Fatalf("before first frame: status %d, headers %v", res.Code, res.Header())
	}
	raw := make([]byte, frameSize)
	if err := v.publish(1, raw, true, time.Now().Add(-75*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	first := get("/frame.png", "")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("first frame: status %d, headers %v", first.Code, first.Header())
	}
	if ms, err := strconv.Atoi(first.Header().Get("X-Capture-Latency-Ms")); err != nil || ms < 75 {
		t.Fatalf("capture latency: %q", first.Header().Get("X-Capture-Latency-Ms"))
	}
	img, err := png.Decode(first.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Size(); got != image.Pt(800, 480) {
		t.Fatalf("PNG dimensions: %v", got)
	}
	if res := get("/frame.png", etag); res.Code != http.StatusNotModified || res.Body.Len() != 0 {
		t.Fatalf("unchanged frame: status %d, body size %d", res.Code, res.Body.Len())
	}
	raw[0] = 31
	if err := v.publish(2, raw, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	last := get("/frame.png", etag)
	if last.Code != http.StatusOK || last.Header().Get("ETag") == etag || last.Header().Get("X-Frame-Number") != "2" {
		t.Fatalf("new frame: status %d, headers %v", last.Code, last.Header())
	}
	v.fail()
	if res := get("/frame.png", last.Header().Get("ETag")); res.Code != http.StatusNotModified || res.Header().Get("X-Capture-State") != "failed" {
		t.Fatalf("final frame: status %d, headers %v", res.Code, res.Header())
	}
}

func TestViewerLongPoll(t *testing.T) {
	t.Parallel()
	v := &viewer{state: "capturing"}
	h := v.handler()
	get := func(path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res
	}
	wait := func(path string) <-chan *httptest.ResponseRecorder {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- get(path) }()
		select {
		case res := <-done:
			t.Fatalf("%s returned before a change: %d", path, res.Code)
		case <-time.After(25 * time.Millisecond):
		}
		return done
	}
	check := func(done <-chan *httptest.ResponseRecorder, code int, seq, state string) {
		t.Helper()
		select {
		case res := <-done:
			if res.Code != code || res.Header().Get("X-Frame-Number") != seq || res.Header().Get("X-Capture-State") != state {
				t.Fatalf("status %d, headers %v", res.Code, res.Header())
			}
			if code == http.StatusNoContent && res.Body.Len() != 0 {
				t.Fatal("unexpected response body")
			}
		case <-time.After(time.Second):
			t.Fatal("change did not wake the request")
		}
	}
	first := wait("/frame.png?after=0")
	if err := v.publish(1, make([]byte, frameSize), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	check(first, http.StatusOK, "1", "capturing")
	idle := get("/frame.png?after=1")
	if idle.Code != http.StatusNoContent || idle.Header().Get("X-Frame-Number") != "1" {
		t.Fatalf("idle status %d, headers %v", idle.Code, idle.Header())
	}
	one, two := wait("/frame.png?after=1"), wait("/frame.png?after=1")
	v.fail()
	check(one, http.StatusNoContent, "1", "failed")
	check(two, http.StatusNoContent, "1", "failed")
}
