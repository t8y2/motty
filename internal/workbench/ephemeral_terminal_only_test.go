package workbench

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEphemeralTerminalOnlyDoesNotOverwriteSavedPreference(t *testing.T) {
	options := testOptions(t)

	// Seed a persisted profile with full interface (TerminalOnly: false).
	regular := newTestState(t, options)
	regular.save()
	regular.Close()

	ephemeralOpts := options
	ephemeralOpts.Blank = true
	ephemeralOpts.WindowID = 2
	ephemeralOpts.EphemeralTerminalOnly = true
	ephemeral := newTestState(t, ephemeralOpts)
	defer ephemeral.Close()

	if !ephemeral.terminalOnly || !ephemeral.IsEphemeralTerminalOnly() {
		t.Fatalf("ephemeral window: terminalOnly=%v, isEphemeral=%v; want both true", ephemeral.terminalOnly, ephemeral.IsEphemeralTerminalOnly())
	}

	// Mutate another preference and save; global TerminalOnly must remain false.
	ephemeral.tabNumbers = !ephemeral.tabNumbers
	ephemeral.save()

	reopened := newTestState(t, options)
	defer reopened.Close()
	if reopened.terminalOnly {
		t.Fatal("saving from an ephemeral terminal-only window polluted global TerminalOnly preference")
	}
}

func TestEphemeralTerminalOnlyPromoteToFullInterface(t *testing.T) {
	t.Run("global full interface remains untouched on promote", func(t *testing.T) {
		options := testOptions(t)
		regular := newTestState(t, options)
		regular.save()
		regular.Close()

		ephemeralOpts := options
		ephemeralOpts.Blank = true
		ephemeralOpts.WindowID = 2
		ephemeralOpts.EphemeralTerminalOnly = true
		ephemeral := newTestState(t, ephemeralOpts)
		defer ephemeral.Close()

		ephemeral.chooseTerminalOnly(false)
		if ephemeral.terminalOnly || ephemeral.IsEphemeralTerminalOnly() {
			t.Fatalf("after promote: terminalOnly=%v, isEphemeral=%v; want both false", ephemeral.terminalOnly, ephemeral.IsEphemeralTerminalOnly())
		}

		reopened := newTestState(t, options)
		defer reopened.Close()
		if reopened.terminalOnly {
			t.Fatal("expected global TerminalOnly to stay false")
		}
	})

	t.Run("global terminal-only preference updates when user switches to full interface", func(t *testing.T) {
		options := testOptions(t)
		regular := newTestState(t, options)
		regular.savedTerminalOnly = true
		regular.setTerminalOnly(true)
		regular.save()
		regular.Close()

		ephemeralOpts := options
		ephemeralOpts.Blank = true
		ephemeralOpts.WindowID = 2
		ephemeralOpts.EphemeralTerminalOnly = true
		ephemeral := newTestState(t, ephemeralOpts)
		defer ephemeral.Close()

		ephemeral.chooseTerminalOnly(false)
		if ephemeral.terminalOnly || ephemeral.IsEphemeralTerminalOnly() {
			t.Fatalf("after promote: terminalOnly=%v, isEphemeral=%v; want both false", ephemeral.terminalOnly, ephemeral.IsEphemeralTerminalOnly())
		}

		reopened := newTestState(t, options)
		defer reopened.Close()
		if reopened.terminalOnly {
			t.Fatal("expected global TerminalOnly to update to false when user explicitly switched to full interface")
		}
	})
}

func TestEphemeralTerminalOnlyCloseAndTrayBehavior(t *testing.T) {
	options := testOptions(t)
	ephemeralOpts := options
	ephemeralOpts.Blank = true
	ephemeralOpts.WindowID = 2
	ephemeralOpts.EphemeralTerminalOnly = true
	state := newTestState(t, ephemeralOpts)
	defer state.Close()

	state.closeAction = closeToTray
	state.keepWindows = keepWindowsAsk

	if state.HidesOnClose(1) {
		t.Fatal("ephemeral terminal-only window must close directly instead of hiding to tray")
	}
	if state.AsksAboutWindowsOnExit() {
		t.Fatal("ephemeral terminal-only window must not prompt to keep windows on exit")
	}
	if state.KeepsWindowsOnExit() {
		t.Fatal("ephemeral terminal-only window must not keep window records on exit")
	}
	if !state.DiscardsWindowsOnExit() {
		t.Fatal("ephemeral terminal-only window must discard its temporary window record on exit")
	}

	// Promoting the window to full interface restores normal tray and quit behavior.
	state.chooseTerminalOnly(false)
	if !state.HidesOnClose(1) {
		t.Fatal("promoted window should respect close-to-tray setting")
	}
	if !state.AsksAboutWindowsOnExit() {
		t.Fatal("promoted window should respect keep-windows ask setting")
	}
}

func TestParseDirectoryLaunchOpensNewWindowAndSupportsMultipleDirs(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "alpha")
	dirB := filepath.Join(root, "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	single, ok := ParseDirectoryLaunch([]string{dirA})
	if !ok || single.Directory != dirA || len(single.ExtraDirectories) != 0 || single.ReuseWindow {
		t.Fatalf("single dir launch = %+v, %v; want dir=%q reuse=false", single, ok, dirA)
	}

	multi, ok := ParseDirectoryLaunch([]string{dirA, dirB})
	if !ok || multi.Directory != dirA || !reflect.DeepEqual(multi.ExtraDirectories, []string{dirB}) || multi.ReuseWindow {
		t.Fatalf("multi dir launch = %+v, %v; want dir=%q extra=%q reuse=false", multi, ok, dirA, []string{dirB})
	}
}

