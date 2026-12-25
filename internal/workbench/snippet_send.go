package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"

	"motty/internal/term"
)

// The picker sends an editable draft once. Filling it from the library
// never runs a command or changes which sessions the user has selected.

var (
	hitSnippetSendInput  = tree.ID(commandPaletteHits, "send-input")
	hitSnippetSendButton = tree.ID(commandPaletteHits, "send-button")
	hitSendRun           = tree.ID(commandPaletteHits, "send-run")
	hitSendPickList      = tree.Sub(commandPaletteHits, tree.Name("send-target-session")) // + session id
)

type sendTarget uint8

const (
	sendCurrent sendTarget = iota
	sendAll
	sendChosen
)

// snippetSender is what the picker's send form remembers while the app runs.
// The command is cleared whenever the picker opens; the target, the Enter
// choice and the ticked terminals stay, so a second command goes where the
// first one did.
type snippetSender struct {
	input      text.Editor
	field      ui.Field
	focusInput bool
	sourceID   string
	lines      bool
	choice     int
	choices    []int
	target     sendTarget
	// noRun is the inverse of "press Enter", so the zero value runs the command.
	noRun  bool
	chosen []uint32
}

func (sender *snippetSender) resetDraft() {
	sender.input = text.Editor{}
	sender.field = ui.Field{}
	sender.field.Bind(&sender.input)
	sender.sourceID, sender.lines, sender.focusInput = "", false, false
}

func (sender *snippetSender) runs() bool { return !sender.noRun }

func (sender *snippetSender) isChosen(id uint32) bool { return slices.Contains(sender.chosen, id) }

// sendTargetChoices are the form's targets, in the order they are shown.
var sendTargetChoices = [...]sendTarget{sendCurrent, sendAll, sendChosen}

func (state *State) sendTargetLabel(target sendTarget) string {
	m := state.messages.Tools
	switch target {
	case sendAll:
		return m.SendTargetAll
	case sendChosen:
		return m.SendTargetChosen
	}
	return m.SendTargetCurrent
}

// canTakeCommand reports whether a command typed now would reach this session.
func canTakeCommand(session *Session) bool {
	return session.term != nil && session.term.shell != nil && !session.term.ended
}

func canTakePickerCommand(session *Session) bool {
	return canTakeCommand(session) && !session.term.transferHoldsInput
}

// sendTargets walks the same live sessions for the button count and delivery.
// Counting must not allocate a slice of session pointers on every paint.
func (state *State) sendTargets(visit func(*Session)) int {
	sender := &state.snippetSend
	n := 0
	for i := range state.sessions {
		session := &state.sessions[i]
		if sender.target == sendCurrent && session.ID != state.activeSessionID || sender.target == sendChosen && !sender.isChosen(session.ID) {
			continue
		}
		if !canTakePickerCommand(session) {
			continue
		}
		n++
		if visit != nil {
			visit(session)
		}
	}
	return n
}

// Keep the search when switching between command lists. A terminal filter
// and a command filter belong to different lists.
func (state *State) applySendTarget(previous sendTarget) {
	palette := &state.commandPalette
	if previous == sendChosen || state.snippetSend.target == sendChosen {
		palette.search = text.Editor{}
	}
	palette.filtered = false
	state.rebuildCommandPalette()
}

// toggleSendSession ticks or unticks one terminal in the list of choices, and
// keeps the list where it was.
func (state *State) toggleSendSession(id uint32) {
	sender := &state.snippetSend
	if sender.isChosen(id) {
		sender.chosen = slices.DeleteFunc(sender.chosen, func(chosen uint32) bool { return chosen == id })
	} else {
		sender.chosen = append(sender.chosen, id)
	}
	palette := &state.commandPalette
	scroll, target := palette.scroll, hitSendPickList.At(int(id))
	state.rebuildCommandPalette()
	palette.selectTarget(target)
	palette.scroll = min(max(scroll, 0), palette.maxScroll())
}

// rebuildSendTargetPicker lists the terminals a command can be sent to, each
// with a tick when chosen. Chosen terminals that are gone are forgotten here.
func (state *State) rebuildSendTargetPicker() {
	palette, sender := &state.commandPalette, &state.snippetSend
	sender.chosen = slices.DeleteFunc(sender.chosen, func(id uint32) bool {
		session, ok := state.sessionByIDPointer(id)
		return !ok || !canTakePickerCommand(session)
	})
	for index := range state.sessions {
		session := &state.sessions[index]
		if !canTakePickerCommand(session) {
			continue
		}
		palette.addDetailed(session.Title, state.sessionAddress(session.host), hitSendPickList.At(int(session.ID)))
		last := &palette.entries[len(palette.entries)-1]
		last.checkable, last.checked = true, sender.isChosen(session.ID)
	}
	palette.rawQuery = ""
	palette.query = ""
	palette.filtered = false
	state.refreshCommandPalette()
}

