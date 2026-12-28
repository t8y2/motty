package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/cloudsync"
	"motty/internal/gist"
	"motty/internal/repofile"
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

func TestSyncRelayExplainsWebDAVFailures(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "sealed backup")
	}))
	defer destination.Close()
	relay := httptest.NewServer(syncHandler(""))
	defer relay.Close()
	for _, tc := range []struct {
		name     string
		propfind func(http.ResponseWriter)
		want     []string
		notWant  []string
	}{
		{
			name:     "no WebDAV version behind a redirect",
			propfind: func(w http.ResponseWriter) { w.WriteHeader(http.StatusMethodNotAllowed) },
			want:     []string{"native proxy", "AList or OpenList"},
			notWant:  []string{"remote operation failed"},
		},
		{
			name:     "file properties request fails",
			propfind: func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
			want:     []string{"webdav: HTTP 503"},
			notWant:  []string{"Service Unavailable", "remote operation failed"},
		},
		{
			name: "invalid file properties",
			propfind: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusMultiStatus)
				io.WriteString(w, "<not-xml")
			},
			want:    []string{"invalid file properties"},
			notWant: []string{"not-xml", "remote operation failed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PROPFIND" {
					tc.propfind(w)
					return
				}
				http.Redirect(w, r, destination.URL, http.StatusFound)
			}))
			defer source.Close()
			c := syncrelay.Client{URL: relay.URL, Config: syncrelay.Config{DAV: &webdav.Config{URL: source.URL, Path: "motty/backup.mottybak", User: "user", Password: "pass"}}}
			_, _, err := c.Get(context.Background())
			if err == nil {
				t.Fatal("the failure was accepted")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err, want)
				}
			}
			for _, notWant := range tc.notWant {
				if strings.Contains(err.Error(), notWant) {
					t.Errorf("error = %q, must not contain %q", err, notWant)
				}
			}
		})
	}
}

func TestSyncRelayExplainsConnectionFailures(t *testing.T) {
	relay := httptest.NewServer(syncHandler(""))
	defer relay.Close()
	ctx := context.Background()
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := closed.URL
	closed.Close()
	c := syncrelay.Client{URL: relay.URL, Config: syncrelay.Config{DAV: &webdav.Config{URL: address + "/dav?access_token=private-token", Path: "backup", User: "user", Password: "pass"}}}
	err := c.Test(ctx)
	if err == nil {
		t.Fatal("connection to a closed port succeeded")
	}
	for _, want := range []string{"connection refused", "Web version", "localhost is Motty itself"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("connection error = %q, want %q", err, want)
		}
	}
	for _, notWant := range []string{"private-token", "access_token", "remote operation failed"} {
		if strings.Contains(err.Error(), notWant) {
			t.Errorf("connection error = %q, must not contain %q", err, notWant)
		}
	}

	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
	}))
	defer untrusted.Close()
	c.Config = syncrelay.Config{DAV: &webdav.Config{URL: untrusted.URL, Path: "backup", User: "user", Password: "pass"}}
	err = c.Test(ctx)
	if err == nil {
		t.Fatal("the untrusted certificate was accepted")
	}
	if !strings.Contains(err.Error(), "cannot verify the TLS certificate") || strings.Contains(err.Error(), "remote operation failed") {
		t.Fatalf("TLS error = %v", err)
	}
}

func TestSyncRelayKeepsReadBranch(t *testing.T) {
	for _, tc := range []struct{ name, method string }{
		{"same blob on both branches", http.MethodPut},
		{"missing on both branches", http.MethodPost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var changed, written atomic.Bool
			repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/repos/alice/backups":
					branch := "release/stable"
					if changed.Load() {
						branch = "other"
					}
					json.NewEncoder(w).Encode(map[string]string{"default_branch": branch})
				case "/api/v1/repos/alice/backups/contents/backup":
					if r.Method == http.MethodGet {
						if got := r.URL.Query().Get("ref"); got != "release/stable" {
							t.Errorf("read branch %q", got)
						}
						if tc.method == http.MethodPost {
							w.WriteHeader(404)
							return
						}
						io.WriteString(w, `{"sha":"same","content":"b2xk"}`)
						return
					}
					var body struct{ Branch, SHA string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if r.Method != tc.method || body.Branch != "release/stable" || !changed.Load() {
						t.Errorf("unexpected write: %s %+v", r.Method, body)
					}
					written.Store(true)
					io.WriteString(w, `{"content":{"sha":"new"}}`)
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer repo.Close()
			relay := httptest.NewServer(syncHandler(""))
			defer relay.Close()
			c := syncrelay.Client{URL: relay.URL, Config: syncrelay.Config{Repo: &repofile.Config{Server: repo.URL, Repository: "alice/backups", Path: "backup", Token: "test"}}}
			ctx := context.Background()
			_, tag, err := c.Get(ctx)
			if tc.method == http.MethodPost {
				if !errors.Is(err, cloudsync.ErrNotFound) || tag != "" {
					t.Fatal(tag, err)
				}
			} else if err != nil || tag != "same" {
				t.Fatal(tag, err)
			}
			changed.Store(true)
			if got, err := c.Put(ctx, []byte("new"), tag); err != nil || got != "new" || !written.Load() {
				t.Fatal(got, err)
			}
		})
	}
}

func TestSyncRelayVersions(t *testing.T) {
	var versionPath string
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "user" || password != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			if r.Header.Get("Depth") != "1" {
				w.WriteHeader(http.StatusMultiStatus)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			if versionPath != "" {
				io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/`+versionPath+`</d:href></d:response></d:multistatus>`)
			}
		case http.MethodPut:
			if strings.Contains(r.URL.Path, ".2026") {
				versionPath = strings.TrimPrefix(r.URL.Path, "/dav/")
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			io.WriteString(w, "one")
		}
	}))
	defer storage.Close()
	relay := httptest.NewServer(syncHandler(""))
	defer relay.Close()
	c := syncrelay.Client{URL: relay.URL, Config: syncrelay.Config{DAV: &webdav.Config{URL: storage.URL + "/dav", Path: "backup.mottybak", User: "user", Password: "pass"}}}
	ctx := context.Background()
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	if err := c.PutVersion(ctx, when, []byte("one")); err != nil {
		t.Fatal(err)
	}
	versions, err := c.Versions(ctx)
	if err != nil || len(versions) != 1 || !versions[0].When.Equal(when) {
		t.Fatalf("Versions = %+v, %v", versions, err)
	}
	data, err := c.GetVersion(ctx, versions[0].ID)
	if err != nil || string(data) != "one" {
		t.Fatalf("GetVersion = %q, %v", data, err)
	}
	if err := c.PruneVersions(ctx, 10); err != nil {
		t.Fatalf("PruneVersions: %v", err)
	}
}
