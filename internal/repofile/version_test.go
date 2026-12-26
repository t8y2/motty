package repofile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/cloudsync"
)

// repoSnapshot is one commit that held the backup.
type repoSnapshot struct {
	id   string
	data []byte
	when time.Time
}

// fakeVersionRepo is the file API and the commit history of each provider: the
// backup is one file, and every update adds a commit.
type fakeVersionRepo struct {
	mu        sync.Mutex
	provider  Provider
	files     map[string][]byte
	snapshots []repoSnapshot
}

func (fake *fakeVersionRepo) add(path string, data []byte) string {
	id := fmt.Sprintf("%040x", len(fake.snapshots)+1)
	fake.files[path] = data
	fake.snapshots = append(fake.snapshots, repoSnapshot{id: id, data: data, when: time.Date(2026, 12, 25, 14, 46, len(fake.snapshots), 0, time.UTC)})
	return id
}

func (fake *fakeVersionRepo) atRef(path, ref string) ([]byte, string, bool) {
	if len(fake.snapshots) == 0 {
		return nil, "", false
	}
	if ref == "" || ref == "main" {
		last := fake.snapshots[len(fake.snapshots)-1]
		return last.data, last.id, true
	}
	for _, snapshot := range fake.snapshots {
		if snapshot.id == ref {
			return snapshot.data, snapshot.id, true
		}
	}
	return nil, "", false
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
		history := func() []map[string]any {
			entries := make([]map[string]any, 0, len(fake.snapshots))
			for index := len(fake.snapshots) - 1; index >= 0; index-- {
				snapshot := fake.snapshots[index]
				if provider == GitLab {
					entries = append(entries, map[string]any{"id": snapshot.id, "committed_date": snapshot.when.Format(time.RFC3339)})
				} else {
					entries = append(entries, map[string]any{"sha": snapshot.id, "commit": map[string]any{"committer": map[string]any{"date": snapshot.when.Format(time.RFC3339)}}})
				}
			}
			return entries
		}
		if provider == GitLab {
			switch {
			case escaped == project && r.Method == http.MethodGet:
				write(200, map[string]any{"default_branch": "main"})
			case strings.HasPrefix(escaped, project+"/repository/commits"):
				write(200, history())
			case strings.HasPrefix(escaped, project+"/repository/files/"):
				filePath := decodeGitLabPath(strings.TrimPrefix(escaped, project+"/repository/files/"))
				data, id, exists := fake.atRef(filePath, r.URL.Query().Get("ref"))
				switch r.Method {
				case http.MethodGet:
					if !exists {
						write(404, map[string]string{"message": "404 File Not Found"})
						return
					}
					write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(data), "size": len(data), "last_commit_id": id})
				case http.MethodPost, http.MethodPut:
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
					if r.Method == http.MethodPost && exists {
						write(400, map[string]string{"message": "A file with this name already exists"})
						return
					}
					decoded, _ := base64.StdEncoding.DecodeString(body.Content)
					fake.add(filePath, decoded)
					write(200, map[string]any{"file_path": filePath})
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
		case escaped == project+"/commits" && r.Method == http.MethodGet:
			write(200, history())
		case strings.HasPrefix(escaped, contents+"/"):
			filePath := strings.TrimPrefix(escaped, contents+"/")
			data, id, exists := fake.atRef(filePath, r.URL.Query().Get("ref"))
			switch r.Method {
			case http.MethodGet:
				if !exists {
					write(404, map[string]string{"message": "404 File Not Found"})
					return
				}
				write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(data), "size": len(data), "sha": id, "type": "file"})
			case http.MethodPost, http.MethodPut:
				var body struct {
					Content string `json:"content"`
					Branch  string `json:"branch"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				if body.Branch != "main" {
					write(400, map[string]string{"message": "branch is missing"})
					return
				}
				if r.Method == http.MethodPost && exists {
					write(422, map[string]string{"message": "repository file already exists"})
					return
				}
				decoded, _ := base64.StdEncoding.DecodeString(body.Content)
				newID := fake.add(filePath, decoded)
				write(201, map[string]any{"content": map[string]any{"sha": newID}})
			}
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

// Repository versions come from the commits that touched the backup, not from
// extra files in the current tree.
func TestVersionsComeFromTheRepositoryHistory(t *testing.T) {
	for _, provider := range []Provider{Gitea, GitLab} {
		t.Run(provider.String(), func(t *testing.T) {
			server, fake := newFakeVersionRepo(t, provider)
			client, err := New(Config{Provider: provider, Server: server.URL, Token: "tok_token", Repository: "alice/backups", AllowInsecureHTTP: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if versions, err := client.Versions(ctx); err != nil || len(versions) != 0 {
				t.Fatalf("before the backup exists: %v, %v", versions, err)
			}
			if _, err := client.Put(ctx, []byte("one"), ""); err != nil {
				t.Fatal(err)
			}
			_, first, err := client.Get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if versions, err := client.Versions(ctx); err != nil || len(versions) != 0 {
				t.Fatalf("a single backup already has versions: %v, %v", versions, err)
			}
			if err := client.PutVersion(ctx, time.Now(), []byte("ignored")); err != nil {
				t.Fatalf("PutVersion: %v", err)
			}
			if len(fake.snapshots) != 1 {
				t.Fatalf("PutVersion added a commit: %d snapshots", len(fake.snapshots))
			}
			second, err := client.Put(ctx, []byte("two"), first)
			if err != nil || second == first && provider == Gitea {
				t.Fatalf("the upload after a version: %q, %v", second, err)
			}
			versions, err := client.Versions(ctx)
			if err != nil || len(versions) != 1 {
				t.Fatalf("Versions = %+v, %v", versions, err)
			}
			want := fake.snapshots[0]
			if versions[0].ID != want.id || !versions[0].When.Equal(want.when) {
				t.Fatalf("version = %+v, want id %q at %v", versions[0], want.id, want.when)
			}
			data, err := client.GetVersion(ctx, want.id)
			if err != nil || string(data) != "one" {
				t.Fatalf("GetVersion = %q, %v", data, err)
			}
			if _, err := client.GetVersion(ctx, DefaultPath); !errors.Is(err, cloudsync.ErrNotFound) {
				t.Fatalf("the current backup read as a version: %v", err)
			}
			if _, _, err := client.Get(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}
