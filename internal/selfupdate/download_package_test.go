package selfupdate

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aead.dev/minisign"
	"motty/internal/update"
	"motty/internal/updatesign"
)

func TestUpdaterDownloadKeepsTheVerifiedPackageForACopyThatCannotReplaceItself(t *testing.T) {
	publicKey, privateKey, err := minisign.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := releaseKey
	releaseKey = func() minisign.PublicKey { return publicKey }
	t.Cleanup(func() { releaseKey = previous })

	body := []byte("the signed update package")
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	const name = "motty-1.2.3-linux-amd64.tar.gz"
	asset := assetFor(server, body)
	asset.Name = name
	asset.URL = server.URL + "/" + name
	asset.Signature, err = updatesign.Sign(privateKey, bytes.NewReader(body), "1.2.3", name, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	release := update.Release{Version: "1.2.3", Asset: asset}

	dir := t.TempDir()
	// The package is only kept for the user, so every installation kind can
	// fetch it even though none of them can replace themselves.
	updater := &Updater{Dir: dir, reason: ReasonNotWritable}
	var phases []Phase
	var last Progress
	path, err := updater.Download(context.Background(), server.Client(), release,
		func(progress Progress) { last = progress },
		func(phase Phase) { phases = append(phases, phase) })
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	want := filepath.Join(dir, "1.2.3", name)
	if path != want {
		t.Fatalf("Download returned %q, want %q", path, want)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("downloaded package: %q, %v", got, err)
	}
	if last.Size != int64(len(body)) || last.Done != int64(len(body)) {
		t.Fatalf("last progress = %+v, want the whole package", last)
	}
	if len(phases) < 2 || phases[0] != PhaseDownloading || phases[len(phases)-1] != PhaseVerifying {
		t.Fatalf("phases = %v, want downloading then verifying", phases)
	}

	// Asking again keeps the verified file without another request.
	if again, err := updater.Download(context.Background(), server.Client(), release, nil, nil); err != nil || again != path {
		t.Fatalf("second Download = %q, %v; want %q", again, err, path)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("the server was asked %d times, want 1", got)
	}

	// A package the release key does not sign is refused before any request.
	unsigned := release
	unsigned.Asset.Signature = ""
	if _, err := updater.Download(context.Background(), server.Client(), unsigned, nil, nil); err == nil {
		t.Fatal("an unsigned package was downloaded")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("the refused package asked the server %d times, want 1", got)
	}
}

func TestSavePackageWritesBesideAndReplacesTheChosenFile(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.tar.gz")
	if err := os.WriteFile(source, []byte("the verified package"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "chosen", "motty-1.2.3-linux-amd64.tar.gz")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("an older file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SavePackage(source, destination); err != nil {
		t.Fatalf("SavePackage: %v", err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "the verified package" {
		t.Fatalf("saved package: %q, %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(destination))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(destination) {
		names := make([]string, len(entries))
		for index, entry := range entries {
			names[index] = entry.Name()
		}
		t.Fatalf("save left other files behind: %s", strings.Join(names, ", "))
	}
	// The verified file may already be the destination.
	if err := SavePackage(source, source); err != nil {
		t.Fatalf("SavePackage onto itself: %v", err)
	}
	// A destination folder that is gone is refused and the source stays intact.
	missing := filepath.Join(dir, "missing", "motty-1.2.3-linux-amd64.tar.gz")
	if err := SavePackage(source, missing); err == nil {
		t.Fatal("saved into a folder that does not exist")
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "the verified package" {
		t.Fatalf("verified package after a failed save: %q, %v", got, err)
	}
}
