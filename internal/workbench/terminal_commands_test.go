package workbench

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

const (
	commandTestA = "\x1b]133;A;motty=t\x07"
	commandTestB = "\x1b]133;B;motty=t\x07"
	commandTestC = "\x1b]133;C;motty=t\x07"
	commandTestD = "\x1b]133;D;0;motty=t\x07"
)

func commandTestTerminal(t *testing.T, cols, rows int) *terminal {
	t.Helper()
	terminal := newTerminalWithScrollback(cols, rows, 100)
	terminal.screen.SetPromptToken("t")
	terminal.setCommandBlocks(true)
	return terminal
}

func feedCommandBlock(t *testing.T, terminal *terminal, name, output string) {
	t.Helper()
	terminal.screen.Write([]byte(commandTestA + "$ " + commandTestB + name + "\r\n" + commandTestC +
		output + commandTestD + commandTestA + "$ " + commandTestB))
}

func TestTerminalCommandLayoutFoldsOnlyCompletedOutput(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 6)
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")

	expanded := terminal.commandLayout(6)
	expandedTotal := expanded.total
	block := expanded.lines[0].block
	if block == 0 {
		t.Fatal("the prompt row is outside its command block")
	}
	if !terminal.toggleCommandBlock(block, 6) {
		t.Fatal("the completed command did not collapse")
	}
	folded := terminal.commandLayout(6)
	for _, row := range folded.lines {
		text := termRowText(row.row)
		if text == "first" || text == "second" {
			t.Fatalf("folded layout still contains output %q", text)
		}
	}
	if got := termRowText(folded.lines[0].row); got != "$ show" {
		t.Fatalf("folded command header = %q, want prompt and command", got)
	}
	if folded.lines[0].folded != true {
		t.Fatal("command header does not report its folded state")
	}
	if folded.total != expandedTotal-2 {
		t.Fatalf("display total changed from %d to %d, want two hidden output rows", expandedTotal, folded.total)
	}

	if !terminal.toggleCommandBlock(block, 6) {
		t.Fatal("the command did not expand again")
	}
	again := terminal.commandLayout(6)
	if again.total != expandedTotal {
		t.Fatalf("expanded total = %d, want %d", again.total, expandedTotal)
	}
	found := false
	for _, row := range again.lines {
		found = found || termRowText(row.row) == "first"
	}
	if !found {
		t.Fatal("expanding did not restore the output row")
	}
}

func TestTerminalCommandLayoutPullsEarlierHistoryUpWhenFolding(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 4)
	terminal.screen.Write([]byte("old-one\r\nold-two\r\n"))
	feedCommandBlock(t, terminal, "show", "new-one\r\nnew-two\r\nnew-three\r\n")

	block := terminal.commandLayout(4).lines[0].block
	if !terminal.toggleCommandBlock(block, 4) {
		t.Fatal("the completed command did not collapse")
	}
	folded := terminal.commandLayout(4)
	var texts []string
	for _, row := range folded.lines {
		texts = append(texts, termRowText(row.row))
	}
	if texts[0] != "old-one" || texts[1] != "old-two" {
		t.Fatalf("folded viewport = %q, want earlier history to fill the output space", texts)
	}
}

func TestTerminalCommandRailHitTogglesTheBlock(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	geometry := state.terminalWindowLayout(session.ID)
	canvas := &gfx.Canvas{}
	canvas.BeginFrame()
	state.paintGridControl(canvas, session, geometry, true)
	canvas.EndFrame()
	block := terminal.screen.CommandBlocks()[0].ID
	button, ok := canvas.HitBounds(terminal.commandFoldID(block))
	if !ok {
		t.Fatal("painting the terminal did not declare the fold button")
	}
	if button.Height != 3*state.cellHeight {
		t.Fatalf("rail height = %v, want prompt plus both output rows", button.Height)
	}
	x, y := button.X+button.Width/2, button.Y+button.Height-1
	if state.commandFoldAt(session, x, y) != block || state.commandFoldAt(session, x, y+1) != 0 {
		t.Fatal("hit area must end at the last output row")
	}
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: terminal.commandFoldID(block), X: x, Y: y, Viewport: state.viewport,
	})
	if !result.Handled || !result.Repaint {
		t.Fatalf("fold button event = %+v, want handled repaint", result)
	}
	if terminal.presentedCommandRow(0).folded != true {
		t.Fatal("the block did not become folded")
	}
	if state.commandFoldAt(session, x, button.Y+1) != block || state.commandFoldAt(session, x, y) != 0 || terminal.presentedCommandRow(0).hiddenRows != 2 {
		t.Fatal("folded hit area should be the header alone with two hidden rows")
	}
}

func TestTerminalCommandRailMiddleClickMenuOpensWithBlock(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	state.terminalMiddleClick = terminalMiddleClickMenu
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	block := terminal.screen.CommandBlocks()[0].ID
	geometry := state.terminalWindowLayout(session.ID)
	left, width := state.commandRail(terminal, geometry)
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle,
		Target: terminal.commandFoldID(block), X: left + width/2, Y: geometry.top + state.cellHeight/2, Viewport: state.viewport})
	if !result.Handled || !state.terminalMenu.open || state.terminalMenu.block != block {
		t.Fatalf("middle fold menu = %+v open=%v block=%d, want block %d", result, state.terminalMenu.open, state.terminalMenu.block, block)
	}
}