func (state *State) fillSnippetSend(index int) {
	if state.modal != modalCommandPalette || !state.commandPalette.snippets || state.snippetSend.target == sendCurrent || index < 0 || index >= len(state.snippets.list) || state.snippetSend.input.CompositionActive() {
		return
	}
	entry := state.snippets.list[index]
	if !entry.canCompose() {
		return
	}
	if snippetHasVariables(entry.Command) {
		state.openSnippetVariablesDialog(index, 0, false)
		state.snippetPrompt.fillSend = true
		return
	}
	state.applySendSnippet(index, entry.Command)
}

func (state *State) applySendSnippet(index int, command string) {
	entry := &state.snippets.list[index]
	if state.commandPalette.usesSnippetTree() {
		state.commandPalette.selectTarget(hitSnippetSendList.At(index))
		state.commandPalette.follow()
	}
	sender := &state.snippetSend
	sender.input.SetSelection(text.Range{End: sender.input.RuneCount()})
	sender.input.Paste(command)
	sender.sourceID, sender.lines = entry.recordID, entry.Lines
	// Never turn execution back on after the user has opted out.
	if !entry.Run {
		sender.noRun = true
	}
	sender.focusInput = true
}

// submitSend types the form's command into the chosen terminals.
func (state *State) submitSend() {
	m := state.messages.Tools
	sender := &state.snippetSend
	command := sender.input.String()
	if sender.input.CompositionActive() || strings.TrimSpace(command) == "" {
		return
	}
	var lines []string
	if sender.lines && strings.ContainsAny(command, "\r\n") {
		lines = splitPasteLines(command)
	}
	sent := 0
	targets := state.sendTargets(func(session *Session) {
		if len(lines) > 0 {
			if state.startPasteQueue(session, lines, pasteOptions{submitLast: sender.runs(), gap: pasteLineGap, isolated: sender.target != sendCurrent}) {
				sent++
			}
			return
		}
		input := term.EncodePaste(command, session.term.screen.Modes().BracketedPaste && strings.Contains(command, "\n"))
		if sender.runs() {
			input = append(input, '\r')
		}
		// The current terminal types like the user does, so a broadcasting tab
		// repeats the command in its panes; the others are named one by one.
		// Only the current terminal follows keyboard broadcast. Explicit
		// targets must each get one copy, even inside a broadcasting tab.
		accepted := state.sendReviewedTerminalInput(session, input, sender.target == sendCurrent)
		if accepted {
			sent++
		}
		if state.modal == modalCommandSafety { return }
	})
	if targets == 0 {
		if sender.target == sendChosen && len(sender.chosen) == 0 {
			state.showActionWarning(m.SnippetsTitle, m.StatusSendChooseNone)
		} else {
			state.showActionWarning(m.SnippetsTitle, m.StatusSendNoTarget)
		}
		return
	}
	// The current terminal types like the user does, so a broadcasting tab
	// repeats the command in its panes; the others are named one by one.
	// Only the current terminal follows keyboard broadcast. Explicit targets
	// must each get one copy, even inside a broadcasting tab.
	accepted := state.sendReviewedTerminalInput(session, input, sender.target == sendCurrent)
	if accepted {
		sent++
	}
<<<<<<< HEAD
	if state.modal == modalCommandSafety { return }
=======
	state.sendReviewedTargets(batch, func(session *Session) []byte {
		input := term.EncodePaste(command, session.term.screen.Modes().BracketedPaste && strings.Contains(command, "\n"))
		if run {
			input = append(input, '\r')
		}
		return input
	}, 0, func(sent int) {
		if sent == 0 {
			state.showActionWarning(m.SnippetsTitle, m.StatusSnippetNotConnected)
			return
		}
		sender.input = text.Editor{}
		state.closeCommandPalette()
		state.returnKeyboardToTerminal()
		state.status = fmt.Sprintf(m.StatusSendSentFmt, sent)
>>>>>>> a56aeef2 (fix(terminal): make command safety opt-in and address review)
	})
	if targets == 0 {
		if sender.target == sendChosen && len(sender.chosen) == 0 {
			state.showActionWarning(m.SnippetsTitle, m.StatusSendChooseNone)
		} else {
			state.showActionWarning(m.SnippetsTitle, m.StatusSendNoTarget)
		}
		return
	}
	if sent == 0 {
		state.showActionWarning(m.SnippetsTitle, m.StatusSnippetNotConnected)
		return
	}
	sender.field.Wipe()
	state.closeCommandPalette()
	// The form took the keyboard while it was up. Whichever targets it used,
	// the terminal page is what stays on screen, so the terminal takes the
	// keyboard back; off that page or under a dialog the request is dropped.
	state.returnKeyboardToTerminal()
	state.status = fmt.Sprintf(m.StatusSendSentFmt, sent)
}

