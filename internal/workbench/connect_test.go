package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
)

func typeSearch(state *State, value string) {
	app.TextEvent{Kind: app.TextInsert, Text: value}.Apply(state.EditorFor(hitSearch))
	state.syncVisible()
}

func connectHit(t *testing.T, state *State) gfx.Hit {
	t.Helper()
	canvas, _ := paintedTexts(state)
	hit, ok := hitByID(canvas, hitConnect)
	if !ok {
		t.Fatal("no Connect button")
	}
	return hit
}

func doubleClick(state *State, target gfx.ID) gfx.EventResult {
	return pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: target})
}

func TestConnectIsDisabledUntilTheSearchBoxHoldsSomething(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	if !connectHit(t, state).Disabled {
		t.Fatal("Connect is enabled with an empty search box")
	}
	state.Click(hitConnect)
	if len(world.conns) != 0 || len(state.sessions) != 0 {
		t.Fatal("a disabled Connect dialed")
	}

	typeSearch(state, "   ")
	if !connectHit(t, state).Disabled {
		t.Fatal("blanks alone enabled Connect")
	}
	typeSearch(state, "deploy@new.example.com")
	if connectHit(t, state).Disabled {
		t.Fatal("Connect is disabled although the box holds a target")
	}
	state.search = text.Editor{}
	if !connectHit(t, state).Disabled {
		t.Fatal("Connect stayed enabled after the box was emptied")
	}
}

func TestConnectOpensWhatTheSearchBoxHolds(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	// This test walks the reuse path: the second Connect must land in the tab
	// the first one opened. Reuse is off by default, so ask for it here.
	state.startupReuse = true

	// A target nobody saved: user, host and port are read from the text.
	typeSearch(state, "ops@10.0.0.9:2201")
	state.Click(hitConnect)
	if len(world.configs) != 1 {
		t.Fatalf("dials = %d, status %q", len(world.configs), state.status)
	}
	config := world.configs[0]
	if config.Host != "10.0.0.9" || config.Port != 2201 || config.User != "ops" {
		t.Fatalf("dial = %+v", config)
	}
	session := state.sessions[0]
	if session.HostID != 0 || session.Title != "10.0.0.9:2201" || session.Address != "ops@10.0.0.9:2201" {
		t.Fatalf("session = %+v", session)
	}
	if len(state.hosts) != 3 {
		t.Fatal("connecting to a typed target saved a host")
	}
	if state.activeSection != sectionTerminal {
		t.Fatal("connecting did not show the terminal")
	}

	// The same target again reuses its tab.
	state.Click(hitHosts)
	state.Click(hitConnect)
	if len(world.configs) != 1 || len(state.sessions) != 1 {
		t.Fatalf("a typed target already open was dialed again: dials=%d sessions=%d", len(world.configs), len(state.sessions))
	}
	// A different one gets its own.
	state.Click(hitHosts)
	state.search = text.Editor{}
	typeSearch(state, "other.example.com")
	state.Click(hitConnect)
	if len(world.configs) != 2 || len(state.sessions) != 2 || state.sessions[1].Address != state.login(Host{})+"@other.example.com:22" {
		t.Fatalf("second target: dials=%d sessions=%+v", len(world.configs), state.sessions)
	}
}

func TestConnectPrefersASavedHostNamedExactly(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	typeSearch(state, "staging")
	state.Click(hitConnect)
	if len(world.configs) != 1 || world.configs[0].Host != "staging.example.com" || world.configs[0].User != "deploy" {
		t.Fatalf("a saved label was not recognized: %+v (status %q)", world.configs, state.status)
	}
	if state.sessions[0].HostID != 2 || state.selectedHostID != 2 {
		t.Fatalf("session=%+v selected=%d", state.sessions[0], state.selectedHostID)
	}

	// The address works too, case-insensitively, and a partial name does not.
	state.Click(hitHosts)
	state.search = text.Editor{}
	typeSearch(state, "ROUTER")
	state.Click(hitConnect)
	if len(world.configs) != 2 || world.configs[1].Host != "192.168.1.1" {
		t.Fatalf("dials = %+v", world.configs)
	}
	state.Click(hitHosts)
	state.search = text.Editor{}
	typeSearch(state, "stag")
	state.Click(hitConnect)
	if len(world.configs) != 3 || world.configs[2].Host != "stag" {
		t.Fatalf("a partial name must be read as a host name, not matched to a saved host: %+v", world.configs)
	}
}

