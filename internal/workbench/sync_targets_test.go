package workbench

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"motty/internal/backup"
	"motty/internal/configstore"
	"motty/internal/gist"
)

func TestSwitchSyncTargetsKeepsLoginsAndBackupPasswords(t *testing.T) {
	serve := func(user, password, tag string) (*httptest.Server, <-chan []byte) {
		uploads := make(chan []byte, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUser, gotPassword, ok := r.BasicAuth()
			if !ok || gotUser != user || gotPassword != password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.Method {
			case "PROPFIND":
				w.WriteHeader(http.StatusOK)
			case http.MethodGet:
				w.WriteHeader(http.StatusNotFound)
			case http.MethodPut:
				data, err := io.ReadAll(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("ETag", tag)
				uploads <- data
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		t.Cleanup(server.Close)
		return server, uploads
	}

	a, uploadedA := serve("alice", "service-a", "\"a\"")
	b, uploadedB := serve("bob", "service-b", "\"b\"")
	state, options := repositorySyncTestState(t)
	state.syncScope = syncScope{}
	state.sync = syncState{url: a.URL, user: "alice", path: "a.mottybak", manual: true}
	for name, value := range map[string]string{
		webdavPasswordSecret: "service-a",
		backupPasswordSecret: "backup password a",
	} {
		if err := state.secrets.vault.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if !state.saveResult() {
		t.Fatal(state.status)
	}

	state.Click(hitSyncConfigure)
	for index, value := range []string{b.URL, "bob", "service-b", "b.mottybak", "backup password b"} {
		state.form.set(index, value)
	}
	state.Click(hitFormSubmit)
	if state.modal != modalNone || state.sync.url != a.URL || len(state.syncInactive) != 1 {
		t.Fatalf("adding the second server did not keep the first active: %s", state.form.dialogError)
	}
	second := state.syncInactive[0]

	state.Click(syncTargetAction("edit", second.id))
	if state.form.value(0) != b.URL || state.form.value(2) != "" || state.form.value(4) != "" {
		t.Fatal("edit did not load the selected server or exposed its passwords")
	}
	state.form.set(0, a.URL)
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.SyncErrFields {
		t.Fatal("changing the server with an empty password should require a new login")
	}
	state.form.set(0, b.URL)
	state.form.set(3, "renamed.mottybak")
	state.Click(hitFormSubmit)
	if state.modal != modalNone || state.syncInactive[0].path != "renamed.mottybak" {
		t.Fatal("editing the saved path with blank passwords did not keep the login")
	}

	checkUpload := func(uploads <-chan []byte, password, tag string) {
		t.Helper()
		state.Click(hitSyncNow)
		waitFor(t, state, func() bool { return !state.sync.working })
		if state.sync.etag != tag || state.status != state.messages.Tools.SyncDone {
			t.Fatalf("sync failed: %s (%s)", state.status, state.sync.err)
		}
		select {
		case data := <-uploads:
			document, err := backup.Open(data, password)
			if err != nil || len(document.Records) == 0 || len(document.Secrets) != 0 {
				t.Fatalf("backup did not use the selected password or contains private sync logins: %v", err)
			}
		default:
			t.Fatal("active server received no backup")
		}
	}
	waitForConnection := func() {
		t.Helper()
		waitFor(t, state, func() bool { return !state.sync.working })
		if state.status != state.messages.Tools.SyncTestOK || !state.sync.manual {
			t.Fatalf("activation did not preserve manual mode or use its own login: %s", state.status)
		}
	}
	checkUpload(uploadedA, "backup password a", "\"a\"")
	state.Click(syncTargetAction("use", second.id))
	waitForConnection()
	checkUpload(uploadedB, "backup password b", "\"b\"")

	state.Close()
	state = newTestState(t, options)
	if state.sync.id != second.id || len(state.syncInactive) != 1 || state.syncInactive[0].id != "" ||
		state.syncInactive[0].etag != "\"a\"" || state.sync.etag != "\"b\"" {
		t.Fatal("restart did not preserve both servers and their independent sync progress")
	}
	state.Click(syncTargetAction("use", ""))
	waitForConnection()
	checkUpload(uploadedA, "backup password a", "\"a\"")
	state.Click(hitSyncStop)
	if state.sync.configured() || len(state.syncInactive) != 2 {
		t.Fatal("stopping sync should retain both servers")
	}
	state.Click(syncTargetAction("remove", second.id))
	state.Click(hitFormSubmit)
	if state.modal != modalNone || len(state.syncInactive) != 1 {
		t.Fatal("removing an inactive server did not persist")
	}
	if state.hasSyncSecret(second.secretName()) || state.hasSyncSecret(second.backupSecretName()) ||
		!state.hasSyncSecret(webdavPasswordSecret) || !state.hasSyncSecret(backupPasswordSecret) {
		t.Fatal("removing a server must remove only its own passwords")
	}
}

func TestSyncTargetChangeCancelsOldWindowWorkAndRejectsOldProgress(t *testing.T) {
	state, options := repositorySyncTestState(t)
	state.sync = syncState{id: "a", kind: syncGist, gist: gistSettings{provider: gist.GitHub}, manual: true}
	next := syncState{id: "b", kind: syncGist, gist: gistSettings{provider: gist.GitHub}, manual: true}
	state.syncInactive = []syncState{next}
	if !state.saveResult() {
		t.Fatal(state.status)
	}
	other := newTestState(t, options)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	other.cancelSync = cancel
	other.sync.working = true
	epoch := other.syncEpoch

	if err := state.commitSyncTargets(next, []syncState{state.sync}, nil); err != nil {
		t.Fatal(err)
	}

	// A separately loaded writer can still hold the previous configuration.
	// Saving that server's newly created Gist ID must never set it on the new target.
	other.sync.gist.id = "abc123"
	err := other.saveWithResult()
	if !errors.Is(err, configstore.ErrConflict) {
		t.Fatalf("old sync progress was not rejected after the switch: %v", err)
	}
	if ctx.Err() == nil || other.syncEpoch == epoch || other.sync.working ||
		other.sync.id != next.id || other.sync.gist.id != "" {
		t.Fatal("refresh did not discard the old request and its progress")
	}
	other.finishSyncRestore(epoch, backup.Document{}, "\"old\"", nil, false, backup.Document{})
	if other.sync.etag != "" {
		t.Fatal("the old server's restore result changed the new server's state")
	}
}