// clickSnippetSend handles the controls of the send form.
func (state *State) clickSnippetSend(id gfx.ID) bool {
	if !state.commandPalette.snippets {
		return false
	}
	switch id {
	case hitSendRun:
		state.snippetSend.noRun = !state.snippetSend.noRun
	case hitSnippetSendButton:
		state.submitSend()
	case hitSnippetSendInput:
	default:
		return false
	}
	return true
}

// A checkmark is the send decision. The quieter row highlight follows
// keyboard navigation and hover without suggesting a change to the targets.
func (state *State) declareSendTargetRow(entry commandPaletteEntry, visible int) {
	id := hitCommandPaletteItems.At(visible)
	row := ui.Row().Height(30).PadX(10).Gap(10).Items(ui.Center).Shrink(0).Radius(radius.item)
	canvas := ui.Canvas()
	highlight := entry.checked
	if _, inList := canvas.Focused().In(hitCommandPaletteItems); inList || canvas.Focused() == hitCommandPaletteSearch {
		highlight = state.commandPalette.selected == visible
	}
	if highlight || canvas.Hovered() == id {
		row.Background(state.pal.surfaceHot)
	}
	row.HitOutset(2, 0, 2, 0).LabelFor(id).Label(entry.label).Children(func() {
		ui.Checkbox(state.pageFlag(entry.checked), entry.label).Hit(id, entry.label).Color(state.pal.text).Grow(1).MinWidth(0)
		if entry.detail != "" {
			ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis().MaxWidth(state.commandPalette.bodyWidth * 0.45).Shrink(0)
		}
	})
}

// The terminal checklist replaces the library in the chosen-session view.
// Its search stays intact when a command is picked, even with a filter set.
func (state *State) declareSendSnippetChoice() {
	sender, m := &state.snippetSend, state.messages.Tools
	sender.choices = sender.choices[:0]
	for i := range state.snippets.list {
		if state.snippets.list[i].canCompose() {
			sender.choices = append(sender.choices, i)
		}
	}
	if len(sender.choices) == 0 {
		return
	}
	sender.choice = -1
	box := ui.Combobox(&sender.choice, sender.choices, func(i int) string { return state.snippets.list[i].Name }, m.SendChooseSnippet).
		Describe(func(i int) ui.ComboboxOption {
			sn := &state.snippets.list[sender.choices[i]]
			return ui.ComboboxOption{Label: sn.Name, Detail: sn.Group, Search: sn.Command}
		}).Placeholder(m.SendChooseSnippet).Empty(m.SnippetPickerEmpty).
		Width(min(214, state.commandPalette.bodyWidth*0.42)).Height(36).Shrink(0)
	if box.Changed() && sender.choice >= 0 {
		index := sender.choice
		ui.After(func() { state.fillSnippetSend(index) })
	}
}

func (state *State) declareSnippetSend() {
	sender, m := &state.snippetSend, state.messages.Tools
	ui.Slot().FillWidth().Height(1).Background(state.pal.line).MarginTop(12).Shrink(0)
	ui.TextArea(&sender.field, m.SendCommandLabel, m.SendCommandPlaceholder, ui.WithID(hitSnippetSendInput), ui.ShowScrollbar()).
		Mono().EnterRouting(sender.target == sendCurrent).LineHeight(20).PadSides(7, 10, 7, 10).FillWidth().MarginTop(12).Shrink(0).MinHeight(36).AutoGrow(4)
	if sender.focusInput {
		ui.Canvas().RequestFocusOnce(hitSnippetSendInput)
		sender.focusInput = false
	}
}

func (state *State) declareSnippetSendFooter() {
	sender, m := &state.snippetSend, state.messages.Tools
	if state.commandBarSwitchShown() {
		state.declareDialogCheck(hitCommandsBarToggle, m.CommandsBarShow, state.commands.shown, 0, 0)
	}
	ui.Spacer().Grow(1)
	state.declareDialogCheck(hitSendRun, m.SendRun, sender.runs(), 0, 0)
	count := state.sendTargets(nil)
	label := m.SendCommandButton
	if sender.target != sendCurrent {
		label = fmt.Sprintf("%s (%d)", label, count)
	}
	button := ui.Button(label).Hit(hitSnippetSendButton, label).MinWidth(92).Shrink(0)
	if count == 0 || sender.input.CompositionActive() || strings.TrimSpace(sender.input.String()) == "" {
		button.Secondary().Disabled(true)
	} else {
		button.Primary()
	}
}
