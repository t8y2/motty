package workbench

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/richtext"
	termpkg "motty/internal/term"

	"github.com/vivaui/viva/gfx"
)

var testRichMetrics = richMetrics{cellW: 8, cellH: 16, pxScale: 1}
var testRichInk = [4]uint8{255, 255, 255, 255}

// waitRichGraphics drives the window-thread part of the renderer until every
// pending block has a result or fails.
func waitRichGraphics(t *testing.T, term *terminal) {
	t.Helper()
	for attempt := 0; attempt < 400; attempt++ {
		term.prepareRichGraphics(testRichMetrics, testRichInk, true)
		pending := false
		all := append(append([]uint64{}, term.rich.order2...), term.rich.inlineOrder...)
		for _, id := range all {
			if graphics := term.rich.graphics[id]; graphics != nil &&
				(graphics.state == richGraphicPending || graphics.state == richGraphicRendering) {
				pending = true
			}
		}
		if !pending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("rich graphics did not finish rendering")
}

func TestMermaidBlockRendersToGraphicRows(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("```mermaid\r\ngraph TD\r\n A-->B\r\n```\r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.order2) != 1 {
		t.Fatalf("graphics = %v, want one block", term.rich.order2)
	}
	graphic := term.rich.graphics[term.rich.order2[0]]
	if graphic == nil || graphic.state != richGraphicReady {
		t.Fatalf("graphic state = %+v", graphic)
	}
	if graphic.bitmap.Width <= 0 || graphic.bitmap.Height <= 0 {
		t.Fatalf("empty bitmap %dx%d", graphic.bitmap.Width, graphic.bitmap.Height)
	}
	if graphic.bitmap.Pix[3] != 0 {
		t.Fatalf("bitmap corner alpha = %d, want transparent", graphic.bitmap.Pix[3])
	}
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	shown := 0
	for _, row := range layout.lines {
		if row.graphic != 0 {
			shown++
			if row.graphicRow < 0 || row.graphicRow >= row.graphicRows {
				t.Fatalf("bad graphic row %d of %d", row.graphicRow, row.graphicRows)
			}
		}
	}
	if shown == 0 {
		t.Fatalf("layout has no graphic rows: %d lines", len(layout.lines))
	}
	// The source text stays searchable in the emulator.
	if matches, _ := term.screen.Search(nil, "graph TD", 4); len(matches) != 1 {
		t.Fatalf("source lost from emulator: matches = %v", matches)
	}
}

func TestMathBlockRendersToGraphicRows(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("$$\\frac{a+b}{2}$$\r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.order2) != 1 {
		t.Fatalf("graphics = %v, want one block", term.rich.order2)
	}
	graphic := term.rich.graphics[term.rich.order2[0]]
	if graphic == nil || graphic.state != richGraphicReady {
		t.Fatalf("graphic = %+v", graphic)
	}
	if graphic.bitmap.Pix[3] != 0 {
		t.Fatalf("corner alpha = %d, want transparent", graphic.bitmap.Pix[3])
	}
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	shown := 0
	for _, row := range layout.lines {
		if row.graphic != 0 {
			shown++
		}
	}
	if shown == 0 {
		t.Fatal("formula block did not expand into graphic rows")
	}
}

func TestRichGraphicPaintsAndFallsBackOnFailure(t *testing.T) {
	state, session, geometry := selectionState()
	state.termPal = darkPalette
	session.term = newTerminal(20, 5)
	state.installTerminalHandlers(session)
	session.term.setRichOutput(true)
	term := session.term
	term.write([]byte("```mermaid\r\ngraph TD\r\n A-->B\r\n```\r\n"))
	ink := rgb8(darkPalette.termFG)
	realInk := [4]uint8{ink[0], ink[1], ink[2], 255}
	for attempt := 0; attempt < 400; attempt++ {
		term.prepareRichGraphics(richMetrics{cellW: 8, cellH: 16, pxScale: 2}, realInk, true)
		if term.rich.ready > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if term.rich.ready == 0 {
		t.Fatal("mermaid block did not become ready")
	}
	var canvas gfx.Canvas
	canvas.BeginFrame()
	state.paintGrid(&canvas, session, geometry)
	canvas.EndFrame()
	if len(canvas.Images()) == 0 {
		_, rows := term.presentedSize()
		layout := term.liveCommandLayout(rows)
		shown := 0
		for _, row := range layout.lines {
			if row.graphic != 0 {
				shown++
			}
		}
		t.Fatalf("paint drew no image: active=%v shown=%d lines=%d ready=%d metrics=%+v ink=%v dark=%v", term.richLayoutActive(), shown, len(layout.lines), term.rich.ready, term.rich.metrics, term.rich.ink, term.rich.dark)
	}

	// A malformed diagram keeps its source text and reserves no rows.
	other, otherSession, _ := markdownTestSession(t)
	_ = other
	otherSession.term.write([]byte("```mermaid\r\nunknownDiagram\r\n x\r\n```\r\n"))
	waitRichGraphics(t, otherSession.term)
	for _, id := range otherSession.term.rich.order2 {
		graphic := otherSession.term.rich.graphics[id]
		if graphic != nil && graphic.state == richGraphicReady {
			t.Fatalf("failed mermaid source rendered: %+v", graphic)
		}
	}
}

func TestInlineMathRendersOverSourceCells(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("Euler: $e^{i\\pi}+1=0$ end\r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.inlineOrder) != 1 {
		t.Fatalf("inline graphics = %v, want one", term.rich.inlineOrder)
	}
	graphic := term.rich.graphics[term.rich.inlineOrder[0]]
	if graphic == nil || graphic.state != richGraphicReady {
		t.Fatalf("inline graphic = %+v", graphic)
	}
	if graphic.bitmap.Pix[3] != 0 {
		t.Fatalf("inline bitmap corner alpha = %d, want transparent", graphic.bitmap.Pix[3])
	}
	row, line := rowForText(t, session, "Euler:")
	deco := term.richRowDeco(row, line, 40)
	if deco == nil {
		t.Fatal("inline math row has no decoration")
	}
	hidden := 0
	for _, cell := range deco.cells {
		if cell.hidden {
			hidden++
		}
	}
	if hidden == 0 {
		t.Fatal("inline math source cells are not hidden")
	}
	if len(deco.inline) != 1 || deco.inline[0].col != 7 {
		t.Fatalf("inline draws = %+v, want one at column 7", deco.inline)
	}
	if got := termRowText(line); got != "Euler: $e^{i\\pi}+1=0$ end" {
		t.Fatalf("source text changed: %q", got)
	}
}

func TestStandaloneMermaidRendersWithoutFence(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("graph TD\r\n  A-->B\r\n  B-->C\r\nrarnu@MacBook ~ % \r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.order2) != 1 {
		t.Fatalf("graphics = %v, want one", term.rich.order2)
	}
	graphic := term.rich.graphics[term.rich.order2[0]]
	if graphic == nil || graphic.state != richGraphicReady {
		t.Fatalf("graphic = %+v", graphic)
	}
	if graphic.source != "graph TD\n  A-->B\n  B-->C" {
		t.Fatalf("source = %q", graphic.source)
	}
	if graphic.scale != testRichMetrics.pxScale {
		t.Fatalf("render scale = %v, want device scale %v", graphic.scale, testRichMetrics.pxScale)
	}
	// The prompt line that ended the diagram is not part of the replaced rows.
	if got := graphic.endLine - graphic.startLine; got != 2 {
		t.Fatalf("block spans %d rows, want 2", got+1)
	}
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	shown := 0
	for _, row := range layout.lines {
		if row.graphic != 0 {
			shown++
		}
	}
	if shown == 0 {
		t.Fatal("standalone diagram did not expand into graphic rows")
	}
	if matches, _ := term.screen.Search(nil, "B-->C", 4); len(matches) != 1 {
		t.Fatalf("source lost from emulator: %v", matches)
	}
}

func TestStandaloneMermaidSingleLineRenders(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("graph TD; A-->B; B-->C\r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.order2) != 1 {
		t.Fatalf("graphics = %v, want one", term.rich.order2)
	}
	graphic := term.rich.graphics[term.rich.order2[0]]
	if graphic == nil || graphic.state != richGraphicReady {
		t.Fatalf("graphic = %+v", graphic)
	}
}

func TestRichGraphicsScrollAndCursorStayLive(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("graph TD\r\n  A-->B\r\n  B-->C\r\n  C-->D\r\n  D-->E\r\n\r\n"))
	waitRichGraphics(t, term)
	if !term.richLayoutActive() {
		t.Fatal("rich layout not active with a ready graphic")
	}
	_, rows := term.presentedSize()
	if term.presentedScrollback() <= 0 {
		t.Fatalf("rendered diagram did not push output into scrollback (total=%d rows=%d)", term.commandLayout(rows).total, rows)
	}
	// The shell then draws its prompt below the picture: the cursor must map
	// into the projected viewport.
	term.write([]byte("prompt$ "))
	if cursor := term.presentedCursor(); !cursor.Visible || cursor.Y < 0 || cursor.Y >= rows {
		layout := term.commandLayout(rows)
		t.Fatalf("cursor after prompt = %+v (rows=%d rawTotal=%d rawCursor=%+v viewLine=%d total=%d top=%d events=%+v)", cursor, rows, term.screen.RetainedLines(), term.screen.Cursor(), term.screen.ViewLine(term.screen.Cursor().Y), layout.total, layout.top, layout.events)
	}
	// Scrolling back through the projection must actually move the view.
	if !term.scrollLines(4) {
		t.Fatal("scrollLines did not move a rich-graphic projection")
	}
	if term.presentedViewOffset() == 0 {
		t.Fatal("view offset stayed at the bottom after scrolling back")
	}
	// Typing (and Enter) returns to the live bottom and reveals the cursor.
	if !term.scrollToBottom() && term.presentedViewOffset() != 0 {
		t.Fatal("scrollToBottom did not move the rich projection")
	}
	if offset := term.presentedViewOffset(); offset != 0 {
		t.Fatalf("view offset = %d after scrollToBottom, want 0", offset)
	}
	// More output than fits keeps the cursor on the last visible row.
	term.write([]byte("\r\none\r\ntwo\r\nthree\r\nfour\r\nfive\r\nsix\r\nseven\r\neight\r\nnine\r\nten\r\neleven\r\n"))
	cursor := term.presentedCursor()
	if !cursor.Visible || cursor.Y != rows-1 {
		t.Fatalf("cursor after long output = %+v, want visible on row %d", cursor, rows-1)
	}
}

func TestMarkdownImageRendersFromLocalFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pic.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 80; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 30, B: 60, A: 255})
		}
	}
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
	file.Close()

	_, session, _ := markdownTestSession(t)
	term := session.term
	term.reportedDirectory = termpkg.Cwd{Path: dir}
	term.write([]byte("![演示](pic.png \"标题\")\r\n"))
	waitRichGraphics(t, term)
	if len(term.rich.order2) != 1 {
		t.Fatalf("graphics = %v, want one image", term.rich.order2)
	}
	graphic := term.rich.graphics[term.rich.order2[0]]
	if graphic == nil || graphic.kind != richtext.BlockImage || graphic.state != richGraphicReady {
		t.Fatalf("graphic = %+v", graphic)
	}
	if graphic.source != "pic.png" || graphic.bitmap.Width != 80 || graphic.bitmap.Height != 40 {
		t.Fatalf("image source=%q bitmap=%dx%d", graphic.source, graphic.bitmap.Width, graphic.bitmap.Height)
	}
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	shown := 0
	for _, row := range layout.lines {
		if row.graphic != 0 {
			shown++
		}
	}
	if shown == 0 {
		t.Fatal("image block did not replace its source row")
	}
	if matches, _ := term.screen.Search(nil, "![演示]", 4); len(matches) != 1 {
		t.Fatalf("source lost from emulator: %v", matches)
	}
}