func TestConnectWithTextThatIsNotATargetSaysSoAndDialsNothing(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	typeSearch(state, "two words")
	state.Click(hitConnect)
	if len(world.configs) != 0 || len(state.sessions) != 0 {
		t.Fatal("unparseable text was dialed")
	}
	if want := state.messages.ActionFeedback.InvalidConnection; state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}
	if state.activeSection != sectionHosts {
		t.Fatal("the window left the host list")
	}
}

func TestTypingNarrowsTheHostListAndTheCount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	visibleLabels := func() []string {
		var labels []string
		for _, index := range state.visible {
			labels = append(labels, state.hosts[index].Label)
		}
		return labels
	}
	if got := visibleLabels(); len(got) != 3 {
		t.Fatalf("unfiltered: %v", got)
	}
	for query, want := range map[string][]string{
		"stag":     {"Staging"},
		"SERVERS":  {"Production", "Staging"}, // group, case-insensitive
		"admin":    {"Router"},                // user
		"192.168":  {"Router"},                // address
		"  prod  ": {"Production"},            // surrounding blanks do not matter
		"zzz":      nil,
		"":         {"Production", "Staging", "Router"},
	} {
		state.search = text.Editor{}
		typeSearch(state, query)
		got := visibleLabels()
		if len(got) != len(want) {
			t.Errorf("%q shows %v, want %v", query, got, want)
			continue
		}
		for index := range want {
			if got[index] != want[index] {
				t.Errorf("%q shows %v, want %v", query, got, want)
			}
		}
	}

	state.search = text.Editor{}
	typeSearch(state, "servers")

	// Painting shows exactly the matching rows, and none for no match.
	canvas, texts := paintedTexts(state)
	if !contains(texts, "Production") || !contains(texts, "Staging") || contains(texts, "Router") {
		t.Fatalf("painted rows: %v", texts)
	}
	for _, id := range []uint32{1, 2} {
		if _, ok := hostListHostHit(canvas, state, id); !ok {
			t.Errorf("row %d is not clickable", id)
		}
	}
	if _, ok := hostListHostHit(canvas, state, 3); ok {
		t.Error("a hidden row is still clickable")
	}
	state.search = text.Editor{}
	typeSearch(state, "zzz")
	_, texts = paintedTexts(state)
	if !contains(texts, state.messages.NoMatches) || !contains(texts, state.messages.NoMatchesSub) {
		t.Fatalf("the no-match page is missing: %v", texts)
	}
}

