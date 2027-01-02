package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (state *State) shortcutActionLabel(action shortcutAction) string {
	messages := state.messages
	switch action {
	case shortcutCommandPalette:
		return messages.ShortcutCommandPalette
	case shortcutNewWindow:
		return messages.NewWindow
	case shortcutFind:
		return messages.ShortcutFind
	case shortcutCopy:
		return messages.ShortcutCopy
	case shortcutCut:
		return messages.ShortcutCut
	case shortcutPaste:
		return messages.ShortcutPaste
	case shortcutNewTab:
		return messages.ShortcutNewTab
	case shortcutDuplicateTab:
		return messages.MenuDuplicateTab
	case shortcutDuplicateTerminal:
		return messages.ShortcutDuplicateTerminal
	case shortcutTerminalFolder:
		return messages.ShortcutTerminalFolder
	case shortcutLocalTerminal:
		return messages.ShortcutLocalTerminal
	case shortcutCloseTab:
		return messages.ShortcutCloseTab
	case shortcutDisconnect:
		return messages.MenuDisconnect
	case shortcutNextTab:
		return messages.ShortcutNextTab
	case shortcutPreviousTab:
		return messages.ShortcutPreviousTab
	case shortcutTabNumber:
		return messages.ShortcutTabNumber
	case shortcutPanePrevious:
		return messages.PanePrevious
	case shortcutPaneNext:
		return messages.PaneNext
	case shortcutPaneSplitHorizontal:
		return messages.PaneSplitHorizontal
	case shortcutPaneSplitVertical:
		return messages.PaneSplitVertical
	case shortcutPaneResizeLeft:
		return messages.PaneResize + " ←"
	case shortcutPaneResizeRight:
		return messages.PaneResize + " →"
	case shortcutPaneResizeUp:
		return messages.PaneResize + " ↑"
	case shortcutPaneResizeDown:
		return messages.PaneResize + " ↓"
	case shortcutPaneMaximize:
		return messages.PaneMaximizeToggle
	case shortcutPaneClose:
		return messages.PaneClose
	case shortcutFilesPath:
		return messages.ShortcutFilesPath
	case shortcutSFTP:
		return messages.SFTPFiles
	case shortcutAddSelectionToAI:
		return messages.AIPanel.MenuAddSelection
	case shortcutAssistant:
		return messages.AIPanel.Toggle
	case shortcutHostsPanel:
		return messages.HostsPanel.Toggle
	case shortcutZoomIn:
		return messages.Tools.ZoomIn
	case shortcutZoomOut:
		return messages.Tools.ZoomOut
	case shortcutZoomReset:
		return messages.Tools.ZoomReset
	case shortcutHistory:
		return messages.History.Title
	case shortcutClearScreen:
		return messages.ShortcutClearScreen
	case shortcutWordWrap:
		return messages.Tools.MenuWordWrap
	case shortcutCompletion:
		return messages.Completion.Open
	case shortcutSnippetPicker:
		return messages.Tools.SnippetsTitle
	case shortcutAcceptSuggestion:
		return messages.Completion.AcceptHintAction
	case shortcutSettings:
		return messages.NavSettings
	case shortcutBroadcast:
		return messages.Tools.BroadcastStart
	case shortcutBroadcastAll:
		return messages.Tools.BroadcastAllStart
	case shortcutAppLock:
		return messages.AppLock.Lock
	case shortcutSelectAll:
		return messages.ShortcutSelectAll
	default:
		return ""
	}
}

func (state *State) openShortcutCapture(action shortcutAction) {
	if action <= shortcutNone || action >= shortcutActionCount {
		return
	}
	state.globalShortcutCapture = false
	state.globalShortcutSuspended = false
	state.shortcutCapture = action
	state.shortcutError = ""
	state.modal = modalShortcutCapture
}

func (state *State) clickShortcutCapture(id gfx.ID) {
	switch id {
	case hitShortcutCaptureReset:
		if state.globalShortcutCapture {
			state.captureGlobalShortcut(gfx.KeyEvent{}, defaultGlobalToggleShortcut())
			return
		}
		defaults := defaultShortcuts()
		chord := defaults.chords.Chord(state.shortcutCapture)
		if !chord.Valid() {
			if state.shortcuts.unbind(state.shortcutCapture) {
				state.save()
			}
			state.modal = modalNone
			state.shortcutCapture = shortcutNone
			state.shortcutError = ""
			return
		}
		state.captureShortcut(gfx.KeyEvent{}, chord)
	case hitShortcutCaptureDelete:
		if state.globalShortcutCapture {
			state.clearGlobalToggleShortcut()
			return
		}
		state.clearShortcut(state.shortcutCapture)
	case hitShortcutCaptureDismiss, hitShortcutCaptureClose, hitShortcutCaptureCancel:
		state.cancelShortcutCapture()
	}
}

// shortcutRowHeight leaves room for each action and its chord.
const shortcutRowHeight = float32(54)

