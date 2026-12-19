package workbench

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Multi-line paste review: a paste that contains a line break is held in a
// dialog until the user chooses to send it as the program expects (the same
// bytes as a normal paste) or line by line. The dialog's preview is editable,
// so what is sent is what the dialog shows. Single-line text, images and the
// AI login terminal keep their old paths.

var pasteReviewHits = tree.Feature("terminal-paste-review")

var (
	hitPasteReviewEditor  = tree.ID(pasteReviewHits, "preview")
	hitPasteReviewScroll  = tree.ID(pasteReviewHits, "preview-scroll")
	hitPasteReviewCancel  = tree.ID(pasteReviewHits, "cancel")
	hitPasteReviewWhole   = tree.ID(pasteReviewHits, "paste")
	hitPasteReviewLines   = tree.ID(pasteReviewHits, "line-by-line")
	hitPasteReviewWait    = tree.ID(pasteReviewHits, "wait-for-prompt")
	hitPasteStop          = tree.Sub(pasteReviewHits, tree.Name("stop"))
	hitPasteReviewClose   = tree.ID(pasteReviewHits, "close")
	hitPasteReviewDismiss = tree.ID(pasteReviewHits, "dismiss")

	hitSettingsPasteConfirmToggle  = tree.ID(pasteReviewHits, "settings-paste-confirm")
	hitSettingsPasteLineDelayValue = tree.ID(settingsHits, "settings-paste-line-delay")
)

const (
	// Above this size the dialog shows a read-only preview of the beginning and
	// sends the full text anyway; laying out a huge paste on every keystroke
	// would stall the window.
	pasteReviewEditableBytes = 64 << 10
	pasteReviewEditableLines = 4096
)

func (state *State) paintPasteLineDelaySetting(page *settingsPage) {
	m := state.messages.PasteReview
	page.editing("terminal_paste_line_delay_ms")
	page.lineWith(m.Interval, "", 110, func() {
		state.pasteLineDelayEdit.declare(hitSettingsPasteLineDelayValue, m.Interval, 110, state.pasteLineDelayMS, 9)
	})
}

func (state *State) beginPasteLineDelayEdit() {
	state.pasteLineDelayEdit.begin(state.pasteLineDelayMS, 9)
}

func (state *State) commitPasteLineDelayEdit() {
	if value, ok := state.pasteLineDelayEdit.commit(); ok {
		delay := min(max(value, 1), maxPasteLineDelayMS)
		if delay != state.pasteLineDelayMS {
			state.pasteLineDelayMS = delay
			state.save()
		}
	}
}

// pasteReviewUI is the open review. It snapshots the session so a reconnect or
// a closed tab invalidates the actions instead of sending to a replaced shell.
type pasteReviewUI struct {
	compose    bool
	sessionID  uint32
	owner      *terminal
	token      string // folderToken when the dialog opened
	normalized string // the full text, line endings normalized to \n
	readOnly   bool
	preview    string // the truncated text shown when readOnly
	editor     text.Editor
	code       components.CodeEditor
	box        ui.Box
	bounds     gfx.Rect

	waitForPrompt bool
	promptVersion uint64 // prompt at which the user selected the wait option
}

// reviewTerminalPaste holds a multi-line paste for review and reports whether it
// did. A paste that is not multiple lines, a disabled setting, a session without
// a live shell, and an already-open modal all keep the old path.
func (state *State) reviewTerminalPaste(session *Session, value string) bool {
	if state.pasteConfirmOff || state.modal != modalNone || session == nil || session.term == nil ||
		session.term.shell == nil || session.term.ended {
		return false
	}
	normalized := normalizePasteText(value)
	if !strings.Contains(normalized, "\n") {
		return false
	}
	state.cancelPasteQueue(session.term)
	review := &state.pasteReview
	*review = pasteReviewUI{sessionID: session.ID, owner: session.term, token: session.term.folderToken}
	if len(normalized) > pasteReviewEditableBytes || pasteLineCount(normalized) > pasteReviewEditableLines {
		review.readOnly = true
		review.normalized = normalized
		review.preview = truncatePastePreview(normalized, pasteReviewEditableBytes, pasteReviewEditableLines)
	} else {
		review.editor = *text.NewEditor(normalized)
	}
	state.modalSession = session.ID
	state.modal = modalPasteReview
	return true
}