func TestHostSearchMatchesAllWordsInOneHost(t *testing.T) {
	options := testOptions(t)
	if err := saveState(options.StatePath, savedState{Hosts: []savedHost{
		{ID: "office", Label: "Office VNC", Group: "Desktops", Address: "172.26.129.163", Port: 5900, savedTransport: savedTransport{Protocol: "vnc"}},
		{ID: "other-address", Label: "Other VNC", Group: "Desktops", Address: "172.26.129.99", Port: 5900, savedTransport: savedTransport{Protocol: "vnc"}},
		{ID: "other-label", Label: "163 Router", Address: "10.0.0.1", Port: 22},
	}}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	for _, test := range []struct {
		query string
		want  string
	}{
		{"172 163", "Office VNC"},
		{"  vNc   163  ", "Office VNC"},
		{"DESKTOPS 163", "Office VNC"},
		{"172.26.129.163", "Office VNC"},
		{"172 999", ""},
	} {
		state.search = text.Editor{}
		typeSearch(state, test.query)
		if test.want == "" {
			if len(state.visible) != 0 {
				t.Errorf("%q matches %v, want none", test.query, state.visible)
			}
			continue
		}
		if len(state.visible) != 1 || state.hosts[state.visible[0]].Label != test.want {
			t.Errorf("%q matches %v, want %q", test.query, state.visible, test.want)
			continue
		}
		canvas, _ := paintedTexts(state)
		if _, ok := hostListHostHit(canvas, state, state.hosts[state.visible[0]].ID); !ok {
			t.Errorf("%q did not render the matching host row", test.query)
		}
	}
}

func TestDoubleClickingARowConnectsToIt(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	// A single click only selects.
	state.Click(hitHostList.At(2))
	if len(world.configs) != 0 || state.selectedHostID != 2 {
		t.Fatalf("single click: dials=%d selected=%d", len(world.configs), state.selectedHostID)
	}
	// Presses with another count, or on something else, are not double clicks.
	for _, event := range []gfx.PointerEvent{
		{Kind: gfx.PointerDown, ClickCount: 1, Target: hitHostList.At(2)},
		{Kind: gfx.PointerDown, ClickCount: 3, Target: hitHostList.At(2)},
		{Kind: gfx.PointerUp, ClickCount: 2, Target: hitHostList.At(2)},
		{Kind: gfx.PointerMove, ClickCount: 0, Target: hitHostList.At(2)},
		{Kind: gfx.PointerDown, ClickCount: 2, Target: hitAddHost},
		{Kind: gfx.PointerDown, ClickCount: 2, Target: hitKeychain},
		{Kind: gfx.PointerDown, ClickCount: 2, Target: hitTabList.At(1)},
		{Kind: gfx.PointerDown, ClickCount: 2, Target: gfx.ID{}},
	} {
		if result := pointer(state, event); result.Handled || len(world.configs) != 0 {
			t.Fatalf("%+v connected or was handled", event)
		}
	}

	// Two quick right clicks count as a double press, but only the primary
	// button connects.
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, ClickCount: 2, Target: hitHostList.At(2)})
	if len(world.configs) != 0 {
		t.Fatalf("a right double press connected: %+v", world.configs)
	}
	state.hostMenu.open = false

	result := doubleClick(state, hitHostList.At(3))
	if len(world.configs) != 1 || world.configs[0].Host != "192.168.1.1" || world.configs[0].User != "admin" {
		t.Fatalf("double click: %+v", world.configs)
	}
	if !result.Handled || !result.Repaint {
		t.Fatalf("result = %+v; the press must be handled so its release does not click the page that replaced the list", result)
	}
	if state.selectedHostID != 3 || state.activeSection != sectionTerminal {
		t.Fatalf("selected=%d section=%d", state.selectedHostID, state.activeSection)
	}

	// Not while a dialog is up, and not from the terminal page.
	state.Click(hitHosts)
	state.Click(hitAddHost)
	doubleClick(state, hitHostList.At(1))
	if len(world.configs) != 1 {
		t.Fatal("a double click behind a modal connected")
	}
}

func TestHostCatalogPointerDoesNotActivateAnOpenWorkspace(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitHostList.At(2))
	state.newHostSession(state.hosts[1])
	state.Click(hitHosts)

	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, Target: hitHostList.At(0)})

	if state.activeSection != sectionHosts {
		t.Fatalf("section = %d; moving over the host catalog activated an open workspace", state.activeSection)
	}
}

