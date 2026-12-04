package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/highlight"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// buildWith prepares row 0 of a screen holding input under a palette with rules.
func buildWith(t testing.TB, input string, rules []highlight.Rule) *rowEntry {
	t.Helper()
	screen := term.New(40, 3, 10)
	screen.Write([]byte(input))
	look := darkPalette
	look.highlight = highlight.Compile(rules)
	var cache rowCache
	cache.begin()
	return cache.row(screen.Row(0), 40, -1, cellSpan{}, &look, false)
}

func TestHighlightColorsTheMatchedWordsAndKeepsEveryOtherCell(t *testing.T) {
	entry := buildWith(t, "ok: Permission denied now", highlight.Builtin())
	if entry.text != "ok: Permission denied now" {
		t.Fatalf("text = %q", entry.text)
	}
	green, red := gfx.RGB(140, 230, 168), gfx.RGB(255, 150, 150)
	colorAt := func(column int32) any {
		for _, run := range entry.runs {
			if column >= run.Column && column < run.Column+run.Cells {
				return run.Color
			}
		}
		return nil
	}
	if colorAt(0) != green || colorAt(1) != green {
		t.Errorf("ok is %v, want green", colorAt(0))
	}
	if colorAt(4) != darkPalette.termFG || colorAt(3) != darkPalette.termFG {
		t.Errorf("Permission is %v, want the terminal's own text", colorAt(4))
	}
	if colorAt(15) != red || colorAt(20) != red {
		t.Errorf("denied is %v, want red", colorAt(15))
	}
	if colorAt(22) != darkPalette.termFG {
		t.Errorf("now is %v, want the terminal's own text", colorAt(22))
	}
}

func TestBuiltinLogLevelsTakeTheirTerminalColors(t *testing.T) {
	for _, test := range []struct {
		level string
		color highlight.Color
	}{
		{"TRACE", highlight.Magenta},
		{"DEBUG", highlight.Blue},
		{"INFO", highlight.Green},
		{"WARN", highlight.Yellow},
		{"ERROR", highlight.Red},
	} {
		entry := buildWith(t, test.level+" job", highlight.Builtin())
		if want := darkPalette.highlightColor(test.color, false); len(entry.runs) != 2 || entry.runs[0].Color != want || entry.runs[1].Color != darkPalette.termFG {
			t.Errorf("%s: got %#v, want a %s level and default text", test.level, entry.runs, test.color.Name())
		}
	}
}

func TestHighlightLeavesTextAProgramAlreadyColoredAlone(t *testing.T) {
	entry := buildWith(t, "\x1b[34merror\x1b[0m error", highlight.Builtin())
	red := gfx.RGB(255, 150, 150)
	first, last := entry.runs[0], entry.runs[len(entry.runs)-1]
	if first.Color == red {
		t.Errorf("a word the program colored blue was recolored: %+v", first)
	}
	if last.Color != red {
		t.Errorf("the plain word is %+v, want red", last)
	}
}

func TestHighlightFollowsWideCharactersToTheirCells(t *testing.T) {
	entry := buildWith(t, "你好 error", highlight.Builtin())
	red := gfx.RGB(255, 150, 150)
	for _, run := range entry.runs {
		if run.Column >= 5 && run.Color != red {
			t.Errorf("run at cell %d is %+v, want red: the word starts at cell 5 after two wide characters", run.Column, run)
		}
		if run.Column < 4 && run.Color == red {
			t.Errorf("a wide character was colored: %+v", run)
		}
	}
}

func TestHighlightingNothingCostsNoExtraWork(t *testing.T) {
	var cache rowCache
	screen := term.New(40, 3, 10)
	screen.Write([]byte("nothing to see"))
	look := darkPalette
	look.highlight = highlight.Compile(highlight.Builtin())
	cache.begin()
	cache.row(screen.Row(0), 40, -1, cellSpan{}, &look, false)
	if cells := cache.markCells(screen.Row(0), 40, look.highlight); cells != nil {
		t.Fatalf("a line with no match returned marks: %v", cells)
	}
}

