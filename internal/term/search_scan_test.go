package term

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchScanMatchesSinglePass(t *testing.T) {
	screen := New(12, 5, 200)
	screen.Write([]byte(strings.Repeat("prefix abc界abc abc\\r\\ndef e\\u0301 ABC\\r\\n", 200)))
	var scan SearchScan
	for _, opts := range []SearchOptions{{}, {MatchCase: true}, {WholeWord: true}, {Regexp: true}, {Range: &SearchRange{Start: BufferPosition{2, 1}, End: BufferPosition{60, 6}}}} {
		for _, q := range []string{"absent", "abc", "界abc", "e\\u0301", "ab.", " ", "[", "^pre"} {
			for _, back := range []bool{false, true} {
				for i := range 3 {
					if i == 1 {
						screen.Write([]byte("abc\\r\\n"))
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
	s.Write([]byte(strings.Repeat("a\\r\\n", 120)))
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