func TestEnterConnectsTheFocusedRowTheSelectedHostAndTheSearchBox(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	enter := func(target gfx.ID) gfx.EventResult {
		return state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
	}

	// A focused row connects that row.
	if result := enter(hitHostList.At(2)); !result.Handled || len(world.configs) != 1 || world.configs[0].Host != "staging.example.com" {
		t.Fatalf("Enter on a row: %+v dials=%+v", result, world.configs)
	}
	state.Click(hitHosts)

	// Nothing focused: the selected host.
	state.selectedHostID = 3
	if result := enter(gfx.ID{}); !result.Handled || len(world.configs) != 2 || world.configs[1].Host != "192.168.1.1" {
		t.Fatalf("Enter with the selected host: %+v dials=%+v", result, world.configs)
	}
	state.Click(hitHosts)

	// In the search box: what it holds.
	typeSearch(state, "tester@127.0.0.1:2222")
	if result := enter(hitSearch); !result.Handled || len(world.configs) != 3 || world.configs[2].Port != 2222 {
		t.Fatalf("Enter in the search box: %+v dials=%+v", result, world.configs)
	}
	state.Click(hitHosts)

	// Enter in an empty search box connects the selected host, as no focus
	// does: the window opens with the keyboard in that box. Enter on a button
	// is left to the runtime (which activates a focused button).
	state.clearSearch()
	for _, target := range []gfx.ID{hitAddHost, hitKeychain} {
		if result := enter(target); result.Handled {
			t.Errorf("Enter on %d was taken", target)
		}
	}
	state.selectedHostID = 3
	if result := enter(hitSearch); !result.Handled || len(world.configs) != 4 || world.configs[3].Host != "192.168.1.1" {
		t.Fatalf("Enter in the empty search box: %+v dials=%+v", result, world.configs)
	}
	state.Click(hitHosts)

	// A held key repeats Enter; it must not open a second tab, and the
	// selected host hidden by the search box is not connected blindly.
	typeSearch(state, "router")
	state.selectedHostID = 1
	if result := enter(gfx.ID{}); result.Handled || len(world.configs) != 4 {
		t.Fatalf("Enter connected a host the search box hides: %+v", result)
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitHostList.At(1), Repeat: true}); result.Handled {
		t.Fatal("a repeated Enter was taken")
	}
	// Dialogs keep Enter for themselves.
	state.Click(hitAddHost)
	if result := enter(gfx.ID{}); result.Handled || len(world.configs) != 4 {
		t.Fatal("Enter behind a dialog connected")
	}
}

func TestEscapeEmptiesTheSearchBox(t *testing.T) {
	state := newTestState(t, testOptions(t))
	typeSearch(state, "stag")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSearch}); !result.Handled || state.search.String() != "" {
		t.Fatalf("Escape: %+v text=%q", result, state.search.String())
	}
	if len(state.visible) != 3 {
		t.Fatal("clearing the box did not restore the list")
	}
	// With nothing to clear, Escape is left alone.
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSearch}); result.Handled {
		t.Fatal("Escape on an empty box was swallowed")
	}
}

func TestSearchClearButtonEmptiesTheSearchBox(t *testing.T) {
	state := newTestState(t, testOptions(t))
	clear := func() (gfx.Hit, bool) {
		canvas, _ := paintedTexts(state)
		return hitByLabelAny(canvas, state.messages.SearchClear)
	}
	if _, ok := clear(); ok {
		t.Fatal("search clear button is visible while the search box is empty")
	}

	typeSearch(state, "stag")
	if len(state.visible) != 1 {
		t.Fatalf("search did not filter: got %d visible, want 1", len(state.visible))
	}
	button, ok := clear()
	if !ok {
		t.Fatal("search clear button is missing while search box has text")
	}

	clickInEventPass(t, state, gfx.Size{Width: 1400, Height: 900}, button.ID)
	if state.search.String() != "" {
		t.Fatalf("clicking clear button did not empty text: %q", state.search.String())
	}
	if len(state.visible) != len(state.hosts) {
		t.Fatalf("clearing search left %d of %d hosts visible", len(state.visible), len(state.hosts))
	}

	if _, ok := clear(); ok {
		t.Fatal("search clear button is still visible after being cleared")
	}
}

// clickInEventPass delivers a press on id in the event pass of a paint, where
// the page's in-place action reads see it, as the runtime does.
func clickInEventPass(t testing.TB, state *State, size gfx.Size, id gfx.ID) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

