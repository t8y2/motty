package workbench

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vivaui/viva/ui"
)

// A thought is open while the model writes it, so it can be read as it
// streams, and folds once the model moves on to its answer.
func TestAIThinkingRowOpensWhileStreaming(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{
		{kind: aiUser, text: "how do I find the odd ball?"},
		{kind: aiReasoning, text: "Split the twelve balls into three groups."},
	}
	paintAt(state, panelWide)
	if !state.ai.panel.rows[1].expanded {
		t.Fatal("the thought being written is folded")
	}

	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "Weigh four against four."})
	paintAt(state, panelWide)
	if state.ai.panel.rows[1].expanded {
		t.Fatal("the thought stays open after the answer started")
	}

	state.ai.run = nil
	paintAt(state, panelWide)
	if state.ai.panel.rows[1].expanded {
		t.Fatal("a finished thought opened again")
	}
}

// Once the user opens or closes a thought, it stays as they left it.
func TestAIThinkingRowKeepsTheUsersChoice(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{
		{kind: aiUser, text: "how do I find the odd ball?"},
		{kind: aiReasoning, text: "Split the twelve balls into three groups."},
	}
	paintAt(state, panelWide)
	state.aiPanelClick(hitAIRows.At(1))
	paintAt(state, panelWide)
	if state.ai.panel.rows[1].expanded {
		t.Fatal("the thought the user closed opened again while streaming")
	}

	state.aiPanelClick(hitAIRows.At(1))
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "Weigh four against four."})
	paintAt(state, panelWide)
	if !state.ai.panel.rows[1].expanded {
		t.Fatal("the thought the user opened folded when the answer started")
	}
}

func TestAIThinkingRowDoesNotKeepThePreviousConversationsChoice(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{
		{kind: aiUser, text: "old question"},
		{kind: aiReasoning, text: "old thought"},
	}
	paintAt(state, panelWide)
	state.aiPanelClick(hitAIRows.At(1))
	paintAt(state, panelWide)
	if view := state.ai.panel.rows[1]; view.expanded || !view.touched {
		t.Fatalf("the old thought was not manually folded: %+v", view)
	}

	state.ai.run = nil
	state.ai.panel.history = true
	state.aiResetConversation()
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{{kind: aiUser, text: "new question"}, {kind: aiReasoning, text: "new thought"}}
	paintAt(state, panelWide)
	if view := state.ai.panel.rows[1]; !view.expanded || view.touched {
		t.Fatalf("the new thought inherited the old choice: %+v", view)
	}
}

// A thought streamed a few bytes at a time wraps into the same rows as the
// whole thought laid out at once.
func TestAIThoughtAppendLayoutMatchesWholeLayout(t *testing.T) {
	state, _ := panelState(t, nil)
	canvas, _ := paintAt(state, panelWide)
	text := strings.Repeat("Weigh balls one to four against five to eight. 如果平衡，次品在九到十二之中。\n\n", 12) + "done"
	const width, maxLines = 180, aiMaxLines
	var streamed aiPlainTextView
	for end := 0; end <= len(text); end += 7 {
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		streamed.layoutBodyAppend(canvas, text[:end], aiSizes.small, aiSizes.smallLine, width, maxLines)
	}
	streamed.layoutBodyAppend(canvas, text, aiSizes.small, aiSizes.smallLine, width, maxLines)
	var whole aiPlainTextView
	whole.layoutBody(canvas, text, aiSizes.small, aiSizes.smallLine, width, maxLines)
	if !slices.Equal(streamed.lines, whole.lines) {
		t.Fatalf("streamed rows differ:\n%+v\nwant\n%+v", streamed.lines, whole.lines)
	}
	// A cap on rows holds for streamed text too.
	var capped, cappedWhole aiPlainTextView
	for end := 0; end <= len(text); end += 13 {
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		capped.layoutBodyAppend(canvas, text[:end], aiSizes.small, aiSizes.smallLine, width, 5)
	}
	capped.layoutBodyAppend(canvas, text, aiSizes.small, aiSizes.smallLine, width, 5)
	cappedWhole.layoutBody(canvas, text, aiSizes.small, aiSizes.smallLine, width, 5)
	if !slices.Equal(capped.lines, cappedWhole.lines) {
		t.Fatalf("capped streamed rows differ:\n%+v\nwant\n%+v", capped.lines, cappedWhole.lines)
	}
}

// A thought the user scrolled away from keeps the height the list measured, so
// the messages do not jump when it comes back into view.
func TestAIThoughtOutOfSightKeepsItsState(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	for range 40 {
		state.ai.items = append(state.ai.items, aiItem{kind: aiUser, text: "an earlier question"})
	}
	thought := len(state.ai.items)
	state.ai.items = append(state.ai.items, aiItem{kind: aiReasoning, text: "Split the twelve balls into three groups."})
	paintAt(state, panelWide)
	paintAt(state, panelWide)
	if !state.ai.panel.rows[thought].expanded {
		t.Fatal("the thought being written is folded")
	}
	state.ai.panel.scrollToEnd = false
	state.ai.panel.messageList.ScrollTo(0, ui.ListStart)
	paintAt(state, panelWide)
	paintAt(state, panelWide)
	if first, last := state.ai.panel.messageList.Visible(); thought >= first && thought <= last {
		t.Fatalf("the thought is still in sight: rows %d..%d", first, last)
	}
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "Weigh four against four."})
	paintAt(state, panelWide)
	if !state.ai.panel.rows[thought].expanded {
		t.Fatal("a thought out of sight folded under the reader")
	}
}

// A thought that settles while the messages are not shown, as when the panel
// shows its history, folds like any other once they are back.
func TestAIThoughtFoldsAfterTheListWasHidden(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{
		{kind: aiUser, text: "how do I find the odd ball?"},
		{kind: aiReasoning, text: "Split the twelve balls into three groups."},
	}
	paintAt(state, panelWide)
	state.ai.panel.messageList = ui.ListState{}
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "Weigh four against four."})
	paintAt(state, panelWide)
	if view := state.ai.panel.rows[1]; view.expanded || view.touched {
		t.Fatalf("the thought stays open after the list came back: expanded %v, touched %v", view.expanded, view.touched)
	}
}

// A thought the user is selecting text in stays open when the answer starts.
func TestAIThoughtKeepsOpenUnderASelection(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.run = &aiRun{cancel: func() {}}
	state.ai.items = []aiItem{
		{kind: aiUser, text: "how do I find the odd ball?"},
		{kind: aiReasoning, text: "Split the twelve balls into three groups."},
	}
	paintAt(state, panelWide)
	surface := aiTextSurface(1, aiTextPrimary)
	state.ai.panel.textSelect.Anchor = ui.TextPoint{Surface: surface, Offset: 0}
	state.ai.panel.textSelect.Focus = ui.TextPoint{Surface: surface, Offset: 5}
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "Weigh four against four."})
	paintAt(state, panelWide)
	if !state.ai.panel.rows[1].expanded {
		t.Fatal("the thought folded under the user's selection")
	}
	if state.ai.panel.textSelect.Empty() {
		t.Fatal("the selection in the thought was cleared")
	}
}
