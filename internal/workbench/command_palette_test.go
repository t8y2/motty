package workbench

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
)

func TestCommandPaletteIdentitiesAreItsOwn(t *testing.T) {
	// The palette's controls and its entries are names in a place of its own, so
	// nothing else answers to them, and an entry the palette cannot list has none.
	for _, id := range []gfx.ID{hitCommandPalette, hitCommandPaletteDismiss, hitCommandPaletteClose, hitCommandPaletteSearch, hitCommandPaletteItems.At(0), hitCommandPaletteItems.At(commandPaletteVisibleRows - 1)} {
		if !tree.Within(id.Scope(), commandPaletteHits) {
			t.Fatalf("identity %s is outside the palette's place", tree.Text(id))
		}
	}
}

// clickCommandPaletteClose paints the open palette and clicks the dialog's close
// button in an event pass, as the window does.
func clickCommandPaletteClose(t testing.TB, state *State) {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	var close gfx.ID
	for _, hit := range canvas.Hits() {
		if hit.Label == "Close dialog" && !hit.ID.IsZero() {
			close = hit.ID
			break
		}
	}
	if close.IsZero() {
		t.Fatal("the palette dialog has no close button")
	}
	canvas.Reset()
	canvas.BeginEventPass(close, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	if state.modal != modalNone {
		t.Fatalf("the close button left modal %d", state.modal)
	}
}

// TestCommandPaletteEventPassTypesAndActivatesARow drives the palette the way
// the window does: the workbench page owns the search field, the event pass of a
// click focuses it, typing filters the page-declared rows, and the event pass of
// a press on a row runs the command.
func TestCommandPaletteEventPassTypesAndActivatesARow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if got := canvas.InitialFocus(); got != hitCommandPaletteSearch {
		t.Fatalf("initial focus = %s, want the palette search", tree.Text(got))
	}
	// The field is the workbench page's: it serves the platform editor, bound to
	// the palette's own text.
	input := state.chrome.windowPage.TextInput(app.TextInputContext{ID: hitCommandPaletteSearch})
	if input == nil || input.Editor != &state.commandPalette.search {
		t.Fatalf("the page does not serve the palette's search field: %+v", input)
	}
	app.TextEvent{Kind: app.TextInsert, Text: "settings"}.Apply(input.Editor)
	state.refreshCommandPalette()
	canvas.Reset()
	state.Paint(&canvas, size)
	row, ok := hitByID(&canvas, hitCommandPaletteItems.At(0))
	if !ok || row.Label != state.messages.NavSettings {
		t.Fatalf("typed row = %+v, ok=%v", row, ok)
	}
	canvas.Reset()
	canvas.BeginEventPass(row.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
	if state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("row activation left modal=%d section=%d", state.modal, state.activeSection)
	}
}

