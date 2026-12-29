package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAnRDPHostKeepsItsSharedFolder(t *testing.T) {
	want := Host{Protocol: protocolRDP, SharedFolder: "/home/me/share"}
	var got Host
	if !got.applyTransport(want.transport()) || got.SharedFolder != want.SharedFolder {
		t.Fatalf("shared folder after saving: %q, want %q", got.SharedFolder, want.SharedFolder)
	}
	if (Host{Protocol: protocolVNC, SharedFolder: "/x"}).transport().SharedFolder != "" {
		t.Error("a VNC host saved a shared folder")
	}
}

func TestASharedFolderIsADriveNamedAfterIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Projects")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	folder, ok := sharedFolderOf(Host{Protocol: protocolRDP, SharedFolder: "  " + dir + " "})
	if !ok || folder.Path != dir || folder.Name != "Projects" {
		t.Fatalf("got %+v %v, want the drive Projects at %s", folder, ok, dir)
	}

	unicode := filepath.Join(t.TempDir(), "资料")
	if err := os.Mkdir(unicode, 0o755); err != nil {
		t.Fatal(err)
	}
	if folder, ok := sharedFolderOf(Host{Protocol: protocolRDP, SharedFolder: unicode}); !ok || folder.Name != "资料" {
		t.Errorf("a folder with a non-ASCII name: %+v %v, want the drive 资料", folder, ok)
	}

	file := filepath.Join(t.TempDir(), "file.txt")
	os.WriteFile(file, nil, 0o644)
	for name, host := range map[string]Host{
		"none":     {Protocol: protocolRDP},
		"relative": {Protocol: protocolRDP, SharedFolder: "share"},
		"missing":  {Protocol: protocolRDP, SharedFolder: filepath.Join(dir, "missing")},
		"a file":   {Protocol: protocolRDP, SharedFolder: file},
		"VNC":      {Protocol: protocolVNC, SharedFolder: dir},
	} {
		if folder, ok := sharedFolderOf(host); ok {
			t.Errorf("%s: shares %+v", name, folder)
		}
	}
}

func TestASharedFolderUnderTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	os.Mkdir(filepath.Join(home, "Shared"), 0o755)
	folder, ok := sharedFolderOf(Host{Protocol: protocolRDP, SharedFolder: "~/Shared"})
	if !ok || folder.Path != filepath.Join(home, "Shared") {
		t.Errorf("got %+v %v, want %s", folder, ok, filepath.Join(home, "Shared"))
	}
}

// A host file from elsewhere must not share a folder of this computer.
func TestAnImportedHostSharesNoFolder(t *testing.T) {
	state := newTestState(t, Options{})
	var entry savedHost
	entry.ID = "imported-rdp"
	entry.Label = "Imported"
	entry.Address = "rdp.example"
	entry.savedTransport = Host{Protocol: protocolRDP, SharedFolder: "~", SharedDrives: parseDriveLetters("CD")}.transport()
	host, ok := state.hostFromCatalogEntry(entry)
	if !ok {
		t.Fatal("the entry was refused")
	}
	if host.SharedFolder != "" || host.SharedDrives != 0 {
		t.Errorf("the imported host shares %q and drives %q", host.SharedFolder, host.SharedDrives.letters())
	}
}
