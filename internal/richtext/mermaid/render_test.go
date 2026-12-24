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
