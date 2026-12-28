package workbench

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/cmdhistory"
	"motty/internal/commandsafety"
)

const maxCommandSafetyPreview = 65536
const maxCommandSafetyDraft = maxInputGuardBytes

var safetyHits = tree.Feature("terminal-command-safety")
var (
	hitSafetyClose       = tree.ID(safetyHits, "close")
	hitSafetyEdit        = tree.ID(safetyHits, "cancel")
	hitSafetySend        = tree.ID(safetyHits, "send")
	hitSafetyPhrase      = tree.ID(safetyHits, "phrase")
	hitSafetyBatchScroll = tree.ID(safetyHits, "batch-scroll")
)

type commandSafetyPending struct {
	commandPalette   bool
	draftUnknown     bool
	previewKnown     bool
	safeDraft        string
	safeDraftKnown   bool
	safeDraftAudited bool
	startScreen      bool
	noSend           bool
	broadcastPaste   *terminalPasteQueue
	targetNames      string
	pasteLine        bool
	afterSend        func()
	sessionID        uint32
	owner            *terminal
	// The original event retains the shell encoding, key protocol and payload.
	input    injectionInput
	command  string
	preview  string
	required string
	detail   string
	rule     string
}

type commandSafetyUI struct {
	guard           int
	batchPreview    components.CodeEditor
	pending         commandSafetyPending
	armed           bool
	phrase          ui.Field
	valid           bool
	modalGeneration uint64
	background      bool // a snippet may execute on a non-selected SSH terminal
}

// completeCommandSafety closes a review before resuming its remaining targets.
// The captured state is no longer the active review at this point.
func (state *State) completeCommandSafety(pending commandSafetyPending) {
	state.commandSafety.pending = pending
	state.clearCommandSafety()
	state.modalGeneration++
}

func (state *State) clearCommandSafety() {
	state.commandPalette.returnFromSafety = false
	state.commandSafety.batchPreview = components.CodeEditor{}
	if p := state.commandSafety.pending; p.pasteLine && state.modal == modalCommandSafety {
		state.cancelPasteQueue(p.owner)
	}
	state.commandSafety.pending = commandSafetyPending{}
	state.commandSafety.armed = false
	state.commandSafety.phrase = ui.Field{}
	state.commandSafety.valid = false
	state.commandSafety.background = false
}

func (state *State) cancelCommandSafety() {
	state.closeModal()
	state.status = state.messages.CommandSafety.Canceled
}

// restoreCommandSafetyForm returns cancellation to the send form with its
// target and input still intact. A saved send does not reopen the dialog.
func (state *State) openCommandSafety(session *Session, t *terminal, pending commandSafetyPending, finding commandsafety.Finding) bool {
	if session == nil || pending.owner != t || state.commandSafety.armed || len(pending.input.bytes) == 0 {
		return false
	}
	// For an independent screen snapshot, absence is not a known empty draft.
	if finding.Rule == "unreviewable" && pending.input.returnPayload() {
		if !pending.previewKnown || pending.input.safetyUnknown {
			pending.preview = ""
			pending.draftUnknown = true
			pending.noSend = true
		}
		if pending.preview != "" {
			pending.command = pending.preview
		}
	}
	resume := state.modal == modalCommandPalette && state.commandPalette.snippets
	state.clearCommandSafety()
	if resume {
		pending.commandPalette = true
		state.commandPalette.returnFromSafety = true
	}
	if pending.rule == "unreviewable" {
		if pending.input.returnPayload() && (pending.preview == "" || len(pending.preview) > maxCommandSafetyPreview) {
			pending.previewKnown = false
		}
		if !pending.previewKnown {
			pending.preview = ""
			pending.draftUnknown = true
			pending.noSend = true
		}
		if pending.preview == "" && !pending.input.returnPayload() {
			pending.preview = pending.command
			pending.draftUnknown = pending.preview == ""
			pending.noSend = pending.draftUnknown
		}
		if pending.preview != "" {
			pending.command = pending.preview
		}
	}
	pending.sessionID = session.ID
	pending.detail = finding.Detail
	pending.rule = finding.Rule
	state.commandSafety.pending = pending
	state.commandSafety.armed = true
	state.commandSafety.background = state.activeSessionID != session.ID
	state.modal = modalCommandSafety
	state.modalSession = session.ID
	state.commandSafety.modalGeneration = state.modalGeneration
	return true
}

