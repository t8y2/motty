package workbench

import (
	"errors"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

func TestInactiveFileNoticesUseSystemNotification(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var notes []app.Notification
	state.options.Notify = func(note app.Notification) error {
		notes = append(notes, note)
		return nil
	}

	state.fileOpenNotice(nil, "notes.txt", "Uploaded notes.txt", components.ToastSuccess)
	if len(notes) != 0 {
		t.Fatalf("active window sent notifications: %+v", notes)
	}

	state.windowInactive = true
	state.fileOpenNotice(nil, "notes.txt", "Uploaded notes.txt", components.ToastSuccess)
	state.fileOpenNotice(nil, "notes.txt", "Permission denied", components.ToastError)
	state.fileOpenNotice(&sftpWindow{owner: state}, "notes.txt", "Saved in main window", components.ToastSuccess)
	detached := &sftpWindow{owner: state, detached: true}
	state.fileOpenNotice(detached, "notes.txt", "Saved in detached window", components.ToastSuccess)
	if len(notes) != 3 || notes[0].Title != "notes.txt" || notes[0].Body != "Uploaded notes.txt" ||
		notes[1].Title != "notes.txt" || notes[1].Body != "Permission denied" ||
		notes[2].Title != "notes.txt" || notes[2].Body != "Saved in main window" {
		t.Fatalf("inactive notices = %+v", notes)
	}

	// The detached SFTP window has its own activation state: its active window
	// suppresses the mirror even while the main window is inactive, and its
	// inactive window mirrors success and failure even while the main window is active.
	state.windowInactive = false
	detached.detachedInactive = true
	state.fileOpenNotice(detached, "notes.txt", "Uploaded in detached window", components.ToastSuccess)
	state.fileOpenNotice(detached, "notes.txt", "Upload failed in detached window", components.ToastError)
	if len(notes) != 5 || notes[3].Body != "Uploaded in detached window" || notes[4].Body != "Upload failed in detached window" {
		t.Fatalf("detached window notices = %+v", notes)
	}

	// Built-in editor save results follow the standalone editor window's state,
	// not the main window's state.
	state.windowInactive = false
	state.fileWindows.windowInactive = true
	doc := &fileDocument{owner: state, name: "remote.txt", local: true, pending: "hello"}
	doc.apply(fileDocumentEvent{document: doc, saved: true, data: []byte("hello")})
	if len(notes) != 6 || notes[5].Title != "remote.txt" || notes[5].Body != state.messages.FileWindow.Saved {
		t.Fatalf("standalone save notice = %+v", notes)
	}
	doc.apply(fileDocumentEvent{document: doc, err: errors.New("disk full")})
	if len(notes) != 7 || notes[6].Title != "remote.txt" || notes[6].Body != doc.problem || doc.problem == "" {
		t.Fatalf("standalone save error notice = %+v, problem = %q", notes, doc.problem)
	}
	state.fileWindows.windowInactive = false
	state.windowInactive = true
	activeDoc := &fileDocument{owner: state, name: "active.txt", local: true, pending: "hello"}
	activeDoc.apply(fileDocumentEvent{document: activeDoc, saved: true, data: []byte("hello")})
	if len(notes) != 7 {
		t.Fatalf("active standalone editor sent notifications: %+v", notes)
	}

	state.windowInactive = true
	state.fileWindows.windowInactive = true
	state.notificationMode = terminalNotifyOff
	state.fileOpenNotice(nil, "notes.txt", "Notifications off", components.ToastSuccess)
	if len(notes) != 7 {
		t.Fatalf("disabled notifications sent: %+v", notes)
	}
	state.notificationMode = terminalNotifySystem

	state.appProtection = &applicationProtection{}
	state.appProtection.locked.Store(true)
	state.fileOpenNotice(nil, "notes.txt", "Locked", components.ToastSuccess)
	if len(notes) != 7 {
		t.Fatalf("locked app sent notifications: %+v", notes)
	}
}

func TestDetachedSFTPExternalEditSaveNoticesFollowWindowActivation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var notes []app.Notification
	state.options.Notify = func(note app.Notification) error {
		notes = append(notes, note)
		return nil
	}
	state.windowInactive = false
	detached := &sftpWindow{owner: state, detached: true, detachedInactive: true}
	view := &sftpView{detached: detached}
	session := &Session{ID: 7}
	path := "/srv/notes.txt"

	state.edits.list = []externalEdit{{id: 1, session: session.ID, view: view, remote: path, name: "notes.txt", saving: true}}
	if !state.externalEditResult(session, view, sftpclient.Result{Operation: sftpclient.OperationSaveText, Path: path}) {
		t.Fatal("successful external edit save was not consumed")
	}
	if len(notes) != 1 || notes[0].Title != "notes.txt" || notes[0].Body != view.status.text {
		t.Fatalf("detached success notice = %+v, status = %q", notes, view.status.text)
	}

	state.edits.list = []externalEdit{{id: 2, session: session.ID, view: view, remote: path, name: "notes.txt", saving: true}}
	if !state.externalEditResult(session, view, sftpclient.Result{Operation: sftpclient.OperationSaveText, Path: path, Err: errors.New("permission denied")}) {
		t.Fatal("failed external edit save was not consumed")
	}
	if len(notes) != 2 || notes[1].Title != "notes.txt" || notes[1].Body != view.errorText {
		t.Fatalf("detached failure notice = %+v, error = %q", notes, view.errorText)
	}

	// An active detached window keeps its own notice even when the main window is behind.
	state.windowInactive = true
	detached.detachedInactive = false
	state.edits.list = []externalEdit{{id: 3, session: session.ID, view: view, remote: path, name: "notes.txt", saving: true}}
	if !state.externalEditResult(session, view, sftpclient.Result{Operation: sftpclient.OperationSaveText, Path: path}) {
		t.Fatal("active detached save was not consumed")
	}
	if len(notes) != 2 {
		t.Fatalf("active detached window sent notifications: %+v", notes)
	}
}

