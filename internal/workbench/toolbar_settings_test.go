package workbench

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The toolbar's tools button opens the panel the sidebar names after containers
// and processes both, so the customization list says the same of it.
func TestToolbarToolsPanelEntryWearsTheSidebarsName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if got, want := state.toolbarLabel(hitContainerToolsOpen), state.messages.Tools.RemoteContainersMenu; got != want {
		t.Fatalf("containers entry = %q, want %q", got, want)
	}
	if got, want := state.toolbarLabel(hitProcessToolsOpen), state.messages.Tools.RemoteProcessesMenu; got != want {
		t.Fatalf("processes entry = %q, want %q", got, want)
	}
}

func TestToolbarDefaultsAndAllOffSurvivePersistence(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if state.toolbars.snapshot() != nil {
		t.Fatal("untouched toolbars should retain the existing defaults")
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		for _, entry := range state.toolbars.entries(group) {
			want := !(group == toolbarTerminal && entry.Key == "latency" || group == toolbarWindow && entry.Key == "app-navigation")
			if entry.Enabled != want {
				t.Fatalf("default entry %q enabled=%v, want %v", entry.Key, entry.Enabled, want)
			}
		}
		state.openToolbarSettings(group)
		state.clickToolbarSettings(hitToolbarDisableAll)
	}
	want := state.toolbars.sharedSnapshot(state.terminalToolbarPosition, state.terminalToolbarSize)
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var decoded savedToolbars
	if err = json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	var prefs toolbarPreferences
	prefs.restore(&decoded)
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		if len(prefs.entries(group)) != len(toolbarCatalog[group]) {
			t.Fatal("all-off was confused with an absent/default setting")
		}
		for _, entry := range prefs.entries(group) {
			if entry.Enabled {
				t.Fatal("restart restored a disabled entry")
			}
		}
	}
	got, _, err := loadState(state.options.StatePath)
	if err != nil || !reflect.DeepEqual(got.Toolbars, want) {
		t.Fatalf("disk round trip: %+v %v", got.Toolbars, err)
	}
	state.toolbars.customize(toolbarWindow)[0].Enabled = true
	if want.Window[0].Enabled {
		t.Fatal("saved snapshots alias the live editable order")
	}
}

func TestToolbarRestoreIgnoresUnknownAndDuplicateKeys(t *testing.T) {
	entries := normalizeToolbar(toolbarWindow, []toolbarEntry{{Key: "settings", Enabled: false}, {Key: "settings", Enabled: true}, {Key: "removed-entry", Enabled: true}})
	if len(entries) != len(toolbarCatalog[toolbarWindow]) || entries[0] != (toolbarEntry{Key: "app-navigation"}) || entries[1] != (toolbarEntry{Key: "settings"}) {
		t.Fatal("invalid entries changed a known preference")
	}
	for _, entry := range entries[2:] {
		if !entry.Enabled {
			t.Fatal("new/missing entries should follow current defaults")
		}
	}
}

func TestToolbarRestoreReturnsTheLatencyReadoutToTheRailTop(t *testing.T) {
	entries := normalizeToolbar(toolbarTerminal, []toolbarEntry{{Key: "notes", Enabled: true}, {Key: "files", Enabled: false}})
	if len(entries) != len(toolbarCatalog[toolbarTerminal]) || entries[0].Key != "latency" || entries[0].Enabled {
		t.Fatalf("migrated terminal layout = %+v", entries)
	}

	// A saved dock keeps the side the user's own terminal tools use.
	var prefs toolbarPreferences
	prefs.restore(&savedToolbars{
		Terminal: []toolbarEntry{{Key: "notes", Enabled: true}},
		Dock:     []toolbarDockEntry{{toolbarTerminal, "notes", toolbarDockLeftBottom}},
	})
	if prefs.layouts[toolbarTerminal][0].Key != "latency" {
		t.Fatalf("layout did not lead with the readout: %+v", prefs.layouts[toolbarTerminal])
	}
	first := prefs.dock[0]
	if first.Group != toolbarTerminal || first.Key != "latency" || first.Zone != toolbarDockLeftTop {
		t.Fatalf("migrated dock = %+v", prefs.dock)
	}
}

