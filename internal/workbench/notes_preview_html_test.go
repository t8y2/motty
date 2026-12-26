//go:build darwin || linux || windows

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
	"github.com/vivaui/viva/text"
)

// The note preview renders the inline HTML a note carries (#3912): formatting
// tags style their text, unknown tags lose themselves and keep their text,
// script keeps nothing, and a lone less-than stays as typed.
func TestNotePreviewRendersInlineHTML(t *testing.T) {
	state, _, _, _ := liveSession(t)
	n := &state.notes
	v := &n.view
	v.mode = notePreview
	n.selected = "note-html"
	entry := savedNote{ID: "note-html", Title: "HTML note", Body: "before <b>bold</b> middle <div>kept</div> after <script>drop</script>1<2"}
	n.list = append(n.list, entry)
	n.body = *text.NewEditor(entry.Body)
	canvas := gfx.Canvas{}
	style := noteMarkdownStyle(state)
	n.doc.Parse(entry.Body)
	n.rendered.Layout(&canvas, style, &n.doc, 400)
	if len(n.doc.Blocks) == 0 {
		t.Fatal("the note body parsed to no blocks")
	}
	var plain strings.Builder
	for i := range n.doc.Blocks {
		for _, span := range n.doc.Spans(&n.doc.Blocks[i]) {
			plain.WriteString(span.Text)
		}
	}
	got := plain.String()
	for _, want := range []string{"before ", "bold", " kept ", "1<2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("preview text %q misses %q", got, want)
		}
	}
	for _, gone := range []string{"<b>", "</b>", "<div>", "<script>", "drop"} {
		if strings.Contains(got, gone) {
			t.Fatalf("preview text %q still shows %q", got, gone)
		}
	}
	var bold bool
	for i := range n.doc.Blocks {
		for _, span := range n.doc.Spans(&n.doc.Blocks[i]) {
			if span.Text == "bold" && span.Style&markdown.Bold != 0 {
				bold = true
			}
		}
	}
	if !bold {
		t.Fatal("the b tag did not style its text bold")
	}
}