type completionKeyHelp struct {
	label, keys, hint string
}

// The keyboard page and search index describe the same active Tab binding.
func (state *State) completionKeys() [6]completionKeyHelp {
	m := state.messages.Completion
	tab := completionKeyHelp{m.KeysShell, "Tab", ""}
	if state.history.tabCycle {
		tab = completionKeyHelp{m.KeysCycle, "Tab / Shift+Tab", m.KeysCycleHint}
	}
	return [6]completionKeyHelp{
		{m.KeysAccept, state.acceptSuggestionKeyLabel(), ""},
		{m.KeysAcceptWord, "Alt+→ / Ctrl+→", ""},
		{m.KeysSelect, "↑ ↓ PgUp PgDn Home End", ""},
		tab,
		{m.KeysInsert, "Enter", ""},
		{m.KeysClose, "Esc", ""},
	}
}

// acceptSuggestionKeyLabel is the keys column of the accept row: the configured
// chord, End while the default arrow keeps its alias, or a dash when the user
// removed the binding. The text is kept with the shortcut labels, so painting
// the page joins no strings.
func (state *State) acceptSuggestionKeyLabel() string { return state.shortcuts.acceptKeys }

// paintShortcutSettings is the Keyboard shortcuts category: one row per action
// with its chord on a button that opens the capture dialog. The page header
// holds the way back to the defaults.
func (state *State) paintShortcutSettings(page *settingsPage) {
	messages := state.messages
	page.rowHeight = shortcutRowHeight
	page.groups(func() {
		if state.options.SetGlobalToggleShortcut != nil {
			description := state.globalToggleError
			if description == "" && state.globalToggleTriggerUnset {
				description = messages.ShortcutsGlobalPortalManualBind
			}
			page.group(messages.ShortcutsGlobalGroup, func() {
				page.actionRow(messages.ShortcutGlobalToggle, description, false,
					components.ButtonAction{ID: hitShortcutGlobalToggle, Label: state.globalToggleLabel(), Variant: components.ButtonDefault})
			})
		}
		if primaryModifier == gfx.ModifierMeta {
			page.group(messages.ShortcutsDesktopGroup, func() {
				page.toggleRow(messages.ShortcutsDesktopCommandCtrl, messages.ShortcutsDesktopCommandCtrlDesc, !state.desktopCommandCtrlOff, hitShortcutDesktopCtrl)
				// What Command+C and the like reach the remote as, one chord a
				// row, as the completion keys are listed below. The keys are key
				// caps and stay as they are in every language. The rows share
				// their names with the shortcuts below, which a search for them
				// opens; the switch above is found by these words too.
				page.unanchored = true
				for _, pair := range state.desktopCommandCtrlKeys() {
					page.line(pair.label, "", 180).Children(func() {
						ui.Row().Items(ui.Center).Gap(6).Children(func() {
							ui.Text(pair.mac).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
							ui.Text("→").FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
							ui.Text(pair.win).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
						})
					})
				}
				page.unanchored = false
			})
		}
		page.group("", func() {
			page.toggleRow(messages.ShortcutsTerminalPriority, messages.ShortcutsTerminalPriorityDescription, state.terminalShortcutPriority, hitShortcutPriority)
			if state.closeTabCtrlW() {
				page.toggleRow(messages.ShortcutsCtrlWCloseTab, "", state.terminalCtrlWCloseTab, hitShortcutCtrlWCloseTab)
			}
		})
		// The filter narrows the groups under it; a group with no match is not
		// shown, and no group at all says so.
		if !state.shortcutFilterBound {
			state.shortcutFilterField.Bind(&state.shortcutFilter)
			state.shortcutFilterBound = true
		}
		if state.shortcutFilterKey == nil {
			state.shortcutFilterKey = state.shortcutFilterKeyEvent
		}
		field := ui.TextField(&state.shortcutFilterField, messages.ShortcutsFilter, messages.ShortcutsFilter, ui.WithID(hitShortcutFilter)).
			Icon(lucideIcons[iconSearch]).FillWidth().Height(34).MarginSides(0, 0, 16, 0).OnKey(state.shortcutFilterKey)
		if state.shortcutFilter.RuneCount() > 0 {
			field = field.Action(lucideIcons[iconClose], messages.SearchClear)
			if field.ActionClicked() {
				state.clearShortcutFilter()
			}
		}
		filter, shown := state.shortcutFilterText(), false
		for _, group := range shortcutGroups {
			any := false
			for _, action := range group.actions {
				if state.shortcutMatches(action, filter) {
					any = true
					break
				}
			}
			if !any {
				continue
			}
			shown = true
			page.groupAt("\x00shortcuts-"+group.title(state), group.title(state), func() {
				for _, action := range group.actions {
					if !state.shortcutMatches(action, filter) {
						continue
					}
					page.actionRow(state.shortcutActionLabel(action), "", false,
						components.ButtonAction{ID: hitShortcutRowList.At(int(action - 1)), Label: state.shortcuts.labels[action], Variant: components.ButtonDefault})
				}
			})
		}
		if !shown {
			ui.Text(messages.ShortcutsFilterNone).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18).MarginSides(0, 0, 16, 0)
		}
		page.group(messages.Completion.KeysGroup, func() {
			for _, help := range state.completionKeys() {
				if help.label == messages.Completion.KeysSelect {
					page.lineSlot(gfx.ID{}, help.label, "", 328, true, func() {
						ui.Flow().Gap(10).LineGap(4).Justify(ui.End).Children(func() {
							ui.Kbd("↑", "↓")
							ui.Kbd("PgUp", "PgDn")
							ui.Kbd("Home", "End")
						})
					})
					continue
				}
				page.lineWith(help.label, help.hint, 180, func() {
					if help.keys == "—" {
						ui.Text(help.keys).FontSize(metrics.FontSizeS).Color(state.pal.muted)
						return
					}
					first, alternate, _ := strings.Cut(help.keys, " / ")
					ui.Kbd(first)
					if alternate != "" {
						ui.Kbd(alternate).MarginSides(0, 0, 0, 10)
					}
				})
			}
		})
	})
}