// TestCommandPaletteDismissesFromItsBackdrop presses the window outside the
// dialog, which the page's Dialog reports as a dismissal.
func TestCommandPaletteDismissesFromItsBackdrop(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	var backdrop gfx.ID
	for _, hit := range canvas.Hits() {
		if hit.Backdrop && !hit.ID.IsZero() {
			backdrop = hit.ID
			break
		}
	}
	if backdrop.IsZero() {
		t.Fatal("the palette dialog has no backdrop")
	}
	canvas.Reset()
	canvas.BeginEventPass(backdrop, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	if state.modal != modalNone {
		t.Fatalf("the backdrop left modal %d", state.modal)
	}
}

func TestCommandPaletteFiltersAndExecutesCommands(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	if state.modal != modalCommandPalette || state.EditorFor(hitCommandPaletteSearch) == nil {
		t.Fatal("command palette did not open with a native text editor")
	}
	app.TextEvent{Kind: app.TextInsert, Text: "settings"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if len(state.commandPalette.visible) != 1 {
		t.Fatalf("visible commands = %d", len(state.commandPalette.visible))
	}
	if hit, ok := hitByID(&canvas, hitCommandPaletteItems.At(0)); !ok || hit.Label != state.messages.NavSettings {
		t.Fatalf("settings command hit = %+v, ok=%v", hit, ok)
	}
	result := state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if !result.Handled || state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("execute result=%+v modal=%d section=%d", result, state.modal, state.activeSection)
	}
}

func TestCommandPaletteSearchesSavedHostsAndConnectsInNewTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	host := state.hosts[0]
	before := len(state.deck.Workspaces(nil))
	state.openCommandPalette()
	palette := &state.commandPalette
	target := hitConnectPickList.At(int(host.ID))
	for _, index := range palette.visible {
		if palette.entries[index].target == target {
			t.Fatal("saved host appeared without a search")
		}
	}
	for _, query := range []string{host.Label, host.Address} {
		palette.search = text.Editor{}
		palette.search.Insert(query)
		state.refreshCommandPalette()
		found := false
		for _, index := range palette.visible {
			if palette.entries[index].target == target {
				found = true
			}
		}
		if !found {
			t.Fatalf("search %q did not find saved host", query)
		}
	}
	for row, index := range palette.visible {
		if palette.entries[index].target == target {
			palette.selected = row
			break
		}
	}
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.HostID != host.ID || len(state.deck.Workspaces(nil)) != before+1 || state.modal != modalNone {
		t.Fatalf("connection: session=%+v ok=%v tabs=%d modal=%d", session, ok, len(state.deck.Workspaces(nil)), state.modal)
	}
}

// TestCommandPaletteListsEverySidebarPage guards the promise the sidebar's
// settings row makes: hiding a page takes away only its row, never its way in
// from the command palette. The monitor page once had no entry here, so typing
// its name found nothing.
func TestCommandPaletteListsEverySidebarPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	palette := &state.commandPalette
	for _, page := range sidebarPages {
		label := state.navPageLabel(page.page)
		listed := false
		for _, entry := range palette.entries {
			if entry.target == page.id {
				listed = true
				break
			}
		}
		if !listed {
			t.Fatalf("the command palette does not list the %q page", label)
		}
		// Typing the name the sidebar shows finds the same page here.
		palette.search = text.Editor{}
		app.TextEvent{Kind: app.TextInsert, Text: label}.Apply(state.EditorFor(hitCommandPaletteSearch))
		state.refreshCommandPalette()
		found := false
		for _, index := range palette.visible {
			if palette.entries[index].target == page.id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("typing %q does not find its page", label)
		}
	}
	palette.search = text.Editor{}
	state.refreshCommandPalette()
	state.Click(hitCommandPaletteItems.At(commandPaletteRow(t, state, hitDashboard)))
	if state.modal != modalNone || state.activeSection != sectionDashboard {
		t.Fatalf("the monitor command left modal=%d section=%d", state.modal, state.activeSection)
	}
}

func TestCommandPaletteKeyboardNavigationAndSessionSwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = append(state.sessions,
		Session{ID: 1, Title: "Alpha", restored: true},
		Session{ID: 2, Title: "Beta", restored: true},
	)
	state.activeSessionID = 1
	state.nextSessionID = 3
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "Beta"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	if len(state.commandPalette.visible) != 1 {
		t.Fatalf("visible session commands = %d", len(state.commandPalette.visible))
	}
	result := state.Key(gfx.KeyEvent{Target: hitCommandPaletteItems.At(0), Key: gfx.KeyEnter})
	if !result.Handled || state.activeSessionID != 2 || state.activeSection != sectionTerminal || state.modal != modalNone {
		t.Fatalf("session switch result=%+v active=%d section=%d modal=%d", result, state.activeSessionID, state.activeSection, state.modal)
	}
}

