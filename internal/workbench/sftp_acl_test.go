package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestNFSACLOrderedRoundTrip(t *testing.T) {
	const header = "motty-acl:11:22:33\n# file: /mnt/shared report\n"
	const entries = "D:gfdI:contractors@example.org:wax\nA::OWNER@:rwaDxtTcCy\nA:fdi:EVERYONE@:rtcy\n"
	r := parseNFSACL(header + entries)
	if r.problem != "" || encodeNFSACL(r.entries) != entries {
		t.Fatalf("ordered ACL changed: %+v", r)
	}
	for _, tail := range []string{"", "A::alice:r\nU:S:bob:w\n", "D::bob:r,another\n", "A:x:root:r\n", "A::bob:r:extra\n", "A::bob:r\nA::alice:w", "A:i:alice:r\n", "A::alice:r\ninvalid\n"} {
		if got := parseNFSACL(header + tail); got.revision != "" || len(got.entries) != 0 {
			t.Errorf("unsafe partial ACL for %q", tail)
		}
	}
}

func TestNFSACLCommandProtectsTargetAndInput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the remote command targets Linux stat and sha256sum")
	}
	dir := t.TempDir()
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "report ' $(false)")
	write(target, "A::OWNER@:rwtcy\n")
	write(filepath.Join(dir, "nfs4_getfacl"), "#!/bin/sh\ncat \"$1\"\n")
	write(filepath.Join(dir, "nfs4_setfacl"), "#!/bin/sh\n[ \"$1 $2\" = '-S -' ] || exit 1\ncat > \"$3\"\n")
	run := func(revision, data, stdin string) (string, error) {
		cmd := exec.Command("sh", "-c", nfsACLCommand(target, false, revision, data))
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	raw, err := run("", "", "")
	before := parseNFSACL(raw)
	if err != nil || before.problem != "" {
		t.Fatalf("read quoted path: %v %q", err, raw)
	}
	const next = "D:g:1000:w\nA::OWNER@:rwtcy\n"
	if _, err := run(before.revision, next, "D:g:1000:w\n"); err == nil {
		t.Fatal("accepted truncated stdin")
	}
	raw, err = run(before.revision, next, next)
	if err != nil || encodeNFSACL(parseNFSACL(raw).entries) != next {
		t.Fatalf("replace and read back: %v %q", err, raw)
	}
	write(target, "A::EVERYONE@:rtcy\n")
	if out, err := run(before.revision, next, next); err == nil || !strings.Contains(out, "error:stale") {
		t.Fatalf("missed conflicting change: %q %v", out, err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "A::EVERYONE@:rtcy\n" {
		t.Fatalf("overwrote a concurrent change: %q %v", b, err)
	}
}

type aclTestConn struct {
	*fakeConn
	writes chan string
}

func (c *aclTestConn) RunCommandInput(_ context.Context, command string, data []byte, limit int) ([]byte, error) {
	c.writes <- string(data)
	// A server may normalize the submitted rights.
	return []byte("motty-acl:1:2:4\nD:g:1000:wa\nA::OWNER@:rwatcy\n"), nil
}

func TestSFTPNFSACLDialog(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	conn := &aclTestConn{fakeConn: fake, writes: make(chan string, 2)}
	session.conn = conn
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("motty-acl:1:2:3\nA::OWNER@:rwatcy\n"), nil
	}
	fake.mu.Unlock()
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPChmod)
	driver := modalEventDriver(t, state)
	clickPaintedHit(t, driver, hitSFTPACL)
	ready := func(v *sftpView) bool { return v.acl != nil && v.acl.pending == nil }
	waitSFTP(t, state, session, ready)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitACLAdd)
	state.submitSFTPDialog(view)
	if view.acl.edit == nil || view.acl.edit.warning != nfsACEBadName {
		t.Fatal("empty principal was accepted")
	}
	view.dialogEditor2.Insert("1000")
	view.acl.edit.who = nfsGroup
	view.acl.edit.kind = "D"
	view.acl.edit.rights[strings.IndexByte(nfsRights, 'w')] = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitSFTPDialogSubmit)
	clickPaintedHit(t, driver, hitACLUp)
	if len(conn.writes) != 0 {
		t.Fatal("editing a draft wrote remote permissions")
	}
	clickPaintedHit(t, driver, hitSFTPDialogSubmit)
	waitSFTP(t, state, session, ready)
	select {
	case got := <-conn.writes:
		if got != "D:g:1000:w\nA::OWNER@:rwatcy\n" {
			t.Fatalf("wrong ACL order or rights: %q", got)
		}
	default:
		t.Fatal("no write")
	}
	if !view.acl.saved || view.acl.entries[0].rights != "wa" {
		t.Fatal("the server's actual ACL did not replace the draft")
	}
	state.clickSFTPDialog(view, hitSFTPDialogCancel)
	if view.dialog != sftpDialogNone {
		t.Fatal("returned to a stale chmod draft")
	}
}

func TestSFTPNFSACLFailurePreservesChmod(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("error:read\n"), errors.New("exit 1")
	}
	fake.mu.Unlock()
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPChmod)
	replaceSFTPDialogText(t, state, "750")
	state.Click(hitSFTPChmodRecursive)
	state.Click(hitSFTPACL)
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.acl != nil && v.acl.pending == nil })
	if view.acl.failure != nfsACLRead {
		t.Fatal("missing ACL read failure")
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if view.acl != nil || view.dialog != sftpDialogChmod || view.dialogEditor.String() != "750" || !view.chmodRecursive || view.busy {
		t.Fatal("ACL read failure lost the chmod draft or submitted it")
	}
	state.Click(hitSFTPDialogCancel)
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPChmod)
	if len(view.dialogEntries) != 2 || state.canOpenACL(view) {
		t.Fatal("multi-selection would replace only one ACL")
	}
}
