//go:build darwin || windows || linux

package workbench

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/outputlog"
)

// settingsView opens the workbench with one settings page shown and returns its
// headless view, so a test can read the rows the page marks.
func settingsView(t *testing.T, state *State, category settingsCategory, tab settingsTab) *headless.Session {
	t.Helper()
	state.Click(hitSettings)
	state.selectSettingsCategory(category)
	state.selectSettingsTab(tab)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1280, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	return view
}

// frame paints the view once more, after a test changed a setting and saved it.
func frame(t *testing.T, view *headless.Session) {
	t.Helper()
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
}

// markedRowsOf are the rows the page says it marked, in the order they are drawn.
func markedRowsOf(state *State) []gfx.Rect {
	rows := state.settings.declared.marked
	rects := make([]gfx.Rect, 0, len(rows))
	for _, row := range rows {
		rects = append(rects, row.row.Rect())
	}
	return rects
}

// markedLabelsOf are the words of the rows the page marked: the row that shows
// the option is the row the change is drawn on.
func markedLabelsOf(state *State) []string {
	rows := state.settings.declared.marked
	labels := make([]string, 0, len(rows))
	for _, row := range rows {
		labels = append(labels, row.label)
	}
	return labels
}

// markedIs asserts the page marked these rows and no others.
func markedIs(t *testing.T, state *State, want ...string) {
	t.Helper()
	got := markedLabelsOf(state)
	if !slices.Equal(got, want) {
		t.Fatalf("marked rows = %q, want %q", got, want)
	}
}

// stripe reports whether the row paints the stripe it is marked with.
func stripe(t *testing.T, view *headless.Session, row gfx.Rect) bool {
	t.Helper()
	for _, primitive := range view.Snapshot().Primitives {
		bounds := primitive.Bounds
		if bounds.Width != settingsChangedMarkWidth || bounds.Height <= 0 {
			continue
		}
		if bounds.X < row.X || bounds.X > row.X+settingsChangedMarkInset+settingsChangedMarkWidth {
			continue
		}
		if bounds.Y+bounds.Height < row.Y || bounds.Y > row.Bottom() {
			continue
		}
		return true
	}
	return false
}

// A page marks the rows whose option the saved state holds away from the
// defaults: changing one setting draws the mark on its row, putting the page back
// to the defaults takes it away again, and a row that names the several fields
// one option saves is marked by a change to any of them.
func TestChangedSettingsCarryAMark(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := settingsView(t, state, settingsGeneral, settingsTabNone)

	if rows := markedRowsOf(state); len(rows) != 0 {
		t.Fatalf("a page nothing changed marks %d rows", len(rows))
	}

	// Turn one setting away from its default, through the page's own switch.
	state.Click(hitSettingsOutputAlerts)
	frame(t, view)
	rows := markedRowsOf(state)
	if len(rows) != 1 {
		t.Fatalf("changing one setting marks %d rows, want 1", len(rows))
	}
	if !stripe(t, view, rows[0]) {
		t.Fatal("the changed row painted no stripe")
	}

	// Putting the page back takes the mark away with the change.
	clickSnapshotHit(t, view, hitSettingsRestoreDefaults)
	clickSnapshotHit(t, view, hitFormSubmit)
	frame(t, view)
	markedIs(t, state)

	// The completion mode saves three fields: the mode and the two switches it
	// replaced. One of the switches changed alone still marks the row that edits
	// all three, because the row names them.
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalAssist)
	frame(t, view)
	if rows := markedRowsOf(state); len(rows) != 0 {
		t.Fatalf("the assist page nothing changed marks %d rows", len(rows))
	}
	state.history.suggestOff = true
	state.save()
	frame(t, view)
	rows = markedRowsOf(state)
	if len(rows) != 1 {
		t.Fatalf("changing a field of the completion option marks %d rows, want 1", len(rows))
	}
	if !stripe(t, view, rows[0]) {
		t.Fatal("the completion row painted no stripe")
	}

	// The rows the pages gained since this branch was cut are marked the same
	// way: a setting the build hides the tab icons with is a setting like any
	// other, and its row names the field. The row sits below the fold, where the
	// stripe is cut, so this reads the mark and not the ink.
	state.selectSettingsCategory(settingsAppearance)
	state.tabIconsHidden = true
	state.save()
	frame(t, view)
	rows = markedRowsOf(state)
	if len(rows) != 1 {
		t.Fatalf("hiding the tab icons marks %d rows, want 1", len(rows))
	}
	if !slices.Contains(state.settings.declared.changed, "tab_icons_hidden") {
		t.Fatal("the tab icons row names no changed field")
	}
}

