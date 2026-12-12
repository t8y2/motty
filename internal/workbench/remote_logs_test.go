//go:build darwin || windows || linux

package workbench

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/highlight"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
)

func TestRemoteLogsWithCommandsBar(t *testing.T) {
	for _, width := range []int{800, 1444} {
		for _, logsFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("width=%d/logsFirst=%v", width, logsFirst), func(t *testing.T) {
				state, _, _, _ := liveSession(t)
				state.snippets.list = []snippet{{Name: "pwd", Command: "pwd"}, {Name: "ls", Command: "ls"}}
				view, err := headless.Open(state.WindowConfig(app.Config{
					Width: width, Height: 808, Tree: Tree(),
					Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
					OnScroll: state.Scroll, OnResize: state.Resize, OnWake: state.Wake,
				}), nil, headless.Options{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer view.Close()
				click := func(id gfx.ID) {
					t.Helper()
					for _, hit := range view.Snapshot().Hits {
						if hit.ID == id {
							x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
							if err := view.Click(x, y); err != nil {
								t.Fatal(err)
							}
							if err := view.Rest(); err != nil {
								t.Fatal(err)
							}
							return
						}
					}
					t.Fatalf("missing control %v", id)
				}
				if logsFirst {
					click(hitServerLogs)
				}
				click(hitTerminalSnippets)
				state.commands.placement = commandsPlacementSide
				click(hitCommandsBarToggle)
				if err := view.Keys("Escape"); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				if !logsFirst {
					click(hitServerLogs)
				}
				assertSeparate := func() {
					t.Helper()
					session, _ := state.sessionByIDPointer(state.activeSessionID)
					if session.remoteLogs == nil || !state.commands.shown {
						t.Fatal("both panels must be open")
					}
					bar := state.commands.bar
					paths, err := view.Locate(state.messages.RemoteLogs.ResizePaths)
					if err != nil {
						t.Fatal(err)
					}
					if bar.Width <= 0 || paths.Bounds.X+paths.Bounds.Width > bar.X {
						t.Fatalf("server logs overlap command sidebar: logs splitter=%+v sidebar=%+v", paths.Bounds, bar)
					}
				}
				if dir := os.Getenv("MOTTY_REMOTE_LOG_SCREENSHOTS"); dir != "" {
					if err := view.Screenshot(filepath.Join(dir, fmt.Sprintf("logs-commands-%d-%v.png", width, logsFirst))); err != nil {
						t.Fatal(err)
					}
				}
				assertSeparate()
				for _, label := range []string{state.messages.RemoteLogs.Expand, state.messages.RemoteLogs.Restore} {
					if err := view.ClickLabel(label); err != nil {
						t.Fatal(err)
					}
					if err := view.Rest(); err != nil {
						t.Fatal(err)
					}
					assertSeparate()
				}
				dividerFound := false
				for _, hit := range view.Snapshot().Hits {
					if hit.ID != hitRemoteLogDivider {
						continue
					}
					dividerFound = true
					x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
					if err := view.Press(x, y); err != nil {
						t.Fatal(err)
					}
					if err := view.Move(x, y-60); err != nil {
						t.Fatal(err)
					}
					if err := view.Release(x, y-60); err != nil {
						t.Fatal(err)
					}
					session, _ := state.sessionByIDPointer(state.activeSessionID)
					if session.remoteLogs.height <= 360 {
						t.Fatal("dragging the log divider did not resize the panel")
					}
				}
				if !dividerFound {
					t.Fatal("missing log panel divider")
				}
				assertSeparate()
				if err := view.Resize(width, 600); err != nil {
					t.Fatal(err)
				}
				assertSeparate()
				click(hitCommandsClose)
				if state.commands.shown {
					t.Fatal("commands close control did not hide the bar")
				}
				click(hitServerLogs)
				session, _ := state.sessionByIDPointer(state.activeSessionID)
				if session.remoteLogs != nil {
					t.Fatal("server logs toggle did not close the panel")
				}
			})
		}
	}
}

