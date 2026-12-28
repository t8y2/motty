package term

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchScanMatchesSinglePass(t *testing.T) {
	screen := New(12, 5, 200)
	screen.Write([]byte(strings.Repeat("prefix abc界abc abc\r\ndef e\u0301 ABC\r\n", 200)))
	var scan SearchScan
	for _, opts := range []SearchOptions{{}, {MatchCase: true}, {WholeWord: true}, {Regexp: true}, {Range: &SearchRange{Start: BufferPosition{2, 1}, End: BufferPosition{60, 6}}}} {
		for _, q := range []string{"absent", "abc", "界abc", "e\u0301", "ab.", " ", "[", "^pre"} {
			for _, back := range []bool{false, true} {
				for i := range 3 {
					if i == 1 {
						screen.Write([]byte("abc\r\n"))
					}
					if i == 2 {
						screen.Resize(14, 6)
					}
					scan.Begin(screen, nil, q, opts, 13, 65, back)
					for !scan.Advance(screen, 4) {
					}
					got, first, trunc := scan.Results()
					want, at, more := screen.SearchFromWith(nil, q, opts, 13, 65, back)
					if first != at || more != trunc || !slices.Equal(got, want) {
						t.Fatalf("%q opts %+v back=%t got %v %d %t want %v %d %t", q, opts, back, got, first, trunc, want, at, more)
					}
				}
			}
		}
	}
}

func TestSearchScanInvalidatesColdMissAfterEdit(t *testing.T) {
	s := New(32, 4, 200)
	s.Write([]byte(strings.Repeat("a\r\n", 120)))
	var scan SearchScan
	for i := range 2 {
		scan.Begin(s, nil, "needle", SearchOptions{}, 10, 0, false)
		for !scan.Advance(s, 8) {
		}
		matches, _, _ := scan.Results()
		if len(matches) != i {
			t.Fatalf("pass %d: %v", i, matches)
		}
		s.Write([]byte("needle"))
	}
}

func TestSearchScanKeepsProgressAcrossOutput(t *testing.T) {
	s := New(24, 4, 200)
	s.Write([]byte(strings.Repeat("note\r\n", 200)))
	var scan SearchScan
	scan.Begin(s, nil, "note", SearchOptions{}, 500, 0, false)
	for i := range 40 {
		if scan.Advance(s, 10) {
			got, _, _ := scan.Results()
			want, _ := s.Search(nil, "note", 500)
			if !slices.Equal(got, want) {
				t.Fatalf("got %d matches, want %d", len(got), len(want))
			}
			return
		}
		s.Write([]byte("note\r\n"))
		if i == 2 {
			s.Resize(23, 4)
		}
	}
	t.Fatal("moving history starved search")
}

func BenchmarkSearchScanMiss(b *testing.B) {
	s := New(120, 40, 50000)
	s.Write([]byte(strings.Repeat("123456 the quick brown fox jumps over the lazy dog 你好 world\r\n", 50040)))
	var scan SearchScan
	for b.Loop() {
		scan.Begin(s, nil, "absent", SearchOptions{Regexp: true}, 1000, 100, false)
		for !scan.Advance(s, 128) {
		}
		if got, _, _ := scan.Results(); len(got) > 0 {
			b.Fatal("unexpected match")
		}
	}
}

func TestSearchPreviewCoversSoftWrapWithoutChangingNavigation(t *testing.T) {
	s := New(8, 3, 200)
	s.Write([]byte(strings.Repeat("history\r\n", 150) + "prefix needLE\r\ntail\r\nlast"))
	// The match starts just above the viewport, crossing its top edge.
	var scan SearchScan
	opts := SearchOptions{Regexp: true}
	scan.Begin(s, nil, "needle", opts, 10, 0, false)
	if scan.Advance(s, 8) {
		t.Fatal("fixture has no history")
	}
	preview := scan.Preview(nil)
	if len(preview) != 1 || preview[0].Start.Line >= s.ViewLine(0) || preview[0].End.Line != s.ViewLine(0) {
		t.Fatalf("preview %+v top %d", preview, s.ViewLine(0))
	}
	s.Scroll(20)
	if matches := scan.Preview(nil); len(matches) != 0 {
		t.Fatal(matches)
	}
	s.ScrollToBottom()
	for !scan.Advance(s, 8) {
	}
	matches, active, truncated := scan.Results()
	if !slices.Equal(matches, preview) || active != 0 || truncated {
		t.Fatal(matches, active, truncated)
	}
	opts.Range = &SearchRange{Start: BufferPosition{Line: s.ViewLine(0)}, End: BufferPosition{Line: s.ViewLine(2)}}
	scan.Begin(s, nil, "needle", opts, 10, 0, false)
	if len(scan.Preview(nil)) != 0 {
		t.Fatal("selection leaked")
	}
}

func TestPreciseViewEdgesAndModeChanges(t *testing.T) {
	s := New(10, 3, 50)
	s.Write([]byte(strings.Repeat("sample\r\n", 60)))
	s.ScrollPrecise(.5)
	nums, heads := s.LogicalLineNumbers(nil, nil)
	if len(nums) != 4 || len(heads) != 4 || nums[3] != nums[2]+1 || !heads[3] || s.ViewLine(3) != s.RetainedLines()-1 {
		t.Fatal(nums, heads)
	}
	s.ScrollPrecise(100)
	if s.ViewOffset() != 50 || s.ViewClip() != 0 || s.ScrollPrecise(.1) {
		t.Fatal("oldest limit")
	}
	s.ScrollPrecise(-.5)
	s.Resize(11, 3)
	if s.ViewClip() != 0 || s.ViewRows() != 3 {
		t.Fatal("resize")
	}
	s.ScrollPrecise(-.5)
	s.Write([]byte("\x1b[?1049h"))
	if s.ViewClip() != 0 || s.ScrollPrecise(1) {
		t.Fatal("alternate screen")
	}
	s.Write([]byte("\x1b[?1049l"))
	if s.ViewClip() != 0 {
		t.Fatal("residual travel")
	}
}