// schemeCard is the Settings card showing the color scheme with this id.
func schemeCard(t *testing.T, id string) gfx.ID {
	t.Helper()
	for index := range colorSchemes {
		if colorSchemes[index].id == id {
			return hitSettingsSchemeList.At(index + 1)
		}
	}
	t.Fatalf("no color scheme %q", id)
	return gfx.ID{}
}

func TestSchemeChangesTheTerminalNotTheWindow(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	window, dark := state.pal.workspace, state.termPal.terminal
	epoch := state.termPal.epoch

	state.Click(hitSettings)
	state.Click(schemeCard(t, "dracula"))
	if state.activeScheme() != "dracula" {
		t.Fatalf("scheme = %q", state.activeScheme())
	}
	if state.termPal.terminal == dark || state.termPal.terminal != gfx.RGB(0x28, 0x2a, 0x36) {
		t.Errorf("terminal background = %v", state.termPal.terminal)
	}
	if state.termPal.termFG != gfx.RGB(0xf8, 0xf8, 0xf2) || state.termPal.ansi[1] != [3]uint8{0xff, 0x55, 0x55} {
		t.Errorf("text %v, red %v", state.termPal.termFG, state.termPal.ansi[1])
	}
	if state.pal.workspace != window {
		t.Error("choosing a scheme repainted the window")
	}
	if state.termPal.epoch == epoch {
		t.Error("the epoch did not move, so prepared lines would keep their old colors")
	}

	// A line prepared before the change is built again.
	screen := term.New(40, 3, 10)
	screen.Write([]byte("\x1b[31mred\x1b[0m"))
	var cache rowCache
	cache.begin()
	before := cache.row(screen.Row(0), 40, -1, cellSpan{}, &darkPalette, false).runs[0].Color
	look := state.termPal
	cache.begin()
	after := cache.row(screen.Row(0), 40, -1, cellSpan{}, &look, false).runs[0].Color
	if before == after || after != gfx.RGB(0xff, 0x55, 0x55) {
		t.Errorf("red before %v, after %v", before, after)
	}

	// It is kept, and Default comes back with the first card.
	restarted := newTestState(t, options)
	if restarted.activeScheme() != "dracula" {
		t.Fatalf("restored scheme = %q", restarted.activeScheme())
	}
	state.Click(hitSettingsSchemeList.At(0))
	if state.activeScheme() != defaultSchemeID || state.termPal.terminal != state.pal.terminal {
		t.Errorf("default scheme: %q, %v", state.activeScheme(), state.termPal.terminal)
	}
}

func TestEachLookKeepsItsOwnTerminalScheme(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.appearance != appearanceDark {
		t.Fatal("the window opens dark")
	}

	state.Click(hitSettings)
	state.Click(schemeCard(t, "dracula"))
	darkTerminal := state.termPal.terminal

	state.Click(hitTheme) // the window turns light and so does the terminal
	if state.appearance != appearanceLight || state.activeScheme() != defaultSchemeID {
		t.Fatalf("light look: %v scheme %q", state.appearance, state.activeScheme())
	}
	if state.termPal.terminal == darkTerminal || state.termPal.terminal != state.pal.terminal {
		t.Errorf("the terminal stayed %v in a light window", state.termPal.terminal)
	}
	state.Click(hitSettingsSchemeList.At(schemeCount - 1)) // One Light

	state.Click(hitTheme)
	if state.activeScheme() != "dracula" || state.termPal.terminal != darkTerminal {
		t.Errorf("dark look came back as %q %v", state.activeScheme(), state.termPal.terminal)
	}

	restarted := newTestState(t, options)
	if restarted.terminalSchemes != [2]string{"dracula", "one-light"} {
		t.Errorf("restored schemes = %q", restarted.terminalSchemes)
	}
}

func TestASchemeSavedBeforeLooksHadOneGoesToTheLookItSuits(t *testing.T) {
	for _, test := range []struct {
		saved       string
		dark, light string
	}{
		{"dracula", "dracula", defaultSchemeID},
		{"github-light", defaultSchemeID, "github-light"},
		{"default", defaultSchemeID, defaultSchemeID},
		{"no-such-scheme", defaultSchemeID, defaultSchemeID},
	} {
		_, options := newWorld(t)
		if err := saveState(options.StatePath, savedState{Hosts: sampleHosts, TerminalScheme: test.saved}); err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, options)
		if got := state.terminalSchemes; got != [2]string{test.dark, test.light} {
			t.Errorf("%q restored as %q", test.saved, got)
		}
	}
}