func TestTerminalCommandRailMiddleClickRespectsMouseReporting(t *testing.T) {
	for _, action := range []terminalMiddleClickAction{terminalMiddleClickPaste, terminalMiddleClickMenu, terminalMiddleClickOff} {
		t.Run(string(action), func(t *testing.T) {
			state, session, _ := selectionState()
			terminal := commandTestTerminal(t, 20, 5)
			session.term = terminal
			shell := &fakeShell{done: make(chan struct{})}
			terminal.shell = shell
			state.installTerminalHandlers(session)
			state.terminalMiddleClick = action
			feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
			terminal.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
			block := terminal.screen.CommandBlocks()[0].ID
			geometry := state.terminalWindowLayout(session.ID)
			left, width := state.commandRail(terminal, geometry)
			x, y := left+width/2, geometry.top+state.cellHeight/2
			hit := terminal.commandFoldID(block)
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: hit, X: x, Y: y, Viewport: state.viewport})
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle, Target: hit, Captured: true, X: x, Y: y, Viewport: state.viewport})
			if got := string(shell.input); !strings.Contains(got, "\x1b[<1;") || !strings.Contains(got, "M") || !strings.Contains(got, "m") {
				t.Fatalf("mouse reporting action %s sent %q", action, got)
			}
			if state.terminalMenu.open {
				t.Fatal("mouse reporting middle click opened terminal menu")
			}
		})
	}

	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	shell := &fakeShell{done: make(chan struct{})}
	terminal.shell = shell
	state.installTerminalHandlers(session)
	state.terminalMiddleClick = terminalMiddleClickMenu
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	block := terminal.screen.CommandBlocks()[0].ID
	geometry := state.terminalWindowLayout(session.ID)
	left, width := state.commandRail(terminal, geometry)
	hit := terminal.commandFoldID(block)
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Modifiers: gfx.ModifierShift, Target: hit, X: left + width/2, Y: geometry.top + state.cellHeight/2, Viewport: state.viewport})
	if !result.Handled || !state.terminalMenu.open || state.terminalMenu.block != block || len(shell.input) != 0 {
		t.Fatalf("Shift+middle fold menu = %+v open=%v block=%d input=%q", result, state.terminalMenu.open, state.terminalMenu.block, shell.input)
	}
}

func TestTerminalCommandRailMiddleClickShiftReleaseClearsMouseButton(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	shell := &fakeShell{done: make(chan struct{})}
	terminal.shell = shell
	state.installTerminalHandlers(session)
	state.terminalMiddleClick = terminalMiddleClickMenu
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	terminal.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	block := terminal.screen.CommandBlocks()[0].ID
	left, width := state.commandRail(terminal, state.terminalWindowLayout(session.ID))
	foldX, foldY := left+width/2, geometry.top+state.cellHeight/2
	hit := terminal.commandFoldID(block)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: hit, X: foldX, Y: foldY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle, Modifiers: gfx.ModifierShift, Target: hit, Captured: true, X: foldX, Y: foldY, Viewport: state.viewport})
	if terminal.mouseButton != term.MouseButtonNone {
		t.Fatalf("mouse button remained %v after Shift release", terminal.mouseButton)
	}
	got := string(shell.input)
	if !strings.Contains(got, "\x1b[<1;") || !strings.Contains(got, "M") || !strings.Contains(got, "m") {
		t.Fatalf("fold press/release reports = %q", got)
	}
	beforeMove := len(shell.input)
	bodyX, bodyY := cellPoint(geometry, 0, 2, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: terminalTestHit(state, session), X: bodyX, Y: bodyY, Viewport: state.viewport})
	if len(shell.input) != beforeMove {
		t.Fatalf("post-release body move sent a drag report: %q", string(shell.input[beforeMove:]))
	}
}

func TestTerminalCommandBlocksSettingIsPersisted(t *testing.T) {
	state := &State{terminalCommandBlocks: true}
	if !state.snapshot().TerminalCommandBlocks {
		t.Fatal("the command-block setting was omitted from the saved state")
	}
	if (&State{}).snapshot().TerminalCommandBlocks {
		t.Fatal("command blocks must be off by default")
	}
}

