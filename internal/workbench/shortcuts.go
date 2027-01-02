package workbench

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

type shortcutAction uint8

const (
	shortcutNone shortcutAction = iota
	shortcutCommandPalette
	shortcutNewWindow
	shortcutFind
	shortcutCopy
	shortcutCut
	shortcutPaste
	shortcutNewTab
	shortcutDuplicateTab
	shortcutTerminalFolder
	shortcutLocalTerminal
	shortcutDuplicateTerminal
	shortcutCloseTab
	shortcutNextTab
	shortcutPreviousTab
	shortcutTabNumber
	shortcutPanePrevious
	shortcutPaneNext
	shortcutPaneSplitHorizontal
	shortcutPaneSplitVertical
	shortcutPaneClose
	shortcutFilesPath
	shortcutSFTP
	shortcutAssistant
	shortcutZoomIn
	shortcutZoomOut
	shortcutZoomReset
	shortcutHistory
	shortcutClearScreen
	shortcutCompletion
	shortcutSnippetPicker
	shortcutHostsPanel
	shortcutAcceptSuggestion
	shortcutPaneMaximize
	shortcutSettings
	shortcutBroadcast
	shortcutBroadcastAll
	shortcutAppLock
	shortcutSelectAll
	shortcutWordWrap
	shortcutPaneResizeLeft
	shortcutPaneResizeRight
	shortcutPaneResizeUp
	shortcutPaneResizeDown
	shortcutDisconnect
	shortcutAddSelectionToAI
	shortcutActionCount
)

// shortcutMap is the shortcut table: the chord of each action, and the label
// settings shows for it. keymap.Table keeps the chords and refuses a chord two
// actions would share; what an action means and how the digit row is read are
// Motty's.
type shortcutMap struct {
	chords keymap.Table[shortcutAction]
	labels [shortcutActionCount]string
	// revision changes whenever a chord is bound or unbound, so the macOS menu
	// bar (which shows those chords) rebuilds when the table changes.
	revision uint64
	// acceptKeys is the Keyboard shortcuts page's keys text for the
	// accept-suggestion row, rebuilt with the labels so that painting it
	// allocates nothing.
	acceptKeys string
}

func newShortcutMap() shortcutMap {
	return shortcutMap{chords: keymap.NewTable[shortcutAction](int(shortcutActionCount))}
}

// primaryModifier, paneSplitChords and broadcastChord are keymap.Primary,
// defaultPaneSplitChords and defaultBroadcastChord with a seam for the paint
// goldens: production takes this platform's chords, while a golden pins one
// platform's so the same snapshots hold everywhere.
var (
	primaryModifier   = keymap.Primary
	paneSplitChords   = defaultPaneSplitChords
	broadcastChord    = defaultBroadcastChord
	broadcastAllChord = defaultBroadcastAllChord
	selectAllChord    = defaultSelectAllChord
	assistantChord    = defaultAssistantChord
	// platformPastesOnCtrlV reports whether Control+V pastes in a focused
	// terminal on this platform by default: Windows and Linux do, macOS pastes on
	// Command+V and sends Control+V to the program. The user can turn it off on
	// Windows and Linux in Settings. A seam so tests pin both behaviours on one
	// machine.
	platformPastesOnCtrlV = defaultPlatformPastesOnCtrlV
)

func defaultShortcuts() shortcutMap {
	primary := primaryModifier
	shortcuts := newShortcutMap()
	shortcuts.chords.Set(shortcutCommandPalette, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'p'})
	shortcuts.chords.Set(shortcutNewWindow, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'n'})
	shortcuts.chords.Set(shortcutFind, keymap.Chord{Modifiers: primary, Char: 'f'})
	shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: primary, Char: 'c'})
	shortcuts.chords.Set(shortcutCut, keymap.Chord{Modifiers: primary, Char: 'x'})
	shortcuts.chords.Set(shortcutPaste, keymap.Chord{Modifiers: primary, Char: 'v'})
	shortcuts.chords.Set(shortcutNewTab, keymap.Chord{Modifiers: primary, Char: 't'})
	// Ctrl+Shift+D is the split default on Windows and Linux, and
	// Command+Shift+D splits vertically on a Mac, so Duplicate takes Alt as
	// well. It stays on the same letter as Windows Terminal's Duplicate Tab.
	shortcuts.chords.Set(shortcutDuplicateTab, keymap.Chord{Modifiers: primary | gfx.ModifierAlt | gfx.ModifierShift, Char: 'd'})
	shortcuts.chords.Set(shortcutTerminalFolder, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'r'})
	shortcuts.chords.Set(shortcutLocalTerminal, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 't'})
	shortcuts.chords.Set(shortcutDuplicateTerminal, keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Char: 't'})
	shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: primary, Char: 'w'})
	// Control+Tab is how browsers, VS Code and Windows Terminal switch tabs on
	// every platform, the Mac included, where Command+Tab is the system's.
	shortcuts.chords.Set(shortcutNextTab, keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyTab})
	shortcuts.chords.Set(shortcutPreviousTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Key: gfx.KeyTab})
	// One binding covers the whole digit row: its modifiers plus 1 through 9.
	// The stored digit is the one the user pressed, and any digit matches.
	shortcuts.chords.Set(shortcutTabNumber, keymap.Chord{Modifiers: primary, Char: '1'})
	shortcuts.chords.Set(shortcutPanePrevious, keymap.Chord{Modifiers: primary | gfx.ModifierAlt, Char: 'j'})
	shortcuts.chords.Set(shortcutPaneNext, keymap.Chord{Modifiers: primary | gfx.ModifierAlt, Char: 'k'})
	splitHorizontal, splitVertical := paneSplitChords()
	shortcuts.chords.Set(shortcutPaneSplitHorizontal, splitHorizontal)
	shortcuts.chords.Set(shortcutPaneSplitVertical, splitVertical)
	shortcuts.chords.Set(shortcutPaneResizeLeft, keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Key: gfx.KeyLeft})
	shortcuts.chords.Set(shortcutPaneResizeRight, keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Key: gfx.KeyRight})
	shortcuts.chords.Set(shortcutPaneResizeUp, keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Key: gfx.KeyUp})
	shortcuts.chords.Set(shortcutPaneResizeDown, keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Key: gfx.KeyDown})
	shortcuts.chords.Set(shortcutPaneMaximize, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'm'})
	shortcuts.chords.Set(shortcutPaneClose, keymap.Chord{Modifiers: primary | gfx.ModifierAlt, Char: 'w'})
	shortcuts.chords.Set(shortcutFilesPath, keymap.Chord{Modifiers: primary, Char: 'l'})
	shortcuts.chords.Set(shortcutSFTP, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 's'})
	shortcuts.chords.Set(shortcutAssistant, assistantChord())
	shortcuts.chords.Set(shortcutAddSelectionToAI, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'u'})
	shortcuts.chords.Set(shortcutHostsPanel, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'b'})
	shortcuts.chords.Set(shortcutZoomIn, keymap.Chord{Modifiers: primary, Char: '='})
	shortcuts.chords.Set(shortcutZoomOut, keymap.Chord{Modifiers: primary, Char: '-'})
	shortcuts.chords.Set(shortcutZoomReset, keymap.Chord{Modifiers: primary, Char: '0'})
	shortcuts.chords.Set(shortcutHistory, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'h'})
	shortcuts.chords.Set(shortcutClearScreen, keymap.Chord{Modifiers: primary, Char: 'k'})
	shortcuts.chords.Set(shortcutCompletion, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'j'})
	shortcuts.chords.Set(shortcutSnippetPicker, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'g'})
	// The inline suggestion's key: the right arrow at the end of a line, as the
	// shell itself leaves it. It is a binding of its own because the badge beside
	// the suggestion names it and the user can choose another one there.
	shortcuts.chords.Set(shortcutAcceptSuggestion, keymap.Chord{Key: gfx.KeyRight})
	shortcuts.chords.Set(shortcutSettings, keymap.Chord{Modifiers: primary, Char: ','})
	shortcuts.chords.Set(shortcutBroadcast, broadcastChord())
	shortcuts.chords.Set(shortcutBroadcastAll, broadcastAllChord())
	shortcuts.chords.Set(shortcutAppLock, keymap.Chord{Modifiers: primary | gfx.ModifierShift, Char: 'l'})
	shortcuts.chords.Set(shortcutSelectAll, selectAllChord())
	shortcuts.refreshLabels()
	return shortcuts
}

