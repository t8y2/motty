package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/proxy"
	"motty/internal/i18n"
	"motty/internal/selfupdate"
	"motty/internal/update"
)

// fakeUpdateUpdater stands in for selfupdate.Updater, which would download and
// replace the running program.
type fakeUpdateUpdater struct {
	reason    selfupdate.Reason
	download  func(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (string, error)
	prepare   func(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (selfupdate.Staged, error)
	launch    func(staged selfupdate.Staged, quit func()) error
	downloads atomic.Int32
	prepares  atomic.Int32
	launches  atomic.Int32
}

func (fake *fakeUpdateUpdater) Support() selfupdate.Reason { return fake.reason }
func (fake *fakeUpdateUpdater) Package() update.Package    { return update.PackageArchive }
func (fake *fakeUpdateUpdater) TakeFailure() string        { return "" }

func (fake *fakeUpdateUpdater) Prepare(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (selfupdate.Staged, error) {
	fake.prepares.Add(1)
	if fake.prepare == nil {
		return selfupdate.Staged{}, errors.New("install was not expected")
	}
	return fake.prepare(ctx, client, release, progress, phase)
}

func (fake *fakeUpdateUpdater) Download(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (string, error) {
	fake.downloads.Add(1)
	if fake.download == nil {
		return "", errors.New("download was not expected")
	}
	return fake.download(ctx, client, release, progress, phase)
}

func (fake *fakeUpdateUpdater) Launch(staged selfupdate.Staged, quit func()) error {
	fake.launches.Add(1)
	if fake.launch == nil {
		return errors.New("launch was not expected")
	}
	return fake.launch(staged, quit)
}

func downloadableAsset() update.Asset {
	return update.Asset{
		Name: "motty-linux-amd64.tar.gz", URL: "https://dl.motty.page/releases/v9.9.9/motty-9.9.9-linux-amd64.tar.gz",
		SHA256: strings.Repeat("a", 64), Size: 4096, FeedVerified: true, Format: "tar.gz",
	}
}

func updateOfferState(t *testing.T, options Options, asset update.Asset) *State {
	t.Helper()
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.update.release = update.Release{
		Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9", Asset: asset,
	}
	state.update.available = true
	state.modal = modalUpdate
	return state
}

func anyTextPrefix(texts []string, prefix string) bool {
	for _, text := range texts {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func receive[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

func TestUpdateDownloadSavesPackageAndRevealsIt(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "downloaded.tar.gz")
	if err := os.WriteFile(source, []byte("the verified package"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "chosen", "motty-9.9.9-linux-amd64.tar.gz")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}

	options := testOptions(t)
	saveRequests := make(chan app.SaveFileOptions, 1)
	options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		saveRequests <- options
		return destination, nil
	}
	revealed := make(chan string, 1)
	options.RevealPath = func(path string) error {
		revealed <- path
		return nil
	}
	opened := make(chan string, 1)
	options.OpenURL = func(url string) error {
		opened <- url
		return nil
	}
	var quit atomic.Bool
	options.Quit = func() { quit.Store(true) }
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNotWritable}
	updater.download = func(_ context.Context, _ *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (string, error) {
		if release.Version != "9.9.9" || !release.Asset.FeedVerified {
			t.Errorf("download asked for %+v", release)
		}
		progress(selfupdate.Progress{Done: 4096, Size: 4096})
		phase(selfupdate.PhaseVerifying)
		return source, nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	m := state.messages.Tools

	canvas, texts := paintedTexts(state)
	if !contains(texts, fmt.Sprintf(m.UpdateDownloadDescriptionFmt, update.Current)) ||
		!contains(texts, m.UpdateWhyNotWritable) || !contains(texts, m.GeneralUpdateDownload) {
		t.Fatalf("the dialog does not offer an in-app download: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateDownload); !ok {
		t.Fatal("the dialog has no download button")
	}

	state.clickUpdateDialog(hitUpdateDownload)
	save := receive(t, "save dialog", saveRequests)
	if save.Title != m.GeneralUpdateDownload || save.SuggestedName != "motty-9.9.9-linux-amd64.tar.gz" || save.DefaultExtension != "gz" {
		t.Fatalf("unexpected save options: %+v", save)
	}
	if state.modal != modalUpdateProgress {
		t.Fatal("the download did not start in its progress dialog")
	}
	waitUntil(t, state, "saved package", func() bool { return state.update.run.phase == updateSaved })
	if updater.downloads.Load() != 1 {
		t.Fatalf("the package was downloaded %d times, want 1", updater.downloads.Load())
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "the verified package" {
		t.Fatalf("saved package: %q, %v", got, err)
	}

	if state.update.run.destination != destination {
		t.Fatalf("the finished dialog kept %q, want %q", state.update.run.destination, destination)
	}
	canvas, texts = paintedTexts(state)
	if !contains(texts, fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9")) ||
		!anyTextPrefix(texts, "Saved to ") ||
		!contains(texts, m.ActionReveal) {
		t.Fatalf("the finished dialog does not say where the package is: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateProgressReveal); !ok {
		t.Fatal("the finished dialog cannot reveal the package")
	}
	state.clickUpdateProgress(hitUpdateProgressReveal)
	if path := receive(t, "reveal", revealed); path != destination {
		t.Fatalf("revealed %q, want %q", path, destination)
	}
	if state.modal != modalNone || quit.Load() || len(opened) != 0 {
		t.Fatal("a saved package closed the dialog as an install or opened the browser")
	}
}

func TestUpdateDownloadCancelAtSaveDialogKeepsTheOffer(t *testing.T) {
	options := testOptions(t)
	saveRequests := make(chan app.SaveFileOptions, 1)
	options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		saveRequests <- options
		return "", app.ErrCanceled
	}
	options.OpenURL = func(url string) error {
		t.Errorf("cancel opened %s", url)
		return nil
	}
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNotWritable}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	state.clickUpdateDialog(hitUpdateDownload)
	receive(t, "save dialog", saveRequests)
	if state.modal != modalUpdate || updater.downloads.Load() != 0 {
		t.Fatal("cancelling the save dialog dismissed the update or started a download")
	}
}

func TestUpdateWithoutAnInAppPackageOpensTheReleasePage(t *testing.T) {
	for name, test := range map[string]struct {
		reason selfupdate.Reason
		asset  update.Asset
	}{
		"no package":              {reason: selfupdate.ReasonNotWritable},
		"appimage keeps its page": {reason: selfupdate.ReasonAppImage, asset: downloadableAsset()},
		"no updater":              {reason: selfupdate.ReasonNotWritable, asset: downloadableAsset()},
	} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			saveRequests := make(chan app.SaveFileOptions, 1)
			options.SaveFile = func(options app.SaveFileOptions) (string, error) {
				saveRequests <- options
				return "", app.ErrCanceled
			}
			opened := make(chan string, 1)
			options.OpenURL = func(url string) error {
				opened <- url
				return nil
			}
			if name == "no updater" {
				options.Updater = nil
			} else {
				options.Updater = &fakeUpdateUpdater{reason: test.reason}
			}
			state := updateOfferState(t, options, test.asset)
			state.clickUpdateDialog(hitUpdateDownload)
			if url := receive(t, "release page", opened); url != "https://github.com/t8y2/motty/releases/tag/v9.9.9" {
				t.Fatalf("opened %q", url)
			}
			if len(saveRequests) != 0 {
				t.Fatal("asked where to save without a package to download")
			}
			if state.modal != modalNone {
				t.Fatal("the offer dialog stayed open after opening the release page")
			}
		})
	}
}

func TestUpdateDownloadFailureRetriesDirectlyToTheSameDestination(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "downloaded.tar.gz")
	if err := os.WriteFile(source, []byte("the verified package"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "motty-9.9.9-linux-amd64.tar.gz")

	options := testOptions(t)
	saveRequests := make(chan app.SaveFileOptions, 2)
	var saveCalls atomic.Int32
	options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		saveCalls.Add(1)
		saveRequests <- options
		return destination, nil
	}
	opened := make(chan string, 1)
	options.OpenURL = func(url string) error {
		opened <- url
		return nil
	}
	options.Quit = func() {}
	clients := make(chan *http.Client, 2)
	var attempts atomic.Int32
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNotWritable}
	updater.download = func(_ context.Context, client *http.Client, _ update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (string, error) {
		clients <- client
		if attempts.Add(1) == 1 {
			return "", fmt.Errorf("lookup: %w", proxy.ErrUnavailable)
		}
		return source, nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	m := state.messages.Tools

	state.clickUpdateDialog(hitUpdateDownload)
	receive(t, "save dialog", saveRequests)
	waitUntil(t, state, "failed download", func() bool { return state.update.run.phase == updateFailed })
	if client := receive(t, "first client", clients); client != nil {
		t.Fatal("the first attempt bypassed the system proxy policy")
	}
	canvas, texts := paintedTexts(state)
	if !contains(texts, m.UpdateDownloadFailedTitle) || !contains(texts, m.GeneralUpdateDirectRetry) || !contains(texts, m.UpdateOpenPage) {
		t.Fatalf("the failed download does not offer its next steps: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateProgressDirectRetry); !ok {
		t.Fatal("the failed download has no direct retry button")
	}
	state.clickUpdateProgress(hitUpdateProgressPage)
	if url := receive(t, "release page", opened); url != state.update.release.URL {
		t.Fatalf("opened %q", url)
	}

	state.clickUpdateProgress(hitUpdateProgressDirectRetry)
	waitUntil(t, state, "saved package after retry", func() bool { return state.update.run.phase == updateSaved })
	client := receive(t, "retry client", clients)
	if client == nil || client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the retry did not stay direct")
	}
	if saveCalls.Load() != 1 || len(saveRequests) != 0 {
		t.Fatal("the retry asked where to save again")
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "the verified package" {
		t.Fatalf("saved package: %q, %v", got, err)
	}
}

func TestUpdateInstallStillHandsTheStagedReleaseToTheLauncher(t *testing.T) {
	options := testOptions(t)
	saveRequests := make(chan app.SaveFileOptions, 1)
	options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		saveRequests <- options
		return "", app.ErrCanceled
	}
	quit := make(chan struct{}, 1)
	options.Quit = func() { quit <- struct{}{} }
	launched := make(chan selfupdate.Staged, 1)
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return selfupdate.Staged{Version: "9.9.9", Path: "/staged/motty"}, nil
	}
	updater.launch = func(staged selfupdate.Staged, _ func()) error {
		launched <- staged
		return nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	m := state.messages.Tools

	canvas, texts := paintedTexts(state)
	if !contains(texts, m.UpdateInstall) || !contains(texts, fmt.Sprintf(m.UpdateInstallDescriptionFmt, update.Current)) {
		t.Fatalf("a writable installation does not offer the in-place update: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateInstall); !ok {
		t.Fatal("the dialog has no install button")
	}
	state.clickUpdateDialog(hitUpdateInstall)
	waitUntil(t, state, "launcher", func() bool { return len(launched) == 1 })
	staged := receive(t, "launcher", launched)
	if staged.Version != "9.9.9" || staged.Path != "/staged/motty" || updater.prepares.Load() != 1 || updater.downloads.Load() != 0 {
		t.Fatalf("the installer received %+v after %d prepares and %d downloads", staged, updater.prepares.Load(), updater.downloads.Load())
	}
	waitUntil(t, state, "quit", func() bool { return len(quit) == 1 })
	receive(t, "quit", quit)
	if len(saveRequests) != 0 {
		t.Fatal("installing asked where to save the package")
	}
}
