package workbench

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
)

// chooseNewHostType picks a connection type in the host dialog's sidebar or
// narrow chooser, as a click on its item does.
func chooseNewHostType(state *State, kind hostConnectionType) {
	state.Click(hitHostTypeChoice.At(int(kind)))
}

// The New Host button opens directly on the live SSH form with the grouped
// connection-type sidebar beside it on desktop-width windows so SSH/RDP users
// need no extra modal step.
func TestNewHostDialogOpensSplitSidebarDirectlyOnSSH(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	if state.modal != modalNewHost || state.editor.choosingType {
		t.Fatalf("New Host opened modal=%v choosingType=%v", state.modal, state.editor.choosingType)
	}
	if state.editor.connectionType() != connectionSSH {
		t.Fatalf("default connection type = %v, want SSH", state.editor.connectionType())
	}
	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); !ok {
		t.Fatal("the SSH form was not painted immediately")
	}
	if _, ok := hitByID(canvas, hitHostTypeSearch); !ok {
		t.Fatal("the sidebar search field was not painted")
	}
	if slices.Contains(texts, state.messages.HostTypes.GroupDesktop) || slices.Contains(texts, "3389") {
		t.Fatal("the sidebar still shows a group title or port badge")
	}
	for _, spec := range hostTypeCatalog {
		kind := spec.kind
		if kind == connectionWSL && runtime.GOOS != "windows" {
			continue
		}
		label := state.hostConnectionChoiceLabel(kind)
		if hit, ok := hitByID(canvas, hitHostTypeChoice.At(int(kind))); !ok {
			t.Errorf("connection type %q has no sidebar choice", label)
		} else if hit.Selected != (kind == connectionSSH) {
			t.Errorf("initial selection for %q = %v, want only SSH selected", label, hit.Selected)
		}
		if kind == connectionLocal && !contains(texts, state.messages.Tools.ProtocolLocal) {
			t.Errorf("the sidebar does not name the local shell")
		}
	}
	if runtime.GOOS != "windows" && state.editor.protocol != protocolWSL {
		if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionWSL))); ok {
			t.Fatal("WSL is offered on a platform that cannot run it")
		}
	}

	// Clicking a sidebar type switches the live form in place without leaving the form.
	state.Click(hitHostTypeChoice.At(int(connectionLocal)))
	if state.editor.choosingType || state.editor.protocol != protocolLocal {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); !ok {
		t.Fatal("the form disappeared after choosing a sidebar type")
	}
	ssh, _ := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH)))
	local, _ := hitByID(canvas, hitHostTypeChoice.At(int(connectionLocal)))
	if ssh.Selected || !local.Selected {
		t.Fatalf("selection after switch: SSH=%v local=%v", ssh.Selected, local.Selected)
	}
}

// Opening New Host focuses the Name field immediately; arrow keys navigate the
// sidebar list when focused there and Enter picks the type and returns focus to
// the Name field.
func TestHostTypeSidebarFocusAndKeyboardNavigation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	driver := modalEventDriver(t, state)
	state.Click(hitAddHost)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("initial focus opening New Host = %v, want label field %v", got, hitDialogLabel)
	}

	// Move through the terminal group and across the divider to RDP.
	first := hitHostTypeChoice.At(int(connectionSSH))
	current := first
	for _, kind := range []hostConnectionType{connectionMosh, connectionET, connectionTsshd, connectionTelnet, connectionRDP} {
		result := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: current})
		want := hitHostTypeChoice.At(int(kind))
		if !result.Handled || result.Focus != want {
			t.Fatalf("down from %v: handled=%v focus=%v, want %v", current, result.Handled, result.Focus, want)
		}
		current = result.Focus
	}
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: first})
	if !result.Handled || !result.Focus.IsZero() {
		t.Fatalf("up arrow at top item: handled=%v focus=%v", result.Handled, result.Focus)
	}

	// Pressing Enter on RDP selects it and moves focus to the form's label field.
	rdp := hitHostTypeChoice.At(int(connectionRDP))
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: 0, Target: rdp})
	if !result.Handled || result.Focus != hitDialogLabel {
		t.Fatalf("Enter on RDP: handled=%v focus=%v, want label field", result.Handled, result.Focus)
	}
	if state.editor.protocol != protocolRDP || state.editor.port.String() != "3389" {
		t.Fatalf("after Enter on RDP: protocol=%v port=%q", state.editor.protocol, state.editor.port.String())
	}
}