func (state *State) sessionForTerminal(owner *terminal) (*Session, bool) {
	for i := range state.sessions {
		if state.sessions[i].term == owner {
			return &state.sessions[i], true
		}
	}
	return nil, false
}

func (state *State) safetyOn(session *Session) bool {
	return state.commandSafetyEnabled && session != nil && session.term != nil && !session.isLocal() && session.host.Protocol == protocolSSH && state.options.CommandSafety != nil && state.options.CommandSafety(session.host.Label)
}

func (state *State) shellSafetyGateFor(t *terminal, input injectionInput) bool {
	// A terminal may still be attached to a session that has just closed,
	// and connected-shell initialization can predate the first readable prompt.
	// Never fine-tune the gate on live prompt heuristics: classify the original
	// input before the existing sender, then hold the submit until approval.
	if t == nil || t.shell == nil || t.loginPassword.open {
		return t == nil || input.kind != 0 || input.unknown || input.verbatim || !input.typing
	}
	if session, ok := state.sessionForTerminal(t); ok && state.safetyOn(session) {
		// Modal review owns the keyboard and errors never turn the guard off.
		if state.modal == modalCommandSafety {
			return false
		}
		return state.prepareShellWrite(session, t, input)
	}
	return true
}

func (state *State) connectSafetyTerminal(t *terminal) {
	if t != nil && t.screen != nil {
		state.commandSafety.guard++
		guard := state.commandSafety.guard
		state.commandSafetyToken++
		owner := state.commandSafetyToken
		t.safety = state.shellSafetyGateFor
		t.safetyDraftOwner = func(draft string, known, start bool) {
			if state.modal != modalCommandSafety || !state.commandSafety.armed || state.commandSafety.pending.owner != t {
				return
			}
			pending := &state.commandSafety.pending
			if !start {
				pending.safeDraft, pending.safeDraftKnown = draft, known
			}
			if pending.rule == "unreviewable" && pending.startScreen && start {
				pending.preview, pending.previewKnown = draft, known
				pending.draftUnknown, pending.noSend = !known, !known
			}
			if known {
				pending.safeDraft = draft
			}
		}
		t.safetyOwner = func() bool { return state.commandSafety.guard == guard && state.commandSafetyToken == owner }
	}
}

func (state *State) connectSafetyToSessions() {
	for i := range state.sessions {
		state.connectSafetyTerminal(state.sessions[i].term)
	}
}

// shellDraft is the verifiable literal keyboard buffer at the left of the
// cursor. No right-hand completion or shell suggestion is treated as input.
func (state *State) shellDraft(t *terminal, input injectionInput) string {
	if input.unknown || t.exec != nil || len(t.rx) > 0 || t.screen.Modes().AltScreen || t.recorder.OversizedDraft(cmdhistory.TermScreen{Term: t.screen}) {
		return ""
	}
	line, known := t.recorder.SubmissionDraft(cmdhistory.TermScreen{Term: t.screen})
	if !known && t.inputGuard.active && t.inputGuard.known && !t.commandActive {
		line = t.inputGuard.prefix
	}
	// Transports and editor commands can clear or replace a line. Never
	// mistake a missing anchor or reset history for a known empty prompt.
	if line == "" && t.recorder.InputBoundaryKnown(cmdhistory.TermScreen{Term: t.screen}) {
		return ""
	}
	if !known && line == "" {
		return ""
	}
	return line
}

func (state *State) shellPrefix(t *terminal) string { return state.shellDraft(t, injectionInput{}) }

func (state *State) shellSafetyReview(session *Session, input, draft string, program bool) commandsafety.Review {
	if session == nil || session.term == nil || session.isLocal() || session.host.Protocol != protocolSSH {
		return commandsafety.Review{}
	}
	if program {
		return state.commandSafetyMatcher.Classify(input)
	}
	return commandsafety.Classify(input, 0)
}