func TestCommandPaletteShortcutOpensFromTerminal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	result := state.Shortcut(gfx.KeyEvent{Text: "p", Modifiers: keymap.Primary | gfx.ModifierShift})
	if !result.Handled || !result.Repaint || result.Focus != hitCommandPaletteSearch || state.modal != modalCommandPalette {
		t.Fatalf("shortcut result=%+v modal=%d", result, state.modal)
	}
}

func TestNewWindowCommandAndShortcutUseTheHostLifecycle(t *testing.T) {
	opened := 0
	options := testOptions(t)
	options.NewWindow = func() error { opened++; return nil }
	state := newTestState(t, options)
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "new window"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	if len(state.commandPalette.visible) != 1 {
		t.Fatalf("visible commands = %d", len(state.commandPalette.visible))
	}
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if opened != 1 {
		t.Fatalf("palette opened %d windows", opened)
	}
	result := state.Shortcut(gfx.KeyEvent{Text: "n", Modifiers: keymap.Primary | gfx.ModifierShift})
	if !result.Handled || opened != 2 {
		t.Fatalf("shortcut result=%+v opened=%d", result, opened)
	}
}

func TestCommandPalettePaintDoesNotAllocateOnceWarm(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "SET"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	if allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}); allocations != 0 {
		t.Fatalf("command palette paint allocations = %v", allocations)
	}
	if _, scheduled := canvas.NextFrame(); scheduled {
		t.Fatal("idle command palette scheduled another frame")
	}
}

func BenchmarkPaintCommandPalette(b *testing.B) {
	state := newTestState(b, testOptions(b))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "set"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

func TestCommandPaletteReachesEntriesBelowTheTenRowsItShows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	// With a session open the palette lists its commands too: more than ten.
	for id := uint32(1); id <= 3; id++ {
		state.sessions = append(state.sessions, Session{ID: id, Title: "Box", restored: true})
	}
	state.activeSessionID, state.nextSessionID = 1, 4
	state.Click(hitCommandPalette)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	total := len(state.commandPalette.visible)
	if total <= commandPaletteVisibleRows {
		t.Fatalf("only %d entries; the test needs more than the %d rows shown", total, commandPaletteVisibleRows)
	}
	last := hitCommandPaletteItems.At(total - 1)
	if _, ok := hitByID(&canvas, hitCommandPaletteItems.At(commandPaletteVisibleRows)); ok {
		t.Fatal("an eleventh row is painted before anything scrolled")
	}
	result := state.Key(gfx.KeyEvent{Target: hitCommandPaletteItems.At(0), Key: gfx.KeyEnd})
	if !result.Handled || result.Focus != last {
		t.Fatalf("End: %+v, want focus on the last visible row %v", result, last)
	}
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, last)
	if !ok || state.commandPalette.selected != total-1 {
		t.Fatalf("after End: last row painted %v, selected %d of %d", ok, state.commandPalette.selected, total)
	}
	if want := state.commandPalette.entries[state.commandPalette.visible[total-1]].label; hit.Label != want {
		t.Fatalf("the last row is %q, want the last entry %q", hit.Label, want)
	}
	// The wheel moves the list back, and a click on a row runs the entry that row shows.
	if r := state.Scroll(gfx.ScrollEvent{DeltaY: -1000, Target: hitCommandPaletteItems.At(0)}); !r.Repaint || state.commandPalette.scroll != 0 {
		t.Fatalf("wheel up: %+v scroll=%g", r, state.commandPalette.scroll)
	}
	state.Scroll(gfx.ScrollEvent{DeltaY: 1000})
	state.Click(last)
	if state.modal != modalNone || state.activeSessionID != 3 {
		t.Fatalf("clicking the last row: modal=%d active session %d, want the last session", state.modal, state.activeSessionID)
	}
}