func TestTerminalSixelGlobalCompatibilityModePersistsAndOverridesHosts(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	normal, relay, optin := newTerminal(10, 2), newTerminal(10, 2), newTerminal(10, 2)
	state.sessions = append(state.sessions,
		Session{ID: 1, term: normal},
		Session{ID: 2, term: relay, host: Host{SixelMode: hostSixelOff}},
		Session{ID: 3, term: optin, host: Host{SixelMode: hostSixelOn}},
	)
	state.configureTerminal(&state.sessions[0])
	state.configureTerminal(&state.sessions[1])
	state.configureTerminal(&state.sessions[2])
	probe := func(tr *terminal) string {
		var replies bytes.Buffer
		tr.screen.SetReply(func(p []byte) { replies.Write(p) })
		tr.screen.Write([]byte("\x1b[c"))
		return replies.String()
	}
	if got := probe(normal); got != "\x1b[?62;4;22c" {
		t.Fatalf("normal host DA1 = %q", got)
	}
	if got := probe(relay); got != "\x1b[?62;22c" {
		t.Fatalf("compatible host DA1 = %q", got)
	}
	if got := probe(optin); got != "\x1b[?62;4;22c" {
		t.Fatalf("opt-in host DA1 = %q", got)
	}
	state.setTerminalSixelCompatMode(true)
	if got := probe(normal); got != "\x1b[?62;22c" {
		t.Fatalf("global compatibility normal DA1 = %q", got)
	}
	if got := probe(relay); got != "\x1b[?62;22c" {
		t.Fatalf("global compatibility relay DA1 = %q", got)
	}
	if got := probe(optin); got != "\x1b[?62;4;22c" {
		t.Fatalf("global compatibility opt-in DA1 = %q", got)
	}
	state.setTerminalSixelCompatMode(false)
	if got := probe(normal); got != "\x1b[?62;4;22c" {
		t.Fatalf("restored normal DA1 = %q", got)
	}
	if got := probe(relay); got != "\x1b[?62;22c" {
		t.Fatalf("restored relay DA1 = %q", got)
	}
	if got := probe(optin); got != "\x1b[?62;4;22c" {
		t.Fatalf("restored opt-in DA1 = %q", got)
	}
	state.setTerminalSixelCompatMode(true)
	restored := newTestState(t, options)
	if !restored.terminalSixelCompatMode || !restored.snapshot().TerminalSixelCompatMode {
		t.Fatal("global Sixel compatibility mode did not persist")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if restored.terminalSixelCompatMode {
		t.Fatal("restoring terminal display defaults left global Sixel compatibility mode enabled")
	}
}

func TestHostSixelCompatibilityModePersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts = append(state.hosts, Host{ID: state.nextHostID, CatalogID: "host_relay", Label: "Relay", Address: "relay.example.com", Protocol: protocolSSH, SixelMode: hostSixelOff})
	state.nextHostID++
	state.save()
	restored := newTestState(t, options)
	for _, host := range restored.hosts {
		if host.CatalogID == "host_relay" {
			if host.SixelMode != hostSixelOff {
				t.Fatal("host Sixel compatibility mode did not persist")
			}
			return
		}
	}
	t.Fatal("the relay host was not restored")
}

func TestTerminalLigaturesSettingStillPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsLigatures)
	if !state.terminalLigaturesOff {
		t.Fatal("ligature click did not turn ligatures off")
	}
	restored := newTestState(t, options)
	if !restored.terminalLigaturesOff {
		t.Fatal("ligature setting did not persist")
	}
	if restored.terminalCommandBlocks {
		t.Fatal("ligature click also enabled command blocks")
	}
}

func TestEnablingCommandBlocksDoesNotResizeBeforeTheFirstCommand(t *testing.T) {
	state, session, _ := selectionState()
	plain := newTerminalWithScrollback(20, 5, 100)
	plain.screen.SetPromptToken("t")
	plain.screen.Write([]byte(commandTestA + "$ " + commandTestB))
	session.term = plain
	state.installTerminalHandlers(session)
	cols, rows := plain.screen.Size()

	state.applyTerminalCommandBlocks(true)
	afterCols, afterRows := plain.screen.Size()
	if afterCols != cols || afterRows != rows {
		t.Fatalf("enabling changed terminal size from %dx%d to %dx%d", cols, rows, afterCols, afterRows)
	}
	plain.screen.Write([]byte("cat notes\r\n" + commandTestC + "first\r\nsecond\r\n" + commandTestD))
	blocks := plain.screen.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable {
		t.Fatalf("first command after enabling = %+v, want a foldable block", blocks)
	}
}

func TestFoldedOutputIsExcludedFromCopiedSelection(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 6)
	feedCommandBlock(t, terminal, "show", "secret-one\r\nsecret-two\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 6) {
		t.Fatal("command did not collapse")
	}
	base, _ := terminal.screen.RetainedFrom()
	selection := terminalSelection{
		selected: true,
		anchor:   term.Point{Line: base + uint64(block.Start)},
		focus:    term.Point{Line: base + uint64(block.End), Column: 1},
	}
	text := selection.visibleText(terminal)
	if !strings.Contains(text, "$ show") {
		t.Fatalf("folded selection = %q, want the visible command", text)
	}
	if strings.Contains(text, "secret-one") || strings.Contains(text, "secret-two") {
		t.Fatalf("folded selection copied hidden output: %q", text)
	}
}

func TestFoldedOutputIsExcludedFromBlockSelection(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 6)
	feedCommandBlock(t, terminal, "show", "block-secret-one\r\nblock-secret-two\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 6) {
		t.Fatal("command did not collapse")
	}
	base, _ := terminal.screen.RetainedFrom()
	selection := terminalSelection{
		selected: true,
		block:    true,
		anchor:   term.Point{Line: base + uint64(block.Start), Column: 0},
		focus:    term.Point{Line: base + uint64(block.End), Column: 19},
	}
	text := selection.visibleText(terminal)
	if strings.Contains(text, "block-secret-one") || strings.Contains(text, "block-secret-two") {
		t.Fatalf("rectangular selection copied hidden output: %q", text)
	}
}

