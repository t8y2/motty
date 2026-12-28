package workbench

import (
	"fmt"
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/risk"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
)

// selectAnswerRange selects bytes of the primary block of one row, as a drag
// inside it would.
func selectAnswerRange(panel *aiPanel, row, start, end int) {
	surface := aiTextSurface(row, aiTextPrimary)
	panel.textSelect.Select(ui.TextPoint{Surface: surface, Offset: start}, ui.TextPoint{Surface: surface, Offset: end})
}

func selectAnswerText(t *testing.T, state *State, start, end int) *aiPanel {
	t.Helper()
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta gamma"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	selectAnswerRange(panel, 0, start, end)
	paintAt(state, panelWide)
	if text, ok := panel.aiTextSelectionText(); !ok || text == "" {
		t.Fatalf("the answer selection is not readable: %q %v", text, ok)
	}
	return panel
}

func hitIndex(hits []gfx.Hit, id gfx.ID) int {
	for index, hit := range hits {
		if hit.ID == id {
			return index
		}
	}
	return -1
}

func TestAnswerBodyIsAFocusableTextRegionBeforeLinksAndButtons(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "See [a link](https://example.com) and\n\n```\nls -la\n```\n"}}
	canvas, _ := paintAt(state, panelWide)
	textID, linkID, copyID := hitAIAnswerText.At(0), hitAILinks.At(0), hitAICopies.At(0)
	textHit, ok := canvasHit(canvas.Hits(), textID)
	if !ok {
		t.Fatalf("the answer body has no hit: %+v", canvas.Hits())
	}
	if textHit.Role != gfx.RoleGroup || !textHit.Focusable || !textHit.SkipTab {
		t.Fatalf("answer body hit = %+v, want a focusable group outside Tab order", textHit)
	}
	if textHit.Label != state.messages.AIPanel.AnswerText {
		t.Fatalf("answer body label = %q", textHit.Label)
	}
	if textHit.Bounds != state.ai.panel.rows[0].textRect || textHit.Bounds.Height != state.ai.panel.rows[0].md.Height() {
		t.Errorf("answer body covers %+v, painted text is %+v", textHit.Bounds, state.ai.panel.rows[0].textRect)
	}
	textAt, linkAt, copyAt := hitIndex(canvas.Hits(), textID), hitIndex(canvas.Hits(), linkID), hitIndex(canvas.Hits(), copyID)
	if textAt < 0 || linkAt < 0 || copyAt < 0 {
		t.Fatalf("text, link and copy hits at %d, %d, %d: %+v", textAt, linkAt, copyAt, canvas.Hits())
	}
	if !(textAt < linkAt && linkAt < copyAt) {
		t.Fatalf("hits are declared text=%d link=%d copy=%d; links and buttons must win", textAt, linkAt, copyAt)
	}
}

func answerPointer(state *State, kind gfx.PointerEventKind, at gfx.Point, target gfx.ID) gfx.EventResult {
	return answerPointerCaptured(state, kind, at, target, kind != gfx.PointerDown)
}

func answerPointerCaptured(state *State, kind gfx.PointerEventKind, at gfx.Point, target gfx.ID, captured bool) gfx.EventResult {
	return state.Pointer(gfx.PointerEvent{
		Kind: kind, Button: gfx.PointerButtonPrimary, X: at.X, Y: at.Y, Target: target, Captured: captured, Viewport: panelWide,
	})
}

func hitCenter(t *testing.T, canvas *gfx.Canvas, id gfx.ID) gfx.Point {
	t.Helper()
	hit, ok := canvasHit(canvas.Hits(), id)
	if !ok {
		t.Fatalf("no hit %v in %+v", id, canvas.Hits())
	}
	return gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
}

func dragSelectWholeText(t *testing.T, state *State, canvas *gfx.Canvas, id gfx.ID) {
	t.Helper()
	hit, ok := canvasHit(canvas.Hits(), id)
	if !ok {
		t.Fatalf("no selectable text hit %v in %+v", id, canvas.Hits())
	}
	start := gfx.Point{X: hit.Bounds.X + 1, Y: hit.Bounds.Y + 1}
	end := gfx.Point{X: hit.Bounds.X + hit.Bounds.Width, Y: hit.Bounds.Y + hit.Bounds.Height - 1}
	if result := answerPointer(state, gfx.PointerDown, start, id); !result.Handled || result.Focus != id {
		t.Fatalf("pressing selectable text = %+v, want focus %v", result, id)
	}
	answerPointer(state, gfx.PointerMove, end, id)
	answerPointer(state, gfx.PointerUp, end, id)
	if !state.ai.panel.hasAITextSelection() {
		t.Fatalf("dragging %v left no selection: %+v", id, state.ai.panel.textSelect)
	}
}

func copyChord(target gfx.ID) gfx.KeyEvent {
	return gfx.KeyEvent{Text: "c", Modifiers: keymap.Primary, Target: target}
}

func TestCopyChordCopiesTheAnswerSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	_ = selectAnswerText(t, state, 0, 5)
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	result := state.Shortcut(copyChord(hitAIAnswerText.At(0)))
	if !result.Handled || copied != "alpha" {
		t.Fatalf("copy chord copied %q, handled=%v; want the selected text", copied, result.Handled)
	}
}

func TestNamedCopyBindingCopiesTheAnswerSelection(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	selectAnswerText(t, state, 0, 5)
	state.shortcuts.bind(shortcutCopy, keymap.Chord{Key: gfx.KeyF8})
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyF8, Target: hitAIAnswerText.At(0)})
	if !result.Handled || copied != "alpha" {
		t.Fatalf("named copy binding copied %q, result=%+v", copied, result)
	}
}

