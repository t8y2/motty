package workbench

import (
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// typeInto delivers text the way the runtime does: it asks which editor backs
// the focused hit, then applies a native insert event to it.
func typeInto(state *State, hit gfx.ID, value string) {
	app.TextEvent{Kind: app.TextInsert, Text: value}.Apply(state.EditorFor(hit))
}
