package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func shellWritten(shell *fakeShell) string {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return string(shell.input)
}

func clearShellWritten(shell *fakeShell) {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	shell.input = nil
}

func TestTransferCenterEscapeClosesOnTerminalPage(t *testing.T) {
	t.Run("empty list stays focused and closes on Escape", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		driver := modalEventDriverSize(t, state, 1400, 900)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		termID := state.activeTerminalFocusHit()
		termHit := paintedHit(t, driver, termID)
		if err := driver.Click(termHit.Bounds.X+termHit.Bounds.Width/2, termHit.Bounds.Y+termHit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		clearShellWritten(shell)

		// Positive control: Escape in the terminal reaches the shell while the center is closed.
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if got := shellWritten(shell); got != "\x1b" {
			t.Fatalf("closed center shell input = %q, want %q", got, "\x1b")
		}
		clearShellWritten(shell)

		btn := paintedHit(t, driver, hitTransferCenter)
		if err := driver.Click(btn.Bounds.X+btn.Bounds.Width/2, btn.Bounds.Y+btn.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		// Pump extra frames so a persistent terminal AutoFocus declaration would
		// override the popover's one-shot InitialFocusID request.
		for range 3 {
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			shell.say("output\r\n")
			state.Wake()
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if !state.transfers.open {
			t.Fatal("transfer center did not open")
		}
		if got := driver.Snapshot().Focused; got != hitTransfersList {
			t.Fatalf("focused = %v while transfer center is open, want %v", got, hitTransfersList)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("Escape did not close the transfer center on the terminal page")
		}
		if got := shellWritten(shell); got != "" {
			t.Fatalf("Escape leaked %q into the terminal shell", got)
		}
		if got := driver.Snapshot().Focused; got != termID {
			t.Fatalf("focused after closing transfer center = %v, want terminal %v", got, termID)
		}
	})

	t.Run("populated list closes on Escape", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		driver := modalEventDriverSize(t, state, 1400, 900)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		queueWheelTransfers(state, 5)
		state.transfers.open = false
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		btn := paintedHit(t, driver, hitTransferCenter)
		if err := driver.Click(btn.Bounds.X+btn.Bounds.Width/2, btn.Bounds.Y+btn.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
		}
		if got := driver.Snapshot().Focused; got != hitTransfersList {
			t.Fatalf("focused = %v, want %v", got, hitTransfersList)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("Escape did not close the populated transfer center on the terminal page")
		}
		if got := shellWritten(shell); got != "" {
			t.Fatalf("Escape leaked %q into the terminal shell", got)
		}
	})

	t.Run("search field keeps focus and closes center on Escape", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		driver := modalEventDriverSize(t, state, 1400, 900)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		btn := paintedHit(t, driver, hitTransferCenter)
		if err := driver.Click(btn.Bounds.X+btn.Bounds.Width/2, btn.Bounds.Y+btn.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		search := paintedHit(t, driver, hitTransfersSearch)
		if err := driver.Click(search.Bounds.X+search.Bounds.Width/2, search.Bounds.Y+search.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			shell.say("output\r\n")
			state.Wake()
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if got := driver.Snapshot().Focused; got != hitTransfersSearch {
			t.Fatalf("focused = %v, want search field %v", got, hitTransfersSearch)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("Escape from search field did not close the transfer center")
		}
		if got := shellWritten(shell); got != "" {
			t.Fatalf("Escape leaked %q into the terminal shell", got)
		}
	})

	t.Run("pinned detail closes before transfer center on Escape", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		driver := modalEventDriverSize(t, state, 1400, 900)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		queueWheelTransfers(state, 2)
		state.transfers.open = false
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		btn := paintedHit(t, driver, hitTransferCenter)
		if err := driver.Click(btn.Bounds.X+btn.Bounds.Width/2, btn.Bounds.Y+btn.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		state.transfers.details.pinned = state.transfers.entries[0].id
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.details.pinned != 0 || !state.transfers.open {
			t.Fatalf("first Escape: pinned=%d open=%v, want pinned=0 open=true", state.transfers.details.pinned, state.transfers.open)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("second Escape did not close the transfer center")
		}
		if got := shellWritten(shell); got != "" {
			t.Fatalf("Escape leaked %q into the terminal shell", got)
		}
	})

	t.Run("compact notice leaves terminal Escape intact until expanded", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		driver := modalEventDriverSize(t, state, 1400, 900)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		termID := state.activeTerminalFocusHit()
		termHit := paintedHit(t, driver, termID)
		if err := driver.Click(termHit.Bounds.X+termHit.Bounds.Width/2, termHit.Bounds.Y+termHit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		state.openTransferCenterForQueued()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if got := driver.Snapshot().Focused; got != termID {
			t.Fatalf("compact notice stole focus to %v, want terminal %v", got, termID)
		}
		clearShellWritten(shell)
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if !state.transfers.open || !state.transfers.compact {
			t.Fatalf("Escape in terminal dismissed compact notice: open=%v compact=%v", state.transfers.open, state.transfers.compact)
		}
		if got := shellWritten(shell); got != "\x1b" {
			t.Fatalf("shell input = %q, want %q", got, "\x1b")
		}
		clearShellWritten(shell)

		expand := paintedHit(t, driver, hitTransfersExpand)
		if err := driver.Click(expand.Bounds.X+expand.Bounds.Width/2, expand.Bounds.Y+expand.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			shell.say("output\r\n")
			state.Wake()
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.compact || driver.Snapshot().Focused != hitTransfersList {
			t.Fatalf("after expand: compact=%v focused=%v, want compact=false focused=%v",
				state.transfers.compact, driver.Snapshot().Focused, hitTransfersList)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("Escape did not close expanded transfer center")
		}
		if got := shellWritten(shell); got != "" {
			t.Fatalf("Escape leaked %q into the terminal shell", got)
		}
	})

	t.Run("desktop session closes transfer center on Escape", func(t *testing.T) {
		state, remote, session, size := desktopNotesState(t)
		driver := desktopNotesDriver(t, state, size)
		desktopID := hitTerminalList.At(int(session.ID))
		remote.takeKeys()
		btn := paintedHit(t, driver, hitTransferCenter)
		if err := driver.Click(btn.Bounds.X+btn.Bounds.Width/2, btn.Bounds.Y+btn.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
		}
		if !state.transfers.open {
			t.Fatal("transfer center did not open on desktop page")
		}
		if got := driver.Snapshot().Focused; got != hitTransfersList {
			t.Fatalf("desktop focused = %v while transfer center is open, want %v", got, hitTransfersList)
		}
		if err := driver.Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if state.transfers.open {
			t.Fatal("Escape did not close the transfer center on the desktop page")
		}
		if got := remote.takeKeys(); len(got) != 0 {
			t.Fatalf("Escape leaked %v to the remote desktop", got)
		}
		if got := driver.Snapshot().Focused; got != desktopID {
			t.Fatalf("focused after closing transfer center = %v, want desktop %v", got, desktopID)
		}
	})

	t.Run("compact notice action returns focus to the desktop", func(t *testing.T) {
		state, _, session, size := desktopNotesState(t)
		driver := desktopNotesDriver(t, state, size)
		desktopID := hitTerminalList.At(int(session.ID))
		destination := filepath.Join(t.TempDir(), "report.csv")
		revealed := make(chan string, 1)
		state.options.RevealPath = func(path string) error {
			revealed <- path
			return nil
		}
		const entryID = 1
		state.transfers.entries = []transferEntry{
			{id: entryID, snapshot: sftpclient.TransferSnapshot{
				Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Destination: destination,
			}},
		}
		state.openTransferCenterForQueued()
		state.rebuildTransferCenter()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		clickPaintedHit(t, driver, hitTransfersReveal.At(entryID))
		select {
		case got := <-revealed:
			if got != destination {
				t.Fatalf("revealed %q, want %q", got, destination)
			}
		case <-time.After(time.Second):
			t.Fatal("Show in folder did not open the download")
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if !state.transfers.open || !state.transfers.compact {
			t.Fatal("the compact notice closed")
		}
		if got := driver.Snapshot().Focused; got != desktopID {
			t.Fatalf("focus after a compact notice action = %v, want desktop %v", got, desktopID)
		}
	})

	t.Run("fullscreen desktop still reclaims focus when transfer center flag is open", func(t *testing.T) {
		state, _, session, size := desktopNotesState(t)
		driver := desktopNotesDriver(t, state, size)
		desktopID := hitTerminalList.At(int(session.ID))
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		state.transfers.open = true
		session.desk.fullscreen = true
		state.winChrome.fullscreen = true
		state.winChrome.fullscreenSession = session.ID
		state.keepKeyboardOnDesktop()
		var c gfx.Canvas
		state.Paint(&c, size)
		if got := c.FocusRequest(); got != desktopID {
			t.Fatalf("fullscreen desktop FocusRequest = %v, want desktop %v", got, desktopID)
		}
	})
}