func TestUserMessageDragSelectsAndCopiesWithoutVisualWraps(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	text := strings.Repeat("copy this user question ", 12)
	state.ai.items = []aiItem{{kind: aiUser, text: text}}
	canvas, _ := paintAt(state, panelWide)
	id := hitAIAnswerText.At(0)
	dragSelectWholeText(t, state, canvas, id)
	if got, ok := state.ai.panel.aiTextSelectionText(); !ok || got != text {
		t.Fatalf("selected user text %q, %v; want %q", got, ok, text)
	}
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	if result := state.Shortcut(copyChord(id)); !result.Handled || copied != text {
		t.Fatalf("copying user text = %q, %+v", copied, result)
	}
	canvas, _ = paintAt(state, panelWide)
	if rects := markdownSelectionRects(canvas, withAlpha(state.pal.text, 0.25)); len(rects) == 0 {
		t.Fatalf("the user selection was not highlighted: %+v", state.ai.panel.textSelect)
	}
}

func TestToolCommandAndOutputDragSelectAndCopy(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	command := "cd /dev && pwd"
	output := "/dev\n[exit status 0]"
	state.ai.items = []aiItem{{
		kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_exec", Arguments: `{"command":"` + command + `"}`},
		status: aiToolDone, result: output,
	}}
	paintAt(state, panelWide)
	state.Click(hitAIRows.At(0))
	canvas, _ := paintAt(state, panelWide)

	commandID := hitAIAnswerText.At(0)
	dragSelectWholeText(t, state, canvas, commandID)
	if got, ok := state.ai.panel.aiTextSelectionText(); !ok || got != command {
		t.Fatalf("selected command %q, %v; want %q", got, ok, command)
	}

	outputID := hitAIToolOutputText.At(0)
	dragSelectWholeText(t, state, canvas, outputID)
	if got, ok := state.ai.panel.aiTextSelectionText(); !ok || got != output {
		t.Fatalf("selected output %q, %v; want %q", got, ok, output)
	}
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	if result := state.Shortcut(copyChord(outputID)); !result.Handled || copied != output {
		t.Fatalf("copying tool output = %q, %+v", copied, result)
	}

	state.Click(hitAIRows.At(0))
	canvas, _ = paintAt(state, panelWide)
	if state.ai.panel.hasAITextSelection() {
		t.Fatal("collapsing the output kept its selection")
	}
	if _, ok := canvasHit(canvas.Hits(), outputID); ok {
		t.Fatal("collapsed output still has a selectable text hit")
	}
}

func TestToolOutputSelectionCopiesOnlyVisibleLines(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{
		kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_read"}, status: aiToolDone,
		result: strings.Repeat("visible\n", aiMaxOutput) + "hidden",
	}}
	paintAt(state, panelWide)
	state.Click(hitAIRows.At(0))
	canvas, _ := paintAt(state, panelWide)
	dragSelectWholeText(t, state, canvas, hitAIToolOutputText.At(0))
	want := strings.TrimSuffix(strings.Repeat("visible\n", aiMaxOutput), "\n")
	if got, ok := state.ai.panel.aiTextSelectionText(); !ok || got != want {
		t.Fatalf("selected truncated output %q, %v; want only %q", got, ok, want)
	}
}

func TestCopyChordWithoutAnAnswerSelectionLeavesTheClipboardAlone(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	panel.clearAITextSelection()
	copied := "unchanged"
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	result := state.Shortcut(copyChord(hitAIAnswerText.At(0)))
	if !result.Handled || copied != "unchanged" {
		t.Fatalf("copy with no selection wrote %q, handled=%v", copied, result.Handled)
	}
}

func TestCopyChordInTheComposerDoesNotCopyTheAnswerSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	copied := "unchanged"
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.Shortcut(copyChord(hitAIInput))
	if copied != "unchanged" {
		t.Fatalf("the composer copy wrote the answer %q", copied)
	}
	if !panel.hasAITextSelection() {
		t.Fatal("a copy in the composer cleared the answer selection")
	}
}

func TestCopyChordInTheTerminalDoesNotCopyTheAnswerSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	copied := "unchanged"
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.Shortcut(copyChord(state.activeTerminalFocusHit()))
	if copied != "unchanged" {
		t.Fatalf("the terminal copy wrote the answer %q", copied)
	}
	if !panel.hasAITextSelection() {
		t.Fatal("a copy in the terminal cleared the answer selection")
	}
}

func TestEscapeClearsTheAnswerSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(state, 0)}); result.Handled && !panel.hasAITextSelection() {
		t.Fatal("Escape in the terminal cleared the answer selection")
	}
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitAIAnswerText.At(0)})
	if !result.Handled || !result.Repaint {
		t.Fatalf("Escape on the answer = %+v", result)
	}
	if panel.hasAITextSelection() {
		t.Fatalf("Escape kept the selection: %+v", panel.textSelect)
	}
}

func TestEscapeDismissesTheApprovalBeforeClearingTheSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	approval := approvalFixture(state, risk.Medium, false)
	paintAt(state, panelWide)
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitAIAnswerText.At(0)})
	if !result.Handled {
		t.Fatal("Escape was not taken")
	}
	select {
	case answer := <-approval.reply:
		if answer.approved {
			t.Fatal("Escape approved the command")
		}
	default:
		t.Fatal("Escape did not answer the waiting approval")
	}
	if !panel.hasAITextSelection() {
		t.Fatalf("answering the approval cleared the selection: %+v", panel.textSelect)
	}
	paintAt(state, panelWide)
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitAIAnswerText.At(0)})
	if panel.hasAITextSelection() {
		t.Fatalf("the second Escape kept the selection: %+v", panel.textSelect)
	}
}

