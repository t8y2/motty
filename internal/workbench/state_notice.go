package workbench

import (
	"fmt"
	"path/filepath"

	"motty/internal/configstore"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// stateNoticeLines is how many lines of text the dialog has room for.
const stateNoticeLines = 6

const stateNoticeLine float32 = 21

// stateNotice is the dialog about the saved state: what the title and the body
// say, built when it is painted, in the language then in use.
type stateNotice struct {
	tooNew       bool
	busy         bool
	busyError    string // why the saved state database could not be opened or read
	openError    string // non-busy error returned when retrying profile load
	updateError  string // why an update did not finish, when that is what this says
	workspaceErr string // why the development workspace could not be restored
	crashReport  string // the report the previous run left when it ended abnormally
	title, body  string
	// file names what the body is about; found and supported are the formats of a
	// file that is too new.
	file, found, supported string
}

// explainStateFile opens the dialog for a state file that was not loaded as it
// was. The status line is not painted anywhere, so this is the only way the user
// learns of it; the dialog has to be dismissed.
func (state *State) explainStateFile(report loadReport) {
	switch report.outcome {
	case loadTooNew:
		state.saveBlocked = true
		state.stateNotice = stateNotice{
			tooNew: true, file: filepath.Base(state.options.StatePath), found: report.found, supported: report.supported,
		}
	case loadBusy:
		state.saveBlocked = true
		reason := ""
		if report.err != nil {
			reason = report.err.Error()
		}
		state.stateNotice = stateNotice{
			busy: true, file: filepath.Base(state.options.StatePath), busyError: reason,
		}
	case loadUnreadable:
		state.stateNotice = stateNotice{file: filepath.Base(report.kept)}
	default:
		if report.workspaceErr != nil {
			state.stateNotice = stateNotice{workspaceErr: report.workspaceErr.Error()}
			state.modal = modalStateNotice
		}
		return
	}
	state.modal = modalStateNotice
}

// buildStateNotice writes the dialog's text in the current language.
func (state *State) buildStateNotice() {
	notice, messages := &state.stateNotice, state.messages
	if notice.workspaceErr != "" {
		notice.title = messages.DevelopmentWorkspaceRestoreTitle
		notice.body = fmt.Sprintf(messages.DevelopmentWorkspaceRestoreFailedFmt, notice.workspaceErr)
		return
	}
	if notice.crashReport != "" {
		notice.title = messages.Tools.PreviousCrashTitle
		notice.body = fmt.Sprintf(messages.Tools.PreviousCrashBodyFmt, notice.crashReport)
		return
	}
	if notice.updateError != "" {
		notice.title = messages.Tools.UpdateFailedTitle
		notice.body = fmt.Sprintf(messages.Tools.UpdateFailedBodyFmt, notice.updateError)
		return
	}
	if notice.busy {
		notice.title = messages.StateBusyTitle
		notice.body = fmt.Sprintf(messages.StateBusyBodyFmt, notice.file, notice.busyError)
		return
	}
	if notice.openError != "" {
		notice.title = messages.StateUnreadableTitle
		notice.body = notice.openError
		return
	}
	if notice.tooNew {
		notice.title = messages.StateTooNewTitle
		notice.body = fmt.Sprintf(messages.StateTooNewBodyFmt, notice.file, notice.found, notice.supported)
		return
	}
	notice.title = messages.StateUnreadableTitle
	notice.body = fmt.Sprintf(messages.StateUnreadableBodyFmt, notice.file)
}

func (state *State) declareStateNoticeDialog() {
	state.buildStateNotice() // in the current language: it can change while the dialog is up
	// The body is as tall as its text, so a short message leaves no gap above the button.
	const contentWidth float32 = 560
	canvas := ui.Canvas()
	bodyWidth := contentWidth - 2*(metrics.PadSurface+metrics.GapItem)
	lines := min(wrappedLines(canvas, state.stateNotice.body, metrics.FontSizeM, bodyWidth), stateNoticeLines)
	viewport := dialogViewport()
	height := dialogContentHeight(canvas, *ui.PageTheme(), viewport, contentWidth, "", float32(lines)*stateNoticeLine)
	initialFocus := hitStateNoticeOK
	if state.stateNotice.busy {
		initialFocus = hitStateNoticeRetry
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.stateNotice.title, Width: contentWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitStateNoticeDismiss, CloseID: hitStateNoticeClose, InitialFocusID: initialFocus,
	})
	// The dialog's own description is a single line; this text is longer.
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			ui.Paragraph(state.stateNotice.body, lines).FontSize(metrics.FontSizeM).Color(state.pal.muted).LineHeight(stateNoticeLine)
		})
	})
	dialog.Footer(func() {
		actions := make([]components.ButtonAction, 0, 2)
		if state.stateNotice.crashReport != "" {
			actions = append(actions, components.ButtonAction{
				ID: hitStateNoticeReveal, Label: state.messages.Tools.PreviousCrashReveal,
				Variant: components.ButtonSecondary, Disabled: state.revealBusy,
			})
		}
		if state.stateNotice.busy {
			actions = append(actions, components.ButtonAction{
				ID: hitStateNoticeOK, Label: state.messages.StateNoticeOK,
				Variant: components.ButtonSecondary,
			})
			actions = append(actions, components.ButtonAction{
				ID: hitStateNoticeRetry, Label: state.messages.StateBusyRetry, Disabled: state.profileRetry != nil,
			})
		} else {
			actions = append(actions, components.ButtonAction{ID: hitStateNoticeOK, Label: state.messages.StateNoticeOK})
		}
		state.dialogActionFooter(actions...)
	})
}

