package workbench

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/selfupdate"
	"motty/internal/update"
)

func debAsset() update.Asset {
	return update.Asset{
		Name: "motty_9.9.9_amd64.deb", URL: "https://dl.motty.page/releases/v9.9.9/motty_9.9.9_amd64.deb",
		SHA256: strings.Repeat("b", 64), Size: 4096, FeedVerified: true, Format: "deb",
	}
}

// rpmAsset is the third format the picker offers, for the windows that choose
// something other than the deb they are running from.
func rpmAsset() update.Asset {
	return update.Asset{
		Name: "motty-9.9.9-1.x86_64.rpm", URL: "https://dl.motty.page/releases/v9.9.9/motty-9.9.9-1.x86_64.rpm",
		SHA256: strings.Repeat("c", 64), Size: 4096, FeedVerified: true, Format: "rpm",
	}
}

func TestLinuxUpdateDialogOffersPackageFormat(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	options := testOptions(t)
	options.Quit = func() {}
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	options.Updater = updater
	checks := 0
	options.CheckUpdate = func(*http.Client) (update.Release, error) {
		checks++
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: debAsset(),
		}, nil
	}
	state := updateOfferState(t, options, debAsset())
	m := state.messages.Tools
	_, texts := paintedTexts(state)
	if !contains(texts, m.GeneralUpdatePackage) || !contains(texts, m.GeneralUpdatePackageDeb) {
		t.Fatalf("the update dialog does not offer a package format: %q", texts)
	}
	if state.selectedUpdatePackage() != update.PackageDeb || !state.canInstallUpdate() {
		t.Fatalf("initial selection = %v, can install = %v", state.selectedUpdatePackage(), state.canInstallUpdate())
	}
	if got := state.whyNoInstall(); got != "" {
		t.Fatalf("why no install for the installed format = %q", got)
	}

	state.changeUpdatePackage(update.PackageArchive)
	if got := state.selectedUpdatePackage(); got != update.PackageArchive {
		t.Fatalf("selected package = %v, want tar.gz", got)
	}
	if state.canInstallUpdate() {
		t.Fatal("a tar.gz choice was still offered for in-place installation of a DEB copy")
	}
	if got := state.whyNoInstall(); got != m.UpdateWhySelectedPackage {
		t.Fatalf("why no install for another format = %q, want %q", got, m.UpdateWhySelectedPackage)
	}
	waitUntil(t, state, "recheck after format change", func() bool { return checks == 1 && state.update.available })
	_, texts = paintedTexts(state)
	if !contains(texts, m.GeneralUpdatePackage) || !contains(texts, m.GeneralUpdatePackageTarGz) {
		t.Fatalf("the dialog does not show the chosen tar.gz format: %q", texts)
	}
	if labels := []string{state.updatePackageLabel(update.PackageDeb), state.updatePackageLabel(update.PackageRPM), state.updatePackageLabel(update.PackageArchive)}; labels[0] != m.GeneralUpdatePackageDeb || labels[1] != m.GeneralUpdatePackageRPM || labels[2] != m.GeneralUpdatePackageTarGz {
		t.Fatalf("package labels = %v", labels)
	}

	state.changeUpdatePackage(update.PackageDeb)
	waitUntil(t, state, "recheck after choosing deb", func() bool { return checks == 2 && state.update.available })
	if got := state.selectedUpdatePackage(); got != update.PackageDeb || !state.canInstallUpdate() {
		t.Fatalf("switching back to deb: selected=%v canInstall=%v", got, state.canInstallUpdate())
	}
}

func TestLinuxUpdateDialogHidesPackageFormatForAppImage(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	options := testOptions(t)
	options.Quit = func() {}
	options.Updater = &fakeUpdateUpdater{reason: selfupdate.ReasonAppImage, pkg: update.PackageArchive}
	state := updateOfferState(t, options, downloadableAsset())
	m := state.messages.Tools
	_, texts := paintedTexts(state)
	if contains(texts, m.GeneralUpdatePackage) || contains(texts, m.GeneralUpdatePackageDeb) {
		t.Fatalf("the AppImage update dialog offered a package format picker: %q", texts)
	}
}