func TestCommandBlocksAndLineNumbersShareTheDisplayProjection(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 30, 6)
	session.term = terminal
	state.terminalGutter = gutterNumbers
	state.installTerminalHandlers(session)
	feedCommandBlock(t, terminal, "show", "gutter-one\r\ngutter-two\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 6) {
		t.Fatal("command did not collapse")
	}
	layout := terminal.commandLayout(6)
	numbers := make([]uint64, 0, len(layout.lines))
	for index, row := range layout.lines {
		if !row.logicalHead {
			continue
		}
		if row.logicalNumber == 0 {
			t.Fatalf("display row %d has no gutter number", index)
		}
		numbers = append(numbers, row.logicalNumber)
	}
	if len(numbers) == 0 || !slices.IsSorted(numbers) {
		t.Fatalf("gutter numbers %v are not ordered", numbers)
	}
	geometry := state.terminalWindowLayout(session.ID)
	canvas := &gfx.Canvas{}
	canvas.BeginFrame()
	state.paintGridControl(canvas, session, geometry, true)
	canvas.EndFrame()
	if _, ok := canvas.HitBounds(terminal.commandFoldID(block.ID)); !ok {
		t.Fatal("line-number gutter hid the command fold button")
	}
}

func TestTerminalCommandProjectionMapsCursorAndScrolling(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 5)
	terminal.screen.Write([]byte("older-one\r\nolder-two\r\nolder-three\r\nolder-four\r\n"))
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 5) {
		t.Fatal("command did not collapse")
	}
	cursor := terminal.presentedCursor()
	if !cursor.Visible {
		t.Fatal("folding an old block hid the live prompt cursor")
	}
	row := terminal.presentedCommandRow(cursor.Y)
	if row.retained != terminal.screen.Scrollback()+terminal.screen.Cursor().Y {
		t.Fatalf("cursor maps to retained row %d, want its live buffer row", row.retained)
	}

	before := terminal.presentedViewOffset()
	if !terminal.commandScrollBy(1, 5) {
		t.Fatal("wheel up did not scroll the projected history")
	}
	if terminal.commandView.follow || terminal.presentedViewOffset() <= before {
		t.Fatal("scrolling up did not leave bottom-follow mode")
	}
	if !terminal.commandScrollBy(-1, 5) || !terminal.commandView.follow {
		t.Fatal("scrolling back down did not restore bottom-follow mode")
	}
}

func TestReturningToTheFollowedBottomDoesNotInvalidateTheProjection(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 5)
	feedCommandBlock(t, terminal, "show", "first\r\nsecond\r\n")
	terminal.commandLayout(5)
	generation := terminal.commandView.generation
	if terminal.scrollToBottom() {
		t.Fatal("an already-followed view reported a scroll to the bottom")
	}
	if terminal.commandView.generation != generation || !terminal.commandView.layout.valid {
		t.Fatalf("bottom-follow invalidated projection: generation %d -> %d, valid=%v",
			generation, terminal.commandView.generation, terminal.commandView.layout.valid)
	}
}

func TestTerminalScrollbarDragMovesTheProjectedViewInThePointerDirection(t *testing.T) {
	for _, folded := range []bool{false, true} {
		t.Run(map[bool]string{false: "expanded", true: "folded"}[folded], func(t *testing.T) {
			state, session, geometry := selectionState()
			terminal := commandTestTerminal(t, 20, 5)
			session.term = terminal
			state.installTerminalHandlers(session)
			for line := 0; line < 40; line++ {
				terminal.screen.Write([]byte("history\r\n"))
			}
			if folded {
				feedCommandBlock(t, terminal, "show", "one\r\ntwo\r\nthree\r\nfour\r\n")
				feedCommandBlock(t, terminal, "more", "five\r\nsix\r\nseven\r\n")
				for _, block := range terminal.screen.CommandBlocks() {
					if !terminal.toggleCommandBlock(block.ID, 5) {
						t.Fatal("command did not collapse")
					}
				}
			}
			bar := state.terminalScrollGeometry(session, geometry.area)
			thumb := bar.VerticalThumb
			x, y := thumb.X+thumb.Width/2, thumb.Y+thumb.Height/2
			var canvas gfx.Canvas
			canvas.BeginFrame()
			state.paintGrid(&canvas, session, geometry)
			canvas.EndFrame()
			target := terminalTestScrollbar(session)
			terminalBarPress(state, session, geometry, &canvas, target, gfx.PointerDown, x, y)
			if !terminal.scrollDrag.Dragging() {
				t.Fatal("scrollbar thumb did not capture the press")
			}
			before := terminal.presentedViewOffset()
			terminalBarPress(state, session, geometry, &canvas, target, gfx.PointerMove, x, y-state.cellHeight)
			up := terminal.presentedViewOffset()
			if up <= before {
				t.Fatalf("dragging the thumb upward moved view offset %d -> %d", before, up)
			}
			if terminal.commandView.follow || terminal.screen.ViewOffset() != 0 {
				t.Fatalf("projected drag ended follow=%v, raw offset=%d", terminal.commandView.follow, terminal.screen.ViewOffset())
			}
			terminalBarPress(state, session, geometry, &canvas, target, gfx.PointerMove, x, y)
			if got := terminal.presentedViewOffset(); got != 0 {
				t.Fatalf("dragging the thumb back to the bottom left view offset %d", got)
			}
			if !terminal.commandView.follow {
				t.Fatal("dragging back to the bottom did not resume follow mode")
			}
		})
	}
}