func firstLinkHit(t *testing.T, canvas *gfx.Canvas) gfx.ID {
	t.Helper()
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitAILinks {
			return hit.ID
		}
	}
	t.Fatalf("no link hit in %+v", canvas.Hits())
	return gfx.ID{}
}

func TestAnswerLinkOpensAndClearsTheSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	var opened []string
	state.options.OpenURL = func(url string) error { opened = append(opened, url); return nil }
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "See [the first](https://one.example/a) and more text."}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	selectAnswerRange(panel, 0, 0, 4)
	canvas, _ := paintAt(state, panelWide)
	link := firstLinkHit(t, canvas)
	// The real pointer path first, like the runtime: pressing a link is a press
	// outside the answer text, so the selection goes.
	answerPointer(state, gfx.PointerDown, hitCenter(t, canvas, link), link)
	if panel.hasAITextSelection() {
		t.Fatalf("pressing a link kept the selection: %+v", panel.textSelect)
	}
	state.Click(link)
	if len(opened) != 1 || opened[0] != "https://one.example/a" {
		t.Fatalf("opened %v", opened)
	}
}

func TestCodeCopyButtonCopiesItsBlockAndClearsTheSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "Run:\n```\nls -la\n```"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	selectAnswerRange(panel, 0, 0, 3)
	canvas, _ := paintAt(state, panelWide)
	button := hitAICopies.At(0)
	answerPointer(state, gfx.PointerDown, hitCenter(t, canvas, button), button)
	if panel.hasAITextSelection() {
		t.Fatalf("pressing the copy button kept the selection: %+v", panel.textSelect)
	}
	state.Click(button)
	if copied != "ls -la" {
		t.Fatalf("copy button copied %q", copied)
	}
}

func TestAnswerTextDragAcrossALinkStillSelects(t *testing.T) {
	state, _ := panelState(t, nil)
	var opened []string
	state.options.OpenURL = func(url string) error { opened = append(opened, url); return nil }
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha [link](https://example.com) omega"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	start := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	end := gfx.Point{X: row.textRect.X + row.textRect.Width - 1, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerDown, start, id)
	answerPointer(state, gfx.PointerMove, end, id)
	answerPointer(state, gfx.PointerUp, end, id)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha link omega" {
		t.Fatalf("drag across a link selected %q, %v", got, ok)
	}
	if len(opened) != 0 {
		t.Fatalf("dragging across a link opened %v", opened)
	}
}

func TestPressesOutsideTextAndCollapsibleHeadersCreateNoSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiUser, text: "a question"},
		{kind: aiReasoning, text: "thinking about it"},
		{kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_read"}, status: aiToolDone},
		{kind: aiAssistant, text: "the answer"},
	}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	for index, target := range []gfx.ID{{}, hitAIRows.At(1), hitAIRows.At(2)} {
		row := &panel.rows[index]
		at := gfx.Point{X: panel.list.X + 20, Y: panel.list.Y + row.top + row.height/2}
		answerPointer(state, gfx.PointerDown, at, target)
		if panel.hasAITextSelection() {
			t.Fatalf("press on row %d left a selection: %+v", index, panel.textSelect)
		}
		answerPointer(state, gfx.PointerUp, at, target)
	}
	for index := 1; index <= 2; index++ {
		if panel.rows[index].expanded {
			t.Fatalf("a press expanded row %d", index)
		}
	}
	state.Click(hitAIRows.At(1))
	if !panel.rows[1].expanded {
		t.Fatal("the reasoning row's click no longer expands it")
	}
}

func TestAnswerTextDragUpwardKeepsTheAnchorAcrossPaints(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta\ngamma delta"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	// Start at the beginning of the second line and drag up.
	second := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + row.md.Height() - 1}
	answerPointer(state, gfx.PointerDown, second, id)
	anchor := panel.textSelect.Anchor.Offset
	if anchor != len("alpha beta\n") {
		t.Fatalf("the drag started at %d, want the second line", anchor)
	}
	// Two moves with a repaint between each, as the application paints while
	// the pointer is still down.
	middle := gfx.Point{X: row.textRect.X + row.textRect.Width - 20, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerMove, middle, id)
	paintAt(state, panelWide)
	if got := panel.textSelect.Anchor.Offset; got != anchor {
		t.Fatalf("the first repaint moved the anchor from %d to %d", anchor, got)
	}
	first := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerMove, first, id)
	paintAt(state, panelWide)
	if got := panel.textSelect.Anchor.Offset; got != anchor {
		t.Fatalf("the second repaint moved the anchor from %d to %d", anchor, got)
	}
	answerPointer(state, gfx.PointerUp, first, id)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta\n" {
		t.Fatalf("the upward drag selected %q, %v; want the whole first line and its break", got, ok)
	}
}

func TestAnswerTextDragIgnoresAnUncapturedMove(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta gamma"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	start := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	end := gfx.Point{X: row.textRect.X + row.textRect.Width - 1, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerDown, start, id)
	answerPointerCaptured(state, gfx.PointerMove, end, id, true)
	atEnd := panel.textSelect.Focus.Offset
	answerPointerCaptured(state, gfx.PointerMove, start, id, false)
	if got := panel.textSelect.Focus.Offset; got != atEnd {
		t.Fatalf("an uncaptured move changed the focus from %d to %d", atEnd, got)
	}
}