func TestUpdateWhyNoInstallPrefersMissingAssetOverFormatMismatch(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	options := testOptions(t)
	options.Quit = func() {}
	options.Updater = &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	options.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			PlatformPackageChecked: true,
		}, nil
	}
	state := updateOfferState(t, options, debAsset())
	state.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, state, "recheck without an rpm asset", func() bool {
		return state.update.available && state.update.release.PlatformPackageChecked
	})
	m := state.messages.Tools
	if got := state.whyNoInstall(); got != m.UpdateWhyNoPackage {
		t.Fatalf("why no install with a missing asset = %q, want %q", got, m.UpdateWhyNoPackage)
	}
}

// TestUpdateDownloadBelongsToTheChosenPackage covers two windows of one process
// that choose different packages of the same release: the download belongs to
// the package it fetches, so a window offering another package neither reports
// its progress nor loses it when its own format changes.
func TestUpdateDownloadBelongsToTheChosenPackage(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	started := make(chan string, 1)
	finish := make(chan struct{})
	updater.prepare = func(ctx context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (selfupdate.Staged, error) {
		started <- release.Asset.URL
		select {
		case <-finish:
		case <-ctx.Done():
			return selfupdate.Staged{}, ctx.Err()
		}
		return readyStaged(), nil
	}

	// The feed answers with the package the window asks for: the deb window is
	// offered the deb first, and the rpm once it picks that format.
	asked := debAsset()
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Quit = func() {}
	debOptions.Updater = updater
	debOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: asked, PlatformPackageChecked: true,
		}, nil
	}
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Quit = func() {}
	archiveOptions.Updater = updater
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	deb := updateOfferState(t, debOptions, debAsset())
	archive := updateOfferState(t, archiveOptions, downloadableAsset())
	if deb.update.run != archive.update.run {
		t.Fatal("windows of one process do not share the background update run")
	}
	archive.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, archive, "the tar.gz release", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})
	m := deb.messages.Tools

	deb.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "download started", started); url != debAsset().URL {
		t.Fatalf("downloaded %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the deb download", func() bool { return deb.update.run.phase == updateDownloading })
	if got := deb.updateStatusDescription(); got != m.UpdateBackgroundDownloading {
		t.Fatalf("the downloading window status = %q", got)
	}

	// The other window offers its own package and shows nothing of this
	// download: neither its progress nor the way to cancel it.
	if got := archive.updateStatusDescription(); got != "" {
		t.Fatalf("the tar.gz window reported the deb download: %q", got)
	}
	canvas, texts := paintedTexts(archive)
	if contains(texts, m.UpdateCancelDownload) {
		t.Fatalf("the tar.gz window offers to cancel another package's download: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateDownload); !ok {
		t.Fatalf("the tar.gz window does not offer its own download: %q", texts)
	}

	// Choosing another format is this window's own choice of what to download
	// next: the deb download it started keeps running under its own package.
	asked = rpmAsset()
	deb.changeUpdatePackage(update.PackageRPM)
	waitUntil(t, deb, "the recheck after the format change", func() bool {
		return !deb.update.checking && deb.update.available &&
			deb.update.release.Asset.URL == rpmAsset().URL
	})
	if phase := deb.update.run.phase; phase != updateDownloading {
		t.Fatalf("the format change left the download in phase %v", phase)
	}
	if updater.prepares.Load() != 1 {
		t.Fatalf("the format change prepared the download %d times, want 1", updater.prepares.Load())
	}
	if got := deb.update.run.asset; got != debAsset().URL {
		t.Fatalf("the running download belongs to %q, want the deb", got)
	}

	close(finish)
	waitUntil(t, deb, "the deb ready", func() bool { return deb.update.run.phase == updateReady })
	if got := deb.update.run.asset; got != debAsset().URL {
		t.Fatalf("the finished download belongs to %q, want the deb", got)
	}
	for name, window := range map[string]*State{"the deb window": deb, "the tar.gz window": archive} {
		if got := window.updateStatusDescription(); got != "" {
			t.Fatalf("%s reports the deb package as its own: %q", name, got)
		}
	}
}

// TestUpdateAutoDownloadDoesNotReplaceAnotherPackageDownload covers a window
// with automatic download on: the package it wants is not fetched over a
// download another window started for a different package of the same release.
func TestUpdateAutoDownloadDoesNotReplaceAnotherPackageDownload(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "downloaded.bin")
	if err := os.WriteFile(source, []byte("the verified package"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "motty-9.9.9-linux-amd64.tar.gz")

	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	started := make(chan string, 1)
	finish := make(chan struct{})
	updater.download = func(ctx context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (string, error) {
		started <- release.Asset.URL
		select {
		case <-finish:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return source, nil
	}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return selfupdate.Staged{}, fmt.Errorf("an automatic download replaced another package's download")
	}
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Quit = func() {}
	archiveOptions.Updater = updater
	archiveOptions.SaveFile = func(app.SaveFileOptions) (string, error) { return destination, nil }
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Quit = func() {}
	debOptions.Updater = updater
	debOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: debAsset(), PlatformPackageChecked: true,
		}, nil
	}
	archive := updateOfferState(t, archiveOptions, downloadableAsset())
	deb := updateOfferState(t, debOptions, debAsset())
	archive.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, archive, "the tar.gz release", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})

	archive.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "tar.gz download", started); url != downloadableAsset().URL {
		t.Fatalf("downloaded %q, want the tar.gz release package", url)
	}
	waitUntil(t, archive, "the tar.gz download", func() bool { return archive.update.run.phase == updateDownloading })

	// The window running the deb installation has automatic download on; its
	// check finds its own package and leaves the tar.gz download alone.
	deb.updateAutoDownload = true
	deb.checkForUpdates(true)
	waitUntil(t, deb, "the deb check", func() bool { return !deb.update.checking && deb.update.available })
	if updater.prepares.Load() != 0 || updater.downloads.Load() != 1 {
		t.Fatalf("the automatic download started %d downloads and %d preparations", updater.downloads.Load(), updater.prepares.Load())
	}
	if phase := archive.update.run.phase; phase != updateDownloading {
		t.Fatalf("the automatic download left the tar.gz download in phase %v", phase)
	}
	if got := archive.update.run.asset; got != downloadableAsset().URL {
		t.Fatalf("the running download belongs to %q, want the tar.gz", got)
	}

	close(finish)
	waitUntil(t, archive, "the saved tar.gz", func() bool { return archive.update.run.phase == updateSaved })
}

