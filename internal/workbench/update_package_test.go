package workbench

import (
	"net/http"
	"runtime"
	"strings"
	"testing"

	"motty/internal/selfupdate"
	"motty/internal/update"
)

func debAsset() update.Asset {
	return update.Asset{
		Name: "motty_9.9.9_amd64.deb", URL: "https://dl.motty.page/releases/v9.9.9/motty_9.9.9_amd64.deb",
		SHA256: strings.Repeat("b", 64), Size: 4096, FeedVerified: true, Format: "deb",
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