func TestTerminalFindRevealsAndExpandsAFoldedMatch(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 30, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	feedCommandBlock(t, terminal, "show", "ordinary output\r\nsecret-target output\r\nlast line\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 5) {
		t.Fatal("command did not collapse")
	}
	if terminal.presentedContainsRetained(block.HiddenStart) {
		t.Fatal("test target is visible before find")
	}

	find := &terminal.find
	find.open = true
	find.start = findSessionTop
	find.setQuery("secret-target")
	find.refresh(terminal, state.messages, true)
	if len(find.matches) != 1 || find.active != 0 {
		t.Fatalf("matches = %+v, active = %d", find.matches, find.active)
	}
	if terminal.commandView.collapsed[block.ID] {
		t.Fatal("finding hidden output did not expand its command")
	}
	if !terminal.presentedContainsRetained(find.matches[0].Start.Line) {
		t.Fatal("active folded match is not visible after find refresh")
	}
	if got := terminal.screen.ViewOffset(); got != 0 {
		t.Fatalf("find scrolled the raw terminal by %d rows", got)
	}
}

func TestTerminalFindNavigationMovesTheCommandProjection(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 30, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	for line := 0; line < 20; line++ {
		terminal.screen.Write([]byte("older filler\r\n"))
	}
	feedCommandBlock(t, terminal, "first", "needle-first\r\nordinary\r\n")
	for line := 0; line < 20; line++ {
		terminal.screen.Write([]byte("middle filler\r\n"))
	}
	feedCommandBlock(t, terminal, "second", "ordinary\r\nneedle-second\r\n")

	find := &terminal.find
	find.open = true
	find.start = findSessionTop
	find.setQuery("needle-")
	find.refresh(terminal, state.messages, true)
	if len(find.matches) != 2 || find.active != 0 {
		t.Fatalf("matches = %+v, active = %d", find.matches, find.active)
	}
	if !terminal.presentedContainsRetained(find.matches[0].Start.Line) {
		t.Fatal("first find match is outside the presented viewport")
	}
	if terminal.commandView.follow {
		t.Fatal("revealing older find result did not leave bottom-follow mode")
	}
	if got := terminal.screen.ViewOffset(); got != 0 {
		t.Fatalf("first find reveal changed raw view offset to %d", got)
	}

	if moved, stop := find.move(terminal, state.messages, 1, true); !moved || stop != terminalFindStopNone {
		t.Fatal("moving to the off-screen next match did not move the projection")
	}
	if find.active != 1 || !terminal.presentedContainsRetained(find.matches[1].Start.Line) {
		t.Fatalf("next match active=%d, match=%+v, follow=%v", find.active, find.matches[find.active], terminal.commandView.follow)
	}
	if got := terminal.screen.ViewOffset(); got != 0 {
		t.Fatalf("next find result changed raw view offset to %d", got)
	}
}

func TestTerminalFindViewOriginUsesProjectedRows(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 5)
	for line := 0; line < 30; line++ {
		terminal.screen.Write([]byte("history row\r\n"))
	}
	feedCommandBlock(t, terminal, "show", "one\r\ntwo\r\nthree\r\n")
	if !terminal.commandScrollBy(4, 5) {
		t.Fatal("command view did not scroll into history")
	}
	first, last, ok := terminal.presentedRetainedRange()
	if !ok || first == last {
		t.Fatalf("projected range = %d..%d, %v", first, last, ok)
	}
	find := &terminal.find
	find.captureView(terminal)
	if got, want := find.viewTop, terminal.screen.RetainedLine(first); got != want {
		t.Fatalf("captured top line = %d, want projected row %d", got, want)
	}
	if got, want := find.viewBottom, terminal.screen.RetainedLine(last); got != want {
		t.Fatalf("captured bottom line = %d, want projected row %d", got, want)
	}
	find.start = findViewBottom
	if got, backward := find.startLine(terminal); got != last || !backward {
		t.Fatalf("view-bottom origin = %d backward=%v, want %d true", got, backward, last)
	}
}

func TestTerminalFindTextHighlightUsesTheProjectedRetainedLine(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := commandTestTerminal(t, 30, 8)
	session.term = terminal
	state.installTerminalHandlers(session)
	state.termPal = darkPalette
	state.terminalFindPrefs = defaultTerminalFindPreferences
	terminal.screen.Write([]byte("older\r\n"))
	feedCommandBlock(t, terminal, "first", "one\r\ntwo\r\nthree\r\n")
	feedCommandBlock(t, terminal, "second", "before\r\nneedle-target after\r\n")
	block := terminal.screen.CommandBlocks()[0]
	if !terminal.toggleCommandBlock(block.ID, 8) {
		t.Fatal("first command did not collapse")
	}
	find := &terminal.find
	find.open = true
	find.start = findSessionBottom
	find.setQuery("needle-target")
	find.refresh(terminal, state.messages, false)
	if len(find.matches) != 1 {
		t.Fatalf("matches = %+v, want one", find.matches)
	}
	ink, _ := state.findHighlightColors(false)
	canvas := &gfx.Canvas{}
	canvas.BeginFrame()
	state.paintGrid(canvas, session, geometry)
	canvas.EndFrame()
	found := false
	for _, text := range canvas.Texts() {
		if !strings.Contains(text.Value, "needle-target") {
			continue
		}
		for _, run := range canvas.TextRuns(text) {
			found = found || run.Color == ink
		}
	}
	if !found {
		t.Fatal("projected find match has no foreground highlight on its displayed row")
	}
}

