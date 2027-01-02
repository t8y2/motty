//go:build darwin || linux || windows

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
	"motty/internal/vault"
)

func pickSudoPassword(t *testing.T, view *headless.Session, state *State, name string) {
	t.Helper()
	if err := view.ClickLabel(state.messages.Autofill.PickTitle); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, view, name)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

func TestSudoPasswordPickerFillsOnlyTheMaskedField(t *testing.T) {
	for _, commands := range []bool{false, true} {
		name := "files"
		if commands {
			name = "commands"
		}
		t.Run(name, func(t *testing.T) {
			state, session, fake, remote := openTestSFTP(t)
			conn := &archiveSudoTestConn{fakeConn: fake, remote: remote, calls: make(chan string, 1)}
			session.conn = conn
			state.credentials = []credential{{ID: "shared", Name: "Operations", User: session.endpoint.User}}
			if err := state.secrets.vault.Apply([]vault.Change{
				{Name: state.passwordName(session), Value: "fictional-host"},
				{Name: credentialSecretName("shared"), Value: "fictional-shared"},
			}); err != nil {
				t.Fatal(err)
			}
			if commands {
				state.toggleSudoCommands(session, false)
			} else {
				state.toggleSudoSFTP(session, session.files)
			}
			view := openSFTPColumnPreview(t, state)
			view.Driver().SetClipboard("unchanged")
			state.options.SetSensitiveClipboardText = func(string) (func() (bool, error), error) {
				t.Fatal("picker used the system clipboard")
				return nil, nil
			}
			d := &state.sudoSFTP
			if d.password.String() != "" {
				t.Fatal("opening the dialog filled a password")
			}
			pickSudoPassword(t, view, state, session.host.Label)
			if d.password.String() != "fictional-host" {
				t.Fatal("the host password was not filled")
			}
			pickSudoPassword(t, view, state, "Operations")
			if d.password.String() != "fictional-shared" || d.password.CanUndo() {
				t.Fatal("picking an identity should replace the field and discard the previous password")
			}
			if state.modal != modalSudoSFTP || session.sudoCommands || session.files.sudo || fake.shell(t).typed() != "" {
				t.Fatal("picking a password submitted it or sent terminal input")
			}
			if view.HasText("fictional-") || strings.Contains(state.status, "fictional-") {
				t.Fatal("a password was visible")
			}
			if view.Driver().Clipboard() != "unchanged" {
				t.Fatal("the picker wrote to the clipboard")
			}
			for _, node := range view.Access() {
				if strings.Contains(node.Label+node.Value+node.Hint+node.Description, "fictional-") {
					t.Fatal("a password reached accessibility")
				}
			}
			clickHitID(t, view, hitSudoSFTPPassword)
			if editor := view.Snapshot().Editor; editor == nil || !editor.Secure || !editor.DisableIME {
				t.Fatal("the password field lost its secure input policy")
			}
			// A single press must not retry an unavailable secret as
			// passwordless sudo through the window's central click handler.
			state.secrets.vault.DropKeyForTests()
			clickHitID(t, view, hitSudoSFTPEnable)
			if state.modal != modalSudoSFTP || d.row.Error == "" || d.password.String() != "" ||
				session.sudoCommands || session.files.sudo || state.secrets.vault.KeyLoaded() {
				t.Fatal("a locked vault should leave the dialog open for manual entry")
			}
			if err := view.Type("manual"); err != nil {
				t.Fatal(err)
			}
			if d.row.Error != "" || d.password.String() != "manual" {
				t.Fatal("manual entry did not recover from a missing secret")
			}
			if err := view.ClickLabel(state.messages.Cancel); err != nil {
				t.Fatal(err)
			}
			if state.modal != modalNone || d.password.String() != "" || session.sudoCommands || session.files.sudo {
				t.Fatal("cancel kept a password or enabled sudo")
			}
		})
	}
}

type sudoPickerFileConn struct {
	sidebarSudoTestConn
	opened chan string
}