// pasteReviewSession returns the session the review belongs to, or nil when the
// terminal has been replaced, disconnected or ended since the dialog opened.
func (state *State) pasteReviewSession() *Session {
	review := &state.pasteReview
	return state.livePasteSession(review.sessionID, review.owner, review.token)
}

func (state *State) livePasteSession(id uint32, owner *terminal, token string) *Session {
	session, ok := state.sessionByIDPointer(id)
	if !ok || owner == nil || session.term != owner ||
		owner.folderToken != token || owner.shell == nil || owner.ended {
		return nil
	}
	return session
}

// pasteReviewText is what the actions would send: the edited preview, or the
// full text when the preview is read-only.
func (state *State) pasteReviewText() string {
	if state.pasteReview.readOnly {
		return state.pasteReview.normalized
	}
	return state.pasteReview.editor.String()
}

func (state *State) pasteReviewDisplayText() string {
	if state.pasteReview.readOnly {
		return state.pasteReview.preview
	}
	return state.pasteReview.editor.String()
}

func (state *State) pasteReviewComposing() bool {
	if state.pasteReview.readOnly {
		return false
	}
	_, composing := state.pasteReview.editor.Composition()
	return composing
}

func (state *State) pasteReviewCanSend() bool {
	value := state.pasteReviewText()
	return value != "" && (!state.pasteReview.compose || strings.TrimSpace(value) != "") && !state.pasteReviewComposing()
}

// Only the first line may recover from input read by a program (an answer
// or q in less). A fresh prompt must have acknowledged it and settled.
func (state *State) pasteReviewPrompt(session *Session) (ready bool, retryAfter time.Duration) {
	review := &state.pasteReview
	if session == nil || !state.canWaitForPastePrompt(session) {
		return false, 0
	}
	t := session.term
	if review.waitForPrompt && review.promptVersion != t.promptVersion || !t.pasteInputEmpty() {
		return false, 0
	}
	if t.promptReady && !t.promptDirty {
		return true, 0
	}
	if !t.promptStarted || !t.inputLine || t.commandActive || t.execInputPending {
		return false, 0
	}
	wait := max(t.lastShellOutput, t.idleLastInput) + aiPromptQuiet - state.now()
	return wait <= 0, max(0, wait)
}

// pasteReviewSummary counts the lines that line-by-line would submit and the
// characters shown in the preview. It follows the editor while the user edits.
func (state *State) pasteReviewSummary() (lines, chars int) {
	value := state.pasteReviewText()
	return pasteLineCount(value), utf8.RuneCountInString(value)
}

// normalizePasteText makes the line endings the dialog works with. Sending the
// whole text goes through term.EncodePaste, which normalizes again to CR.
func normalizePasteText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	return strings.ReplaceAll(value, "\r", "\n")
}

// pasteLineCount counts logical lines after dropping one trailing newline, so
// "a\n" is one line, "\n" is one empty line and "a\n\n" keeps its blank line.
func pasteLineCount(value string) int {
	value = normalizePasteText(value)
	if value == "" {
		return 0
	}
	value = strings.TrimSuffix(value, "\n")
	return strings.Count(value, "\n") + 1
}

// splitPasteLines prepares the line-by-line queue: each logical line is
// submitted with its own Enter, and a trailing newline does not add one more.
func splitPasteLines(value string) []string {
	value = normalizePasteText(value)
	if value == "" {
		return nil
	}
	value = strings.TrimSuffix(value, "\n")
	return strings.Split(value, "\n")
}