func TestBackgroundFileSaveConflictsNotify(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var notes []app.Notification
	state.options.Notify = func(note app.Notification) error {
		notes = append(notes, note)
		return nil
	}
	doc := &fileDocument{owner: state, name: "built-in.txt"}
	detached := &sftpWindow{owner: state, detached: true}
	view := &sftpView{detached: detached}
	session := &Session{ID: 7}
	const path = "/srv/external.txt"

	conflict := func(inactive bool) {
		t.Helper()
		state.windowInactive = !inactive
		state.fileWindows.windowInactive = inactive
		detached.detachedInactive = inactive
		doc.apply(fileDocumentEvent{document: doc, err: sftpclient.ErrRemoteChanged})
		if doc.confirm != "conflict" {
			t.Fatal("built-in editor lost its conflict dialog")
		}
		state.edits.list = []externalEdit{{id: 1, session: session.ID, view: view, remote: path, name: "external.txt", saving: true}}
		if !state.externalEditResult(session, view, sftpclient.Result{
			Operation: sftpclient.OperationSaveText,
			Path:      path,
			Err:       sftpclient.ErrRemoteChanged,
		}) || !state.edits.list[0].conflicted {
			t.Fatal("external edit did not retain the conflict")
		}
	}

	conflict(false)
	if len(notes) != 0 {
		t.Fatalf("active windows sent conflict notifications: %+v", notes)
	}
	conflict(true)
	message := state.messages.FileWindow.RemoteChanged
	if len(notes) != 2 || notes[0].Title != "built-in.txt" || notes[0].Body != message ||
		notes[1].Title != "external.txt" || notes[1].Body != message {
		t.Fatalf("background conflict notifications = %+v", notes)
	}
	state.notificationMode = terminalNotifyOff
	conflict(true)
	if len(notes) != 2 {
		t.Fatalf("disabled notifications sent a save conflict: %+v", notes)
	}
}

func TestDetachedWindowsTrackActivationForFileNotices(t *testing.T) {
	state := newTestState(t, testOptions(t))

	manager := &fileWindowManager{}
	managerConfig := manager.config()
	managerConfig.OnDeactivate()
	if !manager.windowInactive {
		t.Fatal("standalone editor window deactivation was not tracked")
	}
	managerConfig.OnActivate()
	if manager.windowInactive {
		t.Fatal("standalone editor window activation was not tracked")
	}

	detached := &sftpWindow{owner: state}
	detachedConfig := detached.detachedConfig(800, 600, nil)
	detachedConfig.OnDeactivate()
	if !detached.detachedInactive {
		t.Fatal("detached SFTP window deactivation was not tracked")
	}
	detachedConfig.OnActivate()
	if detached.detachedInactive {
		t.Fatal("detached SFTP window activation was not tracked")
	}
}
