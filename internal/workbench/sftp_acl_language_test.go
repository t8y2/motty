package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"motty/internal/i18n"
)

func TestACLValidationWarningFollowsLanguage(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.setLanguage(i18n.English)
	conn := &aclTestConn{fakeConn: fake, writes: make(chan string, 1)}
	session.conn = conn
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("motty-acl:1:2:3\nA::OWNER@:rwatcy\n"), nil
	}
	fake.mu.Unlock()
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPChmod)
	state.Click(hitSFTPACL)
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.acl != nil && v.acl.pending == nil })
	driver := modalEventDriverSize(t, state, 1400, 900)
	painted := func() string {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, run := range driver.Snapshot().Texts {
			b.WriteString(run.Value)
		}
		return strings.Join(strings.Fields(b.String()), "")
	}
	contains := func(text, label string) bool {
		return strings.Contains(text, strings.Join(strings.Fields(label), ""))
	}
	clickPaintedHit(t, driver, hitACLAdd)
	edit := view.acl.edit
	check := func(warning func(i18n.ACLMessages) string) {
		t.Helper()
		state.submitSFTPDialog(view)
		english := warning(state.messages.ACL)
		if !contains(painted(), english) {
			t.Fatalf("missing English warning %q", english)
		}
		draft, name := *edit, view.dialogEditor2.String()
		selection := &view.dialogErrorSelection
		selection.SelectAll()
		if selection.Text() != english {
			t.Fatalf("selected %q, want %q", selection.Text(), english)
		}
		for _, language := range []i18n.Language{i18n.Russian, i18n.Chinese} {
			state.setLanguage(language)
			text, want := painted(), warning(i18n.For(language).ACL)
			if !contains(text, want) || contains(text, english) {
				t.Errorf("want %q instead of %q after switching to %s", want, english, language)
			}
			if selection.Has() {
				t.Errorf("stale selection in translated warning: %q", selection.Text())
			}
			if view.acl.edit != edit || *edit != draft || view.dialogEditor2.String() != name {
				t.Fatal("language change lost the draft")
			}
			state.setLanguage(i18n.English)
		}
	}
	check(func(m i18n.ACLMessages) string { return m.BadName })
	view.dialogEditor2.Insert("1000")
	check(func(m i18n.ACLMessages) string { return m.BadRights })
	edit.rights[0] = true
	edit.flags[2] = true // One level without file or directory inheritance.
	check(func(m i18n.ACLMessages) string { return m.BadFlags })
	edit.flags[2] = false
	state.submitSFTPDialog(view)
	if contains(painted(), state.messages.ACL.BadFlags) || view.acl.edit != nil || len(view.acl.entries) != 2 {
		t.Fatal("corrected rule did not return to the list without a warning")
	}
	clickPaintedHit(t, driver, hitACLAdd)
	state.submitSFTPDialog(view)
	state.Click(hitSFTPDialogCancel)
	state.Click(hitACLAdd)
	if contains(painted(), state.messages.ACL.BadName) || view.acl.edit == nil || view.acl.pending != nil || len(conn.writes) != 0 || encodeNFSACL(view.acl.original) != "A::OWNER@:rwatcy\n" {
		t.Fatal("cancel retained a warning or submitted remote permissions")
	}
}

func TestACLOperationErrorsFollowLanguage(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.setLanguage(i18n.English)
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("error:read\n"), errors.New("exit 1")
	}
	fake.mu.Unlock()
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPChmod)
	state.Click(hitSFTPACL)
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.acl != nil && v.acl.pending == nil })
	driver := modalEventDriverSize(t, state, 1400, 900)
	check := func(want string) {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		view.dialogErrorSelection.SelectAll()
		if got := view.dialogErrorSelection.Text(); got != want {
			t.Errorf("displayed ACL problem = %q, want %q", got, want)
		}
	}
	check(state.messages.ACL.Read)
	state.setLanguage(i18n.Russian)
	check(state.messages.ACL.Read)
	// A changed target must not start another read.
	view.acl.target += ".moved"
	state.runACL(view, false)
	state.setLanguage(i18n.Chinese)
	check(state.messages.SFTPUnavailable)
}

func TestACLReadErrorSurvivesLanguageChange(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.setLanguage(i18n.English)
	// Even a server message identical to a local warning is opaque.
	detail := state.messages.ACL.BadRights
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return nil, errors.New(detail)
	}
	fake.mu.Unlock()
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPChmod)
	state.Click(hitSFTPACL)
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.acl != nil && v.acl.pending == nil })
	driver := modalEventDriver(t, state)
	view.dialogErrorSelection.SelectAll()
	state.setLanguage(i18n.Russian)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := view.dialogErrorSelection.Text(); got != detail {
		t.Fatalf("selection changed on an untranslated server error: %q", got)
	}
	for _, run := range driver.Snapshot().Texts {
		if run.Value == detail {
			return
		}
	}
	t.Fatalf("missing original server detail %q", detail)
}