func TestAnswerTextDragEndsWhenThePointerLeaves(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta gamma"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	start := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	end := gfx.Point{X: row.textRect.X + row.textRect.Width - 1, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerDown, start, id)
	answerPointerCaptured(state, gfx.PointerMove, end, id, true)
	answerPointerCaptured(state, gfx.PointerExit, end, id, true)
	if panel.textSelect.Dragging() {
		t.Fatal("the drag is still active after the pointer left")
	}
	if !panel.hasAITextSelection() {
		t.Fatal("leaving the window dropped the selection")
	}
	atExit := panel.textSelect.Focus.Offset
	answerPointerCaptured(state, gfx.PointerMove, start, id, true)
	if got := panel.textSelect.Focus.Offset; got != atExit {
		t.Fatalf("a move after leaving extended the selection from %d to %d", atExit, got)
	}
}

func TestAnswerSelectionSurvivesARewrap(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 10)
	// A longer tail rebuilds the row; the existing text is its prefix, so the
	// selection stays.
	state.ai.items[0].text = "alpha beta gamma " + strings.Repeat("a longer tail that wraps. ", 30)
	paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta" {
		t.Fatalf("before the rewrap: %q, %v", got, ok)
	}
	paintAt(state, gfx.Size{Width: 1000, Height: 900})
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta" {
		t.Fatalf("after the rewrap: %q, %v", got, ok)
	}
}

func TestAnswerSelectionSurvivesAnotherRowStreaming(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "a second answer"})
	paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha" {
		t.Fatalf("while another row streamed: %q, %v", got, ok)
	}
}

func TestAnswerTextDragSelectsAcrossVisualLines(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta\ngamma delta"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	start := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	end := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + row.md.Height() - 1}

	result := answerPointer(state, gfx.PointerDown, start, id)
	if !result.Handled || result.Focus != id {
		t.Fatalf("pressing the answer = %+v, want it focused", result)
	}
	if !panel.textSelect.Dragging() || panel.textSelect.Anchor != (ui.TextPoint{Surface: aiTextSurface(0, aiTextPrimary)}) {
		t.Fatalf("press did not start a selection: %+v", panel.textSelect)
	}
	answerPointer(state, gfx.PointerMove, end, id)
	if !panel.textSelect.Dragging() {
		t.Fatal("the drag ended before the button was released")
	}
	if got := panel.textSelect.Focus.Offset; got != len("alpha beta\n") {
		t.Fatalf("dragging to the second line selected to %d, want %d", got, len("alpha beta\n"))
	}
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta\n" {
		t.Fatalf("selected %q, %v", got, ok)
	}

	canvas, _ := paintAt(state, panelWide)
	// The panel overrides the Markdown default for its palette (see
	// paintAIAssistant), so the highlight is the terminal's recipe.
	selected := withAlpha(state.pal.text, 0.25)
	if rects := markdownSelectionRects(canvas, selected); len(rects) == 0 {
		t.Fatalf("the selection was not highlighted: %+v", canvas.Rectangles())
	}
	answerPointer(state, gfx.PointerUp, end, id)
	if panel.textSelect.Dragging() {
		t.Fatal("the selection is still dragging after the release")
	}
	if !panel.hasAITextSelection() {
		t.Fatal("the release cleared the selection")
	}
}

func TestAnswerTextPressOutsideClearsTheSelectionWithoutSwallowingThePress(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	result := answerPointer(state, gfx.PointerDown, gfx.Point{X: 10, Y: 10}, hitAIInput)
	if !result.Repaint {
		t.Fatal("clearing the selection asked for no repaint")
	}
	if panel.hasAITextSelection() {
		t.Fatalf("a press outside kept the selection: %+v", panel.textSelect)
	}
}

func TestAnswerTextClickWithoutADragLeavesNoSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)
	at := gfx.Point{X: row.textRect.X + 1, Y: row.textRect.Y + 1}
	answerPointer(state, gfx.PointerDown, at, id)
	answerPointer(state, gfx.PointerUp, at, id)
	if panel.hasAITextSelection() {
		t.Fatalf("a click left a selection: %+v", panel.textSelect)
	}
}

func TestAnswerTextDragRunsOnIntoTheNextMessage(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiAssistant, text: "first answer"},
		{kind: aiAssistant, text: "second answer"},
	}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	first, second := &panel.rows[0], &panel.rows[1]
	id := hitAIAnswerText.At(0)
	answerPointer(state, gfx.PointerDown, gfx.Point{X: first.textRect.X + 1, Y: first.textRect.Y + 1}, id)
	answerPointer(state, gfx.PointerMove, gfx.Point{X: first.textRect.X + first.textRect.Width - 1, Y: second.textRect.Y + 1}, id)
	if got := panel.textSelect.Focus.Surface; got != aiTextSurface(1, aiTextPrimary) {
		t.Fatalf("the drag stayed in surface %d", got)
	}
	answerPointer(state, gfx.PointerMove, gfx.Point{X: second.textRect.X + second.textRect.Width - 1, Y: second.textRect.Y + second.textRect.Height - 1}, id)
	answerPointer(state, gfx.PointerUp, gfx.Point{X: second.textRect.X + second.textRect.Width - 1, Y: second.textRect.Y + second.textRect.Height - 1}, id)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "first answer\n\nsecond answer" {
		t.Fatalf("the drag selected %q, %v", got, ok)
	}
}

