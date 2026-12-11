package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

func TestHeadlessApprovalActionsStayVisibleWithLongDetails(t *testing.T) {
	for _, history := range []bool{false, true} {
		for _, width := range []int{800, MinimumWindowWidth, 1400} {
			for _, extras := range []bool{false, true} {
				t.Run(fmt.Sprintf("history=%v/width=%d/extras=%v", history, width, extras), func(t *testing.T) {
					testHeadlessApprovalActions(t, history, width, extras, false)
				})
			}
		}
	}
}

func TestHeadlessApprovalAfterComposerDrag(t *testing.T) {
	for _, width := range []int{800, MinimumWindowWidth, 1400} {
		for _, extras := range []bool{false, true} {
			t.Run(fmt.Sprintf("width=%d/extras=%v", width, extras), func(t *testing.T) {
				testHeadlessApprovalActions(t, true, width, extras, true)
			})
		}
	}
}

func TestHeadlessApprovalWithCommandsBar(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		for _, shown := range []bool{false, true} {
			for _, width := range []int{800, MinimumWindowWidth, 1400} {
				for _, drag := range []bool{false, true} {
					t.Run(fmt.Sprintf("terminal=%v/bar=%v/width=%d/drag=%v", terminal, shown, width, drag), func(t *testing.T) {
						testHeadlessApprovalActions(t, true, width, true, drag, func(state *State) {
							state.commands.shown = shown
							state.commands.placement = commandsPlacementSide
							state.ai.needLogin = "test-provider"
							state.moveToolbarDockTool(hitTheme, toolbarDockBottom, gfx.ID{}, true)
							if terminal {
								if _, _, err := state.deck.Create("approval test"); err != nil {
									t.Fatal(err)
								}
								state.activeSection = sectionTerminal
							} else {
								state.activeSection = sectionSettings
							}
						})
					})
				}
			}
		}
	}
}

