package workbench

import (
	"image"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// stubMermaidRenders replaces the renderer with draw, and the shared queue with
// one of width slots, for the test.
func stubMermaidRenders(t *testing.T, slots int, draw func(code string, dark bool, scale float32) (gfx.Bitmap, error)) {
	t.Helper()
	renders, render := mermaidRenders, renderMermaid
	mermaidRenders, renderMermaid = make(chan struct{}, slots), draw
	t.Cleanup(func() { mermaidRenders, renderMermaid = renders, render })
}

func TestMermaidDiagramsDropQueuedRendersOfAnOldLook(t *testing.T) {
	state := newTestState(t, Options{})
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var drawn []string
	stubMermaidRenders(t, 1, func(code string, dark bool, scale float32) (gfx.Bitmap, error) {
		mu.Lock()
		drawn = append(drawn, code)
		first := len(drawn) == 1
		mu.Unlock()
		if first {
			close(started)
			<-release
		}
		return gfx.Bitmap{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)}, nil
	})
	done := 0
	var diagrams mermaidDiagrams
	hook := diagrams.prepare(state, "a", 1, func() { done++ })
	// The first block holds the only slot; the others queue behind it.
	hook("mermaid", "old 1")
	<-started
	for _, code := range []string{"old 2", "old 3", "old 4"} {
		hook("mermaid", code)
	}
	// Switching the document drops the queued renderings of the old one.
	hook = diagrams.prepare(state, "b", 1, func() { done++ })
	hook("mermaid", "new")
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for done == 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if _, _, ok := diagrams.prepare(state, "b", 1, nil)("mermaid", "new"); !ok {
		t.Fatal("the new document's diagram was not drawn")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, code := range []string{"old 2", "old 3", "old 4"} {
		if slices.Contains(drawn, code) {
			t.Fatalf("queued rendering %q of the old document ran after it was left: drew %q", code, drawn)
		}
	}
	if len(diagrams.diagrams) != 1 {
		t.Fatalf("%d diagrams cached, want only the new document's", len(diagrams.diagrams))
	}
}

func TestMermaidDiagramsCloseStopsQueuedRenders(t *testing.T) {
	state := newTestState(t, Options{})
	started, release := make(chan struct{}), make(chan struct{})
	var drawn atomic.Int32
	stubMermaidRenders(t, 1, func(string, bool, float32) (gfx.Bitmap, error) {
		if drawn.Add(1) == 1 {
			close(started)
			<-release
		}
		return gfx.Bitmap{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)}, nil
	})
	var diagrams mermaidDiagrams
	hook := diagrams.prepare(state, "", 1, func() {})
	hook("mermaid", "a")
	<-started
	for _, code := range []string{"b", "c"} {
		hook("mermaid", code)
	}
	diagrams.close()
	close(release)
	// The one in progress ends; the queued ones must not take the slot.
	time.Sleep(100 * time.Millisecond)
	state.Wake()
	if n := drawn.Load(); n != 1 {
		t.Fatalf("%d renderings ran after the preview closed, want only the one already drawing", n)
	}
	if len(diagrams.diagrams) != 0 || diagrams.bytes != 0 {
		t.Fatalf("closing kept %d diagrams, %d bytes", len(diagrams.diagrams), diagrams.bytes)
	}
}

func TestMermaidDiagramsKeepPicturesWithinTheByteBudget(t *testing.T) {
	state := newTestState(t, Options{})
	// Each picture is a little over a third of the budget, so two fit and a
	// third does not. Only the size is read, so no pixels are allocated.
	size := mermaidCacheBytes/3 + 1
	stubMermaidRenders(t, 2, func(string, bool, float32) (gfx.Bitmap, error) {
		return gfx.Bitmap{Width: 1, Height: 1, Stride: size}, nil
	})
	done := 0
	var diagrams mermaidDiagrams
	layout := func(codes ...string) []bool {
		hook := diagrams.prepare(state, "", 1, func() { done++ })
		var shown []bool
		for _, code := range codes {
			_, _, ok := hook("mermaid", code)
			shown = append(shown, ok)
		}
		return shown
	}
	wait := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for done < want && time.Now().Before(deadline) {
			state.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if done < want {
			t.Fatalf("done ran %d times, want %d", done, want)
		}
	}
	layout("a", "b", "c")
	wait(3)
	shown := layout("a", "b", "c")
	if diagrams.bytes > mermaidCacheBytes {
		t.Fatalf("%d bytes of pictures held, over the %d budget", diagrams.bytes, mermaidCacheBytes)
	}
	if n := len(slices.DeleteFunc(slices.Clone(shown), func(ok bool) bool { return !ok })); n != 2 {
		t.Fatalf("%d of three pictures shown, want the two that fit the budget: %v", n, shown)
	}
	// Once a block that holds a picture is deleted, the one that did not fit
	// is drawn: the first layout without the block frees its picture, and the
	// next starts the one that waited.
	var left string
	for i, ok := range shown {
		if !ok {
			left = []string{"a", "b", "c"}[i]
		}
	}
	keep := "a"
	if left == "a" {
		keep = "b"
	}
	layout(keep, left)
	layout(keep, left)
	wait(4)
	if got := layout(keep, left); !got[0] || !got[1] {
		t.Fatalf("after a picture was freed the blocks show %v, want both", got)
	}
	if diagrams.bytes != 2*size {
		t.Fatalf("%d bytes held, want the two pictures shown, %d", diagrams.bytes, 2*size)
	}
}

