package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/richtext"
	"motty/internal/term"
)

// markdownTestSession builds a terminal with one visible row per line and the
// rich output feature on.
func markdownTestSession(t *testing.T) (*State, *Session, terminalGeometry) {
	t.Helper()
	state, session, geometry := selectionState()
	state.termPal = darkPalette
	session.term = newTerminal(30, 12)
	state.installTerminalHandlers(session)
	session.term.setRichOutput(true)
	return state, session, geometry
}

// rowForText finds the first presented row whose text contains want.
func rowForText(t *testing.T, session *Session, want string) (int, term.Row) {
	t.Helper()
	for row := 0; row < 12; row++ {
		line := session.term.presentedRow(row)
		if strings.Contains(termRowText(line), want) {
			return row, line
		}
	}
	var seen []string
	for row := 0; row < 12; row++ {
		seen = append(seen, termRowText(session.term.presentedRow(row)))
	}
	t.Fatalf("no presented row contains %q; rows=%q rich=%d", want, seen, len(session.term.rich.lines))
	return 0, term.Row{}
}

func TestMarkdownLinesGetCellStyles(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	session.term.write([]byte("# Title **bold**\r\n\r\n- item\r\n\r\n```go\r\nfunc x()\r\n```\r\n"))

	row, line := rowForText(t, session, "# Title")
	logical := session.term.presentedLogicalLine(row)
	deco := session.term.richRowDeco(row, line, 20)
	if deco == nil {
		t.Fatalf("heading row has no decoration (row=%d id=%d lines=%d)", row, line.ID, len(session.term.rich.lines))
	}
	if got := deco.cells[0].style; got&richtext.Heading == 0 || deco.cells[0].level != 1 {
		t.Fatalf("heading cell style = %v level %d, want Heading level 1", got, deco.cells[0].level)
	}
	if got := deco.cells[10].style; got&richtext.Bold == 0 {
		t.Fatalf("bold cell style = %v, want Bold", got)
	}
	// The row cache turns the decoration into painted runs.
	pal := darkPalette
	entry := session.term.cache.rowWithLogical(line, 20, -1, cellSpan{}, &pal, false, logical, deco)
	if len(entry.runs) == 0 {
		t.Fatal("heading row produced no runs")
	}
	if entry.runs[0].Weight != gfx.WeightBold {
		t.Fatalf("heading run weight = %v, want bold", entry.runs[0].Weight)
	}

	row, line = rowForText(t, session, "- item")
	deco = session.term.richRowDeco(row, line, 20)
	if deco == nil || deco.cells[0].style&richtext.ListMarker == 0 || deco.cells[0].rune != '•' {
		t.Fatalf("list marker decoration = %+v, want a • replacement", deco)
	}

	if len(session.term.rich.collapses) == 0 {
		t.Fatal("code fence rows were not collapsed")
	}
	if got := termRowText(session.term.presentedRow(4)); got != "func x()" {
		t.Fatalf("row after collapsed fence = %q, want the code line", got)
	}
	row, line = rowForText(t, session, "func x()")
	deco = session.term.richRowDeco(row, line, 20)
	if deco == nil || deco.background != richBGCode {
		t.Fatalf("code background = %+v", deco)
	}
}

func TestMarkdownKeepsSourceTextAndSearch(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	source := []byte("# Title **bold**\r\nbody text\r\n")
	session.term.write(source)
	if got := termRowText(session.term.presentedRow(0)); got != "# Title **bold**" {
		t.Fatalf("heading row text = %q, want the source text", got)
	}
	if got := termRowText(session.term.presentedRow(1)); got != "body text" {
		t.Fatalf("body row text = %q", got)
	}
	if matches, _ := session.term.screen.Search(nil, "**bold**", 4); len(matches) != 1 {
		t.Fatalf("search matches = %v, want the source text to remain searchable", matches)
	}
}