func TestMarkdownImageMissingAndRemoteFallBackToSource(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("![missing](no-such-image.png)\r\n![remote](https://example.com/a.png)\r\n"))
	waitRichGraphics(t, term)
	for _, id := range term.rich.order2 {
		graphic := term.rich.graphics[id]
		if graphic != nil && graphic.state == richGraphicReady {
			t.Fatalf("unsupported image rendered: %+v", graphic)
		}
	}
	if _, ok := term.resolveRichImage("https://example.com/a.png"); ok == nil {
		t.Fatal("http image path was accepted")
	}
	if _, line := rowForText(t, session, "![remote]"); line.ID == 0 {
		t.Fatal("source row lost")
	}
}

func TestMarkdownTableRendersWithBorders(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("| 名称 | 值 |\r\n| --- | --- |\r\n| a | 1 |\r\n"))
	rowForText(t, session, "名称")
	top := termRowText(term.presentedRow(0))
	if !strings.HasPrefix(top, "┌") || !strings.Contains(top, "┬") {
		t.Fatalf("table top border = %q", top)
	}
	header := termRowText(term.presentedRow(1))
	if !strings.Contains(header, "名称") || !strings.HasPrefix(header, "│") {
		t.Fatalf("table header row = %q", header)
	}
	rule := termRowText(term.presentedRow(2))
	if !strings.HasPrefix(rule, "├") || !strings.Contains(rule, "┼") {
		t.Fatalf("table header rule = %q", rule)
	}
	bottom := termRowText(term.presentedRow(4))
	if !strings.HasPrefix(bottom, "└") || !strings.Contains(bottom, "┴") {
		t.Fatalf("table bottom border = %q", bottom)
	}
	// The emulator still holds the original Markdown rows for copy/search.
	if matches, _ := term.screen.Search(nil, "---", 4); len(matches) == 0 {
		t.Fatal("source table row lost from emulator")
	}
}

