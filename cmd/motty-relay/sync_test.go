package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"motty/internal/cloudsync"
	"motty/internal/gist"
	"motty/internal/s3"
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
	if err := c.Test(ctx); !errors.Is(err, cloudsync.ErrUnauthorized) {
		t.Fatalf("missing token: %v", err)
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

func TestSyncRelayErrors(t *testing.T) {
	ctx := context.Background()
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer expired.Close()
	c := syncrelay.Client{URL: expired.URL}
	if err := c.Test(ctx); !errors.Is(err, cloudsync.ErrUnauthorized) {
		t.Fatalf("expired session: %v", err)
	}
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusNotFound)
		case "MKCOL":
			w.WriteHeader(http.StatusConflict)
		case "GET":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>private-secret</Message></Error>")
		default:
			t.Errorf("unexpected %s", r.Method)
			w.WriteHeader(405)
		}
	}))
	defer storage.Close()
	relay := httptest.NewServer(syncHandler(""))
	defer relay.Close()
	c.URL = relay.URL
	c.Config = syncrelay.Config{DAV: &webdav.Config{URL: storage.URL, Path: "private-folder/backup", User: "user", Password: "pass"}}
	if err := c.Prepare(ctx); err == nil || !strings.Contains(err.Error(), "Create it on the server first") || strings.Contains(err.Error(), "private-folder") {
		t.Fatalf("folder: %v", err)
	}
	c.Config = syncrelay.Config{S3: &s3.Config{Endpoint: storage.URL, Key: "backup", Bucket: "bucket", PathStyle: true, AccessKey: "example", Secret: "private-secret"}}
	if err := c.Test(ctx); !errors.Is(err, cloudsync.ErrUnauthorized) || !strings.Contains(err.Error(), "403 AccessDenied") || strings.Contains(err.Error(), "private-secret") {
		t.Fatalf("S3: %v", err)
	}
}
