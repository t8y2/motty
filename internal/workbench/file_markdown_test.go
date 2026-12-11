//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"
)

func openMarkdownDocumentWindow(t *testing.T, d *fileDocument, width, height int) codeWindow {
	t.Helper()
	config := d.config()
	config.Width, config.Height = width, height
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return codeWindow{Session: view, width: width, height: height}
}

func TestFileMarkdownNamesAndModes(t *testing.T) {
	for name, want := range map[string]bool{
		"README.md": true, "notes.MARKDOWN": true, "notes.txt": false, "md": false,
	} {
		if got := isMarkdownName(name); got != want {
			t.Errorf("isMarkdownName(%q) = %t, want %t", name, got, want)
		}
	}
	d := newCodeDocument(t, "README.md", "# Title\n")
	if d.markdown.mode != fileMarkdownPreview || !d.hasMarkdownView() {
		t.Fatal("a Markdown document did not default to preview")
	}
	if got := documentLanguage(d.name); got != "markdown" {
		t.Fatalf("Markdown source language = %q", got)
	}
	if runs := d.highlight(documentLanguage(d.name), "# Title", nil); len(runs) == 0 {
		t.Fatal("Markdown source has no syntax highlighting")
	}
	d.markdown.mode = fileMarkdownSplit
	if got := d.effectiveMarkdownMode(639); got != fileMarkdownSource {
		t.Fatalf("narrow split mode = %v, want source", got)
	}
	if got := d.effectiveMarkdownMode(640); got != fileMarkdownSplit {
		t.Fatalf("wide split mode = %v, want split", got)
	}
	text := newCodeDocument(t, "notes.txt", "# Source only\n")
	if text.hasMarkdownView() || text.effectiveMarkdownMode(1000) != fileMarkdownPreview {
		t.Fatal("a non-Markdown file entered the Markdown view")
	}
}

func TestFileMarkdownRendersByDefaultAndSwitchesModes(t *testing.T) {
	source := "# Restart nginx\n\nCheck the **config** with `nginx -t`, then read the [docs](https://nginx.org/en/docs/).\n\n- first\n- second\n"
	d := newCodeDocument(t, "README.md", source)
	view := openMarkdownDocumentWindow(t, d, 1000, 700)

	if !documentHasHit(view, hitDocumentMarkdownModes.At(0)) ||
		!documentHasHit(view, hitDocumentMarkdownModes.At(1)) ||
		!documentHasHit(view, hitDocumentMarkdownModes.At(2)) {
		t.Fatal("the Markdown view-mode choices were not declared")
	}
	if documentHasHit(view, hitDocumentInput) {
		t.Fatal("the source editor was painted over the default Markdown preview")
	}
	rendered := d.markdown.view.PlainText()
	for _, want := range []string{"Restart nginx", "nginx -t", "docs", "first", "second"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered text %q does not contain %q", rendered, want)
		}
	}
	if d.markdown.view.TextLen() == 0 || d.markdown.view.Height() == 0 {
		t.Fatal("the Markdown preview was not laid out")
	}
	if d.markdown.target.IsZero() {
		t.Fatal("the preview control has no focus identity")
	}

	sourceButton := documentHitBounds(t, view, hitDocumentMarkdownModes.At(0))
	if err := view.Click(sourceButton.X+sourceButton.Width/2, sourceButton.Y+sourceButton.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if d.markdown.mode != fileMarkdownSource || !documentHasHit(view, hitDocumentInput) {
		t.Fatal("Source did not show the editable raw Markdown")
	}
	if got := d.editor.String(); got != source {
		t.Fatalf("source mode changed the file text: %q", got)
	}

	d.markdown.mode = fileMarkdownSplit
	view.refresh(t)
	if !documentHasHit(view, hitDocumentInput) || d.ui.markdownBox.Rect().Width <= 0 {
		t.Fatal("the wide split view did not show source and preview together")
	}
	if err := view.Resize(620, 700); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if d.markdown.mode != fileMarkdownSplit || !documentHasHit(view, hitDocumentInput) {
		t.Fatal("a narrow split did not fall back to source while retaining the mode")
	}
	if d.ui.markdownBox.Valid() {
		t.Fatal("a narrow split still declared the preview")
	}
}