func testHeadlessApprovalActions(t *testing.T, history bool, width int, extras, dragComposer bool, configure ...func(*State)) {
	t.Helper()
	state := agentPanel(t)
	state.ai.panelWidth = aiPanelMin
	for _, setup := range configure {
		setup(state)
	}
	if history {
		db, err := state.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		conversation, err := db.CreateConversation("Long saved chat", "x")
		if err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 20; index++ {
			if _, err := db.AppendMessage(conversation.ID, store.StoredMessage{
				Role: "user", Text: strings.Repeat("a long historical message that wraps ", 40),
			}); err != nil {
				t.Fatal(err)
			}
		}
		state.aiOpenConversation(conversation.ID)
		state.ai.items = append(state.ai.items, aiItem{kind: aiUser, text: "continue this conversation"})
	}
	if extras {
		state.ai.notice = strings.Repeat("Unable to save attachment. ", 12)
		state.ai.panel.mentions = []mentionName{{name: "production", detail: "SSH target"}}
		for index := 0; index < 3; index++ {
			attachment := aiAttachment{}
			attachment.file.Name = fmt.Sprintf("long-attachment-name-%d.txt", index)
			state.ai.attachments = append(state.ai.attachments, attachment)
		}
	}
	regular := approvalFixture(state, risk.Medium, false)
	critical := approvalFixture(state, risk.Critical, true)
	targets := strings.Repeat("web-production.example.com; ", 24) + "last-host"
	regular.request.SessionLabel = targets
	critical.request.SessionLabel = targets

	height := MinimumWindowHeight
	if dragComposer {
		height += 200
	}
	queued := state.ai.approvals
	if dragComposer {
		state.ai.approvals = nil
	}
	var desiredHeight, expandedHeight float32
	var nativeInput app.TextInput
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: width, Height: height, Tree: Tree(),
		Paint: state.Paint, OnResize: state.Resize, OnPointer: state.Pointer,
		OnKey: state.Key, OnScroll: state.Scroll,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if input := state.AIPanelInput(context); input != nil {
				return input
			}
			editor := state.EditorFor(context.ID)
			if editor == nil {
				return nil
			}
			nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
			return &nativeInput
		},
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	visible := func(id gfx.ID) gfx.Hit {
		t.Helper()
		panel := state.ai.panel.rect
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				box := hit.Bounds
				if box.Width <= 0 || box.Height <= 0 || box.X < panel.X ||
					box.X+box.Width > panel.X+panel.Width || box.Y < panel.Y || box.Y+box.Height > panel.Y+panel.Height {
					t.Fatalf("%q is outside the assistant panel: bounds=%+v panel=%+v", hit.Label, box, panel)
				}
				if box.Y < windowBarHeight {
					t.Fatalf("%q overlaps the native title bar: %+v", hit.Label, box)
				}
				if id == hitAIApprove || id == hitAIDecline || id == hitAIConfirm {
					if box.Y+box.Height > state.ai.panel.composer.Y {
						t.Fatalf("%q overlaps the composer: bounds=%+v composer=%+v", hit.Label, box, state.ai.panel.composer)
					}
				}
				return hit
			}
		}
		t.Fatalf("hit %v is not painted", id)
		return gfx.Hit{}
	}
	click := func(hit gfx.Hit) {
		t.Helper()
		box := hit.Bounds
		if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if dragComposer {
		grip := visible(hitAIComposerGrip).Bounds
		x, y := grip.X+grip.Width/2, grip.Y+grip.Height/2
		before := state.ai.panel.boxHeight
		if err := view.Press(x, y); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(x, y-400); err != nil {
			t.Fatal(err)
		}
		if err := view.Release(x, y-400); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		desiredHeight, expandedHeight = state.ai.composerHeight, state.ai.panel.boxHeight
		if expandedHeight <= before || desiredHeight <= before {
			t.Fatalf("pointer drag did not expand composer: before=%v actual=%v desired=%v", before, expandedHeight, desiredHeight)
		}
		state.ai.approvals = queued
		if err := view.Resize(width, MinimumWindowHeight); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if width == 800 && state.ai.panel.mode != aiPanelDrawer {
		t.Fatalf("narrow window did not exercise Drawer: mode=%v", state.ai.panel.mode)
	}
	if len(configure) > 0 && width == 1400 {
		want := aiPanelSection
		if state.terminalPage() {
			want = aiPanelDocked
		}
		if state.ai.panel.mode != want {
			t.Fatalf("panel mode=%v want=%v", state.ai.panel.mode, want)
		}
		if !state.terminalPage() && state.commandsSidebarBounds(gfx.Size{Width: float32(width), Height: 900}).Width != 0 {
			t.Fatal("section reserved a terminal-only commands sidebar")
		}
	}
	visible(hitAIClose)
	visible(hitAIHistory)
	visible(hitAINew)
	visible(hitAIInput)
	visible(hitAIDecline)
	approve := visible(hitAIApprove)
	if approve.Disabled {
		t.Fatal("manual approval in the low-risk scope is disabled")
	}

	details := state.ai.panel.approvalLay.bounds
	if err := view.Scroll(gfx.ScrollEvent{X: details.X + 8, Y: details.Y + 8, DeltaY: 10000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	scroll := state.ai.panel.approvalLay.scroll
	if scroll.Max() <= 0 || !scroll.AtEnd() || !view.HasText("last-host") {
		t.Fatalf("scrolling the approval details did not reveal the last target: offset=%v max=%v", scroll.Offset, scroll.Max())
	}
	if after := visible(hitAIApprove); after.Bounds != approve.Bounds {
		t.Fatalf("scrolling moved the Approve button: %+v -> %+v", approve.Bounds, after.Bounds)
	}
	click(approve)
	select {
	case answer := <-regular.reply:
		if !answer.approved {
			t.Fatalf("regular request was declined: %+v", answer)
		}
	default:
		t.Fatal("clicking Approve did not answer the regular request")
	}
	if state.ai.panel.approvalLay.scroll.Offset != 0 {
		t.Fatal("the next approval inherited the previous scroll position")
	}
	if dragComposer {
		// Shrink both dimensions with the critical confirmation still pending.
		if err := view.Resize(800, MinimumWindowHeight); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		visible(hitAIInput)
		visible(hitAISend)
		confirm, decline := visible(hitAIConfirm).Bounds, visible(hitAIDecline).Bounds
		details := state.ai.panel.approvalLay.bounds
		if details.Height < aiApprovalMinDetails-1 || details.Y+details.Height > confirm.Y-20 || confirm.Y+confirm.Height > decline.Y {
			t.Fatalf("approval regions overlap: details=%+v confirm=%+v decline=%+v", details, confirm, decline)
		}
		click(visible(hitAIInput))
		if err := view.Type("draft preserved through approval"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if state.ai.input.String() != "draft preserved through approval" {
			t.Fatal("composer is not editable during approval")
		}
	}
	if !visible(hitAIApprove).Disabled {
		t.Fatal("critical approval is enabled without the confirmation word")
	}
	// The target row, at least one editable line and the action row must not overlap.
	minimumComposer := aiComposerMinimum(state.ai.panel.pageScratch.composerBarHeight, state.Theme().Metrics.FontSizeM)
	if state.ai.panel.boxHeight < minimumComposer {
		t.Fatalf("critical approval squeezed composer: height=%v minimum=%v", state.ai.panel.boxHeight, minimumComposer)
	}
	if state.terminalPage() && state.commands.shown && state.ai.panel.rect.X+state.ai.panel.rect.Width > state.commands.bar.X+1 {
		t.Fatalf("assistant overlaps command sidebar: panel=%+v sidebar=%+v", state.ai.panel.rect, state.commands.bar)
	}
	if dir := os.Getenv("MOTTY_AI_APPROVAL_SCREENSHOTS"); dir != "" {
		if err := view.Screenshot(filepath.Join(dir, fmt.Sprintf("approval-section-%d-bar-%v-history-%v-width-%d-extras-%v-drag-%v.png", state.activeSection, state.commands.shown, history, width, extras, dragComposer))); err != nil {
			t.Logf("screenshot unavailable: %v", err)
		}
	}
	click(visible(hitAIConfirm))
	if err := view.Type(critical.request.Confirm); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	click(visible(hitAIApprove))
	select {
	case answer := <-critical.reply:
		if !answer.approved || answer.text != critical.request.Confirm {
			t.Fatalf("critical approval returned %+v", answer)
		}
	default:
		t.Fatal("clicking Approve with the confirmation word did not answer the critical request")
	}
	declined := approvalFixture(state, risk.Medium, false)
	declined.request.SessionLabel = targets
	if err := view.Resize(width, MinimumWindowHeight); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	click(visible(hitAIDecline))
	select {
	case answer := <-declined.reply:
		if answer.approved {
			t.Fatal("clicking Decline approved the request")
		}
	default:
		t.Fatal("clicking Decline did not answer the request")
	}
	if dragComposer {
		if err := view.Resize(width, height); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if state.ai.composerHeight != desiredHeight || state.ai.panel.boxHeight != expandedHeight {
			t.Fatalf("approval lost preferred height: desired=%v/%v actual=%v/%v", state.ai.composerHeight, desiredHeight, state.ai.panel.boxHeight, expandedHeight)
		}
		visible(hitAIInput)
		visible(hitAISend)
	}
	if state.ai.panel.mode == aiPanelDrawer {
		if err := view.Keys("Escape"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if state.ai.open {
			t.Fatal("Escape did not dismiss the drawer")
		}
		state.ai.open = true
		if err := view.Resize(width, MinimumWindowHeight); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		for _, hit := range view.Snapshot().Hits {
			if hit.Label == "Dismiss drawer" {
				if hit.Bounds.Y < windowBarHeight {
					t.Fatal("drawer backdrop intercepts the title bar")
				}
				if err := view.Click(hit.Bounds.X+2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if state.ai.open {
			t.Fatal("backdrop click did not dismiss the drawer")
		}
	}
}

// TestHeadlessConversationFollowsNewRowsAndLeavesAScrolledReaderAlone drives
// the page List through the runtime: a conversation follows rows that arrive
// while the reader is at its end, a wheel up releases that follow, and rows that
// arrive after it do not move the reader.
func TestHeadlessConversationFollowsNewRowsAndLeavesAScrolledReaderAlone(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	for index := 0; index < 30; index++ {
		state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "answer number " + strings.Repeat("word ", 6)})
	}
	state.ai.open = true
	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	scroll := aiListScroll(t, state)
	if !aiListFollows(state) || scroll.Offset != scroll.Max() || scroll.Max() <= 0 {
		t.Fatalf("the opened conversation is not at its end: following=%v offset=%v max=%v", aiListFollows(state), scroll.Offset, scroll.Max())
	}

	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "the newest message"})
	if err := view.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("the newest message") || !aiListFollows(state) {
		t.Fatalf("a following conversation did not show the new row: following=%v", aiListFollows(state))
	}

	list := state.ai.panel.list
	at := gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2}
	if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: -120, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	left := aiListScroll(t, state).Offset
	if left >= aiListScroll(t, state).Max() || aiListFollows(state) {
		t.Fatalf("wheeling up did not leave the end: offset=%v max=%v following=%v", left, aiListScroll(t, state).Max(), aiListFollows(state))
	}

	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "a later message"})
	if err := view.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := aiListScroll(t, state).Offset; got != left {
		t.Fatalf("new text moved a reader who scrolled up: %v -> %v", left, got)
	}
	if view.HasText("a later message") {
		t.Fatal("a reader who scrolled up was jumped to the new row")
	}

	if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: 10000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !aiListFollows(state) {
		t.Fatal("wheeling back to the end did not take the live edge again")
	}
	state.ai.items = append(state.ai.items, aiItem{kind: aiAssistant, text: "another newest message"})
	if err := view.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !aiListFollows(state) || !view.HasText("another newest message") {
		t.Fatal("the conversation stopped following after it was scrolled back to its end")
	}
}

// TestHeadlessHistoryRowsOpenRenameAndDelete drives the saved-conversation
// List's in-row actions through the runtime: a click on a row opens it, one on
// its pencil opens the rename dialog, and one on its bin deletes it.
func TestHeadlessHistoryRowsOpenRenameAndDelete(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	first, _ := db.CreateConversation("First chat", "x")
	_, _ = db.AppendMessage(first.ID, store.StoredMessage{Role: "user", Text: "hello there"})
	_, _ = db.AppendMessage(first.ID, store.StoredMessage{Role: "assistant", Text: "hi, how can I help"})
	_, _ = db.CreateConversation("Second chat", "x")
	state.ai.open = true
	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	find := func(id gfx.ID) gfx.Hit {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				return hit
			}
		}
		t.Fatalf("hit %v is not painted", id)
		return gfx.Hit{}
	}
	click := func(id gfx.ID) {
		t.Helper()
		hit := find(id)
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}

	click(hitAIHistory)
	if !state.ai.panel.history || !view.HasText("First chat") || !view.HasText("Second chat") {
		t.Fatal("the history List did not show the saved conversations")
	}
	// Newest first: index 1 is "First chat".
	click(hitAIHistoryOpen.At(1))
	if state.ai.panel.history || !view.HasText("hello there") || !view.HasText("hi, how can I help") {
		t.Fatal("clicking a history row did not open its conversation")
	}

	click(hitAIHistory)
	click(hitAIHistoryRename.At(1))
	if state.modal != modalAIRename || state.ai.rename.id != first.ID {
		t.Fatalf("the rename button opened modal %v for conversation %v", state.modal, state.ai.rename.id)
	}
	// Cancel is pressed, not assigned: the press is what lets go of the pointer
	// the dialog took, so the next press reaches the list under it.
	click(hitAIRenameCancel)

	click(hitAIHistoryDelete.At(1))
	list, err := db.Conversations("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "Second chat" {
		t.Fatalf("after deleting the first chat the store holds %+v", list)
	}
}

