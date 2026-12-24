package workbench

import (
	"image"
	"sync/atomic"
	"testing"
	"time"
)

func TestFenceLanguageIsTheInfoStringsFirstWord(t *testing.T) {
	for info, want := range map[string]string{"mermaid": "mermaid", " Mermaid {.x}": "Mermaid", "go title=x": "go", "": ""} {
		if got := fenceLanguage(info); got != want {
			t.Errorf("fenceLanguage(%q) = %q, want %q", info, got, want)
		}
	}
}

func TestMermaidDiagramsRenderAMermaidBlockOnce(t *testing.T) {
	state := newTestState(t, Options{})
	done := 0
	var diagrams mermaidDiagrams
	hook := diagrams.prepare(state, "", 2, func() { done++ })
	if _, _, ok := hook("go", "x := 1"); ok {
		t.Fatal("a go block was drawn as a picture")
	}
	if _, _, ok := hook("mermaid", "   \n"); ok {
		t.Fatal("an empty mermaid block was drawn as a picture")
	}
	code := "flowchart LR\n  A[开始] --> B[结束]\n"
	if _, _, ok := hook("mermaid", code); ok {
		t.Fatal("the first ask returned a picture before it was rendered")
	}
	deadline := time.Now().Add(20 * time.Second)
	for done == 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	if done != 1 {
		t.Fatalf("done ran %d times", done)
	}
	bitmap, scale, ok := hook("Mermaid {.x}", code)
	if !ok || scale != 2 || bitmap.Width == 0 || bitmap.ID == 0 {
		t.Fatalf("after rendering: ok %v scale %v bitmap %dx%d id %d", ok, scale, bitmap.Width, bitmap.Height, bitmap.ID)
	}
	if len(diagrams.diagrams) != 1 {
		t.Fatalf("%d diagrams cached, want the one block", len(diagrams.diagrams))
	}
	version := diagrams.version
	diagrams.prepare(state, "", 1, func() { done++ })
	if diagrams.version == version {
		t.Fatal("a new display scale did not change the version")
	}
	if _, _, ok := hook("mermaid", code); ok {
		t.Fatal("a picture drawn for scale 2 was given for scale 1")
	}
	if _, _, ok := hook("mermaid", "flowchart LR\n  A -->\n"); ok {
		t.Fatal("a broken block returned a picture")
	}
}

func TestMermaidDiagramsDrawAnEditedBlockOnceItIsQuiet(t *testing.T) {
	state := newTestState(t, Options{})
	done := 0
	var diagrams mermaidDiagrams
	wait := func(want int) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for done < want && time.Now().Before(deadline) {
			state.Wake()
			time.Sleep(10 * time.Millisecond)
		}
		if done != want {
			t.Fatalf("done ran %d times, want %d", done, want)
		}
	}
	ask := func(code string) (uint64, bool) {
		hook := diagrams.prepare(state, "", 1, func() { done++ })
		bitmap, _, ok := hook("mermaid", code)
		return bitmap.ID, ok
	}
	first := "flowchart LR\n  A --> B\n"
	ask(first)
	wait(1)
	shown, ok := ask(first)
	if !ok {
		t.Fatal("the rendered block has no picture")
	}
	// Typing: each keystroke is a new source. The block keeps its picture and
	// nothing is drawn while the keystrokes come.
	for _, code := range []string{"flowchart LR\n  A --> B\n  B", "flowchart LR\n  A --> B\n  B -", "flowchart LR\n  A --> B\n  B --> C\n"} {
		id, ok := ask(code)
		if !ok || id != shown {
			t.Fatalf("while typing %q the block showed picture %d (ok %v), want the last one, %d", code, id, ok, shown)
		}
	}
	if len(diagrams.diagrams) != 1 {
		t.Fatalf("%d diagrams started while typing, want none beyond the first", len(diagrams.diagrams))
	}
	start := time.Now()
	wait(2)
	if waited := time.Since(start); waited < mermaidQuiet/2 {
		t.Fatalf("the edit was drawn after %v, before the source was quiet", waited)
	}
	id, ok := ask("flowchart LR\n  A --> B\n  B --> C\n")
	if !ok || id == shown {
		t.Fatalf("after the quiet wait the block shows %d (ok %v), want a new picture", id, ok)
	}
	// The replaced picture is dropped as the next layout starts.
	ask("flowchart LR\n  A --> B\n  B --> C\n")
	if len(diagrams.diagrams) != 1 {
		t.Fatalf("%d diagrams cached: only the last keystroke's source should have been drawn, and the picture it replaced dropped", len(diagrams.diagrams))
	}
	// A new block above takes the first slot: it is not an edit of the
	// diagram there, so it shows as code, not that diagram.
	diagrams.prepare(state, "", 1, func() { done++ })
	if bitmap, _, ok := diagrams.hook("mermaid", "g"); ok {
		t.Fatalf("a new block showed picture %d of the block it moved down", bitmap.ID)
	}
	diagrams.prepare(state, "", 1, func() { done++ })
	if bitmap, _, ok := diagrams.hook("mermaid", "gr"); ok {
		t.Fatalf("the new block's next keystroke showed picture %d of the block it moved down", bitmap.ID)
	}
}

