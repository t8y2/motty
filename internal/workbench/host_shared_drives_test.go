package workbench

import (
	"path/filepath"
	"runtime"
	"testing"

	"motty/internal/desktop"
)

func TestRDPDriveSelection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.chooseHostConnection(connectionRDP)
	e := &state.editor
	e.availableDrives = parseDriveLetters("CDE")
	if e.sharedDrives != 0 || e.toggleSharedDrive(hitSharedDrives.At(25)) {
		t.Fatal("unselected or unavailable drive shared")
	}
	view := openWorkbenchHeadless(t, state)
	tabTo(t, view, hitSharedDrives.At(3))
	if err := view.Keys("space"); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel("C:"); err != nil {
		t.Fatal(err)
	}
	host := e.host(1)
	if got := host.SharedDrives.letters(); got != "CD" {
		t.Fatalf("selected %q, want CD", got)
	}
	saved := savedHostFromHost(host)
	var loaded Host
	if !loaded.applyTransport(saved.savedTransport) || loaded.SharedDrives != host.SharedDrives {
		t.Fatal("selection lost on reload")
	}
	e.load(loaded)
	if e.sharedDrives != host.SharedDrives {
		t.Fatal("editor lost selection")
	}
	e.availableDrives = parseDriveLetters("C")
	if !e.toggleSharedDrive(hitSharedDrives.At(3)) {
		t.Fatal("cannot revoke disconnected drive")
	}
	changed := e.host(1)
	if changed.SharedDrives.letters() != "C" || sameSavedHost(saved, savedHostFromHost(changed)) || reusePolicyFor(host) == reusePolicyFor(changed) {
		t.Fatal("drive change not reflected in host or session policy")
	}
	e.setProtocol(protocolVNC)
	if e.host(1).SharedDrives != 0 {
		t.Fatal("shared drives carried into VNC")
	}
	e.reset()
	if e.sharedDrives != 0 {
		t.Fatal("shared drives carried into new host")
	}
}

func TestRDPDriveLetters(t *testing.T) {
	for _, bad := range []string{"*", "C:", "C;D", "CC", "DC", "d", "C\x00D", "[", "@"} {
		if parseDriveLetters(bad) != 0 {
			t.Errorf("accepted %q", bad)
		}
	}
	const all = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if got := parseDriveLetters(all).letters(); got != all {
		t.Fatalf("letters %q", got)
	}
	if (Host{Protocol: protocolVNC, SharedDrives: parseDriveLetters(all)}).transport().SharedDrives != "" {
		t.Fatal("VNC saved drives")
	}
}

func TestRDPDriveFolderOverlap(t *testing.T) {
	d := desktop.SharedFolder{Name: "D", Path: `D:\`}
	got := appendSharedFolder([]desktop.SharedFolder{d}, desktop.SharedFolder{Name: "motty", Path: `d:\`})
	if len(got) != 1 || got[0] != d {
		t.Fatalf("duplicate root: %+v", got)
	}
	got = appendSharedFolder(got, desktop.SharedFolder{Name: "d", Path: `C:\d`})
	if len(got) != 2 || got[0] != d || got[1].Name != "d-folder" || got[1].Path != `C:\d` {
		t.Fatalf("colliding directory: %+v", got)
	}
}

func TestRDPDriveRoots(t *testing.T) {
	dir := t.TempDir()
	h := Host{Protocol: protocolRDP, SharedFolder: dir}
	if runtime.GOOS == "windows" {
		root := filepath.VolumeName(dir) + `\`
		if len(root) != 3 {
			t.Skip("temporary directory has no drive letter")
		}
		h.SharedDrives = parseDriveLetters(root[:1])
		if got := sharedFoldersOf(h); len(got) != 2 || got[0].Name != root[:1] || got[0].Path != root || got[1].Path != dir {
			t.Fatalf("drive and folder: %+v", got)
		}
		h.SharedFolder = root
		if got := sharedFoldersOf(h); len(got) != 1 || got[0].Name != root[:1] {
			t.Fatalf("same drive twice: %+v", got)
		}
	} else {
		h.SharedDrives = parseDriveLetters("CD")
		if got := sharedFoldersOf(h); len(got) != 1 || got[0].Path != dir {
			t.Fatalf("missing drives affected folder: %+v", got)
		}
	}
	h.Protocol = protocolVNC
	if got := sharedFoldersOf(h); len(got) != 0 {
		t.Fatalf("VNC shares: %+v", got)
	}
}
