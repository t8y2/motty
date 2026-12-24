package workbench

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/cloudsync"
	"motty/internal/repofile"
)

func repositorySyncTestState(t *testing.T) (*State, Options) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.secrets.vault == nil {
		t.Fatal("test vault was not opened")
	}
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	// Only the connection test runs here; no automatic sync should send data.
	state.syncScope = newSyncScope(syncCategories[:])
	return state, options
}

func TestRepositorySyncFormOffersHTTPConsent(t *testing.T) {
	for _, action := range []struct {
		name string
		id   gfx.ID
	}{
		{"GitLab", hitSyncConfigureGitLab},
		{"Gitea", hitSyncConfigureGitea},
	} {
		t.Run(action.name, func(t *testing.T) {
			state, _ := repositorySyncTestState(t)
			state.Click(action.id)
			if state.modal != modalForm || state.form.checkLabel != state.messages.Tools.SyncAllowInsecureHTTP {
				t.Fatalf("form did not offer the HTTP consent: modal=%v label=%q", state.modal, state.form.checkLabel)
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
			check, ok := hitByID(&canvas, hitFormCheckbox)
			if !ok || check.Role != gfx.RoleCheckbox || check.Checked {
				t.Fatalf("checkbox missing, wrong role or checked: ok=%v %+v", ok, check)
			}
			help, ok := hitByID(&canvas, hitFormCheckHelp)
			if !ok || help.Label != state.messages.Tools.SyncInsecureHTTPDescription {
				t.Fatalf("help icon missing or unnamed: ok=%v %+v", ok, help)
			}
			state.Click(hitFormCheckbox)
			if !state.form.checked {
				t.Fatal("checkbox did not toggle")
			}
			state.Click(hitFormCancel)
			state.Click(action.id)
			if state.form.checked || state.sync.allowInsecureHTTP {
				t.Fatal("cancel saved the draft consent")
			}
		})
	}
}

func TestGitLabHTTPConsentIsSavedEnforcedAndRevocable(t *testing.T) {
	state, options := repositorySyncTestState(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"default_branch":"main"}`)
	}))
	defer server.Close()

	state.Click(hitSyncConfigureGitLab)
	state.form.set(0, "tok_token")
	state.form.set(1, "http://backup.lan")
	state.form.set(2, "alice/backups")
	state.form.set(3, repofile.DefaultPath)
	state.form.set(4, "test-backup-secret")
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError != state.messages.Tools.SyncErrInsecure {
		t.Fatalf("remote GitLab over HTTP was not refused: modal=%v error=%q", state.modal, state.form.dialogError)
	}
	if state.sync.configured() {
		t.Fatal("refused HTTP repository was saved")
	}

	// The consent permits plain HTTP away from loopback, while the save itself
	// goes to the local test server so the test does not touch the network.
	state.form.set(1, server.URL)
	state.Click(hitFormCheckbox)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return state.modal == modalNone && state.status == state.messages.Tools.SyncTestOK })
	if state.sync.kind != syncRepofile || state.sync.repofile.provider != repofile.GitLab || !state.sync.allowInsecureHTTP {
		t.Fatalf("GitLab consent was not saved: %+v", state.sync)
	}
	saved, _, err := loadState(options.StatePath)
	if err != nil || saved.Sync == nil || saved.Sync.Kind != savedKindRepofile || saved.Sync.Repofile == nil ||
		saved.Sync.Repofile.Provider != savedProviderGitLab || !saved.Sync.AllowInsecureHTTP {
		t.Fatalf("saved state lost the repository consent: %+v, %v", saved.Sync, err)
	}

	view := state.sync
	view.repofile.server = "http://backup.lan"
	if _, err := view.newStore("tok_token"); err != nil {
		t.Fatalf("saved consent did not reach the repository client: %v", err)
	}
	view.allowInsecureHTTP = false
	if _, err := view.newStore("tok_token"); !errors.Is(err, cloudsync.ErrInsecure) {
		t.Fatalf("remote HTTP without consent: %v", err)
	}

	state.Close()
	restored := newTestState(t, options)
	restored.syncScope = newSyncScope(syncCategories[:])
	if restored.sync.kind != syncRepofile || !restored.sync.allowInsecureHTTP {
		t.Fatalf("restart lost the saved consent: %+v", restored.sync)
	}
	restored.Click(hitSyncConfigureGitLab)
	if !restored.form.checked {
		t.Fatal("edit form lost the saved consent")
	}
	restored.form.set(1, "http://backup.lan")
	restored.Click(hitFormCheckbox)
	restored.Click(hitFormSubmit)
	if restored.form.dialogError != restored.messages.Tools.SyncErrInsecure {
		t.Fatalf("revoking consent still accepted remote HTTP: %q", restored.form.dialogError)
	}
	restored.form.set(1, server.URL)
	restored.Click(hitFormSubmit)
	waitFor(t, restored, func() bool {
		return restored.modal == modalNone && restored.status == restored.messages.Tools.SyncTestOK
	})
	if restored.sync.allowInsecureHTTP {
		t.Fatal("revocation kept the consent in memory")
	}
	saved, _, err = loadState(options.StatePath)
	if err != nil || saved.Sync == nil || saved.Sync.AllowInsecureHTTP {
		t.Fatalf("revocation was not saved: %+v, %v", saved.Sync, err)
	}
	restored.Click(hitSyncConfigureGitea)
	if restored.form.checked {
		t.Fatal("GitLab consent carried into a different provider")
	}
}

func TestConsentHelpIconShowsDescriptionOnHover(t *testing.T) {
	state, _ := repositorySyncTestState(t)
	state.Click(hitSyncConfigure)
	view := openWorkbenchHeadless(t, state)
	help, ok := hitByIDSnapshot(view.Snapshot().Hits, hitFormCheckHelp)
	if !ok {
		t.Fatal("consent help icon was not painted")
	}
	description := state.messages.Tools.SyncInsecureHTTPDescription
	tooltipText := func() (string, []gfx.Rect) {
		var text strings.Builder
		var bounds []gfx.Rect
		for _, label := range view.Snapshot().Labels {
			if label.Layer == tooltipLayer || label.Layer == ui.TooltipLayer {
				text.WriteString(label.Value)
				bounds = append(bounds, label.Bounds)
			}
		}
		return text.String(), bounds
	}
	if got, _ := tooltipText(); got != "" {
		t.Fatalf("consent description showed before hover: %q", got)
	}
	if err := view.Move(help.Bounds.X+help.Bounds.Width/2, help.Bounds.Y+help.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Wait(state.Theme().TooltipDelay + 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	got, bounds := tooltipText()
	if strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(description, " ", "") {
		t.Fatalf("consent tooltip %q, want exactly %q", got, description)
	}
	for _, bounds := range bounds {
		if bounds.X < help.Bounds.X+help.Bounds.Width {
			t.Fatalf("consent tooltip at %+v is not to the right of the help icon %+v", bounds, help.Bounds)
		}
	}
}
