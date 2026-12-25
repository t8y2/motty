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
	updateDownloading updatePhase = iota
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
	// updateSaved is the end of a download-only attempt: the package is saved at
	// the destination the user chose.
	updateSaved
	updateFailed
)

// updateRun is one attempt to install the offered release, or to download its
// package for the user to install by hand.
type updateRun struct {
	// download is true when the package is only saved; otherwise the attempt
	// installs it and restarts the program.
	download    bool
	destination string // where a download-only attempt saves the package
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
	text   struct {
		done, size int64
		line       string
	}
}

var (
	hitUpdateInstall             = tree.ID(launchHits, "update-install")
	hitUpdateProgressDimiss      = tree.ID(launchHits, "update-progress-dismiss")
	hitUpdateProgressCancel      = tree.ID(launchHits, "update-progress-cancel")
	hitUpdateProgressDirectRetry = tree.ID(launchHits, "update-progress-direct-retry")
	hitUpdateProgressPage        = tree.ID(launchHits, "update-progress-page")
	hitUpdateProgressReveal      = tree.ID(launchHits, "update-progress-reveal")
)

// canInstallUpdate reports whether the offered release can replace this program.
func (state *State) canInstallUpdate() bool {
	return state.update.available && state.options.Updater != nil && state.options.Quit != nil &&
		state.update.release.Asset.Has() && state.update.release.Asset.Signed() &&
		state.options.Updater.Support() == selfupdate.ReasonNone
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
		return m.UpdateWhyPackageUnknown
	}
	if !state.update.release.Asset.Signed() {
		return m.UpdateWhyUnsigned
	}
	return ""
}

// askInstall starts the installation, after asking when sessions would be lost.
func (state *State) askInstall() {
	count := state.liveSessionCount()
	if state.options.Group != nil {
		count = state.options.Group.liveSessionCount()
	}
	if count == 0 {
		state.startInstall()
		return
	}
	m := state.messages.Tools
	state.openForm(formDialog{
		title: m.UpdateConfirmTitle, description: fmt.Sprintf(m.UpdateConfirmDescriptionFmt, count),
		submit: m.UpdateConfirmSubmit, danger: true,
		run: func(state *State, _ *formDialog) string {
			state.startInstall()
			return ""
		},
		cancel: func(state *State) { state.modal = modalUpdate },
	})
}

// startInstall downloads and checks the release on a goroutine, then hands it to
// the installer, which replaces the application once this process quits.
func (state *State) startInstall() {
	state.startUpdateRun(false, "")
}

// askDownloadUpdate asks where to keep the update package and downloads it
// there. Cancelling the save dialog leaves the update dialog where it was.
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
	state.startUpdateRun(true, path)
}

// startUpdateRun downloads the release on a goroutine and either hands the
// package to the installer, which replaces the application once this process
// quits, or saves it at destination for the user to install. Everything the
// goroutine reports goes through aiPost, so the state is only touched on the
// window's thread.
func (state *State) startUpdateRun(download bool, destination string) {
	run := &state.update.run
	serial := run.serial + 1
	*run = updateRun{download: download, destination: destination, serial: serial}
	ctx, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	state.modal = modalUpdateProgress
	release, updater := state.update.release, state.options.Updater
	var client *http.Client
	if state.update.direct {
		client = netclient.DirectClient(0)
	}
	report := func(progress selfupdate.Progress) {
		state.aiPost(func(state *State) {
			if run := &state.update.run; run.serial == serial {
				run.progress = progress
			}
		})
	}
	phases := func(phase selfupdate.Phase) {
		state.aiPost(func(state *State) {
			if run := &state.update.run; run.serial == serial && run.phase != updateFailed {
				run.phase = updateDownloading
				if phase == selfupdate.PhaseVerifying {
					run.phase = updateVerifying
				}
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
				state.aiPost(func(state *State) { state.installStaged(serial, staged) })
				return
			}
		}
		state.aiPost(func(state *State) { state.finishRun(serial, err) })
	}()
}

// installStaged starts the installer on its own goroutine, so the window keeps
// drawing the step instead of freezing on the last frame, and so the reported
// step is the one actually running. It runs on the window's thread, which is
// also where a cancel would arrive: a cancel that lost the race is impossible
// once this returns, because the dialog stops offering one.
func (state *State) installStaged(serial int, staged selfupdate.Staged) {
	run := &state.update.run
	if run.serial != serial || run.cancel == nil || run.phase == updateFailed {
		return // cancelled while the release was being prepared
	}
	run.phase = updateInstalling
	updater := state.options.Updater
	go func() {
		// The installer asks for the application to quit once the helper that
		// replaces it is running. The quit is finishRun's, on the window's
		// thread, and Launch returns right after the helper starts, so the
		// application still quits right after that request.
		err := updater.Launch(staged, func() {})
		state.aiPost(func(state *State) { state.finishRun(serial, err) })
	}()
}

// finishRun ends an attempt: a package kept for the user reports where it was
// saved, a failed one says why, and an installed one saves the state and quits
// so the replacement can run.
func (state *State) finishRun(serial int, err error) {
	run := &state.update.run
	if run.serial != serial || run.cancel == nil {
		return // cancelled, or the window went away
	}
	run.cancel()
	run.cancel = nil
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		run.phase, run.err = updateFailed, err
		run.failure = strings.TrimPrefix(err.Error(), "selfupdate: ")
		if errors.Is(err, selfupdate.ErrNotAccepted) {
			run.failure = state.messages.Tools.UpdateBlockedBySystem
		} else if errors.Is(err, update.ErrInterrupted) {
			run.failure = state.messages.Tools.UpdateDownloadInterrupted
		}
		return
	}
	if run.download {
		run.phase = updateSaved
		return
	}
	run.phase = updateRestarting
	state.save()
	state.options.Quit()
}