func TestRichGraphicsScrollsIncrementallyInsidePicture(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.write([]byte("graph TD\r\n  A-->B\r\n  B-->C\r\n  C-->D\r\n  D-->E\r\n\r\n"))
	waitRichGraphics(t, term)
	if !term.richLayoutActive() {
		t.Fatal("rich layout not active")
	}
	if term.presentedViewOffset() != 0 {
		t.Fatalf("initial offset = %d, want 0", term.presentedViewOffset())
	}
	if !term.scrollLines(5) {
		t.Fatal("scrolling up inside the picture did nothing")
	}
	if offset := term.presentedViewOffset(); offset != 5 {
		t.Fatalf("offset after scrolling up 5 = %d, want 5", offset)
	}
	for step := 0; step < 5; step++ {
		if !term.scrollLines(-1) {
			t.Fatalf("scrolling down step %d did nothing", step)
		}
		want := 4 - step
		if offset := term.presentedViewOffset(); offset != want {
			t.Fatalf("offset after scrolling down step %d = %d, want %d", step, offset, want)
		}
	}
	if term.presentedViewOffset() != 0 || !term.commandView.follow {
		t.Fatalf("view did not return to following: offset=%d follow=%v", term.presentedViewOffset(), term.commandView.follow)
	}
}

func TestSyntheticRowsHaveDistinctCacheIdentities(t *testing.T) {
	state, session, _ := selectionState()
	state.termPal = darkPalette
	session.term = newTerminal(40, 30)
	state.installTerminalHandlers(session)
	term := session.term
	term.setRichOutput(true)
	term.write([]byte("| Name | Value |\r\n| --- | --- |\r\n| a | 1 |\r\n\r\n```mermaid\r\ngraph TD\r\n A-->B\r\n```\r\n"))
	waitRichGraphics(t, term)
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	seen := make(map[uint64]int)
	synthetic := 0
	for index, item := range layout.lines {
		if item.graphic == 0 && item.textBlock == 0 {
			continue
		}
		synthetic++
		id := term.presentedRow(index).ID
		if id == 0 {
			t.Fatalf("synthetic row %d (%+v) has zero cache identity", index, item)
		}
		if previous, ok := seen[id]; ok {
			t.Fatalf("synthetic rows %d and %d share cache identity %d", previous, index, id)
		}
		seen[id] = index
	}
	if synthetic == 0 {
		t.Fatal("no synthetic rows were laid out")
	}
}

