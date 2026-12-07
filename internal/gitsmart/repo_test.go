package gitsmart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests talk to a real git: `git http-backend` serves a bare repository
// over HTTP exactly as a hosting service's git endpoint does, and git itself
// checks what was pushed (fsck, the log, the modes), so a pack or tree this
// package gets wrong is caught by the other side of the protocol.

const (
	fixtureUser  = "cnb"
	fixtureToken = "tok_fixture"
)

type fixture struct {
	t    *testing.T
	repo *Repo
	dir  string // the bare repository
}

func git(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=Seed", "GIT_AUTHOR_EMAIL=seed@example.com", "GIT_COMMITTER_NAME=Seed", "GIT_COMMITTER_EMAIL=seed@example.com")
	if stdin != nil {
		command.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed; the smart HTTP protocol is exercised against it")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "backups.git")
	git(t, root, nil, "init", "--bare", "--initial-branch=main", bare)
	git(t, bare, nil, "config", "http.receivepack", "true")
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"},
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); !ok || user != fixtureUser || password != fixtureToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	address, _ := url.Parse(server.URL + "/backups.git")
	return &fixture{t: t, dir: bare, repo: &Repo{URL: address, User: fixtureUser, Token: fixtureToken, HTTP: server.Client(), Agent: "motty-test"}}
}