// cancelInstall stops a download and closes its dialog.
func (state *State) cancelInstall() {
	run := &state.update.run
	if run.cancel != nil {
		run.cancel()
		run.cancel = nil
	}
	run.serial++
	state.closeModal()
	state.showNextPrompt()
}

func (state *State) clickUpdateProgress(id gfx.ID) {
	run := &state.update.run
	switch id {
	case hitUpdateProgressCancel:
		switch run.phase {
		case updateFailed, updateSaved:
			state.closeModal()
			state.showNextPrompt()
		case updateRestarting, updateInstalling:
		default:
			state.cancelInstall()
		}
	case hitUpdateProgressDimiss:
		if run.phase == updateFailed || run.phase == updateSaved {
			state.closeModal()
			state.showNextPrompt()
		}
	case hitUpdateProgressDirectRetry:
		if run.phase == updateFailed && netclient.IsProxyFailure(run.err) {
			state.update.direct = true
			if run.download {
				state.startUpdateRun(true, run.destination)
			} else {
				state.startInstall()
			}
		}
	case hitUpdateProgressReveal:
		if run.phase == updateSaved && run.destination != "" {
			path := run.destination
			state.closeModal()
			state.showNextPrompt()
			m := state.messages.Tools
			state.revealLocalPath(path, m.ActionReveal, m.ActionRevealFailed, m.ActionRevealMissing)
		}
	case hitUpdateProgressPage:
		if run.phase == updateFailed {
			state.openExternal(state.update.release.URL)
		}
	}
}

func (state *State) declareUpdateProgress() {
	run, m, pal := &state.update.run, state.messages.Tools, state.pal
	title := fmt.Sprintf(m.UpdateDownloadingTitleFmt, state.update.release.Version)
	bodyHeight := float32(68)
	switch run.phase {
	case updateVerifying, updateInstalling:
		if !run.download {
			// The download is done: what is left is turning it into the new
			// application, which the title should say rather than "downloading".
			title = fmt.Sprintf(m.UpdateInstallingTitleFmt, state.update.release.Version)
		}
	case updateRestarting:
		title = m.UpdateRestarting
		bodyHeight = 40
	case updateSaved:
		title = fmt.Sprintf(m.UpdateDownloadedTitleFmt, state.update.release.Version)
		bodyHeight = 2 * 20
	case updateFailed:
		title = m.UpdateFailedTitle
		if run.download {
			title = m.UpdateDownloadFailedTitle
		}
		bodyHeight = 4 * 20
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 540, "", bodyHeight)
	focus := hitUpdateProgressCancel
	if run.phase == updateSaved {
		focus = hitUpdateProgressReveal
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitUpdateProgressDimiss, CloseID: hitUpdateProgressCancel,
		InitialFocusID: focus,
	})
	switch run.phase {
	case updateSaved:
		dialog.Body(func() {
			ui.Column().Fill().Children(func() {
				body := fmt.Sprintf(m.UpdateDownloadedBodyFmt, run.destination)
				ui.Paragraph(body, 2).FontSize(metrics.FontSizeS).Color(pal.text).LineHeight(20).MarginSides(4, 0, 0, 0)
			})
		})
		dialog.Footer(func() {
			state.dialogActionFooter(
				components.ButtonAction{ID: hitUpdateProgressCancel, Label: state.messages.LabelWindowClose, Variant: components.ButtonSecondary},
				components.ButtonAction{ID: hitUpdateProgressReveal, Label: m.ActionReveal},
			)
		})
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
		line, fraction := "", float32(1)
		switch run.phase {
		case updateDownloading:
			progress := run.progress
			if run.text.done != progress.Done || run.text.size != progress.Size {
				run.text.done, run.text.size = progress.Done, progress.Size
				run.text.line = formatBytes(progress.Done)
				if progress.Size > 0 {
					run.text.line += " / " + formatBytes(progress.Size)
				}
			}
			line = run.text.line
			fraction = 0
			if progress.Size > 0 {
				fraction = float32(float64(progress.Done) / float64(progress.Size))
			}
		case updateVerifying:
			line = m.UpdateVerifying
		case updateInstalling:
			line = m.UpdateInstalling
		}
		dialog.Body(func() {
			ui.Column().Fill().Children(func() {
				ui.Progress(fraction).Height(8).Shrink(0).FillWidth().MarginSides(12, 0, 0, 0).
					Label(title)
				ui.Text(line).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20).MarginSides(10, 0, 0, 0)
			})
		})
		if run.phase != updateRestarting {
			action := components.ButtonAction{ID: hitUpdateProgressCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary}
			// The installer is replacing the application either way once it has
			// started, so the button stays where it was and stops offering what it
			// cannot do.
			action.Disabled = run.phase == updateInstalling
			dialog.Footer(func() {
				state.dialogActionFooter(action)
			})
		}
	}
}