func TestCommandPalettePointerHoverAndLeaveRetainsSelection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	if state.commandPalette.selected != 0 {
		t.Fatalf("initial selected = %d, want 0", state.commandPalette.selected)
	}
	settingsRow := commandPaletteRow(t, state, hitSettings)

	// Moving pointer over Settings.
	settingsHit := hitCommandPaletteItems.At(settingsRow)
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: settingsHit})
	if !result.Handled || !result.Repaint || state.commandPalette.selected != settingsRow {
		t.Fatalf("hover over settings: result=%+v selected=%d row=%d", result, state.commandPalette.selected, settingsRow)
	}

	// Moving pointer away (e.g. back to search field or outside the list).
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hitCommandPaletteSearch})
	if state.commandPalette.selected != settingsRow {
		t.Fatalf("after pointer leaves, selected = %d, want it to stay on %d", state.commandPalette.selected, settingsRow)
	}

	// Pressing Enter from the search input should execute the selected item (Settings), not item 0 (Hosts).
	res := state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if !res.Handled || state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("enter after hover: res=%+v modal=%d section=%d (want settings)", res, state.modal, state.activeSection)
	}
}

func TestCommandPaletteArrowKeysFromSearchInput(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	settingsRow := commandPaletteRow(t, state, hitSettings)

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	searchHit, ok := hitByID(&canvas, hitCommandPaletteSearch)
	if !ok || !searchHit.NavigationKeys || hitText(&canvas, &searchHit).Placement != nil {
		t.Fatalf("search field hit = %+v, want NavigationKeys=true and Placement=nil", searchHit)
	}

	// Pressing Down from the search box navigates to the next item while keeping focus on the search field.
	result := state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyDown})
	if !result.Handled || !result.Repaint || result.Focus != hitCommandPaletteSearch || state.commandPalette.selected != 1 {
		t.Fatalf("down from search: result=%+v selected=%d", result, state.commandPalette.selected)
	}

	// Pressing Up navigates back to item 0.
	result = state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyUp})
	if !result.Handled || !result.Repaint || result.Focus != hitCommandPaletteSearch || state.commandPalette.selected != 0 {
		t.Fatalf("up from search: result=%+v selected=%d", result, state.commandPalette.selected)
	}

	// Navigate to Settings using down arrows.
	for i := 0; i < settingsRow; i++ {
		state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyDown})
	}
	if state.commandPalette.selected != settingsRow {
		t.Fatalf("after %d down arrows: selected=%d, want %d", settingsRow, state.commandPalette.selected, settingsRow)
	}

	// Press Enter to execute Settings.
	res := state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if !res.Handled || state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("enter after arrow navigation: res=%+v modal=%d section=%d (want settings)", res, state.modal, state.activeSection)
	}
}

func TestCommandPalettePointerDownDoesNotConsumePress(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	settingsRow := commandPaletteRow(t, state, hitSettings)

	// Pointer down on Settings must not be consumed as handled, so click can fire.
	down := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitCommandPaletteItems.At(settingsRow)})
	if down.Handled {
		t.Fatalf("pointer down handled=%v, want false so click can be delivered", down.Handled)
	}

	// Click on Settings executes it.
	state.Click(hitCommandPaletteItems.At(settingsRow))
	if state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("click modal=%d section=%d, want sectionSettings", state.modal, state.activeSection)
	}
}

func TestCommandPaletteDriverRetainsNativeTextEditing(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)

	var nativeInput app.TextInput
	driver, err := app.NewDriver(app.Config{
		Title: "cmd palette driver", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(context.ID); editor != nil {
				nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
				return &nativeInput
			}
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()

	// Type abcdef into the search field.
	if err := driver.Type("abcdef"); err != nil {
		t.Fatal(err)
	}
	if got := state.EditorFor(hitCommandPaletteSearch).String(); got != "abcdef" {
		t.Fatalf("search value = %q, want abcdef", got)
	}

	// Press Home: native editor moves caret to 0.
	if err := driver.Key(gfx.KeyHome, 0); err != nil {
		t.Fatal(err)
	}
	if caret := state.EditorFor(hitCommandPaletteSearch).Selection(); caret != (text.Range{Start: 0, End: 0}) {
		t.Fatalf("after Home: caret = %+v, want 0", caret)
	}

	// Select all and delete to restore full list.
	if _, err := driver.Shortcut('a'); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyBackspace, 0); err != nil {
		t.Fatal(err)
	}
	if got := state.EditorFor(hitCommandPaletteSearch).String(); got != "" {
		t.Fatalf("search value after delete = %q, want empty", got)
	}

	// Press Down: reaches the application to navigate command palette items.
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if state.commandPalette.selected != 1 {
		t.Fatalf("after Down: selected = %d, want 1", state.commandPalette.selected)
	}
}

