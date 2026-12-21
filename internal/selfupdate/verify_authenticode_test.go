package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"aead.dev/minisign"
	"motty/internal/update"
	"motty/internal/updatesign"
)

func TestPrepareWindowsAuthenticode(t *testing.T) {
	public, private, err := minisign.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	oldKey, oldSignature := releaseKey, windowsSignature
	t.Cleanup(func() { releaseKey, windowsSignature = oldKey, oldSignature })
	releaseKey = func() minisign.PublicKey { return public }
	body := []byte("installer")
	server := serve(t, body)
	asset := assetFor(server, body)
	asset.Name = "motty-1.2.3-setup.exe"
	asset.URL = server.URL + "/" + asset.Name
	asset.Signature, err = updatesign.Sign(private, bytes.NewReader(body), "1.2.3", asset.Name, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	const publisher = "CN=Motty, O=Example"
	invalid := errors.New("bad digest")
	policy := errors.New("publisher explicitly distrusted")
	for _, tc := range []struct {
		name, current, candidate string
		currentErr, candidateErr error
		download, accept         bool
	}{
		{"same publisher", publisher, publisher, nil, nil, true, true},
		{"unsigned current", "", "", ErrUnsigned, nil, true, true},
		{"untrusted current root", "", "", errUntrustedRoot, nil, true, true},
		{"invalid current", "", "", invalid, nil, false, false},
		{"policy failure", "", "", policy, nil, false, false},
		{"system error", "", "", syscall.EACCES, nil, false, false},
		{"empty current", "", "", nil, nil, false, false},
		{"other publisher", publisher, "CN=Motty, O=Other", nil, nil, true, false},
		{"unsigned replacement", publisher, "", nil, ErrUnsigned, true, false},
		{"untrusted replacement root", publisher, "", nil, errUntrustedRoot, true, false},
		{"invalid replacement", publisher, "", nil, invalid, true, false},
		{"missing signer", publisher, "", nil, nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &Updater{Dir: t.TempDir(), Client: server.Client(), install: Install{Kind: KindWindowsSetup, Exe: "motty.exe"}}
			var downloaded, checked bool
			windowsSignature = func(path string) (string, error) {
				if path == u.install.Exe {
					return tc.current, tc.currentErr
				}
				if filepath.Base(path) != asset.Name {
					t.Fatalf("unexpected candidate %q", path)
				}
				checked = true
				return tc.candidate, tc.candidateErr
			}
			_, err := u.Prepare(context.Background(), nil, update.Release{Version: "1.2.3", Asset: asset}, nil, func(p Phase) {
				if p == PhaseDownloading {
					downloaded = true
				}
			})
			if (err == nil) != tc.accept || downloaded != tc.download || checked != (tc.download && tc.current != "") {
				t.Fatalf("download=%v candidate=%v err=%v", downloaded, checked, err)
			}
			if !tc.accept && tc.currentErr != nil && !errors.Is(err, tc.currentErr) {
				t.Fatalf("lost original cause: %v", err)
			}
			if tc.candidateErr != nil && !errors.Is(err, tc.candidateErr) {
				t.Fatalf("lost candidate error: %v", err)
			}
		})
	}
	t.Run("release verification without a trusted current signer", func(t *testing.T) {
		bad := asset
		bad.Signature, err = updatesign.Sign(private, bytes.NewReader([]byte("other bytes")), "1.2.3", asset.Name, time.Unix(1700000000, 0))
		if err != nil {
			t.Fatal(err)
		}
		for _, cause := range []error{ErrUnsigned, errUntrustedRoot} {
			windowsSignature = func(string) (string, error) { return "", cause }
			u := &Updater{Dir: t.TempDir(), Client: server.Client(), install: Install{Kind: KindWindowsSetup, Exe: "motty.exe"}}
			_, err := u.Prepare(context.Background(), nil, update.Release{Version: "1.2.3", Asset: bad}, nil, nil)
			if !errors.Is(err, updatesign.ErrSignature) {
				t.Fatalf("current error %v: expected release signature failure, got %v", cause, err)
			}
		}
	})
}
