package term

import (
	"fmt"
	"strings"
	"testing"
)

// linkAtPosition is the contract Links and LinksAt share: the link whose Start
// is at or before position and whose End is after it.
func linkAtPosition(t *testing.T, terminal *Terminal, position BufferPosition) (Link, bool) {
	t.Helper()
	links, _ := terminal.Links(nil, 1<<16)
	for _, link := range links {
		if !linkPositionLess(position, link.Start) && linkPositionLess(position, link.End) {
			return link, true
		}
	}
	return Link{}, false
}

// TestLinksAtMatchesLinksForEveryPosition proves the group scan returns the
// same answer as the full scrollback scan at every cell, including OSC 8 links,
// soft wraps, wide characters, marks and hidden cells.
func TestLinksAtMatchesLinksForEveryPosition(t *testing.T) {
	terminals := map[string]func() *Terminal{
		"plain": func() *Terminal {
			terminal := New(12, 3, 20)
			terminal.Write([]byte("one https://a.test/x two\r\nthree four five\r\nsix\r\n"))
			return terminal
		},
		"soft wrap": func() *Terminal {
			terminal := New(8, 2, 20)
			terminal.Write([]byte("prefix https://example.test/a/very/long/path tail"))
			return terminal
		},
		"osc8": func() *Terminal {
			terminal := New(10, 3, 20)
			terminal.Write([]byte("\x1b]8;;https://one.test/a\x07link text\x1b]8;;\x07 and plain\r\n"))
			terminal.Write([]byte("\x1b]8;;https://two.test/b\x07wrap\x1b]8;;\x07ped text that wraps\r\n"))
			return terminal
		},
		"wide and marks": func() *Terminal {
			terminal := New(7, 3, 20)
			terminal.Write([]byte("你e\u0301 https://wide.test/路径 界 ok\r\n"))
			return terminal
		},
		"punctuation": func() *Terminal {
			terminal := New(20, 2, 20)
			terminal.Write([]byte("(see https://paren.test/a), then https://dot.test/b.\r\n"))
			return terminal
		},
		"scrollback": func() *Terminal {
			terminal := New(16, 2, 40)
			for line := 0; line < 30; line++ {
				terminal.Write([]byte(fmt.Sprintf("line %02d https://scroll.test/%02d done\r\n", line, line)))
			}
			return terminal
		},
		"paths": func() *Terminal {
			terminal := New(12, 3, 20)
			terminal.SetPathLink(func(raw string) (string, bool) {
				if strings.HasPrefix(raw, "/tmp/") {
					return raw, true
				}
				return "", false
			})
			terminal.Write([]byte("see /tmp/one/two and /usr/bin done\r\n/tmp/three\r\n"))
			return terminal
		},
	}
	for name, build := range terminals {
		terminal := build()
		total := terminal.bufferLineCount()
		links, _ := terminal.Links(nil, 1<<16)
		for line := 0; line < total; line++ {
			width := retainedLineUsedCells(terminal.bufferLine(line))
			for column := 0; column <= width; column++ {
				position := BufferPosition{Line: line, Column: column}
				want, wantOK := linkAtPosition(t, terminal, position)
				got, gotOK, gotGroupLinks := terminal.LinksAt(position)
				if wantOK != gotOK {
					t.Fatalf("%s at %v: LinksAt ok=%t, full scan ok=%t (links %+v)", name, position, gotOK, wantOK, links)
				}
				if wantOK && got.Target != want.Target {
					t.Fatalf("%s at %v: LinksAt target %q, full scan %q", name, position, got.Target, want.Target)
				}
				groupStart := terminal.linkGroupStart(line)
				groupEnd := terminal.linkGroupEnd(line)
				wantGroupLinks := false
				for _, link := range links {
					if linkPositionLess(link.Start, BufferPosition{Line: groupEnd, Column: 0}) &&
						linkPositionLess(BufferPosition{Line: groupStart, Column: 0}, link.End) {
						wantGroupLinks = true
						break
					}
				}
				if gotGroupLinks != wantGroupLinks {
					t.Fatalf("%s at %v: LinksAt group links=%t, want %t (links %+v)", name, position, gotGroupLinks, wantGroupLinks, links)
				}
			}
		}
		// Positions outside the buffer have no link.
		if _, ok, groupLinks := terminal.LinksAt(BufferPosition{Line: total, Column: 0}); ok || groupLinks {
			t.Fatalf("%s: a position past the buffer found a link", name)
		}
		if _, ok, groupLinks := terminal.LinksAt(BufferPosition{Line: -1, Column: 0}); ok || groupLinks {
			t.Fatalf("%s: a negative position found a link", name)
		}
	}
}