func TestToolbarOrderAndResetAreRestoredByANewState(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		state.openToolbarSettings(group)
		first := state.toolbars.entries(group)[0].Key
		state.clickToolbarSettings(hitToolbarToggles.At(toolbarEntryIndex(group, first)))
		state.moveToolbarEntry(0, len(toolbarCatalog[group]))
	}
	want := state.toolbars.snapshot()
	reopened := newTestState(t, options)
	if !reflect.DeepEqual(reopened.toolbars.snapshot(), want) {
		t.Fatal("starting a new state did not restore the saved order and hidden entries")
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		reopened.openToolbarSettings(group)
		reopened.clickToolbarSettings(hitToolbarReset)
	}
	reset := newTestState(t, options)
	if reset.toolbars.snapshot() != nil {
		t.Fatal("reset was not persisted as current defaults")
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		if !slices.Equal(reset.toolbars.entries(group), toolbarDefaults[group]) {
			t.Fatal("a restart after reset kept a custom order or hidden entry")
		}
	}
}

func TestToolbarAllOffHidesOnlyEntriesAndResetRestoresThem(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	// Older versions allowed hiding the title controls through toolbar settings.
	state.toolbars.restore(&savedToolbars{SFTP: []toolbarEntry{
		{Key: "panel-side", Enabled: false}, {Key: "close", Enabled: false},
	}})
	for _, entry := range state.toolbars.entries(toolbarSFTP) {
		if entry.Key == "panel-side" || entry.Key == "close" {
			t.Fatal("panel title controls remain in toolbar customization")
		}
	}
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitWindowSettings); !ok {
		t.Fatal("window toolbar fixture was not shown")
	}
	if _, ok := hitByID(&canvas, contextID(hitSFTPRefresh)); !ok {
		t.Fatal("SFTP toolbar fixture was not shown")
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		state.openToolbarSettings(group)
		state.clickToolbarSettings(hitToolbarDisableAll)
	}
	state.closeModal()
	canvas.Reset()
	state.Paint(&canvas, size)
	for group, catalog := range toolbarCatalog {
		for _, spec := range catalog {
			id := spec.id
			if toolbarGroup(group) == toolbarSFTP {
				id = contextID(id)
			}
			if _, ok := hitByID(&canvas, id); ok {
				t.Fatalf("hidden toolbar entry %s is still interactive", spec.key)
			}
		}
	}
	if _, ok := hitByID(&canvas, contextID(hitSFTPUp)); !ok {
		t.Fatal("configuring the header removed path navigation")
	}
	for _, id := range []gfx.ID{hitSFTPClose} {
		if _, ok := hitByID(&canvas, contextID(id)); !ok {
			t.Fatal("toolbar visibility hid a panel title control")
		}
		if sftpToolbarMenuSource(id) {
			t.Fatal("a panel title control still offers toolbar customization")
		}
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		state.openToolbarSettings(group)
		state.clickToolbarSettings(hitToolbarReset)
	}
	state.closeModal()
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitWindowSettings); !ok {
		t.Fatal("reset did not restore the window entry")
	}
	if _, ok := hitByID(&canvas, contextID(hitSFTPRefresh)); !ok {
		t.Fatal("reset did not restore the SFTP entry")
	}
}

func TestToolbarCustomOrderAppearsInTheThreeRealToolbars(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		slices.Reverse(state.toolbars.customize(group))
	}
	state.save()
	saved, _, err := loadState(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	state.toolbars.restore(saved.Toolbars)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, pair := range []struct {
		first, second gfx.ID
		horizontal    bool
	}{
		{hitWindowSettings, hitTransferCenter, true},
		{hitSFTPOpen, hitConnExport, false},
		{contextID(hitSFTPFollowToggle), contextID(hitSFTPUpload), true},
	} {
		first, firstOK := hitByID(&canvas, pair.first)
		second, secondOK := hitByID(&canvas, pair.second)
		wrongOrder := first.Bounds.Y >= second.Bounds.Y
		if pair.horizontal {
			wrongOrder = first.Bounds.X >= second.Bounds.X
		}
		if !firstOK || !secondOK || wrongOrder {
			t.Fatalf("saved order was not applied: %+v %+v", first, second)
		}
	}
	if hit, ok := hitByID(&canvas, hitBroadcast); ok && !hit.Disabled {
		t.Fatal("customizing the toolbar enabled a broadcast there is nobody to send to")
	}
	if hit, ok := hitByID(&canvas, hitTerminalRecordingExport); !ok || !hit.Disabled {
		t.Fatal("reordering enabled an unavailable recording export")
	}
}

