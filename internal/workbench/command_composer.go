package workbench

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitComposeToggle  = tree.ID(commandsHits, "compose")
	hitComposeCheck   = tree.ID(commandsHits, "show-input")
	hitComposeInput   = tree.Sub(commandsHits, tree.Name("draft"))
	hitComposeSave    = tree.ID(commandsHits, "save-draft")
	hitComposeOptions = tree.ID(commandsHits, "send-options")
	hitComposeGap     = tree.Sub(commandsHits, tree.Name("draft-interval"))
	hitComposeLines   = tree.ID(commandsHits, "send-lines")
	hitComposeSend    = tree.ID(commandsHits, "send")
	hitComposeResize  = tree.ID(commandsHits, "input-divider")
	hitSnippetCompose = tree.ID(snippetsHits, "edit-and-run")
)

// Only layout belongs to the window. Each terminal owns a separate field,
// including its undo stack, selection and any in-progress composition.
type commandComposer struct {
	open, lineOptions       bool
	optionsOwner            *terminal
	onKey                   func(gfx.KeyEvent) gfx.EventResult
	split                   ui.SplitterState
	height, span, pos, auto float32
}

const (
	composerInset        float32 = 12
	composerPrompt       float32 = 16
	composerSend         float32 = 28
	composerGap          float32 = 8
	composerDivider      float32 = 8 // Reserve the entire splitter hit area.
	composerPadBottom    float32 = 6
	composerPadTop               = composerPadBottom - composerDivider/2
	composerMinHeight            = composerDivider + composerPadTop + composerPadBottom + composerSend
	composerAutoRows             = 5
	composerOptionsWidth float32 = 22
	composerStopWidth    float32 = 76
	composerActionGap    float32 = 2
)

func (state *State) composerGround() gfx.Color {
	if state.showsBackground() || state.desktopTransparency() > 0 {
		return state.workspaceStripGround()
	}
	return state.pal.shell
}

func (state *State) composerSession() *Session {
	if !state.commandsBarAvailable() {
		return nil
	}
	return state.composerSessionFor(state.activeSessionID)
}

func (state *State) composerSessionFor(id uint32) *Session {
	s, ok := state.sessionByIDPointer(id)
	if !ok || s.term == nil || s.desk != nil || s.dialedProtocol.isDesktop() {
		return nil
	}
	return s
}

func (t *terminal) draftField() *ui.Field {
	if t.commandDraft == nil {
		t.commandDraft = new(ui.Field)
	}
	return t.commandDraft
}

func (state *State) composerShown() bool {
	return state.commands.composer.open && (state.borderless.composer || !state.borderlessActive())
}

func (state *State) toggleComposer() {
	c := &state.commands.composer
	c.open = !state.composerShown()
	c.lineOptions, c.optionsOwner = false, nil
	state.borderless.composer = c.open && state.borderlessActive()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.save()
	if state.modal != modalNone {
		return
	}
	if c.open {
		state.composerHistory(state.composerSession())
		state.pendingFocus = hitComposeInput.At(int(state.activeSessionID))
	} else {
		state.returnKeyboardToTerminal()
	}
}

func (state *State) composerSpan(size gfx.Size) float32 {
	return max(0, (size.Height-state.windowBarReserve()-state.commandsDrawerHeight()-state.commands.pins.reserve)*commandsMaxBarShare)
}

func (state *State) composerHeight(size gfx.Size) float32 {
	if !state.composerShown() || state.composerSession() == nil {
		return 0
	}
	return state.commands.composer.heightForSpan(state.composerSpan(size))
}

func (c *commandComposer) heightForSpan(span float32) float32 {
	if span < composerMinHeight {
		return 0
	}
	preferred := c.height
	if preferred == 0 {
		preferred = c.auto
	}
	return min(span, max(composerMinHeight, preferred))
}

// The terminal grid needs its new height before the page is declared.
// Measure with the same wrapped rows as the native field. A dragged height
// takes precedence until the splitter returns to the compact position.
func (state *State) syncComposerHeight(canvas *gfx.Canvas, size gfx.Size) {
	c := &state.commands.composer
	if !state.composerShown() {
		return
	}
	s := state.composerSession()
	if s == nil {
		return
	}
	before := state.composerHeight(size)
	if c.span > 0 && c.split.Pos != c.pos {
		c.height = c.span - c.split.Pos
		c.pos = c.split.Pos
		if c.height <= composerMinHeight {
			c.height = 0
		}
	}
	if c.height == 0 {
		field := s.term.draftField()
		layout := field.GetArea()
		if layout == nil {
			layout = &base.TextareaLayout{}
		}
		style := gfx.TextStyle{Size: state.Theme().Metrics.FontSizeM, Mono: true}
		width := size.Width - state.verticalTabsReserve(size) - 2*(composerInset+composerGap) - composerPrompt - 2*composerSend - composerGap
		value := field.Text()
		switch {
		case s.term.pasteQueue.draft != "":
			width -= composerStopWidth - composerSend
		case strings.ContainsAny(value, "\r\n"):
			width -= composerOptionsWidth + composerActionGap
		}
		rows := layout.RowCountUpToStyle(canvas, value, style, max(1, width), false, composerAutoRows)
		c.auto = composerMinHeight + float32(min(composerAutoRows, max(1, rows))-1)*(style.Size+7)
	}
	if before != state.composerHeight(size) {
		state.fitTerminals()
		state.fitSFTP(size)
	}
}

