package workbench

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"motty/internal/gist"
	"motty/internal/repofile"
)

// fakeBucket is one S3 bucket in memory (path-style, ETag per content, If-Match
// honoured). The signature itself is checked in package s3; here a request
// without a SigV4 Authorization header for the right access key is refused.
type fakeBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    int
}

func newFakeBucket(t *testing.T) (*httptest.Server, *fakeBucket) {
	t.Helper()
	bucket := &fakeBucket{objects: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bucket.mu.Lock()
		defer bucket.mu.Unlock()
		fail := func(status int, code string) {
			w.WriteHeader(status)
			fmt.Fprintf(w, "<Error><Code>%s</Code><Message>no</Message></Error>", code)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIATEST/") {
			fail(403, "AccessDenied")
			return
		}
		name, found := strings.CutPrefix(r.URL.Path, "/mybucket/")
		if !found {
			fail(404, "NoSuchBucket")
			return
		}
		tag := func() string { sum := md5.Sum(bucket.objects[name]); return `"` + hex.EncodeToString(sum[:]) + `"` }
		body, exists := bucket.objects[name]
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") == "*" && exists {
				fail(412, "PreconditionFailed")
				return
			}
			if match := r.Header.Get("If-Match"); match != "" && (!exists || match != tag()) {
				fail(412, "PreconditionFailed")
				return
			}
			bucket.objects[name], _ = io.ReadAll(r.Body)
			bucket.puts++
			w.Header().Set("ETag", tag())
		case http.MethodGet:
			if !exists {
				fail(404, "NoSuchKey")
				return
			}
			w.Header().Set("ETag", tag())
			w.Write(body)
		}
	}))
	t.Cleanup(server.Close)
	return server, bucket
}

func configureS3(t *testing.T, state *State, server *httptest.Server) {
	t.Helper()
	state.Click(hitSyncConfigureS3)
	if state.modal != modalForm {
		t.Fatal("the S3 form did not open")
	}
	fillForm(state, server.URL, "", "mybucket", "", "")
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool {
		return state.modal == modalForm && state.form.fields[0].label == state.messages.Tools.S3AccessKey
	})
	fillForm(state, "AKIATEST", "s3-secret-value", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the S3 settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
}

func TestSyncMergesTwoComputersThroughS3(t *testing.T) {
	server, bucket := newFakeBucket(t)
	first, _, _ := backupTestState(t)
	configureS3(t, first, server)
	if first.sync.kind != syncS3 || first.sync.s3.key != "motty/backup.mottybak" || !first.sync.s3.pathStyle {
		t.Fatalf("settings %+v", first.sync.s3)
	}
	saved, _, _ := loadState(first.options.StatePath)
	if saved.Sync == nil || saved.Sync.S3 == nil || saved.Sync.S3.Bucket != "mybucket" || saved.Sync.S3.AccessKey != "AKIATEST" {
		t.Fatalf("the bucket was not saved: %+v", saved.Sync)
	}
	rawState, _ := os.ReadFile(first.options.StatePath)
	for _, secret := range []string{"s3-secret-value", testBackupPassword} {
		if strings.Contains(string(rawState), secret) {
			t.Fatalf("%q is in the settings database", secret)
		}
	}

	first.terminalScrollback = 10000
	first.save()
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if first.sync.etag == "" {
		t.Fatal("no version tag after the sync")
	}
	for name, body := range bucket.objects {
		if strings.Contains(string(body), "prod.example.com") {
			t.Fatalf("%s is readable in the bucket", name)
		}
	}
	puts := bucket.puts
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if bucket.puts != puts {
		t.Fatal("a sync with nothing to send uploaded")
	}

	// A restart keeps the service.
	again := newTestState(t, first.options)
	if again.sync.kind != syncS3 || again.sync.s3.bucket != "mybucket" || again.sync.etag != first.sync.etag {
		t.Fatalf("after a restart: %+v", again.sync)
	}

	second, _, _ := backupTestState(t)
	configureS3(t, second, server)
	syncAndWait(t, second, hitSyncNow, second.messages.Tools.SyncDone)
	if second.terminalScrollback != 10000 || second.sync.etag == "" {
		t.Fatalf("scrollback %d, tag %q", second.terminalScrollback, second.sync.etag)
	}
}