func TestTerminalToolbarDefaultOrderMatchesTheRail(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var got []string
	for _, entry := range state.toolbars.entries(toolbarTerminal) {
		if entry.Enabled {
			got = append(got, entry.Key)
		}
	}
	want := []string{
		"notes", "close-pane", "broadcast", "snippets",
		"split-horizontal", "split-vertical",
		"record", "export-recording", "save-output", "encoding", "export-log",
		"resources", "files", "screen-mirror", "local-proxy", "file-transfer", "containers", "processes", "remote-logs", "mux",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("terminal toolbar order = %v, want %v", got, want)
	}
}

func TestToolbarSettingsPaintReusesItsLabelsAndRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var canvas gfx.Canvas
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		state.openToolbarSettings(group)
		paint := func() {
			canvas.Reset()
			state.Paint(&canvas, gfx.Size{Width: 1200, Height: 900})
		}
		paint()
		if allocations := testing.AllocsPerRun(100, paint); allocations != 0 {
			t.Fatalf("toolbar group %d paint allocated %v times", group, allocations)
		}
	}
}

// Hiding and showing window entries changes how much room the tabs get, so the
// geometry cached for the old button count must not outlive the change.
func TestWindowToolbarChangesRelayoutTheTabStrip(t *testing.T) {
	state, _ := manyTabs(t, 30)
	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	paint := func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	// Hide every window entry, then paint so the bar caches the room it has with
	// no trailing buttons.
	state.openToolbarSettings(toolbarWindow)
	state.clickToolbarSettings(hitToolbarDisableAll)
	state.closeModal()
	paint()

	// Show them again without resizing: the tabs and the new-tab button must give
	// the room back instead of keeping the cached, wider area.
	state.openToolbarSettings(toolbarWindow)
	state.clickToolbarSettings(hitToolbarEnableAll)
	state.closeModal()
	paint()

	first, ok := hitByID(&canvas, hitTransferCenter)
	if !ok {
		t.Fatal("the first window entry is not painted after enabling it")
	}
	plus, ok := hitByID(&canvas, hitNewTab)
	if !ok {
		t.Fatal("the new-tab button is not painted")
	}
	if plus.Bounds.X+plus.Bounds.Width > first.Bounds.X {
		t.Fatalf("the new-tab button %+v runs under the enabled buttons from %+v", plus.Bounds, first.Bounds)
	}
	for _, tab := range state.workspaceTabs {
		if hit, ok := hitByID(&canvas, hitTabList.At(int(tab.ID))); ok && hit.Bounds.X+hit.Bounds.Width > first.Bounds.X {
			t.Fatalf("tab %d (%+v) runs under the enabled buttons from %+v", tab.ID, hit.Bounds, first.Bounds)
		}
	}
}

// Issue #1854: changing where a tool lives must not move it in the customize
// list, or the reader cannot find the tool they just moved.
func TestChangingAToolZoneKeepsTheCustomizeOrder(t *testing.T) {
	options := testOptions(t)
	for group := toolbarWindow; group <= toolbarTerminal; group++ {
		state := newTestState(t, options)
		state.openToolbarSettings(group)
		before := slices.Clone(state.toolbars.entries(group))
		moved := before[2].Key
		was := state.toolbarDockZoneFor(group, moved)
		state.moveToolbarDockTool(toolbarSpecID(group, moved), nextToolbarZone(was), gfx.ID{}, false)
		if got := state.toolbarDockZoneFor(group, moved); got == was {
			t.Fatalf("group %d: %q stayed in zone %s", group, moved, got)
		}
		after := state.toolbars.entries(group)
		if len(after) != len(before) {
			t.Fatalf("group %d: the list changed size from %d to %d", group, len(before), len(after))
		}
		for i := range before {
			if before[i].Key != after[i].Key {
				t.Fatalf("group %d: moving %q reordered the list at row %d: got %q, want %q", group, moved, i, after[i].Key, before[i].Key)
			}
		}
		reopened := newTestState(t, options)
		if got, want := reopened.toolbars.entries(group), after; len(got) != len(want) {
			t.Fatalf("group %d: reopened list has %d entries, want %d", group, len(got), len(want))
		} else {
			for i := range want {
				if got[i].Key != want[i].Key {
					t.Fatalf("group %d: reopened list reordered at row %d: got %q, want %q", group, i, got[i].Key, want[i].Key)
				}
			}
		}
	}
}