// truncatePastePreview cuts the read-only preview at a natural boundary.
func truncatePastePreview(value string, maxBytes, maxLines int) string {
	if len(value) > maxBytes {
		value = value[:maxBytes]
		for len(value) > 0 && !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
	}
	if lines := strings.Split(value, "\n"); len(lines) > maxLines {
		value = strings.Join(lines[:maxLines], "\n")
	}
	return value
}

func (state *State) declarePasteReviewDialog() {
	review := &state.pasteReview
	m := state.messages.PasteReview
	lines, chars := state.pasteReviewSummary()
	summary := fmt.Sprintf(m.SummaryFmt, lines, chars)
	viewport := dialogViewport()
	width := min(float32(560), max(float32(320), viewport.Width-24))
	previewHeight := min(float32(240), max(float32(120), viewport.Height*0.3))
	title, whole, format := m.Title, m.Whole, m.HintFmt
	if review.compose {
		title, whole, format = m.CommandTitle, state.messages.Tools.SendCommandButton, m.CommandHintFmt
	}
	hint := fmt.Sprintf(format, state.pasteLineDelayMS)
	canWait, retryAfter := state.pasteReviewPrompt(state.pasteReviewSession())
	if retryAfter > 0 {
		ui.Canvas().RequestFrameIn(retryAfter)
	}
	switch {
	case review.waitForPrompt && !canWait:
		hint = m.Stale
	case review.waitForPrompt:
		hint = m.WaitHint
	case !canWait:
		hint += "\n" + m.WaitUnavailable
	}
	hintLines := max(1, wrappedLines(ui.Canvas(), hint, metrics.FontSizeS, width-48))
	bodyHeight := previewHeight + dialogCheckHeight + float32(hintLines)*16 + 12
	if review.readOnly {
		noteLines := max(1, wrappedLines(ui.Canvas(), fmt.Sprintf(m.TooLargeFmt, lines), metrics.FontSizeS, width-48))
		bodyHeight += float32(noteLines)*16 + 6
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, width, summary, bodyHeight)
	// Enter confirms a dialog: focus starts on the default action, not in the
	// preview, where Enter would insert a line break. A click or Tab reaches the
	// editable preview. A read-only preview of a huge paste starts on Cancel.
	initial := hitPasteReviewWhole
	if review.readOnly {
		initial = hitPasteReviewCancel
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: summary, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitPasteReviewDismiss, CloseID: hitPasteReviewClose, InitialFocusID: initial,
	})
	dialog.Body(func() {
		column := ui.Column().Fill().Gap(6)
		column.Children(func() {
			if review.readOnly {
				ui.Paragraph(fmt.Sprintf(m.TooLargeFmt, lines), 0).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(16)
			}
			review.box = ui.Slot().Height(previewHeight)
			if canWait || review.waitForPrompt {
				state.declareDialogCheck(hitPasteReviewWait, m.WaitForPrompt, review.waitForPrompt, 0, 0)
			} else {
				state.declareDialogCheckDisabled(hitPasteReviewWait, m.WaitForPrompt, false, 0, 0)
			}
			ui.Paragraph(hint, 0).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(16)
		})
		column.DrawOver(func(d *ui.DrawContext) {
			state.drawPasteReviewPreview(d)
		})
	})
	dialog.Footer(func() {
		disabled := !state.pasteReviewCanSend()
		state.dialogActionFooter(components.ButtonAction{ID: hitPasteReviewCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPasteReviewLines, Label: m.Lines, Variant: components.ButtonDefault, Disabled: disabled || review.waitForPrompt && !canWait},
			components.ButtonAction{ID: hitPasteReviewWhole, Label: whole, Variant: components.ButtonPrimary, Disabled: disabled},
		)
	})
}