func (conn *sudoPickerFileConn) OpenSudoSFTP(password string) (sftpclient.Remote, error) {
	conn.opened <- password
	return conn.remote, nil
}

func TestSudoPasswordPickerKeyboard(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	conn := &sudoPickerFileConn{sidebarSudoTestConn{fake, remote}, make(chan string, 2)}
	session.conn = conn
	if err := state.secrets.vault.Set(state.passwordName(session), "fictional-keyboard"); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoSFTP(session, session.files)
	view := openSFTPColumnPreview(t, state)
	for _, keys := range [][]string{{"Escape"}, {"Down", "Enter"}} {
		if err := view.ClickLabel(state.messages.Autofill.PickTitle); err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if err := view.Keys(key); err != nil {
				t.Fatal(err)
			}
		}
		if state.modal != modalSudoSFTP || state.sudoSFTP.picker.open || session.files.sudo {
			t.Fatal("picker keys must not dismiss or confirm the dialog")
		}
		if keys[0] == "Escape" && state.sudoSFTP.password.String() != "" {
			t.Fatal("Escape filled a password")
		}
	}
	if state.sudoSFTP.password.String() != "fictional-keyboard" {
		t.Fatal("Enter did not fill the selected identity")
	}
	if focus := view.Snapshot().Focused; focus != hitSudoSFTPPassword {
		t.Fatalf("focus after picking = %v, want password field", focus)
	}
	if err := view.Type("!"); err != nil {
		t.Fatal(err)
	}
	if state.sudoSFTP.password.String() != "fictional-keyboard!" {
		t.Fatal("typing after picking should edit the field")
	}
	state.Key(gfx.KeyEvent{Target: hitSudoSFTPPassword, Key: gfx.KeyEnter, Release: true})
	state.Key(gfx.KeyEvent{Target: hitSudoSFTPPassword, Key: gfx.KeyEnter, Repeat: true})
	if state.modal != modalSudoSFTP || session.files.sudo || len(conn.opened) != 0 {
		t.Fatal("a key release or repeat must not confirm sudo")
	}
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if !session.files.sudo || session.files.sudoPassword != "fictional-keyboard!" {
		t.Fatalf("separate confirmation failed (modal=%v, focused=%v, enabled=%v)", state.modal, view.Snapshot().Focused, session.files.sudo)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	if len(conn.opened) != 1 || <-conn.opened != "fictional-keyboard!" {
		t.Fatal("the SFTP transport should receive the edited password once")
	}
	if value, result := state.vaultSecret(state.passwordName(session)); result != vaultFound || value != "fictional-keyboard" {
		t.Fatal("editing the sudo password changed the saved login password")
	}
}

func TestSudoPasswordPickerDetachedFiles(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, source, w, _, tab, remote, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		source.conn = sidebarSudoTestConn{source.conn.(*fakeConn), remote}
		tab.syncBorrowedConnection()
		waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy })
		if err := state.secrets.vault.Set(state.passwordName(source), "fictional-files"); err != nil {
			t.Fatal(err)
		}
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach the file workspace")
		}
		view := openDetachedSFTPWorkspaceHeadless(t, state, w, 1180, 740, 1)
		clickHitID(t, view, sftpPaneSudoMode[1])
		if !w.sudoSFTPOpen || state.modal != modalNone {
			t.Fatal("the detached file window did not own its sudo dialog")
		}
		pickSudoPassword(t, view, state, source.host.Label)
		if tab.view.sudo || w.sudoSFTP.password.String() != "fictional-files" {
			t.Fatal("the selection must only fill the detached field")
		}
		if err := state.secrets.vault.Set(state.passwordName(source), "fictional-new"); err != nil {
			t.Fatal(err)
		}
		clickHitID(t, view, hitSudoSFTPEnable)
		if !w.sudoSFTPOpen || w.sudoSFTP.password.String() != "" || w.sudoSFTP.row.Error == "" || tab.view.sudo {
			t.Fatal("the detached window submitted a stale password")
		}
		pickSudoPassword(t, view, state, source.host.Label)
		clickHitID(t, view, hitSudoSFTPEnable)
		if !tab.view.sudo || tab.view.sudoPassword != "fictional-new" || source.files.sudo || w.sudoSFTPOpen {
			t.Fatal("confirmation must only elevate the originating pane")
		}
	})
}