// #1854: a plain placement leaves the list alone, and a later drag moves only
// the dragged tool instead of carrying the earlier placement's other rows along.
func TestDraggingAToolAfterAPlacementKeepsTheOtherRows(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	group := toolbarTerminal
	state.openToolbarSettings(group)
	before := slices.Clone(state.toolbars.entries(group))
	if len(before) < 4 {
		t.Skipf("the terminal group has only %d entries", len(before))
	}
	state.moveToolbarDockTool(toolbarSpecID(group, before[1].Key), nextToolbarZone(state.toolbarDockZoneFor(group, before[1].Key)), gfx.ID{}, false)
	if got := state.toolbars.entries(group); !sameToolbarKeys(got, before) {
		t.Fatalf("a plain placement reordered the list: got %v, want %v", toolbarKeys(got), toolbarKeys(before))
	}

	dragged := before[2].Key
	zone := state.defaultToolbarDockZoneFor(group, dragged)
	for _, other := range toolbarDockZones {
		if other != zone {
			zone = other
			break
		}
	}
	var id gfx.ID
	for _, spec := range toolbarCatalog[group] {
		if spec.key == dragged {
			id = spec.id
		}
	}
	state.moveToolbarDockTool(id, zone, gfx.ID{}, true)

	after := state.toolbars.entries(group)
	if len(after) != len(before) {
		t.Fatalf("the list changed size from %d to %d", len(before), len(after))
	}
	if got, want := toolbarKeysWithout(after, dragged), toolbarKeysWithout(before, dragged); !slices.Equal(got, want) {
		t.Fatalf("dragging %q moved other rows: got %v, want %v", dragged, got, want)
	}
}

// nextToolbarZone is a zone other than zone, for a test that moves a tool.
func nextToolbarZone(zone toolbarDockZone) toolbarDockZone {
	if zone == toolbarDockLeftTop {
		return toolbarDockSideTop
	}
	return toolbarDockLeftTop
}

func toolbarKeys(entries []toolbarEntry) []string {
	keys := make([]string, len(entries))
	for i, entry := range entries {
		keys[i] = entry.Key
	}
	return keys
}

func sameToolbarKeys(got, want []toolbarEntry) bool {
	return slices.Equal(toolbarKeys(got), toolbarKeys(want))
}

// toolbarKeysWithout drops one key, to compare the rows a drag must leave alone.
func toolbarKeysWithout(entries []toolbarEntry, skip string) []string {
	keys := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Key != skip {
			keys = append(keys, entry.Key)
		}
	}
	return keys
}

// #1854: a zone holds rows from more than one group, so a plain placement must
// read neighbours from the tool's own list only. Comparing a terminal row's
// place in the terminal list with a window row's place in the window list would
// slot the tool against numbers that mean nothing to each other.
func TestAPlacementReadsNeighboursFromItsOwnGroup(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openToolbarSettings(toolbarTerminal)
	before := slices.Clone(state.toolbars.entries(toolbarTerminal))
	moved := before[len(before)-1].Key
	state.moveToolbarDockTool(toolbarSpecID(toolbarTerminal, moved), toolbarDockSideTop, gfx.ID{}, false)

	if got := state.toolbars.entries(toolbarTerminal); !sameToolbarKeys(got, before) {
		t.Fatalf("a placement reordered the terminal list: got %v, want %v", toolbarKeys(got), toolbarKeys(before))
	}
	// The terminal rows in the zone must appear in list order, whatever other
	// groups' rows share the zone.
	rankOf := func(key string) int { return state.toolbarEntryRank(toolbarTerminal, key) }
	previous := -1
	for _, placed := range state.toolbars.dock {
		if placed.Group != toolbarTerminal || placed.Zone != toolbarDockSideTop {
			continue
		}
		rank := rankOf(placed.Key)
		if rank < previous {
			t.Fatalf("terminal rows in %s are out of list order: %q has rank %d after rank %d", toolbarDockSideTop, placed.Key, rank, previous)
		}
		previous = rank
	}
}

