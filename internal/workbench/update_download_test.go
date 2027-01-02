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
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/selfupdate"
	"motty/internal/sshconn"
	"motty/internal/update"
)

// fakeUpdateUpdater stands in for selfupdate.Updater, which would download and
// replace the running program.
type fakeUpdateUpdater struct {
	reason    selfupdate.Reason
	pkg       update.Package
	download  func(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (string, error)
	prepare   func(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (selfupdate.Staged, error)
	launch    func(staged selfupdate.Staged, quit func()) error
	downloads atomic.Int32
	prepares  atomic.Int32
	launches  atomic.Int32
}

func (fake *fakeUpdateUpdater) Support() selfupdate.Reason { return fake.reason }
func (fake *fakeUpdateUpdater) Package() update.Package    { return fake.pkg }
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

func updateNotice(state *State, action gfx.ID) (fileNotice, bool) {
	for _, item := range state.fileNotices.items {
		if item.action == action {
			return item, true
		}
	}
	return fileNotice{}, false
}

func hasNoticeTitle(state *State, title string) bool {
	for _, item := range state.fileNotices.items {
		if item.title == title {
			return true
		}
	}
	return false
}

func readyStaged() selfupdate.Staged {
	return selfupdate.Staged{Version: "9.9.9", Path: "/staged/motty"}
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
	if state.modal != modalNone {
		t.Fatal("the background download kept the update dialog open")
	}
	waitUntil(t, state, "saved package", func() bool { return state.update.run.phase == updateSaved })
	if hasNoticeTitle(state, fmt.Sprintf(m.UpdateDownloadingTitleFmt, "9.9.9")) {
		t.Fatal("a saved download left its progress notice behind")
	}
	if updater.downloads.Load() != 1 {
		t.Fatalf("the package was downloaded %d times, want 1", updater.downloads.Load())
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "the verified package" {
		t.Fatalf("saved package: %q, %v", got, err)
	}
	if state.update.run.destination != destination {
		t.Fatalf("the finished download kept %q, want %q", state.update.run.destination, destination)
	}
	notice, ok := updateNotice(state, hitUpdateSavedAction)
	if !ok || notice.title != fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9") ||
		notice.detail != fmt.Sprintf(m.UpdateDownloadedBodyFmt, destination) || notice.actionLabel != m.ActionReveal {
		t.Fatalf("the saved package notice = %+v, ok=%v", notice, ok)
	}

	// The saved package has a lasting place in the update dialog.
	state.clickLaunchSettings(hitUpdateToolbar)
	canvas, texts = paintedTexts(state)
	if !contains(texts, fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9")) ||
		!anyTextPrefix(texts, fmt.Sprintf(m.UpdateDownloadedBodyFmt, "")) {
		t.Fatalf("the update dialog does not name the saved package: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateReveal); !ok {
		t.Fatal("the update dialog cannot reveal the saved package")
	}
	state.clickUpdateDialog(hitUpdateLater)

	state.Click(hitUpdateSavedAction)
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
	waitUntil(t, state, "failed download", func() bool {
		return state.update.run.phase == updateFailed && state.modal == modalUpdateProgress
	})
	if hasNoticeTitle(state, fmt.Sprintf(m.UpdateDownloadingTitleFmt, "9.9.9")) {
		t.Fatal("the failed download left its progress notice behind")
	}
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
	if state.modal != modalNone {
		t.Fatal("the direct retry kept the failure dialog open")
	}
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

func TestUpdateInstallDownloadsInTheBackgroundThenInstallsOnRequest(t *testing.T) {
	options := testOptions(t)
	saveRequests := make(chan app.SaveFileOptions, 1)
	options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		saveRequests <- options
		return "", app.ErrCanceled
	}
	quit := make(chan struct{}, 1)
	options.Quit = func() { quit <- struct{}{} }
	launched := make(chan selfupdate.Staged, 1)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(ctx context.Context, _ *http.Client, _ update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (selfupdate.Staged, error) {
		progress(selfupdate.Progress{Done: 1024, Size: 4096})
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return selfupdate.Staged{}, ctx.Err()
		}
		phase(selfupdate.PhaseVerifying)
		return readyStaged(), nil
	}
	updater.launch = func(staged selfupdate.Staged, _ func()) error {
		launched <- staged
		return nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	m := state.messages.Tools

	canvas, texts := paintedTexts(state)
	if !contains(texts, fmt.Sprintf(m.UpdateBackgroundDescriptionFmt, update.Current)) ||
		!contains(texts, m.GeneralUpdateDownload) {
		t.Fatalf("a writable installation does not offer the background download: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateDownload); !ok {
		t.Fatal("the dialog has no download button")
	}
	state.clickUpdateDialog(hitUpdateDownload)
	if state.modal != modalNone {
		t.Fatal("starting the background download kept a modal open")
	}
	if !hasNoticeTitle(state, fmt.Sprintf(m.UpdateDownloadingTitleFmt, "9.9.9")) {
		t.Fatal("the background download did not show its progress notice")
	}
	receive(t, "download started", started)
	if updater.launches.Load() != 0 || len(quit) != 0 {
		t.Fatal("downloading installed or quit before the user asked")
	}
	waitUntil(t, state, "progress shown", func() bool {
		return state.updateProgressStatus(state.update.run, updateDownloading) != m.UpdateBackgroundDownloading
	})
	if state.updateStatusDescription() == "" || !strings.Contains(state.updateStatusDescription(), "1.0 KB / 4.0 KB") {
		t.Fatalf("settings status does not show progress: %q", state.updateStatusDescription())
	}

	// The update dialog stays usable while the background download runs.
	state.update.offer = true
	state.showNextPrompt()
	canvas, texts = paintedTexts(state)
	if !contains(texts, fmt.Sprintf(m.UpdateBackgroundProgressFmt, update.Current, fmt.Sprintf(m.UpdateDownloadingStatusFmt, "1.0 KB / 4.0 KB"))) {
		t.Fatalf("the dialog does not show background progress: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateCancelDownload); !ok {
		t.Fatal("the downloading dialog cannot cancel")
	}
	state.clickUpdateDialog(hitUpdateLater)
	if state.modal != modalNone || updater.prepares.Load() != 1 {
		t.Fatal("closing the downloading dialog cancelled or restarted the download")
	}

	close(release)
	waitUntil(t, state, "update ready", func() bool { return state.update.run.phase == updateReady })
	if hasNoticeTitle(state, fmt.Sprintf(m.UpdateDownloadingTitleFmt, "9.9.9")) {
		t.Fatal("a finished download left its progress notice behind")
	}
	if updater.launches.Load() != 0 || len(quit) != 0 {
		t.Fatal("a finished download installed without the user asking")
	}
	notice, ok := updateNotice(state, hitUpdateReadyAction)
	if !ok || notice.title != fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9") || notice.detail != m.UpdateReadyDetail ||
		notice.actionLabel != m.UpdateInstall {
		t.Fatalf("the ready notice = %+v, ok=%v", notice, ok)
	}
	if got := state.updateToolbarHint(state.update.release); got != fmt.Sprintf(m.UpdateReadyStatusFmt, "9.9.9") {
		t.Fatalf("toolbar hint = %q", got)
	}

	state.Click(hitUpdateReadyAction)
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

func TestUpdateDialogDescribesTheRpmPackageManager(t *testing.T) {
	options := testOptions(t)
	options.Quit = func() {}
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone, pkg: update.PackageRPM}
	options.Updater = updater
	asset := downloadableAsset()
	state := updateOfferState(t, options, asset)
	state.update.run = &updateRun{version: "9.9.9", asset: assetKey(asset), phase: updateReady, staged: readyStaged()}
	_, texts := paintedTexts(state)
	if !contains(texts, "install the RPM with rpm") || !contains(texts, fmt.Sprintf("You are on %s.", update.Current)) {
		t.Fatalf("the dialog does not explain the RPM package update: %q", texts)
	}
}

func TestUpdateReadyInstallAsksBeforeRestartingWithSessions(t *testing.T) {
	options := testOptions(t)
	quit := make(chan struct{}, 1)
	options.Quit = func() { quit <- struct{}{} }
	launched := make(chan selfupdate.Staged, 1)
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return readyStaged(), nil
	}
	updater.launch = func(staged selfupdate.Staged, _ func()) error {
		launched <- staged
		return nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	state.sessions = []Session{{ID: 1, phase: sshconn.PhaseConnecting}}

	state.clickUpdateDialog(hitUpdateDownload)
	waitUntil(t, state, "update ready", func() bool { return state.update.run.phase == updateReady })
	if state.modal != modalNone || updater.launches.Load() != 0 {
		t.Fatal("downloading asked about open sessions or installed")
	}
	if _, ok := updateNotice(state, hitUpdateReadyAction); !ok {
		t.Fatal("no ready notice after the download")
	}

	state.Click(hitUpdateReadyAction)
	if state.modal != modalForm || state.form.title != state.messages.Tools.UpdateConfirmTitle ||
		!strings.Contains(state.form.description, fmt.Sprintf(state.messages.Tools.UpdateConfirmDescriptionFmt, 1)) {
		t.Fatalf("ready install did not ask about the open session: modal=%v title=%q", state.modal, state.form.title)
	}
	if updater.launches.Load() != 0 {
		t.Fatal("installed before the user confirmed the disconnect")
	}
	state.Click(hitFormCancel)
	if state.modal != modalNone || updater.launches.Load() != 0 || state.update.run.phase != updateReady {
		t.Fatal("cancelling the restart warning lost the ready update or installed")
	}

	state.Click(hitUpdateReadyAction)
	state.Click(hitFormSubmit)
	waitUntil(t, state, "launcher", func() bool { return len(launched) == 1 })
	receive(t, "launcher", launched)
	waitUntil(t, state, "quit", func() bool { return len(quit) == 1 })
	receive(t, "quit", quit)
}

func TestUpdateAutoDownloadRunsAfterABackgroundCheck(t *testing.T) {
	options := testOptions(t)
	quit := make(chan struct{}, 1)
	options.Quit = func() { quit <- struct{}{} }
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return readyStaged(), nil
	}
	options.Updater = updater
	options.CheckUpdate = func(*http.Client) (update.Release, error) {
		return update.Release{
			Version: "9.9.9", URL: "https://github.com/t8y2/motty/releases/tag/v9.9.9", Asset: downloadableAsset(),
			PlatformPackageChecked: true,
		}, nil
	}
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	m := state.messages.Tools
	state.updateAutoDownload = true

	state.checkForUpdates(false)
	waitUntil(t, state, "automatic download", func() bool {
		return !state.update.checking && state.update.run.phase == updateReady
	})
	if updater.prepares.Load() != 1 {
		t.Fatalf("automatic download prepared %d times, want 1", updater.prepares.Load())
	}
	if state.modal != modalNone || updater.launches.Load() != 0 || len(quit) != 0 {
		t.Fatal("automatic download took the screen or installed without asking")
	}
	if notice, ok := updateNotice(state, hitUpdateNoticeAction); ok {
		t.Fatalf("automatic download announced an available update instead of its download: %+v", notice)
	}
	notice, ok := updateNotice(state, hitUpdateReadyAction)
	if !ok || notice.title != fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9") || notice.actionLabel != m.UpdateInstall {
		t.Fatalf("automatic download did not announce the ready update: %+v, ok=%v", notice, ok)
	}

	// A later hourly check does not download the same version again.
	state.checkForUpdates(false)
	waitUntil(t, state, "second check", func() bool { return !state.update.checking })
	if updater.prepares.Load() != 1 {
		t.Fatalf("a later check prepared the same version again: %d", updater.prepares.Load())
	}
}

func TestUpdateAutoDownloadToggleStartsAnOfferedUpdate(t *testing.T) {
	options := testOptions(t)
	options.Quit = func() {}
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return readyStaged(), nil
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	state.modal = modalNone
	m := state.messages.Tools

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsUpdates)
	_, texts := paintedTexts(state)
	if !contains(texts, m.GeneralUpdateAutoDownload) || !contains(texts, m.GeneralUpdateAutoDownloadDescription) {
		t.Fatalf("the Updates page does not offer automatic download: %q", texts)
	}
	state.Click(hitSettingsUpdateAutoDownloadToggle)
	if !state.updateAutoDownload {
		t.Fatal("the automatic download toggle did not turn on")
	}
	waitUntil(t, state, "automatic download", func() bool { return state.update.run.phase == updateReady })
	if updater.prepares.Load() != 1 {
		t.Fatalf("turning automatic download on prepared %d times, want 1", updater.prepares.Load())
	}
}

func TestUpdateDownloadIsSharedAcrossWindows(t *testing.T) {
	group := NewGroup()
	options := testOptions(t)
	options.Group = group
	quit := make(chan struct{}, 1)
	options.Quit = func() { quit <- struct{}{} }
	launched := make(chan selfupdate.Staged, 1)
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(context.Context, *http.Client, update.Release, func(selfupdate.Progress), func(selfupdate.Phase)) (selfupdate.Staged, error) {
		return readyStaged(), nil
	}
	updater.launch = func(staged selfupdate.Staged, _ func()) error {
		launched <- staged
		return nil
	}
	options.Updater = updater
	first := updateOfferState(t, options, downloadableAsset())
	second := newTestState(t, options)
	second.setLanguage(i18n.English)
	second.update.release = first.update.release
	second.update.available = true
	m := second.messages.Tools

	first.clickUpdateDialog(hitUpdateDownload)
	waitUntil(t, first, "shared update ready", func() bool { return first.update.run.phase == updateReady })
	if first.update.run != second.update.run {
		t.Fatal("windows of one process do not share the background update run")
	}
	if second.modal != modalNone || updater.prepares.Load() != 1 {
		t.Fatalf("second window modal=%v prepares=%d", second.modal, updater.prepares.Load())
	}
	if got := second.updateStatusDescription(); got != fmt.Sprintf(m.UpdateReadyStatusFmt, "9.9.9") {
		t.Fatalf("second window status = %q", got)
	}

	second.clickLaunchSettings(hitUpdateToolbar)
	canvas, texts := paintedTexts(second)
	if !contains(texts, fmt.Sprintf(m.UpdateDownloadedTitleFmt, "9.9.9")) || !contains(texts, m.UpdateInstall) {
		t.Fatalf("second window does not offer the ready update: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateInstall); !ok {
		t.Fatal("second window has no install button")
	}
	second.clickUpdateDialog(hitUpdateInstall)
	waitUntil(t, second, "install from the second window", func() bool { return len(launched) == 1 })
	receive(t, "launcher", launched)
	waitUntil(t, second, "quit", func() bool { return len(quit) == 1 })
	receive(t, "quit", quit)
}

func TestUpdateBackgroundDownloadCanBeCancelledFromTheDialog(t *testing.T) {
	options := testOptions(t)
	options.Quit = func() {}
	started := make(chan struct{}, 1)
	updater := &fakeUpdateUpdater{reason: selfupdate.ReasonNone}
	updater.prepare = func(ctx context.Context, _ *http.Client, _ update.Release, _ func(selfupdate.Progress), _ func(selfupdate.Phase)) (selfupdate.Staged, error) {
		started <- struct{}{}
		<-ctx.Done()
		return selfupdate.Staged{}, ctx.Err()
	}
	options.Updater = updater
	state := updateOfferState(t, options, downloadableAsset())
	state.clickUpdateDialog(hitUpdateDownload)
	receive(t, "download started", started)
	if state.modal != modalNone || state.update.run.phase != updateDownloading {
		t.Fatalf("download state: modal=%v phase=%v", state.modal, state.update.run.phase)
	}

	state.update.offer = true
	state.showNextPrompt()
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.Tools.UpdateCancelDownload) {
		t.Fatalf("the dialog does not offer cancel while downloading: %q", texts)
	}
	if _, ok := canvas.HitBounds(hitUpdateCancelDownload); !ok {
		t.Fatal("the cancel control is not pressable")
	}
	state.clickUpdateDialog(hitUpdateCancelDownload)
	if state.update.run.phase != updateIdle || state.modal != modalUpdate {
		t.Fatalf("cancel left phase=%v modal=%v", state.update.run.phase, state.modal)
	}
	_, texts = paintedTexts(state)
	if !contains(texts, state.messages.Tools.GeneralUpdateDownload) {
		t.Fatalf("cancelling did not offer the download again: %q", texts)
	}
	if _, ok := updateNotice(state, hitUpdateReadyAction); ok {
		t.Fatal("a cancelled download announced a ready update")
	}
	if hasNoticeTitle(state, fmt.Sprintf(state.messages.Tools.UpdateDownloadingTitleFmt, "9.9.9")) {
		t.Fatal("a cancelled download left its progress notice behind")
	}
}