func TestCommandPaletteTabFocusAndHoverEnterExecutesHoveredChoice(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	if state.commandPalette.selected != 0 {
		t.Fatalf("initial selected = %d, want 0", state.commandPalette.selected)
	}

	firstItem := hitCommandPaletteItems.At(0)
	settingsRow := commandPaletteRow(t, state, hitSettings)
	settingsHit := hitCommandPaletteItems.At(settingsRow)

	// Hover pointer over Settings.
	hoverRes := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: settingsHit})
	if !hoverRes.Handled || state.commandPalette.selected != settingsRow {
		t.Fatalf("hover over settings: result=%+v selected=%d row=%d", hoverRes, state.commandPalette.selected, settingsRow)
	}

	// Paint canvas with focus still on item 0 (as when Tab focused it).
	var canvas gfx.Canvas
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, firstItem, true)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	// Enter with target=firstItem must execute the hovered item (Settings, 5), not item 0.
	enterRes := state.Key(gfx.KeyEvent{Target: firstItem, Key: gfx.KeyEnter})
	if !enterRes.Handled || state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("enter after hover: enterRes=%+v modal=%d section=%d (want settings)", enterRes, state.modal, state.activeSection)
	}
}

func TestCommandPaletteMoveWheelRepaintEnterOnLongList(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for id := uint32(1); id <= 5; id++ {
		state.sessions = append(state.sessions, Session{ID: id, Title: fmt.Sprintf("Server %d", id), restored: true})
	}
	state.activeSessionID, state.nextSessionID = 1, 6
	state.Click(hitCommandPalette)
	settingsRow := commandPaletteRow(t, state, hitSettings)
	scrollRows := settingsRow - 2

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if len(state.commandPalette.visible) <= commandPaletteVisibleRows {
		t.Fatalf("entries = %d, want > %d", len(state.commandPalette.visible), commandPaletteVisibleRows)
	}

	// 1. Move: pointer hovers over slot 2
	slot2 := hitCommandPaletteItems.At(2)
	moveRes := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: slot2})
	if !moveRes.Handled || state.commandPalette.selected != 2 {
		t.Fatalf("move: result=%+v selected=%d, want 2", moveRes, state.commandPalette.selected)
	}

	// 2. Scroll Settings under the pointer, which stays over slot 2.
	scrollRes := state.Scroll(gfx.ScrollEvent{DeltaY: float32(34 * scrollRows), Target: slot2, X: state.commandPalette.listRect.X + 10, Y: state.commandPalette.listRect.Y + 2*34 + 15})
	if !scrollRes.Handled || !scrollRes.Repaint {
		t.Fatalf("scroll: result=%+v", scrollRes)
	}
	if state.commandPalette.scroll != float32(34*scrollRows) {
		t.Fatalf("after scroll: scroll=%g, want %d", state.commandPalette.scroll, 34*scrollRows)
	}
	wantSelected := settingsRow
	if state.commandPalette.selected != wantSelected {
		t.Fatalf("after wheel: selected=%d, want %d", state.commandPalette.selected, wantSelected)
	}

	// 3. Repaint
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	// 4. Enter executes Settings, the row under the pointer.
	keyRes := state.Key(gfx.KeyEvent{Target: slot2, Key: gfx.KeyEnter})
	if !keyRes.Handled || state.modal != modalNone || state.activeSection != sectionSettings {
		t.Fatalf("enter: res=%+v modal=%d section=%d", keyRes, state.modal, state.activeSection)
	}
}