// BenchmarkLinksAtScrollback measures a hover over the last line of a full
// scrollback: the group scan should cost a screen line, not 5000 of them.
func BenchmarkLinksAtScrollback(b *testing.B) {
	terminal := New(120, 40, DefaultScrollback)
	for line := 0; line < DefaultScrollback+40; line++ {
		terminal.Write([]byte(fmt.Sprintf("%06d status from host-%04d completed without a link\r\n", line, line%1000)))
	}
	position := BufferPosition{Line: terminal.bufferLineCount() - 1, Column: 10}
	b.ReportAllocs()
	for b.Loop() {
		terminal.LinksAt(position)
	}
}

// TestLinksAtFollowsPaneEdges covers a link a multiplexer draws as separate
// rows of a split pane: LinksAt joins the rows of the pane under the pointer
// and confines the link to that pane's columns.
// altScreen switches to the alternate screen, where multiplexers draw.
const altScreen = "\x1b[?1049h"

func TestLinksAtFollowsPaneEdges(t *testing.T) {
	terminal := New(21, 4, 0)
	terminal.Write([]byte(altScreen + "\x1b[1;1Hhttps://ex\x1b[1;11H│right pa  " +
		"\x1b[2;1H.test/long\x1b[2;11H│https://rr" +
		"\x1b[3;1H/path end\x1b[3;11H│.test/x" +
		"\x1b[4;1H\x1b[42m[0] 0:bash*  1:top   \x1b[m"))
	left := Link{Start: BufferPosition{Line: 0, Column: 0}, End: BufferPosition{Line: 2, Column: 5}, Target: "https://ex.test/long/path", Right: 10}
	right := Link{Start: BufferPosition{Line: 1, Column: 11}, End: BufferPosition{Line: 2, Column: 18}, Target: "https://rr.test/x", Left: 11, Right: 21}
	for _, test := range []struct {
		position BufferPosition
		want     Link
		ok       bool
	}{
		{BufferPosition{Line: 0, Column: 3}, left, true},
		{BufferPosition{Line: 1, Column: 9}, left, true},
		{BufferPosition{Line: 2, Column: 4}, left, true},
		{BufferPosition{Line: 2, Column: 6}, Link{}, false},
		{BufferPosition{Line: 0, Column: 10}, Link{}, false},
		{BufferPosition{Line: 0, Column: 15}, Link{}, false},
		{BufferPosition{Line: 1, Column: 20}, right, true},
		{BufferPosition{Line: 1, Column: 11}, right, true},
		{BufferPosition{Line: 2, Column: 17}, right, true},
	} {
		got, ok, groupLinks := terminal.LinksAt(test.position)
		if ok != test.ok || got != test.want || !groupLinks {
			t.Fatalf("LinksAt(%v) = %+v ok=%t group=%t, want %+v ok=%t", test.position, got, ok, groupLinks, test.want, test.ok)
		}
	}
	if right.Contains(BufferPosition{Line: 2, Column: 3}) || !right.Contains(BufferPosition{Line: 2, Column: 12}) {
		t.Fatal("a pane link must cover only its pane's columns")
	}
	if from, to, ok := right.RowSpan(2, 21); !ok || from != 11 || to != 18 {
		t.Fatalf("RowSpan(2) = %d, %d, %t, want 11, 18", from, to, ok)
	}
	if from, to, ok := left.RowSpan(1, 21); !ok || from != 0 || to != 10 {
		t.Fatalf("RowSpan(1) = %d, %d, %t, want 0, 10", from, to, ok)
	}

	// The border never joins a link scanned over whole rows.
	links, _ := terminal.Links(nil, 8)
	if len(links) != 2 || links[0].Target != "https://ex" || links[1].Target != "https://rr" {
		t.Fatalf("Links() = %+v, want the row parts without the border", links)
	}
}