func TestEveryColorSchemeIsLegible(t *testing.T) {
	seen := map[string]bool{}
	for _, scheme := range colorSchemes {
		if seen[scheme.id] || strings.TrimSpace(scheme.name) == "" {
			t.Errorf("scheme %q is duplicated or unnamed", scheme.id)
		}
		seen[scheme.id] = true
		for _, slot := range highlight.Colors() {
			ink := scheme.ansi[slot.ANSI()]
			if contrast(ink, scheme.background) < 2.0 {
				t.Errorf("%s: highlight %s has contrast %.1f against its background", scheme.name, slot.Name(), contrast(ink, scheme.background))
			}
		}
		if contrast(scheme.foreground, scheme.background) < 3.5 {
			t.Errorf("%s: text contrast %.1f", scheme.name, contrast(scheme.foreground, scheme.background))
		}
	}
}

func contrast(a, b [3]uint8) float32 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func relativeLuminance(c [3]uint8) float32 {
	linear := func(v uint8) float32 {
		f := float32(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		x := (f + 0.055) / 1.055
		return x * x * (x*0.5 + 0.5) // close enough to x^2.4 for a threshold test
	}
	return 0.2126*linear(c[0]) + 0.7152*linear(c[1]) + 0.0722*linear(c[2])
}

func TestAddingAHighlightRuleThroughTheDialogCompilesKeepsAndRestoresIt(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerAdd)
	if state.modal != modalHighlightRule {
		t.Fatalf("modal = %d", state.modal)
	}
	state.Click(hitHighlightSubmit)
	if state.modal != modalHighlightRule || state.highlighting.dialogError != state.messages.Tools.HighlightErrorEmpty {
		t.Fatalf("an empty rule: modal %d, error %q", state.modal, state.highlighting.dialogError)
	}
	typeInto(state, hitHighlightPattern, "5\\d\\d")
	state.Click(hitHighlightRegex)
	// The color chips are controls of the dialog's page: press one through an
	// event pass, as the window does, rather than through the stable-hit
	// dispatcher.
	driver := modalEventDriver(t, state)
	green := hitHighlightColorList.At(2) // Green in the dialog's order: Red, Yellow, Green
	var chip gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == green && !hit.IsLabel {
			chip = hit
			break
		}
	}
	if chip.Bounds.Width == 0 {
		t.Fatal("the dialog painted no green color chip")
	}
	if err := driver.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.highlighting.color != highlight.Green {
		t.Fatalf("the green chip did not choose its color: slot %v", state.highlighting.color)
	}
	state.Click(hitHighlightSubmit)
	if state.modal != modalRuleManager || len(customHighlights(state)) != 1 {
		t.Fatalf("modal %d, rules %v", state.modal, state.highlighting.rules)
	}
	// A new rule goes above the presets, so it takes effect over them.
	rule := state.highlighting.rules[0]
	if rule.Pattern != "5\\d\\d" || !rule.Regex || rule.Color != highlight.Green {
		t.Fatalf("rule = %+v", rule)
	}
	if !state.highlights.Mark([]byte("HTTP 503"), make([]highlight.Color, 8)) {
		t.Fatal("the new rule is not in the compiled set")
	}

	restarted := newTestState(t, options)
	if len(restarted.highlighting.rules) != len(state.highlighting.rules) || restarted.highlighting.rules[0] != rule {
		t.Fatalf("restored rules = %+v", restarted.highlighting.rules)
	}

	state.Click(hitRuleManagerSelect.At(0))
	state.Click(hitRuleManagerDelete)
	state.Click(hitRuleDeleteConfirm)
	if len(customHighlights(state)) != 0 || len(state.highlighting.rules) != len(highlight.Presets()) {
		t.Fatalf("rules after delete = %v", state.highlighting.rules)
	}
}

