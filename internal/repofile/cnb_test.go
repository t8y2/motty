package repofile

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/cloudsync"
)

// The CNB provider is checked against a real git: `git http-backend` serves a
// bare repository the way a hosting service does, and git reads back what the
// client pushed.

const cnbToken = "cnb_tok"

type cnbFixture struct {
	server *httptest.Server
	bare   string
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=Seed", "GIT_AUTHOR_EMAIL=seed@example.com", "GIT_COMMITTER_NAME=Seed", "GIT_COMMITTER_EMAIL=seed@example.com")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

// newCNB serves the repository alice/backups.
func newCNB(t *testing.T) *cnbFixture {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed; the CNB provider is exercised against it")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "alice", "backups.git")
	runGit(t, root, "init", "--bare", "--initial-branch=main", bare)
	runGit(t, bare, "config", "http.receivepack", "true")
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"},
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); !ok || user != "cnb" || password != cnbToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="cnb"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// CNB's repository address has no .git suffix.
		r.URL.Path = strings.Replace(r.URL.Path, "/alice/backups/", "/alice/backups.git/", 1)
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return &cnbFixture{server: server, bare: bare}
}

func (f *cnbFixture) client(t *testing.T) *Client {
	t.Helper()
	client, err := New(Config{Provider: CNB, Server: f.server.URL, Token: cnbToken, Repository: "alice/backups"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCNBRoundTrip(t *testing.T) {
	f := newCNB(t)
	client := f.client(t)
	ctx := context.Background()
	if err := client.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	if _, _, err := client.Get(ctx); !errors.Is(err, cloudsync.ErrNotFound) {
		t.Fatalf("Get of an empty repository: %v", err)
	}
	if _, err := client.Put(ctx, []byte("one"), "stale"); !errors.Is(err, cloudsync.ErrChanged) {
		t.Fatalf("a file that is not there, previously seen: %v", err)
	}
	tag, err := client.Put(ctx, []byte("one"), "")
	if err != nil {
		t.Fatalf("first Put: %v", err)
	}
	data, got, err := client.Get(ctx)
	if err != nil || string(data) != "one" || got != tag {
		t.Fatalf("Get = %q, %q, %v; Put said %q", data, got, err, tag)
	}
	if _, err := client.Put(ctx, []byte("two"), ""); !errors.Is(err, cloudsync.ErrChanged) {
		t.Fatalf("a file that exists, none expected: %v", err)
	}
	second, err := client.Put(ctx, []byte("two"), tag)
	if err != nil || second == tag {
		t.Fatalf("second Put = %q, %v", second, err)
	}
	if _, err := client.Put(ctx, []byte("three"), tag); !errors.Is(err, cloudsync.ErrChanged) {
		t.Fatalf("a revision that is no longer current: %v", err)
	}
	runGit(t, f.bare, "fsck", "--strict")
	if count := strings.TrimSpace(runGit(t, f.bare, "rev-list", "--count", "main")); count != "2" {
		t.Fatalf("every upload should be a commit; history has %s", count)
	}
	if got := runGit(t, f.bare, "show", "main:"+DefaultPath); got != "two" {
		t.Fatalf("git reads %q", got)
	}
}

// A commit to some other file of the repository between the read and the push
// is not a change to the backup, so the upload goes through.
func TestCNBUnrelatedCommitIsNotAConflict(t *testing.T) {
	f := newCNB(t)
	client := f.client(t)
	ctx := context.Background()
	tag, err := client.Put(ctx, []byte("one"), "")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	runGit(t, work, "clone", f.bare, "w")
	w := filepath.Join(work, "w")
	if err := os.WriteFile(filepath.Join(w, "README"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, w, "add", "README")
	runGit(t, w, "commit", "-m", "readme")
	runGit(t, w, "push", "origin", "HEAD:main")
	if _, err := client.Put(ctx, []byte("two"), tag); err != nil {
		t.Fatalf("Put after an unrelated commit: %v", err)
	}
	if got := runGit(t, f.bare, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(got, "README") {
		t.Fatalf("the other file was lost:\n%s", got)
	}
}

func TestCNBLogin(t *testing.T) {
	f := newCNB(t)
	wrong, err := New(Config{Provider: CNB, Server: f.server.URL, Token: "nope", Repository: "alice/backups"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.Test(context.Background()); !errors.Is(err, cloudsync.ErrUnauthorized) {
		t.Fatalf("a wrong token: %v", err)
	}
	missing, err := New(Config{Provider: CNB, Server: f.server.URL, Token: cnbToken, Repository: "alice/nothing"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := missing.Test(context.Background()); err == nil || !strings.Contains(err.Error(), "alice/nothing") {
		t.Fatalf("a repository that is not there: %v", err)
	}
}

func TestCNBRepositoryNeedsAnOrganization(t *testing.T) {
	if _, err := New(Config{Provider: CNB, Token: "x", Repository: "backups"}, nil); !errors.Is(err, ErrNotRepository) {
		t.Fatalf("a bare name: %v", err)
	}
	if _, err := New(Config{Provider: CNB, Token: "x", Repository: "org/group/backups"}, nil); err != nil {
		t.Fatalf("a nested path: %v", err)
	}
}

// A version copy is a commit of its own beside the backup; the backup itself is
// untouched, and the history can be read back.
func TestCNBVersionCopies(t *testing.T) {
	f := newCNB(t)
	client := f.client(t)
	ctx := context.Background()
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	if err := client.PutVersion(ctx, when, []byte("one")); !errors.Is(err, cloudsync.ErrNotFound) {
		t.Fatalf("a version before the backup exists: %v", err)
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
	if got := runGit(t, f.bare, "show", "main:"+DefaultPath); got != "one" {
		t.Fatalf("the backup after keeping a version = %q", got)
	}
	if files := runGit(t, f.bare, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(files, wantID) {
		t.Fatalf("the version file is not in the commit:\n%s", files)
	}
	runGit(t, f.bare, "fsck", "--strict")
	if count := strings.TrimSpace(runGit(t, f.bare, "rev-list", "--count", "main")); count != "2" {
		t.Fatalf("commits = %s, want the backup and one version commit", count)
	}
}