// TestLinksAtKeepsHardBreaksWithoutBorders covers rows with no pane: a shell
// line that exactly fills the width ends there, a soft wrap on a row with
// box drawing of the output's own is still followed, and a row opening with a
// scheme starts its own link.
func TestLinksAtKeepsHardBreaksWithoutBorders(t *testing.T) {
	terminal := New(10, 4, 0)
	terminal.Write([]byte("see http:/\r\n/a.test/x\r\nabcdefghij\r\nhttps://ab"))
	if _, ok, _ := terminal.LinksAt(BufferPosition{Line: 0, Column: 6}); ok {
		t.Fatal("a full-width shell line joined the next line")
	}
	if got, ok, _ := terminal.LinksAt(BufferPosition{Line: 3, Column: 3}); !ok || got.Target != "https://ab" {
		t.Fatalf("a link after a full-width line = %+v ok=%t", got, ok)
	}

	tree := New(12, 3, 0)
	tree.Write([]byte("│ https://tree.test/x\r\n"))
	want := Link{Start: BufferPosition{Line: 0, Column: 2}, End: BufferPosition{Line: 1, Column: 9}, Target: "https://tree.test/x"}
	for _, position := range []BufferPosition{{Line: 0, Column: 4}, {Line: 1, Column: 3}} {
		if got, ok, _ := tree.LinksAt(position); !ok || got != want {
			t.Fatalf("soft-wrapped link beside box drawing at %v = %+v ok=%t, want %+v", position, got, ok, want)
		}
	}

	panes := New(21, 3, 0)
	panes.Write([]byte(altScreen + "\x1b[1;1Hhttps://ax\x1b[1;11H│\x1b[2;1Hhttps://bx\x1b[2;11H│\x1b[3;1Htest\x1b[3;11H│"))
	if got, ok, _ := panes.LinksAt(BufferPosition{Line: 0, Column: 3}); !ok || got.Target != "https://ax" {
		t.Fatalf("a pane row before one opening a scheme = %+v ok=%t", got, ok)
	}
	if got, ok, _ := panes.LinksAt(BufferPosition{Line: 2, Column: 1}); !ok || got.Target != "https://bxtest" {
		t.Fatalf("a pane link after one filling its row = %+v ok=%t", got, ok)
	}

	// Where the panes on the far side split, the border column holds a
	// junction.
	junction := New(21, 3, 0)
	junction.Write([]byte(altScreen + "\x1b[1;1Hhttps://ju\x1b[1;11H│top\x1b[2;1Hnction.te\x1b[2;10Hs├──────────\x1b[3;1Ht/x\x1b[3;11H│bottom"))
	if got, ok, _ := junction.LinksAt(BufferPosition{Line: 1, Column: 3}); !ok || got.Target != "https://junction.test/x" {
		t.Fatalf("a pane link across a border junction = %+v ok=%t", got, ok)
	}

	// A link longer than the rows LinksAt follows is not returned cut off.
	saved := linkPaneLines
	linkPaneLines = 1
	long := New(21, 4, 0)
	long.Write([]byte(altScreen + "\x1b[1;1Hhttps://lo\x1b[1;11H│\x1b[2;1Hng.test/ab\x1b[2;11H│\x1b[3;1Hcdefghijkl\x1b[3;11H│\x1b[4;1Hmn\x1b[4;11H│"))
	_, cappedOK, _ := long.LinksAt(BufferPosition{Line: 0, Column: 2})
	linkPaneLines = saved
	if cappedOK {
		t.Fatal("a link cut off by the row cap was returned")
	}
	if got, ok, _ := long.LinksAt(BufferPosition{Line: 0, Column: 2}); !ok || got.Target != "https://long.test/abcdefghijklmn" {
		t.Fatalf("a long pane link = %+v ok=%t", got, ok)
	}

	// A box-drawing glyph of the output's own inside the pane is no border.
	graph := New(21, 3, 0)
	graph.Write([]byte(altScreen + "\x1b[1;1H│ https://\x1b[1;11H│\x1b[2;1Hgraph.test\x1b[2;11H│\x1b[3;11H│"))
	if got, ok, _ := graph.LinksAt(BufferPosition{Line: 0, Column: 4}); !ok || got.Target != "https://graph.test" {
		t.Fatalf("a pane link after a graph mark = %+v ok=%t", got, ok)
	}

	split := New(21, 2, 0)
	split.Write([]byte(altScreen + "\x1b[1;1Hsee ab htt\x1b[1;11H│\x1b[2;1Hps://x.y z\x1b[2;11H│"))
	if got, ok, _ := split.LinksAt(BufferPosition{Line: 1, Column: 2}); !ok || got.Target != "https://x.y" {
		t.Fatalf("a scheme split by the pane edge = %+v ok=%t", got, ok)
	}
}

