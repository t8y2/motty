package workbench

import (
	"strings"
	"unicode"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// The Keyboard shortcuts page lists its actions in groups by what they act on,
// as the menus do, with a filter above them that narrows the page alone: the
// settings search finds a row on any page, the filter finds an action or a key
// among these.

// shortcutGroup is one group of the page: its title and its actions in order.
type shortcutGroup struct {
	title   func(*State) string
	actions []shortcutAction
}

// shortcutGroups are the page's groups. Every action is in exactly one.
var shortcutGroups = [...]shortcutGroup{
	{func(s *State) string { return s.messages.ShortcutsGroupCommon }, []shortcutAction{
		shortcutCommandPalette, shortcutNewWindow, shortcutSettings, shortcutAppLock, shortcutAssistant, shortcutHostsPanel, shortcutSnippetPicker,
	}},
	{func(s *State) string { return s.messages.ShortcutsGroupEdit }, []shortcutAction{
		shortcutCopy, shortcutCut, shortcutPaste, shortcutSelectAll, shortcutFind,
	}},
	{func(s *State) string { return s.messages.ShortcutsGroupTabs }, []shortcutAction{
		shortcutNewTab, shortcutDuplicateTab, shortcutCloseTab, shortcutNextTab, shortcutPreviousTab, shortcutTabNumber,
	}},
	{func(s *State) string { return s.messages.ShortcutsGroupPanes }, []shortcutAction{
		shortcutPaneSplitHorizontal, shortcutPaneSplitVertical, shortcutPaneNext, shortcutPanePrevious, shortcutPaneMaximize, shortcutPaneClose,
	}},
	{func(s *State) string { return s.messages.ShortcutsGroupTerminal }, []shortcutAction{
		shortcutLocalTerminal, shortcutDuplicateTerminal, shortcutTerminalFolder, shortcutClearScreen, shortcutHistory, shortcutCompletion,
		shortcutAcceptSuggestion, shortcutBroadcast, shortcutBroadcastAll, shortcutZoomIn, shortcutZoomOut, shortcutZoomReset,
	}},
	{func(s *State) string { return s.messages.ShortcutsGroupFiles }, []shortcutAction{
		shortcutSFTP, shortcutFilesPath,
	}},
}

// shortcutMatches says whether the action's name or its chord holds the
// filter, ignoring case and spaces of any kind. An action with no chord is
// found by its name alone.
func (state *State) shortcutMatches(action shortcutAction, filter string) bool {
	if filter == "" {
		return true
	}
	if strings.Contains(squeeze(state.shortcutActionLabel(action)), filter) {
		return true
	}
	if !state.shortcuts.chords.Chord(action).Valid() {
		return false
	}
	return strings.Contains(squeeze(state.shortcuts.labels[action]), filter)
}

// squeeze lowers s and drops its spaces, so "Split right" is "splitright" and
// "Ctrl + Shift + P" is "ctrl+shift+p".
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// shortcutFilterText is what the page's filter holds, squeezed.
func (state *State) shortcutFilterText() string {
	return squeeze(state.shortcutFilter.String())
}

// clearShortcutFilter empties the page's filter.
func (state *State) clearShortcutFilter() {
	state.shortcutFilter = text.Editor{}
}

// shortcutFilterKeyEvent is the filter's own keys: Escape empties it, and the
// page keys page the shortcuts, as they do from the page's other controls.
func (state *State) shortcutFilterKeyEvent(event gfx.KeyEvent) gfx.EventResult {
	if event.Release || event.Modifiers != 0 {
		return gfx.EventResult{}
	}
	switch event.Key {
	case gfx.KeyEscape:
		if !event.Repeat && state.shortcutFilter.RuneCount() > 0 {
			state.clearShortcutFilter()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.KeyPageUp, gfx.KeyPageDown:
		view := &state.settings
		step := max(view.pageView*0.9, settingsKeyStep)
		if event.Key == gfx.KeyPageUp {
			step = -step
		}
		before := state.settingsScroll
		state.settingsScroll = min(max(before+step, 0), max(state.settingsContent-view.pageView, 0))
		view.pageMotion = gfx.Motion{}
		return gfx.EventResult{Handled: true, Repaint: state.settingsScroll != before}
	}
	return gfx.EventResult{}
}
