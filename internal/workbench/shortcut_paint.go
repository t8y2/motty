package workbench

import (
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
	case shortcutPaneMaximize:
		return messages.PaneMaximizeToggle
	case shortcutPaneClose:
		return messages.PaneClose
	case shortcutFilesPath:
		return messages.ShortcutFilesPath
	case shortcutSFTP:
		return messages.SFTPFiles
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
		state.captureShortcut(gfx.KeyEvent{}, defaults.chords.Chord(state.shortcutCapture))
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
	label, description, keys string
}

// The list navigation keys are fixed terminal behavior, shared by the page and
// its search index so each result leads to the explanation the user can see.
// The whole-line key is the configurable binding, so its row is asked for each
// time rather than written out here.
func (state *State) completionKeys() [7]completionKeyHelp {
	m := state.messages.Completion
	return [7]completionKeyHelp{
		{m.KeysAccept, "", state.acceptSuggestionKeyLabel()},
		{m.KeysAcceptWord, "", "Alt+→ / Ctrl+→"},
		{m.KeysSelect, "", "↑/↓ · PgUp/PgDn · Home/End"},
		{m.KeysCycle, m.KeysCycleDescription, "Tab / Shift+Tab"},
		{m.KeysInsert, m.KeysInsertDescription, "Enter"},
		{m.KeysClose, "", "Esc"},
		{m.KeysShell, m.KeysShellDescription, "Tab"},
	}
}

// acceptSuggestionKeyLabel is the keys column of the accept row: the configured
// chord, End while the default arrow keeps its alias, or a dash when the user
// removed the binding. The text is kept with the shortcut labels, so painting
// the page joins no strings.
func (state *State) acceptSuggestionKeyLabel() string { return state.shortcuts.acceptKeys }

var (
	shortcutsGlobalGroupActions = [...]shortcutAction{
		shortcutCommandPalette,
		shortcutNewWindow,
		shortcutSettings,
		shortcutAppLock,
		shortcutZoomIn,
		shortcutZoomOut,
		shortcutZoomReset,
	}
	shortcutsTabsGroupActions = [...]shortcutAction{
		shortcutNewTab,
		shortcutDuplicateTab,
		shortcutDuplicateTerminal,
		shortcutTerminalFolder,
		shortcutLocalTerminal,
		shortcutCloseTab,
		shortcutNextTab,
		shortcutPreviousTab,
		shortcutTabNumber,
		shortcutPaneSplitHorizontal,
		shortcutPaneSplitVertical,
		shortcutPanePrevious,
		shortcutPaneNext,
		shortcutPaneMaximize,
		shortcutPaneClose,
	}
	shortcutsTerminalGroupActions = [...]shortcutAction{
		shortcutCopy,
		shortcutCut,
		shortcutPaste,
		shortcutSelectAll,
		shortcutFind,
		shortcutClearScreen,
		shortcutHistory,
		shortcutCompletion,
		shortcutAcceptSuggestion,
		shortcutSnippetPicker,
	}
	shortcutsToolsGroupActions = [...]shortcutAction{
		shortcutHostsPanel,
		shortcutSFTP,
		shortcutFilesPath,
		shortcutAssistant,
		shortcutBroadcast,
		shortcutBroadcastAll,
	}
)

// paintShortcutSettings is the Keyboard shortcuts category: four semantic
// action groups, an optional "Modified only" filter, and a single collapsible
// reference card for fixed completion-list navigation keys at the bottom.
func (state *State) paintShortcutSettings(page *settingsPage) {
	messages, sec := state.messages, state.messages.Sections
	onlyMod := state.settings.shortcutsOnlyModified
	var defaults shortcutMap
	if onlyMod {
		defaults = defaultShortcuts()
	}
	showAction := func(action shortcutAction) bool {
		if !onlyMod {
			return true
		}
		return state.shortcuts.chords.Chord(action) != defaults.chords.Chord(action)
	}
	groups := [...]struct {
		title   string
		actions []shortcutAction
	}{
		{sec.ShortcutsGlobalGroup, shortcutsGlobalGroupActions[:]},
		{sec.ShortcutsTabsGroup, shortcutsTabsGroupActions[:]},
		{sec.ShortcutsTerminalGroup, shortcutsTerminalGroupActions[:]},
		{sec.ShortcutsToolsGroup, shortcutsToolsGroupActions[:]},
	}

	page.rowHeight = shortcutRowHeight
	page.groups(func() {
		if state.options.SetGlobalToggleShortcut != nil {
			description := messages.ShortcutGlobalToggleDescription
			if state.globalToggleError != "" {
				description = state.globalToggleError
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
				// caps and stay as they are in every language.
				for _, pair := range state.desktopCommandCtrlKeys() {
					page.line(pair.label, "", 204).Children(func() {
						ui.Row().Items(ui.Center).Gap(6).Children(func() {
							ui.Text(pair.mac).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
							ui.Text("→").FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
							ui.Text(pair.win).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
						})
					})
				}
			})
		}
		anyShown := false
		for idx, grp := range groups {
			firstGroup := idx == 0 && (!onlyMod || state.terminalShortcutPriority)
			hasRow := firstGroup
			if !hasRow {
				for _, action := range grp.actions {
					if showAction(action) {
						hasRow = true
						break
					}
				}
			}
			if !hasRow {
				continue
			}
			anyShown = true
			actions := grp.actions
			page.group(grp.title, func() {
				if firstGroup {
					page.toggleRow(messages.ShortcutsTerminalPriority, messages.ShortcutsTerminalPriorityDescription, state.terminalShortcutPriority, hitShortcutPriority)
				}
				for _, action := range actions {
					if !showAction(action) {
						continue
					}
					page.actionRow(state.shortcutActionLabel(action), "", false,
						components.ButtonAction{ID: hitShortcutRowList.At(int(action - 1)), Label: state.shortcuts.labels[action], Variant: components.ButtonDefault})
				}
			})
		}
		if !anyShown {
			page.group("", func() {
				page.hintRow(sec.ShortcutsModifiedEmpty)
			})
		}
		if !onlyMod {
			page.advancedGroup(settingsAdvShortcuts, sec.ShortcutsCompletionHelp, func() {
				for _, help := range state.completionKeys() {
					page.line(help.label, help.description, 180).Children(func() {
						ui.Text(help.keys).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(21)
					})
				}
			})
		}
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
	description := messages.ShortcutsCaptureDescription
	actionLabel := state.shortcutActionLabel(state.shortcutCapture)
	if state.globalShortcutCapture {
		description = messages.ShortcutsGlobalCaptureDescription
		actionLabel = messages.ShortcutGlobalToggle
	}
	// The name of the action, and under it the reason a key was refused.
	body := float32(34)
	if state.shortcutError != "" {
		body = 88
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 480, description, body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: messages.ShortcutsCaptureTitle, Description: description,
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
			hasBinding = state.globalToggleShortcut.Valid()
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