func TestAHighlightRuleThatCannotWorkIsRefusedWithAReason(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	for pattern, want := range map[string]string{
		"(":    "Not a valid pattern",
		"x*":   state.messages.Tools.HighlightErrorEverywhere,
		"  ":   state.messages.Tools.HighlightErrorEmpty,
		"ab**": "Not a valid pattern",
	} {
		state.openHighlightDialog()
		state.highlighting.regex = true
		typeInto(state, hitHighlightPattern, pattern)
		state.Click(hitHighlightSubmit)
		if state.modal != modalHighlightRule || !strings.HasPrefix(state.highlighting.dialogError, want) {
			t.Errorf("%q: modal %d, error %q, want %q", pattern, state.modal, state.highlighting.dialogError, want)
		}
		state.Click(hitHighlightCancel)
	}
	if len(customHighlights(state)) != 0 {
		t.Fatalf("rules = %v", state.highlighting.rules)
	}
}

func TestKeywordHighlightingCanBeTurnedOffAndStaysOff(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.highlights.Empty() {
		t.Fatal("the presets are not on by default")
	}
	state.Click(hitSettings)
	state.Click(hitSettingsHighlightToggle)
	if !state.highlights.Empty() {
		t.Fatal("turning them off left rules compiled")
	}
	if restarted := newTestState(t, options); !restarted.highlights.Empty() {
		t.Fatal("the choice was not kept")
	}
	state.Click(hitSettingsHighlightToggle)
	if state.highlights.Empty() {
		t.Fatal("turning them on found no rules")
	}
}

func TestADamagedStateFileCannotInstallAnUnusableRuleOrSnippet(t *testing.T) {
	_, options := newWorld(t)
	saved := savedState{
		Hosts: sampleHosts,
		Highlights: []savedHighlight{
			{Pattern: "(", Regex: true, Color: "red"},
			{Pattern: "fine", Color: "teal"},
			{Pattern: "ok", Color: "green"},
		},
		Snippets:       []savedSnippet{{Name: "", Command: "x"}, {Name: "n", Command: "\x1b[2Jls\n"}, {Name: "m", Command: ""}},
		TerminalScheme: "no-such-scheme",
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if custom := customHighlights(state); len(custom) != 1 || custom[0].Pattern != "ok" {
		t.Errorf("rules = %+v", custom)
	}
	if len(state.snippets.list) != 1 || state.snippets.list[0].Command != "[2Jls\n" {
		t.Errorf("snippets = %+v: unsafe control characters must not survive into keystrokes", state.snippets.list)
	}
	if state.activeScheme() != defaultSchemeID {
		t.Errorf("scheme = %q", state.activeScheme())
	}
}

func TestSnippetsAreAddedEditedSentAndKept(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)

	state.Click(hitSnippets)
	state.Click(hitSnippetAdd)
	state.applyInlineSnippetEdits()
	if !state.snippets.inline.draft || state.snippets.inline.error != state.messages.Tools.SnippetErrorName {
		t.Fatalf("draft %v, error %q", state.snippets.inline.draft, state.snippets.inline.error)
	}
	typeInto(state, hitSnippetInlineName, "Restart nginx")
	state.applyInlineSnippetEdits()
	if state.snippets.inline.error != state.messages.Tools.SnippetErrorCommand {
		t.Fatalf("error = %q", state.snippets.inline.error)
	}
	typeInto(state, hitSnippetInlineCommand, "systemctl restart nginx")
	state.applyInlineSnippetEdits()
	state.flushInlineSnippetSave()
	if state.snippets.inline.draft || len(state.snippets.list) != 1 {
		t.Fatalf("draft %v, snippets %+v", state.snippets.inline.draft, state.snippets.list)
	}
	if got := state.snippets.list[0]; got.Name != "Restart nginx" || got.Command != "systemctl restart nginx" || !got.Run {
		t.Fatalf("snippet = %+v", got)
	}

	// It is on the command palette, and choosing it types into the active shell.
	state.openCommandPalette()
	found := false
	for index := 0; index < len(state.commandPalette.entries); index++ {
		if strings.Contains(state.commandPalette.entries[index].label, "Restart nginx") {
			found = true
		}
	}
	if !found {
		t.Fatal("the snippet is not on the command palette")
	}
	state.closeCommandPalette()
	state.Click(hitSnippetSendList.At(0))
	if got := shell.typed(); got != "systemctl restart nginx\r" {
		t.Fatalf("the shell heard %q", got)
	}
	if !strings.Contains(state.status, "Restart nginx") {
		t.Fatalf("status = %q", state.status)
	}

	// Edited inline without Enter, it only types.
	if state.snippets.inline.name.String() != "Restart nginx" {
		t.Fatalf("inline editor name = %q", state.snippets.inline.name.String())
	}
	state.Click(hitSnippetInlineRun)
	state.Click(hitSnippetSendList.At(0))
	if got := shell.typed(); got != "systemctl restart nginx\rsystemctl restart nginx" {
		t.Fatalf("the shell heard %q", got)
	}

	if restarted := newTestState(t, options); len(restarted.snippets.list) != 1 || restarted.snippets.list[0].Run {
		t.Fatalf("restored snippets = %+v", restarted.snippets.list)
	}
	state.Click(hitSnippetRemove)
	if state.modal != modalSnippetDelete {
		t.Fatalf("deleting a snippet opened modal %d, want a confirmation", state.modal)
	}
	state.Click(hitSnippetDeleteConfirm)
	if len(state.snippets.list) != 0 {
		t.Fatalf("snippets after delete = %+v", state.snippets.list)
	}
}