func TestAWrongS3KeyIsReportedWithTheServicesWords(t *testing.T) {
	server, _ := newFakeBucket(t)
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureS3)
	fillForm(state, server.URL, "", "mybucket", "", "")
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool {
		return state.modal == modalForm && state.form.fields[0].label == state.messages.Tools.S3AccessKey
	})
	fillForm(state, "AKIAWRONG", "secret", testBackupPassword)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return strings.Contains(state.status, "AccessDenied") })
	if !strings.Contains(state.status, state.messages.Tools.SyncErrUnauthorized) {
		t.Fatalf("status %q", state.status)
	}
}

func TestTheS3FormsRefuseAnInsecureEndpointAndAMissingSecret(t *testing.T) {
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureS3)
	fillForm(state, "http://s3.example.com", "", "mybucket", "", "")
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.SyncErrInsecure {
		t.Fatalf("an http endpoint: %q", state.form.dialogError)
	}
	state.form.set(0, "https://s3.example.com")
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool {
		return state.modal == modalForm && state.form.fields[0].label == state.messages.Tools.S3AccessKey
	})
	fillForm(state, "AKIATEST", "", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.S3ErrFields || state.sync.configured() {
		t.Fatalf("no secret: %q, configured %v", state.form.dialogError, state.sync.configured())
	}
}

// fakeGistAPI is the gist routes of the GitHub API in memory.
type fakeGistAPI struct {
	mu      sync.Mutex
	content string
	commits int
	exists  bool
}