func TestAnswerTextDragThroughTheGapBetweenMessagesGoesOn(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiAssistant, text: "first answer"},
		{kind: aiAssistant, text: "second answer"},
	}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	first, second := &panel.rows[0], &panel.rows[1]
	gap := (first.textRect.Y + first.textRect.Height + second.textRect.Y) / 2
	id := hitAIAnswerText.At(0)
	answerPointer(state, gfx.PointerDown, gfx.Point{X: first.textRect.X + 1, Y: first.textRect.Y + 1}, id)
	answerPointer(state, gfx.PointerMove, gfx.Point{X: first.textRect.X + 1, Y: gap}, id)
	if !panel.hasAITextSelection() {
		t.Fatal("dragging into the gap below the message selected nothing")
	}
	answerPointer(state, gfx.PointerUp, gfx.Point{X: first.textRect.X + 1, Y: gap}, id)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "first answer" {
		t.Fatalf("the drag selected %q, %v", got, ok)
	}
}

func TestSelectionAcrossMessagesCoversTheBlocksBetween(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiAssistant, text: "alpha beta"},
		{kind: aiUser, text: "gamma delta"},
		{kind: aiAssistant, text: "epsilon zeta"},
	}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	panel.textSelect.Select(
		ui.TextPoint{Surface: aiTextSurface(0, aiTextPrimary), Offset: len("alpha ")},
		ui.TextPoint{Surface: aiTextSurface(2, aiTextPrimary), Offset: len("epsilon")},
	)
	canvas, _ := paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "beta\n\ngamma delta\n\nepsilon" {
		t.Fatalf("copied %q, %v", got, ok)
	}
	if highlighted := markdownSelectionRects(canvas, withAlpha(state.pal.text, 0.25)); len(highlighted) == 0 {
		t.Fatal("the selected blocks were not highlighted")
	}
}

func markdownSelectionRects(canvas *gfx.Canvas, color gfx.Color) []gfx.Rectangle {
	var found []gfx.Rectangle
	for _, rectangle := range canvas.Rectangles() {
		if rectangle.Color == color {
			found = append(found, rectangle)
		}
	}
	return found
}

func TestAnswerSelectionClearsWhenTheConversationIsReset(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	state.aiPanelReset()
	if panel.hasAITextSelection() || panel.textSelect != (ui.TextSelection{}) {
		t.Fatalf("reset kept the selection: %+v", panel.textSelect)
	}

	panel = selectAnswerText(t, state, 0, 5)
	state.aiNewConversation()
	if panel.hasAITextSelection() {
		t.Fatalf("a new conversation kept the selection: %+v", panel.textSelect)
	}

	panel = selectAnswerText(t, state, 0, 5)
	state.setAIPanelOpen(false)
	if panel.hasAITextSelection() {
		t.Fatalf("closing the panel kept the selection: %+v", panel.textSelect)
	}
}

func TestOpeningHistoryClearsTheAnswerSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	clickAIPanelPage(t, state, hitAIHistory)
	if panel.hasAITextSelection() {
		t.Fatalf("the history list kept the selection: %+v", panel.textSelect)
	}
}

func TestAnswerSelectionSurvivesAStreamedAppend(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	state.ai.items[0].text = "alpha beta gamma and a streamed tail"
	paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha" {
		t.Fatalf("the appended answer selected %q, %v", got, ok)
	}
}

// Streaming can change how a source prefix renders, which shifts every offset
// after it. The selection has to go rather than point at other characters.
func TestAnswerSelectionClearsWhenStreamingChangesTheRendering(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "a `中"}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	// With the backtick still unclosed it is literal text, so "中" starts at 3.
	selectAnswerRange(panel, 0, 3, 6)
	paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "中" {
		t.Fatalf("the unclosed-backtick answer selected %q, %v", got, ok)
	}
	// The closing backtick renders the run as inline code: "a 中", one byte
	// shorter, so the old offsets no longer name the same characters.
	state.ai.items[0].text = "a `中`"
	paintAt(state, panelWide)
	if got, ok := panel.aiTextSelectionText(); ok {
		t.Fatalf("a rendering change kept the selection as %q", got)
	}
}

func TestAnswerSelectionClearsWhenTheMessageIsReplaced(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	state.ai.items[0].text = "something else entirely"
	paintAt(state, panelWide)
	if panel.hasAITextSelection() {
		t.Fatalf("a replaced message kept the selection: %+v", panel.textSelect)
	}
}

func TestAnswerSelectionClearsWhenTheRowGoesAway(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	state.ai.items = nil
	paintAt(state, panelWide)
	if panel.hasAITextSelection() {
		t.Fatalf("a removed row kept the selection: %+v", panel.textSelect)
	}
}

func TestAnswerSelectionClampsToTheRenderedText(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 1000)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta gamma" {
		t.Fatalf("an oversized selection copies %q, %v", got, ok)
	}
	if panel.textSelect.Focus.Offset != len("alpha beta gamma") {
		t.Fatalf("the selection was not clamped: %+v", panel.textSelect)
	}
}

// A message past the block's line budget must say it was cut; before this the
// last painted row looked like the end of what the user sent.
func TestTruncatedUserMessageEndsWithAnEllipsis(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	var text strings.Builder
	for range 5000 {
		text.WriteString("line\n")
	}
	state.ai.items = []aiItem{{kind: aiUser, text: text.String()}}
	canvas, _ := paintAt(state, panelWide)
	for _, painted := range canvas.Texts() {
		if strings.HasSuffix(painted.Value, "…") {
			return
		}
	}
	t.Fatal("the truncated user message does not show that it was cut")
}

