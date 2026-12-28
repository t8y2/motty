package term

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLazyGridsAfterResizeAndClone(t *testing.T) {
	s := New(100, 5, 100000)
	s.Write([]byte("1\r\n2\r\n3\r\n4\r\n5\r\n6"))
	s.Resize(90, 4)
	if len(s.hist) >= s.ScrollbackLimit() || s.alt.lines != nil {
		t.Fatal("a few lines reserved the entire scrollback or alternate grid")
	}
	s = s.Clone()
	s.Write([]byte("\x1b[41m\x1b[?47h"))
	checkInvariants(t, s)
	if s.Row(0).Cells[0].BG != 0 {
		t.Fatal("uncleared initial screen inherited the active pen")
	}
	s.Write([]byte("\x1b[Halternate\x1b[?47l\x1b[?47h"))
	if s.RowText(0) != "alternate" {
		t.Fatal("mode 47 lost retained contents")
	}
	s.Write([]byte("\x1b[?1047l\x1b[?47h"))
	if s.Text() != "" {
		t.Fatal("mode 1047 did not clear the screen")
	}
	s.Reset()
	s.Write([]byte("\x1b[41m\x1b[?1049h"))
	if s.Row(0).Cells[0].BG == 0 {
		t.Fatal("cleared screen lost the erase color")
	}
}

func TestHistoryRoundTripAcrossRepresentations(t *testing.T) {
	s := New(100, 3, 3)
	for _, text := range []string{
		strings.Repeat("x", 80),
		"plain \x1b[31mred 中 e\u0301\x1b[0m \x1b]8;;https://example.org\x1b\\link\x1b]8;;\x1b\\",
		"plain \x1b[8msecret\x1b[0m shown",
		"a\tb\tc\ttext after tabs",
		strings.Repeat("\x1b[31mx\x1b[32my", 30) + "\x1b[0m",
		strings.Repeat("plain", 16),
	} {
		s.Write([]byte("\x1b[H" + text))
		before := s.Row(s.cy)
		cells, marks := slices.Clone(before.Cells[:before.Used]), slices.Clone(before.Marks)
		s.Write([]byte("\r\n\r\n\r\n"))
		s.Scroll(1)
		after := s.Row(0)
		if !slices.Equal(cells, after.Cells) || !slices.Equal(marks, after.Marks) || before.ID != after.ID {
			t.Fatalf("row changed after scroll: %q", text)
		}
		if bytes.Contains(s.AppendRetainedText(nil), []byte("secret")) {
			t.Fatal("concealed text exposed")
		}
		clone := s.Clone()
		clone.SetScrollbackLimit(UnlimitedScrollback)
		clone.Resize(16, 4)
		clone.Resize(100, 6)
		checkInvariants(t, clone)
		if !bytes.Equal(s.AppendRetainedText(nil), clone.AppendRetainedText(nil)) {
			t.Fatalf("reflow changed %q to %q", text, clone.AppendRetainedText(nil))
		}
		if s.historyBytes() != s.histBytes || clone.historyBytes() != clone.histBytes {
			t.Fatal("history budget drift")
		}
		s.ScrollToBottom()
	}
}

func TestCompactHistoryReadAndDecoration(t *testing.T) {
	s := New(100, 3, 5000)
	text := strings.Repeat("0123456789", 8)
	s.Write([]byte(strings.Repeat(text+"\r\n", 5003)))
	if s.histBytes >= s.Scrollback()*len(text)*historyCellBytes/2 {
		t.Fatal("plain output retained the full cell grid")
	}
	s.Scroll(s.Scrollback())
	first := s.Row(0)
	if n := testing.AllocsPerRun(20, func() {
		for i := range s.rows {
			_ = s.Row(i)
		}
	}); n != 0 {
		t.Fatalf("unchanged viewport allocates %v times", n)
	}
	s.Scroll(-s.rows)
	_ = s.Row(0)
	s.Scroll(s.rows)
	bg := RGB(30, 40, 50)
	if !s.DecorateLogical(s.RetainedLogical(0), text, 2, 5, Decoration{Background: &bg}) || s.Row(0).Cells[2].BG != bg || first.Cells[2].BG != 0 {
		t.Fatal("decoded rows aliased or stale after decoration")
	}
}

