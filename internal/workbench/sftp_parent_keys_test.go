package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
)

func parentKeyPanel(t *testing.T) (*State, *sftpView) {
	t.Helper()
	state, session, _ := selectionState()
	state.messages = i18n.For(i18n.English)
	tab, _, err := state.deck.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := state.deck.Context(tab)
	ctx.Open, ctx.Kind = true, layoutcore.ContextSFTP
	if err := state.deck.SetContext(tab, ctx); err != nil {
		t.Fatal(err)
	}
	session.files = &sftpView{}
	return state, session.files
}

func TestSFTPParentKeysInFilePanel(t *testing.T) {
	state, view := parentKeyPanel(t)
	view.local, view.localOnly = true, true
	base := t.TempDir()
	parent := filepath.Join(base, "parent")
	child := filepath.Join(parent, "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := state.listLocal(view, child); err != nil {
		t.Fatal(err)
	}
	for _, target := range []gfx.ID{hitSFTPPath, hitSFTPFilter, hitSFTPInlineRename, hitSFTPEditor, terminalControlHit(state.activeSessionID)} {
		if _, handled := state.sftpKey(gfx.KeyEvent{Target: target, Key: gfx.KeyBackspace}); handled {
			t.Fatalf("file panel took Backspace from %v", target)
		}
	}
	back := gfx.KeyEvent{Target: hitSFTPListBackground, Key: gfx.KeyBackspace}
	for _, event := range []gfx.KeyEvent{
		{Target: back.Target, Key: back.Key, Repeat: true},
		{Target: back.Target, Key: back.Key, Release: true},
		{Target: back.Target, Key: back.Key, Modifiers: gfx.ModifierControl},
		{Target: back.Target, Key: gfx.KeyUp},
	} {
		state.sftpKey(event)
	}
	view.localBusy = true
	state.sftpKey(back)
	view.localBusy = false
	if view.lfolder.path != child {
		t.Fatal("navigated on a different key or while busy")
	}
	if result := state.Key(back); !result.Handled || result.Focus != hitSFTPListBackground || view.lfolder.path != parent {
		t.Fatalf("Backspace from empty list landed at %q", view.lfolder.path)
	}
	if n, entry := selectedSFTP(view); n != 1 || entry.Name != "child" {
		t.Fatalf("selection after going up = %d, %q", n, entry.Name)
	}
	view.lfolder.listRowsScope = tree.Sub(sftpHits, tree.Name("test-rows"))
	up := gfx.KeyEvent{Target: view.lfolder.listRowsScope.At(0), Key: gfx.KeyUp, Modifiers: gfx.ModifierAlt}
	if result := state.Key(up); !result.Handled || view.lfolder.path != base {
		t.Fatalf("Alt+Up landed at %q", view.lfolder.path)
	}
}

func TestSFTPParentKeysRemoteListing(t *testing.T) {
	state, view := parentKeyPanel(t)
	remote := &workbenchSFTPRemote{cwd: "/home/test"}
	view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	defer view.worker.Close()
	up := gfx.KeyEvent{Target: hitSFTPListBackground, Key: gfx.KeyUp, Modifiers: gfx.ModifierAlt}
	view.path = "/"
	if state.Key(up).Handled {
		t.Fatal("root has no parent")
	}
	view.path = "/srv/app/logs"
	view.deep, view.search = true, &sftpSearch{query: "warning"}
	if state.Key(up).Handled {
		t.Fatal("navigated out of recursive search results")
	}
	view.deep, view.search = false, nil
	if !state.Key(up).Handled {
		t.Fatal("Alt+Up did not request the remote parent")
	}
	select {
	case result := <-view.worker.Results():
		if result.Operation != sftpclient.OperationList || result.Path != "/srv/app" || remote.readCount("/srv/app") != 1 {
			t.Fatalf("got %v for %q, want one listing of /srv/app", result.Operation, result.Path)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no remote listing")
	}
}

func TestSFTPParentKeysUseFocusedPane(t *testing.T) {
	state, _, _ := selectionState()
	state.messages = i18n.For(i18n.English)
	w := &sftpWindow{owner: state}
	base := t.TempDir()
	dir := filepath.Join(base, "child")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	left := w.openLocalTab(0, dir, false)
	right := w.openLocalTab(1, dir, false)
	if result := w.key(gfx.KeyEvent{Target: sftpWindowList[0], Key: gfx.KeyUp, Modifiers: gfx.ModifierAlt}); !result.Handled || result.Focus != sftpWindowList[0] || left.folder().path != base || right.folder().path != dir {
		t.Fatalf("Alt+Up left=%q right=%q", left.folder().path, right.folder().path)
	}
	w.key(gfx.KeyEvent{Target: sftpWindowList[1], Key: gfx.KeyBackspace, Repeat: true})
	w.key(gfx.KeyEvent{Target: sftpWindowList[1], Key: gfx.KeyBackspace, Modifiers: gfx.ModifierControl})
	w.key(gfx.KeyEvent{Target: sftpWindowFilter[1], Key: gfx.KeyBackspace})
	if right.folder().path != dir {
		t.Fatal("modified or unrelated Backspace changed directory")
	}
	w.key(gfx.KeyEvent{Target: sftpWindowParentRow[1], Key: gfx.KeyBackspace})
	if right.folder().path != base {
		t.Fatalf("Backspace on parent row landed at %q", right.folder().path)
	}
}
