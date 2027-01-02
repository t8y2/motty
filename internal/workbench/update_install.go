package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/netclient"
	"motty/internal/selfupdate"
	"motty/internal/update"
)

// Updater replaces the running program with a release, or downloads the
// package for a user who has to install it. selfupdate.Updater is the real
// one; the window needs only this, so a test can stand in for it.
type Updater interface {
	// Support says whether this installation can update itself, and if not why.
	Support() selfupdate.Reason
	Package() update.Package
	// Prepare downloads the release's package and checks it; it changes nothing.
	Prepare(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (selfupdate.Staged, error)
	// Download downloads the release's package and checks it, returning the
	// verified file for an installation that cannot replace itself. It changes
	// nothing.
	Download(ctx context.Context, client *http.Client, release update.Release, progress func(selfupdate.Progress), phase func(selfupdate.Phase)) (string, error)
	// Launch stages the release and starts the helper that replaces the program
	// once this process has quit. It copies the new application and checks its
	// signature, so it must run off the window's thread; quit is called when the
	// helper is running, and the caller quits as soon as Launch returns.
	Launch(staged selfupdate.Staged, quit func()) error
	// TakeFailure is why the last update did not finish, if it did not, and forgets it.
	TakeFailure() string
}

type updatePhase uint8

const (
	updateIdle updatePhase = iota
	// updateDownloading is a background download receiving the package.
	updateDownloading
	// updateVerifying covers the checks and the work that turns the download
	// into an application: applying a delta patch, or unpacking and checking
	// the archive. A package kept for the user is checked and copied to the
	// destination they chose in the same step.
	updateVerifying
	// updateInstalling is the step that copies the new application beside the
	// installation and starts the helper replacing it. Nothing after this can
	// be cancelled: the helper is about to run.
	updateInstalling
	updateRestarting
	// updateReady is a checked update staged in the updater's directory, ready
	// to be installed and restarted on the user's word.
	updateReady
	// updateSaved is the end of a download-only attempt: the package is saved at
	// the destination the user chose.
	updateSaved
	updateFailed
)

// updateRun is the process's update download and installation. Windows of one
// process share it through their Group; a standalone window owns one of its
// own. A download keeps running while the user works in any window, and a
// finished one can be installed from whichever window is open.
type updateRun struct {
	version string
	// asset names the package the run works on: windows of one process can
	// choose different Linux packages of the same release, so a download
	// belongs to the file it fetches, not to the version alone.
	asset string
	// download is true when the package is only saved; otherwise the attempt
	// prepares an installation.
	download    bool
	destination string // where a download-only attempt saves the package
	staged      selfupdate.Staged
	phase       updatePhase
	progress    selfupdate.Progress
	// failure is what to show the user: the system's refusal is explained
	// rather than quoted, since the same sentence covers a missing ticket and
	// a machine that cannot reach Apple.
	failure string
	err     error
	cancel  context.CancelFunc
	// serial tells an answer from a cancelled attempt from the current one.
	serial int
	// auto is true when the automatic-download setting started this attempt;
	// its failures stay quiet and leave the usual update controls in place.
	auto bool
	// autoTried remembers the version automatic download last attempted, so a
	// failed automatic attempt is not repeated by every hourly check.
	autoTried string
	text      struct {
		done, size int64
		line       string
	}
}

var (
	hitUpdateInstall             = tree.ID(launchHits, "update-install")
	hitUpdateCancelDownload      = tree.ID(launchHits, "update-cancel-download")
	hitUpdateReveal              = tree.ID(launchHits, "update-reveal")
	hitUpdateProgressDimiss      = tree.ID(launchHits, "update-progress-dismiss")
	hitUpdateProgressCancel      = tree.ID(launchHits, "update-progress-cancel")
	hitUpdateProgressDirectRetry = tree.ID(launchHits, "update-progress-direct-retry")
	hitUpdateProgressPage        = tree.ID(launchHits, "update-progress-page")
)

// currentUpdateRun is the run shared by this process, or this window's own
// when it has no Group.
func (state *State) currentUpdateRun() *updateRun {
	if state.update.run == nil {
		state.update.run = &updateRun{}
	}
	return state.update.run
}

// updateWindows lists the open windows whose state shares this update run.
func (state *State) updateWindows() []*State {
	if state.options.Group != nil {
		return state.options.Group.updateWindows()
	}
	return []*State{state}
}

// dismissUpdateFailureDialogs closes a failure dialog left in any window when
// the failed attempt is forgotten or replaced, and forgets any waiting offer.
func (state *State) dismissUpdateFailureDialogs() {
	for _, member := range state.updateWindows() {
		if member.modal == modalUpdateProgress {
			member.modal = modalNone
		}
		member.update.failureOffer = false
	}
}

// dismissUpdateDownloadNotice takes down the "downloading" notice once the
// background download has finished, failed or been cancelled in any window.
func (state *State) dismissUpdateDownloadNotice(version string) {
	if version == "" {
		return
	}
	title := fmt.Sprintf(state.messages.Tools.UpdateDownloadingTitleFmt, version)
	for _, member := range state.updateWindows() {
		member.fileNotices.dismissTitle(title)
	}
}

// reset clears the run but keeps its serial (so late answers are forgotten) and
// the version automatic download already tried.
func (state *State) clearUpdateRun() {
	run := state.currentUpdateRun()
	version := run.version
	if run.phase == updateFailed {
		state.dismissUpdateFailureDialogs()
	}
	if run.cancel != nil {
		run.cancel()
		run.cancel = nil
	}
	run.serial++
	*run = updateRun{serial: run.serial, autoTried: run.autoTried}
	state.dismissUpdateDownloadNotice(version)
	state.update.failureOffer = false
	state.invalidateOtherUpdateWindows()
}

func (run *updateRun) busy() bool {
	return run.phase == updateDownloading || run.phase == updateVerifying
}

// assetKey names the package a release offers. Windows of one process can pick
// different Linux packages of the same release, so a download belongs to the
// package it fetches rather than to the version alone.
func assetKey(asset update.Asset) string {
	return asset.URL
}

// matches reports whether the run works on the package the release offers. A
// window whose own package differs neither shows this run's progress nor uses
// its result: the two files are different packages of the same version.
func (run *updateRun) matches(release update.Release) bool {
	return run != nil && run.version == release.Version && run.asset == assetKey(release.Asset)
}

// covers reports whether the run holds this release's download or its result,
// so a second window's check does not announce what is already being handled.
func (run *updateRun) covers(release update.Release) bool {
	if !run.matches(release) {
		return false
	}
	switch run.phase {
	case updateDownloading, updateVerifying, updateReady, updateSaved:
		return true
	}
	return false
}

// progressLine is the amount downloaded, cached until the next report so the
// paint path does not format every frame.
func (run *updateRun) progressLine() string {
	progress := run.progress
	if progress.Done == 0 && progress.Size == 0 {
		return ""
	}
	if run.text.done != progress.Done || run.text.size != progress.Size {
		run.text.done, run.text.size = progress.Done, progress.Size
		run.text.line = formatBytes(progress.Done)
		if progress.Size > 0 {
			run.text.line += " / " + formatBytes(progress.Size)
		}
	}
	return run.text.line
}

// supportsInPlaceUpdate reports whether this installation can replace itself,
// regardless of whether a newer release has been found yet.
func (state *State) supportsInPlaceUpdate() bool {
	return state.options.Updater != nil && state.options.Quit != nil &&
		state.options.Updater.Support() == selfupdate.ReasonNone
}

// offerUpdatePackageChoice reports whether the dialog offers the Linux package
// format picker. AppImage cannot download any of the offered packages, so a
// picker there would only trigger meaningless rechecks.
func (state *State) offerUpdatePackageChoice() bool {
	return state.options.Updater != nil && updatePackageSelectable() &&
		state.options.Updater.Support() != selfupdate.ReasonAppImage
}

// canInstallUpdate reports whether the offered release can replace this program.
func (state *State) canInstallUpdate() bool {
	return state.update.available && state.supportsInPlaceUpdate() &&
		state.selectedUpdatePackage() == state.options.Updater.Package() &&
		state.update.release.Asset.Has() && state.update.release.Asset.Signed()
}

// canDownloadUpdate reports whether the offered release has a signed package
// this build can fetch inside the app. Every installation that cannot replace
// itself is covered, except an AppImage: the package the feed names for Linux
// is the tar.gz archive, not the AppImage file the running copy needs, so that
// one keeps the release page.
func (state *State) canDownloadUpdate() bool {
	if !state.update.available || state.options.Updater == nil {
		return false
	}
	if state.options.Updater.Support() == selfupdate.ReasonAppImage {
		return false
	}
	return state.update.release.Asset.Has() && state.update.release.Asset.Signed()
}

// whyNoInstall says in words why the offered release has to be downloaded by
// hand, or "" when nothing needs saying (it can be installed, or this build has
// no updater at all).
func (state *State) whyNoInstall() string {
	if state.options.Updater == nil || state.options.Quit == nil {
		return ""
	}
	m := state.messages.Tools
	switch state.options.Updater.Support() {
	case selfupdate.ReasonNotUserInstall:
		return m.UpdateWhyNotUserInstall
	case selfupdate.ReasonNotWritable:
		return m.UpdateWhyNotWritable
	case selfupdate.ReasonTranslocated:
		return m.UpdateWhyTranslocated
	case selfupdate.ReasonSystemInstall:
		return m.UpdateWhySystemInstall
	case selfupdate.ReasonAuthorizationUnavailable:
		return m.UpdateWhyNoPolkit
	case selfupdate.ReasonAppImage:
		return m.UpdateWhyAppImage
	}
	if !state.update.release.Asset.Has() {
		if state.update.release.PlatformPackageChecked {
			return m.UpdateWhyNoPackage
		}
		if state.selectedUpdatePackage() != state.options.Updater.Package() {
			return m.UpdateWhySelectedPackage
		}
		return m.UpdateWhyPackageUnknown
	}
	if !state.update.release.Asset.Signed() {
		return m.UpdateWhyUnsigned
	}
	if state.selectedUpdatePackage() != state.options.Updater.Package() {
		return m.UpdateWhySelectedPackage
	}
	return ""
}

// maybeAutoDownloadUpdate starts a background download after a check found an
// update, or when the setting was just turned on. It returns true when this
// call started one.
func (state *State) maybeAutoDownloadUpdate() bool {
	if !state.updateAutoDownload || !state.update.available || !state.canInstallUpdate() {
		return false
	}
	run := state.currentUpdateRun()
	release := state.update.release
	version := release.Version
	if version == state.update.skipped || run.autoTried == version {
		return false
	}
	// Work already under way or a finished result keeps the run whichever
	// package it belongs to: an automatic download never replaces a download,
	// a ready update or an installation that a window, or the user, asked for.
	switch run.phase {
	case updateDownloading, updateVerifying, updateInstalling, updateRestarting, updateReady, updateSaved:
		return false
	}
	if run.matches(release) && run.phase == updateFailed {
		return false
	}
	run.autoTried = version
	state.startUpdateDownload(false, "", true)
	return true
}

// askInstall asks before restarting when sessions would be lost, and installs
// the already downloaded update. Downloading no longer asks: the warning belongs
// to the restart it actually causes.
func (state *State) askInstall() {
	run := state.currentUpdateRun()
	if run.phase != updateReady || !state.supportsInPlaceUpdate() {
		return
	}
	count := state.liveSessionCount()
	if state.options.Group != nil {
		count = state.options.Group.liveSessionCount()
	}
	if count == 0 {
		state.startInstall()
		return
	}
	m := state.messages.Tools
	returnTo := state.modal
	state.openForm(formDialog{
		title: m.UpdateConfirmTitle, description: fmt.Sprintf(m.UpdateConfirmDescriptionFmt, count),
		submit: m.UpdateConfirmSubmit, danger: true,
		run: func(state *State, _ *formDialog) string {
			state.startInstall()
			return ""
		},
		cancel: func(state *State) { state.modal = returnTo },
	})
}

// startInstall hands the staged release to the installer, which replaces the
// application once this process quits. Nothing here downloads again.
func (state *State) startInstall() {
	run := state.currentUpdateRun()
	if run.phase != updateReady || !state.supportsInPlaceUpdate() {
		return
	}
	updater := state.options.Updater
	staged := run.staged
	run.serial++
	serial := run.serial
	run.phase = updateInstalling
	run.download = false
	run.destination = ""
	run.progress = selfupdate.Progress{}
	run.err, run.failure = nil, ""
	run.cancel = nil
	state.update.failureOffer = false
	state.modal = modalUpdateProgress
	state.invalidateOtherUpdateWindows()
	go func() {
		// The installer asks for the application to quit once the helper that
		// replaces it is running. The quit is finishInstall's, on the window's
		// thread, and Launch returns right after the helper starts, so the
		// application still quits right after that request.
		err := updater.Launch(staged, func() {})
		state.postUpdate(func(target *State) { target.finishInstall(serial, err) })
	}()
}

func updateFailureText(state *State, err error) string {
	failure := strings.TrimPrefix(err.Error(), "selfupdate: ")
	if errors.Is(err, selfupdate.ErrNotAccepted) {
		failure = state.messages.Tools.UpdateBlockedBySystem
	} else if errors.Is(err, update.ErrInterrupted) {
		failure = state.messages.Tools.UpdateDownloadInterrupted
	}
	return failure
}

// finishInstall ends an installation attempt: success saves and quits so the
// replacement can run; failure stays in the modal with the system's answer.
func (state *State) finishInstall(serial int, err error) {
	run := state.currentUpdateRun()
	if run.serial != serial || run.phase != updateInstalling {
		return
	}
	if err != nil {
		run.phase, run.err = updateFailed, err
		run.failure = updateFailureText(state, err)
		run.cancel = nil
		state.invalidateOtherUpdateWindows()
		if state.modal != modalUpdateProgress {
			if state.modal == modalNone {
				state.modal = modalUpdateProgress
			} else {
				state.update.failureOffer = true
			}
		}
		return
	}
	run.phase = updateRestarting
	run.cancel = nil
	state.invalidateOtherUpdateWindows()
	state.save()
	state.options.Quit()
}

// askDownloadUpdate asks where to keep the update package and downloads it
// there in the background. Cancelling the save dialog leaves the update dialog
// where it was.
func (state *State) askDownloadUpdate() {
	m := state.messages.Tools
	name := state.update.release.Asset.FileName()
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title:            m.GeneralUpdateDownload,
		SuggestedName:    name,
		DefaultExtension: strings.TrimPrefix(filepath.Ext(name), "."),
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showFileSaveFailure(m.GeneralUpdateDownload, err)
		return
	}
	state.startUpdateDownload(true, path, false)
	state.closeModal()
	state.showNextPrompt()
}