func TestTerminalSelectionAutoScrollUsesProjectedEdges(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	for line := 0; line < 20; line++ {
		terminal.screen.Write([]byte("history\r\n"))
	}
	feedCommandBlock(t, terminal, "first", "one\r\ntwo\r\nthree\r\n")
	feedCommandBlock(t, terminal, "second", "four\r\nfive\r\nsix\r\n")
	terminal.commandView.collapsed = make(map[uint64]bool)
	for _, block := range terminal.screen.CommandBlocks() {
		terminal.commandView.collapsed[block.ID] = true
	}
	terminal.commandView.invalidate()
	if !terminal.commandScrollBy(4, 5) {
		t.Fatal("projected view did not scroll into history")
	}

	selection := &terminal.selection
	selection.begin(terminal.pointAtPresented(2, 0))
	selection.dragging = true
	y := geometry.top + 5*state.cellHeight + 2
	state.armSelectionScroll(session, gfx.PointerEvent{Y: y}, 3)
	if selection.edge.direction != -1 {
		t.Fatalf("bottom edge direction = %d, want -1", selection.edge.direction)
	}
	state.stepSelectionScroll(terminal, time.Second)
	want := terminal.pointAtPresented(4, 3)
	if selection.focus.Line != want.Line {
		t.Fatalf("selection focus line = %d, want presented bottom %d", selection.focus.Line, want.Line)
	}
	if selection.focus.Column != 3 {
		t.Fatalf("selection focus column = %d, want 3", selection.focus.Column)
	}

	terminal.commandScrollToBottom()
	if !terminal.commandScrollBy(3, 5) {
		t.Fatal("projected view did not move away from the bottom")
	}
	terminal.selection = terminalSelection{}
	selection = &terminal.selection
	selection.begin(terminal.pointAtPresented(2, 0))
	selection.dragging = true
	state.armSelectionScroll(session, gfx.PointerEvent{Y: geometry.top - 2}, 3)
	if selection.edge.direction != 1 {
		t.Fatalf("top edge direction = %d, want 1", selection.edge.direction)
	}
	state.stepSelectionScroll(terminal, time.Second)
	want = terminal.pointAtPresented(0, 3)
	if selection.focus.Line != want.Line || selection.focus.Column != 3 {
		t.Fatalf("selection focus = %+v, want projected top %+v", selection.focus, want)
	}
}

func TestCommandBlockScrollBacksOffPromptGuards(t *testing.T) {
	terminal := commandTestTerminal(t, 30, 5)
	for line := 0; line < 12; line++ {
		terminal.screen.Write([]byte("history\r\n"))
	}
	feedCommandBlock(t, terminal, "show", "one\r\ntwo\r\n")
	terminal.screen.Write([]byte("Password:"))
	if terminal.scrolledBack() {
		t.Fatal("bottom-followed view reported scrolled back")
	}
	if !terminal.commandScrollBy(2, 5) {
		t.Fatal("projected view did not scroll into history")
	}
	if !terminal.scrolledBack() || terminal.presentedViewOffset() == 0 {
		t.Fatal("scrolled projected view did not report scrolled back")
	}
	if got := terminal.screen.ViewOffset(); got != 0 {
		t.Fatalf("projected scroll moved raw view offset to %d", got)
	}
	if predictionContextSafe(terminal) {
		t.Fatal("prediction accepted a scrolled-back projected view as at the bottom")
	}
	if !idleSeesSecretPrompt(terminal) {
		t.Fatal("secret prompt guard treated a scrolled-back projected view as at the bottom")
	}
	if prompt := terminal.passwordPromptAtCursor(); prompt.line != "" {
		t.Fatalf("password prompt found while projected view is scrolled back: %q", prompt.line)
	}
}

func termRowText(row term.Row) string {
	var text strings.Builder
	for _, cell := range row.Cells {
		if cell.Attr&term.WideTail != 0 {
			continue
		}
		if cell.R == 0 {
			text.WriteByte(' ')
		} else {
			text.WriteRune(cell.R)
		}
	}
	return strings.TrimRight(text.String(), " ")
}