// A record several rows edit must mark the one row that changed it: the find
// preferences, the auto log and the container shell each save one record for
// rows apart, so a change to one part marks that part's row and no other.
func TestChangedSettingsMarkOnlyTheRowThatChanged(t *testing.T) {
	cases := []struct {
		name string
		// change is the setting the user moved, as the row that edits it writes it.
		change func(state *State)
		want   func(state *State) []string
	}{
		{
			name:   "the find highlight's opacity",
			change: func(state *State) { state.terminalFindPrefs.Opacity = 40 },
			want:   func(state *State) []string { return []string{state.messages.FindSettings.Opacity} },
		},
		{
			name:   "the find highlight's color",
			change: func(state *State) { state.terminalFindPrefs.Foreground = "#101010" },
			want:   func(state *State) []string { return []string{state.messages.FindSettings.Foreground} },
		},
		{
			name:   "the auto log's days",
			change: func(state *State) { state.autoLog = autoLogSettings{Days: 7} },
			want:   func(state *State) []string { return []string{state.messages.Tools.AutoLogRetention} },
		},
		{
			name:   "the auto log's folder",
			change: func(state *State) { state.autoLog = autoLogSettings{Directory: "/var/log/motty"} },
			want:   func(state *State) []string { return []string{state.messages.Tools.AutoLogFolder} },
		},
		{
			name: "the auto log's switch",
			change: func(state *State) {
				state.autoLog = autoLogSettings{Enabled: true, Directory: "/var/log/motty"}
			},
			// Turning logging on needs a folder, so the switch's change comes with
			// the folder's: the two rows mark, and the retention's does not.
			want: func(state *State) []string {
				return []string{state.messages.Tools.AutoLogRow, state.messages.Tools.AutoLogFolder}
			},
		},
		{
			name:   "the auto log's segment size",
			change: func(state *State) { state.autoLog = autoLogSettings{FileSizeMB: 2 * outputlog.DefaultSegmentMiB} },
			want:   func(state *State) []string { return []string{state.messages.Tools.AutoLogSegment} },
		},
		{
			name:   "the auto log's kept files",
			change: func(state *State) { state.autoLog = autoLogSettings{KeepFiles: 2 * outputlog.DefaultMaxFiles} },
			want:   func(state *State) []string { return []string{state.messages.Tools.AutoLogKeep} },
		},
		{
			name:   "the container shell's mode",
			change: func(state *State) { state.containerShellMode = containerShellSh },
			want:   func(state *State) []string { return []string{state.messages.Tools.ContainerShellRow} },
		},
		{
			name: "the container shell's command",
			change: func(state *State) {
				state.containerShellMode = containerShellCustom
				state.containerShellCommand = "/usr/local/bin/xsh"
			},
			want: func(state *State) []string {
				return []string{state.messages.Tools.ContainerShellRow, state.messages.Tools.ContainerShellCustomRow}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			view := settingsView(t, state, settingsTerminal, settingsTabTerminalBehavior)
			c.change(state)
			state.save()
			frame(t, view)
			markedIs(t, state, c.want(state)...)
		})
	}
}

