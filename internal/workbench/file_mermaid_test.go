package workbench

import (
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
	hook := diagrams.prepare(state, 2, func() { done++ })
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
	diagrams.prepare(state, 1, func() { done++ })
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
