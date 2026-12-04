package workbench

import (
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func newTabState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	openEmptyTab(state)
	return state
}

// newTabClick delivers a click on id in an event-pass paint, as the window does:
// the page's controls read the click while they are declared.
func newTabClick(t *testing.T, state *State, id gfx.ID) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
}

func TestNewTabPageOffersThisComputerAndTheSavedHosts(t *testing.T) {
	state := newTabState(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitNewTabLocal); !ok {
		t.Fatal("no row for this computer")
	}
	for index := range min(len(state.hosts), newTabMaxHosts) {
		if _, ok := hitByID(&canvas, hitNewTabHostList.At(index)); !ok {
			t.Errorf("no row for host %d", index)
		}
	}
	if _, ok := hitByID(&canvas, hitPaneChooseHost); !ok {
		t.Fatal("no way to the full host list")
	}
}

// TestNewTabPageEditsAndAddsHosts checks the pencil and the footer's add
// button: the first opens the row's host for editing, the second adds one.
func TestNewTabPageEditsAndAddsHosts(t *testing.T) {
	state := newTabState(t)
	before := len(state.deck.Workspaces(nil))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitNewTabHostEdit.At(0)); !ok {
		t.Fatal("the host's row has no pencil")
	}
	if _, ok := hitByID(&canvas, hitNewTabHostNew); !ok {
		t.Fatal("the footer has no way to add a host")
	}
	host := state.hosts[0]
	newTabClick(t, state, hitNewTabHostEdit.At(0))
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogEdit || state.hostDialogID != host.ID {
		t.Fatalf("modal %d mode %d id %d: the pencil must open host %d for editing", state.modal, state.hostDialogMode, state.hostDialogID, host.ID)
	}
	state.modal = modalNone
	newTabClick(t, state, hitNewTabHostNew)
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogAdd {
		t.Fatalf("modal %d mode %d: the footer button must open the add dialog", state.modal, state.hostDialogMode)
	}
	if len(state.deck.Workspaces(nil)) != before {
		t.Fatalf("tabs %d -> %d: opening the dialogs must create no tab", before, len(state.deck.Workspaces(nil)))
	}
}

func TestNewTabPageConnectsAHostInThisTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	firstID := state.activeSessionID
	openEmptyTab(state)
	before := len(state.workspaceTabs)
	workspace := state.deck.ActiveWorkspace()
	host := state.hosts[0]
	newTabClick(t, state, hitNewTabHostList.At(0))
	if len(state.workspaceTabs) != before || state.deck.ActiveWorkspace() != workspace {
		t.Fatalf("tabs %d -> %d: choosing a host must connect in the tab it was chosen in", before, len(state.workspaceTabs))
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.ID == firstID || session.HostID != host.ID {
		t.Fatalf("active session = %+v, want host %d", session, host.ID)
	}
	if state.activeSection != sectionTerminal {
		t.Fatalf("section = %v", state.activeSection)
	}
}

func TestNewTabAllHostsConnectsInTheEmptyPaneEvenWithAnExistingSession(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	firstID := state.activeSessionID
	openEmptyTab(state)
	workspace := state.deck.ActiveWorkspace()
	newTabClick(t, state, hitPaneChooseHost)
	openHost(state)
	if len(state.sessions) != 2 || state.activeSessionID == firstID || state.deck.ActiveWorkspace() != workspace {
		t.Fatalf("sessions=%d active=%d workspace=%d, want a new session in workspace %d", len(state.sessions), state.activeSessionID, state.deck.ActiveWorkspace(), workspace)
	}
}

func TestNewTabHostMenuConnectsInTheEmptyPaneEvenWithAnExistingSession(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	firstID := state.activeSessionID
	openEmptyTab(state)
	workspace := state.deck.ActiveWorkspace()
	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	row := hitOf(t, driver, hitNewTabHostList.At(0))
	x, y := row.Bounds.X+row.Bounds.Width/4, row.Bounds.Y+row.Bounds.Height/2
	if err := driver.Press(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	chooseMenu(t, state, hitHostMenuConnect)
	if len(state.sessions) != 2 || state.activeSessionID == firstID || state.deck.ActiveWorkspace() != workspace {
		t.Fatalf("sessions=%d active=%d workspace=%d, want a new session in workspace %d", len(state.sessions), state.activeSessionID, state.deck.ActiveWorkspace(), workspace)
	}
}

func TestNewTabPageOpensALocalShellInThisTab(t *testing.T) {
	state := newTabState(t)
	before := len(state.workspaceTabs)
	newTabClick(t, state, hitNewTabLocal)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.isLocal() || len(state.workspaceTabs) != before {
		t.Fatalf("local session ok=%v tabs %d -> %d", ok, before, len(state.workspaceTabs))
	}
}

func TestNewTabPageFitsASmallPane(t *testing.T) {
	state := newTabState(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 700, Height: 420})
	for _, id := range []gfx.ID{hitNewTabLocal, hitPaneChooseHost} {
		hit, ok := hitByID(&canvas, id)
		if !ok || hit.Bounds.Y+hit.Bounds.Height > 420 || hit.Bounds.X < 0 || hit.Bounds.X+hit.Bounds.Width > 700 {
			t.Fatalf("control %d outside a 700x420 window: %+v, %v", id, hit.Bounds, ok)
		}
	}
}

