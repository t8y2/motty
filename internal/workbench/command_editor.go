package workbench

import (
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"strings"

	"motty/internal/configstore"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	commandEditorHits       = tree.Feature("command-editor")
	hitCommandEditorToggle  = tree.ID(commandEditorHits, "toggle")
	hitCommandEditorDivider = tree.ID(commandEditorHits, "divider")
	commandEditorInputs     = tree.Sub(commandEditorHits, tree.Name("input"))
	commandEditorTitles     = tree.Sub(commandEditorHits, tree.Name("title"))
	hitCommandEditorNew     = tree.ID(commandEditorHits, "new")
	hitCommandEditorSave    = tree.ID(commandEditorHits, "save")
	hitCommandEditorSend    = tree.ID(commandEditorHits, "send")
	hitCommandEditorClose   = tree.ID(commandEditorHits, "close")
)

const (
	commandEditorHistoryLimit  = 50
	commandEditorMinHeight     = 148
	commandEditorStartHeight   = 288
	commandEditorHeaderHeight  = 36
	commandEditorDividerHeight = 7
)

type commandEditorView struct {
	field         ui.Field
	title         ui.Field
	editor        *text.Editor
	history       ui.ListState
	historyIndex  int
	selectedID    string
	open          bool
	height        float32
	resizing      bool
	pointerOffset float32
}

type commandEditorEntry struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Command string `json:"command"`
}

func commandEditorDefaultTitle(command string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	return strings.TrimSpace(text.SingleLine(line))
}

func (entry commandEditorEntry) label() string {
	if entry.Title != "" {
		return entry.Title
	}
	return commandEditorDefaultTitle(entry.Command)
}

func (view *commandEditorView) load(entry commandEditorEntry) {
	view.selectedID = entry.ID
	view.editor = text.NewEditor(entry.Command)
	view.field.Bind(view.editor)
	view.title.Bind(text.NewEditor(entry.Title))
}

func cleanCommandEditorHistory(saved map[string][]commandEditorEntry) map[string][]commandEditorEntry {
	if len(saved) == 0 {
		return nil
	}
	history := make(map[string][]commandEditorEntry, len(saved))
	for host, entries := range saved {
		if host == "" {
			continue
		}
		var kept []commandEditorEntry
		for _, entry := range entries {
			if entry.ID == "" || strings.TrimSpace(entry.Command) == "" || commandEditorEntryIndex(kept, entry.ID) >= 0 {
				continue
			}
			entry.Title = strings.TrimSpace(text.SingleLine(entry.Title))
			kept = append(kept, entry)
			if len(kept) == commandEditorHistoryLimit {
				break
			}
		}
		if len(kept) > 0 {
			history[host] = kept
		}
	}
	return history
}

func commandEditorEntryIndex(entries []commandEditorEntry, id string) int {
	return slices.IndexFunc(entries, func(entry commandEditorEntry) bool { return entry.ID == id })
}

func (state *State) commandEditorHostKey(session *Session) string {
	if session.HostID == localHostID {
		return "local"
	}
	if id := session.savedCatalogID(); id != "" {
		return "catalog:" + id
	}
	host := session.host
	if host.isSSH() {
		host.User = state.login(host)
	}
	return "endpoint:" + catalogIDFor(host) + "|" + session.jumpPath
}

func (state *State) saveCommandEditor(session *Session) {
	view := session.commandEditor
	if view == nil || !view.open || session.ID != state.activeSessionID || view.editor.CompositionActive() || view.title.GetEditor().CompositionActive() {
		return
	}
	command := view.editor.String()
	if strings.TrimSpace(command) == "" {
		return
	}
	host := state.commandEditorHostKey(session)
	previous := state.commandEditorHistory[host]
	entry := commandEditorEntry{ID: view.selectedID, Title: strings.TrimSpace(text.SingleLine(view.title.Text())), Command: command}
	index := commandEditorEntryIndex(previous, entry.ID)
	var updated []commandEditorEntry
	if index >= 0 {
		if previous[index] == entry {
			return
		}
		updated = slices.Clone(previous)
		updated[index] = entry
	} else {
		entry.ID = rand.Text()
		updated = append([]commandEditorEntry{entry}, previous[:min(len(previous), commandEditorHistoryLimit-1)]...)
	}
	previousHistory := state.commandEditorHistory
	state.commandEditorHistory = maps.Clone(previousHistory)
	if state.commandEditorHistory == nil {
		state.commandEditorHistory = make(map[string][]commandEditorEntry)
	}
	state.commandEditorHistory[host] = updated
	if err := state.saveWithResultModeRecovery(false, false, true); err != nil {
		// Discard the pending save before loading the latest history.
		state.commandEditorHistory = previousHistory
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.reloadSettings())
		}
		m := state.messages.CommandEditor
		state.showActionFailure(m.Title, err, m.SaveFailed)
		return
	}
	view.selectedID = entry.ID
}