func (s *Session) canSendDraft() bool {
	return canTakeCommand(s) && !s.term.transferHoldsInput && s.term.pasteQueue.draft == ""
}

func (state *State) declareCommandComposer() {
	height := state.composerHeight(state.viewport)
	if height == 0 {
		return
	}
	s := state.composerSession()
	c := &state.commands.composer
	frame := state.fullWorkspacePixelBounds(state.viewport)
	bottom := state.viewport.Height - state.toolbarDockBottomReserve(true)
	if c.onKey == nil {
		c.onKey = state.composerHistoryKey
	}
	c.span = state.composerSpan(state.viewport)
	c.pos = c.span - height
	c.split.Pos = c.pos
	field := s.term.draftField()
	if r := s.term.draftRecall; r != nil {
		if !state.historySuggestionsAvailable(s) || historyKey(s) != r.host {
			s.term.restoreDraft()
		} else if !field.GetEditor().CompositionActive() && field.Text() != r.command {
			s.term.draftRecall = nil
		}
	}
	input := hitComposeInput.At(int(s.ID))
	m := state.messages.Tools
	pal := state.pal
	prompt := pal.muted
	if ui.Canvas().Focused() == input {
		prompt = pal.success
	}
	line := state.Theme().Metrics.FontSizeM + 7
	pad := (composerSend - line) / 2
	ui.Slot().Absolute().Left(frame.X).Top(bottom-height).Size(frame.Width, composerDivider).Background(state.composerGround())
	ui.Part("command-input")
	ui.Column().Absolute().Left(frame.X).Top(bottom-c.span).Size(frame.Width, c.span).Children(func() {
		ui.Slot().Height(c.pos).Shrink(0)
		ui.Splitter(&c.split).SplitterThickness(composerDivider).Mins(0, composerMinHeight-composerDivider).Hit(hitComposeResize, m.ResizeCommandInput)
		ui.Row().Height(height-composerDivider).FillWidth().Background(state.composerGround()).
			PadSides(composerPadTop, composerInset, composerPadBottom, composerInset).Items(ui.Start).Gap(composerGap).Children(func() {
			chevron := lucideIcons[iconChevronRight]
			chevron.Stroke = 2.6
			ui.Icon(chevron).Size(composerPrompt, composerPrompt).Color(prompt).MarginTop((composerSend - composerPrompt) / 2).Shrink(0)
			ui.TextArea(field, m.CommandInput, m.CommandInputHint, ui.WithID(input), ui.ShowScrollbar()).
				Mono().EnterRouting(true).OnKey(c.onKey).Grow(1).MinWidth(0).FillHeight().MinHeight(composerSend).
				Border(0, gfx.Color{}).Background(gfx.Color{}).Shadow(gfx.ShadowNone).Radius(0).
				PadSides(pad, 0, pad, 0).LineHeight(line)
			empty := strings.TrimSpace(field.Text()) == "" || field.GetEditor().CompositionActive()
			if ui.Button(m.SaveAsSnippet).Icon(lucideIcons[iconSnippets]).IconOnly().Ghost().Size(composerSend, composerSend).
				Self(ui.End).Shrink(0).Tooltip(m.SaveAsSnippet).Hit(hitComposeSave, m.SaveAsSnippet).Disabled(empty).Clicked() {
				ui.After(func() { state.openQuickSave(s, field.Text(), true) })
			}
			state.declareComposerSend(s, empty, strings.ContainsAny(field.Text(), "\r\n"))
		})
	})
}