// The rows the pages gained after this branch was cut must mark their own
// option: the horizontal tab width has two rows that write two fields, and the
// command blocks are a setting like any other on the display page.
func TestChangedSettingsMarkTheRowsThePagesGained(t *testing.T) {
	t.Run("the tab width mode", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		view := settingsView(t, state, settingsAppearance, settingsTabNone)
		state.horizontalTabWidthMode = tabWidthUniform
		state.save()
		frame(t, view)
		markedIs(t, state, state.messages.SettingsHorizontalTabWidthMode)
	})
	t.Run("the command blocks", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		view := settingsView(t, state, settingsTerminal, settingsTabTerminalDisplay)
		state.terminalCommandBlocks = true
		state.save()
		frame(t, view)
		markedIs(t, state, state.messages.SettingsTerminalCommandBlocks)
	})
	t.Run("the RDP receive files switch", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		// Upstream moved this switch beside the file transfer rows, and its field
		// to the Files page's Restore list with it.
		view := settingsView(t, state, settingsFiles, settingsTabNone)
		state.rdpConfirmFiles = true
		state.save()
		frame(t, view)
		markedIs(t, state, state.messages.SettingsRDPConfirmFiles)
	})
	t.Run("the scrollback limit", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		view := settingsView(t, state, settingsTerminal, settingsTabTerminalDisplay)
		state.terminalScrollbackUnlimited = true
		state.save()
		frame(t, view)
		markedIs(t, state, state.messages.ScrollbackUnlimited)
	})
}

// The appearance row is drawn as its own flow of preview cards, so the mark is
// taken by hand there: choosing the other look marks that row, and the default
// written back is no change.
func TestChangedSettingsMarkTheAppearanceRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := settingsView(t, state, settingsAppearance, settingsTabNone)
	markedIs(t, state)

	state.appearanceMode = appearancePinnedLight
	state.save()
	frame(t, view)
	markedIs(t, state, state.messages.SettingsAppearance)
	if rows := markedRowsOf(state); len(rows) != 1 || !stripe(t, view, rows[0]) {
		t.Fatal("the appearance row painted no stripe")
	}

	// Choosing the look the window opened with is the default another way.
	state.appearanceMode = appearancePinnedDark
	state.save()
	frame(t, view)
	markedIs(t, state)

	// Restoring the page puts the look back and takes the mark with it.
	state.appearanceMode = appearancePinnedLight
	state.save()
	frame(t, view)
	markedIs(t, state, state.messages.SettingsAppearance)
	clickSnapshotHit(t, view, hitSettingsRestoreDefaults)
	clickSnapshotHit(t, view, hitFormSubmit)
	frame(t, view)
	markedIs(t, state)
}

// A save another window made is refused, and the recovery reads the store back
// before it writes: a setting it adopts there marks its row too.
func TestChangedSettingsMarksFollowAConflictRecovery(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	first := newTestState(t, options)
	second := newTestState(t, options)

	// The first window moves the toolbar, which the store shares with the second.
	if !first.setTerminalToolbarPosition(terminalToolbarLeft) {
		t.Fatal("the toolbar did not move")
	}
	if err := first.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	// The second still holds the base it read: its own save is refused, and the
	// recovery lays the first window's record over it before writing.
	addHostLabelled(second, "second window")
	if err := second.saveWithResult(); err != nil {
		t.Fatalf("the recovered save failed: %v", err)
	}
	if second.terminalToolbarPosition != terminalToolbarLeft {
		t.Fatalf("the recovery adopted no toolbar position: %v", second.terminalToolbarPosition)
	}

	// The page marks what the recovery wrote, not what it had before.
	settingsView(t, second, settingsGeneral, settingsTabNone)
	markedIs(t, second, second.messages.SettingsToolbarPosition)
}

