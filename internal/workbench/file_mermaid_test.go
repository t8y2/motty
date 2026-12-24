package workbench

import (
	"strings"
	"testing"
)

func TestMermaidFencesFindOnlyMermaidBlocks(t *testing.T) {
	src := "# T\n\n```go\nx := 1\n```\n\n```mermaid\nflowchart LR\n  A --> B\n```\n\n~~~~ Mermaid {.x}\ngraph TD\nC-->D\n~~~~\n\n   ```mermaid\nopen\n"
	fences := mermaidFences(src)
	if len(fences) != 3 {
		t.Fatalf("got %d fences, want 3: %+v", len(fences), fences)
	}
	if fences[0].code != "flowchart LR\n  A --> B\n" {
		t.Fatalf("first code = %q", fences[0].code)
	}
	if !strings.HasPrefix(src[fences[0].start:], "```mermaid") || src[fences[0].end-4:fences[0].end] != "```\n" {
		t.Fatalf("first fence spans %q", src[fences[0].start:fences[0].end])
	}
	if fences[1].code != "graph TD\nC-->D\n" {
		t.Fatalf("second code = %q", fences[1].code)
	}
	if fences[2].end != len(src) || fences[2].code != "open\n" {
		t.Fatalf("unclosed fence = %+v", fences[2])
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
