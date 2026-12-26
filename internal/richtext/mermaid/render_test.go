package mermaid

import "testing"

func TestRenderProducesTransparentBitmap(t *testing.T) {
	cases := []string{
		"graph TD\n A-->B",
		"sequenceDiagram\n A->>B: hi",
		"pie\n \"a\": 1",
		"mindmap\n root\n  a\n  b",
	}
	for _, source := range cases {
		bitmap, err := Render(source, Options{Scale: 1, Theme: ThemeDark})
		if err != nil {
			t.Errorf("%q: %v", source, err)
			continue
		}
		if bitmap.Width <= 0 || bitmap.Height <= 0 || len(bitmap.Pix) != bitmap.Width*bitmap.Height*4 {
			t.Errorf("%q: bad bitmap %dx%d", source, bitmap.Width, bitmap.Height)
		}
		if bitmap.Pix[3] != 0 {
			t.Errorf("%q: corner alpha = %d, want transparent background", source, bitmap.Pix[3])
		}
	}
}

func TestRenderErrorsDoNotPanic(t *testing.T) {
	for _, source := range []string{"", "unknownDiagram\n x", "graph TD\n A--->"} {
		bitmap, err := Render(source, Options{Scale: 1})
		if err == nil {
			t.Errorf("%q: want an error", source)
			continue
		}
		if bitmap.Width != 0 {
			t.Errorf("%q: failed render kept a bitmap", source)
		}
	}
}

func TestCommonDiagramsRenderTransparent(t *testing.T) {
	diagrams := map[string]string{
		"flowchart": "flowchart TD\n  A[Start] --> B{OK?}\n  B -->|yes| C([Done])\n  B -->|no| D[Stop]",
		"subgraph":  "graph LR\n  subgraph one\n    A-->B\n  end\n  subgraph two\n    C-->D\n  end",
		"sequence":  "sequenceDiagram\n  participant A as Alice\n  participant B as Bob\n  A->>B: Hello\n  B-->>A: Hi",
		"class":     "classDiagram\n  class Animal\n  Animal : +int age\n  Animal : +eat()",
		"state":     "stateDiagram-v2\n  [*] --> Still\n  Still --> Moving\n  Moving --> [*]",
		"er":        "erDiagram\n  CUSTOMER ||--o{ ORDER : places",
		"pie":       "pie\n  \"Dogs\" : 386\n  \"Cats\" : 85",
		"gantt":     "gantt\n  title Plan\n  section A\n  Task1 :a1, 2024-01-01, 30d",
		"mindmap":   "mindmap\n  root((mindmap))\n    Origins\n    Research",
	}
	for name, source := range diagrams {
		bitmap, err := Render(source, Options{Scale: 2, Theme: ThemeDark})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if bitmap.Width <= 0 || bitmap.Height <= 0 || bitmap.Pix[3] != 0 {
			t.Errorf("%s: bad bitmap %dx%d corner alpha %d", name, bitmap.Width, bitmap.Height, bitmap.Pix[3])
		}
	}
}

func TestChineseLabelsUseFallbackFont(t *testing.T) {
	faces := loadDiagramFaces()
	if faces.fallback.font == nil {
		t.Skip("no system CJK font available")
	}
	if !faces.fallback.hasGlyph('中') {
		t.Fatal("fallback font lacks 中")
	}
	style := diagramTextStyle{regular: faces.regular.font, bold: faces.bold.font, fallback: faces.fallback.font}
	runs := diagramRuns("开始 A", style)
	if len(runs) < 2 {
		t.Fatalf("expected runs split between CJK and Latin, got %d", len(runs))
	}
	if runs[0].face != faces.fallback.font {
		t.Fatal("Chinese run did not use the fallback font")
	}
}

func TestChineseDiagramRenders(t *testing.T) {
	bitmap, err := Render("flowchart TD\n  A[开始] --> B[结束]", Options{Scale: 2, Theme: ThemeDark})
	if err != nil {
		t.Fatal(err)
	}
	if bitmap.Width <= 0 || bitmap.Height <= 0 || bitmap.Pix[3] != 0 {
		t.Fatalf("bad bitmap %dx%d alpha %d", bitmap.Width, bitmap.Height, bitmap.Pix[3])
	}
}

func TestOversizedDiagramIsRejectedBeforeRasterizing(t *testing.T) {
	_, err := Render("graph TD\n A-->B", Options{Scale: 200, Theme: ThemeDark})
	if err == nil {
		t.Fatal("oversized diagram was rasterised")
	}
}