// Typing in the sidebar filter and pressing Enter through the real event driver
// selects the first matching protocol, clears the query, and moves focus to the
// Name field without panicking outside paint.
func TestHostTypeSidebarSearchEnterSubmitViaDriver(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	driver := modalEventDriver(t, state)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// Unique match: "proxmox" -> SPICE.
	clickPaintedHit(t, driver, hitHostTypeSearch)
	if err := driver.Type("proxmox"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.protocol != protocolSPICE {
		t.Fatalf("after Enter on 'proxmox': protocol = %v, want SPICE", state.editor.protocol)
	}
	if got := state.editor.typeSearch.Text(); got != "" {
		t.Fatalf("search query after submit = %q, want empty", got)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("focus after search submit = %v, want label field %v", got, hitDialogLabel)
	}

	// No-match query + Enter must stay safe and keep current protocol.
	clickPaintedHit(t, driver, hitHostTypeSearch)
	if err := driver.Type("zzzz-no-match"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.protocol != protocolSPICE {
		t.Fatalf("no-match Enter changed protocol to %v", state.editor.protocol)
	}
}

// Keyboard users can reach the sidebar search and every protocol choice from
// the form's initial focus via Tab and Shift+Tab, and complete one full cycle.
func TestHostTypeSidebarReachableInTabRing(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	driver := modalEventDriver(t, state)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("initial focus = %v, want label", got)
	}

	// Shift+Tab from the first form control steps directly into the sidebar.
	if err := driver.Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got.Scope() != hitHostTypeChoice {
		t.Fatalf("Shift+Tab from label focused %v, want a sidebar protocol choice", got)
	}

	// Stepping back to label, then cycling forward with Tab reaches search, SSH,
	// RDP, and eventually wraps cleanly back to label.
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("Tab back from last sidebar item = %v, want label", got)
	}
	sawSearch, sawSSH, sawRDP, wrapped := false, false, false, false
	for step := 0; step < 120; step++ {
		if err := driver.Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		focused := driver.Snapshot().Focused
		switch focused {
		case hitHostTypeSearch:
			sawSearch = true
		case hitHostTypeChoice.At(int(connectionSSH)):
			sawSSH = true
		case hitHostTypeChoice.At(int(connectionRDP)):
			sawRDP = true
		case hitDialogLabel:
			wrapped = true
		}
		if wrapped {
			break
		}
	}
	if !sawSearch || !sawSSH || !sawRDP || !wrapped {
		t.Fatalf("Tab cycle incomplete: search=%v ssh=%v rdp=%v wrapped=%v", sawSearch, sawSSH, sawRDP, wrapped)
	}
}

// Switching layouts with the same query must update the search order.
// "mo" matches both Mosh and SPICE (via the Proxmox alias).
func TestHostTypeSearchFollowsLayoutOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	state.editor.typeSearch.SetText("mo")
	for _, chooser := range []bool{false, true, false} {
		state.editor.choosingType = chooser
		specs := state.visibleHostTypeSpecs()
		var kinds []hostConnectionType
		for _, spec := range specs {
			kinds = append(kinds, spec.kind)
		}
		mosh, spice := slices.Index(kinds, connectionMosh), slices.Index(kinds, connectionSPICE)
		if mosh < 0 || spice < 0 || (spice < mosh) != chooser {
			t.Fatalf("unexpected match order for narrow chooser=%v: %v", chooser, kinds)
		}
	}
}

// Typing in the sidebar filter narrows the visible connection types across
// names, descriptions and aliases.
func TestHostTypeSidebarSearchFiltersChoices(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	state.editor.typeSearch.SetText("proxmox")
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSPICE))); !ok {
		t.Fatal("SPICE was not matched by alias 'proxmox'")
	}
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH))); ok {
		t.Fatal("SSH remained visible when filtering for 'proxmox'")
	}
	state.editor.typeSearch.SetText("3389")
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionRDP))); !ok {
		t.Fatal("RDP was not matched by its hidden default port")
	}
}