func BenchmarkRetainPlainHistory(b *testing.B) {
	for _, width := range []int{80, 500} {
		b.Run(fmt.Sprint(width), func(b *testing.B) {
			data := []byte(strings.Repeat(strings.Repeat("a", width)+"\r\n", 5000))
			b.ReportAllocs()
			var size int
			for b.Loop() {
				s := New(width, 1, 5000)
				s.Write(data)
				size = s.histBytes
			}
			b.ReportMetric(float64(size), "retained-B")
		})
	}
}

func TestPackedHistoryGlyphBounds(t *testing.T) {
	src := make([]Cell, 80)
	for i := range src {
		src[i] = Cell{R: 0x10ffff, Attr: 1<<(32-runeBits) - 1}
	}
	var l line
	if !l.pack(src) || !slices.Equal(l.appendCells(nil, len(src)), src) {
		t.Fatal("packed glyph lost a scalar or attribute bit")
	}
	src[len(src)-1].Attr++
	if l.pack(src) {
		t.Fatal("an attribute outside the glyph must keep the full cells")
	}
}

func TestReflowPackedAndExpandedHistoryAgree(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("a 0123456789", 19),
		strings.Repeat("a", 84) + "\x1b[31;44m" + strings.Repeat("界", 85) + "\x1b[m" + strings.Repeat("z", 84),
		strings.Repeat("\x1b[1;32m彩色\x1b[m text ", 32),
		strings.Repeat("\x1b[34ma\x1b[35mb\x1b[m", 12) + strings.Repeat("q", 150),
		strings.Repeat("界ab", 62), strings.Repeat("c\u0301", 180),
		strings.Repeat("\x1b[31mred\x1b[m world", 20), strings.Repeat("a", 120) + "\x1b]8;;https://example.org\x1b\\here\x1b]8;;\x1b\\",
	} {
		grid := New(84, 4, UnlimitedScrollback)
		grid.Write([]byte(strings.Repeat(text+"\r\n", 14)))
		ref := grid.Clone()
		for _, width := range []int{75, 110, 37, 119, 80} {
			for i := 0; i < ref.histCount; i++ {
				ref.histAt(i).unpack()
			}
			grid.Resize(width, 4)
			ref.Resize(width, 4)
			checkInvariants(t, grid)
			if grid.histBytes != grid.historyBytes() || grid.RetainedLines() != ref.RetainedLines() || grid.Cursor() != ref.Cursor() {
				t.Fatalf("reflow at %d lost cursor, rows or history accounting", width)
			}
			for i := range grid.RetainedLines() {
				a, _ := grid.RetainedRow(i)
				b, _ := ref.RetainedRow(i)
				if a.ID != b.ID || a.Wrapped != b.Wrapped || a.Used != b.Used || !slices.Equal(a.Cells, b.Cells) || !slices.Equal(a.Marks, b.Marks) {
					t.Fatalf("reflow at %d changed row %d", width, i)
				}
			}
		}
	}
}

func BenchmarkReflowWrappedHistory(b *testing.B) {
	s := New(142, 48, 5000)
	s.Write([]byte(strings.Repeat(strings.Repeat("x", 220)+"\r\n", 2500)))
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.Resize(140+2*(i%2), 48)
	}
}

func TestPackedWideChecksSurviveRowReuse(t *testing.T) {
	var l line
	chars := make([]historyGlyph, 64)
	chars[2] = historyGlyph(WideHead) << runeBits
	chars[3] = historyGlyph(WideTail) << runeBits
	if !completeGlyphPairs(chars) {
		t.Fatal("pair rejected")
	}
	l.setHistoryGlyphs(chars, nil)
	if !l.packedPairs {
		t.Fatal("verified row lost")
	}
	cells := make([]Cell, 64)
	cells[63].Attr = WideHead
	if !l.pack(cells) || l.packedPairs || completeGlyphPairs(l.packed.chars) {
		t.Fatal("stale pair metadata on ring eviction")
	}
	cells[63].Attr = WideTail
	if !l.pack(cells) || completeGlyphPairs(l.packed.chars) {
		t.Fatal("missing head")
	}
}

func BenchmarkReflowStyledHistory(b *testing.B) {
	for name, text := range map[string]string{
		"ansi": "\x1b[31m" + strings.Repeat("x", 110) + "\x1b[34m" + strings.Repeat("x", 110) + "\x1b[m",
		"wide": strings.Repeat("汉字", 55),
	} {
		b.Run(name, func(b *testing.B) {
			s := New(142, 48, 5000)
			s.Write([]byte(strings.Repeat(text+"\r\n", 2500)))
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				s.Resize(139+3*(i%2), 48)
			}
		})
	}
}