func (state *State) drawPasteReviewPreview(d *ui.DrawContext) {
	review := &state.pasteReview
	bounds := review.box.Rect()
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	review.bounds = bounds
	focused := d.Canvas.Focused() == hitPasteReviewEditor && !review.readOnly
	snapshot := components.CodeEditorSnapshot{
		ID: hitPasteReviewEditor, Label: state.messages.PasteReview.EditorLabel,
		Value: state.pasteReviewDisplayText(), ReadOnly: review.readOnly, Focused: focused,
		FontSize: state.terminalFontSize, MonoFace: state.terminalFontFace,
		CaretColor: state.pal.cursor, TabWidth: 4, Wrap: true,
		ScrollbarID: hitPasteReviewScroll,
	}
	if !review.readOnly {
		selection := review.editor.Selection()
		snapshot.ShowCaret = focused && selection.Start == selection.End
		snapshot.SelectionStart = review.editor.ByteOffset(selection.Start)
		snapshot.SelectionEnd = review.editor.ByteOffset(selection.End)
		snapshot.Caret = review.editor.ByteOffset(review.editor.Caret())
		if marked, ok := review.editor.Composition(); ok {
			snapshot.CompositionStart = review.editor.ByteOffset(marked.Start)
			snapshot.CompositionEnd = review.editor.ByteOffset(marked.End)
		}
	}
	review.code.Paint(d.Canvas, *d.Theme, bounds, snapshot)
}

func (state *State) clickPasteReview(id gfx.ID) {
	switch id {
	case hitPasteReviewCancel, hitPasteReviewClose, hitPasteReviewDismiss:
		state.closeModal()
	case hitPasteReviewWhole:
		state.confirmPasteWhole()
	case hitPasteReviewLines:
		state.confirmPasteLines()
	case hitPasteReviewWait:
		review := &state.pasteReview
		if review.waitForPrompt {
			review.waitForPrompt = false
			return
		}
		session := state.pasteReviewSession()
		if ready, _ := state.pasteReviewPrompt(session); ready {
			review.waitForPrompt = true
			review.promptVersion = session.term.promptVersion
		}
	}
}

func (state *State) confirmPasteWhole() {
	session := state.pasteReviewSession()
	if session == nil {
		state.finishStalePasteReview()
		return
	}
	payload, compose := state.pasteReviewText(), state.pasteReview.compose
	if !state.pasteReviewCanSend() {
		return
	}
	state.closeModal()
	if compose {
		if session == state.composerSession() {
			state.sendDraft(session, payload, 0)
		} else {
			state.status = state.messages.PasteReview.Stale
		}
		return
	}
	// The preview may have been edited down to one line with a smart character;
	// the guard sees the text that is actually about to be sent.
	if state.guardTerminalText(session, app.TextEvent{Kind: app.TextPaste, Text: payload}) {
		return
	}
	if accepted, _ := state.pasteTerminal(session, payload); !accepted {
		state.status = state.messages.PasteReview.Stopped
	}
}

func (state *State) confirmPasteLines() {
	session := state.pasteReviewSession()
	if session != nil && state.pasteReview.waitForPrompt && session.term.takeOutput != nil {
		// The shell may have changed while the preview was open.
		session.term.takeOutput()
		session = state.pasteReviewSession()
	}
	if session == nil {
		state.finishStalePasteReview()
		return
	}
	value := state.pasteReviewText()
	if !state.pasteReviewCanSend() {
		return
	}
	if state.pasteReview.compose && (session != state.composerSession() || !session.canSendDraft()) {
		state.finishStalePasteReview()
		return
	}
	options := pasteOptions{isolated: state.pasteReview.compose, submitLast: true, waitForPrompt: state.pasteReview.waitForPrompt}
	if options.waitForPrompt {
		if ready, _ := state.pasteReviewPrompt(session); !ready {
			return
		}
	} else {
		options.gap = time.Duration(state.pasteLineDelayMS) * time.Millisecond
	}
	if state.pasteReview.compose {
		options.draft = session.term.draftField().Text()
		state.pendingFocus = hitComposeInput.At(int(session.ID))
	}
	state.closeModal()
	state.startPasteQueue(session, splitPasteLines(value), options)
}

