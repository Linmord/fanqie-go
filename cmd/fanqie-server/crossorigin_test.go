package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCrossOriginIsolationHeaders(t *testing.T) {
	handler := withCrossOriginIsolation(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, path := range []string{"/", "/wasm/bvc2/bvc2-core.wasm", "/workers/bvc2-worker.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if got := rec.Header().Get("Cross-Origin-Opener-Policy"); got != "same-origin" {
			t.Fatalf("%s COOP = %q", path, got)
		}
		if got := rec.Header().Get("Cross-Origin-Embedder-Policy"); got != "credentialless" {
			t.Fatalf("%s COEP = %q", path, got)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
	}
}