// Deleting the last mermaid block of a preview drops its pictures as the
// source changes: no later layout asks for a block, so nothing else would.
func TestMermaidDiagramsDropThePicturesOfASourceWithNoMermaidLeft(t *testing.T) {
	state := newTestState(t, Options{})
	stubMermaidRenders(t, 2, func(string, bool, float32) (gfx.Bitmap, error) {
		return gfx.Bitmap{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)}, nil
	})
	done := 0
	var diagrams mermaidDiagrams
	ask := func(code string) bool {
		_, _, ok := diagrams.prepare(state, "", 1, func() { done++ })("mermaid", code)
		return ok
	}
	ask("graph LR\nA-->B")
	deadline := time.Now().Add(10 * time.Second)
	for done == 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if !ask("graph LR\nA-->B") || diagrams.bytes == 0 {
		t.Fatal("the block was not drawn")
	}
	// A source that still has a mermaid block, as one being retyped does,
	// keeps the pictures for the layout to sort out.
	diagrams.sourceChanged("```Mermaid\ngraph LR\n```\n")
	if len(diagrams.diagrams) != 1 {
		t.Fatalf("a source with a mermaid block dropped its pictures: %d cached", len(diagrams.diagrams))
	}
	// Prose that names Mermaid, and a code block of another language, are no
	// mermaid block: no layout will ask for one, so the pictures go now.
	version := diagrams.version
	diagrams.sourceChanged("# Mermaid notes\n\nDraw it with mermaid later.\n\n```go\nx := 1\n```\n")
	if len(diagrams.diagrams) != 0 || len(diagrams.shown) != 0 || diagrams.bytes != 0 {
		t.Fatalf("after the last block was deleted %d diagrams, %d slots, %d bytes are held", len(diagrams.diagrams), len(diagrams.shown), diagrams.bytes)
	}
	if diagrams.version == version {
		t.Fatal("dropping the pictures did not change the version, so a cached layout keeps them")
	}
}

// A layout that comes while an edited block waits for its source to be quiet,
// with no keystroke in between (a repaint, a resize), does not draw it then:
// it is drawn once, when the wait ends.
func TestMermaidDiagramsWaitOnForAnEditLaidOutAgain(t *testing.T) {
	state := newTestState(t, Options{})
	var drawn []string
	var mu sync.Mutex
	stubMermaidRenders(t, 2, func(code string, _ bool, _ float32) (gfx.Bitmap, error) {
		mu.Lock()
		drawn = append(drawn, code)
		mu.Unlock()
		return gfx.Bitmap{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)}, nil
	})
	done := 0
	var diagrams mermaidDiagrams
	ask := func(code string) {
		diagrams.prepare(state, "", 1, func() { done++ })("mermaid", code)
	}
	wait := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for done < want && time.Now().Before(deadline) {
			state.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if done < want {
			t.Fatalf("done ran %d times, want %d", done, want)
		}
	}
	ask("graph LR\nA-->B")
	wait(1)
	edit := "graph LR\nA-->B\nB-->C"
	ask(edit)
	start := time.Now()
	ask(edit)
	ask(edit)
	if d := diagrams.diagrams[mermaidKey(edit, diagrams.dark, diagrams.scale)]; d != nil {
		t.Fatal("laying the edit out again started its rendering before the wait ended")
	}
	wait(2)
	if waited := time.Since(start); waited < mermaidQuiet/2 {
		t.Fatalf("the edit was drawn after %v, before its source was quiet", waited)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := len(slices.DeleteFunc(slices.Clone(drawn), func(c string) bool { return c != edit })); n != 1 {
		t.Fatalf("the edit was drawn %d times, want once: %q", n, drawn)
	}
}

func TestHasMermaidFence(t *testing.T) {
	for _, c := range []struct {
		s    string
		want bool
	}{
		{"```mermaid\ngraph LR\n```\n", true},
		{"text\n\n``` Mermaid {.x}\n", true},
		{"~~~~mermaid\n", true},
		{"- item\n\n  > ```mermaid\n", true},
		{"```mermaid", true},
		{"Mermaid draws diagrams; see mermaid.js\n", false},
		{"```go\nmermaid := 1\n```\n", false},
		{"``mermaid``\n", false},
		{"```mermaidjs\n", false},
		{"```mermaid-cli\n", false},
		{"```mermaid{.x}\n", true},
		{"```mermaid\r\n", true},
		{"````\n", false},
		{"", false},
	} {
		if got := hasMermaidFence(c.s); got != c.want {
			t.Errorf("hasMermaidFence(%q) = %v, want %v", c.s, got, c.want)
		}
	}
}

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