func (state *State) toggleCommandEditor() {
	session, ok := state.terminalSideRailSession()
	if !ok || session.commandEditorDesktop() {
		return
	}
	if view := session.commandEditor; view != nil && view.open {
		state.closeCommandEditor(session)
		return
	}
	if session.commandEditor == nil {
		session.commandEditor = &commandEditorView{height: commandEditorStartHeight, historyIndex: -1}
		session.commandEditor.load(commandEditorEntry{})
	}
	session.commandEditor.open = true
	state.pendingFocus = commandEditorInputs.At(int(session.ID))
	state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
}

func (state *State) closeCommandEditor(session *Session) {
	view := session.commandEditor
	view.open, view.resizing = false, false
	state.pendingFocus = state.activeTerminalFocusHit()
	state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
}

func (state *State) workspaceCommandEditor(id layoutcore.WorkspaceID) *commandEditorView {
	pane, _ := state.deck.Pane(id, state.deck.ActivePane(id))
	if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && state.paintsTerminalPane(session) {
		if view := session.commandEditor; view != nil && view.open {
			return view
		}
	}
	return nil
}

func (view *commandEditorView) extent(height float32) float32 {
	return min(view.height, max(0, height-minPaneHeight))
}

func (state *State) commandEditorResize(event gfx.PointerEvent) gfx.EventResult {
	if state.modal != modalNone || !state.terminalPage() {
		return gfx.EventResult{}
	}
	id := state.deck.ActiveWorkspace()
	view := state.workspaceCommandEditor(id)
	if view == nil {
		return gfx.EventResult{}
	}
	frame := state.workspaceBottomPanelBounds(id, event.Viewport)
	if event.Kind == gfx.PointerDown && event.Target == hitCommandEditorDivider && event.Button == gfx.PointerButtonPrimary {
		view.pointerOffset = event.Y - (frame.Y + frame.Height - view.extent(frame.Height))
		view.resizing = true
	}
	if !view.resizing {
		return gfx.EventResult{}
	}
	switch event.Kind {
	case gfx.PointerMove, gfx.PointerUp:
		view.height = min(max(frame.Y+frame.Height-event.Y+view.pointerOffset, commandEditorMinHeight), max(commandEditorMinHeight, frame.Height-minPaneHeight))
		state.fitWorkspaceTerminals(id)
	}
	if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit {
		view.resizing = false
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) declareCommandEditor() {
	id := state.deck.ActiveWorkspace()
	view := state.workspaceCommandEditor(id)
	if view == nil {
		return
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session == nil || session.commandEditor != view {
		return
	}
	frame := state.workspaceBottomPanelBounds(id, state.viewport)
	height := view.extent(frame.Height)
	if height <= 0 || frame.Width <= 0 {
		return
	}
	m, p := state.messages.CommandEditor, state.pal
	input := commandEditorInputs.At(int(session.ID))
	title := commandEditorTitles.At(int(session.ID))
	ui.Part("command-editor")
	ui.Column().Absolute().Left(frame.X).Top(frame.Y+frame.Height-height).
		Size(frame.Width, height).Clip().Background(p.workspace).Children(func() {
		ui.Slot().Height(commandEditorDividerHeight).FillWidth().Background(p.surface).
			HitWith(hitCommandEditorDivider, m.Resize, gfx.HitOptions{SkipFocus: true, Cursor: gfx.PointerCursorResizeVertical}).
			Draw(func(d *ui.DrawContext) {
				d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y, Width: d.Rect.Width, Height: 1}, p.line)
				d.Canvas.Fill(gfx.Rect{X: d.Rect.X + (d.Rect.Width-26)/2, Y: d.Rect.Y + 3, Width: 26, Height: 1}, p.muted)
			})
		ui.Row().Height(commandEditorHeaderHeight).PadX(10).Gap(8).Items(ui.Center).Background(p.shell).Children(func() {
			ui.Icon(lucideIcons[iconFilePen]).Size(16, 16).Shrink(0)
			ui.Text(m.Title).Weight(gfx.WeightSemibold).Color(p.text).Shrink(0)
			ui.Text(session.Title).Color(p.muted).Grow(1).Ellipsis()
			empty := strings.TrimSpace(view.editor.String()) == "" || view.editor.CompositionActive()
			if ui.Button(m.Save).Secondary().Small().Shrink(0).Hit(hitCommandEditorSave, m.Save).Disabled(empty || view.title.GetEditor().CompositionActive()).Clicked() {
				ui.After(func() { state.saveCommandEditor(session) })
			}
			if ui.Button(m.Send).Primary().Small().Shrink(0).Hit(hitCommandEditorSend, m.Send).Disabled(empty || !session.commandEditorCanSend()).Clicked() {
				ui.After(func() { state.sendCommandEditor(session) })
			}
			if ui.Button(m.Close).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.Close).Hit(hitCommandEditorClose, m.Close).Clicked() {
				ui.After(func() { state.closeCommandEditor(session) })
			}
		})
		ui.Slot().Height(1).FillWidth().Background(p.line)
		ui.Row().Grow(1).FillWidth().Clip().Children(func() {
			state.declareCommandEditorHistory(view, state.commandEditorHistory[state.commandEditorHostKey(session)], input, min(240, frame.Width*.36))
			ui.Slot().Width(1).FillHeight().Background(p.line)
			ui.Column().Grow(1).MinWidth(0).FillHeight().Pad(8).Gap(5).Children(func() {
				placeholder := commandEditorDefaultTitle(view.editor.String())
				if placeholder == "" {
					placeholder = m.NamePlaceholder
				}
				ui.Row().FillWidth().Height(30).Shrink(0).Gap(8).Items(ui.Center).Children(func() {
					ui.Text(m.Name).Weight(gfx.WeightMedium).Color(p.text).Shrink(0).LabelFor(title)
					ui.TextField(&view.title, m.Name, placeholder, ui.WithID(title)).Grow(1).Height(30)
				})
				ui.Text(m.Command).Weight(gfx.WeightMedium).Color(p.text).LabelFor(input)
				ui.TextArea(&view.field, m.Command, m.Placeholder, ui.WithID(input)).FillWidth().Grow(1).Mono()
			})
		})
	})
}