// TestUpdateSavedPackageBelongsToTheChosenPackage covers the same two windows
// for a download that only saves the package: the saved file belongs to the
// package that was fetched, and each window keeps its own file and offer.
func TestUpdateSavedPackageBelongsToTheChosenPackage(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "downloaded.bin")
	if err := os.WriteFile(source, []byte("the verified package"), 0o600); err != nil {
		t.Fatal(err)
	}
	debDestination := filepath.Join(dir, "motty_9.9.9_amd64.deb")
	archiveDestination := filepath.Join(dir, "motty-9.9.9-linux-amd64.tar.gz")

	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNotWritable, pkg: update.PackageDeb}
	fetched := make(chan string, 2)
	updater.download = func(_ context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (string, error) {
		fetched <- release.Asset.URL
		return source, nil
	}
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Updater = updater
	debOptions.SaveFile = func(app.SaveFileOptions) (string, error) { return debDestination, nil }
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Updater = updater
	archiveOptions.SaveFile = func(app.SaveFileOptions) (string, error) { return archiveDestination, nil }
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	deb := updateOfferState(t, debOptions, debAsset())
	archive := updateOfferState(t, archiveOptions, downloadableAsset())
	archive.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, archive, "the tar.gz release", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})
	m := deb.messages.Tools

	deb.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "deb download", fetched); url != debAsset().URL {
		t.Fatalf("downloaded %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the saved deb", func() bool { return deb.update.run.phase == updateSaved })
	if got := deb.updateStatusDescription(); got != fmt.Sprintf(m.UpdateDownloadedBodyFmt, debDestination) {
		t.Fatalf("the deb window status = %q", got)
	}
	if got := archive.updateStatusDescription(); got != "" {
		t.Fatalf("the tar.gz window reported the saved deb: %q", got)
	}
	canvas, texts := paintedTexts(archive)
	if _, ok := canvas.HitBounds(hitUpdateReveal); ok {
		t.Fatalf("the tar.gz window offers to reveal another package's file: %q", texts)
	}

	// The other window downloads its own package; the two saved files stay apart.
	archive.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "tar.gz download", fetched); url != downloadableAsset().URL {
		t.Fatalf("downloaded %q, want the tar.gz release package", url)
	}
	waitUntil(t, archive, "the saved tar.gz", func() bool { return archive.update.run.phase == updateSaved })
	if got := archive.updateStatusDescription(); got != fmt.Sprintf(m.UpdateDownloadedBodyFmt, archiveDestination) {
		t.Fatalf("the tar.gz window status = %q", got)
	}
	if got := deb.updateStatusDescription(); got != "" {
		t.Fatalf("the deb window reported the saved tar.gz: %q", got)
	}
	for _, path := range []string{debDestination, archiveDestination} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "the verified package" {
			t.Fatalf("saved package %s: %q, %v", path, data, err)
		}
	}
}