func TestMermaidEdited(t *testing.T) {
	if !mermaidEdited("flowchart LR\n  A --> B\n", "flowchart LR\n  A --> B\n  B") || mermaidEdited("flowchart LR\n  A --> B\n", "g") ||
		mermaidEdited("flowchart LR\n  A --> B\n", "sequenceDiagram\n  Alice->>Bob: hi\n") ||
		mermaidEdited("flowchart TD\n  A-->B\n  B-->C\n", "flowchart TD\n") {
		t.Fatal("edit detection")
	}
}

func TestMermaidOwnText(t *testing.T) {
	if mermaidOwnText(`<text x="1">Initialize configuration – Größe</text>`) || !mermaidOwnText(`<text x="1">初始化</text>`) ||
		!mermaidOwnText(`<text x="1">✓ passed</text>`) || !mermaidOwnText(`<text x="1">สวัสดี</text>`) {
		t.Fatal("label font choice")
	}
}

func TestMermaidDiagramsAskForARepaintWhenADiagramIsDrawn(t *testing.T) {
	var invalidated atomic.Int32
	state := newTestState(t, Options{Invalidate: func() { invalidated.Add(1) }})
	done := 0
	var diagrams mermaidDiagrams
	hook := diagrams.prepare(state, "", 1, func() { done++ })
	hook("mermaid", "flowchart LR\n  A --> B\n")
	deadline := time.Now().Add(20 * time.Second)
	for invalidated.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if invalidated.Load() == 0 {
		t.Fatal("a drawn diagram did not ask the window to repaint, so nothing would show it")
	}
	state.Wake()
	if done != 1 {
		t.Fatalf("done ran %d times after the repaint", done)
	}
}

func TestMermaidDiagramsShowNoPictureOfAnotherDocument(t *testing.T) {
	state := newTestState(t, Options{})
	done := 0
	var diagrams mermaidDiagrams
	ask := func(doc, code string) bool {
		_, _, ok := diagrams.prepare(state, doc, 1, func() { done++ })("mermaid", code)
		return ok
	}
	ask("a", "flowchart LR\n  A --> B\n")
	deadline := time.Now().Add(20 * time.Second)
	for done == 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	if !ask("a", "flowchart LR\n  A --> B\n") {
		t.Fatal("note a's diagram was not drawn")
	}
	if ask("b", "sequenceDiagram\n  A->>B: hi\n") {
		t.Fatal("note b's first block showed note a's picture")
	}
}

func TestTurnOntoTurnsALabelAboutItsPivot(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 20, 20))
	src := image.NewRGBA(image.Rect(10, 10, 13, 11))
	for x := 10; x < 13; x++ {
		src.Pix[src.PixOffset(x, 10)+3] = 255
	}
	// A quarter turn back about (10, 10), as rotate(-90 10 10): the row going
	// right becomes a column going up.
	turnOnto(dst, src, 3, 10, 10)
	for y := 7; y < 10; y++ {
		if dst.Pix[dst.PixOffset(10, y)+3] != 255 {
			t.Errorf("(10,%d) was not drawn", y)
		}
	}
	if dst.Pix[dst.PixOffset(11, 10)+3] != 0 {
		t.Error("the label was drawn level as well")
	}
}

func TestRenderMermaidBitmap(t *testing.T) {
	bitmap, err := renderMermaidBitmap("flowchart LR\n  E[eino<br/>稳定] --> P[大型产品底座]\n", true, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bitmap.Width < 100 || bitmap.Height < 20 || bitmap.Stride < bitmap.Width*4 || len(bitmap.Pix) < bitmap.Stride*bitmap.Height || bitmap.ID == 0 {
		t.Fatalf("bitmap %dx%d stride %d id %d", bitmap.Width, bitmap.Height, bitmap.Stride, bitmap.ID)
	}
	opaque := 0
	for i := 3; i < len(bitmap.Pix); i += 4 {
		if bitmap.Pix[i] != 0 {
			opaque++
		}
	}
	if opaque == 0 || opaque == len(bitmap.Pix)/4 {
		t.Fatalf("%d of %d pixels drawn: want a transparent background with shapes on it", opaque, len(bitmap.Pix)/4)
	}
	sharp, err := renderMermaidBitmap("flowchart LR\n  E[eino<br/>稳定] --> P[大型产品底座]\n", true, 2)
	if err != nil {
		t.Fatal(err)
	}
	if dw, dh := sharp.Width-2*bitmap.Width, sharp.Height-2*bitmap.Height; dw < -2 || dw > 2 || dh < -2 || dh > 2 {
		t.Fatalf("at scale 2 the bitmap is %dx%d, want about twice %dx%d", sharp.Width, sharp.Height, bitmap.Width, bitmap.Height)
	}
	if _, err := renderMermaidBitmap("not a diagram at all", false, 1); err == nil {
		t.Fatal("garbage rendered without an error")
	}
}