func TestMarkdownTableHeaderAndRows(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	session.term.write([]byte("| Name | Value |\r\n|------|------:|\r\n| a | 1 |\r\n"))
	{
		_, rows := session.term.presentedSize()
		layout := session.term.liveCommandLayout(rows)
		t.Logf("rows=%d total=%d top=%d follow=%v events=%+v tables=%d", rows, layout.total, layout.top, session.term.commandView.follow, layout.events, len(session.term.rich.tables))
	}
	rowForText(t, session, "Name")
	table := session.term.rich.tables[1]
	if table == nil {
		t.Fatalf("table block missing: %+v", session.term.rich.tables)
	}
	rendered := table.renderedRows(30)
	if len(rendered) != 5 {
		t.Fatalf("rendered table rows = %d, want top/header/rule/body/bottom", len(rendered))
	}
	if got := termRowText(session.term.presentedRow(0)); !strings.HasPrefix(got, "┌") {
		t.Fatalf("table top border = %q", got)
	}
	headerRow := termRowText(session.term.presentedRow(1))
	if !strings.Contains(headerRow, "Name") || !strings.Contains(headerRow, "Value") || !strings.HasPrefix(headerRow, "│") {
		t.Fatalf("table header row = %q", headerRow)
	}
	headerCells := rendered[1].cells
	boldHeader := false
	for _, cell := range headerCells {
		if cell.style&richtext.TableHeader != 0 && cell.style&richtext.Bold != 0 {
			boldHeader = true
		}
	}
	if !boldHeader {
		t.Fatal("table header cells are not bold TableHeader")
	}
	bodyRow := termRowText(session.term.presentedRow(3))
	if !strings.Contains(bodyRow, "a") || !strings.Contains(bodyRow, "1") {
		t.Fatalf("table body row = %q", bodyRow)
	}
	if got := termRowText(session.term.presentedRow(4)); !strings.HasPrefix(got, "└") {
		t.Fatalf("table bottom border = %q", got)
	}
}

func TestRichOutputDisabledLeavesPlainText(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	session.term.write([]byte("# Title\r\n"))
	row, line := rowForText(t, session, "# Title")
	if session.term.richRowDeco(row, line, 20) == nil {
		t.Fatal("heading not decorated before the switch went off")
	}
	session.term.setRichOutput(false)
	if len(session.term.rich.lines) != 0 {
		t.Fatalf("turning rich output off kept %d lines", len(session.term.rich.lines))
	}
	if deco := session.term.richRowDeco(row, line, 20); deco != nil {
		t.Fatalf("row still decorated after off: %+v", deco)
	}
	if got := termRowText(session.term.presentedRow(row)); got != "# Title" {
		t.Fatalf("plain text changed: %q", got)
	}
}

func TestRichOutputSkipsAltScreen(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	session.term.write([]byte("\x1b[?1049h"))
	session.term.write([]byte("# alt heading\r\n"))
	if len(session.term.rich.lines) != 0 {
		t.Fatalf("alt screen output was decorated: %d lines", len(session.term.rich.lines))
	}
	session.term.write([]byte("\x1b[?1049l# main heading\r\n"))
	row, line := rowForText(t, session, "main heading")
	if session.term.richRowDeco(row, line, 20) == nil {
		t.Fatal("main screen output after leaving alt is not decorated")
	}
}

func TestRichOutputResumesAfterScreenClear(t *testing.T) {
	_, session, _ := markdownTestSession(t)
	session.term.write([]byte("```\r\ninside\r\n"))
	if len(session.term.rich.lines) != 2 {
		t.Fatalf("fence lines = %d, want 2", len(session.term.rich.lines))
	}
	session.term.write([]byte("\x1b[2J\x1b[H# fresh\r\n"))
	if got := len(session.term.rich.lines); got != 1 {
		t.Fatalf("lines after clear = %d, want only the new heading", got)
	}
	row, line := rowForText(t, session, "# fresh")
	deco := session.term.richRowDeco(row, line, 20)
	if deco == nil || deco.cells[0].style&richtext.Heading == 0 {
		t.Fatalf("heading after clear = %+v", deco)
	}
}

func TestRichOutputSettingPersistsAndApplies(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	var canvas gfx.Canvas
	demoPaint(state, &canvas, gfx.Size{Width: 1400, Height: 5000})
	if !contains(demoTexts(&canvas), state.messages.SettingsTerminalRichOutput) {
		t.Fatal("terminal display page does not show the rich output row")
	}
	if state.terminalRichOutputOff {
		t.Fatal("rich output should default on")
	}
	state.Click(hitSettingsRichOutput)
	if !state.terminalRichOutputOff {
		t.Fatal("clicking the row did not turn rich output off")
	}
	restored := newTestState(t, options)
	if !restored.terminalRichOutputOff {
		t.Fatal("rich output setting did not persist")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if restored.terminalRichOutputOff {
		t.Fatal("restore defaults left rich output off")
	}

	// The setting applies to sessions already open without reconnecting.
	__, open, _ := selectionState()
	open.term.setRichOutput(true)
	__.applyTerminalRichOutput(false)
	if open.term.rich.enabled {
		t.Fatal("turning the setting off left an open terminal enabled")
	}
	__.applyTerminalRichOutput(true)
	if !open.term.rich.enabled {
		t.Fatal("turning the setting on left an open terminal disabled")
	}
}