// TestUpdateAutoDownloadKeepsAnotherPackagesReadyUpdate covers a window with
// automatic download on checking while another window already staged a
// different package of the same release: the staged update stays in place.
func TestUpdateAutoDownloadKeepsAnotherPackagesReadyUpdate(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	started := make(chan string, 1)
	updater.prepare = func(_ context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (selfupdate.Staged, error) {
		started <- release.Asset.URL
		return readyStaged(), nil
	}
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Quit = func() {}
	debOptions.Updater = updater
	debOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: debAsset(), PlatformPackageChecked: true,
		}, nil
	}
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Quit = func() {}
	archiveOptions.Updater = updater
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	deb := updateOfferState(t, debOptions, debAsset())
	archive := updateOfferState(t, archiveOptions, downloadableAsset())

	deb.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "the deb preparation", started); url != debAsset().URL {
		t.Fatalf("prepared %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the ready deb", func() bool { return deb.update.run.phase == updateReady })

	archive.updateAutoDownload = true
	archive.checkForUpdates(true)
	waitUntil(t, archive, "the tar.gz check", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})
	if phase := archive.update.run.phase; phase != updateReady {
		t.Fatalf("the automatic download left the ready update in phase %v", phase)
	}
	if got := archive.update.run.asset; got != debAsset().URL {
		t.Fatalf("the ready update belongs to %q, want the deb", got)
	}
	if got := updater.prepares.Load(); got != 1 {
		t.Fatalf("the automatic download prepared %d packages, want 1", got)
	}
}

// TestUpdateFormatChangeKeepsTriedVersion covers a window switching format
// after another window's automatic download already staged the release: the
// staged run and the version automatic download tried both stay, so the
// recheck does not replace the staged package.
func TestUpdateFormatChangeKeepsTriedVersion(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	started := make(chan string, 1)
	updater.prepare = func(_ context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (selfupdate.Staged, error) {
		started <- release.Asset.URL
		return readyStaged(), nil
	}
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Quit = func() {}
	debOptions.Updater = updater
	debOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: debAsset(), PlatformPackageChecked: true,
		}, nil
	}
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Quit = func() {}
	archiveOptions.Updater = updater
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	deb := updateOfferState(t, debOptions, debAsset())
	archive := updateOfferState(t, archiveOptions, downloadableAsset())

	deb.updateAutoDownload = true
	deb.checkForUpdates(true)
	waitUntil(t, deb, "the automatic deb download", func() bool {
		return deb.update.run.phase == updateDownloading && deb.update.run.asset == debAsset().URL
	})
	if url := receive(t, "the automatic deb preparation", started); url != debAsset().URL {
		t.Fatalf("prepared %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the ready deb", func() bool { return deb.update.run.phase == updateReady })
	if got := deb.update.run.autoTried; got != "9.9.9" {
		t.Fatalf("automatic download remembered %q as tried, want 9.9.9", got)
	}

	archive.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, archive, "the recheck after switching format", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})
	if phase := archive.update.run.phase; phase != updateReady {
		t.Fatalf("the format change left the ready update in phase %v", phase)
	}
	if got := archive.update.run.autoTried; got != "9.9.9" {
		t.Fatalf("the format change forgot the tried version: %q", got)
	}
	if got := updater.prepares.Load(); got != 1 {
		t.Fatalf("the format change prepared %d packages, want 1", got)
	}
}