// TestCommandPaletteOffersPaneMaximizeOnlyInASplit covers the single-pane case:
// setPaneMaximized is a no-op there, so the palette must not offer a command
// that silently does nothing.
func TestCommandPaletteOffersPaneMaximizeOnlyInASplit(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.rebuildCommandPalette()
	if paletteLists(state, state.messages.PaneMaximizeToggle) {
		t.Fatal("a single pane offered pane maximize")
	}
	state.Click(hitPaneSplitHorizontal)
	state.rebuildCommandPalette()
	if !paletteLists(state, state.messages.PaneMaximizeToggle) {
		t.Fatal("a split did not offer pane maximize")
	}
}

func paletteLists(state *State, label string) bool {
	for _, entry := range state.commandPalette.entries {
		if entry.label == label {
			return true
		}
	}
	return false
}

func commandPaletteRow(t testing.TB, state *State, target gfx.ID) int {
	t.Helper()
	for row, index := range state.commandPalette.visible {
		if state.commandPalette.entries[index].target == target {
			return row
		}
	}
	t.Fatalf("command palette target %d is not listed", target)
	return -1
}

func setCommandPaletteQuery(state *State, query string) []string {
	state.commandPalette.search = text.Editor{}
	if query != "" {
		app.TextEvent{Kind: app.TextInsert, Text: query}.Apply(state.EditorFor(hitCommandPaletteSearch))
	}
	state.refreshCommandPalette()
	primaries := make([]string, 0, len(state.commandPalette.visible))
	for _, index := range state.commandPalette.visible {
		entry := &state.commandPalette.entries[index]
		name := entry.primary
		if name == "" {
			name = entry.label
		}
		primaries = append(primaries, name)
	}
	return primaries
}

