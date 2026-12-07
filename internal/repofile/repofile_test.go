package repofile

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"motty/internal/cloudsync"
)

// fakeGit is the routes of a git service's file API in memory: the project, the
// file on the branch, creation, update and raw. Gitea and GitLab answer a
// stale update and an existing file with their own status codes and words,
// which mapping to ErrChanged is what the tests are about.
type fakeGit struct {
	mu         sync.Mutex
	provider   Provider
	token      string
	data       []byte
	commits    int
	repository bool
	// beforeUpdate runs when an update has arrived and before it is checked,
	// as another computer's write landing in that window.
	beforeUpdate func()
	rawRequests  int
	sizeOnly     bool
	// refuse, when not zero, is what an update is answered with.
	refuse int
}

func (fake *fakeGit) tag() string {
	if fake.provider == GitLab {
		return fmt.Sprintf("commit%d", fake.commits)
	}
	sum := sha256.Sum256(fake.data)
	return hex.EncodeToString(sum[:])
}

func (fake *fakeGit) exists() bool { return fake.commits > 0 || fake.data != nil }

func newFakeGit(t *testing.T, provider Provider) (*httptest.Server, *fakeGit) {
	t.Helper()
	fake := &fakeGit{provider: provider, token: "tok_token", repository: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		path := r.URL.EscapedPath()
		want := "token " + fake.token
		prefix, contents, project := "/api/v1", "/repos/alice/backups/contents/motty/backup.mottybak", "/repos/alice/backups"
		if provider == GitLab {
			want, prefix, contents, project = "Bearer "+fake.token, "/api/v4",
				"/projects/alice%2Fbackups/repository/files/motty%2Fbackup.mottybak", "/projects/alice%2Fbackups"
		}
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]string{"message": "Bad credentials"})
			return
		}
		write := func(status int, body any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(body)
		}
		view := func() {
			content := base64.StdEncoding.EncodeToString(fake.data)
			if fake.sizeOnly {
				content = "" // above the service's blob limit
			}
			if provider == GitLab {
				write(200, map[string]any{"content": content, "size": len(fake.data), "last_commit_id": fake.tag()})
				return
			}
			write(200, map[string]any{"content": content, "size": len(fake.data), "sha": fake.tag(), "type": "file"})
		}
		var body struct {
			Content      string `json:"content"`
			SHA          string `json:"sha"`
			LastCommitID string `json:"last_commit_id"`
			Branch       string `json:"branch"`
			Encoding     string `json:"encoding"`
		}
		switch {
		case path == prefix+project && r.Method == http.MethodGet:
			if !fake.repository {
				write(404, map[string]string{"message": "The target couldn't be found."})
				return
			}
			write(200, map[string]any{"default_branch": "main", "path": "backups"})
		case r.Method == http.MethodGet && strings.HasPrefix(path, prefix+contents) || strings.HasPrefix(path, prefix+project+"/raw/motty/backup.mottybak"):
			if !fake.exists() {
				write(404, map[string]string{"message": "404 File Not Found"})
				return
			}
			if provider == GitLab && r.URL.Query().Get("ref") == "" {
				write(400, map[string]string{"message": "ref is missing"})
				return
			}
			if strings.Contains(path, "/raw/") {
				fake.rawRequests++
				w.Write(fake.data)
				return
			}
			view()
		case r.Method == http.MethodPost && path == prefix+contents:
			json.NewDecoder(r.Body).Decode(&body)
			if provider == GitLab && body.Encoding != "base64" || body.Branch == "" {
				write(400, map[string]string{"message": "encoding or branch is missing"})
				return
			}
			if fake.exists() {
				message, status := "repository file already exists", 422
				if provider == GitLab {
					message, status = "A file with this name already exists", 400
				}
				write(status, map[string]string{"message": message})
				return
			}
			fake.data, _ = base64.StdEncoding.DecodeString(body.Content)
			fake.commits++
			status := 201
			if provider == GitLab {
				status = 200
			}
			write(status, map[string]any{"content": map[string]any{"sha": fake.tag()}})
		case r.Method == http.MethodPut && path == prefix+contents:
			json.NewDecoder(r.Body).Decode(&body)
			if fake.refuse != 0 {
				write(fake.refuse, map[string]string{"message": "Something went wrong"})
				return
			}
			if !fake.exists() {
				write(404, map[string]string{"message": "repository file does not exist"})
				return
			}
			if fake.beforeUpdate != nil {
				fake.beforeUpdate()
			}
			if provider == GitLab && body.LastCommitID != fake.tag() {
				write(400, map[string]string{"message": "You are attempting to update a file that has changed since you started editing it"})
				return
			}
			if provider == Gitea && body.SHA != fake.tag() {
				write(422, map[string]string{"message": "sha does not match"})
				return
			}
			fake.data, _ = base64.StdEncoding.DecodeString(body.Content)
			fake.commits++
			write(200, map[string]any{"commit": map[string]any{"id": fake.tag()}, "content": map[string]any{"sha": fake.tag()}})
		default:
			write(404, map[string]string{"message": "Not Found"})
		}
	}))
	t.Cleanup(server.Close)
	return server, fake
}