// The rows main added alongside this branch mark the option each one edits, and
// the editor row names the flag a confirmation records beside the editor picked.
func TestChangedSettingsMarkTheRowsMainAdded(t *testing.T) {
	cases := []struct {
		name     string
		category settingsCategory
		tab      settingsTab
		change   func(state *State)
		want     func(state *State) []string
		// inView says the row sits above the fold, where the stripe is drawn
		// whole: the rows below it mark the same way, cut where they leave the
		// page.
		inView bool
	}{
		{
			name:     "the terminal's kept margins",
			category: settingsTerminal,
			tab:      settingsTabTerminalDisplay,
			change:   func(state *State) { state.terminalKeepMargins = true },
			want:     func(state *State) []string { return []string{state.messages.Tools.TerminalKeepMargins} },
		},
		{
			name:     "the tab's IP suffix",
			category: settingsTerminal,
			tab:      settingsTabTerminalBehavior,
			change:   func(state *State) { state.tabIPSuffix = true },
			want:     func(state *State) []string { return []string{state.messages.SettingsTabIPSuffix} },
			inView:   true,
		},
		{
			name:     "the global login command",
			category: settingsConnection,
			tab:      settingsTabNone,
			change:   func(state *State) { state.globalLoginCommand = "cd /srv" },
			want:     func(state *State) []string { return []string{state.messages.Tools.GlobalLoginCommand} },
		},
		{
			name:     "the editor's file opening",
			category: settingsFiles,
			tab:      settingsTabNone,
			change:   func(state *State) { state.defaultEditorOpensFiles = false },
			want:     func(state *State) []string { return []string{state.messages.Tools.FilesEditor} },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			view := settingsView(t, state, c.category, c.tab)
			c.change(state)
			state.save()
			frame(t, view)
			markedIs(t, state, c.want(state)...)
			if rows := markedRowsOf(state); len(rows) != 1 {
				t.Fatalf("changing %s marks %d rows, want 1", c.name, len(rows))
			} else if c.inView && !stripe(t, view, rows[0]) {
				t.Fatalf("changing %s painted no stripe on its row", c.name)
			}
			// Restoring the page puts the option back and takes the mark with it.
			clickSnapshotHit(t, view, hitSettingsRestoreDefaults)
			clickSnapshotHit(t, view, hitFormSubmit)
			frame(t, view)
			markedIs(t, state)
		})
	}
}

// The value a row shows as the default is not a change: the margin switch off,
// no global command, the editor that opens files.
func TestChangedSettingsReadTheRowsMainAddedDefaultsAsNoChange(t *testing.T) {
	cases := []struct {
		name     string
		category settingsCategory
		tab      settingsTab
		write    func(state *State)
	}{
		{
			name:     "the kept margins at the default",
			category: settingsTerminal,
			tab:      settingsTabTerminalDisplay,
			write:    func(state *State) { state.terminalKeepMargins = false },
		},
		{
			name:     "the IP suffix at the default",
			category: settingsTerminal,
			tab:      settingsTabTerminalBehavior,
			write:    func(state *State) { state.tabIPSuffix = false },
		},
		{
			name:     "no global login command",
			category: settingsConnection,
			tab:      settingsTabNone,
			write:    func(state *State) { state.globalLoginCommand = "" },
		},
		{
			name:     "the editor that opens files",
			category: settingsFiles,
			tab:      settingsTabNone,
			write:    func(state *State) { state.defaultEditorOpensFiles = true },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			view := settingsView(t, state, c.category, c.tab)
			c.write(state)
			state.save()
			frame(t, view)
			markedIs(t, state)
		})
	}
}

