package term

import (
	"strings"
	"testing"
)

func TestDecorateLogicalRetainedTextAcrossWideAndCombiningWraps(t *testing.T) {
	screen := New(6, 4, 100)
	screen.Write([]byte("ab界e\u0301XYZ\r\n"))
	line, logical, ok := screen.logicalLineText(0, 1024, true)
	if !ok {
		t.Fatal("no logical line")
	}
	logical = screen.RetainedLogical(0)
	start := strings.Index(line, "界")
	color := RGB(255, 0, 0)
	if !screen.DecorateLogical(logical, line, start, start+len("界e\u0301X"), Decoration{Foreground: &color}) {
		t.Fatal("decoration failed")
	}
	if screen.Row(0).Cells[0].FG != 0 || screen.Row(0).Cells[2].FG != color || screen.Row(0).Cells[3].FG != color || screen.Row(0).Cells[4].FG != color || screen.Row(0).Cells[5].FG != color {
		t.Fatalf("wrong wide span = %+v", screen.Row(0).Cells)
	}
	if screen.Row(1).Cells[0].FG != 0 {
		t.Fatal("color extended past the byte match")
	}
	screen.Resize(4, 4)
	if text, _, ok := screen.logicalLineText(0, 1024, true); !ok || text != line {
		t.Fatalf("reflow changed decorated text %q", text)
	}
}

func TestDecorateLineHyperlinkAndRewrittenText(t *testing.T) {
	screen := New(20, 3, 100)
	screen.Write([]byte("ERROR app\r\n"))
	logical := screen.RetainedLogical(0)
	bg := RGB(200, 0, 0)
	if !screen.DecorateLogical(logical, "ERROR app", 0, 5, Decoration{WholeLine: true, Background: &bg}) {
		t.Fatal("line highlight failed")
	}
	if screen.Row(0).Cells[19].BG != bg {
		t.Fatal("line background did not cover padding")
	}
	if !screen.DecorateLogical(logical, "ERROR app", 6, 9, Decoration{Hyperlink: "https://example.org/app"}) {
		t.Fatal("hyperlink failed")
	}
	row := screen.bufferLine(0)
	if screen.hyperlinkTarget(row.hyperlinkAt(6)) != "https://example.org/app" || row.hyperlinkAt(5) != 0 {
		t.Fatal("wrong hyperlink range")
	}
	screen.Write([]byte("\x1b[1;1Hchanged\x1b[K"))
	if screen.DecorateLogical(logical, "ERROR app", 0, 5, Decoration{Foreground: &bg}) {
		t.Fatal("decorated rewritten text")
	}
}

func TestDecorateLogicalScrollbackWholeLineAndHistoryBytes(t *testing.T) {
	screen := New(20, 3, 100)
	screen.Write([]byte("ERROR app\r\nline2\r\nline3\r\nline4\r\n"))
	if screen.Scrollback() < 1 {
		t.Fatalf("expected scrollback line, got %d", screen.Scrollback())
	}
	if got := screen.bufferLine(0).cellCount(); got >= 20 {
		t.Fatalf("expected trimmed history line, len(cells) = %d", got)
	}
	logical := screen.RetainedLogical(0)
	bg := RGB(200, 0, 0)
	if !screen.DecorateLogical(logical, "ERROR app", 0, 5, Decoration{WholeLine: true, Background: &bg}) {
		t.Fatal("scrollback line highlight failed")
	}
	row := screen.bufferLine(0)
	if row.cellCount() < 20 || row.cellAt(19).BG != bg {
		t.Fatalf("scrollback whole-line background missing on padded tail: len=%d bg=%v", row.cellCount(), row.cellAt(row.cellCount()-1).BG)
	}
	if screen.histBytes != screen.historyBytes() {
		t.Fatalf("histBytes drift after WholeLine: got %d, want %d", screen.histBytes, screen.historyBytes())
	}
	if !screen.DecorateLogical(logical, "ERROR app", 6, 9, Decoration{Hyperlink: "https://example.org/app"}) {
		t.Fatal("scrollback hyperlink failed")
	}
	if screen.hyperlinkTarget(row.hyperlinkAt(6)) != "https://example.org/app" || row.hyperlinkAt(5) != 0 {
		t.Fatal("wrong scrollback hyperlink range")
	}
	if screen.histBytes != screen.historyBytes() {
		t.Fatalf("histBytes drift after Hyperlink: got %d, want %d", screen.histBytes, screen.historyBytes())
	}
}