func newFakeGistAPI(t *testing.T) (*httptest.Server, *fakeGistAPI) {
	t.Helper()
	api := &fakeGistAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer ghp_token" {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		view := func(status int) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]any{
				"id": "feedbeef", "history": []map[string]string{{"version": fmt.Sprint("v", api.commits)}},
				"files": map[string]any{"motty-backup.mottybak.b64": map[string]any{"content": api.content}},
			})
		}
		var body struct {
			Files map[string]struct {
				Content string `json:"content"`
			} `json:"files"`
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/gists":
			w.Write([]byte("[]"))
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			json.NewDecoder(r.Body).Decode(&body)
			api.content, api.exists = body.Files["motty-backup.mottybak.b64"].Content, true
			api.commits++
			view(201)
		case r.URL.Path == "/gists/feedbeef" && api.exists && r.Method == http.MethodGet:
			view(200)
		case r.URL.Path == "/gists/feedbeef" && api.exists && r.Method == http.MethodPatch:
			json.NewDecoder(r.Body).Decode(&body)
			api.content = body.Files["motty-backup.mottybak.b64"].Content
			api.commits++
			view(200)
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"Not Found"}`))
		}
	}))
	t.Cleanup(server.Close)
	return server, api
}

func configureGist(t *testing.T, state *State, server *httptest.Server, id string) {
	t.Helper()
	state.Click(hitSyncConfigureGist)
	if state.modal != modalForm {
		t.Fatal("the Gist form did not open")
	}
	fillForm(state, "ghp_token", id, "", server.URL, testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the Gist settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
}

func TestTheFirstGistSyncCreatesTheGistAndAnotherComputerTakesItIn(t *testing.T) {
	server, api := newFakeGistAPI(t)
	first, _, _ := backupTestState(t)
	configureGist(t, first, server, "")
	first.terminalScrollback = 10000
	first.save()
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if first.sync.gist.id != "feedbeef" || !api.exists {
		t.Fatalf("the gist id was not remembered: %+v", first.sync.gist)
	}
	saved, _, _ := loadState(first.options.StatePath)
	if saved.Sync == nil || saved.Sync.Kind != savedKindGist || saved.Sync.Gist.ID != "feedbeef" {
		t.Fatalf("the gist was not saved: %+v", saved.Sync)
	}
	rawState, _ := os.ReadFile(first.options.StatePath)
	if strings.Contains(string(rawState), "ghp_token") || strings.Contains(api.content, "prod.example.com") {
		t.Fatal("a token is in the settings database, or the backup is readable in the gist")
	}
	commits := api.commits
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if api.commits != commits {
		t.Fatalf("a sync with nothing to send made a commit (%d)", api.commits-commits)
	}

	second, _, _ := backupTestState(t)
	configureGist(t, second, server, "feedbeef")
	syncAndWait(t, second, hitSyncNow, second.messages.Tools.SyncDone)
	if second.terminalScrollback != 10000 {
		t.Fatalf("scrollback %d", second.terminalScrollback)
	}
}

func TestABadGistTokenSaysSo(t *testing.T) {
	server, _ := newFakeGistAPI(t)
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureGist)
	fillForm(state, "ghp_wrong", "", "", server.URL, testBackupPassword)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return strings.Contains(state.status, "Bad credentials") })
}

func TestChoosingAnotherServiceReplacesTheFirstAndForgetsItsPassword(t *testing.T) {
	dav, _ := newFakeDAV(t)
	bucket, _ := newFakeBucket(t)
	state, _, _ := backupTestState(t)
	configureSync(t, state, dav)
	if _, found, _ := state.secrets.vault.Get(webdavPasswordSecret); !found {
		t.Fatal("the WebDAV password was not kept")
	}
	configureS3(t, state, bucket)
	if state.sync.kind != syncS3 || state.sync.url != "" || state.sync.etag != "" {
		t.Fatalf("sync %+v", state.sync)
	}
	if _, found, _ := state.secrets.vault.Get(webdavPasswordSecret); found {
		t.Fatal("the WebDAV password stayed after switching")
	}
	document, err := state.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range document.Secrets {
		if !secret.Deleted {
			t.Fatalf("a login reached the backup: %v", document.Secrets)
		}
	}
}

// fakeGiteeAPI is the Gitee snippet API as the application uses it: the token
// is a query parameter, creation answers with an array, and files are a
// JSON-encoded string.
type fakeGiteeAPI struct {
	mu      sync.Mutex
	content string
	exists  bool
}

func newFakeGiteeAPI(t *testing.T) (*httptest.Server, *fakeGiteeAPI) {
	t.Helper()
	api := &fakeGiteeAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		if r.URL.Query().Get("access_token") != "gitee_token" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		view := func(status int, asArray bool) {
			files, _ := json.Marshal(map[string]any{gist.DefaultFile: map[string]any{"content": api.content, "truncated": false}})
			object := map[string]any{"id": "gitee-123", "history": "", "updated_at": "2026-01-01T00:00:00Z", "files": string(files)}
			w.WriteHeader(status)
			if asArray {
				json.NewEncoder(w).Encode([]any{object})
				return
			}
			json.NewEncoder(w).Encode(object)
		}
		var body struct {
			Description string `json:"description"`
			Public      *bool  `json:"public"`
			Files       map[string]struct {
				Content string `json:"content"`
			} `json:"files"`
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/gists":
			w.Write([]byte("[]"))
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			json.NewDecoder(r.Body).Decode(&body)
			if body.Public == nil || *body.Public || body.Description == "" {
				w.WriteHeader(422)
				w.Write([]byte(`{"message":"Validation Failed"}`))
				return
			}
			api.content, api.exists = body.Files[gist.DefaultFile].Content, true
			view(201, true)
		case r.URL.Path == "/gists/gitee-123" && api.exists && r.Method == http.MethodGet:
			view(200, false)
		case r.URL.Path == "/gists/gitee-123" && api.exists && r.Method == http.MethodPatch:
			json.NewDecoder(r.Body).Decode(&body)
			api.content = body.Files[gist.DefaultFile].Content
			view(200, false)
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"Not Found"}`))
		}
	}))
	t.Cleanup(server.Close)
	return server, api
}

