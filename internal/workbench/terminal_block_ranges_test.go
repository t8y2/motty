package workbench

import (
	"strconv"
	"strings"
	"testing"
)

// manyBlocks gives a terminal count finished blocks of four rows each, laid on
// a screen that has scrolled far enough to retain all of them.
func manyBlocks(count int) *terminal {
	terminal := newTerminalWithScrollback(80, 24, count*4+100)
	terminal.blocksEnabled = true
	terminal.screen.Write([]byte(strings.Repeat("row\r\n", count*4+40)))
	base, _ := terminal.screen.RetainedFrom()
	for i := range count {
		line := base + uint64(i*4)
		terminal.blocks = append(terminal.blocks, commandBlock{
			id:      uint64(i + 1),
			command: blockAnchor{line: line, ok: true},
			exec:    blockAnchor{line: line + 1, ok: true},
			end:     blockAnchor{line: line + 4, ok: true},
			status:  blockSucceeded,
		})
	}
	terminal.blockActive = -1
	return terminal
}

// The cached ranges answer every query the way a block-by-block derivation
// does, and follow the blocks when one is appended.
func TestBlockRangesAreSharedAndTrackTheBlocks(t *testing.T) {
	terminal := manyBlocks(8)
	for index := range terminal.blocks {
		want := terminal.computeBlockRange(index, &terminal.blocks[index])
		terminal.blockRanges = terminal.blockRanges[:index]
		if len(terminal.blockRanges) != index {
			t.Fatal("test setup")
		}
		terminal.blockRangesValid = false
		start, stop, ok := terminal.blockRange(index, &terminal.blocks[index])
		if start != want.start || stop != want.stop || ok != want.ok {
			t.Fatalf("block %d range = %d..%d %v, want %d..%d %v", index, start, stop, ok, want.start, want.stop, want.ok)
		}
	}
	for index := range terminal.blocks {
		start, stop, _ := terminal.blockRange(index, &terminal.blocks[index])
		for line := start; line < stop; line++ {
			if got := terminal.blockAtLine(line); got != index {
				t.Fatalf("line %d is in block %d, blockAtLine says %d", line, index, got)
			}
		}
	}
	last := terminal.blocks[len(terminal.blocks)-1]
	next := last
	next.command.line, next.exec.line, next.end.line = last.end.line, last.end.line+1, last.end.line+4
	terminal.blocks = append(terminal.blocks, next)
	if got := terminal.blockAtLine(next.exec.line); got != len(terminal.blocks)-1 {
		t.Fatalf("an appended block is not found: got %d", got)
	}
}

// Painting asks for the block of every visible row, newest region first; the
// cost has to stay flat in the number of blocks.
func BenchmarkBlockAtLineOldestBlocks(b *testing.B) {
	for _, count := range []int{64, 256} {
		terminal := manyBlocks(count)
		base, _ := terminal.screen.RetainedFrom()
		b.Run("blocks="+strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				for row := range 50 {
					terminal.blockAtLine(base + uint64(row))
				}
			}
		})
	}
}