// A record whose part the page shows as another value is not a change: the auto
// log keeps its output for the thirty days the row shows when the record leaves
// the days at 0, and the find preferences show the colors they default to when
// the record says nothing about them.
func TestChangedSettingsReadEquivalentDefaultsAsNoChange(t *testing.T) {
	cases := []struct {
		name   string
		change func(state *State)
	}{
		{name: "the retention the default keeps", change: func(state *State) { state.autoLog = autoLogSettings{Days: 30} }},
		{name: "the retention left at zero", change: func(state *State) { state.autoLog = autoLogSettings{Days: 0} }},
		{
			name:   "the segment size written as the default",
			change: func(state *State) { state.autoLog = autoLogSettings{FileSizeMB: outputlog.DefaultSegmentMiB} },
		},
		{name: "the segment size left at zero", change: func(state *State) { state.autoLog = autoLogSettings{FileSizeMB: 0} }},
		{
			name:   "the kept files written as the default",
			change: func(state *State) { state.autoLog = autoLogSettings{KeepFiles: outputlog.DefaultMaxFiles} },
		},
		{name: "the kept files left at zero", change: func(state *State) { state.autoLog = autoLogSettings{KeepFiles: 0} }},
		{name: "the find colors the record leaves out", change: func(state *State) { state.terminalFindPrefs = terminalFindPreferences{} }},
		{name: "the find colors written as the defaults", change: func(state *State) { state.terminalFindPrefs = defaultTerminalFindPreferences }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			view := settingsView(t, state, settingsTerminal, settingsTabTerminalBehavior)
			c.change(state)
			state.save()
			frame(t, view)
			markedIs(t, state)
		})
	}
}

// A window the application drives writes its saves off the window thread. The
// marks follow what that writer put in the store, so a setting changed in a real
// window shows its stripe once the save lands, and putting it back clears it.
func TestChangedSettingsMarksFollowAnAsynchronousSave(t *testing.T) {
	state := newTestState(t, testOptions(t))
	posted := make(chan func(), 64)
	state.SetPost(func(fn func()) { posted <- fn })
	t.Cleanup(func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	})
	view := settingsView(t, state, settingsAppearance, settingsTabNone)
	// The writer hands its outcome to the window through a post, as the
	// application's loop delivers it; until that post runs, the window has not
	// read the save back.
	settle := func() {
		t.Helper()
		state.settleSaves()
		for {
			select {
			case fn := <-posted:
				fn()
				continue
			default:
			}
			break
		}
		frame(t, view)
	}

	// The window saves off its own thread: the change is queued, not written yet.
	state.animationsOff = true
	state.save()
	settle()
	markedIs(t, state, state.messages.SettingsAnimations)
	if rows := markedRowsOf(state); len(rows) != 1 || !stripe(t, view, rows[0]) {
		t.Fatal("the row an asynchronous save changed painted no stripe")
	}

	// Putting the setting back clears the mark the same way.
	state.animationsOff = false
	state.save()
	settle()
	markedIs(t, state)
}

// Putting the page back to the defaults takes the mark off every row it marked,
// one part of a record or several at once.
func TestChangedSettingsClearTheMarksOnRestore(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := settingsView(t, state, settingsTerminal, settingsTabTerminalBehavior)
	state.autoLog = autoLogSettings{Enabled: true, Directory: "/var/log/motty", Days: 7, FileSizeMB: 2 * outputlog.DefaultSegmentMiB, KeepFiles: 2 * outputlog.DefaultMaxFiles}
	state.terminalFindPrefs.Opacity = 40
	state.containerShellMode = containerShellCustom
	state.containerShellCommand = "/usr/local/bin/xsh"
	state.save()
	frame(t, view)
	// The page draws the container shell and the auto log above the find rows, so
	// the marks come in that order.
	markedIs(t, state,
		state.messages.Tools.ContainerShellRow,
		state.messages.Tools.ContainerShellCustomRow,
		state.messages.Tools.AutoLogRow,
		state.messages.Tools.AutoLogFolder,
		state.messages.Tools.AutoLogRetention,
		state.messages.Tools.AutoLogSegment,
		state.messages.Tools.AutoLogKeep,
		state.messages.FindSettings.Opacity)
	clickSnapshotHit(t, view, hitSettingsRestoreDefaults)
	clickSnapshotHit(t, view, hitFormSubmit)
	frame(t, view)
	markedIs(t, state)
}
