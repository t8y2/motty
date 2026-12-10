package workbench

import "github.com/vivaui/viva/gfx"

// snippetPickerNeighbor 按选择器的可见顺序查找同组命令，不使用设置页筛选。
func (state *State) snippetPickerNeighbor(source, direction int) int {
	palette := &state.commandPalette
	row := -1
	for at, entry := range palette.visible {
		if palette.entries[entry].target == hitSnippetSendList.At(source) {
			row = at
			break
		}
	}
	if row < 0 || state.snippetSend.target == sendChosen {
		return -1
	}
	for at := row + direction; at >= 0 && at < len(palette.visible); at += direction {
		index, ok := palette.entries[palette.visible[at]].target.In(hitSnippetSendList)
		if ok && sameSnippetGroup(state.snippets.list[index].Group, state.snippets.list[source].Group) {
			return index
		}
	}
	return -1
}

func (state *State) moveSnippetPicker(source, direction int) bool {
	selected := state.snippetPickerNeighbor(source, direction)
	if selected < 0 {
		return false
	}
	state.swapSnippetOrder(source, selected)
	palette := &state.commandPalette
	scroll := palette.scroll
	state.rebuildCommandPalette()
	palette.scroll = min(scroll, palette.maxScroll())
	for row, index := range palette.visible {
		if palette.entries[index].target == hitSnippetSendList.At(selected) {
			palette.selected = row
			break
		}
	}
	palette.follow()
	return true
}

func (state *State) snippetPickerOrderKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	palette := &state.commandPalette
	if !palette.snippets || event.Release || event.Modifiers != gfx.ModifierAlt ||
		(event.Key != gfx.KeyUp && event.Key != gfx.KeyDown) || state.snippetSend.target == sendChosen {
		return gfx.EventResult{}, false
	}
	row, focused := palette.rowIndex(event.Target)
	if !focused || palette.query != "" || row < 0 || row >= len(palette.visible) {
		return gfx.EventResult{Handled: true}, true
	}
	source, ok := palette.entries[palette.visible[row]].target.In(hitSnippetSendList)
	if !ok {
		return gfx.EventResult{Handled: true}, true
	}
	direction := -1
	if event.Key == gfx.KeyDown {
		direction = 1
	}
	if !state.moveSnippetPicker(source, direction) {
		return gfx.EventResult{Handled: true}, true
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: palette.rowID(palette.selected), FocusVisible: true}, true
}