func configureGitee(t *testing.T, state *State, server *httptest.Server, id string) {
	t.Helper()
	state.Click(hitSyncConfigureGitee)
	if state.modal != modalForm {
		t.Fatal("the Gitee form did not open")
	}
	fillForm(state, "gitee_token", id, "", server.URL, testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the Gitee settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
}

func TestGiteeSyncCreatesAndRemembersTheSnippet(t *testing.T) {
	server, api := newFakeGiteeAPI(t)
	state, _, _ := backupTestState(t)
	configureGitee(t, state, server, "")
	if state.sync.kind != syncGist || state.sync.gist.provider != gist.Gitee {
		t.Fatalf("sync %+v", state.sync)
	}
	syncAndWait(t, state, hitSyncNow, state.messages.Tools.SyncDone)
	if state.sync.gist.id != "gitee-123" || !api.exists {
		t.Fatalf("the snippet id was not remembered: %+v", state.sync.gist)
	}
	saved, _, _ := loadState(state.options.StatePath)
	if saved.Sync == nil || saved.Sync.Kind != savedKindGist || saved.Sync.Gist == nil ||
		saved.Sync.Gist.Provider != savedProviderGitee || saved.Sync.Gist.ID != "gitee-123" {
		t.Fatalf("the Gitee snippet was not saved: %+v", saved.Sync)
	}
	if _, found, _ := state.secrets.vault.Get(giteeTokenSecret); !found {
		t.Fatal("the Gitee token was not kept")
	}
	if _, found, _ := state.secrets.vault.Get(gistTokenSecret); found {
		t.Fatal("a stale GitHub token stayed after switching to Gitee")
	}
}

func TestSwitchingBetweenGitHubAndGiteeForgetsTheOtherToken(t *testing.T) {
	github, _ := newFakeGistAPI(t)
	gitee, _ := newFakeGiteeAPI(t)
	state, _, _ := backupTestState(t)
	configureGist(t, state, github, "")
	configureGitee(t, state, gitee, "")
	if _, found, _ := state.secrets.vault.Get(gistTokenSecret); found {
		t.Fatal("the GitHub token stayed after switching to Gitee")
	}
	if _, found, _ := state.secrets.vault.Get(giteeTokenSecret); !found {
		t.Fatal("the Gitee token was not kept")
	}
	configureGist(t, state, github, "")
	if _, found, _ := state.secrets.vault.Get(giteeTokenSecret); found {
		t.Fatal("the Gitee token stayed after switching to GitHub")
	}
	if _, found, _ := state.secrets.vault.Get(gistTokenSecret); !found {
		t.Fatal("the GitHub token was not kept")
	}
}

// With the token field left empty, GitHub syncs through the GitHub CLI: no token
// is asked for, saved or sent from the vault, and the choice survives a restart.
func TestAnEmptyGitHubTokenSyncsThroughTheGitHubCLI(t *testing.T) {
	server, api := newFakeGistAPI(t)
	var hosts []string
	defer gist.UseGitHubCLIForTests(func(host string) (string, error) {
		hosts = append(hosts, host)
		return "ghp_token", nil
	})()
	state, options, _ := backupTestState(t)
	state.Click(hitSyncConfigureGist)
	fillForm(state, "", "", "", server.URL, testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("an empty token was refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
	if !state.sync.gist.cli {
		t.Fatal("an empty token did not select the GitHub CLI")
	}
	if _, found, _ := state.secrets.vault.Get(gistTokenSecret); found {
		t.Fatal("a token was saved although the GitHub CLI holds it")
	}
	syncAndWait(t, state, hitSyncNow, state.messages.Tools.SyncDone)
	if !api.exists || state.sync.gist.id != "feedbeef" || len(hosts) == 0 {
		t.Fatalf("nothing was uploaded through the CLI login: %+v hosts %v", state.sync.gist, hosts)
	}
	state.Close()

	restored := newTestState(t, options)
	if !restored.sync.gist.cli || restored.sync.gist.id != "feedbeef" {
		t.Fatalf("a restart lost the GitHub CLI choice: %+v", restored.sync.gist)
	}
	// Typing a token afterwards is a different login: it is kept in the vault.
	restored.activeSection, restored.settingsCategory = sectionSettings, settingsBackup
	restored.Click(hitSyncConfigureGist)
	// The fields still hold the gist and the server from before.
	fillForm(restored, "ghp_token")
	restored.Click(hitFormSubmit)
	if restored.sync.gist.cli {
		t.Fatalf("a typed token still used the GitHub CLI: %q", restored.form.dialogError)
	}
	if _, found, _ := restored.secrets.vault.Get(gistTokenSecret); !found {
		t.Fatal("the typed token was not saved")
	}
}

// A token that is saved stays in use when the field is left empty on a later
// visit; the GitHub CLI is only the answer when there is no token to keep.
func TestASavedGitHubTokenIsKeptWhenTheFieldIsLeftEmpty(t *testing.T) {
	server, _ := newFakeGistAPI(t)
	defer gist.UseGitHubCLIForTests(func(string) (string, error) { return "", gist.ErrNoCLI })()
	state, _, _ := backupTestState(t)
	configureGist(t, state, server, "")
	state.Click(hitSyncConfigureGist) // the fields still hold the gist and the server
	state.Click(hitFormSubmit)
	if state.modal != modalNone || state.sync.gist.cli {
		t.Fatalf("an empty token replaced the saved one: %q cli=%v", state.form.dialogError, state.sync.gist.cli)
	}
}

func TestAMissingGitHubCLIIsReportedInPlainWords(t *testing.T) {
	server, _ := newFakeGistAPI(t)
	defer gist.UseGitHubCLIForTests(func(string) (string, error) { return "", gist.ErrNoCLI })()
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureGist)
	fillForm(state, "", "", "", server.URL, testBackupPassword)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return strings.Contains(state.status, state.messages.Tools.GistErrNoCLI) })
}