func TestInlineFormulaAcrossSoftWrapDrawsOnce(t *testing.T) {
	state, session, _ := selectionState()
	state.termPal = darkPalette
	session.term = newTerminal(20, 6)
	state.installTerminalHandlers(session)
	term := session.term
	term.setRichOutput(true)
	term.write([]byte(strings.Repeat("a", 18) + " $x+y$ tail\r\n"))
	waitRichGraphics(t, term)
	if !term.screen.RowIsWrapped(0) {
		t.Fatalf("test line did not wrap: row0=%q row1=%q", termRowText(term.presentedRow(0)), termRowText(term.presentedRow(1)))
	}
	draws := 0
	for row := 0; row < 2; row++ {
		line := term.presentedRow(row)
		deco := term.richRowDeco(row, line, 20)
		if deco == nil {
			continue
		}
		draws += len(deco.inline)
	}
	if draws != 1 {
		t.Fatalf("wrapped inline formula drew %d copies, want 1", draws)
	}
}

func TestMarkdownImageRequiresLocalSessionAndWindowsFileURL(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	term := session.term
	term.remoteSession = true
	if path, err := term.resolveRichImage("/etc/hosts"); err == nil {
		t.Fatalf("remote session resolved local absolute path %q", path)
	}
	if path, err := term.resolveRichImage("~/pic.png"); err == nil {
		t.Fatalf("remote session resolved home path %q", path)
	}
	if path, err := term.resolveRichImage("file:///Users/pic.png"); err == nil {
		t.Fatalf("remote session resolved file URL %q", path)
	}
	term.remoteSession = false
	path, err := term.resolveRichImage("file:///C:/Users/pic.png")
	if err != nil {
		t.Fatalf("Windows file URL rejected: %v", err)
	}
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") || !strings.Contains(path, "C:") {
		t.Fatalf("Windows file URL path = %q", path)
	}
}

