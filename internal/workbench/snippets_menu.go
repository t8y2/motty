package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

var (
	hitSnippetMenuDismiss   = tree.ID(snippetsHits, "snippet-menu-dismiss")
	hitSnippetMenuSend      = tree.ID(snippetsHits, "snippet-menu-send")
	hitSnippetMenuEdit      = tree.ID(snippetsHits, "snippet-menu-edit")
	hitSnippetMenuCopy      = tree.ID(snippetsHits, "snippet-menu-copy")
	hitSnippetMenuDelete    = tree.ID(snippetsHits, "snippet-menu-delete")
	hitSnippetMenuUp        = tree.ID(snippetsHits, "snippet-menu-up")
	hitSnippetMenuDown      = tree.ID(snippetsHits, "snippet-menu-down")
	hitSnippetMenuMoveGroup = tree.ID(snippetsHits, "snippet-menu-move-group")
)

// snippetMenu is the right-click menu of a row of the Snippets page: which
// snippet, and where it was asked for. Closed, it costs nothing.
type snippetMenu struct {
	open       bool
	pick       bool // lists the terminals to send to, instead of the row's actions
	fromPicker bool
	fromBar    bool // opened from a chip of the command bar, not from the page
	fromDrawer bool // opened from a chip hosted inside the unified side drawer
	index      int
	recordID   string // the snippet the menu was opened on
	at         gfx.Point
}

// openSnippetMenuOn is called while painting a snippet row: when this paint is the
// event pass of a secondary press on that row it selects the row and opens its
// menu there.
func (state *State) openSnippetMenuOn(canvas *gfx.Canvas, id gfx.ID, index int) {
	event, ok := canvas.PointerOn(id)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone || state.activeSection != sectionSnippets {
		return
	}
	state.snippets.selected = index
	state.snippetMenu = snippetMenu{open: true, index: index, recordID: state.snippets.list[index].recordID, at: gfx.Point{X: event.X, Y: event.Y}}
	canvas.Consume()
}

// openSnippetBarMenuOn is the same for a chip of the command bar: a secondary
// press opens the snippet's own menu there, so a command added to the bar can
// still be edited or removed without leaving the terminal page.
func (state *State) openSnippetBarMenuOn(canvas *gfx.Canvas, id gfx.ID, index int) {
	state.openSnippetChipMenuOn(canvas, id, index, gfx.Rect{}, false)
}

func (state *State) openSnippetChipMenuOn(canvas *gfx.Canvas, id gfx.ID, index int, rect gfx.Rect, fromDrawer bool) {
	event, ok := canvas.PointerOn(id)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone {
		return
	}
	// When both the bottom strip and the unified drawer's Scripts tab are
	// visible simultaneously, ignore a secondary press whose coordinates belong
	// to the other surface so the right-clicked surface claims its own menu.
	if rect.Width > 0 && rect.Height > 0 && (event.X != 0 || event.Y != 0) && !pointInRect(event.X, event.Y, rect) {
		return
	}
	state.snippetMenu = snippetMenu{
		open:       true,
		fromBar:    true,
		fromDrawer: fromDrawer,
		index:      index,
		recordID:   state.snippets.list[index].recordID,
		at:         gfx.Point{X: event.X, Y: event.Y},
	}
	canvas.Consume()
}

func (state *State) declareSnippetMenu() {
	state.declareSnippetFolderMenu()
	state.declareSnippetBlankMenu()
	menu := &state.snippetMenu
	if !menu.open {
		return
	}
	picker := menu.fromPicker && state.modal == modalCommandPalette && state.commandPalette.snippets
	barOpen := state.commandsBarVisible()
	if menu.fromDrawer {
		barOpen = state.sideDrawerHosting(drawerTabCommands)
	}
	if menu.index < 0 || menu.index >= len(state.snippets.list) || state.snippets.list[menu.index].recordID != menu.recordID ||
		(menu.fromPicker && !picker) || (!menu.fromPicker && state.modal != modalNone) ||
		(!menu.fromBar && !menu.fromPicker && state.activeSection != sectionSnippets) ||
		(menu.fromBar && (!state.terminalPage() || !state.commandsBarAvailable() || !barOpen)) {
		menu.open = false
		return
	}
	m := state.messages.Tools
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	if menu.pick {
		background := menu.index >= 0 && menu.index < len(state.snippets.list) && state.snippets.list[menu.index].Background
		for i := range state.sessions {
			session := &state.sessions[i]
			if session.term == nil && (!background || session.conn == nil) {
				continue
			}
			current := ""
			if session.ID == state.activeSessionID {
				current = m.SnippetSendCurrent
			}
			rows.add(components.ContextMenuItem{ID: hitSnippetPickList.At(int(session.ID)), Label: session.Title, Icon: icon(iconTerminal), Shortcut: current})
		}
	} else {
		state.snippetActionRows(&rows, !menu.fromBar)
	}
	state.declareRowsMenu(&menu.open, menu.at, hitSnippetMenuDismiss, &rows, state.chooseSnippetMenu)
}