func toolbarSpecID(group toolbarGroup, key string) gfx.ID {
	for _, spec := range toolbarCatalog[group] {
		if spec.key == key {
			return spec.id
		}
	}
	return gfx.ID{}
}

// #1854: a drag reorders the customize list only against the rows of its own
// group on the rail it lands on. Dropped where none of them are, the tool keeps
// its row; dropped before another group's tool, it still lines up with its own
// neighbours, so every rail keeps showing its rows in list order.
func TestDraggingAToolKeepsEveryRailInListOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	group := toolbarTerminal
	state.ensureToolbarDock()
	before := slices.Clone(state.toolbars.entries(group))
	if len(before) < 3 {
		t.Skipf("the terminal group has only %d entries", len(before))
	}

	// A rail holding no terminal row: the drop says nothing about the list.
	var empty toolbarDockZone
	for _, zone := range toolbarDockZones {
		if !slices.ContainsFunc(state.toolbars.dock, func(placed toolbarDockEntry) bool {
			return placed.Zone == zone && placed.Group == group
		}) {
			empty = zone
			break
		}
	}
	if empty == "" {
		t.Skip("every rail holds a terminal row")
	}
	first := before[0].Key
	state.moveToolbarDockTool(toolbarSpecID(group, first), empty, gfx.ID{}, true)
	if got := state.toolbars.entries(group); !sameToolbarKeys(got, before) {
		t.Fatalf("a drop onto a rail without terminal rows reordered the list: got %v, want %v", toolbarKeys(got), toolbarKeys(before))
	}
	assertRailsFollowLists(t, state)

	// The end of that rail, after the tool just placed there: the list follows.
	last := before[len(before)-1].Key
	state.moveToolbarDockTool(toolbarSpecID(group, last), empty, gfx.ID{}, true)
	assertRailsFollowLists(t, state)
	entries := state.toolbars.entries(group)
	if state.toolbarEntryRank(group, last) != state.toolbarEntryRank(group, first)+1 {
		t.Fatalf("a drop after %q did not follow it in the list: %v", first, toolbarKeys(entries))
	}

	// Before a window tool sharing the rail: only terminal rows anchor.
	state.moveToolbarDockTool(hitTheme, empty, gfx.ID{}, true)
	middle := before[1].Key
	state.moveToolbarDockTool(toolbarSpecID(group, middle), empty, hitTheme, true)
	assertRailsFollowLists(t, state)
}

func assertRailsFollowLists(t *testing.T, state *State) {
	t.Helper()
	for _, zone := range toolbarDockZones {
		for group := toolbarWindow; group <= toolbarTerminal; group++ {
			previous := -1
			for _, placed := range state.toolbars.dock {
				if placed.Zone != zone || placed.Group != group {
					continue
				}
				rank := state.toolbarEntryRank(group, placed.Key)
				if rank < previous {
					t.Fatalf("group %d on %s: %q (row %d) comes after row %d; list %v", group, zone, placed.Key, rank, previous, toolbarKeys(state.toolbars.entries(group)))
				}
				previous = rank
			}
		}
	}
}

// Issue #1868: the Files tools start in the top bar with the window's other
// ways in, and the panel they open stays at its default side. A tool the reader
// put in a rail still follows the toolbar position to the side opposite the
// session's tools.
func TestFilesToolsStartInTheTopBarAndFollowTheToolbarPositionInARail(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, key := range []string{"files", "file-transfer"} {
		if got := state.toolbarDockZoneFor(toolbarTerminal, key); got != toolbarDockTop {
			t.Fatalf("%s starts in %s, want the top bar", key, got)
		}
	}
	if !state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the files panel left its default side")
	}
	state.moveToolbarDockTool(toolbarSpecID(toolbarTerminal, "files"), toolbarDockLeftTop, gfx.ID{}, false)
	state.setTerminalToolbarPosition(terminalToolbarLeft)
	if got := state.toolbarDockZoneFor(toolbarTerminal, "files"); got != toolbarDockSideTop {
		t.Fatalf("files in a rail is in %s with the session's tools at the left, want the right rail", got)
	}
}
