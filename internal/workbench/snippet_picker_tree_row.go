package workbench

import "github.com/vivaui/viva/ui"

func (state *State) declareSnippetPickerTreeRow(row int) {
	palette := &state.commandPalette
	entry := palette.entries[palette.visible[row]]
	state.openSnippetPickerMenuOn(ui.Canvas(), palette.snippetTree.state.RowID(row), entry)
	color, detail := state.pal.text, state.pal.muted
	if palette.selected == row {
		color, detail = state.pal.onAccent, state.pal.onAccent
	}
	ui.Row().Fill().Gap(8).Items(ui.Center).PadX(6).Children(func() {
		ui.Text(entry.label).FontSize(metrics.FontSizeM).Color(color).Ellipsis().Grow(1)
		if entry.detail != "" {
			ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(detail).Ellipsis().MaxWidth(palette.bodyWidth * 0.45).Shrink(0)
		}
	})
}
