package workbench

import (
	"strings"
	"testing"

	"motty/internal/highlight"
	"motty/internal/term"
)

func TestRowCacheEndAnchoredHighlights(t *testing.T) {
	for _, mode := range []struct {
		name, prefix string
		rows         int
	}{
		{"row", "", 2},
		{"wrapped", strings.Repeat("x", 18), 3},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for _, tc := range []struct {
				name, text, pattern string
				want                int
			}{
				{"short-line", "ERROR", `ERROR$`, 5},
				{"written-spaces-block-anchor", "ERROR  ", `ERROR$`, 0},
				{"written-spaces-match", "ERROR  ", `ERROR {2}$`, 7},
				{"wide-ending", "ERROR界", `ERROR界$`, 6},
				{"combining-ending", "ERROR\u0301", "ERROR\u0301$", 5},
			} {
				t.Run(tc.name, func(t *testing.T) {
					screen := term.New(20, mode.rows, 0)
					screen.Write([]byte(mode.prefix + tc.text + "\r\n"))
					rules := highlight.Compile([]highlight.Rule{{Pattern: tc.pattern, Regex: true, Color: highlight.Red}})
					var cache rowCache
					var marks []highlight.Color
					count := 20
					if mode.prefix == "" {
						marks = cache.markCells(screen.Row(0), 20, rules)
					} else {
						logical := screen.LogicalLineRows(0)
						if len(logical) != 2 {
							t.Fatalf("got %d logical rows, want 2", len(logical))
						}
						var group logicalHighlight
						cache.markLogicalCells(&group, logical, 20, rules)
						marks = group.cells
						count = 40
					}
					if tc.want == 0 {
						if marks != nil {
							t.Fatalf("written spaces allowed an end-anchored match: %v", marks)
						}
						return
					}
					if len(marks) != count {
						t.Fatalf("got %d cell marks, want %d", len(marks), count)
					}
					for index, color := range marks {
						want := highlight.None
						if index >= len(mode.prefix) && index < len(mode.prefix)+tc.want {
							want = highlight.Red
						}
						if color != want {
							t.Errorf("cell %d: got %v, want %v", index, color, want)
						}
					}
				})
			}
		})
	}
}

func TestEndAnchoredHighlightsAfterScrollAndResize(t *testing.T) {
	for _, prefix := range []string{"", strings.Repeat("x", 15), strings.Repeat("x", 35)} {
		screen := term.New(24, 3, 20)
		screen.Write([]byte(prefix + "READY  \r\n\r\n\r\n\r\n"))
		for _, cols := range []int{24, 27, 48, 20, 21, 16, 24} {
			screen.Resize(cols, 3)
			screen.Scroll(screen.Scrollback())
			rows := screen.LogicalLineRows(0)
			for _, pattern := range []string{"READY$", "READY {2}$"} {
				rules := highlight.Compile([]highlight.Rule{{Pattern: pattern, Regex: true, Color: highlight.Red}})
				var cache rowCache
				var marks []highlight.Color
				if len(rows) == 1 {
					marks = cache.markCells(rows[0], len(rows[0].Cells), rules)
				} else {
					var group logicalHighlight
					cache.markLogicalCells(&group, rows, cols, rules)
					marks = group.cells
				}
				if (len(marks) != 0) != (pattern == "READY {2}$") {
					t.Fatalf("prefix=%d cols=%d: unexpected marks for %q: %v", len(prefix), cols, pattern, marks)
				}
			}
		}
	}
}