func newClient(t *testing.T, server *httptest.Server, provider Provider) *Client {
	t.Helper()
	client, err := New(Config{Provider: provider, Server: server.URL, Token: "tok_token", Repository: "alice/backups", AllowInsecureHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// The whole round a sync makes against each service: look the branch up, find
// nothing, create, update what this computer saw, refuse a stale revision
// without a commit, and refuse a file that appeared since this computer saw none.
func TestRepositoryFileRoundTripOnEachService(t *testing.T) {
	for _, provider := range []Provider{Gitea, GitLab} {
		t.Run(provider.String(), func(t *testing.T) {
			server, fake := newFakeGit(t, provider)
			client := newClient(t, server, provider)
			ctx := context.Background()
			if err := client.Test(ctx); err != nil {
				t.Fatal(err)
			}
			if _, _, err := client.Get(ctx); !errors.Is(err, cloudsync.ErrNotFound) {
				t.Fatalf("an empty repository: %v", err)
			}
			if _, err := client.Put(ctx, []byte("first"), "commit-stale"); !errors.Is(err, cloudsync.ErrChanged) {
				t.Fatalf("an upload over a file that was seen and is gone: %v", err)
			}
			firstTag, err := client.Put(ctx, []byte("first"), "")
			if err != nil {
				t.Fatal(err)
			}
			data, tag, err := client.Get(ctx)
			if err != nil || string(data) != "first" {
				t.Fatalf("get %q, %v", data, err)
			}
			if provider == Gitea && tag != firstTag {
				t.Fatalf("the upload said %q, the read says %q", firstTag, tag)
			}
			commits := fake.commits
			if _, err := client.Put(ctx, []byte("second"), "another-revision"); !errors.Is(err, cloudsync.ErrChanged) || fake.commits != commits {
				t.Fatalf("a stale revision was not refused before committing: %v, commits %d", err, fake.commits)
			}
			if _, err := client.Put(ctx, []byte("over"), ""); !errors.Is(err, cloudsync.ErrChanged) {
				t.Fatalf("creating a file that exists: %v", err)
			}
			if _, err := client.Put(ctx, []byte("second"), tag); err != nil {
				t.Fatal(err)
			}
			if data, tag, err = client.Get(ctx); err != nil || string(data) != "second" || tag == firstTag {
				t.Fatalf("after the update: %q %q %v", data, tag, err)
			}
			if fake.commits != commits+1 {
				t.Fatalf("commits %d", fake.commits)
			}
		})
	}
}

// Another computer's write that lands between this one's read and its commit:
// the service refuses the commit, and that is ErrChanged too.
func TestAWriteLandingBetweenReadAndCommitIsChanged(t *testing.T) {
	for _, provider := range []Provider{Gitea, GitLab} {
		t.Run(provider.String(), func(t *testing.T) {
			server, fake := newFakeGit(t, provider)
			client := newClient(t, server, provider)
			ctx := context.Background()
			if _, err := client.Put(ctx, []byte("first"), ""); err != nil {
				t.Fatal(err)
			}
			_, tag, _ := client.Get(ctx)
			fake.beforeUpdate = func() {
				fake.data = []byte("from elsewhere")
				fake.commits++
			}
			_, err := client.Put(ctx, []byte("second"), tag)
			if !errors.Is(err, cloudsync.ErrChanged) || string(fake.data) != "from elsewhere" {
				t.Fatalf("the race: %v, the file is %q", err, fake.data)
			}
		})
	}
}

// A refused write that is not about the file's revision keeps the service's
// words, so the user hears what the service said; only a refusal of the login
// is ErrUnauthorized.
func TestOtherRefusalsKeepTheServicesWords(t *testing.T) {
	server, fake := newFakeGit(t, GitLab)
	client := newClient(t, server, GitLab)
	ctx := context.Background()
	if _, err := client.Put(ctx, []byte("first"), ""); err != nil {
		t.Fatal(err)
	}
	_, tag, _ := client.Get(ctx)
	for status, refusal := range map[int]bool{500: false, 403: true} {
		fake.refuse = status
		_, err := client.Put(ctx, []byte("second"), tag)
		if errors.Is(err, cloudsync.ErrChanged) || !strings.Contains(err.Error(), "Something went wrong") ||
			refusal != errors.Is(err, cloudsync.ErrUnauthorized) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	if string(fake.data) != "first" {
		t.Fatal("a refused write changed the file")
	}
}

func TestTheLoginAndTheRepositoryAreReported(t *testing.T) {
	server, fake := newFakeGit(t, Gitea)
	badToken, err := New(Config{Server: server.URL, Token: "tok_wrong", Repository: "alice/backups"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := badToken.Test(context.Background()); !errors.Is(err, cloudsync.ErrUnauthorized) {
		t.Fatalf("a wrong token: %v", err)
	}
	fake.repository = false
	if err := newClient(t, server, Gitea).Test(context.Background()); err == nil || !strings.Contains(err.Error(), "alice/backups") {
		t.Fatalf("a missing repository: %v", err)
	}
	if _, _, err := newClient(t, server, Gitea).Get(context.Background()); err == nil {
		t.Fatal("a read from a repository that is gone went through")
	}
}

func TestNewChecksTheTokenTheAddressAndTheRepository(t *testing.T) {
	server, _ := newFakeGit(t, Gitea)
	for name, config := range map[string]Config{
		"token":          {Server: server.URL, Repository: "alice/backups"},
		"insecure":       {Server: "http://git.example.com", Token: "x", Repository: "alice/backups"},
		"address":        {Server: "git.example.com", Token: "x", Repository: "alice/backups"},
		"address user":   {Server: "https://user:pw@git.example.com", Token: "x", Repository: "alice/backups"},
		"one segment":    {Server: server.URL, Token: "x", Repository: "backups"},
		"three segments": {Server: server.URL, Token: "x", Repository: "alice/team/backups"},
		"query":          {Server: server.URL + "/?x", Token: "x", Repository: "alice/backups"},
	} {
		if _, err := New(config, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	client, err := New(Config{Server: server.URL + "/", Token: "x", Repository: "alice/backups", AllowInsecureHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if client.config.Path != DefaultPath || client.branchName != "" {
		t.Fatalf("the defaults were not taken: %q %q", client.config.Path, client.branchName)
	}
	if _, err := New(Config{Server: server.URL, Token: "x", Repository: "7", AllowInsecureHTTP: true}, nil); err == nil {
		t.Error("Gitea took a repository without an owner")
	}
	if client, err := New(Config{Provider: GitLab, Token: "x", Repository: "alice/team/backups"}, nil); err != nil || client.base.String() != "https://gitlab.com" {
		t.Errorf("GitLab without an address is its public service: %v", err)
	}
	if client, err := New(Config{Provider: GitLab, Server: "https://gitlab.com/api/v4", Token: "x", Repository: "alice/team/backups"}, nil); err != nil {
		t.Fatal(err)
	} else if client.base.String() != "https://gitlab.com" {
		t.Errorf("the API address pasted was not reduced: %s", client.base)
	}
}

// Gitea leaves the content out of files above its blob limit; the file comes
// back whole from the raw route then.
func TestGiteaLeavesTheContentOutOfBigFiles(t *testing.T) {
	server, fake := newFakeGit(t, Gitea)
	client := newClient(t, server, Gitea)
	if _, err := client.Put(context.Background(), []byte("big backup"), ""); err != nil {
		t.Fatal(err)
	}
	fake.sizeOnly = true
	data, tag, err := client.Get(context.Background())
	if err != nil || string(data) != "big backup" || tag != fake.tag() || fake.rawRequests != 1 {
		t.Fatalf("get %q %q %v, raw requests %d", data, tag, err, fake.rawRequests)
	}
}

// The routes are as the services want them: Gitea keeps the slashes of a path
// and escapes each segment, GitLab takes the path as one segment.
func TestPathEncoding(t *testing.T) {
	if got := encodePath(Gitea, "motty/backup file.mottybak"); got != "motty/backup%20file.mottybak" {
		t.Errorf("Gitea: %q", got)
	}
	if got := encodePath(GitLab, "motty/backup.mottybak"); got != "motty%2Fbackup.mottybak" {
		t.Errorf("GitLab: %q", got)
	}
	server, _ := newFakeGit(t, GitLab)
	client := newClient(t, server, GitLab)
	if client.projectRoute() != "/projects/alice%2Fbackups" {
		t.Errorf("project route %q", client.projectRoute())
	}
	response, err := client.do(context.Background(), http.MethodGet, client.projectRoute(), nil)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("the escaped slash did not reach the service: %v %v", err, response)
	}
	io.ReadAll(response.Body)
	response.Body.Close()
}