func TestOpenLaunchDirectoryUsesNewLocalWindow(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "one")
	dirB := filepath.Join(root, "two")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	var opened []LocalTerminalLaunch
	options := testOptions(t)
	options.NewLocalTerminalWindow = func(req LocalTerminalLaunch) error {
		opened = append(opened, req)
		return nil
	}
	state := newTestState(t, options)
	defer state.Close()

	state.openLaunch([]string{dirA})
	state.openLaunch([]string{dirA, dirB})

	if len(opened) != 2 {
		t.Fatalf("opened %d new local windows, want 2", len(opened))
	}
	if opened[0].Directory != dirA || len(opened[0].ExtraDirectories) != 0 || opened[0].ReuseWindow {
		t.Fatalf("first launch = %+v, want dir=%q reuse=false", opened[0], dirA)
	}
	if opened[1].Directory != dirA || !reflect.DeepEqual(opened[1].ExtraDirectories, []string{dirB}) || opened[1].ReuseWindow {
		t.Fatalf("second launch = %+v, want dir=%q extra=%q reuse=false", opened[1], dirA, []string{dirB})
	}
	if state.terminalOnly {
		t.Fatal("forwarding directory launches must not switch existing regular window to terminal-only")
	}
}

func TestWarmMultiDirectoryBatchOpensOneWindowWithTwoTabsAndSeparateOpensSplitWindows(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "batch-a")
	dirB := filepath.Join(root, "batch-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	options := testOptions(t)
	var windows []*State
	nextID := 2
	options.NewLocalTerminalWindow = func(req LocalTerminalLaunch) error {
		winOpts := options
		winOpts.Blank = true
		winOpts.WindowID = nextID
		nextID++
		winOpts.EphemeralTerminalOnly = true
		win := newTestState(t, winOpts)
		closeShells(t, win)
		win.openInitialLocalTerminal(req)
		windows = append(windows, win)
		return nil
	}
	existing := newTestState(t, options)
	defer existing.Close()

	// Same batch of two folders -> one ephemeral window with two tabs.
	existing.openLaunch([]string{dirA, dirB})
	if len(windows) != 1 {
		t.Fatalf("same-batch two directories opened %d windows, want 1", len(windows))
	}
	if got := len(windows[0].sessions); got != 2 {
		t.Fatalf("same-batch window opened %d tabs, want 2", got)
	}
	if !windows[0].terminalOnly || !windows[0].IsEphemeralTerminalOnly() {
		t.Fatalf("batch window must be ephemeral terminal-only")
	}

	// Two independent single-folder actions -> two additional separate ephemeral windows.
	existing.openLaunch([]string{dirA})
	existing.openLaunch([]string{dirB})
	if len(windows) != 3 {
		t.Fatalf("total windows after two independent opens = %d, want 3", len(windows))
	}
	if got := len(windows[1].sessions); got != 1 {
		t.Fatalf("first independent window opened %d tabs, want 1", got)
	}
	if got := len(windows[2].sessions); got != 1 {
		t.Fatalf("second independent window opened %d tabs, want 1", got)
	}
}

func TestOpenLaunchMixedDirectoryAndMarkdownBatch(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "dir-a")
	dirB := filepath.Join(root, "dir-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(root, "guide.md")
	if err := os.WriteFile(doc, []byte("# Guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	options := testOptions(t)
	var openedWindows []*State
	nextID := 2
	options.NewLocalTerminalWindow = func(req LocalTerminalLaunch) error {
		winOpts := options
		winOpts.Blank = true
		winOpts.WindowID = nextID
		nextID++
		winOpts.EphemeralTerminalOnly = true
		win := newTestState(t, winOpts)
		closeShells(t, win)
		win.openInitialLocalTerminal(req)
		openedWindows = append(openedWindows, win)
		return nil
	}
	regular := newTestState(t, options)
	defer regular.Close()

	if !regular.CanShowNotes() {
		t.Fatal("expected regular workbench window to report CanShowNotes()=true")
	}

	regular.openLaunch([]string{dirA, doc, dirB})

	if regular.activeSection != sectionNotes {
		t.Fatalf("regular window activeSection = %v, want sectionNotes", regular.activeSection)
	}
	if len(openedWindows) != 1 {
		t.Fatalf("mixed batch opened %d ephemeral terminal windows, want 1", len(openedWindows))
	}
	if got := len(openedWindows[0].sessions); got != 2 {
		t.Fatalf("ephemeral window opened %d tabs, want 2", got)
	}
	if openedWindows[0].CanShowNotes() {
		t.Fatal("expected ephemeral terminal window to report CanShowNotes()=false")
	}
}

func TestCanShowNotesConcurrentWithTerminalOnlyToggle(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	defer state.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2000 {
			_ = state.CanShowNotes()
		}
	}()
	for i := range 200 {
		state.setTerminalOnly(i%2 == 0)
	}
	<-done
	state.setTerminalOnly(false)
	if !state.CanShowNotes() {
		t.Fatal("expected CanShowNotes()=true after disabling terminalOnly")
	}
}