// shortcutDefaultsGeneration is the generation of default chords this build
// ships. Each device records the generation its table was last reconciled
// against, so a default a later build changed is replaced once rather than on
// every start.
const shortcutDefaultsGeneration = 2

// legacyPaneSplitChords are the split defaults builds before generation 1
// shipped. On macOS Command+Alt+H is the menu bar's Hide Others, which an
// application's key equivalents never reach, so the chord could not work.
func legacyPaneSplitChords() (horizontal, vertical keymap.Chord) {
	primary := primaryModifier
	return keymap.Chord{Modifiers: primary | gfx.ModifierAlt, Char: 'h'},
		keymap.Chord{Modifiers: primary | gfx.ModifierAlt, Char: 'v'}
}

// legacyAssistantChord is the Assistant default builds before generation 2
// shipped. Control+Shift+A is Select All in Windows Terminal and GNOME Terminal,
// so on Windows and Linux Select All takes it and the Assistant moves.
func legacyAssistantChord() keymap.Chord {
	return keymap.Chord{Modifiers: primaryModifier | gfx.ModifierShift, Char: 'a'}
}

// migrateChangedDefaults replaces the default chords a later generation changed
// with their new defaults, where the table still holds the old one. A chord the
// user chose differently is theirs and stays, and a chord taken keeps its owner:
// taken reports the chords something other than a built-in action holds.
func (shortcuts *shortcutMap) migrateChangedDefaults(taken func(keymap.Chord) bool) {
	previousHorizontal, previousVertical := legacyPaneSplitChords()
	horizontal, vertical := paneSplitChords()
	for _, change := range [...]struct {
		action shortcutAction
		was    keymap.Chord
		now    keymap.Chord
	}{
		{shortcutPaneSplitHorizontal, previousHorizontal, horizontal},
		{shortcutPaneSplitVertical, previousVertical, vertical},
		{shortcutAssistant, legacyAssistantChord(), assistantChord()},
	} {
		if shortcuts.chords.Chord(change.action) != change.was {
			continue
		}
		if taken != nil && taken(change.now) {
			continue
		}
		shortcuts.bind(change.action, change.now)
	}
	// Select All arrived with generation 2 and could not take its default while
	// an older table still held the chord for the Assistant, so it is given
	// once that chord has moved.
	if !shortcuts.chords.Chord(shortcutSelectAll).Valid() {
		if now := selectAllChord(); taken == nil || !taken(now) {
			shortcuts.bind(shortcutSelectAll, now)
		}
	}
}

func (shortcuts *shortcutMap) refreshLabels() {
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		shortcuts.labels[action] = labelFor(action, shortcuts.chords.Chord(action))
	}
	shortcuts.refreshAcceptKeys()
}

// refreshAcceptKeys rebuilds the accept row's keys: the bound key, End while the
// default arrow keeps its alias, or a dash when the user removed the binding.
func (shortcuts *shortcutMap) refreshAcceptKeys() {
	chord := shortcuts.chords.Chord(shortcutAcceptSuggestion)
	if !chord.Valid() {
		shortcuts.acceptKeys = "—"
		return
	}
	var scratch [5]string
	label := strings.Join(chord.Keycaps(scratch[:0]), "")
	if chord == (keymap.Chord{Key: gfx.KeyRight}) {
		label += " / End"
	}
	shortcuts.acceptKeys = label
}

// chordLabel is how a chord reads in a list: its keys, or a dash for an action
// that has none.
func chordLabel(chord keymap.Chord) string {
	if label := chord.Label(); label != "" {
		return label
	}
	return "—"
}

// labelFor is the settings label of an action's chord: the digit row reads as
// the whole range it covers, so one row explains all nine keys.
func labelFor(action shortcutAction, chord keymap.Chord) string {
	if action == shortcutTabNumber && chord.Valid() && tabNumberChord(chord) {
		return strings.TrimSuffix(chord.Label(), string(chord.Char)) + "1-9"
	}
	return chordLabel(chord)
}

// validForSnippet is Valid with one more rule: a character shortcut needs a
// modifier, because a bare character would replace typing in the terminal.
// Control, Alt and Command all qualify. A function key is allowed on its own or
// with a modifier, since it carries no text. Which of those keys a shell also
// reads is the user's call: the editor warns when the chord is one the terminal
// would otherwise receive, rather than refusing it.
func validForSnippet(chord keymap.Chord) bool {
	if !chord.Valid() {
		return false
	}
	if chord.Key >= gfx.KeyF1 && chord.Key <= gfx.KeyF12 {
		return true
	}
	return chord.Key == gfx.KeyUnknown &&
		chord.Modifiers&(gfx.ModifierControl|gfx.ModifierAlt|gfx.ModifierMeta) != 0
}

// validForAcceptSuggestion is Valid with the rule the terminal's key path adds:
// plain text arrives through the platform's text service rather than as a key,
// so a bare character (Shift included) could never reach the suggestion. Named
// keys do, and so does a character with Control, Alt or Command.
func validForAcceptSuggestion(chord keymap.Chord) bool {
	if !chord.Valid() {
		return false
	}
	if chord.Key != gfx.KeyUnknown {
		return true
	}
	return chord.Modifiers&(gfx.ModifierControl|gfx.ModifierAlt|gfx.ModifierMeta) != 0
}

// clipboardAliases are the classic clipboard chords every terminal and text
// editor on Windows and Linux honours next to the primary-modifier ones. They
// are fixed rather than bindable, and only apply while no action owns the
// chord, so rebinding Paste leaves Shift+Insert pasting and a user who gives
// Shift+Insert another job takes it over.
var clipboardAliases = [...]struct {
	chord  keymap.Chord
	action shortcutAction
}{
	{keymap.Chord{Modifiers: gfx.ModifierShift, Key: gfx.KeyInsert}, shortcutPaste},
	{keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyInsert}, shortcutCopy},
	// Shift+Delete is the third of the trio in the text editors that kept it,
	// where it cuts. The file panel cuts where its copy does, on the rows of
	// its own list, so the key keeps its meaning everywhere else.
	{keymap.Chord{Modifiers: gfx.ModifierShift, Key: gfx.KeyDelete}, shortcutCut},
}

// actionFor is the action a chord runs: the one bound to it, or else the
// clipboard alias it stands for.
func (shortcuts *shortcutMap) actionFor(chord keymap.Chord) shortcutAction {
	if action := shortcuts.boundAction(chord); action != shortcutNone {
		return action
	}
	for _, alias := range clipboardAliases {
		if alias.chord == chord {
			return alias.action
		}
	}
	return shortcutNone
}

// boundAction is actionFor without the built-in aliases: the action the user's
// table binds to the chord, which is what a new binding can conflict with.
func (shortcuts *shortcutMap) boundAction(chord keymap.Chord) shortcutAction {
	if action := shortcuts.chords.Lookup(chord); action != shortcutNone {
		return action
	}
	// A digit row is one action: the same modifiers and any digit from 1 to 9.
	if tabNumberFamily(shortcuts.chords.Chord(shortcutTabNumber), chord) {
		return shortcutTabNumber
	}
	return shortcutNone
}