// Switching connection types in the sidebar keeps shared fields like the host's
// label, resets protocol defaults, clears any search filter, and cancels any
// running connection test.
func TestHostTypeSidebarPreservesSharedFieldsAndCancelsRunningTest(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.label.Insert("Dev box")
	state.editor.typeSearch.SetText("rdp")
	fake := &fakeConn{}
	state.hostTest.outcome = hostTestRunning
	state.hostTest.conn = fake

	state.Click(hitHostTypeChoice.At(int(connectionRDP)))
	if state.editor.choosingType || state.editor.protocol != protocolRDP {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	if got := state.editor.label.String(); got != "Dev box" {
		t.Fatalf("label after changing type = %q, want Dev box", got)
	}
	if state.editor.port.String() != "3389" {
		t.Fatalf("RDP port after changing type = %q, want 3389", state.editor.port.String())
	}
	if state.editor.typeSearch.Text() != "" {
		t.Fatalf("typeSearch was not cleared on pick: %q", state.editor.typeSearch.Text())
	}
	if fake.canceled != 1 || state.hostTest.outcome != hostTestIdle || state.hostTest.conn != nil {
		t.Fatalf("running test was not cancelled on protocol switch: canceled=%d outcome=%v conn=%v", fake.canceled, state.hostTest.outcome, state.hostTest.conn)
	}
}

// On narrow windows where the split sidebar cannot fit, the form shows the
// compact connection-type entry button that opens the grouped chooser overlay,
// including the filter field and empty-state recovery when a query carried over
// from a wider viewport.
func TestNarrowWindowFallsBackToGroupedTypeChooserWithSearchAndGridKeys(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.typeSearch.SetText("zzzz-no-match")
	narrow := gfx.Size{Width: 700, Height: 700}
	canvas, _ := paintAt(state, narrow)
	if _, ok := hitByID(canvas, hitDialogConnectionType); !ok {
		t.Fatal("narrow form did not paint the compact connection-type entry")
	}
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH))); ok {
		t.Fatal("narrow form painted the split sidebar")
	}

	state.Click(hitDialogConnectionType)
	if !state.editor.choosingType {
		t.Fatal("clicking connection-type entry on a narrow window did not open the chooser")
	}
	canvas, texts := paintAt(state, narrow)
	if _, ok := hitByID(canvas, hitHostTypeSearch); !ok {
		t.Fatal("narrow chooser did not paint the search field to recover from an active filter")
	}
	if !contains(texts, state.messages.HostTypes.NoMatch) {
		t.Fatal("narrow chooser did not show empty-state text for a non-matching filter")
	}

	// Clearing the filter restores all grouped cards and two-column grid keys.
	state.editor.typeSearch.SetText("")
	canvas, _ = paintAt(state, narrow)
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionRDP))); !ok {
		t.Fatal("narrow chooser did not paint RDP card after clearing filter")
	}
	if _, ok := hitByID(canvas, hitDialogLabel); ok {
		t.Fatal("narrow chooser kept the form painted underneath")
	}

	// Two-column grid navigation:
	// Row 0 (Default): [SSH]
	// Row 1 (Desktop): [RDP, VNC]
	// Row 2 (Desktop): [SPICE]
	res := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitHostTypeChoice.At(int(connectionSSH))})
	if !res.Handled || res.Focus != hitHostTypeChoice.At(int(connectionRDP)) {
		t.Fatalf("narrow Down from SSH = %v, want RDP", res.Focus)
	}
	res = state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: hitHostTypeChoice.At(int(connectionRDP))})
	if !res.Handled || res.Focus != hitHostTypeChoice.At(int(connectionVNC)) {
		t.Fatalf("narrow Right from RDP = %v, want VNC", res.Focus)
	}
	res = state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitHostTypeChoice.At(int(connectionRDP))})
	if !res.Handled || res.Focus != hitHostTypeChoice.At(int(connectionSPICE)) {
		t.Fatalf("narrow Down from RDP = %v, want SPICE (next visual row)", res.Focus)
	}
	res = state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitHostTypeChoice.At(int(connectionVNC))})
	if !res.Handled || res.Focus != hitHostTypeChoice.At(int(connectionSPICE)) {
		t.Fatalf("narrow Down from VNC = %v, want SPICE (clamped single-card row)", res.Focus)
	}

	state.Click(hitHostTypeChoice.At(int(connectionRDP)))
	if state.editor.choosingType || state.editor.protocol != protocolRDP {
		t.Fatalf("narrow chooser left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
}

// Arrow-key navigation past the visible fold scrolls the target protocol item
// into view immediately in both the split sidebar and the narrow chooser.
func TestHostTypeKeyboardNavigationScrollsOffscreenItemsIntoView(t *testing.T) {
	// 1. Split sidebar on a short window (1000x500): stepping down to the last
	// item (ADB) scrolls the sidebar on the very same key/paint cycle.
	state := newTestState(t, testOptions(t))
	state.openNewHostDialog()
	driver := modalEventDriverSize(t, state, 1000, 500)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.form.sidebarScroll == nil || state.editor.form.sidebarScroll.Max() <= 0 {
		t.Fatalf("expected scrollable sidebar at 1000x500, scroll=%v", state.editor.form.sidebarScroll)
	}
	target := hitHostTypeChoice.At(int(connectionSSH))
	for range len(hostTypeCatalog) {
		res := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		if !res.Focus.IsZero() {
			target = res.Focus
		}
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
	}
	if state.editor.form.sidebarScroll.Offset <= 0 {
		t.Fatalf("sidebar did not scroll to reveal offscreen focused item: offset=%v max=%v",
			state.editor.form.sidebarScroll.Offset, state.editor.form.sidebarScroll.Max())
	}

	// 2. Narrow chooser on a short window (700x500): stepping down across card
	// rows scrolls the chooser scroller so bottom cards stay visible.
	narrowState := newTestState(t, testOptions(t))
	narrowState.openNewHostDialog()
	narrowState.openHostTypeChooser()
	narrowDriver := modalEventDriverSize(t, narrowState, 700, 500)
	if err := narrowDriver.Paint(); err != nil {
		t.Fatal(err)
	}
	if narrowState.editor.form.chooserScroll == nil || narrowState.editor.form.chooserScroll.Max() <= 0 {
		t.Fatalf("expected scrollable narrow chooser at 700x500, scroll=%v", narrowState.editor.form.chooserScroll)
	}
	target = hitHostTypeChoice.At(int(connectionSSH))
	for range 8 {
		res := narrowState.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		if !res.Focus.IsZero() {
			target = res.Focus
		}
		if err := narrowDriver.Paint(); err != nil {
			t.Fatal(err)
		}
	}
	if narrowState.editor.form.chooserScroll.Offset <= 0 {
		t.Fatalf("narrow chooser did not scroll to reveal offscreen focused card: offset=%v max=%v",
			narrowState.editor.form.chooserScroll.Offset, narrowState.editor.form.chooserScroll.Max())
	}
}

func BenchmarkHostDialogSplitPaint(b *testing.B) {
	state := newTestState(b, testOptions(b))
	state.openHostDialog()
	size := gfx.Size{Width: 1000, Height: 700}
	var canvas gfx.Canvas
	// Warm up one frame so caches and page state are populated.
	state.Paint(&canvas, size)
	b.ReportAllocs()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

func TestChooseWSLHostDoesNotPanic(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL choice is only offered on Windows")
	}
	state := newTestState(t, testOptions(t))
	listed := make(chan struct{}, 1)
	state.localShellMenu.discoverWSL = func(context.Context) []localshell.Choice {
		listed <- struct{}{}
		return nil
	}
	state.Click(hitAddHost)
	state.Click(hitHostTypeChoice.At(int(connectionWSL)))
	if state.editor.choosingType || state.editor.protocol != protocolWSL {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	select {
	case <-listed:
	case <-time.After(time.Second):
		t.Fatal("choosing WSL did not start listing distributions")
	}
}

func TestHostTypeSidebarSelectionClearsScrollbar(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openNewHostDialog()
	chooseNewHostType(state, connectionTelnet)
	driver := modalEventDriverSize(t, state, 1700, 600)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	row, ok := hitByIDInSnapshot(driver.Snapshot(), hitHostTypeChoice.At(int(connectionTelnet)))
	if !ok || !row.Selected {
		t.Fatal("missing selected Telnet row")
	}
	if err := driver.Move(row.Bounds.X+10, row.Bounds.Y+10); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	bar, ok := hitByIDInSnapshot(driver.Snapshot(), hitHostTypeSidebarScroll)
	if !ok {
		t.Fatal("missing connection type scrollbar")
	}
	if row.Bounds.X+row.Bounds.Width > bar.Bounds.X {
		t.Fatalf("selected row %+v overlaps scrollbar %+v", row.Bounds, bar.Bounds)
	}
}