// TestHeadlessWrappedRowHeightFollowsTheWidth drives the List's measurement of
// a long wrapped user message through the runtime: narrowing the panel wraps it
// into more lines, and the List's row height follows the declaration.
func TestHeadlessWrappedRowHeightFollowsTheWidth(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.items = []aiItem{{kind: aiUser, text: strings.Repeat("a long sentence that wraps in the assistant panel ", 6)}}
	state.ai.open = true
	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	wide := state.ai.panel.messageList.RowHeightAt(0)
	if wide <= aiSizes.bodyLine {
		t.Fatalf("the wrapped message measured %.1f, no taller than one line", wide)
	}
	state.ai.panelWidth = aiPanelMin
	if err := view.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	narrow := state.ai.panel.messageList.RowHeightAt(0)
	if narrow <= wide {
		t.Fatalf("narrowing the panel did not wrap the message further: %.1f -> %.1f", wide, narrow)
	}
}

// TestHeadlessQuestionsSitAtTheEndOfTheirRows checks a conversation reads as
// a chat: each question's bubble ends at the end of its row and takes no more
// of it than a bubble's share, while the answer keeps the row from its start.
// The widths cover the section card, and the drawer a narrow window opens.
func TestHeadlessQuestionsSitAtTheEndOfTheirRows(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.items = []aiItem{
		{kind: aiUser, text: "why?"},
		{kind: aiAssistant, text: "Because " + strings.Repeat("it wraps ", 30)},
		{kind: aiUser, text: strings.Repeat("a long question ", 30), attachments: []aiAttachmentRef{{Name: "notes.md"}}},
		{kind: aiAssistant, text: "A second answer."},
	}
	state.ai.open = true
	view := openAIPanelView(t, state)
	defer view.Close()
	for _, size := range [][2]int{{1400, 900}, {800, 700}} {
		if err := view.Resize(size[0], size[1]); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		panel := &state.ai.panel
		// The List is the message region; its outer wrapper may also
		// contain the independent navigation rail in a narrow window.
		content := panel.body.messageContent.Rect()
		start, end := content.X+aiPad, content.X+content.Width-aiPad
		for index := range state.ai.items {
			view := &panel.rows[index]
			if !view.textSlotSet[aiTextPrimary] {
				// Only the rows the window shows were laid out.
				continue
			}
			text := view.textSlots[aiTextPrimary].Rect()
			inside := func(what string) {
				t.Helper()
				if text.X < start-1 || text.X+text.Width > end+1 {
					t.Fatalf("width %d: %s lies outside the row: text=%v row=%.1f..%.1f", size[0], what, text, start, end)
				}
			}
			switch state.ai.items[index].kind {
			case aiUser:
				inside("the question")
				if bubble := text.X + text.Width + aiUserPadX; abs32(bubble-end) > 1 {
					t.Fatalf("width %d: question %d's bubble ends at %.2f, the row at %.2f", size[0], index, bubble, end)
				}
				if bubble := text.Width + 2*aiUserPadX; bubble > (end-start)*aiUserWidth+1 {
					t.Fatalf("width %d: question %d's bubble is %.2f wide, more than a bubble's share of %.2f", size[0], index, bubble, end-start)
				}
			case aiAssistant:
				inside("the answer")
				if abs32(text.X-start) > 1 {
					t.Fatalf("width %d: answer %d starts at %.2f, the row at %.2f", size[0], index, text.X, start)
				}
			}
		}
	}
}