func TestOnlyTheHostsPageHasASearchEditor(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	if state.EditorFor(hitSearch) == nil {
		t.Fatal("the search box has no editor on the hosts page")
	}
	connect(t, state, world)
	if state.EditorFor(hitSearch) != nil {
		t.Fatal("the search box has an editor on the terminal page, where it is not painted")
	}
	state.Click(hitHosts)
	state.Click(hitAddHost)
	if state.EditorFor(hitSearch) != nil {
		t.Fatal("the search box has an editor under a dialog")
	}
}

func TestSearchFieldDeclaresTheGeometryOfItsOwnText(t *testing.T) {
	state := newTestState(t, testOptions(t))
	typeSearch(state, "prod")
	canvas, _ := paintedTexts(state)
	hit, _ := hitByID(canvas, hitSearch)
	text := hitText(canvas, &hit)
	var painted gfx.Text
	for _, candidate := range canvas.Texts() {
		if candidate.Value == "prod" {
			painted = candidate
		}
	}
	if text.Size != metrics.FontSizeM || painted.Value == "" && text.Bounds.Width == 0 {
		t.Fatalf("hit %+v painted %+v", hit, painted)
	}
	// The magnifier is drawn, and the native editor starts to its right rather
	// than over it.
	triangles := canvas.Triangles()
	var magnifierRight float32
	for _, triangle := range triangles {
		for _, point := range triangle.Points {
			// The field's own hit covers its addons too: the magnifier sits
			// left of the text, inside it.
			inRow := point.Y >= hit.Bounds.Y && point.Y <= hit.Bounds.Y+hit.Bounds.Height
			if inRow && point.X < text.Bounds.X && point.X >= hit.Bounds.X {
				magnifierRight = max(magnifierRight, point.X)
			}
		}
	}
	if magnifierRight == 0 {
		t.Fatal("no magnifier was drawn in the search box")
	}
	if text.Bounds.X <= magnifierRight {
		t.Fatalf("native text starts at %v, magnifier reaches %v: they overlap", text.Bounds.X, magnifierRight)
	}
}

func TestSearchBoxKeepsSteadyStatePaintAllocationFree(t *testing.T) {
	state := newTestState(t, testOptions(t))
	typeSearch(state, "servers")
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	if allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}); allocations != 0 {
		t.Fatalf("paint with a filter allocated %v times", allocations)
	}
}

func TestConnectingAndFailingStillWorksFromATypedTarget(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.startupReuse = true
	typeSearch(state, "solo.example.com")
	state.Click(hitConnect)
	fake := world.conns[0]
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseFailed; s.Err = sshconn.ErrAuthFailed })
	state.Wake()
	if state.sessions[0].tone != toneFail {
		t.Fatal("a typed target's failure was not shown")
	}
	// Opening it again reconnects the same tab.
	state.Click(hitHosts)
	state.Click(hitConnect)
	if len(world.conns) != 2 || len(state.sessions) != 1 {
		t.Fatalf("conns=%d sessions=%d", len(world.conns), len(state.sessions))
	}
}

func TestTypingASavedHostInFullOpensThatHostNotADuplicate(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.startupReuse = true
	openHost(state) // Production, deploy@prod.example.com:22
	state.Click(hitHosts)

	for _, typed := range []string{"deploy@prod.example.com", "prod.example.com:22", "ssh deploy@prod.example.com -p 22"} {
		state.search = text.Editor{}
		typeSearch(state, typed)
		state.Click(hitConnect)
		if len(world.configs) != 1 || len(state.sessions) != 1 {
			t.Fatalf("%q opened a duplicate: dials=%d sessions=%d", typed, len(world.configs), len(state.sessions))
		}
		state.Click(hitHosts)
	}

	// A different user or port on the same machine is a different target.
	for _, step := range []struct {
		typed    string
		sessions int
	}{{"other@prod.example.com", 2}, {"deploy@prod.example.com:2222", 3}} {
		state.search = text.Editor{}
		typeSearch(state, step.typed)
		state.Click(hitConnect)
		if len(state.sessions) != step.sessions {
			t.Fatalf("%q: sessions = %d, want %d", step.typed, len(state.sessions), step.sessions)
		}
		state.Click(hitHosts)
	}
}