func TestRichProjectionPrunesWhenBlocksScrollOut(t *testing.T) {
	term := newTerminalWithScrollback(30, 5, 3)
	term.setRichOutput(true)
	term.write([]byte("```\r\ncode\r\n```\r\n"))
	if !term.richLayoutActive() {
		t.Fatal("fence collapse did not activate projection")
	}
	for index := 0; index < 12; index++ {
		term.write([]byte("line\r\n"))
	}
	if term.richLayoutActive() {
		t.Fatalf("projection stayed active after blocks scrolled out: collapses=%d tables=%d ready=%d", len(term.rich.collapses), len(term.rich.tables), term.rich.ready)
	}
	if len(term.rich.collapses) != 0 {
		t.Fatalf("stale collapses kept: %d", len(term.rich.collapses))
	}
}

func TestPartiallyEvictedTableDropsProjection(t *testing.T) {
	term := newTerminalWithScrollback(30, 8, 2)
	term.setRichOutput(true)
	term.write([]byte("| Name | Value |\r\n| --- | --- |\r\n"))
	for index := 0; index < 15; index++ {
		term.write([]byte("| r" + richTwoDigits(index) + " | v |\r\n"))
	}
	term.write([]byte("\r\n"))
	_, rows := term.presentedSize()
	layout := term.liveCommandLayout(rows)
	for _, line := range layout.lines {
		if line.textBlock != 0 {
			t.Fatalf("partially evicted table still projected at retained %d", line.retained)
		}
	}
	if len(term.rich.tables) != 0 {
		t.Fatalf("partially evicted table kept after close: %d", len(term.rich.tables))
	}
}