// TestHeadlessConversationScrollsUpSmoothlyAfterWidthResize verifies that
// resizing the assistant panel width during or after a multi-turn agent run
// does not reset the conversation's scroll state when scrolling upward causes
// Viva's List to re-measure off-screen rows and retry the page paint.
func TestHeadlessConversationScrollsUpSmoothlyAfterWidthResize(t *testing.T) {
	cases := []struct {
		name      string
		startW    float32
		endW      float32
		streaming bool
	}{
		{name: "widen", startW: 360, endW: 700, streaming: false},
		{name: "narrow", startW: 700, endW: 360, streaming: false},
		{name: "widen_streaming", startW: 360, endW: 700, streaming: true},
		{name: "widen_narrow_start_streaming", startW: 320, endW: 650, streaming: true},
		{name: "narrow_streaming", startW: 700, endW: 360, streaming: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := agentPanel(t)
			state.ai.panelWidth = tc.startW
			state.ai.open = true
			view := openAIPanelView(t, state)
			defer view.Close()
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}

			// Build up a multi-turn agent conversation so every row is measured at startW.
			for i := 0; i < 18; i++ {
				switch i % 3 {
				case 0:
					state.ai.items = append(state.ai.items, aiItem{
						kind: aiUser,
						text: fmt.Sprintf("Question %d: %s", i, strings.Repeat("please inspect the remote server logs and check disk usage ", 4)),
					})
				case 1:
					state.ai.items = append(state.ai.items, aiItem{
						kind: aiReasoning,
						text: fmt.Sprintf("Thinking %d: %s", i, strings.Repeat("analyzing command output and planning next step ", 10)),
					})
				default:
					state.ai.items = append(state.ai.items, aiItem{
						kind: aiAssistant,
						text: fmt.Sprintf("## Step %d\n\n%s\n\n```sh\ndf -h && ls -la /var/log\n```\n\n%s",
							i,
							strings.Repeat("Here is a detailed explanation of the current system state and findings. ", 6),
							strings.Repeat("Additional notes about configuration and next actions to take. ", 5)),
					})
				}
				if err := view.Resize(1400, 900); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
			}

			if tc.streaming {
				state.ai.run = &aiRun{cancel: func() {}}
			}

			state.ai.panelWidth = tc.endW
			if err := view.Resize(1400, 900); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}

			list := state.ai.panel.list
			at := gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2}
			prevDistFromEnd := float32(0)
			reachedTop := false

			for step := 1; step <= 80; step++ {
				if tc.streaming && step%2 == 0 {
					lastIdx := len(state.ai.items) - 1
					state.ai.items[lastIdx].text += " more streamed output tokens"
				}
				if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: -72, Precise: true}); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				scroll := aiListScroll(t, state)
				if scroll.Content <= 0 || scroll.Max() <= 0 {
					t.Fatalf("step %d: scroll state was lost on retry: offset=%.1f max=%.1f content=%.1f",
						step, scroll.Offset, scroll.Max(), scroll.Content)
				}
				if aiListFollows(state) {
					t.Fatalf("step %d: scrolling up snapped back to following the end: offset=%.1f max=%.1f",
						step, scroll.Offset, scroll.Max())
				}
				distFromEnd := scroll.Max() - scroll.Offset
				if !tc.streaming && distFromEnd < prevDistFromEnd-1 {
					t.Fatalf("step %d: distance from end moved backward while scrolling up: %.1f -> %.1f (offset=%.1f max=%.1f)",
						step, prevDistFromEnd, distFromEnd, scroll.Offset, scroll.Max())
				}
				prevDistFromEnd = distFromEnd
				first, _ := state.ai.panel.messageList.Visible()
				if scroll.Offset <= 0.5 && first == 0 {
					reachedTop = true
					break
				}
			}
			if !reachedTop {
				first, last := state.ai.panel.messageList.Visible()
				scroll := aiListScroll(t, state)
				t.Fatalf("failed to reach top of conversation after resizing width: offset=%.1f max=%.1f visible=[%d,%d]",
					scroll.Offset, scroll.Max(), first, last)
			}
		})
	}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func variableHeightSavedConversation(t *testing.T, state *State) int64 {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	conv, err := db.CreateConversation("Long chat", "x")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		if _, err := db.AppendMessage(conv.ID, store.StoredMessage{
			Role: "user",
			Text: fmt.Sprintf("Question %d: short user message", i),
		}); err != nil {
			t.Fatal(err)
		}
		reps := 5
		if i < 20 {
			reps = 40
		}
		if _, err := db.AppendMessage(conv.ID, store.StoredMessage{
			Role: "assistant",
			Text: fmt.Sprintf("Answer %d:\n\n%s", i, strings.Repeat("Detailed explanation line with markdown **bold** and `code`.\n\n", reps)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return conv.ID
}

// TestHeadlessVariableHeightConversationScrollsUpToTop verifies that scrolling
// upward through a long saved conversation with varying row heights survives
// Viva's list-anchor layout retry without sweeping the panel's ScrollState,
// both by continuous mouse wheel scrolling and by dragging the scrollbar thumb.
func TestHeadlessVariableHeightConversationScrollsUpToTop(t *testing.T) {
	t.Run("continuous_wheel_up", func(t *testing.T) {
		state, _ := panelState(t, nil)
		withModel(t, state)
		convID := variableHeightSavedConversation(t, state)
		state.ai.open = true
		state.aiOpenConversation(convID)

		view := openAIPanelView(t, state)
		defer view.Close()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}

		list := state.ai.panel.list
		at := gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2}
		scroll := aiListScroll(t, state)
		if scroll.Max() <= 0 || !aiListFollows(state) {
			t.Fatalf("opened conversation is not at its end: offset=%.1f max=%.1f following=%v", scroll.Offset, scroll.Max(), aiListFollows(state))
		}

		reachedTop := false
		for step := 1; step <= 400; step++ {
			if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: -240}); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			sc := aiListScroll(t, state)
			if sc.Max() <= 0 || sc.Viewport <= 0 || sc.Content <= sc.Viewport {
				t.Fatalf("step %d: scroll state was swept/zeroed: offset=%.1f max=%.1f content=%.1f viewport=%.1f",
					step, sc.Offset, sc.Max(), sc.Content, sc.Viewport)
			}
			if sc.Offset == 0 {
				first, _ := state.ai.panel.messageList.Visible()
				if first != 0 {
					t.Fatalf("step %d: offset reached 0 but first visible row is %d", step, first)
				}
				reachedTop = true
				break
			}
		}
		if !reachedTop {
			sc := aiListScroll(t, state)
			first, last := state.ai.panel.messageList.Visible()
			t.Fatalf("continuous wheel up did not reach top: offset=%.1f max=%.1f visible=%d..%d", sc.Offset, sc.Max(), first, last)
		}
		if !view.HasText("Question 0: short user message") {
			t.Fatal("scrolling to top did not reveal the first message")
		}
	})

	t.Run("scrollbar_thumb_drag_up", func(t *testing.T) {
		state, _ := panelState(t, nil)
		withModel(t, state)
		convID := variableHeightSavedConversation(t, state)
		state.ai.open = true
		state.aiOpenConversation(convID)

		view := openAIPanelView(t, state)
		defer view.Close()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}

		geom := state.ai.panel.scrollbar.geometry
		if geom.MaxOffset <= 0 || geom.Thumb.Height <= 0 {
			t.Fatalf("variable-height conversation has no scrollbar: %+v", geom)
		}
		x := geom.Track.X + geom.Track.Width/2
		yStart := geom.Thumb.Y + geom.Thumb.Height/2
		if err := view.Press(x, yStart); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if !aiListScroll(t, state).Dragging() {
			t.Fatal("pressing the scrollbar thumb did not start dragging")
		}

		for _, frac := range []float32{0.75, 0.5, 0.25, 0.0} {
			y := geom.Track.Y + geom.Track.Height*frac
			if err := view.Move(x, y); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			sc := aiListScroll(t, state)
			if sc.Max() <= 0 || sc.Viewport <= 0 {
				t.Fatalf("drag to %.0f%% swept scroll state: offset=%.1f max=%.1f viewport=%.1f", frac*100, sc.Offset, sc.Max(), sc.Viewport)
			}
			if !sc.Dragging() {
				t.Fatalf("drag to %.0f%% lost scrollbar capture", frac*100)
			}
		}

		if err := view.Release(x, geom.Track.Y); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		sc := aiListScroll(t, state)
		if sc.Offset > 1 || sc.Max() <= 0 {
			t.Fatalf("dragging scrollbar thumb to top left offset=%.1f max=%.1f", sc.Offset, sc.Max())
		}
		if !view.HasText("Question 0: short user message") {
			t.Fatal("dragging scrollbar to top did not reveal the first message")
		}
	})
}