func (state *State) clickStateNotice(id gfx.ID) {
	switch id {
	case hitStateNoticeReveal:
		// The report is named in the body; opening its folder is the same next
		// step as mentioning it there, so the dialog stays up to be read.
		state.revealCrashReport()
		return
	case hitStateNoticeRetry:
		state.retryLoadProfile()
		return
	case hitStateNoticeDismiss, hitStateNoticeClose, hitStateNoticeOK:
	default:
		return
	}
	state.closeModal()
	state.offerDevelopmentImport()
	state.showNextPrompt()
}

// A retry owns one shared store reference until the window either applies the
// result or discards it. Only the window thread touches the request slot.
type profileLoad struct {
	store  *configstore.Store
	saved  savedState
	base   *configBase
	report loadReport
	err    error
}

func (state *State) retryLoadProfile() {
	if !state.stateNotice.busy || state.profileRetry != nil || state.closed {
		return
	}
	path, id := state.options.StatePath, state.windowID
	result := make(chan *profileLoad, 1)
	state.profileRetry = result
	go func() {
		var load profileLoad
		load.store, load.saved, load.base, load.report, load.err = openConfig(path, id)
		result <- &load
		state.postWake()
	}()
}

// Dismissing the notice or closing the window must not block on a SQLite lock.
// The worker may already have sent a successful result before its Wake runs.
func (state *State) abandonProfileRetry() {
	if result := state.profileRetry; result != nil {
		state.profileRetry = nil
		go func() {
			if load := <-result; load.store != nil {
				load.store.Close()
			}
		}()
	}
}

func (state *State) receiveProfileRetry() {
	var load *profileLoad
	select {
	case load = <-state.profileRetry:
		state.profileRetry = nil
	default:
		return
	}
	if state.modal != modalStateNotice || !state.stateNotice.busy || state.closed {
		if load.store != nil {
			load.store.Close()
		}
		return
	}
	if load.err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, load.err)
		if load.report.outcome == loadBusy {
			state.explainStateFile(load.report)
		} else {
			state.stateFileOutcome = "open failed"
			state.stateNotice = stateNotice{openError: load.err.Error()}
		}
		return
	}
	state.starting = true
	state.stateNotice = stateNotice{}
	state.closeModal()
	state.finishProfileLoad(load.store, load.saved, load.base, load.report, nil)
	if state.modal == modalNone {
		state.showNextPrompt()
	}
}

// revealCrashReport shows the crash report the dialog names in the system's
// file manager, selected, so the user can attach it without retyping the path.
func (state *State) revealCrashReport() {
	report := state.stateNotice.crashReport
	if report == "" {
		return
	}
	m := state.messages.Tools
	state.revealLocalPath(report, m.PreviousCrashReveal, m.PreviousCrashRevealFailed, m.PreviousCrashRevealMissing)
}

// explainPreviousCrash tells the user, once, that the last run ended abnormally
// and where it left its report. Another dialog already up goes first; the report
// stays on disk and in the diagnostics report either way.
func (state *State) explainPreviousCrash() {
	if state.options.PreviousCrash == "" || state.modal != modalNone {
		return
	}
	state.stateNotice = stateNotice{crashReport: state.options.PreviousCrash}
	state.modal = modalStateNotice
}

// explainFailedUpdate tells the user that the last update did not finish, once.
// A dialog already up (a saved state that could not be read) goes first; the
// record of the failure stays for the next start.
func (state *State) explainFailedUpdate() {
	if state.options.Updater == nil || state.modal != modalNone {
		return
	}
	reason := state.options.Updater.TakeFailure()
	if reason == "" {
		return
	}
	state.stateNotice = stateNotice{updateError: reason}
	state.modal = modalStateNotice
}