func (state *State) finishStalePasteReview() {
	state.closeModal()
	state.status = state.messages.PasteReview.Stale
}

// pasteReviewKey leaves footer navigation to the dialog and handles movement
// within the wrapped preview. The editor keeps text input, Enter and the input method.
func (state *State) pasteReviewKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalPasteReview {
		return gfx.EventResult{}, false
	}
	review := &state.pasteReview
	if event.Target == hitPasteReviewEditor && !review.readOnly {
		if state.pasteReviewComposing() {
			return gfx.EventResult{}, false
		}
		if !event.Repeat && !event.Release && event.Modifiers == 0 && event.Key == gfx.KeyEscape {
			state.clickPasteReview(hitPasteReviewCancel)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		if movement, extend := components.TextareaMovementForKey(event.Key, event.Modifiers); movement != components.TextareaMoveNone {
			value := review.editor.String()
			offset := review.code.Move(value, review.editor.ByteOffset(review.editor.Caret()), movement)
			review.editor.MoveTo(utf8.RuneCountInString(value[:offset]), extend)
			review.code.Reveal(offset)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{}, false
	}
	if !event.Release && event.Modifiers == 0 {
		footer := event.Target == hitPasteReviewWhole || event.Target == hitPasteReviewLines || event.Target == hitPasteReviewCancel
		switch event.Key {
		case gfx.KeyLeft, gfx.KeyRight, gfx.KeyHome, gfx.KeyEnd:
			if footer {
				return gfx.EventResult{}, true
			}
		case gfx.KeyEscape:
			if !event.Repeat {
				state.clickPasteReview(hitPasteReviewCancel)
			}
		case gfx.KeyEnter, gfx.KeySpace:
			if (footer || event.Target == hitPasteReviewWait) && !event.Repeat {
				state.clickPasteReview(event.Target)
			}
		}
	}
	return gfx.EventResult{Handled: event.Key != gfx.KeyTab, Repaint: true}, true
}

// Keep a waiting paste visible without resizing the PTY. Stopping it drops
// only the unsent lines, leaving the foreground program alone.
func (state *State) declarePasteStop(session *Session, width, top float32) {
	q := &session.term.pasteQueue
	if !q.active || !q.waitForPrompt && q.draft == "" {
		return
	}
	m := state.messages.PasteReview
	format := m.StopFmt
	if q.draft != "" {
		if state.composerSession() == session && state.composerHeight(state.viewport) > 0 {
			return
		}
		format = m.StopCommandFmt
	}
	label := fmt.Sprintf(format, q.next, len(q.lines))
	ui.Button(label).XSmall().Secondary().Hit(hitPasteStop.At(int(session.ID)), label).
		Absolute().Top(top + 6).Right(12).MaxWidth(max(0, width-18))
}

func (state *State) clickPasteStop(id gfx.ID) bool {
	index, ok := id.In(hitPasteStop)
	if !ok {
		return false
	}
	if session, found := state.sessionByIDPointer(uint32(index)); found && session.term != nil {
		q := &session.term.pasteQueue
		if q.active && (q.waitForPrompt || q.draft != "") {
			state.pendingFocus = state.activeTerminalFocusHit()
			if q.draft != "" && state.commands.composer.open && state.composerSession() == session {
				state.pendingFocus = hitComposeInput.At(int(session.ID))
			}
			state.cancelPasteQueue(session.term)
		}
	}
	return true
}

// scrollPasteReview keeps the wheel inside the dialog: over the preview it
// scrolls the preview, everywhere else it is swallowed.
func (state *State) scrollPasteReview(event gfx.ScrollEvent) gfx.EventResult {
	if pointInRect(event.X, event.Y, state.pasteReview.bounds) {
		return state.pasteReview.code.Scroll(event)
	}
	return gfx.EventResult{Handled: true}
}