func TestSudoPasswordPickerDetachedSidebar(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, source, fake, remote := openTestSFTP(t)
		useTestApplication(state, application)
		source.conn = sidebarSudoTestConn{fake, remote}
		if err := state.secrets.vault.Set(state.passwordName(source), "fictional-sidebar"); err != nil {
			t.Fatal(err)
		}
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("could not detach the file sidebar")
		}
		w := state.detachedPanelFor(sidePanelFiles, source.ID)
		view, err := headless.Open(w.config(420, 680, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		clickHitID(t, view, hitSFTPHeaderSudo)
		if w.sudo == nil || state.modal != modalNone {
			t.Fatal("the detached sidebar did not own its dialog")
		}
		pickSudoPassword(t, view, state, source.host.Label)
		d := w.sudo
		if d.password.String() != "fictional-sidebar" || source.files.sudo {
			t.Fatal("the sidebar did not wait for confirmation")
		}
		w.window.Close()
		w.submitSudo()
		if w.sudo != nil || d.password.String() != "" || source.files != nil && source.files.sudo {
			t.Fatal("closing the sidebar left a password or a pending elevation")
		}
	})
}

func TestSudoPasswordPickerDetachedTools(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, source, other, _, _ := openTwoSameHostSSHSessions(t)
		useTestApplication(state, application)
		fake := source.conn.(*fakeConn)
		fake.mu.Lock()
		fake.runCommand = (&remoteServer{}).run
		fake.mu.Unlock()
		conn := &archiveSudoTestConn{fakeConn: fake, calls: make(chan string, 32)}
		source.conn = conn
		other.host = state.hosts[1]
		other.HostID = other.host.ID
		other.endpoint.Host = other.host.Address
		if err := state.secrets.vault.Apply([]vault.Change{
			{Name: state.passwordName(source), Value: "fictional-source"},
			{Name: state.passwordName(other), Value: "fictional-other"},
		}); err != nil {
			t.Fatal(err)
		}
		state.activeSessionID = source.ID
		state.openRemoteToolsWindowTab(source, remoteContainers, true)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		view, err := headless.Open(w.config(), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(state.messages.SudoCommandsEnable); err != nil {
			t.Fatal(err)
		}
		state.activeSessionID = other.ID
		if w.ui.modal != modalSudoSFTP || state.modal != modalNone {
			t.Fatal("the tool window did not own its sudo dialog")
		}
		pickSudoPassword(t, view, state, source.host.Label)
		if w.ui.sudoSFTP.password.String() != "fictional-source" || source.sudoCommands || other.sudoCommands || len(conn.calls) != 0 {
			t.Fatal("the tools dialog did not fill from its original session")
		}
		clickHitID(t, view, hitSudoSFTPEnable)
		if !source.sudoCommands || source.sudoPassword != "fictional-source" || !w.session.sudoCommands ||
			other.sudoCommands || other.sudoPassword != "" || w.ui.modal != modalRemoteTools {
			t.Fatal("the tools window elevated the wrong session")
		}
		host.until(t, func() bool { return !w.ui.remote.loading })
		if _, _, passwords := conn.recorded(); len(passwords) == 0 || passwords[0] != "fictional-source" {
			t.Fatal("the privileged tools refresh did not use the original session's password")
		}
		w.act(hitRemoteSudo)
		w.act(hitRemoteSudo)
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		pickSudoPassword(t, view, state, source.host.Label)
		w.close()
		w.ui.submitSudoSFTP()
		if source.sudoCommands || w.ui.sudoSFTP.password.String() != "" || other.sudoCommands {
			t.Fatal("closing a tools window left a pending sudo request")
		}
	})
}