func (state *State) declareComposerSend(s *Session, empty, multiline bool) {
	c := &state.commands.composer
	m := state.messages.PasteReview
	q := &s.term.pasteQueue
	disabled := !s.canSendDraft() || empty
	if c.optionsOwner != s.term || state.modal != modalNone || !multiline || disabled {
		c.lineOptions, c.optionsOwner = false, nil
	}
	if q.active && q.draft != "" {
		label := fmt.Sprintf(m.StopCommandFmt, q.next, len(q.lines))
		progress := fmt.Sprintf("%d/%d", q.next, len(q.lines))
		ui.Button(progress).Icon(lucideIcons[iconStop]).Small().Secondary().MinWidth(composerStopWidth).Height(composerSend).
			Self(ui.End).Shrink(0).Hit(hitPasteStop.At(int(s.ID)), progress).AccessibleName(label).Tooltip(label)
		return
	}
	ui.Row().Self(ui.End).Items(ui.Center).Gap(composerActionGap).Shrink(0).Children(func() {
		label := state.messages.Tools.SendCommandButton
		arrow := lucideIcons[iconArrowUp]
		arrow.Stroke = 2.6
		send := ui.Button(label).Icon(arrow).IconOnly().Size(composerSend, composerSend).
			Radius(composerSend/2).Shrink(0).Hit(hitComposeSend, label).Disabled(disabled)
		if disabled {
			send.Secondary()
		} else {
			send.Primary()
		}
		if send.Clicked() {
			ui.After(func() { state.submitComposer(s) })
		}
		if multiline {
			trigger := ui.Button(m.Lines).Icon(lucideIcons[iconChevronDown]).IconOnly().Ghost().
				Size(composerOptionsWidth, composerSend).Shrink(0).
				HitWith(hitComposeOptions, m.Lines, gfx.HitOptions{Expandable: true, Expanded: c.lineOptions}).
				Tooltip(m.Lines).Disabled(disabled)
			if trigger.Clicked() {
				c.lineOptions, c.optionsOwner = !c.lineOptions, s.term
			}
			if c.lineOptions {
				state.declareComposerLines(s, trigger)
			}
		}
	})
}

func (state *State) declareComposerLines(s *Session, anchor ui.Box) {
	c := &state.commands.composer
	m := state.messages.PasteReview
	if s.term.commandDraftInterval == nil {
		s.term.commandDraftInterval = new(ui.Field)
	}
	interval := s.term.commandDraftInterval
	gap, valid := state.composerLineGap(interval.Text())
	intervalID := hitComposeGap.At(int(s.ID))
	spec := ui.PopoverSpec{
		Side: components.PopoverTop, Align: ui.End, Offset: 6,
		Width: 216, Padding: 10, InitialFocusID: intervalID, Instant: state.animationsOff,
	}
	ui.Popover(anchor, &c.lineOptions, spec, func() {
		ui.Column().FillWidth().Gap(composerGap).Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Gap(composerGap).Children(func() {
				ui.Text(m.SendInterval).FontSize(metrics.FontSizeS).Color(state.pal.muted).Grow(1).Ellipsis()
				ui.TextField(interval, m.SendInterval, strconv.Itoa(state.pasteLineDelayMS), ui.WithID(intervalID)).
					Size(64, composerSend).Shrink(0)
			})
			if !valid {
				ui.Text(m.SendIntervalRange).FontSize(metrics.FontSizeS).Color(state.pal.danger)
			}
			if ui.Button(m.Lines).Small().Primary().Height(composerSend).Self(ui.End).Hit(hitComposeLines, m.Lines).
				Disabled(!valid || interval.GetEditor().CompositionActive()).Clicked() {
				ui.After(func() {
					c.lineOptions, c.optionsOwner = false, nil
					state.submitComposerLines(s, gap)
				})
			}
		})
	})
}

func (state *State) composerLineGap(value string) (time.Duration, bool) {
	if value == "" {
		return time.Duration(state.pasteLineDelayMS) * time.Millisecond, true
	}
	delay, err := strconv.Atoi(value)
	return time.Duration(delay) * time.Millisecond, err == nil && delay >= 1 && delay <= maxPasteLineDelayMS
}

func (state *State) submitComposerLines(s *Session, gap time.Duration) {
	if state.modal != modalNone || !state.composerShown() || s != state.composerSession() || !s.canSendDraft() {
		return
	}
	field := s.term.draftField()
	value := field.Text()
	if strings.TrimSpace(value) == "" || field.GetEditor().CompositionActive() {
		return
	}
	state.completionFlushPendingCycle(s)
	state.sendDraft(s, value, gap)
}