// tabNumberFamily reports whether chord is a digit the tab-number binding
// covers: the same modifiers and a digit from 1 to 9.
func tabNumberFamily(bound, chord keymap.Chord) bool {
	return bound.Modifiers == chord.Modifiers && tabNumberChord(bound) && tabNumberChord(chord)
}

// tabNumberChord reports whether a chord can be the tab-number binding: a
// plain digit from 1 to 9, never a named key.
func tabNumberChord(chord keymap.Chord) bool {
	return chord.Key == gfx.KeyUnknown && chord.Char >= '1' && chord.Char <= '9'
}

func (shortcuts *shortcutMap) bind(action shortcutAction, chord keymap.Chord) (shortcutAction, bool) {
	if action == shortcutTabNumber && !tabNumberChord(chord) {
		return shortcutNone, false
	}
	if conflict := shortcuts.boundAction(chord); conflict != shortcutNone && conflict != action {
		return conflict, false
	}
	if _, ok := shortcuts.chords.Bind(action, chord); !ok {
		return shortcutNone, false
	}
	shortcuts.labels[action] = labelFor(action, chord)
	if action == shortcutAcceptSuggestion {
		shortcuts.refreshAcceptKeys()
	}
	shortcuts.revision++
	return shortcutNone, true
}

// unbind takes the chord away from an action, which then reads "—" in the
// settings and runs nothing until it is given one again or the defaults return.
func (shortcuts *shortcutMap) unbind(action shortcutAction) bool {
	if !shortcuts.chords.Unbind(action) {
		return false
	}
	shortcuts.labels[action] = labelFor(action, keymap.Chord{})
	if action == shortcutAcceptSuggestion {
		shortcuts.acceptKeys = "—"
	}
	shortcuts.revision++
	return true
}

// unbindAll takes the chord away from every action, for a user who wants none
// of the defaults and will give back only the ones they use. Each action keeps
// its row reading "—", as after unbind, and Reset defaults brings the table back.
func (shortcuts *shortcutMap) unbindAll() {
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		shortcuts.unbind(action)
	}
}

// anyBound reports whether some action still has a chord.
func (shortcuts *shortcutMap) anyBound() bool {
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		if shortcuts.chords.Chord(action).Valid() {
			return true
		}
	}
	return false
}

// clipboard reports whether the action moves files, so a surface that edits
// text of its own keeps the key for itself everywhere the trio does not act on
// rows: the file panels own copy, cut and paste; the notes tree only borrows
// them for its own selections.
func (action shortcutAction) clipboard() bool {
	return action == shortcutCopy || action == shortcutCut || action == shortcutPaste
}

func (action shortcutAction) String() string {
	switch action {
	case shortcutCommandPalette:
		return "command_palette"
	case shortcutNewWindow:
		return "new_window"
	case shortcutFind:
		return "find"
	case shortcutCopy:
		return "copy"
	case shortcutCut:
		return "cut"
	case shortcutPaste:
		return "paste"
	case shortcutNewTab:
		return "new_tab"
	case shortcutDuplicateTab:
		return "duplicate_tab"
	case shortcutDuplicateTerminal:
		return "duplicate_terminal"
	case shortcutTerminalFolder:
		return "terminal_folder"
	case shortcutLocalTerminal:
		return "local_terminal"
	case shortcutCloseTab:
		return "close_tab"
	case shortcutDisconnect:
		return "disconnect"
	case shortcutNextTab:
		return "next_tab"
	case shortcutPreviousTab:
		return "previous_tab"
	case shortcutTabNumber:
		return "tab_number"
	case shortcutPanePrevious:
		return "pane_previous"
	case shortcutPaneNext:
		return "pane_next"
	case shortcutPaneSplitHorizontal:
		return "pane_split_horizontal"
	case shortcutPaneSplitVertical:
		return "pane_split_vertical"
	case shortcutPaneResizeLeft:
		return "pane_resize_left"
	case shortcutPaneResizeRight:
		return "pane_resize_right"
	case shortcutPaneResizeUp:
		return "pane_resize_up"
	case shortcutPaneResizeDown:
		return "pane_resize_down"
	case shortcutPaneMaximize:
		return "pane_maximize"
	case shortcutPaneClose:
		return "pane_close"
	case shortcutFilesPath:
		return "files_path"
	case shortcutSFTP:
		return "sftp"
	case shortcutAssistant:
		return "assistant"
	case shortcutAddSelectionToAI:
		return "add_selection_to_ai"
	case shortcutHostsPanel:
		return "hosts_panel"
	case shortcutZoomIn:
		return "zoom_in"
	case shortcutZoomOut:
		return "zoom_out"
	case shortcutZoomReset:
		return "zoom_reset"
	case shortcutHistory:
		return "command_history"
	case shortcutClearScreen:
		return "clear_screen"
	case shortcutWordWrap:
		return "word_wrap"
	case shortcutCompletion:
		return "command_completion"
	case shortcutSnippetPicker:
		return "snippet_picker"
	case shortcutAcceptSuggestion:
		return "accept_suggestion"
	case shortcutSettings:
		return "settings"
	case shortcutBroadcast:
		return "broadcast_input"
	case shortcutBroadcastAll:
		return "broadcast_input_all"
	case shortcutAppLock:
		return "lock_application"
	case shortcutSelectAll:
		return "select_all"
	default:
		return ""
	}
}

func shortcutActionFromString(value string) shortcutAction {
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		if action.String() == value {
			return action
		}
	}
	return shortcutNone
}

