//go:build darwin || windows || linux

package workbench

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/filecontent"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func localConflictDocument(t *testing.T, onDisk string) (*State, *fileDocument, string) {
	t.Helper()
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	location := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(location, []byte(onDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readLocalDocument(location, 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := filecontent.Decode(data, "", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	d := &fileDocument{owner: state, cacheKey: "conflict:" + location, location: location, name: "notes.txt", local: true, previewMB: 10}
	d.raw, d.revision = data, sftpclient.NewRevision(data, "")
	d.setText(decoded, nil)
	return state, d, location
}

func TestRejectedComparisonLimitLanguageAndReset(t *testing.T) {
	large := strings.Repeat("x\n", fileDiffMaxLines+1)
	for _, source := range []string{"draft", "server"} {
		t.Run(source, func(t *testing.T) {
			state, d, _ := localConflictDocument(t, "small\n")
			state.setLanguage(i18n.English)
			state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
				t.Fatal("oversized comparison opened")
				return nil, nil
			}
			d.local = false
			if source == "draft" {
				d.editor = *text.NewEditor(large)
				if !d.beginComparison() {
					t.Fatal("compare action not handled")
				}
			} else {
				d.comparison.generation++
				d.applyComparisonRead(fileDocumentEvent{data: []byte(large)})
			}
			d.notices.dismissTitle(d.name)
			old := state.messages.FileWindow.CompareLimit
			view, err := headless.Open(d.config(), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			height := 600
			check := func(want string) {
				t.Helper()
				height++ // Force a fresh frame in the same editor.
				if err := view.Resize(1120, height); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				var header strings.Builder
				for _, run := range view.Snapshot().Texts {
					if run.Bounds.Y < d.ui.contentBox.Rect().Y {
						header.WriteString(run.Value)
					}
				}
				got, limit := header.String(), state.messages.FileWindow.CompareLimit
				if got == "" || strings.Contains(got, old) || strings.Contains(got, limit) != (want == limit) || !strings.Contains(got, want) {
					t.Fatalf("want warning %q, got header %q", want, got)
				}
			}
			state.setLanguage(i18n.Russian)
			check(state.messages.FileWindow.CompareLimit)
			state.setLanguage(i18n.Chinese)
			check(state.messages.FileWindow.CompareLimit)
			d.problem = "write failed"
			check("write failed")

			// A retry with a smaller draft replaces the refusal with its own error.
			d.editor = *text.NewEditor("retry\n")
			d.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return nil, errors.New("closed") }, nil)
			d.worker.Close()
			if d.beginComparison() {
				t.Fatal("closed worker accepted a read")
			}
			d.notices.dismissTitle(d.name)
			check(state.messages.SFTPUnavailable)
			d.problem = ""
			check("")
		})
	}
}

func waitDocumentNotBusy(t *testing.T, state *State, d *fileDocument, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if !d.busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A local save over a file another program changed must not write, and the
// document must offer its own conflict actions instead of a raw error string.
func TestLocalFileSaveConflictKeepsDiskAndOffersActions(t *testing.T) {
	state, d, location := localConflictDocument(t, "one\n")
	d.editor = *text.NewEditor("mine\n")
	if err := os.WriteFile(location, []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.saveDirect(false)
	waitDocumentNotBusy(t, state, d, "local save conflict")
	if d.confirm != "conflict" {
		t.Fatalf("confirm = %q, want conflict after a changed local file", d.confirm)
	}
	if d.problem != "" {
		t.Fatalf("problem = %q, want the conflict dialog to be the only explanation", d.problem)
	}
	if got, err := os.ReadFile(location); err != nil || string(got) != "theirs\n" {
		t.Fatalf("disk = %q, %v; the conflicting save must not write", got, err)
	}
	if got := d.editor.String(); got != "mine\n" {
		t.Fatalf("editor = %q, want the local edits kept", got)
	}
	if len(d.notices.items) != 0 {
		t.Fatalf("notices = %+v, want no toast duplicating the conflict dialog", d.notices.items)
	}

	// Keeping the edits closes the dialog without touching either copy.
	d.click(hitDocumentCancel)
	if d.confirm != "" || d.editor.String() != "mine\n" {
		t.Fatalf("after keep: confirm=%q editor=%q", d.confirm, d.editor.String())
	}

	// Asking again and reloading discards the edits and shows the file on disk.
	d.saveDirect(false)
	waitDocumentNotBusy(t, state, d, "second local save conflict")
	d.click(hitDocumentDiscard)
	if d.confirm != "" {
		t.Fatalf("confirm after reload click = %q, want empty", d.confirm)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if !d.busy && d.editor.String() == "theirs\n" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if d.editor.String() != "theirs\n" || d.problem != "" {
		t.Fatalf("after reload: editor=%q problem=%q, want the disk's version", d.editor.String(), d.problem)
	}
}

// A remote save whose revision no longer matches must present the conflict
// dialog with localized text, and the editor keeps its content untouched.
func TestRemoteFileSaveConflictUsesLocalizedDialog(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	decoded, err := filecontent.Decode([]byte("one\n"), "", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	d := &fileDocument{owner: state, cacheKey: "remote:/etc/notes.txt", location: "/etc/notes.txt", name: "notes.txt", previewMB: 10}
	d.setText(decoded, nil)
	d.editor = *text.NewEditor("mine\n")
	d.apply(fileDocumentEvent{document: d, err: sftpclient.ErrRemoteChanged, saved: true})
	if d.confirm != "conflict" {
		t.Fatalf("confirm = %q, want conflict", d.confirm)
	}
	if d.problem != "" {
		t.Fatalf("problem = %q, want the conflict dialog to be the only explanation", d.problem)
	}
	if d.editor.String() != "mine\n" {
		t.Fatalf("editor = %q, want the local edits kept", d.editor.String())
	}
	if strings.Contains(d.problem, "sftp:") {
		t.Fatalf("problem leaked a raw error: %q", d.problem)
	}
	if len(d.notices.items) != 0 {
		t.Fatalf("notices = %+v, want no toast duplicating the conflict dialog", d.notices.items)
	}
}

// System-editor conflict: the dialog offers loading the server's version, and
// choosing it replaces the local copy and reopens it without resending.
func TestExternalEditConflictCanReloadServerVersion(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	var opened []string
	state.options.OpenPath = func(path string) error { opened = append(opened, path); return nil }
	clickSFTPRow(t, state, view, "notes.txt")
	state.startExternalEdit(session, view)
	waitSFTP(t, state, session, func(*sftpView) bool { return len(state.edits.list) == 1 && len(opened) == 1 })
	edit := &state.edits.list[0]
	local := edit.local

	// The server moves on while the local copy is edited.
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("server updated\n")
	remote.mu.Unlock()
	if err := os.WriteFile(local, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.sendExternalEdit(edit, []byte("my edits\n"))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if state.modal == modalForm {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if state.modal != modalForm {
		t.Fatalf("conflict dialog did not open: modal=%v error=%q", state.modal, view.errorText)
	}
	tools := state.messages.Tools
	if state.form.alt == nil || state.form.altLabel != tools.ExtEditReloadServer || state.form.cancelLabel != tools.ExtEditKeepLocal || state.form.initial != hitFormCancel {
		t.Fatalf("conflict dialog = alt=%v label=%q cancel=%q initial=%v", state.form.alt != nil, state.form.altLabel, state.form.cancelLabel, state.form.initial)
	}
	state.Click(hitFormAlt)
	if state.modal != modalNone {
		t.Fatalf("alt action left modal %v open", state.modal)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if edit = state.editByID(state.edits.list[0].id); edit != nil && !edit.asking && !edit.conflicted && len(opened) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "server updated\n" {
		t.Fatalf("reloaded copy = %q, %v; want the server's version", data, err)
	}
	edit = &state.edits.list[0]
	if edit.conflicted || edit.asking || edit.dirty || edit.remoteDiverged {
		t.Fatalf("reloaded edit state = %+v", *edit)
	}
	if edit.revision.Hash != sftpclient.NewRevision([]byte("server updated\n"), edit.revision.EndpointID).Hash {
		t.Fatalf("revision was not updated to the server's version")
	}
	if len(opened) != 2 || opened[1] != local {
		t.Fatalf("opened = %v, want the refreshed copy opened again", opened)
	}
	if want := fmt.Sprintf(tools.ExtEditReloadedFmt, "notes.txt"); view.status.text != want {
		t.Fatalf("status = %q, want %q", view.status.text, want)
	}
}

// The focused control of the conflict form is the non-destructive action.
func TestExternalConflictDialogKeepsChangesAsDefaultAction(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.edits.list = []externalEdit{{id: 9, name: "notes.txt", conflicted: true}}
	state.askExternalConflict()
	if state.modal != modalForm {
		t.Fatalf("modal = %v, want form", state.modal)
	}
	if state.form.initial != hitFormCancel {
		t.Fatalf("initial focus = %v, want the keep action", state.form.initial)
	}
	if state.form.alt == nil {
		t.Fatal("conflict form has no reload action")
	}
	state.Click(hitFormCancel)
	if state.edits.list[0].conflicted || state.edits.list[0].asking {
		t.Fatalf("keep did not clear conflict state: %+v", state.edits.list[0])
	}
}

// The dialog the user actually sees names the conflict in their language and
// offers the actions the document handles.
func TestFileConflictDialogPaintsLocalizedActions(t *testing.T) {
	for _, local := range []bool{false, true} {
		for _, contentWindow := range []bool{false, true} {
			name := "remote"
			if local {
				name = "local"
			}
			if contentWindow {
				name += "_content_window"
			} else {
				name += "_web"
			}
			t.Run(name, func(t *testing.T) {
				state := newTestState(t, freshOptions(t))
				state.options.Invalidate = func() {}
				if contentWindow {
					state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
				}
				decoded, err := filecontent.Decode([]byte("one\n"), "", 20<<20)
				if err != nil {
					t.Fatal(err)
				}
				d := &fileDocument{owner: state, cacheKey: "dialog:" + name, location: "/tmp/notes.txt", name: "notes.txt", local: local, previewMB: 10}
				if local {
					d.location = filepath.Join(t.TempDir(), "notes.txt")
					d.source = state.messages.FileWindow.Local
				} else {
					d.source = state.messages.FileWindow.Remote
				}
				d.setText(decoded, nil)
				d.confirm = "conflict"
				config := d.config()
				config.Width, config.Height = 900, 650
				view, err := headless.Open(config, nil, headless.Options{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer view.Close()
				if err := view.Resize(900, 650); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				painted := map[string]bool{}
				for _, hit := range view.Snapshot().Hits {
					if hit.Label != "" {
						painted[hit.Label] = true
					}
				}
				m := state.messages.FileWindow
				want := []string{m.ConflictKeepLocal}
				if local {
					want = append(want, m.SaveAs, m.ConflictReloadLocal)
				} else if contentWindow {
					want = append(want, m.CompareSave, m.ConflictReloadRemote)
				} else {
					want = append(want, m.ConflictReloadRemote)
				}
				for _, label := range want {
					if !painted[label] {
						t.Fatalf("conflict dialog missing %q, painted labels: %v", label, painted)
					}
				}
				if !local && !contentWindow && painted[m.CompareSave] {
					t.Fatalf("conflict dialog offered compare without content windows: %v", painted)
				}
			})
		}
	}
}

// A conflict action that cannot start must leave the dialog visible instead of
// dismissing it with nothing done.
func TestConflictDialogStaysWhenReloadOrCompareCannotStart(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
	decoded, err := filecontent.Decode([]byte("one\n"), "", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	d := &fileDocument{owner: state, cacheKey: "blocked:/notes.txt", location: "/notes.txt", name: "notes.txt", previewMB: 10, view: &sftpView{reverifyPending: true}}
	d.setText(decoded, nil)
	d.editor = *text.NewEditor("mine\n")
	d.apply(fileDocumentEvent{document: d, err: sftpclient.ErrRemoteChanged, saved: true})
	d.click(hitDocumentDiscard)
	if d.confirm != "conflict" {
		t.Fatalf("reload cleared the dialog while the view was reverifying: confirm=%q", d.confirm)
	}
	d.click(hitDocumentCompare)
	if d.confirm != "conflict" {
		t.Fatalf("compare cleared the dialog while the view was reverifying: confirm=%q", d.confirm)
	}
}

// A compare action whose worker cannot accept the read keeps the dialog open.
func TestConflictDialogStaysWhenCompareWorkerGone(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
	decoded, err := filecontent.Decode([]byte("one\n"), "", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return nil, errors.New("closed") }, nil)
	worker.Close()
	d := &fileDocument{owner: state, cacheKey: "gone:/notes.txt", location: "/notes.txt", name: "notes.txt", previewMB: 10, worker: worker}
	d.setText(decoded, nil)
	d.editor = *text.NewEditor("mine\n")
	d.apply(fileDocumentEvent{document: d, err: sftpclient.ErrRemoteChanged, saved: true})
	d.click(hitDocumentCompare)
	if d.confirm != "conflict" {
		t.Fatalf("compare cleared the dialog when the worker was gone: confirm=%q", d.confirm)
	}
}

// An endpoint change closes the conflict dialog whose actions can no longer run.
func TestEndpointChangeClosesConflictDialog(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	decoded, err := filecontent.Decode([]byte("one\n"), "", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	d := &fileDocument{owner: state, cacheKey: "stale:/notes.txt", location: "/notes.txt", name: "notes.txt", previewMB: 10}
	d.setText(decoded, nil)
	d.editor = *text.NewEditor("mine\n")
	d.apply(fileDocumentEvent{document: d, err: sftpclient.ErrRemoteChanged, saved: true})
	if d.confirm != "conflict" {
		t.Fatalf("confirm = %q, want conflict", d.confirm)
	}
	d.markEndpointStale()
	if d.confirm != "" || !d.endpointStale {
		t.Fatalf("after endpoint change: confirm=%q endpointStale=%v", d.confirm, d.endpointStale)
	}
}

// A look read started before the server copy replaced the local edits must not
// publish the discarded bytes afterwards.
func TestExternalEditReloadIgnoresInFlightLookOfDiscardedEdits(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenPath = func(string) error { return nil }
	dir := t.TempDir()
	location := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(location, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldInfo, err := os.Stat(location)
	if err != nil {
		t.Fatal(err)
	}
	oldData, err := os.ReadFile(location)
	if err != nil {
		t.Fatal(err)
	}
	state.edits.list = []externalEdit{{
		id: 1, dir: dir, local: location, name: "notes.txt", remote: "/notes.txt",
		conflicted: true, asking: true, looking: true, lookGeneration: 4,
	}}
	oldLook := externalEditFile{id: 1, path: location, limit: 1 << 20, generation: 4, data: oldData, info: oldInfo}
	state.reloadedExternalEdit(&sftpView{}, 1, []byte("server\n"), sftpclient.NewRevision([]byte("server\n"), ""), false)
	edit := &state.edits.list[0]
	state.finishExternalEditLook(oldLook)
	wantSum := sha256.Sum256([]byte("server\n"))
	if edit.dirty || edit.seenSum != wantSum || edit.looking {
		t.Fatalf("stale look changed reloaded state: dirty=%v seenSum=%x looking=%v", edit.dirty, edit.seenSum, edit.looking)
	}
	if data, err := os.ReadFile(location); err != nil || string(data) != "server\n" {
		t.Fatalf("local copy = %q, %v; want the server version", data, err)
	}
}

// A save that lands while the server's copy is being read is newer than the
// agreement the user made by choosing to reload, so the replacement leaves it
// alone and the conflict is asked about again.
func TestExternalEditReloadKeepsSaveFromPendingRead(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenPath = func(string) error { return nil }
	dir := t.TempDir()
	location := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(location, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(location)
	if err != nil {
		t.Fatal(err)
	}
	state.edits.list = []externalEdit{{
		id: 1, dir: dir, local: location, name: "notes.txt", remote: "/notes.txt",
		conflicted: true, asking: true,
		reloadSum:    sha256.Sum256([]byte("my edits\n")),
		reloadSize:   info.Size(),
		reloadTime:   info.ModTime(),
		reloadSummed: true,
		reloadBound:  true,
	}}
	// The editor saves while the read of the server's copy is on its way.
	if err := os.WriteFile(location, []byte("newer edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.reloadedExternalEdit(&sftpView{}, 1, []byte("server\n"), sftpclient.NewRevision([]byte("server\n"), ""), false)
	if data, err := os.ReadFile(location); err != nil || string(data) != "newer edits\n" {
		t.Fatalf("local copy = %q, %v; want the newer save", data, err)
	}
	edit := &state.edits.list[0]
	if !edit.conflicted || edit.asking || edit.reloadBound {
		t.Fatalf("edit was not offered again: asking=%v conflicted=%v reloadBound=%v", edit.asking, edit.conflicted, edit.reloadBound)
	}
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("notices = %+v, want one reload-kept toast", state.fileNotices.items)
	}
	if state.fileNotices.items[0].title != edit.name ||
		!strings.Contains(state.fileNotices.items[0].detail, "notes.txt") {
		t.Fatalf("toast = %q / %q, want the file title and the keep notice",
			state.fileNotices.items[0].title, state.fileNotices.items[0].detail)
	}
	state.askExternalConflict()
	if state.modal != modalForm {
		t.Fatalf("conflict dialog was not offered again: modal=%v", state.modal)
	}
}

// Without the captured digest (the copy could not be read when the reload was
// asked for) the replacement overwrites the copy as before.
func TestExternalEditReloadWithoutSnapshotReplacesCopy(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenPath = func(string) error { return nil }
	dir := t.TempDir()
	location := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(location, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.edits.list = []externalEdit{{
		id: 1, dir: dir, local: location, name: "notes.txt", remote: "/notes.txt",
		conflicted: true, asking: true,
	}}
	state.reloadedExternalEdit(&sftpView{}, 1, []byte("server\n"), sftpclient.NewRevision([]byte("server\n"), ""), false)
	if data, err := os.ReadFile(location); err != nil || string(data) != "server\n" {
		t.Fatalf("local copy = %q, %v; want the server version", data, err)
	}
	edit := &state.edits.list[0]
	if edit.conflicted || edit.asking || edit.reloadBound {
		t.Fatalf("reloaded edit state = asking=%v conflicted=%v reloadBound=%v", edit.asking, edit.conflicted, edit.reloadBound)
	}
}

// When the content could not be read at the moment of the choice (a save
// in flight holds the file), the size and time alone bind the copy. A save
// that lands while the server's copy is read changes them, and is kept.
func TestExternalEditReloadUnreadableCopyKeepsLaterSave(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenPath = func(string) error { return nil }
	dir := t.TempDir()
	location := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(location, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(location)
	if err != nil {
		t.Fatal(err)
	}
	state.edits.list = []externalEdit{{
		id: 1, dir: dir, local: location, name: "notes.txt", remote: "/notes.txt",
		conflicted: true, asking: true,
		reloadSize:   info.Size(),
		reloadTime:   info.ModTime(),
		reloadSummed: false,
		reloadBound:  true,
	}}
	// The editor saves while the read of the server's copy is on its way.
	if err := os.WriteFile(location, []byte("much newer and longer edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.reloadedExternalEdit(&sftpView{}, 1, []byte("server\n"), sftpclient.NewRevision([]byte("server\n"), ""), false)
	if data, err := os.ReadFile(location); err != nil || string(data) != "much newer and longer edits\n" {
		t.Fatalf("local copy = %q, %v; want the newer save", data, err)
	}
	edit := &state.edits.list[0]
	if !edit.conflicted || edit.asking || edit.reloadBound {
		t.Fatalf("edit was not offered again: asking=%v conflicted=%v reloadBound=%v", edit.asking, edit.conflicted, edit.reloadBound)
	}
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("notices = %+v, want one reload-kept toast", state.fileNotices.items)
	}
}

// A copy that was unreadable at the choice and unchanged since is still the
// copy the user agreed to discard, so the server's version replaces it.
func TestExternalEditReloadStatOnlyBindingReplacesUnchangedCopy(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.options.OpenPath = func(string) error { return nil }
	dir := t.TempDir()
	location := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(location, []byte("my edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(location)
	if err != nil {
		t.Fatal(err)
	}
	state.edits.list = []externalEdit{{
		id: 1, dir: dir, local: location, name: "notes.txt", remote: "/notes.txt",
		conflicted: true, asking: true,
		reloadSize:   info.Size(),
		reloadTime:   info.ModTime(),
		reloadSummed: false,
		reloadBound:  true,
	}}
	state.reloadedExternalEdit(&sftpView{}, 1, []byte("server\n"), sftpclient.NewRevision([]byte("server\n"), ""), false)
	if data, err := os.ReadFile(location); err != nil || string(data) != "server\n" {
		t.Fatalf("local copy = %q, %v; want the server version", data, err)
	}
	edit := &state.edits.list[0]
	if edit.conflicted || edit.asking {
		t.Fatalf("reloaded edit state = asking=%v conflicted=%v", edit.asking, edit.conflicted)
	}
}

// If the worker reading the server copy dies before answering, the edit goes
// back to the conflict state so the dialog can be offered again.
func TestDeadReloadWorkerReturnsEditToConflict(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.options.Invalidate = func() {}
	state.edits.list = []externalEdit{{id: 7, name: "notes.txt", asking: true}}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return nil, errors.New("closed") }, nil)
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not finish")
	}
	state.edits.opening.active = true
	state.edits.opening.worker = worker
	state.edits.opening.reload = 7
	if !state.externalEditReady() {
		t.Fatal("externalEditReady did not recover the dead worker")
	}
	edit := &state.edits.list[0]
	if edit.asking || !edit.conflicted {
		t.Fatalf("dead worker left conflict state stuck: asking=%v conflicted=%v", edit.asking, edit.conflicted)
	}
	if state.edits.opening.active || state.edits.opening.reload != 0 {
		t.Fatalf("opening was not cleared: %+v", state.edits.opening)
	}
}

func TestLocalFileProblemMapsChangedFile(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	d := &fileDocument{owner: state, local: true}
	if got := d.fileProblem(sftpclient.ErrRemoteChanged); got != state.messages.FileWindow.LocalChanged {
		t.Fatalf("local fileProblem = %q", got)
	}
	d.local = false
	if got := d.fileProblem(sftpclient.ErrRemoteChanged); got != state.messages.FileWindow.RemoteChanged {
		t.Fatalf("remote fileProblem = %q", got)
	}
	if got := d.fileProblem(errors.New("other")); got != "other" {
		t.Fatalf("unrelated fileProblem = %q", got)
	}
}