// fakeRepository is the contents API of a Gitea repository in memory: the
// project, one file on the default branch, creation, update and the refusals a
// stale write gets.
type fakeRepository struct {
	mu      sync.Mutex
	data    []byte
	commits int
}

func (fake *fakeRepository) tag() string {
	sum := md5.Sum(fake.data)
	return hex.EncodeToString(sum[:])
}

func newFakeRepository(t *testing.T) (*httptest.Server, *fakeRepository) {
	t.Helper()
	fake := &fakeRepository{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		write := func(status int, body any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(body)
		}
		if r.Header.Get("Authorization") != "token gitea_token" {
			write(401, map[string]string{"message": "Bad credentials"})
			return
		}
		const file = "/api/v1/repos/alice/backups/contents/motty/backup.mottybak"
		var body struct {
			Content string `json:"content"`
			SHA     string `json:"sha"`
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/alice/backups":
			write(200, map[string]string{"default_branch": "main"})
		case r.Method == http.MethodGet && r.URL.Path == file:
			if fake.commits == 0 {
				write(404, map[string]string{"message": "404 File Not Found"})
				return
			}
			write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(fake.data), "sha": fake.tag(), "size": len(fake.data)})
		case r.Method == http.MethodPost && r.URL.Path == file:
			json.NewDecoder(r.Body).Decode(&body)
			if fake.commits != 0 {
				write(422, map[string]string{"message": "repository file already exists"})
				return
			}
			fake.data, _ = base64.StdEncoding.DecodeString(body.Content)
			fake.commits++
			write(201, map[string]any{"content": map[string]any{"sha": fake.tag()}})
		case r.Method == http.MethodPut && r.URL.Path == file:
			json.NewDecoder(r.Body).Decode(&body)
			if fake.commits == 0 || body.SHA != fake.tag() {
				write(422, map[string]string{"message": "sha does not match"})
				return
			}
			fake.data, _ = base64.StdEncoding.DecodeString(body.Content)
			fake.commits++
			write(200, map[string]any{"content": map[string]any{"sha": fake.tag()}})
		default:
			write(404, map[string]string{"message": "Not Found"})
		}
	}))
	t.Cleanup(server.Close)
	return server, fake
}