func TestCommandPaletteFuzzyAndAcronymMatching(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = append(state.sessions,
		Session{ID: 1, Title: "Prod-Web", restored: true},
		Session{ID: 2, Title: "Dev-API", restored: true},
	)
	state.activeSessionID, state.nextSessionID = 1, 3
	state.snippets.list = []snippet{
		{Name: "deploy production", Command: "echo deploy"},
		{Name: "delete pod", Command: "kubectl delete pod"},
		{Name: "dp", Command: "kubectl get ns"},
		{Name: "delete-pod", Command: "kubectl delete pod -l app=web"},
		{Name: "delete_pod", Command: "kubectl delete pod -l app=api"},
		{Name: "deletePod", Command: "kubectl delete pod -l app=job"},
		{Name: "restart nginx", Command: "systemctl restart nginx"},
		{Name: "rollout status", Group: "dp-ops", Command: "kubectl rollout status"},
		{Name: "inspect cluster", Command: "echo dp-check"},
	}

	// Verify both Command Palette and Snippet Picker share fuzzy + acronym ranking.
	state.openCommandPalette()

	// Built-in commands and open sessions also support acronym / subsequence matching.
	if got := setCommandPaletteQuery(state, "stgs"); len(got) == 0 || state.commandPalette.entries[state.commandPalette.visible[0]].target != hitSettings {
		t.Fatalf(`query "stgs" = %v; want Settings first`, got)
	}
	if got := setCommandPaletteQuery(state, "pw"); !slices.Contains(got, "Prod-Web") {
		t.Fatalf(`query "pw" did not match session "Prod-Web" in %v`, got)
	}

	// Wrapper prefixes ("Snippet: ") must not trigger false-positive acronym hits.
	if got := setCommandPaletteQuery(state, "snp"); slices.Contains(got, "delete pod") {
		t.Fatalf(`query "snp" spuriously matched snippet via wrapper prefix: %v`, got)
	}

	// Exact match ranks above shorter/higher-scoring boundary match ("delete pod"),
	// which ranks above "deploy production", above detail match, above command body.
	dpUpper := setCommandPaletteQuery(state, "DP")
	dpLower := setCommandPaletteQuery(state, "dp")
	if !slices.Equal(dpLower, dpUpper) {
		t.Fatalf(`case sensitivity mismatch: "dp"=%v vs "DP"=%v`, dpLower, dpUpper)
	}
	wantEntries := []string{
		"dp",
		"delete pod",
		"delete-pod",
		"delete_pod",
		"deletePod",
		"deploy production",
		"rollout status",
		"inspect cluster",
	}
	for _, want := range wantEntries {
		if !slices.Contains(dpLower, want) {
			t.Fatalf(`query "dp" missed %q in %v`, want, dpLower)
		}
	}
	assertBefore := func(results []string, first, second string) {
		t.Helper()
		i, j := slices.Index(results, first), slices.Index(results, second)
		if i < 0 || j < 0 || i >= j {
			t.Fatalf("expected %q before %q in %v", first, second, results)
		}
	}
	assertBefore(dpLower, "dp", "delete pod")
	assertBefore(dpLower, "delete pod", "deploy production")
	assertBefore(dpLower, "deploy production", "rollout status")
	assertBefore(dpLower, "rollout status", "inspect cluster")

	// Subsequence / acronym / space-tolerant queries from issue #1408.
	for _, q := range []string{"do", "del pod", "dlepo", "dpo"} {
		got := setCommandPaletteQuery(state, q)
		if !slices.Contains(got, "delete pod") {
			t.Fatalf("query %q did not match %q in %v", q, "delete pod", got)
		}
	}
	if got := setCommandPaletteQuery(state, "rn"); !slices.Contains(got, "restart nginx") {
		t.Fatalf(`query "rn" did not match "restart nginx" in %v`, got)
	}

	// Snippet picker preserves the exact same fuzzy matching and ranking rules.
	state.openSnippetPicker()
	pickerResults := setCommandPaletteQuery(state, "dp")
	assertBefore(pickerResults, "dp", "delete pod")
	assertBefore(pickerResults, "delete pod", "deploy production")
	assertBefore(pickerResults, "deploy production", "rollout status")
	assertBefore(pickerResults, "rollout status", "inspect cluster")
	if got := setCommandPaletteQuery(state, "rn"); !slices.Contains(got, "restart nginx") {
		t.Fatalf(`snippet picker query "rn" did not match "restart nginx" in %v`, got)
	}
}

// TestCommandPaletteOffersANewHostForATypedTarget guards the fallback a typed
// address gets when nothing else answers the search: choosing it opens the New
// Host form on that endpoint instead of an empty one.
func TestCommandPaletteOffersANewHostForATypedTarget(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "10.2.3.4:2202"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	if got := len(state.commandPalette.visible); got != 1 {
		t.Fatalf("visible rows = %d, want the new-host fallback alone", got)
	}
	entry := state.commandPalette.entries[state.commandPalette.visible[0]]
	if want := state.messages.NewHost + " 10.2.3.4:2202"; !entry.newHost || entry.label != want {
		t.Fatalf("fallback row = %+v, want %q", entry, want)
	}
	result := state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if !result.Handled || state.modal != modalNewHost || state.commandPalette.rawQuery != "" {
		t.Fatalf("choosing the fallback: %+v modal=%d query=%q", result, state.modal, state.commandPalette.rawQuery)
	}
	if got := state.editor.value(fieldAddress); got != "10.2.3.4" {
		t.Fatalf("address = %q, want the typed target", got)
	}
	if got := state.editor.value(fieldPort); got != "2202" {
		t.Fatalf("port = %q, want the typed port", got)
	}
	if state.editor.protocol != protocolSSH {
		t.Fatalf("protocol = %v, want SSH", state.editor.protocol)
	}
}