func answerCaretCenter(t *testing.T, view *aiRowView, offset int) gfx.Point {
	t.Helper()
	caret, ok := view.md.CaretAt(offset)
	if !ok {
		t.Fatalf("no caret at offset %d", offset)
	}
	return gfx.Point{X: caret.X + 2, Y: caret.Y + caret.Height/2}
}

func TestDoubleClickSelectsWordAndExtendsByWords(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	body := "alpha beta_two 中文测试 omega\nsecond line"
	state.ai.items = []aiItem{{kind: aiAssistant, text: body}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)

	// Double-click inside an identifier with an underscore selects the whole token.
	wordAt := answerCaretCenter(t, row, strings.Index(body, "beta_two")+3)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, X: wordAt.X, Y: wordAt.Y, Target: id, Viewport: panelWide})
	if got, ok := panel.aiTextSelectionText(); !ok || got != "beta_two" {
		t.Fatalf("double-click selected %q, %v; want %q", got, ok, "beta_two")
	}

	// Dragging backward keeps the originally double-clicked word inside the selection.
	alphaAt := answerCaretCenter(t, row, 2)
	answerPointerCaptured(state, gfx.PointerMove, alphaAt, id, true)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta_two" {
		t.Fatalf("backward word drag selected %q, %v; want %q", got, ok, "alpha beta_two")
	}

	// Dragging forward across CJK text keeps the original word as the anchor.
	cjkAt := answerCaretCenter(t, row, strings.Index(body, "中文测试")+3)
	answerPointerCaptured(state, gfx.PointerMove, cjkAt, id, true)
	answerPointerCaptured(state, gfx.PointerUp, cjkAt, id, true)
	if panel.textSelect.Dragging() {
		t.Fatal("word drag did not end on PointerUp")
	}
	if got, ok := panel.aiTextSelectionText(); !ok || got != "beta_two 中文测试" {
		t.Fatalf("forward word drag selected %q, %v; want %q", got, ok, "beta_two 中文测试")
	}

	// Double-clicking past the right end of a line selects its trailing word, not the newline.
	lineEndY := answerCaretCenter(t, row, strings.Index(body, "omega")).Y
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, X: row.textRect.X + row.textRect.Width - 1, Y: lineEndY, Target: id, Viewport: panelWide})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, ClickCount: 2, X: row.textRect.X + row.textRect.Width - 1, Y: lineEndY, Target: id, Captured: true, Viewport: panelWide})
	if got, ok := panel.aiTextSelectionText(); !ok || got != "omega" {
		t.Fatalf("line-end double-click selected %q, %v; want %q", got, ok, "omega")
	}
}

func TestTripleClickSelectsParagraphOrCodeLineAndExtends(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	longPara := strings.Repeat("wrapping paragraph word ", 8) + "end"
	body := longPara + "\n\n```\nfirst line\nsecond line\n```"
	state.ai.items = []aiItem{{kind: aiAssistant, text: body}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)

	// Triple-click on a wrapped paragraph selects the whole logical paragraph.
	paraAt := answerCaretCenter(t, row, 10)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 3, X: paraAt.X, Y: paraAt.Y, Target: id, Viewport: panelWide})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, ClickCount: 3, X: paraAt.X, Y: paraAt.Y, Target: id, Captured: true, Viewport: panelWide})
	if got, ok := panel.aiTextSelectionText(); !ok || got != longPara+"\n" {
		t.Fatalf("triple-click paragraph selected %q, %v; want %q", got, ok, longPara+"\n")
	}

	// Triple-click inside a fenced code block selects that code line and extends by lines.
	rendered := row.md.SelectedText(ui.TextRange{Focus: row.md.TextLen()})
	firstOffset := strings.Index(rendered, "first line")
	secondOffset := strings.Index(rendered, "second line")
	firstAt := answerCaretCenter(t, row, firstOffset+2)
	secondAt := answerCaretCenter(t, row, secondOffset+2)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 3, X: firstAt.X, Y: firstAt.Y, Target: id, Viewport: panelWide})
	answerPointerCaptured(state, gfx.PointerMove, secondAt, id, true)
	answerPointerCaptured(state, gfx.PointerUp, secondAt, id, true)
	if got, ok := panel.aiTextSelectionText(); !ok || got != "first line\nsecond line" {
		t.Fatalf("triple-click code drag selected %q, %v; want %q", got, ok, "first line\nsecond line")
	}
}

func TestShiftClickExtendsFromLastPressOrSelection(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	body := "alpha beta gamma delta"
	state.ai.items = []aiItem{{kind: aiAssistant, text: body}}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	row := &panel.rows[0]
	id := hitAIAnswerText.At(0)

	// Single click without dragging leaves no selection, but preserves the anchor for Shift+click.
	start := answerCaretCenter(t, row, 0)
	answerPointer(state, gfx.PointerDown, start, id)
	answerPointer(state, gfx.PointerUp, start, id)
	if panel.hasAITextSelection() {
		t.Fatal("click left a selection")
	}

	caretMid, ok := row.md.CaretAt(len("alpha beta"))
	if !ok {
		t.Fatal("no caret at mid")
	}
	mid := gfx.Point{X: caretMid.X, Y: caretMid.Y + caretMid.Height/2}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: gfx.ModifierShift, ClickCount: 1, X: mid.X, Y: mid.Y, Target: id, Viewport: panelWide})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: gfx.ModifierShift, ClickCount: 1, X: mid.X, Y: mid.Y, Target: id, Captured: true, Viewport: panelWide})
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta" {
		t.Fatalf("shift-click from click anchor selected %q, %v; want %q", got, ok, "alpha beta")
	}

	// Another Shift+click extends further from the original anchor.
	caretEnd, ok := row.md.CaretAt(len("alpha beta gamma"))
	if !ok {
		t.Fatal("no caret at end")
	}
	end := gfx.Point{X: caretEnd.X, Y: caretEnd.Y + caretEnd.Height/2}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: gfx.ModifierShift, ClickCount: 1, X: end.X, Y: end.Y, Target: id, Viewport: panelWide})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: gfx.ModifierShift, ClickCount: 1, X: end.X, Y: end.Y, Target: id, Captured: true, Viewport: panelWide})
	if got, ok := panel.aiTextSelectionText(); !ok || got != "alpha beta gamma" {
		t.Fatalf("second shift-click selected %q, %v; want %q", got, ok, "alpha beta gamma")
	}
}

