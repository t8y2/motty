package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func TestSyntaxContrast(t *testing.T) {
	state := &State{}
	for _, mode := range []appearance{appearanceDark, appearanceLight} {
		state.setAppearance(mode)
		pal := state.pal
		bg := components.TextEntryRecipe(state.theme, gfx.State{}).Fill
		preview := components.MarkdownLookFor(state.theme).CodeFill
		for class := components.CodeComment; class < components.MarkdownCodeClasses; class++ {
			if ratio := inkContrast(state.panelCodeColors[class], pal.terminal); ratio < 4.5 {
				t.Errorf("dark=%v class %d panel contrast %.2f", pal.dark, class, ratio)
			}
			if ratio := inkContrast(state.codeColors()[class], bg); ratio < 4.5 {
				t.Errorf("dark=%v class %d editor contrast %.2f", pal.dark, class, ratio)
			}
			if ratio := inkContrast(state.previewColors[class], preview); ratio < 4.5 {
				t.Errorf("dark=%v class %d preview contrast %.2f", pal.dark, class, ratio)
			}
		}
		if state.markdownDivider != pal.muted {
			t.Error("changed a readable Markdown table divider")
		}
		for _, run := range state.highlightNoteMarkdown("markdown", "**strong** `code` [link](url) |", nil) {
			if ratio := inkContrast(run.Color, bg); ratio < 4.5 {
				t.Errorf("dark=%v Markdown offset %d contrast %.2f", pal.dark, run.Start, ratio)
			}
		}
	}
}

func TestSyntaxInkPreservesReadableColors(t *testing.T) {
	for _, bg := range []gfx.Color{gfx.RGB(0, 0, 0), gfx.RGB(255, 255, 255), gfx.RGB(120, 120, 120)} {
		if ink := syntaxInk(bg, bg); inkContrast(ink, bg) < 4.5 {
			t.Errorf("adjusted ink %v still blends into %v", ink, bg)
		}
	}
	if ink := syntaxInk(darkPalette.accent, darkPalette.workspace); ink != darkPalette.accent {
		t.Fatal("changed an already readable color")
	}
}
