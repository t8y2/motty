//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func TestDocumentCodeMenu(t *testing.T) {
	for _, host := range []string{"tab", "window", "shared"} {
		t.Run(host, func(t *testing.T) {
			const source = "alpha\nbeta\nlast"
			d := newSyntaxTestDocument(t, "config.py", source)
			s := d.owner
			s.setLanguage(i18n.Chinese)
			d.editor.SetSelection(text.Range{End: 11}) // The last line starts at the end of the selection.
			var config app.Config
			switch host {
			case "tab":
				s.openDocumentInMainTab(d)
				config = s.WindowConfig(app.Config{Width: 1200, Height: 780, Paint: s.Paint, OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut, OnResize: s.Resize, TextInput: s.DocumentTabInput})
			case "window":
				config = d.config()
			case "shared":
				m := &s.fileWindows
				m.documents = map[string]*fileDocument{d.cacheKey: d}
				m.order = []string{d.cacheKey}
				m.active = d.cacheKey
				config = m.config()
			}
			driver, err := app.NewDriver(config, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(driver.Close)
			open := func() {
				t.Helper()
				b := d.ui.editorBounds
				if err := driver.ClickButton(b.X+60, b.Y+12, gfx.PointerButtonSecondary); err != nil {
					t.Fatal(err)
				}
				if len(driver.TextMenu()) != 0 {
					t.Fatal("duplicate system menu")
				}
			}
			choose := func(label, want string) {
				t.Helper()
				hit := findMenuRowInSnapshot(t, driver.Snapshot().Hits, label)
				if hit.Disabled {
					t.Fatalf("%q disabled", label)
				}
				if err := driver.Click(hit.Bounds.X+10, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				if got := d.editor.String(); got != want || d.dirty() != (want != source) {
					t.Fatalf("after %s: text %q, dirty %v", label, got, d.dirty())
				}
				if driver.Snapshot().Focused != hitDocumentInput {
					t.Fatalf("lost editor focus after %q", label)
				}
			}
			labels := s.messages.CodeEditor
			open()
			if !findMenuRowInSnapshot(t, driver.Snapshot().Hits, labels.Undo).Disabled {
				t.Fatal("opening a file created undo history")
			}
			choose(labels.ToggleComment, "# alpha\n# beta\nlast")
			open()
			choose(labels.Undo, source)
			open()
			choose(labels.Redo, "# alpha\n# beta\nlast")
			open()
			choose(labels.ToggleComment, source)
			open()
			choose(labels.Indent, "    alpha\n    beta\nlast")
			open()
			choose(labels.Outdent, source)
			driver.SetClipboard("a\r\nb\r")
			open()
			choose(s.messages.MenuPaste, "a\nb\nlast")
			open()
			choose(labels.Undo, source)
		})
	}
}
