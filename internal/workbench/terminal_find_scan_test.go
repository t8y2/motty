package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/i18n"
)

func TestTerminalFindLongHistoryReplacesPendingQuery(t *testing.T) {
	term := newTerminalWithScrollback(100, 40, 50000)
	term.screen.Write([]byte(strings.Repeat("before stream\r\n", 50000) + "after tail"))
	m := i18n.For(i18n.English)
	f := &term.find
	f.open = true
	f.options.Regexp = true
	f.setQuery("before")
	f.refresh(term, m, false)
	f.setQuery("after")
	f.refresh(term, m, false)
	for i := 1; f.scanning && i < 1000; i++ {
		f.refreshIfChanged(term, m, time.Duration(i)*time.Millisecond)
	}
	if f.scanning || f.pending || f.active != 0 || len(f.matches) != 1 || f.matches[0].Start.Line != 50000 {
		t.Fatalf("stale or missing result %v, %v", f.scanning, f.matches)
	}
	term.screen.Scroll(3)
	f.refreshIfChanged(term, m, time.Second)
	if f.scanning || f.pending {
		t.Fatal("view movement restarted search")
	}
	f.close()
	if f.scanning || f.pending {
		t.Fatal("closed bar still scanning")
	}
}