// desktopCommandCtrlRow is one row of the list under the remote desktop switch:
// an action, the Mac chord and the Windows chord it reaches the remote as.
type desktopCommandCtrlKey struct {
	label string
	mac   string
	win   string
}

// desktopCommandCtrlKeys lists, for the switch above it, what each Mac editing,
// find and file chord reaches the remote as.
func (state *State) desktopCommandCtrlKeys() []desktopCommandCtrlKey {
	m := state.messages
	return []desktopCommandCtrlKey{
		{m.ShortcutsDesktopCommandCtrlCopy, "Command+C", "Ctrl+C"},
		{m.ShortcutsDesktopCommandCtrlCut, "Command+X", "Ctrl+X"},
		{m.ShortcutsDesktopCommandCtrlPaste, "Command+V", "Ctrl+V"},
		{m.ShortcutsDesktopCommandCtrlSelectAll, "Command+A", "Ctrl+A"},
		{m.ShortcutsDesktopCommandCtrlUndo, "Command+Z", "Ctrl+Z"},
		{m.ShortcutsDesktopCommandCtrlRedo, "Command+Shift+Z", "Ctrl+Shift+Z"},
		{m.ShortcutsDesktopCommandCtrlRedo, "Command+Y", "Ctrl+Y"},
		{m.ShortcutsDesktopCommandCtrlFind, "Command+F", "Ctrl+F"},
		{m.ShortcutsDesktopCommandCtrlSave, "Command+S", "Ctrl+S"},
		{m.ShortcutsDesktopCommandCtrlOpen, "Command+O", "Ctrl+O"},
		{m.ShortcutsDesktopCommandCtrlNew, "Command+N", "Ctrl+N"},
	}
}

func (state *State) declareShortcutCaptureDialog() {
	messages := state.messages
	actionLabel := state.shortcutActionLabel(state.shortcutCapture)
	if state.globalShortcutCapture {
		actionLabel = messages.ShortcutGlobalToggle
	}
	// The name of the action, and under it the reason a key was refused.
	body := float32(34)
	if state.shortcutError != "" {
		body = 88
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 480, "", body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: messages.ShortcutsCaptureTitle,
		Width: 480, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitShortcutCaptureDismiss, CloseID: hitShortcutCaptureClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().PadX(4).Children(func() {
			ui.Text(actionLabel).FontSize(metrics.FontSizeM).Bold().Color(state.pal.text).LineHeight(24).MarginSides(8, 0, 0, 0)
			if state.shortcutError != "" {
				ui.Text(state.shortcutError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(40).MarginSides(14, 0, 0, 0)
			}
		})
	})
	dialog.Footer(func() {
		var actions [3]components.ButtonAction
		actions[0] = components.ButtonAction{ID: hitShortcutCaptureReset, Label: messages.ShortcutsReset, Variant: components.ButtonDefault}
		count := 1
		hasBinding := state.shortcuts.chords.Chord(state.shortcutCapture).Valid()
		if state.globalShortcutCapture {
			hasBinding = state.globalToggleChoice.Valid()
			if state.options.GlobalShortcutPortal != nil {
				actions[0].Label = chordLabel(defaultGlobalToggleShortcut())
			}
		}
		if hasBinding {
			actions[count] = components.ButtonAction{ID: hitShortcutCaptureDelete, Label: messages.ShortcutsDelete, Variant: components.ButtonDefault}
			count++
		}
		actions[count] = components.ButtonAction{ID: hitShortcutCaptureCancel, Label: messages.Cancel, Variant: components.ButtonSecondary}
		count++
		state.dialogActionFooter(actions[:count]...)
	})
}