// TestNewTabPageClicksThroughTheDriver drives the real event pass: the page's
// Local Terminal row reads the click while it is declared.
func TestNewTabPageClicksThroughTheDriver(t *testing.T) {
	state := newTabState(t)
	var canvas gfx.Canvas
	driver, err := app.NewDriver(app.Config{
		Title: "new tab", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
	}, &canvas)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	var row gfx.Hit
	found := false
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == hitNewTabLocal {
			row, found = hit, true
			break
		}
	}
	if !found {
		t.Fatal("the new-tab page shows no Local Terminal row")
	}
	if err := driver.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.isLocal() {
		t.Fatalf("active session = %+v, want the local terminal the row opened", session)
	}
}

// A pane is most often given a machine already at hand: the hosts with a live
// connection come first on the page, wherever they sit in the host list.
func TestNewTabPageListsHostsWithALiveConnectionFirst(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	if len(state.hosts) < 2 {
		t.Skip("needs two hosts")
	}
	live := state.hosts[len(state.hosts)-1]
	state.selectedHostID = live.ID
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.term.live = true

	openEmptyTab(state)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if host, ok := state.newTabHost(0); !ok || host.ID != live.ID {
		t.Fatalf("first row = %+v, want the connected host %d", host, live.ID)
	}
	before := len(world.conns)
	newTabClick(t, state, hitNewTabHostList.At(0))
	chosen, _ := state.sessionByIDPointer(state.activeSessionID)
	if len(world.conns) != before+1 || chosen == nil || chosen.HostID != live.ID {
		t.Fatalf("choosing the first row connected host %v, want %d", chosen, live.ID)
	}
}

// Another host for a split is chosen in the new pane, so splitting that way
// connects nothing and leaves the pane showing where it can connect.
func TestSplitToOtherHostLeavesAnEmptyPane(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	connect(t, state, world)
	before := len(world.conns)
	state.splitToOtherHost(layoutcore.Horizontal)
	if len(world.conns) != before || len(state.panes) != 2 {
		t.Fatalf("dials %d -> %d, panes %d: want an empty second pane and no new connection", before, len(world.conns), len(state.panes))
	}
	var empty int
	for _, pane := range state.panes {
		if pane.SessionID == 0 {
			empty++
		}
	}
	if empty != 1 {
		t.Fatalf("%d empty panes, want 1", empty)
	}
}

// The empty pane's bar is chrome, not glass: the picture behind the terminals
// must not show through the "New Tab" header of a pane split to another host.
func TestEmptyPaneBarStaysOpaqueOverTheBackgroundPicture(t *testing.T) {
	picked := filepath.Join(t.TempDir(), "wall.png")
	writePNG(t, picked, 400, 200)
	state, _ := backgroundTestState(t, picked)
	state.Click(hitBgChoose)
	waitFor(t, state, state.backgroundOn)
	inTerminal(t, state)
	state.splitToOtherHost(layoutcore.Horizontal)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if _, ok := backdropOf(&canvas); !ok {
		t.Fatal("the picture is not on screen behind the terminals")
	}
	frame := state.workspacePixelBounds(size)
	var bar gfx.Rect
	found := false
	for _, pane := range state.Panes(nil) {
		if pane.SessionID != 0 {
			continue
		}
		bounds := pixelBounds(frame, pane.Bounds)
		bar = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: infoBarHeight}
		found = true
	}
	if !found {
		t.Fatal("no empty pane after splitting to another host")
	}
	for _, rectangle := range canvas.Rectangles() {
		if rectangle.Color.Alpha < 1 {
			continue
		}
		b := rectangle.Bounds
		if b.X <= bar.X+0.5 && b.Y <= bar.Y+0.5 &&
			b.X+b.Width >= bar.X+bar.Width-0.5 && b.Y+b.Height >= bar.Y+bar.Height-0.5 {
			return
		}
	}
	t.Fatalf("no opaque ground under the empty pane's bar %+v", bar)
}