func TestRemoteLogsDockDragReorderAndPersist(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Server logs", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	toolbarDockShot(t, view, "server-logs-default")

	logs := dualHit(t, view, hitServerLogs)
	notes := dualHit(t, view, hitNotesPanel)
	if err := view.Press(logs.X+logs.Width/2, logs.Y+logs.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(notes.X+notes.Width/2, notes.Y+2); err != nil {
		t.Fatal(err)
	}
	if !state.toolbarDock.drag.active {
		t.Fatal("server logs did not start a toolbar drag")
	}
	if err := view.Release(notes.X+notes.Width/2, notes.Y+2); err != nil {
		t.Fatal(err)
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "remote-logs"); zone != toolbarDockSideTop {
		t.Fatalf("server logs zone = %q, want %q", zone, toolbarDockSideTop)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if logs, notes = dualHit(t, view, hitServerLogs), dualHit(t, view, hitNotesPanel); logs.Y >= notes.Y {
		t.Fatalf("server logs were not reordered before notes: logs=%v notes=%v", logs, notes)
	}
	toolbarDockShot(t, view, "server-logs-reordered")
	want := state.toolbars.snapshot()
	reopened := newTestState(t, state.options)
	if !reflect.DeepEqual(reopened.toolbars.snapshot(), want) {
		t.Fatal("server logs placement did not survive restart")
	}
	if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
		t.Fatal(err)
	}
	if session.remoteLogs == nil {
		t.Fatal("reordered server logs button did not open the panel")
	}
}

func TestRemoteLogsSavedPathsAndLivePanel(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	state.setAppearance(appearanceLight)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	started, stopped := make(chan string, 2), make(chan string, 2)
	ready := make(chan struct{})
	fake.streamCommand = func(ctx context.Context, command string, _ int, line func([]byte) bool) error {
		started <- command
		select {
		case <-ready:
		case <-ctx.Done():
			return ctx.Err()
		}
		line([]byte("\n"))
		for i := range 30 {
			line(fmt.Appendf(nil, "INFO sample line %d\n", i))
		}
		line([]byte("ERROR payment endpoint\n"))
		<-ctx.Done()
		stopped <- command
		return ctx.Err()
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Server logs", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		OnResize: state.Resize, OnWake: state.Wake, TextInput: remoteLogTestTextInput(state),
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	click := func(label string) {
		t.Helper()
		if err := view.ClickLabel(label); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	typeText := func(label, value string) {
		t.Helper()
		click(label)
		if err := view.Type(value); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := view.Snapshot()
	var entry gfx.Rect
	for _, hit := range snapshot.Hits {
		if hit.ID == hitServerLogs {
			entry = hit.Bounds
		}
	}
	if rail := state.toolbarDockSideBoundsFor(state.viewport, false); entry.Width == 0 ||
		entry.X < rail.X || entry.X+entry.Width > rail.X+rail.Width ||
		entry.Y < rail.Y || entry.Y+entry.Height > rail.Y+rail.Height {
		t.Fatalf("log entry %v is not on the right rail %v", entry, rail)
	}
	click(state.messages.RemoteLogs.Title)
	if session.remoteLogs == nil {
		t.Fatal("the toolbar did not open the log panel")
	}
	collapsedHeight := state.workspacePixelBounds(state.viewport).Height
	click(state.messages.RemoteLogs.Expand)
	expandedHeight := state.workspacePixelBounds(state.viewport).Height
	if !session.remoteLogs.expanded || expandedHeight >= collapsedHeight {
		t.Fatal("expand icon did not increase the panel height")
	}
	click(state.messages.RemoteLogs.Restore)
	restoredHeight := state.workspacePixelBounds(state.viewport).Height
	if session.remoteLogs.expanded || restoredHeight <= expandedHeight ||
		math.Abs(float64(restoredHeight-collapsedHeight)) > 1 {
		t.Fatal("restore icon did not restore the original height")
	}
	split, err := view.Locate(state.messages.RemoteLogs.ResizePaths)
	if err != nil {
		t.Fatal(err)
	}
	x, y := split.Bounds.X+split.Bounds.Width/2, split.Bounds.Y+split.Bounds.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x+130, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x+130, y); err != nil {
		t.Fatal(err)
	}
	wider, err := view.Locate(state.messages.RemoteLogs.ResizePaths)
	if err != nil || wider.Bounds.X < split.Bounds.X+120 {
		t.Fatalf("dragged splitter = %v, was %v, error %v", wider.Bounds, split.Bounds, err)
	}
	path := remoteLogPath{Name: "App log", Path: "/var/log/owner's app.log"}
	click("Add path")
	typeText("Name", path.Name)
	typeText("Remote absolute path", path.Path)
	click("Add path")
	if !slices.Equal(session.host.RemoteLogPaths, []remoteLogPath{path}) {
		t.Fatalf("live session paths = %v, want %v", session.host.RemoteLogPaths, path)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range saved.Hosts {
		if host.ID != session.host.CatalogID && len(host.RemoteLogPaths) != 0 {
			t.Fatalf("paths leaked to %s", host.ID)
		}
	}
	reopened := newTestState(t, state.options)
	host, ok := reopened.hostByID(session.HostID)
	if !ok || !slices.Equal(host.RemoteLogPaths, []remoteLogPath{path}) {
		t.Fatalf("restored paths = %v, want %v", host.RemoteLogPaths, path)
	}
	click(path.Name + " " + path.Path)
	var command string
	select {
	case command = <-started:
	case <-time.After(time.Second):
		t.Fatal("selecting the row did not start its stream")
	}
	if !strings.Contains(command, "'/var/log/owner'\\''s app.log'") {
		t.Fatalf("remote command did not quote the path: %s", command)
	}
	liveRow := func() bool {
		snapshot := view.Snapshot()
		for _, hit := range snapshot.Hits {
			if hit.Label != path.Name+" "+path.Path+" · "+state.messages.RemoteLogs.Live {
				continue
			}
			for _, mark := range snapshot.Primitives {
				centerX, centerY := mark.Bounds.X+mark.Bounds.Width/2, mark.Bounds.Y+mark.Bounds.Height/2
				// The live marker is the small square success dot inside the row;
				// its exact size belongs to the table, not to the behavior.
				if mark.Kind == app.RectanglePrimitive && mark.Radius > 0 && mark.Color == state.pal.success &&
					mark.Bounds.Width > 0 && mark.Bounds.Width == mark.Bounds.Height &&
					mark.Bounds.Width < hit.Bounds.Height && pointInRect(centerX, centerY, hit.Bounds) {
					return true
				}
			}
		}
		return false
	}
	if liveRow() {
		t.Fatal("connecting row already shows a live indicator")
	}
	close(ready)
	deadline := time.Now().Add(time.Second)
	for len(session.remoteLogs.snapshot.lines) < 31 && time.Now().Before(deadline) {
		if err := view.Resize(1200, 800); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if len(session.remoteLogs.snapshot.lines) != 31 {
		t.Fatal("stream did not reach the visible panel")
	}
	foundBar := false
	var barWidth float32
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleSeparator && hit.Label == state.messages.RemoteLogs.Title && hit.Bounds.Width > 0 {
			foundBar, barWidth = true, hit.Bounds.Width
		}
	}
	if !foundBar || barWidth != 7 || session.remoteLogs.scroll == nil || session.remoteLogs.scroll.Max() <= 0 {
		t.Fatalf("the log output's scrollbar is not the old always-visible 7px named bar: found=%v width=%g max=%g",
			foundBar, barWidth, session.remoteLogs.scroll.Max())
	}
	if !liveRow() {
		t.Fatal("connected path has no green indicator")
	}
	assertSwitch := func(checked bool) gfx.Rect {
		t.Helper()
		snapshot := view.Snapshot()
		hit, err := view.Locate("Auto-scroll")
		if err != nil || hit.Role != gfx.RoleSwitch || hit.Checked != checked {
			t.Fatalf("auto-scroll switch hit = %+v, want checked=%v, error %v", hit, checked, err)
		}
		// The switch draws its track first and the thumb on top; paint order
		// tells them apart without pinning their size or radius.
		var track, thumb gfx.Rect
		shapes := 0
		for _, mark := range snapshot.Primitives {
			centerX, centerY := mark.Bounds.X+mark.Bounds.Width/2, mark.Bounds.Y+mark.Bounds.Height/2
			if mark.Kind != app.RectanglePrimitive || mark.Radius <= 0 || !pointInRect(centerX, centerY, hit.Bounds) {
				continue
			}
			if shapes == 0 {
				track = mark.Bounds
			}
			thumb = mark.Bounds
			shapes++
		}
		if shapes < 2 {
			t.Fatalf("auto-scroll switch drew %d rounded parts, want a track and a thumb", shapes)
		}
		if thumb.Width >= track.Width || thumb.Y < track.Y || thumb.Y+thumb.Height > track.Y+track.Height ||
			thumb.X < track.X || thumb.X+thumb.Width > track.X+track.Width {
			t.Fatalf("auto-scroll thumb %v is not inside its track %v", thumb, track)
		}
		trackCenterY := track.Y + track.Height/2
		caption := false
		for _, text := range snapshot.Texts {
			if text.Value != "Auto-scroll" {
				continue
			}
			centerY := text.Bounds.Y + text.Bounds.Height/2
			// The caption rides the same band as the track rather than an
			// exact pixel row.
			if centerY >= hit.Bounds.Y && centerY < hit.Bounds.Y+hit.Bounds.Height &&
				math.Abs(float64(centerY-trackCenterY)) < float64(track.Height/2) {
				caption = true
			}
		}
		if !caption {
			t.Fatalf("auto-scroll caption is not aligned with the switch track: hit=%v track=%v", hit.Bounds, track)
		}
		return thumb
	}
	rightThumb := assertSwitch(true)
	click("Auto-scroll")
	leftThumb := assertSwitch(false)
	if leftThumb.X >= rightThumb.X {
		t.Fatalf("unchecked thumb %v did not move left of checked thumb %v", leftThumb, rightThumb)
	}
	if !liveRow() {
		t.Fatal("pausing scroll cleared the live indicator")
	}
	if session.remoteLogs.follow {
		t.Fatal("pause left following enabled")
	}
	click("Auto-scroll")
	resumedThumb := assertSwitch(true)
	if resumedThumb.X <= leftThumb.X {
		t.Fatalf("resumed thumb %v did not move right of paused thumb %v", resumedThumb, leftThumb)
	}
	if !session.remoteLogs.follow {
		t.Fatal("auto-scroll did not resume following")
	}
	typeText("Find in log", "payment")
	if !slices.Equal(session.remoteLogs.matches, []int{30}) {
		t.Fatalf("search matches = %v", session.remoteLogs.matches)
	}
	other := remoteLogPath{Name: "Access log", Path: "/var/log/access.log"}
	click("Add path")
	typeText("Name", other.Name)
	typeText("Remote absolute path", other.Path)
	click("Add path")
	click("Actions for Access log")
	click("Remove path")
	click("Remove path")
	if !slices.Equal(session.host.RemoteLogPaths, []remoteLogPath{path}) || session.remoteLogs.selected != path || !liveRow() {
		t.Fatal("removing an inactive path changed the live stream")
	}
	click("Actions for App log")
	click("Edit path")
	typeText("Name", " v2")
	click("Edit path")
	if session.host.RemoteLogPaths[0].Name != "App log v2" {
		t.Fatalf("renamed paths = %v", session.host.RemoteLogPaths)
	}
	click("Close logs")
	if session.remoteLogs != nil {
		t.Fatal("the log panel stayed open")
	}
	select {
	case got := <-stopped:
		if got != command {
			t.Fatalf("stopped %q, want %q", got, command)
		}
	case <-time.After(time.Second):
		t.Fatal("closing the panel did not cancel the stream")
	}
	click("Server logs")
	click("App log v2 " + path.Path)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("reopening did not start the selected path")
	}
	click("Actions for App log v2")
	click("Remove path")
	click("Remove path")
	if len(session.host.RemoteLogPaths) != 0 || session.remoteLogs.buffer != nil {
		t.Fatal("removing the selected path kept the entry or its stream")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("removing the selected path did not cancel the stream")
	}
}

func remoteLogTestTextInput(state *State) func(app.TextInputContext) *app.TextInput {
	var input app.TextInput
	return func(context app.TextInputContext) *app.TextInput {
		if editor := state.EditorFor(context.ID); editor != nil {
			input = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
			return &input
		}
		return nil
	}
}

func TestRemoteLogPathEditorKeepsTheLongPathEditable(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	path := remoteLogPath{Name: "App log", Path: strings.Repeat("/应用-service", 32) + "/app.log"}
	if err := state.saveRemoteLogPath(session, remoteLogPath{}, path, false); err != nil {
		t.Fatal(err)
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize, OnWake: state.Wake,
		TextInput: remoteLogTestTextInput(state),
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	click := func(label string) {
		t.Helper()
		if err := view.ClickLabel(label); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	m := state.messages.RemoteLogs
	click(m.Title)
	click(fmt.Sprintf(m.PathActionsFmt, path.Name))
	click(m.Edit)
	if err := view.Keys("Tab"); err != nil {
		t.Fatal(err)
	}
	if focus := view.Snapshot().Focused; focus != hitRemoteLogPath {
		t.Fatalf("Tab focused %v, want the remote path field", focus)
	}
	if editor := view.Snapshot().Editor; editor == nil || editor.Value != path.Path || editor.HideNativeOverlays {
		t.Fatalf("the long path is not painted by the scrolling native editor: %+v", editor)
	}
	if err := view.Keys("End"); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("Shift+Home"); err != nil {
		t.Fatal(err)
	}
	if editor := state.EditorFor(hitRemoteLogPath); editor.Selection().Start != 0 || editor.Selection().End != editor.RuneCount() {
		t.Fatalf("selection = %+v, want the full path", editor.Selection())
	}
	if err := view.Keys("End"); err != nil {
		t.Fatal(err)
	}
	if err := view.Type(".1"); err != nil {
		t.Fatal(err)
	}
	click(m.Edit)
	path.Path += ".1"
	if !slices.Equal(session.host.RemoteLogPaths, []remoteLogPath{path}) {
		t.Fatalf("edited paths = %v, want %v", session.host.RemoteLogPaths, path)
	}
}

func TestRemoteLogsRetentionBoundsAndLineNumbers(t *testing.T) {
	buffer := new(remoteLogBuffer)
	for i := range remoteLogBufferLines + 8 {
		buffer.append(fmt.Appendf(nil, "line %d\n", i))
	}
	var snap remoteLogSnapshot
	buffer.snapshot(&snap)
	if snap.first != 8 || len(snap.lines) != remoteLogBufferLines || snap.lines[0] != "line 8" {
		t.Fatalf("retained %d lines starting at %d", len(snap.lines), snap.first)
	}
	large := []byte(strings.Repeat("x", remoteLogLineLimit-1))
	for range 40 {
		buffer.append(large)
	}
	buffer.snapshot(&snap)
	size := 0
	for _, line := range snap.lines {
		size += len(line)
	}
	if size > remoteLogBufferSize || snap.first+int64(len(snap.lines)) != remoteLogBufferLines+48 {
		t.Fatalf("retained %d bytes across %d lines starting at %d", size, len(snap.lines), snap.first)
	}
}

func TestClosingSSHBrowserKeepsRemoteLogsRunning(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	canceled := false
	session.remoteLogs = &remoteLogView{cancel: func() { canceled = true }}
	state.tabMenu.open = true
	state.tabMenu.workspace = state.deck.ActiveWorkspace()
	state.clickTabMenu(hitTabMenuBrowserClose)
	if canceled {
		t.Fatal("closing the SSH browser stopped the log stream")
	}
}

func TestRemoteLogOutputAppliesConfiguredKeywordRules(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	custom := highlight.RGB(0x93, 0x46, 0xd2)
	state.highlighting.rules = []highlightRule{
		{Pattern: "pay[0-9]+", Regex: true, Color: custom},
		{Pattern: "pay", Color: highlight.Green},
		{Pattern: "应答", Color: highlight.Cyan},
		{Pattern: "界", Color: highlight.Blue, Off: true},
		{Pattern: "\u0301", Color: highlight.Blue},
	}
	state.recompileHighlights()
	view := &remoteLogView{buffer: &remoteLogBuffer{}, scroll: &ui.ScrollState{Viewport: 200}}
	view.buffer.append([]byte("hidden"))
	view.query.SetText("pay")
	line := "界PaY12应答 WARN"
	view.buffer.append([]byte(line))
	var canvas gfx.Canvas
	cell, _ := canvas.MonoCellSize(metrics.FontSizeM, gfx.MonoSystem)
	d := ui.DrawContext{Canvas: &canvas, Rect: gfx.Rect{Width: remoteLogTextInset + 5.1*cell, Height: 200}}
	paint := func() {
		canvas.Reset()
		view.buffer.snapshot(&view.snapshot)
		view.updateMatches()
		state.drawRemoteLogOutput(&d, view)
	}
	check := func(value string, color gfx.Color, column, row int) {
		t.Helper()
		for _, label := range canvas.Texts() {
			if label.Bounds.X < remoteLogTextLeft || label.Value != value {
				continue
			}
			if label.Style.Color == color && math.Abs(float64(label.Bounds.X-remoteLogTextLeft-float32(column)*cell)) < 0.1 && label.Bounds.Y == float32(row)*remoteLogRowHeight {
				return
			}
		}
		t.Errorf("missing %q at cell %d, row %d in color %+v", value, column, row, color)
	}
	paint()
	check("界", state.pal.warning, 0, 0)
	check("PaY", state.ruleColor(custom), 2, 0)
	check("12", state.ruleColor(custom), 0, 1)
	check("应", state.ruleColor(highlight.Cyan), 2, 1)
	check("答", state.ruleColor(highlight.Cyan), 0, 2)
	from, _ := view.selectionPoint(gfx.Point{X: view.textOrigin.X + 2*cell, Y: view.textOrigin.Y})
	to, _ := view.selectionPoint(gfx.Point{X: view.textOrigin.X + 2*cell, Y: view.textOrigin.Y + 2*remoteLogRowHeight})
	view.selection.Select(from, to)
	if copied, ok := view.selectedText(); !ok || copied != "PaY12应答" {
		t.Fatalf("copied a colored, wrapped match: %q", copied)
	}
	view.buffer.append([]byte("pay73"))
	view.buffer.append([]byte("PAY e\u0301"))
	paint()
	check("pay73", state.ruleColor(custom), 0, 4)
	check("e\u0301", state.ruleColor(highlight.Blue), 4, 5)
	// The shipped presets apply as they do in the terminal: WARN takes the
	// warning preset's color, the rest of the line keeps its severity color.
	state.highlighting.rules = defaultHighlightRules()
	state.recompileHighlights()
	paint()
	var shipped highlight.Color
	for _, rule := range state.highlighting.rules {
		if rule.Preset == "warning" {
			shipped = rule.Color
		}
	}
	check("界PaY", state.pal.warning, 0, 0)
	check("答 ", state.pal.warning, 0, 2)
	check("WA", state.ruleColor(shipped), 3, 2)
	check("RN", state.ruleColor(shipped), 0, 3)
	for i, rule := range state.highlighting.rules {
		if rule.Preset == "warning" {
			state.highlighting.rules[i].Color = custom
		}
	}
	state.recompileHighlights()
	paint()
	check("WA", state.ruleColor(custom), 3, 2)
	check("RN", state.ruleColor(custom), 0, 3)
	state.setHighlighting(false)
	paint()
	check("界PaY", state.pal.warning, 0, 0)
	check("pay73", state.pal.termFG, 0, 4)
}

func TestUnwrappedRemoteLogOnlyDrawsVisibleKeywordText(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	prefix := "界e\u0301"
	row := prefix + strings.Repeat("x", remoteLogLineLimit-len(prefix)-1) + "Z"
	marks := make([]highlight.Color, len(row))
	for i := range marks {
		marks[i] = highlight.Blue
	}
	marks[len(row)-1] = highlight.Green
	for _, tc := range []struct {
		width float32
		want  string
	}{{45, prefix + "xx"}, {0, ""}} { // the second x is partially visible at 45
		var canvas gfx.Canvas
		state.drawLogKeywords(&canvas, gfx.Rect{Width: tc.width, Height: remoteLogRowHeight}, gfx.TextStyle{Size: metrics.FontSizeM, Mono: true}, row, marks, 10)
		var visible strings.Builder
		for _, label := range canvas.Texts() {
			if label.Bounds.X >= tc.width {
				t.Fatalf("submitted a %d-byte label at x=%g beyond width %g", len(label.Value), label.Bounds.X, tc.width)
			}
			visible.WriteString(label.Value)
		}
		if got := visible.String(); got != tc.want {
			t.Fatalf("width %g painted %d bytes, want %q", tc.width, len(got), tc.want)
		}
	}
}

func TestRemoteLogWrapKeepsEveryByteOnItsCells(t *testing.T) {
	line := strings.Repeat("wide主语 abc ", 40)
	view := &remoteLogView{}
	view.snapshot = remoteLogSnapshot{lines: []string{line}, revision: 1}
	view.refreshRows(23)
	rows := view.rows
	if len(rows) < 2 {
		t.Fatalf("a %d-byte line at 23 cells made %d rows", len(line), len(rows))
	}
	var rebuilt strings.Builder
	for index, row := range rows {
		if index > 0 && rows[index-1].line != row.line {
			t.Fatalf("row %d moved to line %d", index, row.line)
		}
		if cells := remoteLogCells(line[row.start:row.end]); cells > 23 {
			t.Fatalf("row %d covers %d cells", index, cells)
		}
		rebuilt.WriteString(line[row.start:row.end])
	}
	if rebuilt.String() != line {
		t.Fatal("wrapping lost or changed bytes")
	}
}

func TestRemoteLogSelectionPointMapsWrappedRows(t *testing.T) {
	view := &remoteLogView{
		snapshot:   remoteLogSnapshot{lines: []string{"abcdefghij", "K"}, revision: 1},
		textOrigin: gfx.Point{X: 100, Y: 50},
		cellWidth:  10,
	}
	view.refreshRows(4)
	rows := view.rows
	if len(rows) != 4 || rows[1].start != 4 || rows[2].start != 8 || rows[3].line != 1 {
		t.Fatalf("wrapped rows = %+v", rows)
	}
	point := func(x, y float32) int {
		t.Helper()
		placed, ok := view.selectionPoint(gfx.Point{X: x, Y: y})
		if !ok {
			t.Fatal("no selection point")
		}
		return placed.Offset
	}
	// The second row begins at byte 4; two cells into it is byte 6.
	if got := point(100+15, 50+20+1); got != 6 {
		t.Fatalf("point in the second row = %d, want 6", got)
	}
	// The third row begins at byte 8; the first cell is byte 8.
	if got := point(100+3, 50+40+1); got != 8 {
		t.Fatalf("point in the third row = %d, want 8", got)
	}
	// Above the origin clamps to the row's first byte; below the last row
	// clamps to the last line's start.
	if got := point(90, 50+20+1); got != 4 {
		t.Fatalf("point left of the second row = %d, want 4", got)
	}
	if got := point(100+1, 400); got != 11 {
		t.Fatalf("point below the last row = %d, want 11", got)
	}
}

func TestRemoteLogWrapsAndCopiesSelection(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	path := remoteLogPath{Name: "App log", Path: "/var/log/app.log"}
	index := state.hostIndex(session.HostID)
	if index < 0 {
		t.Fatal("the session host is not in the catalog")
	}
	state.hosts[index].RemoteLogPaths = []remoteLogPath{path}
	long := strings.Repeat("spring boot request ", 120)
	fake.streamCommand = func(ctx context.Context, command string, _ int, line func([]byte) bool) error {
		line([]byte("\n"))
		line([]byte(long + "\n"))
		line([]byte("ERROR second line\n"))
		<-ctx.Done()
		return ctx.Err()
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Server logs", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(path.Name + " " + path.Path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(session.remoteLogs.snapshot.lines) < 2 && time.Now().Before(deadline) {
		if err := view.Resize(1200, 800); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if len(session.remoteLogs.snapshot.lines) != 2 {
		t.Fatalf("the stream reached %d lines", len(session.remoteLogs.snapshot.lines))
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	rows := session.remoteLogs.rows
	if len(rows) < 3 {
		t.Fatalf("the long line was not wrapped: %d rows", len(rows))
	}
	// The tail of the long line is painted in its last row, not clipped away.
	last := rows[len(rows)-2]
	tail := session.remoteLogs.snapshot.lines[last.line][last.start:last.end]
	found := false
	for _, painted := range view.Snapshot().Texts {
		if painted.Value == tail {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("the wrapped tail %q is not painted", tail)
	}
	if max := session.remoteLogs.scroll.Max(); max <= 0 {
		t.Fatal("the wrapped log has no scroll range")
	}

	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	selectAll := gfx.KeyEvent{Text: "a", Modifiers: keymap.Primary, Target: hitRemoteLogOutput}
	if result := state.Shortcut(selectAll); !result.Handled || session.remoteLogs.selection.Empty() {
		t.Fatalf("select all = %+v, selection %+v", result, session.remoteLogs.selection)
	}
	copyChord := gfx.KeyEvent{Text: "c", Modifiers: keymap.Primary, Target: hitRemoteLogOutput}
	if result := state.Shortcut(copyChord); !result.Handled {
		t.Fatal("the copy chord did not reach the log output")
	}
	if want := long + "\nERROR second line"; copied != want {
		t.Fatalf("copied %q, want %q", copied, want)
	}

	// A drag inside the first wrapped row selects source bytes, not cells of the
	// panel: the copied text is the line's own opening.
	origin, cell := session.remoteLogs.textOrigin, session.remoteLogs.cellWidth
	drag := func(kind gfx.PointerEventKind, x, y float32) gfx.EventResult {
		return state.Pointer(gfx.PointerEvent{
			Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: y,
			Target: hitRemoteLogOutput, Captured: kind != gfx.PointerDown,
		})
	}
	if result := drag(gfx.PointerDown, origin.X+1, origin.Y+1); !result.Handled {
		t.Fatal("pressing the log output did not start a selection")
	}
	drag(gfx.PointerMove, origin.X+cell*3+1, origin.Y+1)
	drag(gfx.PointerUp, origin.X+cell*3+1, origin.Y+1)
	copied = ""
	state.Shortcut(copyChord)
	if copied != long[:3] {
		t.Fatalf("dragged copy = %q, want %q", copied, long[:3])
	}
}

func TestRemoteLogSelectionFollowsRotation(t *testing.T) {
	buffer := new(remoteLogBuffer)
	for index := range remoteLogBufferLines + 3 {
		buffer.append(fmt.Appendf(nil, "line %d\n", index))
	}
	view := &remoteLogView{buffer: buffer}
	buffer.snapshot(&view.snapshot)
	view.refreshRows(40)
	if !view.selectAll() {
		t.Fatal("select all left nothing to copy")
	}
	selected, ok := view.selectedText()
	if !ok || !strings.HasPrefix(selected, "line 3\n") {
		t.Fatalf("selection starts %q", selected[:min(len(selected), 20)])
	}
	buffer.append([]byte("extra one\n"))
	buffer.append([]byte("extra two\n"))
	buffer.snapshot(&view.snapshot)
	view.refreshRows(40)
	// The two lines that rotated out moved the text, and the selection with it:
	// the copy starts at the first line still retained and keeps the old end.
	selected, ok = view.selectedText()
	if !ok || !strings.HasPrefix(selected, "line 5\n") {
		t.Fatalf("rotated selection starts %q", selected[:min(len(selected), 20)])
	}
	if strings.Contains(selected, "extra one") {
		t.Fatal("the selection grew into lines it did not cover")
	}
}

func remoteLogVisibleTexts(snap app.Snapshot) (gfx.Rect, []string) {
	var out gfx.Rect
	for _, hit := range snap.Hits {
		if hit.ID == hitRemoteLogOutput {
			out = hit.Bounds
		}
	}
	var texts []string
	if out.Width <= 0 || out.Height <= 0 {
		return out, texts
	}
	for _, item := range snap.Texts {
		cx := item.Bounds.X + item.Bounds.Width/2
		cy := item.Bounds.Y + item.Bounds.Height/2
		if cx >= out.X && cx <= out.X+out.Width && cy >= out.Y && cy <= out.Y+out.Height {
			texts = append(texts, item.Value)
		}
	}
	return out, texts
}

func TestRemoteLogOutputVisibleAcrossSmallWindowAndResize(t *testing.T) {
	waitLines := func(t *testing.T, state *State, view *headless.Session, session *Session, want, w, h int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for len(session.remoteLogs.snapshot.lines) < want && time.Now().Before(deadline) {
			state.Wake()
			if err := view.Resize(w, h); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
		if len(session.remoteLogs.snapshot.lines) < want {
			t.Fatalf("stream reached %d lines, want %d", len(session.remoteLogs.snapshot.lines), want)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("opening in small window with wrapped lines follows tail", func(t *testing.T) {
		state, _, fake, _ := liveSession(t)
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		ws := state.deck.ActiveWorkspace()
		ctx, _ := state.deck.Context(ws)
		ctx.Kind, ctx.Open, ctx.Width = layoutcore.ContextSFTP, true, 420
		setPanelSide(t, state, sidePanelFiles, true)
		if err := state.deck.SetContext(ws, ctx); err != nil {
			t.Fatal(err)
		}
		path := remoteLogPath{Name: "App log", Path: "/var/log/app.log"}
		state.hosts[state.hostIndex(session.HostID)].RemoteLogPaths = []remoteLogPath{path}
		fake.streamCommand = func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
			line([]byte("\n"))
			for i := range 200 {
				line(fmt.Appendf(nil, "INFO row-%04d %s tail-%04d\n", i, strings.Repeat("a", 400), i))
			}
			<-ctx.Done()
			return ctx.Err()
		}
		view, err := headless.Open(state.WindowConfig(app.Config{
			Title: "Server logs", Width: 960, Height: 620, Tree: Tree(),
			Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
			OnResize: state.Resize, OnWake: state.Wake,
		}), nil, headless.Options{Scale: 1.25})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(path.Name + " " + path.Path); err != nil {
			t.Fatal(err)
		}
		waitLines(t, state, view, session, 200, 960, 620)
		assertTail := func(stage string) {
			t.Helper()
			rv := session.remoteLogs
			if !rv.follow || !rv.scroll.AtEnd() {
				t.Fatalf("%s: follow=%v atEnd=%v offset=%g max=%g", stage, rv.follow, rv.scroll.AtEnd(), rv.scroll.Offset, rv.scroll.Max())
			}
			out, texts := remoteLogVisibleTexts(view.Snapshot())
			joined := strings.Join(texts, "")
			if len(texts) == 0 || !strings.Contains(joined, "tail-0199") {
				t.Fatalf("%s: tail-0199 not visible in output %+v (painted %d texts: %v)", stage, out, len(texts), texts)
			}
		}
		assertTail("small-960x620")
		if err := view.Resize(1920, 1080); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		assertTail("maximized-1920x1080")
		if err := view.Resize(960, 620); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		assertTail("restored-960x620")
	})

	t.Run("shrinking from large window keeps short logs visible instead of pushing them up", func(t *testing.T) {
		state, _, fake, _ := liveSession(t)
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		path := remoteLogPath{Name: "App log", Path: "/var/log/app.log"}
		state.hosts[state.hostIndex(session.HostID)].RemoteLogPaths = []remoteLogPath{path}
		fake.streamCommand = func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
			line([]byte("\n"))
			for i := range 15 {
				line(fmt.Appendf(nil, "INFO short-line-%02d\n", i))
			}
			<-ctx.Done()
			return ctx.Err()
		}
		view, err := headless.Open(state.WindowConfig(app.Config{
			Title: "Server logs", Width: 1600, Height: 1000, Tree: Tree(),
			Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
			OnResize: state.Resize, OnWake: state.Wake,
		}), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(state.messages.RemoteLogs.Expand); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(path.Name + " " + path.Path); err != nil {
			t.Fatal(err)
		}
		waitLines(t, state, view, session, 15, 1600, 1000)
		for _, sz := range [][2]int{{960, 620}, {800, 420}, {1600, 1000}} {
			if err := view.Resize(sz[0], sz[1]); err != nil {
				t.Fatal(err)
			}
			out, texts := remoteLogVisibleTexts(view.Snapshot())
			joined := strings.Join(texts, "")
			if len(texts) == 0 || !strings.Contains(joined, "short-line-14") {
				t.Fatalf("resize %dx%d immediate: short-line-14 not visible in %+v (offset=%g max=%g content=%g vp=%g, texts=%v)",
					sz[0], sz[1], out, session.remoteLogs.scroll.Offset, session.remoteLogs.scroll.Max(),
					session.remoteLogs.scroll.Content, session.remoteLogs.scroll.Viewport, texts)
			}
			if !session.remoteLogs.follow || !session.remoteLogs.scroll.AtEnd() {
				t.Fatalf("resize %dx%d: follow=%v atEnd=%v", sz[0], sz[1], session.remoteLogs.follow, session.remoteLogs.scroll.AtEnd())
			}
		}
	})
}

func TestRemoteLogManualScrollSearchAndPathSwitchKeepOutputVisible(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	p1 := remoteLogPath{Name: "Log 1", Path: "/var/log/a.log"}
	p2 := remoteLogPath{Name: "Log 2", Path: "/var/log/b.log"}
	state.hosts[state.hostIndex(session.HostID)].RemoteLogPaths = []remoteLogPath{p1, p2}
	fake.streamCommand = func(ctx context.Context, command string, _ int, line func([]byte) bool) error {
		line([]byte("\n"))
		tag := "logA"
		if strings.Contains(command, "/var/log/b.log") {
			tag = "logB"
		}
		for i := range 200 {
			line(fmt.Appendf(nil, "INFO %s-%04d %s\n", tag, i, strings.Repeat("x", 300)))
		}
		line(fmt.Appendf(nil, "ERROR %s-needle\n", tag))
		<-ctx.Done()
		return ctx.Err()
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Server logs", Width: 960, Height: 620, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(p1.Name + " " + p1.Path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(session.remoteLogs.snapshot.lines) < 201 && time.Now().Before(deadline) {
		state.Wake()
		if err := view.Resize(960, 620); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	out, texts := remoteLogVisibleTexts(view.Snapshot())
	if !session.remoteLogs.follow || !strings.Contains(strings.Join(texts, ""), "logA-needle") {
		t.Fatalf("initial tail missing: follow=%v texts=%v", session.remoteLogs.follow, texts)
	}

	// Scroll up manually: auto-scroll turns off and scrolled content stays visible.
	if err := view.Scroll(gfx.ScrollEvent{X: out.X + 20, Y: out.Y + 20, DeltaY: -300}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if session.remoteLogs.follow || session.remoteLogs.scroll.AtEnd() {
		t.Fatalf("scrolling up did not pause follow: follow=%v atEnd=%v", session.remoteLogs.follow, session.remoteLogs.scroll.AtEnd())
	}

	// A single Paint at a much wider size shrinks wrapped content height below
	// the prior offset: the slot must stay within the viewport (not culled).
	var widerCanvas gfx.Canvas
	state.Paint(&widerCanvas, gfx.Size{Width: 1600, Height: 620})
	if session.remoteLogs.follow {
		t.Fatal("widening the window while paused unexpectedly re-enabled follow")
	}
	widerVisible := 0
	for _, item := range widerCanvas.Texts() {
		if strings.Contains(item.Value, "xxxx") || strings.Contains(item.Value, "logA-") {
			widerVisible++
		}
	}
	if widerVisible == 0 {
		t.Fatalf("single paint after widening drew no log rows (offset=%g max=%g content=%g textOrigin=%+v)",
			session.remoteLogs.scroll.Offset, session.remoteLogs.scroll.Max(), session.remoteLogs.scroll.Content, session.remoteLogs.textOrigin)
	}

	// Restore headless state to 960x620 paused, then search for a single line:
	// resetting scroll to 0 must show the match immediately instead of culling it.
	if err := view.Resize(960, 620); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel("Find in log"); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("logA-needle"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	_, searchTexts := remoteLogVisibleTexts(view.Snapshot())
	if !strings.Contains(strings.Join(searchTexts, ""), "logA-needle") {
		t.Fatalf("search match not visible while paused: offset=%g textOrigin=%+v texts=%v",
			session.remoteLogs.scroll.Offset, session.remoteLogs.textOrigin, searchTexts)
	}

	// Clear search and switch to a second log path while paused: follow must
	// re-enable and show the new log's tail.
	session.remoteLogs.query.SetText("")
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(p2.Name + " " + p2.Path); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for (session.remoteLogs.selected != p2 || len(session.remoteLogs.snapshot.lines) < 201) && time.Now().Before(deadline) {
		state.Wake()
		if err := view.Resize(960, 620); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	_, p2Texts := remoteLogVisibleTexts(view.Snapshot())
	if !session.remoteLogs.follow || !session.remoteLogs.scroll.AtEnd() || !strings.Contains(strings.Join(p2Texts, ""), "logB-needle") {
		t.Fatalf("switching paths did not resume follow at tail: follow=%v atEnd=%v texts=%v",
			session.remoteLogs.follow, session.remoteLogs.scroll.AtEnd(), p2Texts)
	}
}
