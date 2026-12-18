package selfupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"motty/internal/update"
)

// Exercise the real trust provider in the Windows portable update CI job.
func TestWindowsPortableAuthenticode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := context.Background()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := windowsIdentity(ctx, exe); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned Go test executable: %v", err)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	signed := filepath.Join(system, "ntoskrnl.exe")
	id, err := windowsIdentity(ctx, signed)
	if err != nil || id.Subject == "" {
		t.Fatalf("system signer: %+v, %v", id, err)
	}
	if err := verifyWindows(ctx, signed, id); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	// A feed-authenticated asset still goes through digest and publisher
	// checks. Stage a copy only, without launching it.
	prepare := func(current string, body []byte) error {
		server := serve(t, body)
		asset := assetFor(server, body)
		asset.Name = "setup.exe"
		asset.URL = server.URL + "/" + asset.Name
		asset.FeedVerified = true
		u := &Updater{Dir: t.TempDir(), Client: server.Client(), install: Install{Kind: KindWindowsSetup, Exe: current}}
		_, err := u.Prepare(ctx, nil, update.Release{Version: "1.2.3", Asset: asset}, nil, nil)
		return err
	}
	if err := prepare(signed, data); err != nil {
		t.Fatalf("trusted replacement: %v", err)
	}
	if err := prepare(exe, data); err != nil {
		t.Fatalf("unsigned current: %v", err)
	}
	data = append([]byte(nil), data...)
	data[len(data)/2] ^= 1
	if err := prepare(signed, data); err == nil || errors.Is(err, ErrUnsigned) {
		t.Fatalf("tampered replacement: %v", err)
	}
	corrupt := filepath.Join(t.TempDir(), "损坏 copy.exe")
	if err := os.WriteFile(corrupt, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{corrupt, filepath.Join(t.TempDir(), "missing.exe")} {
		if _, err := windowsIdentity(ctx, path); err == nil || errors.Is(err, ErrUnsigned) {
			t.Fatalf("%s: %v", path, err)
		}
	}
}