func (state *State) composerKey(event gfx.KeyEvent) gfx.EventResult {
	if event.Key != gfx.KeyEnter && event.Key != gfx.KeyEscape {
		return gfx.EventResult{}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	s := state.composerSession()
	if event.Release || event.Repeat || s == nil || !state.composerShown() || event.Target != hitComposeInput.At(int(s.ID)) {
		return result
	}
	editor := s.term.draftField().GetEditor()
	if editor == nil || editor.CompositionActive() {
		return result
	}
	switch {
	case event.Key == gfx.KeyEscape:
		state.returnKeyboardToTerminal()
	case event.Modifiers == gfx.ModifierShift:
		editor.Insert("\n")
	case event.Modifiers == 0:
		state.submitComposer(s)
	}
	return result
}

func (state *State) composeSnippet(index int) {
	state.editCommandDraft(index, false)
}

func (state *State) editCommandDraft(index int, insert bool) {
	s := state.composerSession()
	if s == nil || state.modal != modalNone || index < 0 || index >= len(state.snippets.list) {
		return
	}
	entry := state.snippets.list[index]
	if !entry.canCompose() {
		return
	}
	if insert {
		if field := s.term.commandDraft; field != nil && field.GetEditor() != nil && field.GetEditor().CompositionActive() {
			return
		}
	}
	if snippetHasVariables(entry.Command) {
		state.openSnippetVariablesDialog(index, s.ID, false)
		state.snippetPrompt.compose = true
		state.snippetPrompt.insert = insert
		return
	}
	state.applyCommandDraft(s, entry.Command, insert)
}

func (entry *snippet) canCompose() bool { return entry.BoundHost == "" && !entry.Background }

func (state *State) applyCommandDraft(s *Session, value string, insert bool) {
	if !insert {
		state.loadCommandDraft(s, value)
		return
	}
	if !state.composerShown() || s != state.composerSession() {
		return
	}
	field := s.term.draftField()
	editor := field.GetEditor()
	if editor == nil {
		field.SetText(value)
	} else if !editor.CompositionActive() {
		editor.Paste(value)
	}
	state.pendingFocus = hitComposeInput.At(int(s.ID))
}

func (state *State) loadCommandDraft(s *Session, value string) {
	if !state.composerShown() {
		state.toggleComposer()
	}
	s.term.draftRecall = nil
	s.term.draftField().SetText(value)
	state.pendingFocus = hitComposeInput.At(int(s.ID))
}

func (state *State) submitComposer(s *Session) {
	if state.modal != modalNone || !state.composerShown() || s != state.composerSession() {
		return
	}
	field := s.term.draftField()
	value := field.Text()
	if strings.TrimSpace(value) == "" || field.GetEditor().CompositionActive() {
		return
	}
	if !s.canSendDraft() {
		state.showActionWarning(state.messages.Tools.CommandInput, state.messages.Tools.SnippetCancelled)
		return
	}
	state.completionFlushPendingCycle(s)
	if state.reviewTerminalPaste(s, value) {
		state.pasteReview.compose = true
		return
	}
	state.sendDraft(s, value, 0)
}

func (state *State) sendDraft(s *Session, value string, gap time.Duration) {
	owner, token := s.term, s.term.folderToken
	if state.guardTerminalText(s, app.TextEvent{Kind: app.TextPaste, Text: value}) {
		if state.modal == modalTerminalInput {
			state.inputConfirmation.compose = true
			state.inputConfirmation.draftGap = gap
		}
		return
	}
	if s.term != owner || owner.folderToken != token || !state.writeDraft(s, value, gap) {
		state.showActionWarning(state.messages.Tools.CommandInput, state.messages.Tools.SnippetCancelled)
	}
}

func (state *State) writeDraft(s *Session, value string, gap time.Duration) bool {
	if s != state.composerSession() || !s.canSendDraft() || strings.TrimSpace(value) == "" {
		return false
	}
	if gap > 0 {
		draft := s.term.draftField().Text()
		if !state.startPasteQueue(s, splitPasteLines(value), pasteOptions{isolated: true, draft: draft, submitLast: true, gap: gap}) {
			return false
		}
		state.pendingFocus = hitComposeInput.At(int(s.ID))
		return true
	}
	// Submit after the bracketed-paste closing marker. A plain paste ending in
	// CR already submitted the last line. The terminal applies the host's CRLF.
	input := encodeTerminalPaste(value, s.term)
	if len(input) == 0 {
		return false
	}
	if input[len(input)-1] != '\r' {
		input = append(input, '\r')
	}
	if !s.term.sendDraftInput(input) {
		return false
	}
	s.term.wipeDraft()
	state.pendingFocus = hitComposeInput.At(int(s.ID))
	return true
}

func (t *terminal) sendDraftInput(input []byte) bool {
	return t.deliverLogicalInput(injectionInput{bytes: input, logical: input, typing: true, draft: true}, false)
}

func (t *terminal) wipeDraft() {
	if t.draftRecall != nil {
		t.draftRecall.original.Wipe()
		t.draftRecall = nil
	}
	t.draftField().Wipe()
}