// startUpdateDownload starts a download on a goroutine without taking the
// window: the user keeps working, the update dialog and settings page show its
// progress, and a finished one is offered for install. Everything the goroutine
// reports goes through postUpdate, so the shared state is only touched on the
// window's thread.
func (state *State) startUpdateDownload(download bool, destination string, auto bool) {
	if !state.update.available || state.options.Updater == nil {
		return
	}
	if download {
		if !state.canDownloadUpdate() || destination == "" {
			return
		}
	} else if !state.canInstallUpdate() {
		return
	}
	run := state.currentUpdateRun()
	release := state.update.release
	version := release.Version
	switch run.phase {
	case updateDownloading, updateVerifying:
		if run.matches(release) && run.download == download && (!download || run.destination == destination) {
			return
		}
	case updateReady:
		if run.matches(release) && !download {
			return
		}
	case updateSaved:
		if run.matches(release) && download && run.destination == destination {
			return
		}
	case updateInstalling, updateRestarting:
		return
	}
	if run.phase == updateFailed {
		state.dismissUpdateFailureDialogs()
	}
	if run.cancel != nil {
		run.cancel()
		run.cancel = nil
	}
	serial := run.serial + 1
	autoTried := run.autoTried
	if auto {
		autoTried = version
	}
	*run = updateRun{
		version: version, asset: assetKey(release.Asset), download: download,
		destination: destination, auto: auto, phase: updateDownloading,
		serial: serial, autoTried: autoTried,
	}
	ctx, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	updater := state.options.Updater
	var client *http.Client
	if state.update.direct {
		client = netclient.DirectClient(0)
	}
	if !auto {
		state.fileNotices.show(fmt.Sprintf(state.messages.Tools.UpdateDownloadingTitleFmt, version), "", components.ToastInfo)
	}
	state.invalidateOtherUpdateWindows()
	report := func(progress selfupdate.Progress) {
		state.postUpdate(func(target *State) {
			shared := target.currentUpdateRun()
			if shared.serial == serial {
				shared.progress = progress
				target.invalidateOtherUpdateWindows()
			}
		})
	}
	phases := func(phase selfupdate.Phase) {
		state.postUpdate(func(target *State) {
			shared := target.currentUpdateRun()
			if shared.serial == serial && shared.phase != updateFailed {
				shared.phase = updateDownloading
				if phase == selfupdate.PhaseVerifying {
					shared.phase = updateVerifying
				}
				target.invalidateOtherUpdateWindows()
			}
		})
	}
	go func() {
		var err error
		if download {
			var path string
			if path, err = updater.Download(ctx, client, release, report, phases); err == nil {
				if ctx.Err() != nil {
					return
				}
				err = selfupdate.SavePackage(path, destination)
			}
		} else {
			var staged selfupdate.Staged
			if staged, err = updater.Prepare(ctx, client, release, report, phases); err == nil {
				if ctx.Err() != nil {
					return
				}
				state.postUpdate(func(target *State) { target.finishUpdateDownload(serial, staged, nil) })
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		state.postUpdate(func(target *State) { target.finishUpdateDownload(serial, selfupdate.Staged{}, err) })
	}()
}

// finishUpdateDownload records a finished background download. An automatic
// failure stays quiet; one the user asked for shows the failure dialog with its
// retry and release-page choices. A finished download announces what is ready,
// while the update controls keep the lasting place to find it again.
func (state *State) finishUpdateDownload(serial int, staged selfupdate.Staged, err error) {
	run := state.currentUpdateRun()
	if run.serial != serial || !run.busy() {
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	if run.cancel != nil {
		run.cancel()
		run.cancel = nil
	}
	version, download, destination, auto := run.version, run.download, run.destination, run.auto
	state.dismissUpdateDownloadNotice(version)
	if err != nil {
		if auto {
			state.clearUpdateRun()
			return
		}
		run.phase = updateFailed
		run.err = err
		run.failure = updateFailureText(state, err)
		state.invalidateOtherUpdateWindows()
		if state.modal == modalNone {
			state.modal = modalUpdateProgress
		} else if state.modal != modalUpdateProgress {
			state.update.failureOffer = true
		}
		return
	}
	state.update.failureOffer = false
	if download {
		run.phase = updateSaved
		run.staged = selfupdate.Staged{}
		state.announceSavedUpdate(version, destination)
	} else {
		run.phase = updateReady
		run.staged = staged
		state.announceReadyUpdate(version)
	}
	state.invalidateOtherUpdateWindows()
}

// cancelUpdateDownload stops a background download and leaves the update
// available to start again.
func (state *State) cancelUpdateDownload() {
	run := state.currentUpdateRun()
	if !run.busy() {
		return
	}
	state.clearUpdateRun()
}

func (state *State) announceReadyUpdate(version string) {
	m := state.messages.Tools
	state.fileNotices.showAction(fileNotice{
		title: fmt.Sprintf(m.UpdateDownloadedTitleFmt, version), detail: m.UpdateReadyDetail,
		kind: components.ToastInfo, action: hitUpdateReadyAction, actionLabel: m.UpdateInstall,
	})
}

func (state *State) announceSavedUpdate(version, destination string) {
	m := state.messages.Tools
	state.fileNotices.showAction(fileNotice{
		title: fmt.Sprintf(m.UpdateDownloadedTitleFmt, version), detail: fmt.Sprintf(m.UpdateDownloadedBodyFmt, destination),
		kind: components.ToastInfo, action: hitUpdateSavedAction, actionLabel: m.ActionReveal,
	})
}

// revealUpdateSaved opens the folder holding the saved package.
func (state *State) revealUpdateSaved() {
	run := state.currentUpdateRun()
	if run.phase != updateSaved || run.destination == "" {
		return
	}
	m := state.messages.Tools
	state.revealLocalPath(run.destination, m.ActionReveal, m.ActionRevealFailed, m.ActionRevealMissing)
}

// updateProgressStatus is the line the update dialog and settings row show
// while a background download runs.
func (state *State) updateProgressStatus(run *updateRun, phase updatePhase) string {
	m := state.messages.Tools
	if phase == updateVerifying {
		return m.UpdateVerifying
	}
	if line := run.progressLine(); line != "" {
		return fmt.Sprintf(m.UpdateDownloadingStatusFmt, line)
	}
	return m.UpdateBackgroundDownloading
}

// postUpdate posts work that touches the shared update run to this window's
// thread, or to another open window's when this one closed while a download was
// still running.
func (state *State) postUpdate(fn func(*State)) bool {
	if state.aiPost(fn) {
		return true
	}
	if group := state.options.Group; group != nil {
		for _, member := range group.updateWindows() {
			if member.aiPost(fn) {
				return true
			}
		}
	}
	return false
}

// invalidateOtherUpdateWindows asks the other windows of the process to repaint
// when the shared update state changed.
func (state *State) invalidateOtherUpdateWindows() {
	group := state.options.Group
	if group == nil {
		return
	}
	for _, member := range group.updateWindows() {
		if member != state && member.options.Invalidate != nil {
			member.options.Invalidate()
		}
	}
}

// updateStatusDescription is the updates settings row while the offered release
// is being downloaded or is ready, or "" when the check's own outcome applies.
func (state *State) updateStatusDescription() string {
	if !state.update.available {
		return ""
	}
	run := state.currentUpdateRun()
	version := state.update.release.Version
	if !run.matches(state.update.release) {
		return ""
	}
	m := state.messages.Tools
	switch run.phase {
	case updateDownloading, updateVerifying:
		return state.updateProgressStatus(run, run.phase)
	case updateReady:
		if state.supportsInPlaceUpdate() {
			return fmt.Sprintf(m.UpdateReadyStatusFmt, version)
		}
	case updateSaved:
		return fmt.Sprintf(m.UpdateDownloadedBodyFmt, run.destination)
	}
	return ""
}

// updateToolbarHint describes the update button's action and state.
func (state *State) updateToolbarHint(release update.Release) string {
	m := state.messages.Tools
	run := state.currentUpdateRun()
	if state.update.available && run.matches(release) {
		switch run.phase {
		case updateDownloading, updateVerifying:
			return fmt.Sprintf(m.UpdateDownloadingTitleFmt, release.Version)
		case updateReady:
			return fmt.Sprintf(m.UpdateReadyStatusFmt, release.Version)
		case updateSaved:
			return fmt.Sprintf(m.UpdateDownloadedBodyFmt, run.destination)
		}
	}
	return fmt.Sprintf(m.UpdateAvailableFmt, release.Version)
}

func (state *State) clickUpdateProgress(id gfx.ID) {
	run := state.currentUpdateRun()
	switch id {
	case hitUpdateProgressCancel, hitUpdateProgressDimiss:
		if run.phase == updateFailed {
			state.closeUpdateFailure()
		}
	case hitUpdateProgressDirectRetry:
		if run.phase == updateFailed && netclient.IsProxyFailure(run.err) {
			state.update.direct = true
			download, destination := run.download, run.destination
			state.closeModal()
			state.startUpdateDownload(download, destination, false)
			state.showNextPrompt()
		}
	case hitUpdateProgressPage:
		if run.phase == updateFailed {
			state.openExternal(state.update.release.URL)
		}
	}
}

// closeUpdateFailure dismisses the failure dialog and forgets the failed
// attempt; the update stays offered for a fresh try.
func (state *State) closeUpdateFailure() {
	state.closeModal()
	state.clearUpdateRun()
	state.showNextPrompt()
}

func (state *State) declareUpdateProgress() {
	run, m, pal := state.currentUpdateRun(), state.messages.Tools, state.pal
	version := run.version
	if version == "" {
		version = state.update.release.Version
	}
	title := fmt.Sprintf(m.UpdateInstallingTitleFmt, version)
	bodyHeight := float32(68)
	switch run.phase {
	case updateRestarting:
		title = m.UpdateRestarting
		bodyHeight = 40
	case updateFailed:
		title = m.UpdateFailedTitle
		if run.download {
			title = m.UpdateDownloadFailedTitle
		}
		bodyHeight = 4 * 20
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 540, "", bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitUpdateProgressDimiss, CloseID: hitUpdateProgressCancel,
		InitialFocusID: hitUpdateProgressCancel,
	})
	switch run.phase {
	case updateFailed:
		dialog.Body(func() {
			ui.Column().Fill().Children(func() {
				format := m.UpdateFailedBodyFmt
				if run.download {
					format = m.UpdateDownloadFailedBodyFmt
				}
				body := fmt.Sprintf(format, run.failure)
				if netclient.IsProxyFailure(run.err) {
					body += "\n\n" + m.GeneralUpdateDirectRetryNote
				}
				ui.Paragraph(body, 4).FontSize(metrics.FontSizeS).Color(pal.danger).LineHeight(20).MarginSides(4, 0, 0, 0)
			})
		})
		actions := []components.ButtonAction{
			{ID: hitUpdateProgressCancel, Label: state.messages.LabelWindowClose, Variant: components.ButtonSecondary},
		}
		if netclient.IsProxyFailure(run.err) {
			actions = append(actions, components.ButtonAction{ID: hitUpdateProgressDirectRetry, Label: m.GeneralUpdateDirectRetry, Variant: components.ButtonDefault})
		}
		actions = append(actions, components.ButtonAction{ID: hitUpdateProgressPage, Label: m.UpdateOpenPage})
		dialog.Footer(func() {
			state.dialogActionFooter(actions...)
		})
	default:
		dialog.Body(func() {
			ui.Column().Fill().Children(func() {
				ui.Progress(1).Height(8).Shrink(0).FillWidth().MarginSides(12, 0, 0, 0).
					Label(title)
				ui.Text(m.UpdateInstalling).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20).MarginSides(10, 0, 0, 0)
			})
		})
		if run.phase != updateRestarting {
			// The installer is replacing the application either way once it has
			// started, so the button stays where it was and stops offering what it
			// cannot do.
			action := components.ButtonAction{ID: hitUpdateProgressCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary, Disabled: true}
			dialog.Footer(func() {
				state.dialogActionFooter(action)
			})
		}
	}
}