// TestCommandPaletteNewHostFallbackCarriesTheTypedLogin keeps the login a typed
// target names with the address, as typing it in the host page's own search box
// would.
func TestCommandPaletteNewHostFallbackCarriesTheTypedLogin(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "admin@10.2.3.4:2222"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if state.modal != modalNewHost {
		t.Fatalf("modal = %d, want the New Host form", state.modal)
	}
	if got := state.editor.value(fieldUser); got != "admin" {
		t.Fatalf("user = %q, want the typed login", got)
	}
	if got := state.editor.value(fieldPort); got != "2222" {
		t.Fatalf("port = %q, want the typed port", got)
	}
}

// TestCommandPaletteNewHostFallbackYieldsToASavedHost keeps the row off text
// that already names a saved endpoint: that text means the host, not a new one.
func TestCommandPaletteNewHostFallbackYieldsToASavedHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts = append(state.hosts, Host{ID: 99, Label: "prod", Address: "10.2.3.4", Port: 2202, Protocol: protocolSSH})
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "10.2.3.4:2202"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	if state.commandPalette.fallbackShown {
		t.Fatal("new host fallback was shown for a saved endpoint")
	}
	if got := len(state.commandPalette.visible); got != 1 {
		t.Fatalf("visible rows = %d, want 1 saved host row", got)
	}
	entry := state.commandPalette.entries[state.commandPalette.visible[0]]
	if entry.newHost || entry.target != hitConnectPickList.At(99) {
		t.Fatalf("visible entry = %+v, want saved host connect entry", entry)
	}
	// A scheme-qualified query that matches no saved host row still yields to the
	// saved endpoint rather than offering a New Host fallback.
	setCommandPaletteQuery(state, "ssh://10.2.3.4:2202")
	if state.commandPalette.fallbackShown || len(state.commandPalette.visible) != 0 {
		t.Fatalf("scheme query fallbackShown=%v visible=%d, want false/0", state.commandPalette.fallbackShown, len(state.commandPalette.visible))
	}
}

// TestCommandPaletteNewHostFallbackLeavesTheNextSearchAlone keeps the row out of
// the entries the list owns: a new query must not inherit it, and the command
// it was hiding must answer again.
func TestCommandPaletteNewHostFallbackLeavesTheNextSearchAlone(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "10.2.3.4:2202"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if !state.commandPalette.fallbackShown {
		t.Fatal("the fallback row did not survive a paint of the same search")
	}
	state.commandPalette.search = text.Editor{}
	app.TextEvent{Kind: app.TextInsert, Text: "settings"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	found := false
	for _, index := range state.commandPalette.visible {
		entry := &state.commandPalette.entries[index]
		if entry.newHost {
			t.Fatal("the fallback row outlived the address that offered it")
		}
		if entry.label == state.messages.NavSettings {
			found = true
		}
	}
	if !found {
		t.Fatalf("typing %q did not find its command after the fallback", "settings")
	}
}

// TestCommandPaletteNewHostFallbackCarriesTheNamedProtocol keeps the protocol a
// typed target named: a Telnet address must not open as an SSH host.
func TestCommandPaletteNewHostFallbackCarriesTheNamedProtocol(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitCommandPalette)
	app.TextEvent{Kind: app.TextInsert, Text: "telnet 10.2.3.4 2323"}.Apply(state.EditorFor(hitCommandPaletteSearch))
	state.refreshCommandPalette()
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if state.modal != modalNewHost || state.editor.protocol != protocolTelnet {
		t.Fatalf("modal=%d protocol=%d, want the Telnet host form", state.modal, state.editor.protocol)
	}
	if got := state.editor.value(fieldPort); got != "2323" {
		t.Fatalf("port = %q, want the typed port", got)
	}
}