func TestNoticeAndExpandedReasoningSelectAndCopy(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	reason := "checking the host logs first"
	notice := "request failed: timeout"
	state.ai.items = []aiItem{
		{kind: aiReasoning, text: reason},
		{kind: aiNotice, text: notice},
	}
	canvas, _ := paintAt(state, panelWide)
	panel := &state.ai.panel

	// Collapsed reasoning exposes no selectable body hit.
	if _, ok := canvasHit(canvas.Hits(), hitAIAnswerText.At(0)); ok {
		t.Fatal("collapsed reasoning exposed a selectable text hit")
	}

	// Notice text is immediately selectable, highlightable and copyable.
	noticeID := hitAIAnswerText.At(1)
	dragSelectWholeText(t, state, canvas, noticeID)
	if got, ok := panel.aiTextSelectionText(); !ok || got != notice {
		t.Fatalf("notice selection = %q, %v; want %q", got, ok, notice)
	}
	canvas, _ = paintAt(state, panelWide)
	if rects := markdownSelectionRects(canvas, withAlpha(state.pal.text, 0.25)); len(rects) == 0 {
		t.Fatal("notice selection was not highlighted")
	}
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	if result := state.Shortcut(copyChord(noticeID)); !result.Handled || copied != notice {
		t.Fatalf("copying notice = %q, %+v", copied, result)
	}

	// Expanding reasoning makes its body selectable; collapsing clears that selection.
	state.Click(hitAIRows.At(0))
	canvas, _ = paintAt(state, panelWide)
	reasonID := hitAIAnswerText.At(0)
	dragSelectWholeText(t, state, canvas, reasonID)
	if got, ok := panel.aiTextSelectionText(); !ok || got != reason {
		t.Fatalf("reasoning selection = %q, %v; want %q", got, ok, reason)
	}
	state.Click(hitAIRows.At(0))
	paintAt(state, panelWide)
	if panel.hasAITextSelection() {
		t.Fatal("collapsing reasoning kept its text selection")
	}
}

func TestAIPagingContinuesWhenFocusedAnswerScrollsOutOfView(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	for range 3 {
		state.ai.items = append(state.ai.items,
			aiItem{kind: aiUser, text: "question"},
			aiItem{kind: aiAssistant, text: strings.Repeat("answer line\n", 50)},
		)
	}
	last := len(state.ai.items) - 1
	state.ai.items[last].text = "```sh\necho first\n```\n" + strings.Repeat("answer line\n", 28) +
		"```sh\necho last\n```\n[docs](https://example.invalid)"
	state.ai.panel.scrollToEnd = true
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.options.OpenURL = func(string) error { return nil }
	view := openWorkbenchHeadless(t, state)
	for _, target := range []gfx.ID{hitAIAnswerText.At(last), hitAICopies.At(0), hitAILinks.At(0)} {
		clickSnapshotHit(t, view, target)
		if got := view.Snapshot().Focused; got != target {
			t.Fatalf("click focused %v, want %v", got, target)
		}
		for i, key := range []gfx.Key{gfx.KeyPageUp, gfx.KeyPageUp, gfx.KeyPageUp, gfx.KeyPageDown, gfx.KeyPageDown, gfx.KeyPageDown} {
			before := aiListScroll(t, state).Offset
			if err := view.Driver().Key(key, 0); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			after := aiListScroll(t, state).Offset
			if key == gfx.KeyPageUp && after >= before || key == gfx.KeyPageDown && after <= before {
				t.Fatalf("page %d from %v moved from %v to %v with focus %v", i+1, target, before, after, view.Snapshot().Focused)
			}
			if slot, ok := view.Snapshot().Focused.In(hitAICopies); ok && state.ai.panel.copyTargets[slot] != copied {
				t.Fatal("paging moved focus to another code block's copy button")
			}
		}
	}
}

