package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestLinkedNoteLoadsAssetsInline(t *testing.T) {
	const source = "# Before\n\n![img](../assets/截图%201.png)\n\n# After\n\n![next](./assets/detail.png)"
	png := string(redSquarePNG(t))
	s, root := folderFixture(t, map[string]string{
		"guide/readme.md":         source,
		"guide/assets/detail.png": png,
		"assets/截图 1.png":         png,
		"other/same.md":           source,
	})
	note, _ := noteByTitle(s, "readme")
	s.selectNote(note.ID)
	s.notes.view.mode = notePreview
	if _, ok := hitByID(paintNotesPage(s, 800), hitNoteLoadImages); !ok {
		t.Fatal("no Load images action for relative Markdown images")
	}
	preview := func() []gfx.Image {
		var canvas gfx.Canvas
		s.paintNotePreviewContent(&canvas, gfx.Rect{Width: 600, Height: 600}, &s.notes)
		return canvas.Images()
	}
	if len(preview()) != 0 {
		t.Fatal("loaded images before the user requested them")
	}
	s.Click(hitNoteLoadImages)
	settle(t, s, "both local images", func() bool { return len(preview()) == 2 || s.notes.error != "" })
	if s.notes.error != "" {
		t.Fatal(s.notes.error)
	}
	images := preview()
	if len(images) != 2 || images[0].Bounds.Width != 8 || images[0].Bounds.Y >= images[1].Bounds.Y || images[1].Bounds.Y >= s.notes.previewLayout.height {
		t.Fatalf("images should appear inline in Markdown order: %+v", images)
	}
	// Reload both images before another frame is painted. The count and
	// Markdown stay the same, but the new bitmap changes the layout.
	writePNG(t, filepath.Join(root, "assets", "截图 1.png"), 24, 32)
	s.Click(hitNoteLoadImages)
	settle(t, s, "the replacement image", func() bool { return len(s.notes.assets) == 2 })
	if images = preview(); len(images) != 2 || images[0].Bounds.Width != 24 {
		t.Fatal("reloading the same destinations kept the old layout")
	}
	other, _ := noteByTitle(s, "same")
	s.selectNote(other.ID)
	if len(preview()) != 0 {
		t.Fatal("another note with identical Markdown kept the previous note's assets")
	}
}

func TestNoteAssetsRequireLinkedDirectory(t *testing.T) {
	s := newTestState(t, freshOptions(t))
	s.Click(hitNotes)
	s.Click(hitNoteAdd)
	s.notes.body.Insert("![img](assets/chart.png)")
	if _, ok := hitByID(paintNotesPage(s, 800), hitNoteLoadImages); ok {
		t.Fatal("a library note offered to load a relative path")
	}
	s, _, path := linkedFixture(t, "![img](assets/chart.png)")
	outside := filepath.Join(t.TempDir(), "chart.png")
	if err := os.WriteFile(outside, redSquarePNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(path), "assets")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "chart.png")); err != nil {
		t.Skip(err)
	}
	s.Click(hitNoteLoadImages)
	settle(t, s, "asset outside the linked directory to be rejected", func() bool { return s.notes.error != "" })
}

func TestNoteImageReferencesFollowMarkdownAndStayInsideLink(t *testing.T) {
	s, _, _ := linkedFixture(t, "`![inline](code.png)`\n\n```\n![fenced](code.png)\n```\n\n"+
		"![ok](assets/chart.png) ![duplicate](assets/chart.png) ![remote](https://example.org/test.png)\n"+
		"![escape](%2e%2e/other.png) ![absolute](/picture.png) ![file](file:///image.png) ![share](//host/path)")
	refs := s.notes.noteImageRefs()
	if len(refs) != 2 || refs[0].name != filepath.Join("assets", "chart.png") || refs[1].destination != "https://example.org/test.png" || refs[1].root != "" {
		t.Fatalf("unexpected image references: %+v", refs)
	}
}