// safetySubmission unwraps the application's bracketed paste encoding for
// review only. The pending event always retains its original wire bytes.
func safetySubmission(raw string) (string, bool) {
	const open, close = "\x1b[200~", "\x1b[201~"
	if strings.HasPrefix(raw, open) {
		body, suffix, ok := strings.Cut(raw[len(open):], close)
		if ok && strings.Trim(suffix, "\r\n") == "" {
			body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
			return body, suffix != "" || strings.Contains(body, "\n")
		}
	}
	return strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"), strings.ContainsAny(raw, "\r\n")
}

// prepareShellWrite is the window-thread gate after queued output has been
// processed, before history, completion or echo prediction. It only invokes a
// classifier; the shell channel is untouched when the event is held.
func (state *State) prepareShellWrite(session *Session, t *terminal, input injectionInput) bool {
	if state.commandSafety.armed || session == nil || session.term != t || t == nil {
		return false
	}
	if !t.shellWriteEligible(input) {
		return true
	}
	if !state.canCheckShellInput(session, t) {
		// Full-screen applications and container consoles are not shell
		// prompts. Keep their established terminal input behavior.
		return true
	}
	if t.takeOutput != nil {
		t.takeOutput()
		if session.term != t || t.shell == nil {
			return false
		}
	}
	if !state.safetyOn(session) {
		return true
	}
	command, submitted := safetySubmission(string(input.logical))
	// An explicit one-shot send (the snippet form's "send once" button) is a
	// deliberate submission even without a trailing Enter: the text is the
	// whole payload, so the guard classifies it like a submitted line.
	if input.oneShot {
		submitted = true
	}
	if input.kind != 0 {
		return true
	}
	if input.approved {
		return true
	}
	if !input.typing || len(input.logical) == 0 {
		return true
	}
	// Capture before this keystroke changes the shell editor. A later review
	// must not fall back to a different proof after input has been accepted.
	t.withSafetyCapture(input.logical, false)
	input.safetyDraftOwner = t.safetyDraftOwner
	input.safetyUnknown = t.safetyUnknown
	input.safetyAuditedDraft = state.shellDraft(t, input)
	input.safetyAuditedKnown = len(input.safetyAuditedDraft) > 0 || t.exec == nil && len(t.rx) == 0 && t.recorder.InputBoundaryKnown(cmdhistory.TermScreen{Term: t.screen})

	if !input.returnPayload() {
		if submitted {
			text := input.safetyAuditedDraft + command
			if review := state.commandSafetyMatcher.Classify(text); review.Submits() {
				return state.commandSafetyBlock(t, input, text, review)
			}
			// An explicit one-shot send is a deliberate submission the shell
			// draft did not prove: its text is the whole payload, so the user
			// reviews it even when the classifier found nothing (the draft
			// reader cannot vouch for the line). Approved paste queue rows
			// keep their silent path.
			if input.explicitSend {
				return state.commandSafetyBlock(t, input, text, commandsafety.Review{Findings: []commandsafety.Finding{{Level: commandsafety.High, Rule: "unreviewable", Command: text}}})
			}
		}
		return true
	}
	if len(input.safetyAuditedDraft) > maxCommandSafetyPreview {
		return state.commandSafetyBlock(t, input, "", commandsafety.Review{Findings: []commandsafety.Finding{{Level: commandsafety.High, Rule: "unreviewable", Command: ""}}})
	}
	// Enter has no editable text itself: the complete, provable shell buffer is
	// the submission. Missing proof on a later keystroke is never an empty Enter.
	// The empty-Enter exemption also needs a prompt the draft reader can prove:
	// a root (#), zsh (%) or custom prompt it cannot anchor leaves the line's
	// content unknown, so the submit stays unreviewable instead of passing.
	if !input.safetyAuditedKnown || input.safetyUnknown {
		if before, _, ok := t.screen.LiveCursorRow(); t.exec == nil && len(t.rx) == 0 && ok &&
			emptyShellPrompt(t.screen.LiveCursorRow()) && strings.HasSuffix(before, "$ ") && !t.execPendingText {
			return true
		}
		return state.commandSafetyBlock(t, input, "", commandsafety.Review{Findings: []commandsafety.Finding{{Level: commandsafety.High, Rule: "unreviewable", Command: ""}}})
	}
	if strings.TrimSpace(input.safetyAuditedDraft) == "" {
		return true
	}
	review := state.commandSafetyMatcher.Classify(input.safetyAuditedDraft)
	if review.Submits() {
		return state.commandSafetyBlock(t, input, input.safetyAuditedDraft, review)
	}
	return true
}