func TestFileMarkdownPreviewSelectionCopyLinksAndScroll(t *testing.T) {
	var opened []string
	source := "# Alpha\n\nA [link](https://example.com) and more text.\n\n" + strings.Repeat("A long paragraph.\n\n", 80)
	d := newCodeDocument(t, "notes.md", source)
	d.owner.options.OpenURL = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	var copied string
	d.owner.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	view := openMarkdownDocumentWindow(t, d, 900, 620)
	if d.markdown.scrollGeometry.MaxOffsetY <= 0 {
		t.Fatal("a long preview has no scrollable range")
	}
	geometry := d.markdown.scrollGeometry
	thumb := geometry.VerticalThumb
	barX := geometry.VerticalTrack.X + geometry.VerticalTrack.Width/2
	if result := d.pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitDocumentMarkdownScroll,
		X: barX, Y: thumb.Y + thumb.Height/2,
	}); !result.Handled {
		t.Fatal("the Markdown scrollbar did not take a press")
	}
	if result := d.pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hitDocumentMarkdownScroll,
		X: barX, Y: thumb.Y + thumb.Height/2 + 80, Captured: true,
	}); !result.Handled || d.markdown.view.Offset <= 0 {
		t.Fatalf("dragging the Markdown scrollbar left offset %v, result %+v", d.markdown.view.Offset, result)
	}
	d.pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hitDocumentMarkdownScroll,
		X: barX, Y: thumb.Y + thumb.Height/2 + 80,
	})
	d.markdown.view.Offset = 0
	d.markdown.scrollGeometry = base.ScrollAreaGeometry{}
	view.refresh(t)
	for _, hit := range view.Snapshot().Hits {
		if hit.Label != "link" {
			continue
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		break
	}
	if len(opened) != 1 || opened[0] != "https://example.com" {
		t.Fatalf("opened URLs = %v, want the Markdown link", opened)
	}

	bounds := d.markdown.previewBounds
	if err := view.Scroll(gfx.ScrollEvent{
		Target: d.markdown.target,
		X:      bounds.X + bounds.Width/2,
		Y:      bounds.Y + bounds.Height/2,
		DeltaY: 240,
	}); err != nil {
		t.Fatal(err)
	}
	if d.markdown.view.Offset <= 0 {
		t.Fatal("the wheel did not scroll the Markdown preview")
	}

	plain := d.markdown.view.PlainText()
	start := strings.Index(plain, "Alpha")
	if start < 0 {
		t.Fatalf("rendered text %q has no Alpha", plain)
	}
	d.markdown.selection.Select(
		ui.TextPoint{Offset: start},
		ui.TextPoint{Offset: start + len("Alpha")},
	)
	d.markdown.view.Selection = d.markdown.selection.In(0)
	copyEvent := gfx.KeyEvent{Target: d.markdown.target, Text: "c", Modifiers: documentPrimaryModifier()}
	if result := d.shortcut(copyEvent); !result.Handled || copied != "Alpha" {
		t.Fatalf("copy = %q, result = %+v; want rendered Alpha", copied, result)
	}

}

func TestFileMarkdownSourceEditsReachThePreview(t *testing.T) {
	d := newCodeDocument(t, "notes.md", "# Before\n")
	view := openMarkdownDocumentWindow(t, d, 900, 620)
	if !strings.Contains(d.markdown.view.PlainText(), "Before") {
		t.Fatal("the initial preview has no title")
	}
	d.markdown.mode = fileMarkdownSource
	view.refresh(t)
	d.editor.Insert("# Added\n")
	d.markdown.mode = fileMarkdownPreview
	view.refresh(t)
	if !strings.Contains(d.markdown.view.PlainText(), "Added") {
		t.Fatalf("preview is stale after an edit: %q", d.markdown.view.PlainText())
	}
	d.resetMarkdown()
	if d.markdown.view.Offset != 0 || !d.markdown.selection.Empty() {
		t.Fatal("reloading a source did not reset preview state")
	}
}
