package workbench

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
)

func TestNoteOutlineNavigation(t *testing.T) {
	const heading = "## **Deployment** checklist"
	body := "# Project handbook\n\n开发记录\n\n## Setup\n\n~~~text\n# Inside code\n~~~\n\n" +
		strings.Repeat("Some background.\n\n", 38) + heading + "\n\n### Rollback\n\n" +
		strings.Repeat("Release notes.\n\n", 32)
	for _, mode := range []noteMode{noteSource, noteSplit, notePreview} {
		t.Run(string(mode), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setActiveSection(sectionNotes)
			n := &state.notes
			n.list = []savedNote{{ID: "handbook", Title: "Project handbook", Body: body}}
			if !state.selectNote("handbook") {
				t.Fatal("cannot select note")
			}
			n.view.mode = mode
			view := openWorkbenchHeadless(t, state)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			caret := n.body.Caret()
			must(view.ClickLabel("Outline"))
			must(view.Rest())
			item, ok := view.Hit("Deployment checklist")
			if !ok || item.Role != gfx.RoleMenuItem {
				t.Fatal("heading missing from outline")
			}
			var labels []string
			for _, h := range view.Snapshot().Hits {
				if h.Role == gfx.RoleMenuItem && h.ID.Scope() == item.ID.Scope() {
					labels = append(labels, h.Label)
				}
			}
			if got := strings.Join(labels, "/"); got != "Project handbook/Setup/Deployment checklist/Rollback" {
				t.Fatalf("outline entries = %q", got)
			}
			must(view.ClickLabel("Deployment checklist"))
			must(view.Rest())
			if n.view.menu != "" || n.body.String() != body || n.view.mode != mode {
				t.Fatal("navigation left the menu open or changed the note or view mode")
			}
			at := strings.Index(body, heading)
			if mode == notePreview {
				if n.body.Caret() != caret {
					t.Fatal("preview navigation moved the editor caret")
				}
			} else {
				if want := utf8.RuneCountInString(body[:at]); n.body.Caret() != want {
					t.Fatalf("caret = %d, want %d", n.body.Caret(), want)
				}
				if y, ok := n.code.YAtOffset(at); !ok || y < n.code.ScrollY()-1 || y > n.code.ScrollY()+n.sourceBounds.Height {
					t.Fatalf("heading outside source viewport at %v (scroll %v)", y, n.code.ScrollY())
				}
			}
			if mode != noteSource {
				if y, ok := n.rendered.YAtSource(body, at); !ok || y+6 < n.previewScroll-1 || y+6 > n.previewScroll+n.previewBounds.Height {
					t.Fatalf("heading outside preview at %v (scroll %v)", y, n.previewScroll)
				}
			}
		})
	}
}

func TestNoteOutlineKeyboard(t *testing.T) {
	const body = "# Setup\n\n## Restore\n\n### Rollback\n\n# Setup\n\nSecond"
	state := newTestState(t, testOptions(t))
	state.setActiveSection(sectionNotes)
	n := &state.notes
	n.list = []savedNote{{ID: "steps", Title: "Steps", Body: body}}
	if !state.selectNote("steps") {
		t.Fatal("cannot select note")
	}
	n.view.mode = noteSource
	view := openWorkbenchHeadless(t, state)
	choose := func(keys ...string) {
		t.Helper()
		if err := view.ClickLabel("Outline"); err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if err := view.Keys(key); err != nil {
				t.Fatalf("outline key %q: %v", key, err)
			}
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if n.view.menu != "" {
			t.Fatalf("outline stayed open after %v", keys)
		}
	}
	before := n.body.Caret()
	choose("Down", "Tab")
	if n.body.Caret() != before {
		t.Fatal("Tab moved the editor caret")
	}
	choose("End", "Enter")
	if n.body.Caret() != strings.LastIndex(body, "# Setup") {
		t.Fatalf("did not navigate to the second Setup heading, caret = %d", n.body.Caret())
	}
	// Type through two nested headings that start with the same letter.
	choose("Down", "r", "o", "Enter")
	if n.body.Caret() != strings.Index(body, "### Rollback") {
		t.Fatalf("typing ro missed the nested Rollback heading, caret = %d", n.body.Caret())
	}
}