func (state *State) commandSafetyBlock(t *terminal, input injectionInput, command string, review commandsafety.Review) bool {
	finding := review.Findings[0]
	for _, item := range review.Findings {
		if item.Required != "" {
			finding = item
			break
		}
		if item.Level > finding.Level {
			finding = item
		}
	}
	session, ok := state.sessionForTerminal(t)
	if !ok {
		return true
	}
	var draft string
	previewKnown := true
	preview := command
	safeDraft, safeDraftKnown, safeDraftAudited := input.safetyAuditedDraft, input.safetyAuditedKnown, input.safetyAuditedKnown
	if finding.Rule == "unreviewable" {
		if input.returnPayload() {
			draft = input.safetyAuditedDraft
			previewKnown = input.safetyAuditedKnown && !input.safetyUnknown
			if !previewKnown || len(draft) > maxCommandSafetyPreview || len(draft) == 0 {
				draft, previewKnown = "", false
			}
			safeDraft, safeDraftKnown, safeDraftAudited = draft, previewKnown, true
		} else if command != "" {
			draft = command
		} else {
			previewKnown = false
		}
		preview = draft
		command = draft
	}
	unknown := !previewKnown
	blocked := !state.openCommandSafety(session, t, commandSafetyPending{owner: t, input: input,
		command: command, required: finding.Required, draftUnknown: unknown, preview: preview, previewKnown: previewKnown,
		safeDraft: safeDraft, safeDraftKnown: safeDraftKnown, safeDraftAudited: safeDraftAudited, startScreen: input.returnPayload() && previewKnown, noSend: unknown}, finding)
	return blocked
}

func (state *State) canCheckShellInput(session *Session, t *terminal) bool {
	if t == nil || session == nil || session.term != t {
		return false
	}
	if !state.testTerminalSafetyOnly {
		if t.shell == nil || t.ended || t.transferHoldsInput || t.screen.Modes().AltScreen {
			return false
		}
		if session.containerCommand != "" || session.desk != nil || !session.hasServer() || t.injection.holding() {
			return false
		}
	}
	return true
}

func (state *State) readySafetyTerminal(session *Session, t *terminal) bool {
	if !state.canCheckShellInput(session, t) {
		return false
	}
	if t.promptReady {
		return true
	}
	if t.commandReporting {
		return false
	}
	return t.inputGuard.active && t.folderIntegrationSeen && !t.promptDirty
}

func (state *State) commandSafetySession() *Session {
	c := &state.commandSafety
	if !c.armed || c.pending.owner == nil || c.pending.owner.shell == nil || c.pending.owner.ended {
		return nil
	}
	session, ok := state.sessionByIDPointer(c.pending.sessionID)
	if !ok || session.term != c.pending.owner || !state.canCheckShellInput(session, session.term) {
		return nil
	}
	return session
}

