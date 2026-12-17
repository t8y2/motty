package term

import (
	"reflect"
	"testing"
)

func TestOutputLineJoinsWrapsBeforeHistoryIsEvicted(t *testing.T) {
	screen := New(8, 3, 0)
	var lines []string
	screen.SetOutputLine(func(line string, _ uint64) { lines = append(lines, line) })
	for _, data := range []string{"Last ", "\x1b[31mlog", "in: today\x1b[0m\r\n$ ", "\r\nthird\r\nfourth\r\n"} {
		screen.Write([]byte(data))
	}
	if !reflect.DeepEqual(lines, []string{"Last login: today", "$ ", "third", "fourth"}) {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestOutputLineIgnoresAlternateScreenAndObservesCursorMoves(t *testing.T) {
	screen := New(80, 5, 100)
	var lines []string
	screen.SetOutputLine(func(line string, _ uint64) { lines = append(lines, line) })
	screen.Write([]byte("first\x1b[2;1Hsecond\r\n\x1b[?1049hignore\r\n\x1b[?1049l"))
	if !reflect.DeepEqual(lines, []string{"first", "second"}) {
		t.Fatalf("lines = %#v", lines)
	}
	screen.SetOutputLine(nil)
	screen.Write([]byte("local message\r\n"))
	if len(lines) != 2 {
		t.Fatal("local message observed after callback removed")
	}
}

func TestLiveLineTextIsIndependentOfScrollbackView(t *testing.T) {
	screen := New(10, 3, 100)
	screen.Write([]byte("old\r\nolder\r\nprevious\r\nPassword: "))
	screen.Scroll(2)
	line, id, ok := screen.LiveLineText(100)
	if !ok || id == 0 || line != "Password: " {
		t.Fatalf("live line = %q, %d, %v", line, id, ok)
	}
}