func configureGitea(t *testing.T, state *State, server *httptest.Server) {
	t.Helper()
	state.Click(hitSyncConfigureGitea)
	if state.modal != modalForm {
		t.Fatal("the Gitea form did not open")
	}
	fillForm(state, "gitea_token", server.URL, "alice/backups", "", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the Gitea settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
}

func TestSyncKeepsTheBackupInAGiteaRepositoryAndAnotherComputerTakesItIn(t *testing.T) {
	server, repo := newFakeRepository(t)
	first, _, _ := backupTestState(t)
	configureGitea(t, first, server)
	if first.sync.kind != syncRepofile || first.sync.repofile.repository != "alice/backups" {
		t.Fatalf("sync %+v", first.sync)
	}
	saved, _, _ := loadState(first.options.StatePath)
	if saved.Sync == nil || saved.Sync.Kind != savedKindRepofile || saved.Sync.Repofile == nil ||
		saved.Sync.Repofile.Repository != "alice/backups" || saved.Sync.Repofile.Server != server.URL {
		t.Fatalf("the repository was not saved: %+v", saved.Sync)
	}
	rawState, _ := os.ReadFile(first.options.StatePath)
	for _, secret := range []string{"gitea_token", testBackupPassword} {
		if strings.Contains(string(rawState), secret) {
			t.Fatalf("%q is in the settings database", secret)
		}
	}
	first.terminalScrollback = 10000
	first.save()
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if repo.commits != 1 || strings.Contains(string(repo.data), "prod.example.com") {
		t.Fatalf("commits %d, the backup is readable in the repository", repo.commits)
	}
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	if repo.commits != 1 {
		t.Fatal("a sync with nothing to send made a commit")
	}

	// A restart keeps the service, and a second computer reads what came in.
	again := newTestState(t, first.options)
	if again.sync.kind != syncRepofile || again.sync.repofile.repository != "alice/backups" || again.sync.etag != first.sync.etag {
		t.Fatalf("after a restart: %+v", again.sync)
	}
	second, _, _ := backupTestState(t)
	configureGitea(t, second, server)
	syncAndWait(t, second, hitSyncNow, second.messages.Tools.SyncDone)
	if second.terminalScrollback != 10000 {
		t.Fatalf("scrollback %d", second.terminalScrollback)
	}
}

func TestTheGiteaFormRefusesAnInsecureServerAndABadRepository(t *testing.T) {
	server, _ := newFakeRepository(t)
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureGitea)
	fillForm(state, "gitea_token", "http://git.example.com", "alice/backups", "", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.SyncErrInsecure {
		t.Fatalf("an http server: %q", state.form.dialogError)
	}
	state.form.set(1, server.URL)
	state.form.set(2, "backups")
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.RepofileErrRepository || state.sync.configured() {
		t.Fatalf("a repository without an owner: %q", state.form.dialogError)
	}
}

// fakeGitLab answers the project lookup the login test needs and keeps no file:
// enough for the form, whose switching between the two services is under test.
func newFakeGitLab(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gitlab_token" {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		if r.URL.EscapedPath() == "/api/v4/projects/alice%2Fbackups" {
			w.Write([]byte(`{"default_branch":"main"}`))
			return
		}
		w.WriteHeader(404)
		w.Write([]byte(`{"message":"404 File Not Found"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSwitchingBetweenGiteaAndGitLabForgetsTheOtherToken(t *testing.T) {
	server, _ := newFakeRepository(t)
	gitlab := newFakeGitLab(t)
	state, _, _ := backupTestState(t)
	configureGitea(t, state, server)
	if _, found, _ := state.secrets.vault.Get(giteaTokenSecret); !found {
		t.Fatal("the Gitea token was not kept")
	}
	state.Click(hitSyncConfigureGitLab)
	fillForm(state, "gitlab_token", gitlab.URL, "alice/backups", "", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the GitLab settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
	if state.sync.repofile.provider != repofile.GitLab {
		t.Fatalf("the provider was not switched: %+v", state.sync.repofile)
	}
	if _, found, _ := state.secrets.vault.Get(giteaTokenSecret); found {
		t.Fatal("the Gitea token stayed after switching to GitLab")
	}
	if _, found, _ := state.secrets.vault.Get(gitlabTokenSecret); !found {
		t.Fatal("the GitLab token was not kept")
	}
	saved, _, _ := loadState(state.options.StatePath)
	if saved.Sync == nil || saved.Sync.Kind != savedKindRepofile || saved.Sync.Repofile == nil || saved.Sync.Repofile.Provider != savedProviderGitLab {
		t.Fatalf("the provider was not saved: %+v", saved.Sync)
	}
}

// fakeCNB answers the advertisement of an empty repository to the one login it
// knows: enough for the form, whose saving and switching is under test.
func newFakeCNB(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); !ok || user != "cnb" || password != "cnb_token" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/alice/backups/info/refs" {
			w.WriteHeader(404)
			return
		}
		service := r.URL.Query().Get("service")
		w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
		line := "0000000000000000000000000000000000000000 capabilities^{}\x00report-status side-band-64k"
		fmt.Fprintf(w, "%04x# service=%s\n0000%04x%s\n0000", len("# service=")+len(service)+5, service, len(line)+5, line)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCNBSettingsAreSavedWithTheirOwnToken(t *testing.T) {
	cnb := newFakeCNB(t)
	state, _, _ := backupTestState(t)
	state.Click(hitSyncConfigureCNB)
	fillForm(state, "cnb_token", cnb.URL, "alice/backups", "", testBackupPassword)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the CNB settings were refused: %q", state.form.dialogError)
	}
	waitFor(t, state, func() bool { return state.status == state.messages.Tools.SyncTestOK })
	if state.sync.repofile.provider != repofile.CNB {
		t.Fatalf("the provider was not kept: %+v", state.sync.repofile)
	}
	if _, found, _ := state.secrets.vault.Get(cnbTokenSecret); !found {
		t.Fatal("the CNB token was not kept")
	}
	saved, _, _ := loadState(state.options.StatePath)
	if saved.Sync == nil || saved.Sync.Repofile == nil || saved.Sync.Repofile.Provider != savedProviderCNB {
		t.Fatalf("the provider was not saved: %+v", saved.Sync)
	}
	if !excludedFromBackup(cnbTokenSecret) {
		t.Fatal("the CNB token must stay out of backups")
	}
}