func (state *State) confirmCommandSafety(id gfx.ID) {
	if id != hitSafetySend && id != hitSafetyEdit && id != hitSafetyClose {
		return
	}
	session := state.commandSafetySession()
	if id != hitSafetySend || session == nil || !state.commandSafetyStillBound(state.commandSafety.pending.owner) {
		if state.modal == modalCommandSafety {
			state.cancelCommandSafety()
		}
		return
	}
	if state.commandSafety.pending.draftUnknown || state.commandSafety.pending.noSend {
		return
	}
	if state.commandSafety.pending.rule == "unreviewable" && state.commandSafety.pending.preview == "" {
		return
	}
	required := state.commandSafety.pending.required
	if required != "" && strings.TrimSpace(state.commandSafety.phrase.Text()) != state.messages.CommandSafety.Confirm {
		return
	}
	pending := state.commandSafety.pending
	if pending.owner.takeOutput != nil {
		pending.owner.takeOutput()
	}
	if state.modal != modalCommandSafety || state.commandSafetySession() == nil || !state.commandSafetyStillBound(pending.owner) || len(pending.owner.rx) != 0 {
		if state.modal == modalCommandSafety {
			state.cancelCommandSafety()
		}
		return
	}
	if pending.afterSend != nil && required != "" && strings.TrimSpace(state.commandSafety.phrase.Text()) != state.messages.CommandSafety.Confirm {
		return
	}
	if q := pending.broadcastPaste; q != nil {
		if !state.broadcastPasteReady(q) || pending.owner.pasteQueue.active {
			state.cancelCommandSafety()
			return
		}
		state.clearCommandSafety()
		state.modal = modalNone
		state.modalSession = 0
		state.modalGeneration++
		pending.owner.pasteQueue = *q
		state.sendPasteLine(session, state.now())
		return
	}
	state.commandSafety.pending.pasteLine = false
	state.clearCommandSafety()
	state.closeModal()
	state.modalGeneration++
	state.commandSafetyToken++
	pending.owner.approvalToken = state.commandSafetyToken
	pending.owner.approvalBytes = append([]byte(nil), pending.input.bytes...)
	pending.input.approved = true
	pending.input.approvalToken = state.commandSafetyToken
	if pending.pasteLine {
		pending.owner.pasteQueue.writing = true
	}
	var accepted bool
	if pending.pasteLine && pending.owner.pasteQueue.waitForPrompt {
		accepted = pending.owner.deliverAtPastePrompt(pending.input)
	} else {
		accepted = pending.owner.deliverLogicalInput(pending.input, false)
	}
	if pending.pasteLine {
		pending.owner.pasteQueue.writing = false
		if accepted && pending.owner.pasteQueue.active {
			state.finishPasteLine(pending.owner, state.now())
		} else {
			state.cancelPasteQueue(pending.owner)
		}
	}
	pending.owner.approvalToken = 0
	pending.owner.approvalBytes = nil
	state.completeCommandSafety(pending)
	if accepted && pending.afterSend != nil {
		pending.afterSend()
	} else if !accepted {
		state.status = state.messages.CommandSafety.Canceled
	}
}

func (state *State) commandSafetyInput() *app.TextInput {
	return nil
}

func (state *State) cancelSafetyFor(owner *terminal) {
	if state.commandSafety.armed && state.commandSafety.pending.owner == owner {
		state.clearCommandSafety()
		if state.modal == modalCommandSafety {
			state.modal = modalNone
		}
	}
}

func (state *State) commandSafetyStillBound(t *terminal) bool {
	c := &state.commandSafety
	if !c.armed || c.pending.owner != t || t.shell == nil || t.ended || t.transferHoldsInput || t.screen.Modes().AltScreen || t.exec != nil {
		return false
	}
	return c.modalGeneration == state.modalGeneration && state.commandSafetyOneShotEligible(t)
}

func (state *State) commandSafetyOneShotEligible(t *terminal) bool {
	return t != nil && t.shell != nil && t.live && !t.ended && !t.transferHoldsInput && !t.initializing() && !t.injection.holding() && !t.loginPassword.open
}

