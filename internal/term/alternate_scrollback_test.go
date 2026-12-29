package term

import (
	"strings"
	"testing"
)

func TestAlternateScrollbackSeparatesHistoryAndView(t *testing.T) {
	s := New(20, 4, 20)
	feed(s, "main1\r\nmain2\r\nmain3\r\nmain4\r\nmain5")
	main, cursor := string(s.AppendRetainedText(nil)), s.Cursor()
	s.SetAlternateScrollback(true)
	// A multiplexer may leave a status line below its scrolling region.
	feed(s, "\x1b[?1049h\x1b[4;1Hstatus\x1b[1;3r\x1b[Hone\r\ntwo\r\nthree\r\nfour")
	if s.Scrollback() != 1 || s.RowText(3) != "status" || !s.Scroll(1) {
		t.Fatalf("lost top row or footer: %q", s.Text())
	}
	expectText(t, s, "one\ntwo\nthree\nfour")
	id := s.Row(0).ID
	anchor := s.PointAt(Position{})
	feed(s, "\r\nfive")
	if s.Row(0).ID != id || s.ViewOffset() != 2 || s.ViewLine(0) != 0 || s.RetainedLine(0) != s.LineNumber(0) {
		t.Fatal("output moved the reading position")
	}
	if got := s.SelectedRange(anchor, s.PointAt(Position{Row: 1, Column: 2})); got != "one\ntwo" {
		t.Fatalf("copy returned %q", got)
	}
	if got, ok := s.ImageRow(id); !ok || got != 0 {
		t.Fatalf("anchor row=%d ok=%v", got, ok)
	}
	if text, _, ok := s.LiveLineText(100); !ok || text != "five" {
		t.Fatalf("live line %q", text)
	}
	s.ScrollToBottom()
	matches, _ := s.Search(nil, "one", 5)
	if len(matches) != 1 || !s.RevealLine(matches[0].Start.Line) || s.RowText(0) != "one" {
		t.Fatalf("search: %+v", matches)
	}
	if got := string(s.AppendRetainedText(nil)); got != "one\ntwo\nthree\nfour\nfive\nstatus" {
		t.Fatalf("export %q", got)
	}
	clone := s.Clone()
	feed(clone, "\x1b[3J")
	if clone.Scrollback() != 0 || s.RowText(0) != "one" {
		t.Fatal("clone and original share history")
	}
	for _, screen := range []*Terminal{s, clone} {
		feed(screen, "\x1b[?1049l")
		if got := string(screen.AppendRetainedText(nil)); got != main || screen.Cursor() != cursor || screen.ViewOffset() != 0 || screen.altHistory.hist != nil {
			t.Fatalf("main %q cursor %+v", got, screen.Cursor())
		}
		feed(screen, "\x1b[?1049h")
		if screen.Scrollback() != 0 || screen.Scroll(1) {
			t.Fatal("previous visit leaked into new one")
		}
	}
}

func TestAlternateScrollbackOnlyCapturesScrolling(t *testing.T) {
	for _, mode := range []string{"47", "1047", "1049"} {
		t.Run(mode, func(t *testing.T) {
			s := New(12, 4, 10)
			s.SetAlternateScrollback(true)
			feed(s, "\x1b[?"+mode+"h\x1b[Hframe\x1b[2J\x1b[Hnext\x1b[2;4r\x1b[3S\x1b[r\x1b[2T")
			if s.Scrollback() != 0 {
				t.Fatal("redraw, reverse or interior scroll recorded as output")
			}
			feed(s, "\x1b[Hfirst\x1b[1S")
			if !s.ScrollPrecise(0.5) || s.RowText(0) != "first" {
				t.Fatal("missed scroll up")
			}
			s.SetAlternateScrollback(false)
			if s.ViewOffset() != 0 || s.ViewClip() != 0 || s.Scroll(1) || s.altHistory.hist != nil {
				t.Fatal("disabled history kept the view")
			}
			s.SetAlternateScrollback(true)
			if s.RetainedTextTruncated() {
				t.Fatal("re-enabled with stale truncation")
			}
			feed(s, "\x1b[Hsecond\x1b[1S")
			s.ReclaimApplicationModes()
			if s.Modes().AltScreen || s.Scrollback() != 0 || s.altHistory.hist != nil {
				t.Fatal("reconnect retained alternate history")
			}
		})
	}
}

func TestAlternateScrollbackLimitsAndResize(t *testing.T) {
	s := New(16, 3, UnlimitedScrollback)
	s.SetAlternateScrollback(true)
	feed(s, "m1\r\nm2\r\nm3\r\nm4\r\nm5\r\nm6\x1b[?1049h\x1b[H"+strings.Repeat("log\r\n", 300))
	if s.Scrollback() <= initialHistoryRingCapacity {
		t.Fatal("unlimited ring failed to grow")
	}
	s.Scroll(s.Scrollback())
	s.SetScrollbackLimit(2)
	if s.Scrollback() != 2 || s.ViewOffset() != 2 || s.histCount != 2 || !s.RetainedTextTruncated() {
		t.Fatal("limit did not trim both histories")
	}
	s.Resize(12, 4)
	if s.RowText(0) != "log" || s.altHistory.histBytes != s.altHistory.historyBytes() {
		t.Fatal("resize lost local history")
	}
	s.ClearScrollback()
	if s.Scroll(1) || s.RetainedTextTruncated() {
		t.Fatal("alternate clear left history")
	}
	feed(s, "\x1b[?1049l")
	if got := string(s.AppendRetainedText(nil)); got != "m2\nm3\nm4\nm5\nm6" {
		t.Fatalf("resized main %q", got)
	}
	s.histBudget = historyLineOverhead
	feed(s, "\x1b[?1049h\x1b[H"+strings.Repeat("wide\r\n", 10))
	if s.altHistory.histBytes > s.histBudget || !s.RetainedTextTruncated() {
		t.Fatal("byte budget ignored")
	}
	s.Reset()
	if s.altHistory.hist != nil || !s.AlternateScrollback() {
		t.Fatal("reset should release storage but preserve user preference")
	}
}

func TestAlternateScrollbackKittyCells(t *testing.T) {
	s := New(16, 3, 10)
	s.SetAlternateScrollback(true)
	feed(s, "\x1b[?1049h\x1b[H"+kittyVirtual42+"\x1b[38;5;42;58;5;7m"+kittyTile+"\u030d\u030e")
	s.WaitImages()
	feed(s, "\r\nx\r\ny\r\nz")
	if len(kittyStrips(s, 0)) != 0 || !s.Scroll(1) {
		t.Fatal("placeholder did not scroll out")
	}
	if spans := kittyStrips(s, 0); len(spans) != 1 || spans[0].X != 2 || spans[0].Y != 1 {
		t.Fatalf("lost placeholder coordinates in history: %+v", spans)
	}
	feed(s, "\x1b[?1049l")
	if len(kittyStrips(s, 0)) != 0 {
		t.Fatal("alternate placement leaked onto main screen")
	}
}