func TestCommandProjectionHeldAcrossSynchronizedOutput(t *testing.T) {
	state, session, _ := selectionState()
	term := commandTestTerminal(t, 30, 6)
	session.term = term
	term.screen.SetSyncHold(term.holdSync)
	feedCommandBlock(t, term, "show", "first\r\nsecond\r\n")
	block := term.screen.CommandBlocks()[0].ID
	geometry := state.terminalWindowLayout(session.ID)
	paint := func() *gfx.Canvas {
		canvas := &gfx.Canvas{}
		canvas.BeginFrame()
		state.paintGridControl(canvas, session, geometry, true)
		canvas.EndFrame()
		return canvas
	}
	for _, folded := range []bool{false, true} {
		if folded && !term.toggleCommandBlock(block, 6) {
			t.Fatal("could not fold block")
		}
		before := paint()
		cursor, offset := term.presentedCursor(), term.presentedViewOffset()
		rail, ok := before.HitBounds(term.commandFoldID(block))
		if !ok {
			t.Fatal("missing rail before sync")
		}
		term.screen.Write([]byte("\x1b[?2026h"))
		term.screen.Write([]byte("progress"))
		during := paint()
		if area, ok := during.HitBounds(term.commandFoldID(block)); !ok || area != rail || !slices.Equal(before.Rectangles(), during.Rectangles()) || !slices.Equal(demoTexts(before), demoTexts(during)) {
			t.Fatalf("held grid changed with folded=%t: %q -> %q", folded, demoTexts(before), demoTexts(during))
		}
		if term.presentedCursor() != cursor || term.presentedViewOffset() != offset || term.presentedCommandRow(0).folded != folded {
			t.Fatal("projection moved during sync")
		}
		term.screen.Write([]byte("\x1b[?2026l"))
		if !strings.Contains(termRowText(term.presentedRow(cursor.Y)), "progress") {
			t.Fatal("updated prompt not shown at release")
		}
		term.screen.Write([]byte("\r\x1b[K$ "))
	}
	term.screen.Write([]byte("\x1b[?1049h\x1b[?2026h\x1b[?1049l"))
	if term.commandBlocksActive() || !term.presentedAltScreen() {
		t.Fatal("alternate snapshot picked up main screen blocks")
	}
	term.screen.Write([]byte("\x1b[?2026l"))
	if !term.commandBlocksActive() {
		t.Fatal("did not return to main screen")
	}
}

func TestSynchronizedViewportIncludesEarlierBytesOfSameWrite(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		term := newTerminalWithScrollback(30, 3, 100)
		term.setCommandBlocks(enabled)
		term.screen.SetSyncHold(term.holdSync)
		var now time.Duration
		term.clock = func() time.Duration { return now }
		term.screen.Write([]byte("one\r\ntwo\r\nthree"))
		_ = term.presentedRow(0) // populate the layout before the scroll
		term.screen.Write([]byte("\r\nfour\x1b[?2026h\r\nfive"))
		if got := termRowText(term.presentedRow(0)); got != "two" || term.presentedViewOffset() != 0 {
			t.Fatalf("blocks=%t: held top %q, expected the viewport ending in four", enabled, got)
		}
		now += terminalSyncTimeout
		term.expireSync()
		if got := termRowText(term.presentedRow(0)); got != "three" || term.presentedViewOffset() != 0 {
			t.Fatalf("blocks=%t: released top %q, expected the viewport ending in five", enabled, got)
		}
	}
}

func TestCopyCommandBlockFromTextAndFoldedRail(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	state.terminalCommandBlocks = true
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	feedCommandBlock(t, terminal, "build", "a long line of build output\r\nfailed\r\n")
	block := terminal.screen.CommandBlocks()[0].ID
	geometry := state.terminalWindowLayout(session.ID)
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	event := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport}
	check := func() {
		t.Helper()
		copied = ""
		state.Pointer(event)
		if !state.terminalMenu.open {
			t.Fatal("right click did not open the menu")
		}
		state.chooseTerminalMenu(hitTerminalMenuCopyBlock)
		state.terminalMenu.open = false
		if want := "$ build\na long line of build output\nfailed"; copied != want {
			t.Fatalf("copied %q, want %q", copied, want)
		}
	}
	check()
	if !terminal.toggleCommandBlock(block, 5) {
		t.Fatal("could not fold the first command")
	}
	terminal.screen.Write([]byte("pwd\r\n" + commandTestC + "/tmp\r\n" + commandTestD + commandTestA + "$ " + commandTestB))
	left, width := state.commandRail(terminal, geometry)
	event.Target, event.X = terminal.commandFoldID(block), left+width/2
	check()
	if !terminal.commandView.collapsed[block] {
		t.Fatal("copy unfolded the output")
	}
}

func TestCopyCommandBlockRechecksScrollbackWhenChosen(t *testing.T) {
	state, session, _ := selectionState()
	terminal := commandTestTerminal(t, 20, 5)
	session.term = terminal
	state.installTerminalHandlers(session)
	state.terminalCommandBlocks = true
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	feedCommandBlock(t, terminal, "first", "one\r\n")
	terminal.screen.Write([]byte("second\r\n" + commandTestC + "two\r\nthree\r\n"))
	if !terminal.commandScrollBy(1, 5) {
		t.Fatal("expected the first command to be in scrollback")
	}
	geometry := state.terminalWindowLayout(session.ID)
	open := func(row int) {
		x, y := cellPoint(geometry, row, 2, state.cellWidth, state.cellHeight)
		state.terminalMenu.open = false
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
			Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
		if !state.terminalMenu.open {
			t.Fatal("menu did not open")
		}
	}
	open(2)
	if state.terminalMenu.block != 0 {
		t.Fatal("running command was offered for copying")
	}
	open(0)
	terminal.commandScrollToBottom()
	state.chooseTerminalMenu(hitTerminalMenuCopyBlock)
	if copied != "$ first\none" {
		t.Fatalf("scrolling changed the menu target: %q", copied)
	}
	copied = "unchanged"
	terminal.screen.ClearScrollback()
	state.chooseTerminalMenu(hitTerminalMenuCopyBlock)
	if copied != "unchanged" {
		t.Fatalf("an expired block replaced the clipboard with %q", copied)
	}
}

