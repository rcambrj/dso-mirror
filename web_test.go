package main

import (
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	if res := get("/", ""); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Hantek DSO2000 live screen") {
		t.Fatalf("viewer page: status %d", res.Code)
	}
	if res := get("/frame.png", ""); res.Code != http.StatusNoContent || res.Header().Get("X-Capture-State") != "capturing" {
		t.Fatalf("before first frame: status %d, headers %v", res.Code, res.Header())
	}
	raw := make([]byte, frameSize)
	if err := v.publish(1, raw, true); err != nil {
		t.Fatal(err)
	}
	first := get("/frame.png", "")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("first frame: status %d, headers %v", first.Code, first.Header())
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
	if err := v.publish(2, raw, true); err != nil {
		t.Fatal(err)
	}
	last := get("/frame.png", etag)
	if last.Code != http.StatusOK || last.Header().Get("ETag") == etag || last.Header().Get("X-Frame-Number") != "2" {
		t.Fatalf("new frame: status %d, headers %v", last.Code, last.Header())
	}
	v.state = "complete"
	if res := get("/frame.png", last.Header().Get("ETag")); res.Code != http.StatusNotModified || res.Header().Get("X-Capture-State") != "complete" {
		t.Fatalf("final frame: status %d, headers %v", res.Code, res.Header())
	}
}