func (state *State) declareCommandSafetyDialog() {
	ask := &state.commandSafety
	p := ask.pending
	m := state.messages.CommandSafety
	width := min(float32(620), max(float32(340), dialogViewport().Width-28))
	body := m.RuleDetail(p.rule)
	if p.detail != "" {
		body = p.detail
	}
	command := p.command
	if p.draftUnknown {
		command = state.messages.CommandSafety.ReviewUnavailable
	}
	if len(command) > 2400 && p.broadcastPaste == nil {
		command = command[:2400]
		for len(command) > 0 && !utf8.ValidString(command) {
			command = command[:len(command)-1]
		}
		command += "…"
	}
	// A UTF-8 slice may include only part of a grapheme. Render as text, not as
	// control sequences in the terminal. Carriage-returns and lines are visible.
	command = strings.ReplaceAll(command, "\r", "␍")
	if newline := strings.IndexByte(command, '\n'); newline >= 0 && p.broadcastPaste == nil {
		command = command[:newline] + " ⏎ …"
	}
	dialog := ui.Dialog(ui.DialogSpec{Title: m.Title, Description: m.Description, Width: width,
		Height: dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), width, "", 290),
		Layer:  dialogLayer, Scope: dialogScope, DismissID: hitSafetyClose, CloseID: hitSafetyClose, InitialFocusID: hitSafetyEdit})
	dialog.Body(func() {
		ui.Column().FillWidth().Gap(8).Children(func() {
			ui.Text(body).FontSize(metrics.FontSizeM).Color(state.pal.danger).Weight(gfx.WeightMedium).FillWidth()
			name := sessionSafetyName(state, p.sessionID)
			if p.targetNames != "" {
				name = p.targetNames
			}
			if p.broadcastPaste == nil {
				if state.broadcasting(p.sessionID) || ask.background {
					name = fmt.Sprintf("%s (#%d)", name, p.sessionID)
				}
				ui.Text(m.TargetLabel + "：" + name).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis().FillWidth()
			}
			ui.Text(m.OriginalLabel).FontSize(metrics.FontSizeS).Color(state.pal.muted).FillWidth()
			if p.broadcastPaste != nil {
				preview := m.TargetLabel + ": " + name + "\n\n" + command
				box := ui.Slot().FillWidth().Height(120)
				box.DrawOver(func(d *ui.DrawContext) {
					ask.batchPreview.Paint(d.Canvas, *d.Theme, box.Rect(), components.CodeEditorSnapshot{Value: preview, ReadOnly: true, Wrap: true, ScrollbarID: hitSafetyBatchScroll, FontSize: state.terminalFontSize, MonoFace: state.terminalFontFace})
				})
			} else {
				ui.Slot().FillWidth().Height(56).Background(state.pal.surface).Border(1, state.pal.line).Radius(radius.control).Children(func() {
					ui.Paragraph(command, 2).FontSize(state.terminalFontSize).Color(state.pal.text).FillWidth().PadSides(10, 10, 6, 6)
				})
			}
			ui.Text(m.Hint).FontSize(metrics.FontSizeS).Color(state.pal.muted).FillWidth()
			if p.required != "" {
				ui.Text(fmt.Sprintf(m.PhraseHintFmt, m.Confirm)).FontSize(metrics.FontSizeS).Color(state.pal.text).FillWidth()
				_ = ui.TextField(&ask.phrase, m.PhraseField, m.Confirm, ui.WithID(hitSafetyPhrase), ui.MaxLength(64)).FillWidth()
				ask.valid = strings.TrimSpace(ask.phrase.Text()) == m.Confirm
				_ = ui.Button(m.Send).Danger().Hit(hitSafetySend, m.Send).Disabled(!ask.valid).Clicked()
			}
		})
	})
	dialog.Footer(func() {
		actions := []components.ButtonAction{{ID: hitSafetyEdit, Label: m.Cancel, Variant: components.ButtonDefault}}
		if p.required == "" {
			if !p.draftUnknown && !p.noSend {
				actions = append(actions, components.ButtonAction{ID: hitSafetySend, Label: m.Send, Variant: components.ButtonDanger})
			}
		}
		state.dialogActionFooter(actions...)
		if p.required == "" && !p.draftUnknown && !p.noSend && ui.Canvas().Clicked(hitSafetySend) {
			state.confirmCommandSafety(hitSafetySend)
		}
	})
	dismissed := dialog.Dismissed()
	if dismissed {
		ui.After(func() {
			if state.modal == modalCommandSafety {
				state.cancelCommandSafety()
			}
		})
	}
}

func sessionSafetyName(state *State, id uint32) string {
	if session, ok := state.sessionByIDPointer(id); ok {
		if session.Title != "" {
			return session.Title
		}
		if session.host.Label != "" {
			return session.host.Label
		}
		if session.Address != "" {
			return session.Address
		}
	}
	return state.messages.CommandSafety.UnknownTarget
}
