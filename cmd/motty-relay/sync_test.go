package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"motty/internal/cloudsync"
	"motty/internal/gist"
	"motty/internal/syncrelay"
	"motty/internal/webdav"
)

func TestSyncRelay(t *testing.T) {
	dav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "user" || p != "pass" {
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(207)
		case "GET":
			w.Header().Set("ETag", `"v1"`)
			io.WriteString(w, "encrypted")
		case "PUT":
			b, _ := io.ReadAll(r.Body)
			if string(b) != "next" {
				t.Error("wrong payload")
			}
			if r.Header.Get("If-Match") != `"v1"` {
				w.WriteHeader(412)
				return
			}
			w.Header().Set("ETag", `"v2"`)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s", r.Method)
			w.WriteHeader(405)
		}
	}))
	defer dav.Close()
	relay := httptest.NewServer(syncHandler("key"))
	defer relay.Close()
	c := syncrelay.Client{URL: relay.URL + "/sync", Config: syncrelay.Config{DAV: &webdav.Config{URL: dav.URL, Path: "backup", User: "user", Password: "pass"}}}
	ctx := context.Background()
	if c.Test(ctx) == nil {
		t.Fatal("accepted missing token")
	}
	c.URL += "?token=key"
	if err := c.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	data, tag, err := c.Get(ctx)
	if err != nil || string(data) != "encrypted" || tag != `"v1"` {
		t.Fatal(tag, err)
	}
	if got, err := c.Put(ctx, []byte("next"), tag); err != nil || got != `"v2"` {
		t.Fatal(got, err)
	}
	if _, err := c.Put(ctx, []byte("next"), `"old"`); !errors.Is(err, cloudsync.ErrChanged) {
		t.Fatal(err)
	}
	c.Config = syncrelay.Config{Gist: &gist.Config{GitHubCLI: true}}
	if !errors.Is(c.Test(ctx), gist.ErrNoCLI) {
		t.Fatal("relay CLI must be unavailable")
	}
}