func (state *State) declareCommandEditorHistory(view *commandEditorView, history []commandEditorEntry, input gfx.ID, width float32) {
	m, p := state.messages.CommandEditor, state.pal
	selected := commandEditorEntryIndex(history, view.selectedID)
	// Restore the row by ID when saving, clearing the draft, or changing history.
	// Leave the list's selection alone when it moved by keyboard or pointer.
	if selected != view.historyIndex {
		view.history.Select(selected)
	}
	ui.Column().Width(width).Shrink(0).FillHeight().Pad(8).Gap(5).Clip().Background(p.shell).Children(func() {
		ui.Row().Height(28).Items(ui.Center).Gap(4).Children(func() {
			ui.Text(m.History).Weight(gfx.WeightSemibold).Color(p.text).Grow(1).Ellipsis()
			if ui.Button(m.New).Icon(lucideIcons[iconPlus]).IconOnly().Secondary().Size(28, 28).Shrink(0).Tooltip(m.New).Hit(hitCommandEditorNew, m.New).Clicked() {
				ui.After(func() {
					view.load(commandEditorEntry{})
					state.pendingFocus = input
				})
			}
		})
		if len(history) == 0 {
			ui.Text(m.EmptyHistory).Color(p.muted).FillWidth()
			return
		}
		ui.List(&view.history, len(history), func(row ui.ListRow) {
			label := history[row.Index].label()
			row.Element.Height(32).PadX(8).Label(label).Radius(cornerPx(6)).Children(func() {
				ui.Row().Fill().Items(ui.Center).Children(func() {
					ui.Text(label).Mono().FontSize(metrics.FontSizeS).Color(p.text).Grow(1).Ellipsis()
				})
			})
			if row.Index == view.history.Selected() {
				row.Element.Background(p.surfaceSoft)
			}
		}).Label(m.History).Grow(1).FillWidth()
		if selected != view.historyIndex && view.history.Selected() != selected {
			// Select clamps to the row count from the previous declaration.
			view.history.Select(selected)
			ui.Canvas().RequestFrameIn(0)
		}
		if index := view.history.Selected(); index >= 0 && index != selected {
			view.load(history[index])
			ui.Canvas().RequestFrameIn(0)
		}
		view.historyIndex = view.history.Selected()
	})
}

func (session *Session) commandEditorDesktop() bool {
	return session.desk != nil || session.host.isDesktop() || session.dialedProtocol.isDesktop()
}

func (session *Session) commandEditorCanSend() bool {
	t := session.term
	return t != nil && t.shell != nil && !t.ended && !t.transferHoldsInput
}

func (state *State) sendCommandEditor(session *Session) {
	view := session.commandEditor
	if state.modal != modalNone || view == nil || !view.open || session.ID != state.activeSessionID ||
		view.editor.CompositionActive() || session.commandEditorDesktop() {
		return
	}
	command := view.editor.String()
	if strings.TrimSpace(command) == "" {
		return
	}
	var sent bool
	if strings.ContainsAny(command, "\r\n") {
		sent = state.pasteTerminalText(session, command, true)
	} else {
		sent = state.sendCommandEditorLine(session, command)
	}
	if !sent {
		m := state.messages.CommandEditor
		state.showActionWarning(m.Title, m.SendFailed)
	}
}

func (state *State) sendCommandEditorLine(session *Session, command string) bool {
	if !session.commandEditorCanSend() {
		return false
	}
	state.completionFlushPendingCycle(session)
	logical := append([]byte(command), '\r')
	wire := logical
	if session.host.EnterCRLF {
		wire = append(wire, '\n')
	}
	if !session.commandEditorCanSend() || !session.term.sendLogicalInput(wire, logical, true, true, false, true) {
		return false
	}
	state.pendingFocus = state.activeTerminalFocusHit()
	return true
}