// Shortcut handles an application-owned printable chord. It is wired
// to app.Config.OnShortcut so ordinary pages can own shortcuts without moving
// text insertion, dead keys, or IME composition out of the native text path.
func (state *State) Shortcut(event gfx.KeyEvent) (outcome gfx.EventResult) {
	state.observeCtrlCKey(event)
	// Keyboard input cancels a pending hover switch before it can take the
	// keyboard away from the tab the user just chose.
	state.tabHover = windowTabHover{}
	if state.appAccessBlocked() || state.modal == modalAppLock && state.appLockBusy() {
		return state.appLockInputShortcut(event)
	}
	if result := state.appLockShortcut(event, nil); result.Handled {
		return result
	}
	if state.modal == modalAppLock {
		return state.appLockInputShortcut(event)
	}
	if state.noteExit != nil {
		return gfx.EventResult{Handled: true}
	}
	defer state.afterEvent(&outcome)
	if result, handled := state.terminalMenuKey(event); handled {
		return result
	}
	if result, handled := state.devShortcut(event); handled {
		return result
	}
	if result, handled := state.desktopFullscreenKey(event); handled {
		return result
	}
	chord, ok := keymap.FromEvent(event)
	if state.modal == modalNone && state.activeSection == sectionSnippets && state.snippets.inline.capturing {
		return state.captureInlineSnippetShortcut(event, chord, ok)
	}
	if !ok {
		if state.modal == modalShortcutCapture && !event.Release {
			if state.globalShortcutCapture {
				state.shortcutError = state.messages.ShortcutsGlobalInvalid
			} else {
				state.shortcutError = state.messages.ShortcutsInvalid
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if result, handled := state.popupTypeaheadShortcut(event, chord); handled {
		return result
	}
	return state.shortcut(event, chord)
}

// Lock is offered before ordinary workspace routing. If it declined the
// event (including on an unprotected profile), the focused control keeps it.
func (state *State) workspaceShortcut(chord keymap.Chord, target gfx.ID) shortcutAction {
	action := state.shortcuts.actionFor(chord)
	if action == shortcutAppLock {
		return shortcutNone
	}
	// Outside a live session the chord still belongs to its usual context,
	// such as Save in a document tab. Keep routing it as an unbound key.
	if action == shortcutHistory && state.modal == modalNone && !state.historyPanelAllowed(state.deck.ActiveWorkspace()) {
		return shortcutNone
	}
	if action == shortcutAddSelectionToAI && state.modal == modalNone {
		session := state.focusedShortcutTerminal(target)
		if state.elevated || session == nil || !session.term.selection.selected || state.popupMenuOpen() || state.shortcutTextInput(target) {
			return shortcutNone
		}
	}
	if action == shortcutDisconnect && state.modal == modalNone && state.disconnectShortcutSession(target) == nil {
		return shortcutNone
	}
	return action
}

// The foreground window processes this before its local actions. Recorders
// and captured remote desktops keep keyboard ownership in the main window.
func (state *State) appLockShortcut(event gfx.KeyEvent, child *app.Config) gfx.EventResult {
	if !state.appLockEnabled() || state.appAccessBlocked() {
		return gfx.EventResult{}
	}
	chord, ok := keymap.FromEvent(event)
	if !ok || chord != state.shortcuts.chords.Chord(shortcutAppLock) {
		return gfx.EventResult{}
	}
	if child == nil {
		if state.modal == modalShortcutCapture ||
			state.modal == modalNone && state.activeSection == sectionSnippets && state.snippets.inline.capturing {
			return gfx.EventResult{}
		}
		if _, view := state.focusedDesktop(event.Target); view != nil && (!view.released || isEscapeChord(event)) {
			return gfx.EventResult{}
		}
	}
	functionKey := chord.Key >= gfx.KeyF1 && chord.Key <= gfx.KeyF12
	if !functionKey && chord.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 {
		if child == nil && (state.shortcutTextInput(event.Target) || state.terminalPage() && state.terminalHasMetaChords(event.Target)) ||
			child != nil && child.TextInput != nil && child.TextInput(app.TextInputContext{ID: event.Target}) != nil {
			return gfx.EventResult{}
		}
	}
	if event.Repeat || event.Release {
		return gfx.EventResult{Handled: true}
	}
	state.lockApplication()
	if child != nil && state.options.Raise != nil {
		state.options.Raise()
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

// popupTypeaheadShortcut routes a printable key that no binding or snippet
// claims to the typeahead of the open popup menu or closed select it lands on.
// A window offers printable keys to OnShortcut when nothing edits text, and
// only named keys to OnKey (see app.Config), so the typeahead State.Key drives
// never sees a typed letter in a real window; without this it would run only
// where a test feeds State.Key an event directly.
func (state *State) popupTypeaheadShortcut(event gfx.KeyEvent, chord keymap.Chord) (gfx.EventResult, bool) {
	if event.Release || event.Text == "" || state.modal == modalShortcutCapture ||
		event.Modifiers&^(gfx.ModifierShift) != 0 {
		return gfx.EventResult{}, false
	}
	if state.workspaceShortcut(chord, event.Target) != shortcutNone || state.snippetFor(chord, -1) >= 0 {
		return gfx.EventResult{}, false
	}
	// A field that edits text owns its letters through the text system, and a
	// remote desktop that holds the keyboard owns every key.
	if state.shortcutTextInput(event.Target) {
		return gfx.EventResult{}, false
	}
	if _, view := state.focusedDesktop(event.Target); view != nil && !view.released {
		return gfx.EventResult{}, false
	}
	if result, handled := state.menuKey(event); handled {
		return result, true
	}
	return state.selectTypeaheadKey(event)
}

func (state *State) canToggleWordWrap(target gfx.ID) bool {
	session := state.focusedShortcutTerminal(target)
	return session != nil && !session.term.programOwnsGrid()
}

// disconnectShortcutSession returns the live session in the active workspace
// that the disconnect shortcut targets, yielding outside the session page,
// while popup menus are open, in text inputs, on captured remote desktops, or
// when the target is not a live session in the active workspace.
func (state *State) disconnectShortcutSession(target gfx.ID) *Session {
	if !state.terminalPage() || state.popupMenuOpen() {
		return nil
	}
	rawTarget := target
	if _, local, embedded := state.decodePaneHit(target); embedded {
		target = local
	}
	if state.shortcutTextInput(rawTarget) || state.shortcutTextInput(target) {
		return nil
	}
	workspaceID := state.deck.ActiveWorkspace()
	session := state.terminalSession(target)
	if session == nil {
		session = state.terminalPageSession(target)
	}
	if session == nil {
		switch {
		case target.IsZero(), target == hitTabList.At(int(workspaceID)):
			session, _ = state.sessionByIDPointer(state.activeSessionID)
		case target.Scope() == hitWorkspaceFocusTab:
			if pane, ok := state.deck.Pane(workspaceID, layoutcore.PaneID(item(target))); ok {
				session, _ = state.sessionByIDPointer(uint32(pane.SessionID))
			}
		default:
			if pane, ok := state.workspacePaneTabByHit(target); ok {
				session, _ = state.sessionByIDPointer(uint32(pane.SessionID))
			}
		}
	}
	if !state.canDisconnect(session) {
		return nil
	}
	if session.desk != nil && !session.desk.ended && !session.desk.readOnly && !session.desk.released {
		return nil
	}
	ownerWorkspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok || ownerWorkspace != workspaceID {
		return nil
	}
	return session
}

func (state *State) disconnectShortcut(target gfx.ID) gfx.EventResult {
	session := state.disconnectShortcutSession(target)
	if session == nil {
		return gfx.EventResult{}
	}
	state.askSessionLink(session, true)
	return gfx.EventResult{Handled: true, Repaint: true}
}

// shortcut shares contextual routing between printable and named bindings.
func (state *State) shortcut(event gfx.KeyEvent, chord keymap.Chord) gfx.EventResult {
	if held := &state.ai.panel.selectionShortcut; *held == chord {
		if !event.Repeat {
			*held = keymap.Chord{}
		}
		if event.Repeat || event.Release {
			return gfx.EventResult{Handled: true}
		}
	}
	action := state.workspaceShortcut(chord, event.Target)
	if chord.Char != 'c' || chord.Modifiers != gfx.ModifierControl {
		return state.routeShortcut(event, chord, action)
	}
	// Let a custom action or snippet take the chord first. A binding alone
	// doesn't mean it handled the key: Cut and terminal priority can decline it.
	if action != shortcutCopy {
		result := state.routeShortcut(event, chord, action)
		if result.Handled {
			state.cancelCtrlCArm()
			return result
		}
		if protected, handled := state.ctrlCShortcut(event, chord); handled {
			return protected
		}
		return result
	}
	if result, handled := state.ctrlCShortcut(event, chord); handled {
		return result
	}
	return state.routeShortcut(event, chord, action)
}

func (state *State) routeShortcut(event gfx.KeyEvent, chord keymap.Chord, action shortcutAction) gfx.EventResult {
	if !state.shortcutStaysInTerminal(action) && !terminalClipboardChord(action, chord) && state.terminalTakesShortcuts(event.Target) {
		// Decline both the press and the release. The focused terminal encodes
		// them according to the shell's keyboard protocol.
		return gfx.EventResult{}
	}
	// The accept-suggestion key is terminal input, not an application action:
	// the terminal's own key path matches it against a live suggestion, and
	// every other context keeps the key. Returning unhandled here leaves text
	// inputs, notes popups, dialogs and remote desktops exactly as they were.
	if chord == state.shortcuts.chords.Chord(shortcutAcceptSuggestion) {
		return gfx.EventResult{}
	}
	// Ctrl+W is the shell's word-delete key, even when it is also the default
	// close-tab binding. Decline both the press and the release before shortcut
	// routing consumes them; terminalKey encodes the program's keyboard mode.
	// The user can choose to give Control+W to Close tab in a terminal instead.
	if chord.Modifiers == gfx.ModifierControl && chord.Char == 'w' &&
		action == shortcutCloseTab && !state.terminalCtrlWCloseTab && state.runningTerminalInput(event.Target) {
		return gfx.EventResult{}
	}
	if session := state.runningTerminalSession(event.Target); session != nil {
		// Where Control+V is given to the program (macOS, whose paste is
		// Command+V, or Windows/Linux with the Ctrl+V paste setting off), it is
		// vim's blockwise visual mode and the shell's quoted-insert: decline both
		// the press and the release and let terminalKey encode 0x16 (or the
		// negotiated kitty chord) instead of pasting the clipboard. Either way
		// Paste keeps its own terminal chord, Control+Shift+V, the way
		// Ctrl+Shift+C keeps Copy here.
		if chord.Modifiers == gfx.ModifierControl && chord.Char == 'v' && action == shortcutPaste && !state.terminalPastesOnCtrlV() {
			return gfx.EventResult{}
		}
		if chord.Modifiers == gfx.ModifierControl|gfx.ModifierShift && chord.Char == 'v' {
			if event.Release || event.Repeat {
				return gfx.EventResult{Handled: true}
			}
			state.pasteIntoTerminal(session)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	if state.notesOverlayOpen() {
		if action.clipboard() || action == shortcutSelectAll || action == shortcutNone {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	if action.resizesPane() && state.modal == modalNone && state.shortcutTerminalSession(event.Target) == nil {
		return gfx.EventResult{}
	}
	// A program that owns the grid gets the whole chord, including repeats
	// and releases, just as the terminal menu disables wrapping for it.
	if action == shortcutWordWrap && state.modal == modalNone && !state.canToggleWordWrap(event.Target) {
		return gfx.EventResult{}
	}
	if event.Release {
		if action == shortcutSelectAll && state.shortcutTerminalSession(event.Target) == nil {
			return gfx.EventResult{}
		}
		// Swallow the release of every press this routing consumed, a snippet
		// chord included, so a terminal that asked for releases is not sent the
		// end of a press it never saw.
		consumed := action != shortcutNone ||
			state.activeSection == sectionTerminal && state.snippetFor(chord, -1) >= 0
		return gfx.EventResult{Handled: consumed}
	}
	if state.modal == modalShortcutCapture {
		return state.captureShortcut(event, chord)
	}
	if chord.Char == '+' && action == shortcutNone && state.snippetNamed(chord) == "" {
		// Preserve the default zoom-in alias without collapsing a custom + binding.
		alias := keymap.Chord{Modifiers: chord.Modifiers &^ gfx.ModifierShift, Char: '='}
		if state.shortcuts.actionFor(alias) == shortcutZoomIn {
			chord = alias
			action = shortcutZoomIn
		}
	}
	if login := state.ai.login; login != nil && state.ai.cfg.dialog == aiDialogCLILogin {
		if action == shortcutNone {
			return gfx.EventResult{}
		}
		if action == shortcutPaste && event.Target == hitAICLILoginTerminal && login.term.shell != nil && !login.finished {
			if text, err := state.options.ClipboardText(); err == nil {
				login.term.shell.Write(term.EncodePaste(text, login.term.screen.Modes().BracketedPaste))
			}
		}
		if action == shortcutCloseTab {
			state.aiStopCLILogin()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	// Plain and Alt/Shift bindings must leave ordinary text editing usable.
	// The assistant toggle is the one exception: opening the panel puts the
	// keyboard in its message box, and on Windows and Linux the default chord
	// (Alt+Shift+A) has no Control/Command, so this guard would swallow the
	// very chord that opened the panel. Only the bound toggle, only its Alt
	// chord, and only over the assistant's own text inputs pass; a plain or
	// Shift-only binding still types into the box, and every other field keeps
	// Alt/Shift chords for text.
	if chord.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 && state.shortcutTextInput(event.Target) {
		if !(action == shortcutAssistant && chord.Modifiers&gfx.ModifierAlt != 0 && state.inAIPanel(event.Target)) {
			return gfx.EventResult{}
		}
	}
	if result := state.remoteSearchShortcut(event); result.Handled {
		return result
	}
	if result, handled := state.remoteDetailShortcut(event); handled {
		return result
	}
	if result, handled := state.remoteLogShortcut(event); handled {
		return result
	}
	if state.modal != modalNone || state.monitorProcessDetailsOpen() {
		return gfx.EventResult{}
	}
	if _, view := state.focusedDesktop(event.Target); view != nil && (isEscapeChord(event) || !view.released) {
		// The keyboard belongs to the remote desktop: none of Motty's shortcuts run.
		return state.desktopShortcut(view, event)
	}
	if result, handled := state.sftpTabShortcut(event); handled {
		return result
	}
	if result, handled := state.documentTabShortcut(event); handled {
		return result
	}
	if result, handled := state.remoteToolPanelShortcut(event); handled {
		return result
	}
	if result := state.noteEditingKey(event); result.Handled {
		return result
	}
	if result := state.notePreviewShortcut(event); result.Handled {
		return result
	}
	if action.clipboard() && state.notesTextInput(event.Target) {
		return gfx.EventResult{}
	}
	if state.noteSidebarVisible() && tree.Within(event.Target.Scope(), notesHits) && event.Target != hitNoteSearch && action.clipboard() {
		return gfx.EventResult{Handled: true}
	}
	if result, handled := state.aiPanelShortcut(event); handled {
		return result
	}
	if result, handled := state.sftpClipboardShortcut(event, action); handled {
		return result
	}
	if result, handled := state.sftpDialogClipboardShortcut(event, action); handled {
		return result
	}
	if action == shortcutSelectAll {
		return state.runSelectAllShortcut(event)
	}
	if action == shortcutCut {
		// Only file rows cut. Anywhere else the chord belongs to what has the
		// keyboard: Ctrl+X to nano or readline, Shift+Delete to the shell.
		return gfx.EventResult{}
	}
	if action == shortcutNone {
		if index := state.snippetFor(chord, -1); index >= 0 && state.activeSection == sectionTerminal && !state.terminalOnly {
			if !event.Repeat {
				state.sendSnippet(index)
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if state.terminalOnly && !shortcutInTerminalOnly(action) {
		return gfx.EventResult{}
	}
	if action == shortcutTabNumber {
		return state.tabNumberShortcut(chord, event)
	}
	if action == shortcutCopy && chord.Modifiers == gfx.ModifierControl && chord.Char == 'c' {
		// With no selection, Ctrl+C belongs to the foreground terminal
		// program. Let the normal key path encode it (including kitty and
		// win32-input-mode), rather than consuming an empty copy operation.
		_, target, embedded := state.decodePaneHit(event.Target)
		if !embedded {
			target = event.Target
		}
		if session := state.terminalSession(target); session != nil && session.term != nil && !session.term.selection.selected {
			return gfx.EventResult{}
		}
		if session := state.terminalPageSession(target); session != nil && session.term != nil && !session.term.selection.selected {
			return gfx.EventResult{}
		}
	}
	if event.Repeat && !action.repeats() {
		return gfx.EventResult{Handled: true}
	}
	if action == shortcutFind {
		if result, handled := state.sftpFilterShortcut(event.Target); handled {
			return result
		}
	}
	if action == shortcutFilesPath {
		if result, handled := state.sftpPathShortcut(event.Target); handled {
			return result
		}
		return gfx.EventResult{}
	}
	if action == shortcutTerminalFolder {
		return state.openTerminalFolder(event.Target)
	}
	if action == shortcutDuplicateTerminal {
		return state.duplicateTerminal(event.Target)
	}
	if action == shortcutDisconnect {
		return state.disconnectShortcut(event.Target)
	}
	if action == shortcutAddSelectionToAI {
		state.ai.panel.selectionShortcut = chord
		state.addTerminalSelectionToAI(state.focusedShortcutTerminal(event.Target))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return state.executeShortcut(action)
}

func (action shortcutAction) globalInTerminal() bool {
	return action == shortcutCommandPalette || action == shortcutAppLock
}

// closeTabCtrlW reports whether Close tab is bound to Control+W, the shell's
// word-delete key; only then does the terminal conflict exist and the setting
// that resolves it apply.
func (state *State) closeTabCtrlW() bool {
	chord := state.shortcuts.chords.Chord(shortcutCloseTab)
	return chord.Modifiers == gfx.ModifierControl && chord.Char == 'w'
}

// shortcutStaysInTerminal reports an action that keeps its Motty binding while a
// focused terminal takes the other shortcuts: the command palette and app lock
// always, and Close tab on Control+W when the user chose it to close tabs in a
// terminal.
func (state *State) shortcutStaysInTerminal(action shortcutAction) bool {
	return action.globalInTerminal() ||
		action == shortcutCloseTab && state.terminalCtrlWCloseTab && state.closeTabCtrlW()
}

// terminalClipboardChord reports the terminal's own clipboard commands, which
// stay with Motty while it forwards the application shortcuts. Copy and Paste
// keep the bindings the settings page shows; Ctrl+Shift+C and Ctrl+Shift+V are
// the terminal chords that still work where one of those bindings gives the
// key to the program (Ctrl+C without a selection, Ctrl+V on macOS or with paste disabled).
// What each chord does is decided by the normal clipboard checks below.
func terminalClipboardChord(action shortcutAction, chord keymap.Chord) bool {
	if action == shortcutCopy || action == shortcutPaste {
		return true
	}
	return chord.Modifiers == gfx.ModifierControl|gfx.ModifierShift && (chord.Char == 'c' || chord.Char == 'v')
}

func (state *State) terminalTakesShortcuts(target gfx.ID) bool {
	return state.terminalShortcutPriority && !state.terminalMenu.open && state.openMenuScroll() == nil &&
		!state.notesOverlayOpen() && state.runningTerminalInput(target)
}

func (state *State) runningTerminalInput(target gfx.ID) bool {
	return state.runningTerminalSession(target) != nil
}

// runningTerminalSession is the live terminal that owns key input for target, or
// nil: the session a Control chord would reach when the terminal, and not a
// dialog or text field, holds the keyboard.
func (state *State) runningTerminalSession(target gfx.ID) *Session {
	if state.modal != modalNone || !state.terminalPage() || target.IsZero() {
		return nil
	}
	if _, local, embedded := state.decodePaneHit(target); embedded {
		target = local
	}
	session := state.terminalSession(target)
	if session == nil {
		session = state.terminalPageSession(target)
	}
	if session != nil && state.paintsTerminalPane(session) && session.term.shell != nil && !session.term.ended {
		return session
	}
	return nil
}

// terminalPastesOnCtrlV reports whether Control+V in a focused terminal pastes
// the clipboard instead of reaching the foreground program. Windows and Linux
// paste by default; the user can turn it off in Settings to hand Control+V to
// the program. macOS always hands Control+V through because Paste is Command+V
// there.
func (state *State) terminalPastesOnCtrlV() bool {
	return platformPastesOnCtrlV() && !state.terminalCtrlVPasteOff
}

// terminalPasteChord is the chord the terminal's own Paste command shows: the
// binding that actually pastes here. A paste chord of Control+V is a lie where
// Control+V goes to the foreground program (macOS, or the Ctrl+V paste setting
// turned off), so there the menu shows the terminal's own Control+Shift+V
// instead.
func (state *State) terminalPasteChord() keymap.Chord {
	paste := state.shortcuts.chords.Chord(shortcutPaste)
	if !state.terminalPastesOnCtrlV() && paste.Modifiers == gfx.ModifierControl && paste.Char == 'v' {
		return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'v'}
	}
	return paste
}

// shortcutTextInput includes native inputs owned by embedded presenters, whose
// editors are resolved separately from EditorFor by the main window.
func (state *State) shortcutTextInput(target gfx.ID) bool {
	if target.IsZero() {
		return false
	}
	context := app.TextInputContext{ID: target}
	if (state.dockedRemoteToolForHit(target) != nil || state.dockedRemoteToolWithModal() != nil) &&
		state.chrome.windowPage != nil && state.chrome.windowPage.TextInput(context) != nil {
		return true
	}
	return state.EditorFor(target) != nil || state.SFTPTabInput(context) != nil ||
		state.DocumentTabInput(context) != nil ||
		state.RemoteToolPanelInput(context) != nil ||
		state.SFTPInput(context) != nil || state.RemoteToolsInput(context) != nil ||
		state.AIPanelInput(context) != nil
}

// tabNumberShortcut jumps to the tab the pressed digit names. A digit with no
// tab behind it stays with the terminal where Control plus a digit is a control
// code; Command has no terminal meaning, so the Mac keeps the press.
func (state *State) tabNumberShortcut(chord keymap.Chord, event gfx.KeyEvent) gfx.EventResult {
	index := int(chord.Char - '1')
	if !event.Repeat && state.activateTopTab(index) {
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTopTabFocusHit()}
	}
	if chord.Modifiers&gfx.ModifierMeta == 0 && index >= state.topTabCount() {
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true}
}

// captureShortcut binds the chord the shortcut dialog is waiting for, or says
// why it cannot be: another action or a snippet already has it.
func (state *State) captureShortcut(event gfx.KeyEvent, chord keymap.Chord) gfx.EventResult {
	if state.globalShortcutCapture {
		return state.captureGlobalShortcut(event, chord)
	}
	if event.Repeat {
		return gfx.EventResult{Handled: true}
	}
	if state.shortcutCapture == shortcutAcceptSuggestion && !validForAcceptSuggestion(chord) {
		state.shortcutError = state.messages.ShortcutsAcceptInvalid
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.globalToggleChoice.Valid() && (chord == state.globalToggleChoice ||
		state.shortcutCapture == shortcutTabNumber && tabNumberFamily(chord, state.globalToggleChoice)) {
		state.shortcutError = fmt.Sprintf(state.messages.ShortcutsConflictFmt, state.messages.ShortcutGlobalToggle)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if owner := state.snippetNamed(chord); owner != "" {
		state.shortcutError = fmt.Sprintf(state.messages.ShortcutsConflictFmt, owner)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	conflict, bound := state.shortcuts.bind(state.shortcutCapture, chord)
	if !bound {
		if conflict != shortcutNone {
			state.shortcutError = fmt.Sprintf(state.messages.ShortcutsConflictFmt, state.shortcutActionLabel(conflict))
		} else if state.shortcutCapture == shortcutTabNumber {
			state.shortcutError = state.messages.ShortcutsTabNumberInvalid
		} else {
			state.shortcutError = state.messages.ShortcutsInvalid
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	state.modal = modalNone
	state.shortcutCapture = shortcutNone
	state.shortcutError = ""
	state.save()
	return gfx.EventResult{Handled: true, Repaint: true}
}

// clearShortcut removes the chord the capture dialog is waiting for and closes
// it. The action keeps its row, reading "—", and can be given a new chord later.
func (state *State) clearShortcut(action shortcutAction) {
	if !state.shortcuts.unbind(action) {
		return
	}
	state.modal = modalNone
	state.shortcutCapture = shortcutNone
	state.shortcutError = ""
	state.save()
}

// keyShortcut runs a binding delivered as a raw key event. The keyboard stays
// with a modal dialog and with a remote desktop that has it, as for any other
// shortcut. A release of the key is swallowed too, so a terminal that asked for
// releases is not sent the end of a press it never saw.
func (state *State) keyShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if result, handled := state.terminalMenuKey(event); handled {
		return result, true
	}
	chord, ok := keymap.FromEvent(event)
	if !ok {
		return gfx.EventResult{}, false
	}
	if state.modal == modalShortcutCapture {
		if event.Release || event.Repeat {
			return gfx.EventResult{Handled: true}, true
		}
		if event.Key == gfx.KeyEscape && event.Modifiers == 0 {
			state.clickShortcutCapture(hitShortcutCaptureCancel)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return state.captureShortcut(event, chord), true
	}
	// The snippet editor records a named key here because only printable keys
	// reach Shortcut: a function key arrives as a named key through OnKey, so
	// this is where its press is taken and, on release, swallowed.
	if state.modal == modalNone && state.activeSection == sectionSnippets && state.snippets.inline.capturing {
		if event.Key == gfx.KeyEscape && event.Modifiers == 0 {
			return gfx.EventResult{}, false
		}
		if event.Release {
			return gfx.EventResult{Handled: true}, true
		}
		return state.captureInlineSnippetShortcut(event, chord, ok), true
	}
	if state.tabDrag.active {
		return gfx.EventResult{}, false
	}
	if _, view := state.focusedDesktop(event.Target); view != nil && !view.released {
		return gfx.EventResult{}, false
	}
	// A terminal owns the Command chords nobody bound: terminalKey turns them
	// into the program's line edits or forwards them. A chord the user bound
	// belongs to the application table, as any other binding does.
	if event.Modifiers&gfx.ModifierMeta != 0 && !state.shortcutBound(event) && state.terminalHasMetaChords(event.Target) {
		return gfx.EventResult{}, false
	}
	result := state.shortcut(event, chord)
	return result, result.Handled
}

// terminalHasMetaChords reports whether the target is a running terminal, which
// handles Command chords itself. An event with no target still belongs to the
// active terminal, the way the raw key path reads it.
func (state *State) terminalHasMetaChords(target gfx.ID) bool {
	if session := state.terminalSession(target); session != nil {
		return session.term != nil
	}
	if session := state.terminalPageSession(target); session != nil {
		return session.term != nil
	}
	if session, _, ok := state.decodePaneHit(target); ok {
		return session != nil && session.term != nil
	}
	if target.IsZero() {
		session, ok := state.sessionByIDPointer(state.activeSessionID)
		return ok && session != nil && session.term != nil
	}
	return false
}

func (action shortcutAction) resizesPane() bool {
	return action >= shortcutPaneResizeLeft && action <= shortcutPaneResizeDown
}

// repeats reports whether holding the chord runs the action again and again:
// holding Control+Tab walks through the tabs.
func (action shortcutAction) repeats() bool {
	return action.resizesPane() || action == shortcutNextTab || action == shortcutPreviousTab
}

func (state *State) executeShortcut(action shortcutAction) gfx.EventResult {
	if state.terminalOnly && !shortcutInTerminalOnly(action) {
		return gfx.EventResult{}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	session, hasSession := state.sessionByIDPointer(state.activeSessionID)
	switch action {
	case shortcutCommandPalette:
		state.openCommandPalette()
		result.Focus = hitCommandPaletteSearch
	case shortcutSnippetPicker:
		state.openSnippetPicker()
		result.Focus = hitCommandPaletteSearch
	case shortcutNewWindow:
		state.openNewWindow()
	case shortcutFind:
		if hasSession && session.desk != nil {
			if state.desktopHoldsTheKeyboard() && state.desktopCommandAsCtrl(session.desk) {
				session.desk.remoteControlChord('f', false)
			}
			break
		}
		if hasSession && session.term != nil {
			return state.openTerminalFind(session)
		}
	case shortcutCopy:
		if hasSession && session.desk != nil {
			if state.desktopHoldsTheKeyboard() && state.desktopCommandAsCtrl(session.desk) {
				state.expectDesktopCopy(session.desk)
				session.desk.copyChord()
			}
			break
		}
		if hasSession && session.term != nil {
			return state.copySelection(session)
		}
	case shortcutPaste:
		if hasSession && session.desk != nil {
			if state.desktopHoldsTheKeyboard() {
				state.pasteDesktopFromClipboard(session.desk)
			}
			break
		}
		if hasSession {
			state.pasteIntoTerminal(session)
		}
	case shortcutNewTab:
		state.Click(hitNewTab)
		if state.terminalOnly {
			result.Focus = state.activeTerminalFocusHit()
		}
	case shortcutDuplicateTab:
		if state.activeSection == sectionTerminal {
			if workspace := state.deck.ActiveWorkspace(); workspace != 0 && state.duplicateTab(workspace) {
				result.Focus = state.activeTerminalFocusHit()
			}
		}
	case shortcutTerminalFolder:
		return state.openTerminalFolder(gfx.ID{})
	case shortcutDuplicateTerminal:
		return state.duplicateTerminal(gfx.ID{})
	case shortcutLocalTerminal:
		state.openLocalTerminal()
		result.Focus = state.activeTerminalFocusHit()
	case shortcutCloseTab:
		state.closeActivePaneOrTab()
	case shortcutDisconnect:
		return state.disconnectShortcut(gfx.ID{})
	case shortcutNextTab:
		if state.cycleWindowTabs(1) {
			result.Focus = state.activeTopTabFocusHit()
		}
	case shortcutPreviousTab:
		if state.cycleWindowTabs(-1) {
			result.Focus = state.activeTopTabFocusHit()
		}
	case shortcutPanePrevious:
		state.Click(hitPanePrevious)
	case shortcutPaneNext:
		state.Click(hitPaneNext)
	case shortcutPaneSplitHorizontal:
		state.Click(hitPaneSplitHorizontal)
	case shortcutPaneSplitVertical:
		state.Click(hitPaneSplitVertical)
	case shortcutPaneResizeLeft, shortcutPaneResizeRight, shortcutPaneResizeUp, shortcutPaneResizeDown:
		state.resizeActivePane(action)
	case shortcutPaneMaximize:
		state.Click(hitPaneMaximize)
	case shortcutPaneClose:
		state.Click(hitPaneClose)
	case shortcutSFTP:
		if hasSession {
			state.Click(hitSFTPOpen)
		}
	case shortcutZoomIn:
		state.zoomTerminal(1, false)
	case shortcutZoomOut:
		state.zoomTerminal(-1, false)
	case shortcutZoomReset:
		state.zoomTerminal(0, true)
	case shortcutHistory:
		if state.activeSection == sectionTerminal {
			state.toggleHistoryPanel()
			if state.historyPanelVisible() {
				result.Focus = hitHistoryPanelSearch
			} else {
				result.Focus = state.activeTerminalFocusHit()
			}
		}
	case shortcutClearScreen:
		if hasSession && session.term != nil {
			session.term.clearScreen(state.messages)
		}
	case shortcutWordWrap:
		state.toggleTerminalWordWrap()
	case shortcutCompletion:
		state.openCompletions()
	case shortcutHostsPanel:
		if !state.hostsPanelRevealable() {
			return gfx.EventResult{}
		}
		state.toggleHostsPanel()
		// Opened, the keyboard goes to the search box; closed, back to the terminal.
		if state.hostsPanelVisible() {
			result.Focus = hitHostsPanelSearch
		} else {
			result.Focus = state.activeTerminalFocusHit()
		}
	case shortcutAssistant:
		state.toggleAIPanel()
		// Opened, the keyboard goes to the message box; closed, back to the terminal.
		if state.aiPanelVisible() {
			result.Focus = hitAIInput
		} else {
			result.Focus = state.activeTerminalFocusHit()
		}
	case shortcutSettings:
		state.openSettings()
	case shortcutBroadcast:
		// The command palette and the toolbar button run this same toggle, which
		// says why a tab cannot broadcast. Outside the terminal there is no tab
		// in view to toggle, so the key is left to whatever has the keyboard.
		if state.activeSection != sectionTerminal {
			return gfx.EventResult{}
		}
		state.toggleBroadcast()
	case shortcutBroadcastAll:
		if state.activeSection != sectionTerminal {
			return gfx.EventResult{}
		}
		state.toggleBroadcastAll()
	case shortcutSelectAll:
		session = state.shortcutTerminalSession(gfx.ID{})
		if !state.selectAllTerminal(session) {
			return gfx.EventResult{}
		}
	}
	return result
}

func (state *State) notesOverlayOpen() bool {
	if state.notesVisible() && (state.notes.view.menu != "" || state.notes.view.popup != "" || state.notes.view.drawer || state.notes.confirm != "") {
		return true
	}
	return false
}

// shortcutTerminalSession returns the live terminal eligible for shortcuts at
// target, yielding when focus belongs to non-terminal controls or desktops.
func (state *State) shortcutTerminalSession(target gfx.ID) *Session {
	if state.activeSection != sectionTerminal || state.modal != modalNone || state.notesOverlayOpen() {
		return nil
	}
	if _, local, embedded := state.decodePaneHit(target); embedded {
		target = local
	}
	if state.shortcutTextInput(target) {
		return nil
	}
	session := state.terminalSession(target)
	if session == nil {
		session = state.terminalPageSession(target)
	}
	if session == nil && (target.IsZero() || target.Scope() == hitTabList) {
		session, _ = state.sessionByIDPointer(state.activeSessionID)
	}
	if session == nil || session.desk != nil || session.term == nil || session.term.screen == nil {
		return nil
	}
	return session
}

func (state *State) runSelectAllShortcut(event gfx.KeyEvent) gfx.EventResult {
	session := state.shortcutTerminalSession(event.Target)
	if session == nil {
		return gfx.EventResult{}
	}
	if event.Repeat {
		return gfx.EventResult{Handled: true}
	}
	if !state.selectAllTerminal(session) {
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func encodeTerminalPaste(value string, terminal *terminal) []byte {
	return term.EncodePaste(value, terminal.screen.Modes().BracketedPaste)
}

// pasteTerminal sends pasted text to a session's shell and lets the local
// prediction model it the way typing is modeled: text that fits the current row
// is drawn ahead of the server's echo, and the row's echo proof survives the
// paste for the input that follows. It reports whether the shell accepted the
// paste and whether the prediction overlay changed.
func (state *State) pasteTerminal(session *Session, value string) (accepted, redraw bool) {
	t := session.term
	if t == nil {
		return false, false
	}
	if !state.typed(session, encodeTerminalPaste(value, t)) {
		return false, t.prediction.reset()
	}
	return true, t.prediction.paste(t, value, state.now(), t.inputLine && !session.isLocal(), t.lastInputID)
}

// pasteIntoTerminal sends the system clipboard to a live shell as a paste.
func (state *State) pasteIntoTerminal(session *Session) {
	if session.term == nil || session.term.shell == nil || state.modal != modalNone {
		return
	}
	if read := state.options.ClipboardTextAsync; read != nil {
		// Start the browser request while the key or menu gesture is active.
		// A permission prompt can outlive the tab, its shell or its focus.
		id, owner, token := session.ID, session.term, session.term.folderToken
		finish := func(value string, err error) {
			current := state.clipboardPasteSession(id, owner, token)
			if current == nil {
				return
			}
			if err != nil {
				state.showActionFailure(state.messages.MenuPaste, err, state.messages.ActionFeedback.WebClipboardFailed)
				return
			}
			state.pasteTerminalText(current, value)
			state.invalidateWindow()
		}
		if err := read(finish); err != nil {
			finish("", err)
		}
		return
	}
	if state.pasteClipboardFiles(session) {
		return
	}
	value, err := state.options.ClipboardText()
	if err == nil && value != "" {
		state.pasteTerminalText(session, value)
		return
	}
	// A clipboard with a picture and no words is not an empty one on a server that
	// takes pictures; some systems also answer a text request on it with an error.
	if state.pasteClipboardImage(session) {
		return
	}
	if err == nil || state.clipboardHoldsImage() {
		// Nothing travels as text, but a program that reads pictures from the
		// clipboard itself (OpenCode, for one) waits for a paste with no content
		// to do so, as it gets from iTerm2, Ghostty and kitty. Without bracketed
		// paste an empty paste is no event at all, so nothing is sent.
		if session.term.screen.Modes().BracketedPaste {
			state.typed(session, encodeTerminalPaste("", session.term))
		}
		return
	}
	state.status = fmt.Sprintf(state.messages.StatusClipboardReadFailedFmt, err)
}

// clipboardPasteSession resolves a delayed user gesture again instead of
// retaining a pointer into the session slice across a browser permission prompt.
func (state *State) clipboardPasteSession(id uint32, owner *terminal, token string) *Session {
	if state.activeSection != sectionTerminal || state.activeSessionID != id ||
		state.modal != modalNone || state.appAccessBlocked() || state.notesOverlayOpen() {
		return nil
	}
	return state.livePasteSession(id, owner, token)
}

// pasteTerminalText sends text through the same review, multiline guard and
// bracketed-paste path as clipboard text. PRIMARY has no image or empty-paste
// fallback: an empty or unavailable selection is simply not pasted.
func (state *State) pasteTerminalText(session *Session, value string) {
	if value == "" || session.term == nil || session.term.shell == nil || state.modal != modalNone {
		return
	}
	session.term.pasteFileSeq++
	state.cancelPasteQueue(session.term)
	if state.reviewTerminalPaste(session, value) {
		return
	}
	if state.guardTerminalText(session, app.TextEvent{Kind: app.TextPaste, Text: value}) {
		return
	}
	state.pasteTerminal(session, value)
}

// clipboardHoldsImage reports whether the system clipboard has a picture, for a
// text request that failed on it: some systems answer that with an error.
func (state *State) clipboardHoldsImage() bool {
	_, err := state.options.ClipboardImagePNG()
	return err == nil || errors.Is(err, app.ErrTooLarge)
}

func editorSelectedText(editor *text.Editor) string {
	if editor == nil {
		return ""
	}
	selection := editor.Selection()
	if selection.Start == selection.End {
		return ""
	}
	return editor.String()[editor.ByteOffset(selection.Start):editor.ByteOffset(selection.End)]
}

// sftpDialogClipboardShortcut handles copy/paste while an SFTP dialog is open,
// keeping non-editor panel focus from leaking to the terminal command line or
// multi-line paste review modal.
func (state *State) sftpDialogClipboardShortcut(event gfx.KeyEvent, action shortcutAction) (gfx.EventResult, bool) {
	if (action != shortcutCopy && action != shortcutPaste) ||
		state.activeSection != sectionTerminal || state.modalBlocksPanel() || !state.filesPanelShown() {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || !session.files.dialogOpen() {
		return gfx.EventResult{}, false
	}
	_, target, embedded := state.decodePaneHit(event.Target)
	if !embedded {
		target = event.Target
	}
	if state.terminalSession(target) != nil || state.terminalPageSession(target) != nil {
		return gfx.EventResult{}, false
	}
	if event.Repeat {
		return gfx.EventResult{Handled: true}, true
	}
	if editor := state.sftpEditor(target); editor != nil && !session.files.busy {
		if action == shortcutPaste {
			if state.options.ClipboardText != nil {
				value, err := state.options.ClipboardText()
				if err == nil && value != "" {
					value = text.SingleLine(value)
					app.TextEvent{Kind: app.TextPaste, Text: value}.Apply(editor)
					return gfx.EventResult{Handled: true, Repaint: true}, true
				}
			}
			return gfx.EventResult{Handled: true}, true
		}
		if selected := editorSelectedText(editor); selected != "" {
			return gfx.EventResult{Handled: true, ClipboardText: selected}, true
		}
	}
	return gfx.EventResult{Handled: true}, true
}