// snippetActionRows 根据来源提供操作；选择器按自身可见顺序移动，
// 设置页沿用其筛选规则，命令栏不提供排序操作。
func (state *State) snippetActionRows(rows *menuRows, moves bool) {
	m := state.messages.Tools
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	if !state.snippetMenu.fromPicker {
		rows.add(components.ContextMenuItem{ID: hitSnippetMenuSend, Label: m.SnippetSend, Icon: icon(iconPlay)})
	}
	neighbor := state.snippetNeighbor
	if state.snippetMenu.fromPicker {
		neighbor = state.snippetPickerNeighbor
	}
	if moves {
		rows.separate()
		if !state.snippetMenu.fromPicker {
			rows.add(components.ContextMenuItem{ID: hitSnippetMenuMoveGroup, Label: m.SnippetMoveToGroup, Icon: icon(iconFolderOpen)})
		}
		rows.add(components.ContextMenuItem{ID: hitSnippetMenuUp, Label: m.SnippetMoveUp, Icon: icon(iconArrowUp), Disabled: neighbor(state.snippetMenu.index, -1) < 0})
		rows.add(components.ContextMenuItem{ID: hitSnippetMenuDown, Label: m.SnippetMoveDown, Icon: icon(iconChevronDown), Disabled: neighbor(state.snippetMenu.index, 1) < 0})
	}
	rows.separate()
	if !moves || state.snippetMenu.fromPicker {
		rows.add(components.ContextMenuItem{ID: hitSnippetMenuEdit, Label: m.SnippetEdit, Icon: icon(iconPencil)})
	}
	if state.snippetMenu.fromPicker {
		rows.add(components.ContextMenuItem{ID: hitSnippetMenuCopy, Label: m.SnippetCopyContent, Icon: icon(iconCopy)})
	}
	rows.add(components.ContextMenuItem{ID: hitSnippetMenuDelete, Label: m.SnippetDelete, Icon: icon(iconTrash), Variant: components.ContextMenuItemDestructive})
}

// chooseSnippetMenu runs a choice of the menu, which closed with it.
func (state *State) chooseSnippetMenu(id gfx.ID) {
	menu := state.snippetMenu
	index := state.snippetIndexByRecordID(menu.recordID)
	if index < 0 {
		return
	}
	if id.Scope() == hitSnippetPickList {
		if session, ok := state.sessionByIDPointer(uint32(item(id))); ok &&
			(session.term != nil || index >= 0 && index < len(state.snippets.list) && state.snippets.list[index].Background && session.conn != nil) {
			state.sendSnippetPicked(index, session)
		}
		return
	}
	switch id {
	case hitSnippetMenuSend:
		if menu.fromBar {
			if state.sendSnippet(index) && (index < 0 || index >= len(state.snippets.list) || !state.snippets.list[index].Background) {
				state.returnKeyboardToTerminal()
			}
		} else {
			state.sendSnippetFromPage(index, menu.at)
		}
	case hitSnippetMenuEdit:
		if menu.fromPicker {
			state.closeCommandPalette()
		}
		state.focusInlineSnippet(index)
	case hitSnippetMenuCopy:
		if index >= 0 && index < len(state.snippets.list) && state.options.SetClipboardText != nil {
			if err := state.options.SetClipboardText(state.snippets.list[index].Command); err != nil {
				state.showActionFailure(state.messages.Tools.SnippetCopyContent, err, state.messages.ActionFeedback.ClipboardFailed)
			}
		}
	case hitSnippetMenuMoveGroup:
		state.openSnippetMoveGroup(index)
	case hitSnippetMenuUp:
		if menu.fromPicker {
			state.moveSnippetPicker(index, -1)
		} else {
			state.moveSnippet(index, -1)
		}
	case hitSnippetMenuDown:
		if menu.fromPicker {
			state.moveSnippetPicker(index, 1)
		} else {
			state.moveSnippet(index, 1)
		}
	case hitSnippetMenuDelete:
		state.commandPalette.returnToPicker = menu.fromPicker
		state.openSnippetDelete(index)
	}
}
