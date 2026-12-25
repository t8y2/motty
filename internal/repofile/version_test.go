package repofile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/cloudsync"
)

// fakeVersionRepo is the file API a version test needs: one branch, a folder of
// files, listing and creation. It is separate from fakeGit so the round-trip
// tests can keep their one-file fixture unchanged.
type fakeVersionRepo struct {
	mu       sync.Mutex
	provider Provider
	files    map[string][]byte
	commits  int
}

func newFakeVersionRepo(t *testing.T, provider Provider) (*httptest.Server, *fakeVersionRepo) {
	t.Helper()
	fake := &fakeVersionRepo{provider: provider, files: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		want := "token tok_token"
		project := "/api/v1/repos/alice/backups"
		if provider == GitLab {
			want, project = "Bearer tok_token", "/api/v4/projects/alice%2Fbackups"
		}
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		write := func(status int, body any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(body)
		}
		escaped := r.URL.EscapedPath()
		if provider == GitLab {
			switch {
			case escaped == project && r.Method == http.MethodGet:
				write(200, map[string]any{"default_branch": "main"})
			case strings.HasPrefix(escaped, project+"/repository/tree"):
				page := r.URL.Query().Get("page")
				if page != "" && page != "1" {
					write(200, []any{})
					return
				}
				folder := r.URL.Query().Get("path")
				var entries []map[string]any
				for name, data := range fake.files {
					if path.Dir(name) == folder || folder == "" && !strings.Contains(name, "/") {
						entries = append(entries, map[string]any{"name": path.Base(name), "path": name, "type": "blob", "size": len(data)})
					}
				}
				write(200, entries)
			case strings.HasPrefix(escaped, project+"/repository/files/"):
				filePath := decodeGitLabPath(strings.TrimPrefix(escaped, project+"/repository/files/"))
				data, exists := fake.files[filePath]
				switch r.Method {
				case http.MethodGet:
					if !exists {
						write(404, map[string]string{"message": "404 File Not Found"})
						return
					}
					write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(data), "size": len(data), "last_commit_id": fmt.Sprintf("commit%d", fake.commits)})
				case http.MethodPost:
					var body struct {
						Content  string `json:"content"`
						Branch   string `json:"branch"`
						Encoding string `json:"encoding"`
					}
					json.NewDecoder(r.Body).Decode(&body)
					if body.Branch != "main" || body.Encoding != "base64" {
						write(400, map[string]string{"message": "encoding or branch is missing"})
						return
					}
					if exists {
						write(400, map[string]string{"message": "A file with this name already exists"})
						return
					}
					fake.files[filePath], _ = base64.StdEncoding.DecodeString(body.Content)
					fake.commits++
					write(201, map[string]any{"file_path": filePath})
				}
			default:
				write(404, map[string]string{"message": "Not Found"})
			}
			return
		}
		contents := "/api/v1/repos/alice/backups/contents"
		switch {
		case escaped == project && r.Method == http.MethodGet:
			write(200, map[string]any{"default_branch": "main"})
		case escaped == contents+"/motty" && r.Method == http.MethodGet:
			var entries []map[string]any
			for name, data := range fake.files {
				if path.Dir(name) == "motty" {
					entries = append(entries, map[string]any{"name": path.Base(name), "path": name, "type": "file", "size": len(data)})
				}
			}
			write(200, entries)
		case strings.HasPrefix(escaped, contents+"/") && r.Method == http.MethodGet:
			filePath := strings.TrimPrefix(escaped, contents+"/")
			data, exists := fake.files[filePath]
			if !exists {
				write(404, map[string]string{"message": "404 File Not Found"})
				return
			}
			write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(data), "size": len(data), "sha": fmt.Sprintf("sha%d", fake.commits), "type": "file"})
		case strings.HasPrefix(escaped, contents+"/") && r.Method == http.MethodPost:
			filePath := strings.TrimPrefix(escaped, contents+"/")
			var body struct {
				Content string `json:"content"`
				Branch  string `json:"branch"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Branch != "main" {
				write(400, map[string]string{"message": "branch is missing"})
				return
			}
			if _, exists := fake.files[filePath]; exists {
				write(422, map[string]string{"message": "repository file already exists"})
				return
			}
			fake.files[filePath], _ = base64.StdEncoding.DecodeString(body.Content)
			fake.commits++
			write(201, map[string]any{"content": map[string]any{"sha": fmt.Sprintf("sha%d", fake.commits)}})
		default:
			write(404, map[string]string{"message": "Not Found"})
		}
	}))
	t.Cleanup(server.Close)
	return server, fake
}

func decodeGitLabPath(encoded string) string {
	replacer := strings.NewReplacer("%2F", "/", "%2f", "/")
	return replacer.Replace(encoded)
}

func TestVersionCopiesLiveBesideTheRepositoryFile(t *testing.T) {
	for _, provider := range []Provider{Gitea, GitLab} {
		t.Run(provider.String(), func(t *testing.T) {
			server, fake := newFakeVersionRepo(t, provider)
			client, err := New(Config{Provider: provider, Server: server.URL, Token: "tok_token", Repository: "alice/backups", AllowInsecureHTTP: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
			if versions, err := client.Versions(ctx); err != nil || len(versions) != 0 {
				t.Fatalf("before the backup exists: %v, %v", versions, err)
			}
			if _, err := client.Put(ctx, []byte("one"), ""); err != nil {
				t.Fatal(err)
			}
			if err := client.PutVersion(ctx, when, []byte("one")); err != nil {
				t.Fatal(err)
			}
			if err := client.PutVersion(ctx, when, []byte("one")); err != nil {
				t.Fatalf("storing the same copy again: %v", err)
			}
			fake.files["motty/other.20261225-144605-deadbeef1234.mottybak"] = []byte("x")
			fake.files["motty/notes.txt"] = []byte("x")
			versions, err := client.Versions(ctx)
			if err != nil || len(versions) != 1 {
				t.Fatalf("Versions = %+v, %v", versions, err)
			}
			wantID := cloudsync.VersionPath(DefaultPath, when, []byte("one"))
			if versions[0].ID != wantID || !versions[0].When.Equal(when) {
				t.Fatalf("version = %+v, want id %q", versions[0], wantID)
			}
			data, err := client.GetVersion(ctx, wantID)
			if err != nil || string(data) != "one" {
				t.Fatalf("GetVersion = %q, %v", data, err)
			}
			if _, err := client.GetVersion(ctx, DefaultPath); !errors.Is(err, cloudsync.ErrNotFound) {
				t.Fatalf("the current backup read as a version: %v", err)
			}
			if _, _, err := client.Get(ctx); err != nil {
				t.Fatal(err)
			}
			if fake.commits != 2 {
				t.Fatalf("commits = %d, want the backup and one version write", fake.commits)
			}
		})
	}
}