func TestCommandBlocksRespectDisabledWordWrap(t *testing.T) {
	state, session, geometry := selectionState()
	const cols, rows = 20, 5
	terminal := commandTestTerminal(t, cols, rows)
	session.term = terminal
	state.installTerminalHandlers(session)
	state.setTerminalWordWrap(true)
	terminal.screen.Write([]byte("older\r\n"))
	first := "first:" + strings.Repeat("x", cols-7) + "界" + strings.Repeat("x", cols) + "tail"
	second := "second:" + strings.Repeat("y", 2*cols) + "last"
	feedCommandBlock(t, terminal, "query", first+"\r\n"+second+"\r\n")
	paint := func() *gfx.Canvas {
		canvas := &gfx.Canvas{}
		canvas.BeginFrame()
		state.paintGridControl(canvas, session, geometry, true)
		canvas.EndFrame()
		return canvas
	}
	canvas := paint()
	block := terminal.screen.CommandBlocks()[0].ID
	rail, ok := canvas.HitBounds(terminal.commandFoldID(block))
	if !ok || rail.Height != 3*state.cellHeight || terminal.presentedScrollback() != 0 {
		t.Fatalf("expected header and two result lines in one viewport, rail=%+v, scrollback=%d", rail, terminal.presentedScrollback())
	}
	if state.finishedCommandAt(terminal, geometry, rail.Y+rail.Height) != 0 {
		t.Fatal("the command rail includes the next prompt")
	}
	point := func(row, column int) term.Point {
		x, y := cellPoint(geometry, row, column, state.cellWidth, state.cellHeight)
		return terminal.screen.PointAt(state.terminalPositionAt(session, x, y))
	}
	start := point(2, 0)
	// The wide character did not fit in the final column of the first
	// fragment. The unwrapped line should put it there without a gap.
	if got := terminal.screen.SelectedRange(start, point(2, cols-1)); !strings.HasSuffix(got, "界") {
		t.Fatalf("spare cell before wide character: %q", got)
	}
	terminal.unwrapped.offset = terminal.unwrapped.limit
	paint()
	end := point(3, cols-1)
	if got := terminal.screen.SelectedRange(start, end); got != first+"\n"+second {
		t.Fatalf("selection across the horizontally scrolled rows = %q", got)
	}
	if !terminal.toggleCommandBlock(block, rows) {
		t.Fatal("could not fold query")
	}
	paint()
	if terminal.unwrapped.limit != 0 || terminal.presentedCommandRow(1).hiddenRows != 2 || !strings.Contains(terminal.commandBlockText(block), second) {
		t.Fatal("folded rows still affect horizontal scrolling, count or copied text")
	}
	terminal.toggleCommandBlock(block, rows)
	before := paint()
	terminal.screen.SetSyncHold(terminal.holdSync)
	terminal.screen.Write([]byte("\x1b[?2026hworking"))
	if held := paint(); !slices.Equal(demoTexts(before), demoTexts(held)) {
		t.Fatal("synchronized output changed the unwrapped viewport before release")
	}
	terminal.screen.Write([]byte("\x1b[?2026l"))
	if !strings.Contains(strings.Join(demoTexts(paint()), " "), "working") {
		t.Fatal("prompt missing after synchronized output")
	}
	state.setTerminalWordWrap(false)
	paint()
	if terminal.presentedScrollback() == 0 || terminal.unwrapped.limit != 0 {
		t.Fatal("enabling wrap did not restore physical rows")
	}
}

func TestUnwrappedCommandScrollAndFind(t *testing.T) {
	state, session, _ := selectionState()
	const cols, rows = 20, 5
	terminal := commandTestTerminal(t, cols, rows)
	session.term = terminal
	state.installTerminalHandlers(session)
	terminal.setUnwrapped(true)
	output := strings.Repeat("x", cols*2) + "needle\r\n" + strings.Repeat(strings.Repeat("y", cols+1)+"\r\n", 12)
	feedCommandBlock(t, terminal, "query", output)
	layout := func() { terminal.layoutUnwrapped(cols, rows, terminal.presentedCursor()) }
	layout()
	if !terminal.scrollLines(1) || terminal.presentedViewOffset() != 1 {
		t.Fatal("one logical scroll did not leave the bottom")
	}
	layout()
	if !terminal.scrollLines(-1) || terminal.presentedViewOffset() != 0 {
		t.Fatal("one logical scroll did not return to the prompt")
	}
	find := &terminal.find
	find.open = true
	find.start = findSessionTop
	find.setQuery("needle")
	find.refresh(terminal, state.messages, true)
	layout()
	if len(find.matches) != 1 || !terminal.presentedContainsRetained(find.matches[0].Start.Line) || terminal.unwrapped.offset == 0 {
		t.Fatal("find did not reveal the offscreen column in the earlier result")
	}
	terminal.screen.Write([]byte("\x1b[?1000h"))
	if terminal.unwrapActive() || terminal.commandLayout(rows).unwrapped {
		t.Fatal("mouse reporting must keep the application's grid")
	}
	terminal.screen.Write([]byte("\x1b[?1000l\x1b[?1049h"))
	if terminal.unwrapActive() || terminal.commandBlocksActive() {
		t.Fatal("alternate screen lost its grid")
	}
	terminal.screen.Write([]byte("\x1b[?1049l"))
	if !terminal.unwrapActive() || !terminal.commandBlocksActive() {
		t.Fatal("normal screen did not restore both settings")
	}
}