// TestHeadlessResizeMidLongMessagePreservesIntraRowPosition verifies that
// widening or narrowing the AI panel while the reader is midway through a tall
// assistant message preserves the reader's intra-row scroll position instead of
// jumping back to the start of that message.
func TestHeadlessResizeMidLongMessagePreservesIntraRowPosition(t *testing.T) {
	cases := []struct {
		name      string
		fromWidth float32
		toWidth   float32
	}{
		{name: "widen", fromWidth: 360, toWidth: 680},
		{name: "narrow", fromWidth: 680, toWidth: 360},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, _ := panelState(t, nil)
			withModel(t, state)
			var longBody strings.Builder
			for p := 0; p < 60; p++ {
				fmt.Fprintf(&longBody, "Section %02d: detailed explanation paragraph that wraps across multiple lines in the assistant panel.\n\n", p)
			}
			state.ai.items = []aiItem{
				{kind: aiUser, text: "First short question"},
				{kind: aiAssistant, text: "First short answer."},
				{kind: aiUser, text: "Explain everything in detail"},
				{kind: aiAssistant, text: longBody.String()},
				{kind: aiUser, text: "Follow-up question"},
				{kind: aiAssistant, text: "Short follow-up answer."},
			}
			const longRow = 3
			state.ai.panelWidth = tc.fromWidth
			state.ai.open = true

			view := openAIPanelView(t, state)
			defer view.Close()
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}

			// Scroll to roughly the middle of the tall assistant message (row 3).
			list := state.ai.panel.list
			at := gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2}
			for step := 0; step < 80; step++ {
				rowTop := state.ai.panel.messageList.RowOffset(longRow)
				rowHeight := state.ai.panel.messageList.RowHeightAt(longRow)
				sc := aiListScroll(t, state)
				if rowHeight > list.Height*2 && sc.Offset >= rowTop+rowHeight*0.4 && sc.Offset <= rowTop+rowHeight*0.6 {
					break
				}
				if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: -120, Precise: true}); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
			}

			beforeTop := state.ai.panel.messageList.RowOffset(longRow)
			beforeHeight := state.ai.panel.messageList.RowHeightAt(longRow)
			beforeOffset := aiListScroll(t, state).Offset
			beforeFrac := (beforeOffset - beforeTop) / beforeHeight
			if beforeFrac < 0.35 || beforeFrac > 0.65 {
				t.Fatalf("failed to position reader midway through long row: offset=%.1f top=%.1f height=%.1f frac=%.3f",
					beforeOffset, beforeTop, beforeHeight, beforeFrac)
			}

			// Resize the AI panel width while reading the middle of the long row.
			state.ai.panelWidth = tc.toWidth
			if err := view.Resize(1400, 900); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}

			afterTop := state.ai.panel.messageList.RowOffset(longRow)
			afterHeight := state.ai.panel.messageList.RowHeightAt(longRow)
			afterScroll := aiListScroll(t, state)
			afterFrac := (afterScroll.Offset - afterTop) / afterHeight

			if aiListFollows(state) {
				t.Fatalf("resizing mid-row snapped back to following the end: offset=%.1f max=%.1f", afterScroll.Offset, afterScroll.Max())
			}
			if afterScroll.Offset <= afterTop+50 {
				t.Fatalf("resizing mid-row jumped back to row start: offset=%.1f top=%.1f height=%.1f (before frac=%.3f)",
					afterScroll.Offset, afterTop, afterHeight, beforeFrac)
			}
			if diff := abs32(afterFrac - beforeFrac); diff > 0.05 {
				t.Fatalf("intra-row position drifted across resize: beforeFrac=%.3f afterFrac=%.3f (offset=%.1f top=%.1f height=%.1f)",
					beforeFrac, afterFrac, afterScroll.Offset, afterTop, afterHeight)
			}

			// Continuing to scroll up from the preserved mid-row position must work smoothly.
			prevOffset := afterScroll.Offset
			list = state.ai.panel.list
			at = gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2}
			if err := view.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: -120, Precise: true}); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			if got := aiListScroll(t, state).Offset; got >= prevOffset {
				t.Fatalf("upward scroll after mid-row resize did not move up: %.1f -> %.1f", prevOffset, got)
			}
		})
	}
}
