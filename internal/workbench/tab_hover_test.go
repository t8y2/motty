package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestWindowTabsSwitchAfterHoverDelay(t *testing.T) {
	state, source, _, _, _ := openSFTPTabFixture(t)
	workspace := state.deck.ActiveWorkspace()
	doc := &fileDocument{owner: state, name: "notes.txt"}
	state.moveDocumentToTab(doc)
	state.openSettings()
	state.activateWorkspace(workspace)

	var driver *app.Driver
	state.options.Now = func() time.Duration {
		if driver == nil {
			return 0
		}
		return driver.Now()
	}
	var err error
	driver, err = app.NewDriver(state.WindowConfig(app.Config{
		Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnWake: state.Wake,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	move := func(id gfx.ID) {
		t.Helper()
		hit := hitOf(t, driver, id)
		if err := driver.Move(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	advance := func(delay time.Duration) {
		t.Helper()
		if err := driver.Advance(delay); err != nil {
			t.Fatal(err)
		}
	}
	assertActive := func(want windowTab) {
		t.Helper()
		if got, _ := state.activeWindowTab(); got != want {
			t.Fatalf("active tab = %+v, want %+v", got, want)
		}
	}
	terminalTab := windowTab{kind: windowTabWorkspace, id: uint32(workspace)}
	move(hitSettingsTab)
	advance(time.Second)
	assertActive(terminalTab)

	state.tabHoverDelayMS = 200
	move(hitSettingsTab)
	advance(100 * time.Millisecond)
	if err := driver.Leave(); err != nil {
		t.Fatal(err)
	}
	advance(100 * time.Millisecond)
	assertActive(terminalTab)

	for _, tab := range []struct {
		hit  gfx.ID
		want windowTab
	}{
		{hitSettingsTab, windowTab{kind: windowTabSettings}},
		{sftpFileTabID(source.ID), windowTab{kind: windowTabFile, id: source.ID}},
		{documentTabID(doc.tabID), windowTab{kind: windowTabDocument, id: doc.tabID}},
		{hitTabList.At(int(workspace)), terminalTab},
	} {
		previous, _ := state.activeWindowTab()
		move(tab.hit)
		advance(199 * time.Millisecond)
		assertActive(previous)
		advance(16 * time.Millisecond)
		assertActive(tab.want)
	}

	// A keyboard shortcut during the delay is deliberate: it must switch tabs
	// and the old hover timer must not take the keyboard back when it expires.
	state.tabHoverDelayMS = 1000
	move(hitSettingsTab)
	advance(100 * time.Millisecond)
	if err := driver.Key(gfx.KeyTab, gfx.ModifierControl); err != nil {
		t.Fatal(err)
	}
	switched, _ := state.activeWindowTab()
	if switched == terminalTab || switched == (windowTab{kind: windowTabSettings}) {
		t.Fatalf("the tab shortcut left %+v active instead of switching to another tab", switched)
	}
	advance(time.Second)
	assertActive(switched)
}