// seed commits files to the repository's main branch with git itself.
func (f *fixture) seed(files map[string]string, executable ...string) {
	f.t.Helper()
	work := f.t.TempDir()
	git(f.t, work, nil, "init", "--initial-branch=main")
	for name, content := range files {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	git(f.t, work, nil, "add", "-A")
	for _, name := range executable {
		git(f.t, work, nil, "update-index", "--chmod=+x", name)
	}
	git(f.t, work, nil, "commit", "-m", "seed")
	git(f.t, work, nil, "push", f.dir, "main")
}

// put reads the branch and adds a commit that puts data at path, the way a
// caller of this package does.
func (f *fixture) put(path string, data []byte) error {
	f.t.Helper()
	ctx := context.Background()
	advert, err := f.repo.Advertise(ctx, ReceivePack)
	if err != nil {
		return err
	}
	head, exists := advert.Ref("refs/heads/main")
	objects := &Objects{}
	old := ZeroID
	if exists {
		old = head
		if objects, err = f.repo.Fetch(ctx, head); err != nil {
			return err
		}
	} else {
		head = ""
	}
	replacement, err := objects.Replace(head, path, data)
	if err != nil {
		return err
	}
	commit := NewCommit(replacement.Tree, head, "Motty", "motty@localhost", "Motty encrypted backup", time.Now())
	return f.repo.Push(ctx, advert, "refs/heads/main", old, commit.ID(), append(replacement.Objects, commit))
}

func TestPushThenReadBack(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	empty, err := f.repo.Advertise(ctx, UploadPack)
	if err != nil {
		t.Fatal(err)
	}
	if !empty.Empty() {
		t.Fatal("a new repository should have no refs")
	}
	first := bytes.Repeat([]byte("first backup\x00\xff"), 1000)
	if err := f.put("motty/backup.mottybak", first); err != nil {
		t.Fatal(err)
	}
	second := []byte("second backup")
	if err := f.put("motty/backup.mottybak", second); err != nil {
		t.Fatal(err)
	}
	git(t, f.dir, nil, "fsck", "--strict")
	if got := strings.Fields(git(t, f.dir, nil, "rev-list", "--count", "main")); got[0] != "2" {
		t.Fatalf("each upload should be a commit, the history has %s", got[0])
	}
	if got := git(t, f.dir, nil, "show", "main:motty/backup.mottybak"); got != string(second) {
		t.Fatalf("git reads %q back", got)
	}

	advert, err := f.repo.Advertise(ctx, UploadPack)
	if err != nil {
		t.Fatal(err)
	}
	if branch, ok := advert.DefaultBranch(); !ok || branch != "main" {
		t.Fatalf("default branch = %q, %v", branch, ok)
	}
	head, _ := advert.Ref("refs/heads/main")
	objects, err := f.repo.Fetch(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	id, data, found, err := objects.Lookup(head, "motty/backup.mottybak")
	if err != nil || !found || !bytes.Equal(data, second) {
		t.Fatalf("Lookup = %q, %v, %v", data, found, err)
	}
	if want := strings.TrimSpace(git(t, f.dir, nil, "rev-parse", "main:motty/backup.mottybak")); id != want {
		t.Fatalf("blob id %s, git says %s", id, want)
	}
	if _, _, found, err := objects.Lookup(head, "motty/other"); err != nil || found {
		t.Fatalf("a file that is not there: found=%v err=%v", found, err)
	}
	if _, _, _, err := objects.Lookup(head, "motty"); !errors.Is(err, ErrIsDirectory) {
		t.Fatalf("a folder is not the file: %v", err)
	}
	if _, _, _, err := objects.Lookup(head, "motty/backup.mottybak/inside"); !errors.Is(err, ErrNotFile) {
		t.Fatalf("a file is not a folder: %v", err)
	}
}

// Everything else in the repository survives an upload: other files and
// folders, and the executable bit that a tree keeps only in its mode.
func TestPushKeepsTheRestOfTheRepository(t *testing.T) {
	f := newFixture(t)
	f.seed(map[string]string{
		"README.md":              "hello\n",
		"bin/run.sh":             "#!/bin/sh\n",
		"motty/notes.txt":        "notes\n",
		"motty/backup.mottybak":  "old",
		"docs/a/b/c.txt":         "deep\n",
		"a file with spaces.txt": "x\n",
	}, "bin/run.sh")
	before := git(t, f.dir, nil, "ls-tree", "-r", "main")
	if err := f.put("motty/backup.mottybak", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := f.put("elsewhere/deeper/backup", []byte("another")); err != nil {
		t.Fatal(err)
	}
	git(t, f.dir, nil, "fsck", "--strict")
	after := git(t, f.dir, nil, "ls-tree", "-r", "main")
	for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
		if strings.HasSuffix(line, "motty/backup.mottybak") {
			continue
		}
		if !strings.Contains(after, line) {
			t.Errorf("%q is gone or changed in\n%s", line, after)
		}
	}
	if !strings.Contains(after, "100755 blob") || !strings.Contains(after, "bin/run.sh") {
		t.Errorf("the executable bit was lost:\n%s", after)
	}
	if got := git(t, f.dir, nil, "show", "main:elsewhere/deeper/backup"); got != "another" {
		t.Errorf("new path holds %q", got)
	}
}

func TestPushRefusedWhenTheBranchMoved(t *testing.T) {
	f := newFixture(t)
	f.seed(map[string]string{"a": "1"})
	ctx := context.Background()
	advert, err := f.repo.Advertise(ctx, ReceivePack)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := advert.Ref("refs/heads/main")
	objects, err := f.repo.Fetch(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	// Someone else commits after this computer read the branch.
	other := t.TempDir()
	git(t, other, nil, "clone", f.dir, "work")
	work := filepath.Join(other, "work")
	if err := os.WriteFile(filepath.Join(work, "c"), []byte("3"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, nil, "add", "c")
	git(t, work, nil, "commit", "-m", "elsewhere")
	git(t, work, nil, "push", "origin", "HEAD:main")

	replacement, err := objects.Replace(head, "motty/backup.mottybak", []byte("late"))
	if err != nil {
		t.Fatal(err)
	}
	commit := NewCommit(replacement.Tree, head, "Motty", "motty@localhost", "late", time.Now())
	err = f.repo.Push(ctx, advert, "refs/heads/main", head, commit.ID(), append(replacement.Objects, commit))
	var rejected *RejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("a push over a moved branch should be refused, got %v", err)
	}
	if got := git(t, f.dir, nil, "ls-tree", "-r", "--name-only", "main"); strings.Contains(got, "motty") {
		t.Fatalf("the refused push landed:\n%s", got)
	}
}

func TestLoginIsChecked(t *testing.T) {
	f := newFixture(t)
	f.repo.Token = "wrong"
	if _, err := f.repo.Advertise(context.Background(), ReceivePack); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("a wrong token: %v", err)
	}
	f.repo.Token = fixtureToken
	address := *f.repo.URL
	address.Path = "/nowhere.git"
	missing := *f.repo
	missing.URL = &address
	if _, err := missing.Advertise(context.Background(), UploadPack); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a repository that is not there: %v", err)
	}
}

// A pack written by git itself, deltas and all, reads back to the same objects,
// whether its deltas name their base by offset or by id.
func TestReadPackFromGit(t *testing.T) {
	f := newFixture(t)
	var text strings.Builder
	for line := range 4000 {
		fmt.Fprintf(&text, "line %d of a file that is mostly the same\n", line)
	}
	files := map[string]string{"one.txt": text.String(), "dir/two.txt": text.String() + "tail\n", "three.txt": "short\n"}
	f.seed(files)
	for _, flags := range [][]string{{"--delta-base-offset"}, {}} {
		args := append([]string{"pack-objects", "--stdout", "--revs", "--window=50", "--depth=50"}, flags...)
		pack := []byte(git(t, f.dir, []byte("main\n"), args...))
		objects, err := ReadPack(pack)
		if err != nil {
			t.Fatalf("%v: %v", flags, err)
		}
		listed := strings.Fields(git(t, f.dir, nil, "rev-list", "--objects", "main"))
		for _, id := range listed {
			if len(id) != 40 {
				continue // a path
			}
			object, ok := objects[id]
			if !ok {
				t.Fatalf("%v: object %s is missing from the pack", flags, id)
			}
			if object.ID() != id {
				t.Fatalf("%v: object %s hashes to %s", flags, id, object.ID())
			}
		}
	}
	// And the same through a fetch.
	ctx := context.Background()
	advert, err := f.repo.Advertise(ctx, UploadPack)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := advert.Ref("refs/heads/main")
	objects, err := f.repo.Fetch(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if _, got, found, err := objects.Lookup(head, name); err != nil || !found || string(got) != want {
			t.Errorf("%s: found=%v err=%v, %d bytes", name, found, err, len(got))
		}
	}
}

func TestReadPackRejectsDamage(t *testing.T) {
	pack := WritePack([]Object{{Kind: Blob, Data: []byte("hello")}})
	if _, err := ReadPack(pack); err != nil {
		t.Fatal(err)
	}
	damaged := bytes.Clone(pack)
	damaged[14] ^= 0xff
	if _, err := ReadPack(damaged); err == nil {
		t.Error("a pack that does not match its checksum should not be read")
	}
	if _, err := ReadPack(pack[:len(pack)-3]); err == nil {
		t.Error("a truncated pack should not be read")
	}
}

func TestTreeSortsDirectoriesAsGitDoes(t *testing.T) {
	blob := Object{Kind: Blob, Data: []byte("x")}.ID()
	// The directory "a" is compared as "a/", which sorts after "a.b" and "a-b".
	data := FormatTree([]Entry{{Directory, "a", blob}, {File, "a.b", blob}, {File, "a-b", blob}})
	entries, err := ParseTree(data)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	if got := strings.Join(names, ","); got != "a-b,a.b,a" {
		t.Fatalf("order %s", got)
	}
}