func TestASnippetWithNowhereToGoSaysSo(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "n", Command: "ls", Run: true}}
	state.Click(hitSnippetSendList.At(0))
	if state.status != state.messages.Tools.StatusSnippetNoTerminal {
		t.Fatalf("status = %q", state.status)
	}
}

// twoPanes connects a host and splits it, so the tab has two live shells.
func twoPanes(t *testing.T) (state *State, first, second *fakeShell, firstID, secondID uint32) {
	t.Helper()
	world, options := newSharingWorld(t)
	state = newTestState(t, options)
	world.connectFirst(t, state)
	firstSession, _ := state.sessionByIDPointer(state.activeSessionID)
	firstID = firstSession.ID
	state.Click(hitPaneSplitHorizontal)
	secondID = state.activeSessionID
	firstSession.term.live = true
	secondSession, _ := state.sessionByIDPointer(secondID)
	secondSession.term.live = true
	state.Wake()
	if secondID == firstID || len(world.shared) != 1 {
		t.Fatalf("split did not make a second pane: %d %d", firstID, secondID)
	}
	return state, world.conns[0].shell(t), world.shared[0].shell(t), firstID, secondID
}

func insertText(state *State, session uint32, value string) {
	state.terminalText(session, app.TextEvent{Kind: app.TextInsert, Text: value})
}

func TestBroadcastTypesIntoEveryPaneOfTheTabUntilItIsTurnedOff(t *testing.T) {
	state, first, second, firstID, secondID := twoPanes(t)

	insertText(state, secondID, "a")
	if first.typed() != "" || second.typed() != "a" {
		t.Fatalf("before broadcast: first %q, second %q", first.typed(), second.typed())
	}

	state.Click(hitBroadcastTab)
	if !state.broadcastOn() || !state.broadcasting(firstID) || !state.broadcasting(secondID) {
		t.Fatalf("broadcast = %v", state.broadcastTabs)
	}
	insertText(state, secondID, "ls")
	if first.typed() != "ls" || second.typed() != "als" {
		t.Fatalf("while broadcasting: first %q, second %q", first.typed(), second.typed())
	}
	insertText(state, firstID, "x")
	if first.typed() != "lsx" || second.typed() != "alsx" {
		t.Fatalf("typing in the other pane: first %q, second %q", first.typed(), second.typed())
	}

	// A paste and an Enter go along; a pane that is not live is skipped.
	state.terminalText(firstID, app.TextEvent{Kind: app.TextPaste, Text: "echo hi"})
	if !strings.HasSuffix(second.typed(), "echo hi") {
		t.Fatalf("paste did not reach the other pane: %q", second.typed())
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalTestHitByID(state, firstID)})
	if !strings.HasSuffix(second.typed(), "\r") {
		t.Fatalf("Enter did not reach the other pane: %q", second.typed())
	}

	state.Click(hitBroadcastTab)
	if state.broadcastOn() {
		t.Fatal("broadcast stayed on")
	}
	before := first.typed()
	insertText(state, secondID, "q")
	if first.typed() != before {
		t.Fatalf("typing after broadcast was off reached the other pane: %q", first.typed())
	}
}