func TestAIPagingContinuesWhenRunStatusScrollsOutOfView(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	for range 4 {
		state.ai.items = append(state.ai.items,
			aiItem{kind: aiUser, text: "question"},
			aiItem{kind: aiAssistant, text: strings.Repeat("answer line\n", 50)},
		)
	}
	state.ai.lastRun = &aiRunStats{phase: aiRunCompleted}
	state.ai.panel.scrollToEnd = true
	view := openWorkbenchHeadless(t, state)
	clickSnapshotHit(t, view, hitAIRunStatus)
	if view.Snapshot().Focused != hitAIRunStatus {
		t.Fatal("click did not focus the run status")
	}
	for range 5 {
		before := aiListScroll(t, state).Offset
		if err := view.Driver().Key(gfx.KeyPageUp, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if after := aiListScroll(t, state).Offset; after >= before {
			t.Fatalf("paging from the run status stalled at %v with focus %v", after, view.Snapshot().Focused)
		}
	}
}

func TestAIPagingDoesNotFocusAnotherAnswersLink(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	for i := range 15 {
		answer := strings.Repeat("answer line\n", 20) + fmt.Sprintf("[docs%d](https://example.invalid/%d)", i, i)
		state.ai.items = append(state.ai.items, aiItem{kind: aiUser, text: "question"}, aiItem{kind: aiAssistant, text: answer})
	}
	state.ai.panel.scrollToEnd = true
	var opened string
	state.options.OpenURL = func(url string) error { opened = url; return nil }
	view := openWorkbenchHeadless(t, state)
	clickRectCenter(t, view, findPaintedText(t, view, "docs14"))
	if opened != "https://example.invalid/14" {
		t.Fatalf("click opened %q, want the last link", opened)
	}
	opened = ""
	for _, key := range []gfx.Key{gfx.KeyPageUp, gfx.KeyEnter} {
		if err := view.Driver().Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if opened != "" {
		t.Fatalf("Enter after paging opened %q", opened)
	}
}

func TestSelectAllShortcutSelectsEntireConversationAndRespectsRebinding(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiAssistant, text: "first message"},
		{kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_exec", Arguments: `{"command":"pwd"}`}, status: aiToolDone, result: "/tmp"},
		{kind: aiNotice, text: "warning line"},
	}
	paintAt(state, panelWide)
	state.Click(hitAIRows.At(1))
	paintAt(state, panelWide)

	want := "first message\n\npwd\n\n/tmp\n\nwarning line"
	def := state.shortcuts.chords.Chord(shortcutSelectAll)
	allChord := gfx.KeyEvent{Text: string(def.Char), Modifiers: def.Modifiers, Key: def.Key, Target: hitAIAnswerText.At(0)}
	if result := state.Shortcut(allChord); !result.Handled {
		t.Fatalf("SelectAll shortcut on conversation = %+v", result)
	}
	if got, ok := state.aiTextSelectionText(); !ok || got != want {
		t.Fatalf("SelectAll shortcut selected %q, %v; want %q", got, ok, want)
	}

	// Rebinding shortcutSelectAll updates the conversation shortcut and releases the old chord.
	state.ai.panel.clearAITextSelection()
	state.shortcuts.bind(shortcutSelectAll, keymap.Chord{Key: gfx.KeyF9})
	if result := state.Shortcut(allChord); result.Handled || state.ai.panel.hasAITextSelection() {
		t.Fatalf("old SelectAll chord still handled=%v selected=%v", result.Handled, state.ai.panel.hasAITextSelection())
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyF9, Target: hitAIToolOutputText.At(1)}); !result.Handled {
		t.Fatalf("rebound shortcutSelectAll = %+v", result)
	}
	if got, ok := state.ai.panel.aiTextSelectionText(); !ok || got != want {
		t.Fatalf("rebound SelectAll selected %q, %v; want %q", got, ok, want)
	}

	// SelectAll on the composer is left for the native editor, not intercepted as conversation Select All.
	state.shortcuts.bind(shortcutSelectAll, def)
	state.ai.panel.clearAITextSelection()
	if result := state.Shortcut(gfx.KeyEvent{Text: string(def.Char), Modifiers: def.Modifiers, Key: def.Key, Target: hitAIInput}); result.Handled || state.ai.panel.hasAITextSelection() {
		t.Fatalf("SelectAll on composer was intercepted: %+v selected=%v", result, state.ai.panel.hasAITextSelection())
	}
}

func TestSelectAllLeavesLiveTerminalCtrlAAndComposerAlone(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "assistant reply"}}

	config := state.WindowConfig(app.Config{
		Title: "SelectAll routing", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, TextInput: func(context app.TextInputContext) *app.TextInput {
			if input := state.AIPanelInput(context); input != nil {
				return input
			}
			return state.TerminalInput(context)
		},
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
	})
	view, err := headless.Open(config, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
		t.Fatal(err)
	}

	// Ctrl+A reaches the running shell instead of selecting assistant text or being swallowed.
	shell.input = nil
	if err := view.Keys("ctrl+a"); err != nil {
		t.Fatal(err)
	}
	if got := string(shell.input); got != "\x01" {
		t.Fatalf("Ctrl+A in shell = %q, want %q", got, "\x01")
	}

	// With Kitty release reporting enabled, both press and release of Ctrl+A still reach the shell.
	shell.say("\x1b[=3u")
	state.Wake()
	if err := view.Click(700, 400); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	driver := view.Driver()
	shell.input = nil
	if err := driver.KeyDown(gfx.KeyControlLeft, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyDown(gfx.KeyUnknown, "a"); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyUp(gfx.KeyUnknown, "a"); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyUp(gfx.KeyControlLeft, ""); err != nil {
		t.Fatal(err)
	}
	if got := string(shell.input); got != "\x1b[97;5:1u\x1b[97;5:3u" {
		t.Fatalf("Ctrl+A with kitty releases = %q, want %q", got, "\x1b[97;5:1u\x1b[97;5:3u")
	}

	// Focusing the AI composer and pressing Primary+A selects the composer text.
	inputHit := findHitInSnapshot(t, view.Snapshot().Hits, hitAIInput)
	if err := view.Click(inputHit.Bounds.X+inputHit.Bounds.Width/2, inputHit.Bounds.Y+inputHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("draft"); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Driver().ShortcutChord(keymap.Primary, 'a'); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("replaced"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := state.ai.input.String(); got != "replaced" {
		t.Fatalf("Primary+A in composer left %q, want %q", got, "replaced")
	}
	if state.ai.panel.hasAITextSelection() {
		t.Fatal("Primary+A in composer selected conversation text")
	}
}
