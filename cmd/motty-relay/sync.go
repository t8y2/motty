package main

import (
	"context"
	"encoding/json"
	"motty/internal/syncrelay"
	"net/http"
	"time"
)

func syncHandler(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, token) {
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		// A 64 MiB encrypted file expands by 4/3 in JSON, plus configuration.
		const limit = (64<<20)*4/3 + (1 << 20)
		if r.ContentLength > limit {
			http.Error(w, "backup too large", 413)
			return
		}
		var req syncrelay.Request
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&req) != nil {
			http.Error(w, "invalid sync request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(req.Run(ctx))
	}
}
