package workbench

import (
	"github.com/vivaui/viva/ui"
)

func (state *State) declareSnippetPickerTreeRow(row int) {
	palette := &state.commandPalette
	entry := palette.entries[palette.visible[row]]
	state.openSnippetPickerMenuOn(ui.Canvas(), palette.snippetTree.state.RowID(row), entry)
	color, detail := state.pal.text, state.pal.muted
	if palette.selected == row {
		color, detail = state.pal.onAccent, state.pal.onAccent
	}
	ui.Row().Fill().Gap(8).Items(ui.Center).PadX(6).Children(func() {
		index, cmd := entry.target.In(hitSnippetSendList)
		if cmd && state.snippets.list[index].Icon != snippetIconAuto {
			ui.Icon(state.snippetIconArt(state.snippets.list[index].Icon)).Size(15, 15).Color(detail).Shrink(0)
		}
		ui.Text(entry.label).FontSize(metrics.FontSizeM).Color(color).Ellipsis().MinWidth(0).Grow(1)
		if entry.detail != "" {
			ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(detail).Ellipsis().MaxWidth(palette.bodyWidth * 0.45).Shrink(0)
		}
		if cmd && state.snippetSend.target == sendAll && state.snippetSend.sourceID != "" &&
			state.snippetSend.sourceID == state.snippets.list[index].recordID && state.snippetSend.input.RuneCount() != 0 {
			ui.Icon(lucideIcons[iconCheck]).Size(16, 16).Color(color).Shrink(0)
		}
	})
}