// A table's aligned dividers in ordinary output are no pane border, while the
// same rows drawn by a multiplexer on the alternate screen join the hard
// break of a link its pane wrapped.
func TestLinksAtTellsTableDividersFromPaneBorders(t *testing.T) {
	table := "ok  │https://example.test\r\nwarn│next-row"
	main := New(25, 4, 0)
	main.Write([]byte(table))
	if got, ok, _ := main.LinksAt(BufferPosition{Line: 0, Column: 8}); !ok || got.Target != "https://example.test" {
		t.Fatalf("a table link on the main screen = %+v ok=%t", got, ok)
	}

	mux := New(25, 6, 0)
	mux.Write([]byte(altScreen +
		"\x1b[1;1Hok  │https://example.test" +
		"\x1b[2;1Hwarn│next-row" +
		"\x1b[3;5H│\x1b[4;5H│\x1b[5;5H│" +
		"\x1b[6;1H\x1b[42m[0] 0:bash*\x1b[K\x1b[m"))
	want := "https://example.testnext-row"
	for _, position := range []BufferPosition{{Line: 0, Column: 8}, {Line: 1, Column: 6}} {
		if got, ok, _ := mux.LinksAt(position); !ok || got.Target != want {
			t.Fatalf("a link wrapped in a multiplexer pane at %v = %+v ok=%t, want %s", position, got, ok, want)
		}
	}
}

// A shell in a multiplexer pane prints on the alternate screen too: a short run
// of aligned dividers there is a table, while a border that spans the screen,
// or meets a frame's corners, is a pane's.
func TestLinksAtTellsTablesInAPaneFromPaneBorders(t *testing.T) {
	table := "ok  │https://example.test\r\nwarn│next-row"
	for _, test := range []struct {
		name, screen string
		line         int
		joins        bool
	}{
		{"a table mid-screen", "\x1b[4;1H" + table, 3, false},
		{"a table after clear", "\x1b[1;1H" + table, 0, false},
		{"a split above a plain status line", "\x1b[1;1H" + table + "\x1b[3;5H│\x1b[4;5H│\x1b[5;5H│\x1b[6;5H│\x1b[7;5H│\x1b[8;5H│\x1b[9;5H│\x1b[10;5H│\x1b[11;1H:wq\x1b[12;1H[0] 0:bash*", 0, true},
		{"framed panes", "\x1b[2;1H────┐┌──────────\x1b[3;1H" + table + "\x1b[5;5H│\x1b[6;1H────┘└──────────", 2, true},
	} {
		terminal := New(25, 12, 0)
		terminal.Write([]byte(altScreen + test.screen))
		got, ok, _ := terminal.LinksAt(BufferPosition{Line: test.line, Column: 8})
		joined := got.Target == "https://example.testnext-row"
		if !ok || joined != test.joins {
			t.Errorf("%s: LinksAt = %+v ok=%t, want joined %t", test.name, got, ok, test.joins)
		}
	}
}