func TestBroadcastNeedsAtLeastTwoPanes(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.Click(hitBroadcastTab)
	if state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastNeedsSplit {
		t.Fatalf("broadcast %v, status %q", state.broadcastTabs, state.status)
	}
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitBroadcast); !ok || !hit.Disabled {
		t.Fatalf("a lone tab without a split: broadcast button %+v, present=%v; want it there and disabled", hit, ok)
	}
}

func TestBroadcastStaysInItsTabAndNeverCarriesProtocolReplies(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	firstSession, _ := state.sessionByIDPointer(state.activeSessionID)
	state.Click(hitPaneSplitHorizontal)
	secondID := state.activeSessionID
	state.Click(hitBroadcastTab)

	// Another tab, on a connection of its own.
	state.shareConnections = shareConnectionsOff
	state.startupReuse = false // the other tab must dial its own connection
	openEmptyTab(state)
	state.Click(hitHosts)
	openHost(state)
	otherConn := world.conns[len(world.conns)-1]
	otherConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	otherShell := otherConn.shell(t)
	otherID := state.activeSessionID
	if otherID == secondID || state.broadcasting(otherID) {
		t.Fatalf("the new tab broadcasts: %d", otherID)
	}
	insertText(state, otherID, "private")
	if strings.Contains(world.conns[0].shell(t).typed(), "private") || strings.Contains(world.shared[0].shell(t).typed(), "private") {
		t.Fatal("typing in another tab reached the broadcasting tab")
	}
	insertText(state, firstSession.ID, "shared")
	if strings.Contains(otherShell.typed(), "shared") {
		t.Fatal("broadcast leaked into another tab")
	}

	// Replies a terminal sends for its program stay in their pane.
	session, _ := state.sessionByIDPointer(firstSession.ID)
	peer := world.shared[0].shell(t)
	before := peer.typed()
	session.term.sendProtocol([]byte("\x1b[0n"))
	if peer.typed() != before {
		t.Fatal("a protocol reply was broadcast")
	}
}

// A screen of log lines is prepared again whenever it scrolls, so what the
// highlight rules add to preparing one line is what a busy terminal pays.
func BenchmarkPrepareALogLine(b *testing.B) {
	for name, rules := range map[string][]highlight.Rule{"no rules": nil, "builtin rules": highlight.Builtin()} {
		b.Run(name, func(b *testing.B) {
			screen := term.New(120, 3, 10)
			screen.Write([]byte("2026-10-17T10:11:12 host sshd[123]: Failed password for root from 192.168.1.20 port 22 ssh2"))
			look := darkPalette
			look.highlight = highlight.Compile(rules)
			var cache rowCache
			row := screen.Row(0)
			b.ReportAllocs()
			for b.Loop() {
				cache.begin()
				row.Version++ // as if the line had changed
				cache.row(row, 120, -1, cellSpan{}, &look, false)
			}
		})
	}
}

// A custom color still overrides the built-in color after a restart.
func TestAHighlightRuleWithAnExplicitColorIsKeptAcrossRestarts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	const level = "INFO"
	ink := highlight.RGB(0x50, 0xfa, 0x7b)
	state.highlighting.rules = []highlightRule{{Pattern: level, Color: ink}}
	state.recompileHighlights()
	state.save()
	saved, _, err := loadState(options.StatePath)
	if err != nil || len(saved.Highlights) != 1 || saved.Highlights[0].Color != "#50fa7b" {
		t.Fatalf("saved highlights = %+v, %v; want #50fa7b", saved.Highlights, err)
	}
	restarted := newTestState(t, options)
	if custom := customHighlights(restarted); len(custom) != 1 || custom[0].Color != ink {
		t.Fatalf("restored rules = %+v, want %v", custom, ink)
	}
	marks := make([]highlight.Color, len(level))
	if !restarted.highlights.Mark([]byte(level), marks) || marks[0] != ink {
		t.Fatalf("restored rule did not mark with its explicit color: %v", marks)
	}
}