// TestUpdateFormatChangeClearsTriedVersionAfterFailedAttempt covers a failed
// attempt that left the version marked as tried: choosing another format
// clears that mark so it cannot keep the new format from being attempted.
func TestUpdateFormatChangeClearsTriedVersionAfterFailedAttempt(t *testing.T) {
	if runtime.GOOS != "linux" || !updatePackageSelectable() {
		t.Skip("the package format picker is offered on supported Linux builds")
	}
	group := NewGroup()
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageDeb}
	attempts := make(chan string, 4)
	updater.prepare = func(_ context.Context, _ *http.Client, release update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (selfupdate.Staged, error) {
		attempts <- release.Asset.URL
		if release.Asset.URL == debAsset().URL {
			return selfupdate.Staged{}, fmt.Errorf("the deb download failed")
		}
		return readyStaged(), nil
	}
	debOptions := testOptions(t)
	debOptions.Group = group
	debOptions.Quit = func() {}
	debOptions.Updater = updater
	debOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: debAsset(), PlatformPackageChecked: true,
		}, nil
	}
	archiveOptions := testOptions(t)
	archiveOptions.Group = group
	archiveOptions.Quit = func() {}
	archiveOptions.Updater = updater
	archiveOptions.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9",
			Asset: downloadableAsset(), PlatformPackageChecked: true,
		}, nil
	}
	deb := updateOfferState(t, debOptions, debAsset())
	archive := updateOfferState(t, archiveOptions, downloadableAsset())

	// An automatic deb attempt fails and leaves the version remembered as tried.
	deb.updateAutoDownload = true
	deb.checkForUpdates(true)
	waitUntil(t, deb, "the automatic deb download", func() bool {
		return deb.update.run.phase == updateDownloading && deb.update.run.asset == debAsset().URL
	})
	if url := receive(t, "the automatic deb attempt", attempts); url != debAsset().URL {
		t.Fatalf("auto-downloaded %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the failed automatic deb", func() bool {
		run := deb.update.run
		return run.phase == updateIdle && run.autoTried == "9.9.9"
	})

	// A manual retry of the deb fails too, leaving a failed run marked tried.
	deb.clickUpdateDialog(hitUpdateDownload)
	if url := receive(t, "the manual deb attempt", attempts); url != debAsset().URL {
		t.Fatalf("downloaded %q, want the deb release package", url)
	}
	waitUntil(t, deb, "the failed manual deb", func() bool { return deb.update.run.phase == updateFailed })
	if got := deb.update.run.autoTried; got != "9.9.9" {
		t.Fatalf("the failed run remembered %q as tried, want 9.9.9", got)
	}

	// Choosing another format drops the tried mark so the new format is not
	// held back by the failed attempt.
	archive.updateAutoDownload = true
	archive.changeUpdatePackage(update.PackageArchive)
	waitUntil(t, archive, "the recheck after switching format", func() bool {
		return !archive.update.checking && archive.update.available &&
			archive.update.release.Asset.URL == downloadableAsset().URL
	})
	if got := archive.update.run.autoTried; got != "" {
		t.Fatalf("the format change kept %q as tried after a failed attempt", got)
	}
	if got := updater.prepares.Load(); got != 2 {
		t.Fatalf("the format change prepared %d packages, want 2", got)
	}
}
