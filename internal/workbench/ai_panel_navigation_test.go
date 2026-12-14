package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestAIMessageNavigationIndexesUserRowsAndRefreshesOnAppend(t *testing.T) {
	state := &State{}
	state.ai.conv = 42
	state.ai.items = []aiItem{
		{kind: aiAssistant, text: "answer"},
		{kind: aiUser, text: "  first\n question  "},
		{kind: aiTool, text: "tool result"},
		{kind: aiUser, text: "second question"},
	}

	state.ensureAIMessageNavigation()
	if want := []int{1, 3}; !slices.Equal(state.ai.panel.navRows, want) {
		t.Fatalf("navigation rows = %v, want %v", state.ai.panel.navRows, want)
	}
	if want := []string{"first question", "second question"}; !slices.Equal(state.ai.panel.navPreviews, want) {
		t.Fatalf("navigation previews = %q, want %q", state.ai.panel.navPreviews, want)
	}

	state.ai.appendItem(aiItem{kind: aiAssistant, text: "later answer"})
	state.ai.appendItem(aiItem{kind: aiUser, text: "third question"})
	state.ensureAIMessageNavigation()
	if want := []int{1, 3, 5}; !slices.Equal(state.ai.panel.navRows, want) {
		t.Fatalf("navigation rows after append = %v, want %v", state.ai.panel.navRows, want)
	}
}

func TestAIMessageNavigationShortTextTruncatesOnUTF8Boundary(t *testing.T) {
	long := strings.Repeat("界", aiMessageNavigationPreviewLimit/3+1)
	got := aiMessageNavigationShortText(long)
	if !utf8.ValidString(got) {
		t.Fatalf("preview is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("preview = %q, want an ellipsis", got)
	}
	if got := aiMessageNavigationShortText(" first\n\tsecond "); got != "first second" {
		t.Fatalf("whitespace-normalized preview = %q, want %q", got, "first second")
	}
}

func TestAIMessageNavigationPreviewUsesAttachmentAndEmptyFallbacks(t *testing.T) {
	state := &State{}
	state.messages.AIPanel.MessageNavigationAttachment = "附件消息"
	state.messages.AIPanel.MessageNavigationEmpty = "空消息"
	state.ai.items = []aiItem{
		{kind: aiUser, attachments: []aiAttachmentRef{{Name: "log.txt"}}},
		{kind: aiUser},
	}
	state.ensureAIMessageNavigation()

	if got := state.aiMessageNavigationPreview(0); got != "附件消息" {
		t.Fatalf("attachment preview = %q, want %q", got, "附件消息")
	}
	if got := state.aiMessageNavigationPreview(1); got != "空消息" {
		t.Fatalf("empty preview = %q, want %q", got, "空消息")
	}
}

func TestJumpAIMessageSuppressesFollowAndRejectsNonUserRows(t *testing.T) {
	state := &State{}
	state.ai.items = []aiItem{{kind: aiUser, text: "question"}, {kind: aiAssistant, text: "answer"}}
	state.ai.panel.scrollToEnd = true

	result := state.jumpAIMessage(0)
	if !result.Handled || !result.Repaint {
		t.Fatalf("jump result = %+v, want handled repaint", result)
	}
	if !state.ai.panel.followSuppressed || state.ai.panel.scrollToEnd {
		t.Fatalf("follow state after jump: suppressed=%t scrollToEnd=%t", state.ai.panel.followSuppressed, state.ai.panel.scrollToEnd)
	}

	state.ai.panel.followSuppressed = false
	result = state.jumpAIMessage(1)
	if !result.Handled || result.Repaint || state.ai.panel.followSuppressed {
		t.Fatalf("invalid jump result/state = %+v, suppressed=%t", result, state.ai.panel.followSuppressed)
	}
}

func TestAIMessageNavigationHoverShowsOnePreviewAndClickJumps(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 40)
	paintAt(state, panelWide)
	aiListScroll(t, state).ScrollTo(0)
	paintAt(state, panelWide)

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

	if len(state.ai.panel.navRows) < 2 {
		t.Fatalf("navigation rows = %v, want several user messages", state.ai.panel.navRows)
	}
	navigation := find(hitAIMessageNavigation)
	if navigation.Hint != "" {
		t.Fatalf("navigation hit shows an unsolicited hover hint: %q", navigation.Hint)
	}
	index := len(state.ai.panel.navRows) / 2
	row := state.ai.panel.navRows[index]
	y := state.aiMessageNavigationTickY(index, state.ai.panel.scrollbar.geometry)
	x := navigation.Bounds.X + navigation.Bounds.Width/2
	if err := view.Move(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	tooltip := find(hitAIMessageNavigationTooltip)
	if tooltip.Bounds.X >= navigation.Bounds.X {
		t.Fatalf("preview tooltip is not placed beside the rail: tooltip=%+v navigation=%+v", tooltip.Bounds, navigation.Bounds)
	}
	wantDescription := state.aiMessageNavigationPreview(index) + ". " + state.aiMessageNavigationReply(index) + ". " + state.messages.AIPanel.MessageNavigationHint
	if got := find(hitAIMessageNavigation).Description; got != wantDescription {
		t.Fatalf("hovered navigation description = %q, want %q", got, wantDescription)
	}

	if err := view.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	wantOffset := state.ai.panel.messageList.RowOffset(row)
	if got := aiListScroll(t, state).Offset; !aiScrollEqual(got, wantOffset) {
		t.Fatalf("navigation click offset = %v, want user row %d at %v", got, row, wantOffset)
	}
	if !state.ai.panel.followSuppressed {
		t.Fatal("jumping to an older question did not suppress live-edge following")
	}
}

func TestAIMessageNavigationTicksKeepFixedPitch(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 500)
	paintAt(state, panelWide)

	panel := &state.ai.panel
	geometry := panel.scrollbar.geometry
	count := len(panel.navRows)
	if count < 2 {
		t.Fatalf("navigation rows = %v, want several questions", panel.navRows)
	}
	for index := 0; index < count-1; index++ {
		first := state.aiMessageNavigationTickY(index, geometry)
		second := state.aiMessageNavigationTickY(index+1, geometry)
		if got := second - first; got != 10 {
			t.Fatalf("ticks %d and %d are %v px apart, want fixed 10 px spacing", index, index+1, got)
		}
	}
}

func TestAIMessageNavigationFollowsActiveQuestionInLongRail(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 500)
	paintAt(state, panelWide)
	paintAt(state, panelWide) // settle the lane before moving the list

	index := 20
	row := state.ai.panel.navRows[index]
	aiListScroll(t, state).ScrollTo(state.ai.panel.messageList.RowOffset(row))
	paintAt(state, panelWide)

	panel := &state.ai.panel
	geometry := panel.scrollbar.geometry
	active := state.aiMessageNavigationActiveIndex(geometry)
	if active != index {
		t.Fatalf("active question = %d, want %d", active, index)
	}
	tickY := state.aiMessageNavigationTickY(active, geometry)
	centerY := panel.navBounds.Y + panel.navBounds.Height/2
	if delta := tickY - centerY; delta < -24 || delta > 24 {
		t.Fatalf("active tick y = %v, rail center = %v; active question should be followed", tickY, centerY)
	}
}

func TestAIMessageNavigationWheelScrollsRailWithoutScrollingConversation(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 500)
	paintAt(state, panelWide)

	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	var navigation gfx.Hit
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAIMessageNavigation {
			navigation = hit
			break
		}
	}
	if navigation.ID.IsZero() {
		t.Fatal("navigation rail is not painted")
	}
	panel := &state.ai.panel
	if len(panel.navRows)*10 <= int(panel.navBounds.Height) {
		t.Fatalf("test conversation does not overflow the rail: %d ticks in %v px", len(panel.navRows), panel.navBounds.Height)
	}
	geometry := panel.scrollbar.geometry
	index := len(panel.navRows) / 2
	beforeTickY := state.aiMessageNavigationTickY(index, geometry)
	beforeMessageOffset := aiListScroll(t, state).Offset

	x := navigation.Bounds.X + navigation.Bounds.Width/2
	y := navigation.Bounds.Y + navigation.Bounds.Height/2
	if err := view.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: -40, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	afterTickY := state.aiMessageNavigationTickY(index, panel.scrollbar.geometry)
	if afterTickY <= beforeTickY {
		t.Fatalf("wheel did not scroll tick rail independently: tick y %v -> %v", beforeTickY, afterTickY)
	}
	if got := aiListScroll(t, state).Offset; got != beforeMessageOffset {
		t.Fatalf("wheel over tick rail moved the conversation from %v to %v", beforeMessageOffset, got)
	}
}

func TestAIMessageNavigationAtConversationEndHighlightsNewestQuestion(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 500)
	paintAt(state, panelWide)
	aiListScroll(t, state).ScrollToEnd()
	paintAt(state, panelWide)

	panel := &state.ai.panel
	geometry := panel.scrollbar.geometry
	if geometry.MaxOffset <= 0 || geometry.Offset < geometry.MaxOffset-0.5 {
		t.Fatalf("test did not reach the conversation end: offset=%v max=%v", geometry.Offset, geometry.MaxOffset)
	}
	if got, want := state.aiMessageNavigationActiveIndex(geometry), len(panel.navRows)-1; got != want {
		t.Fatalf("active question at conversation end = %d, want newest question %d", got, want)
	}
	lastTickY := state.aiMessageNavigationTickY(len(panel.navRows)-1, geometry)
	bottommostY := panel.navBounds.Y + panel.navBounds.Height - aiMessageNavigationTickSpacing/2
	if delta := lastTickY - bottommostY; delta < -0.5 || delta > 0.5 {
		t.Fatalf("newest tick y=%v, want bottommost rail tick at %v", lastTickY, bottommostY)
	}
}

func TestAIMessageNavigationSelectedTickIsLonger(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 500)

	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	geometry := panel.scrollbar.geometry
	selected := state.aiMessageNavigationActiveIndex(geometry)
	if selected < 0 || len(panel.navRows) < 2 {
		t.Fatalf("active question=%d, rows=%d", selected, len(panel.navRows))
	}
	other := selected + 1
	if other >= len(panel.navRows) {
		other = selected - 1
	}
	markerAt := func(y float32) gfx.Rect {
		t.Helper()
		var marker gfx.Rect
		for _, primitive := range view.Snapshot().Primitives {
			center := primitive.Bounds.Y + primitive.Bounds.Height/2
			delta := center - y
			if delta < 0 {
				delta = -delta
			}
			if primitive.Bounds.Height > aiMessageNavigationMarkerHeight+0.5 ||
				delta > 0.5 || primitive.Bounds.X < panel.navBounds.X ||
				primitive.Bounds.X+primitive.Bounds.Width > panel.navBounds.X+panel.navBounds.Width {
				continue
			}
			if primitive.Bounds.Width > marker.Width {
				marker = primitive.Bounds
			}
		}
		return marker
	}
	selectedMarker := markerAt(state.aiMessageNavigationTickY(selected, geometry))
	otherMarker := markerAt(state.aiMessageNavigationTickY(other, geometry))
	if selectedMarker.Width != aiMessageNavigationSelectedMarkerWidth {
		t.Fatalf("selected tick width=%v, want %v px", selectedMarker.Width, aiMessageNavigationSelectedMarkerWidth)
	}
	if selectedMarker.Width <= otherMarker.Width {
		t.Fatalf("selected tick width=%v, neighboring tick width=%v; selected tick should be longer", selectedMarker.Width, otherMarker.Width)
	}
	selectedRight := selectedMarker.X + selectedMarker.Width
	otherRight := otherMarker.X + otherMarker.Width
	if delta := selectedRight - otherRight; delta < -0.5 || delta > 0.5 {
		t.Fatalf("selected tick right edge=%v, neighboring right edge=%v; the selected tick should grow left only", selectedRight, otherRight)
	}
}

func TestAIMessageNavigationReservesSeparateLane(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 80)
	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	const lane = 28
	if panel.navBounds.Width != lane {
		t.Fatalf("navigation hit width=%v, want %v", panel.navBounds.Width, lane)
	}
	contentRight := panel.list.X + aiPad + panel.rowWidth
	if want := panel.rect.Width - 2*aiPad - lane; panel.rowWidth != want {
		t.Fatalf("message row width=%v, want %v after reserving the navigation lane", panel.rowWidth, want)
	}
	if contentRight > panel.navBounds.X {
		t.Fatalf("content right %v overlaps the navigation at %v", contentRight, panel.navBounds.X)
	}
}

func TestAIMessageNavigationFitsAtFullWidthAndChangesOnResize(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	state.ai.items = []aiItem{
		{kind: aiUser, text: "one question"},
		{kind: aiAssistant, text: strings.Repeat("A line of the answer.\n\n", 18)},
	}
	view := openAIPanelView(t, state)
	defer view.Close()
	panel := &state.ai.panel
	check := func(width, height int, shown bool) {
		t.Helper()
		if err := view.Resize(width, height); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		var hit bool
		for _, entry := range view.Snapshot().Hits {
			hit = hit || entry.ID == hitAIMessageNavigation
		}
		if hit != shown || (panel.navBounds.Width > 0) != shown {
			t.Fatalf("%dx%d: navigation hit=%v bounds=%+v want shown=%v (viewport=%v offset=%v)", width, height, hit, panel.navBounds, shown, panel.list.Height, panel.maxScroll)
		}
		want := panel.rect.Width - 2*aiPad
		if shown {
			want -= 28
		}
		if panel.rowWidth != want {
			t.Fatalf("%dx%d: row width=%v, want %v", width, height, panel.rowWidth, want)
		}
		if shown && len(panel.navRows) != 1 {
			t.Fatalf("one question should yield one tick, got %v", panel.navRows)
		}
	}
	check(1400, 1100, false)
	check(1400, 400, true)
	check(1400, 1100, false)
	check(1400, 400, true)
	check(1400, 1100, false)
}

// Once the rail takes space it can create additional wrapping. That extra
// height must not keep it visible when the full-width conversation fits again.
func TestAIMessageNavigationDoesNotLatchOnWidthDependentWrap(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	state.ai.items = []aiItem{
		{kind: aiUser, text: "one question"},
		{kind: aiAssistant, text: "short answer"},
	}
	view := openAIPanelView(t, state)
	defer view.Close()
	panel := &state.ai.panel
	resize := func(height int) {
		t.Helper()
		if err := view.Resize(1400, height); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	contentHeight := func() float32 {
		return panel.messageList.RowOffset(len(state.ai.items)-1) +
			panel.messageList.RowHeightAt(len(state.ai.items)-1)
	}

	const tall = 1400
	resize(tall)
	// Pick a paragraph whose wrap changes inside the 28 px interval instead
	// of relying on a machine-specific word/font breaking at this exact width.
	// Measure with the engine the headless session lays the panel out with:
	// the reference metrics of a bare canvas wrap differently from real fonts.
	var canvas gfx.Canvas
	if engine := app.PlatformTextEngine(); engine != nil {
		canvas.SetTextEngine(engine)
	}
	var fullRow, narrowRow aiRowView
	baseWidth := panel.rowWidth
	for words := 4; words <= 60; words++ {
		item := &state.ai.items[1]
		item.text = strings.Repeat(strings.TrimSpace(strings.Repeat("wide ", words))+"\n\n", 9)
		state.aiBuild(&canvas, &fullRow, item, baseWidth, panel.cell, panel.cellHeight, "")
		state.aiBuild(&canvas, &narrowRow, item, baseWidth-28, panel.cell, panel.cellHeight, "")
		if narrowRow.height > fullRow.height+4 {
			break
		}
	}
	if narrowRow.height <= fullRow.height+4 {
		t.Fatal("could not build a paragraph with width-dependent wrapping")
	}
	resize(tall - 1)
	resize(tall)
	full := contentHeight()
	if panel.navBounds.Width != 0 || full >= panel.list.Height {
		t.Fatalf("initial full-width content %v should fit in %v", full, panel.list.Height)
	}
	fits := tall - int(panel.list.Height-full) + 2
	resize(fits - 30)
	if panel.navBounds.Width != 28 || contentHeight() <= full+4 {
		t.Fatalf("fixture must wrap more with the rail: rail=%+v width=%v full=%v narrow=%v", panel.navBounds, panel.rowWidth, full, contentHeight())
	}
	resize(fits)
	if panel.navBounds.Width != 0 || panel.navLane != 0 || panel.maxScroll > 0.5 {
		t.Fatalf("full-width fit did not hide the rail: rail=%+v pending=%v scroll=%v viewport=%v full=%v", panel.navBounds, panel.navLane, panel.maxScroll, panel.list.Height, full)
	}
}

func TestAIMessageNavigationHoverWaveAndPreviewGlide(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 40)

	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	rail := panel.navBounds
	x := rail.X + rail.Width/2
	middle := state.aiMessageNavigationIndexAt(rail.Y + rail.Height/2)
	y := state.aiMessageNavigationTickY(middle, panel.scrollbar.geometry)
	markerAt := func(center float32) gfx.Rect {
		t.Helper()
		for _, p := range view.Snapshot().Primitives {
			b := p.Bounds
			if b.Height == aiMessageNavigationMarkerHeight && b.Y+b.Height/2 == center &&
				b.X >= rail.X && b.X+b.Width == rail.X+rail.Width {
				return b
			}
		}
		t.Fatalf("missing rail marker at y=%v", center)
		return gfx.Rect{}
	}
	move := func(y float32) {
		t.Helper()
		if err := view.Move(x, y); err != nil {
			t.Fatal(err)
		}
	}
	findTooltip := func() gfx.Rect {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == hitAIMessageNavigationTooltip {
				if hit.Bounds != panel.navTooltipBounds {
					t.Fatalf("tooltip hit=%+v, painted bounds=%+v", hit.Bounds, panel.navTooltipBounds)
				}
				return hit.Bounds
			}
		}
		t.Fatal("no preview tooltip")
		return gfx.Rect{}
	}
	move(y)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	start := findTooltip()
	near, far := markerAt(y+aiMessageNavigationTickSpacing), markerAt(y+2*aiMessageNavigationTickSpacing)
	if near.Width <= far.Width || far.Width <= aiMessageNavigationMarkerWidth {
		t.Errorf("neighbor widths = %v / %v, want decreasing widths above %v", near.Width, far.Width, aiMessageNavigationMarkerWidth)
	}
	move(y + aiMessageNavigationTickSpacing/4)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := markerAt(y + aiMessageNavigationTickSpacing).Width; got <= near.Width || panel.navHoverIndex != middle {
		t.Errorf("same-tick movement: next width=%v, previously %v, selected=%d", got, near.Width, panel.navHoverIndex)
	}
	move(y + 3*aiMessageNavigationTickSpacing)
	first := findTooltip()
	if first.Y != start.Y {
		t.Errorf("preview jumped on the first frame: y=%v, want %v", first.Y, start.Y)
	}
	if err := view.Advance(45 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	partial := findTooltip()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	final := findTooltip()
	if !(start.Y < partial.Y && partial.Y < final.Y) {
		t.Errorf("preview did not glide through an intermediate position: %v -> %v -> %v", start.Y, partial.Y, final.Y)
	}
}

func TestAIMessageNavigationHoverPreviewIncludesFinalAIReplyAndStaysCompact(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	for index := 0; index < 40; index++ {
		question := fmt.Sprintf("Navigation question %02d %s", index, strings.Repeat("question detail ", 20))
		draft := fmt.Sprintf("DRAFT ONLY %02d", index)
		reply := fmt.Sprintf("Final reply %02d. %sTAIL_SENTINEL", index, strings.Repeat("extra detail ", 30))
		state.ai.items = append(state.ai.items,
			aiItem{kind: aiUser, text: question},
			aiItem{kind: aiAssistant, text: draft},
			aiItem{kind: aiAssistant, text: reply},
		)
	}
	paintAt(state, panelWide)
	panel := &state.ai.panel
	index := len(panel.navRows) / 2
	row := panel.navRows[index]
	aiListScroll(t, state).ScrollTo(state.ai.panel.messageList.RowOffset(row))
	paintAt(state, panelWide)

	view := openAIPanelView(t, state)
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	var navigation gfx.Hit
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAIMessageNavigation {
			navigation = hit
			break
		}
	}
	if navigation.ID.IsZero() {
		t.Fatal("navigation rail is not painted")
	}
	y := state.aiMessageNavigationTickY(index, panel.scrollbar.geometry)
	x := navigation.Bounds.X + navigation.Bounds.Width/2
	if err := view.Move(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	if panel.navTooltipBounds.Width > 240.5 {
		t.Fatalf("preview width=%v, want at most 240 px", panel.navTooltipBounds.Width)
	}
	var tooltipText strings.Builder
	var visibleLines []gfx.Text
	for _, text := range view.Snapshot().Texts {
		if text.Bounds.X == panel.navTooltipBounds.X+10 && text.Bounds.Width == panel.navTooltipBounds.Width-20 {
			visibleLines = append(visibleLines, text)
			tooltipText.WriteString(text.Value)
			tooltipText.WriteByte('\n')
		}
	}
	if len(visibleLines) != 3 {
		t.Fatalf("preview has %d text lines, want one question line and two reply lines: %+v", len(visibleLines), visibleLines)
	}
	if !strings.HasPrefix(visibleLines[0].Value, "Navigation question") || !strings.HasPrefix(visibleLines[1].Value, "Final reply") {
		t.Fatalf("preview is not ordered question then reply from its beginning: %+v", visibleLines)
	}
	if visibleLines[0].Style.Color != state.pal.text || visibleLines[1].Style.Color != state.pal.muted || visibleLines[2].Style.Color != state.pal.muted {
		t.Fatalf("preview colors do not distinguish the subdued AI reply: %+v", visibleLines)
	}
	got := tooltipText.String()
	if !strings.Contains(got, "Navigation question") || !strings.Contains(got, fmt.Sprintf("Final reply %02d", index)) {
		t.Fatalf("hover card does not show both question and final reply: %q", got)
	}
	if strings.Contains(got, "DRAFT ONLY") || strings.Contains(got, "TAIL_SENTINEL") {
		t.Fatalf("hover card includes an intermediate or overly long reply: %q", got)
	}
	var navigationHit gfx.Hit
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAIMessageNavigation {
			navigationHit = hit
			break
		}
	}
	if !strings.Contains(navigationHit.Description, "Navigation question") || !strings.Contains(navigationHit.Description, fmt.Sprintf("Final reply %02d", index)) {
		t.Fatalf("accessible navigation description omits the question or reply: %q", navigationHit.Description)
	}
}

// A tall answer is still a visible list row when its top has scrolled above
// the viewport. Its text hit must never extend into the title controls.
func TestAIMessageNavigationLongAnswerDoesNotInterceptTitleButtons(t *testing.T) {
	for _, size := range [][2]int{{1400, 900}, {800, 700}} {
		t.Run(fmt.Sprint(size[0]), func(t *testing.T) {
			state, _ := panelState(t, nil)
			withModel(t, state)
			state.ai.open = true
			state.ai.items = []aiItem{
				{kind: aiUser, text: "question"},
				{kind: aiAssistant, text: strings.Repeat("Another paragraph in the long answer.\n\n", 48)},
			}
			state.aiMessagesToEnd()
			view := openAIPanelView(t, state)
			defer view.Close()
			if err := view.Resize(size[0], size[1]); err != nil {
				t.Fatal(err)
			}
			rest := func() {
				t.Helper()
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
			}
			rest()
			panel := &state.ai.panel
			if !panel.messageList.AtEnd() || panel.maxScroll <= 0 || panel.navBounds.Height <= 0 {
				t.Fatal("fixture must show the bottom of a long, scrollable answer")
			}
			find := func(id gfx.ID) gfx.Rect {
				t.Helper()
				for _, hit := range view.Snapshot().Hits {
					if hit.ID == id && !hit.Disabled {
						return hit.Bounds
					}
				}
				t.Fatalf("missing hit %v", id)
				return gfx.Rect{}
			}
			click := func(id gfx.ID) {
				t.Helper()
				rect := find(id)
				if err := view.Click(rect.X+rect.Width/2, rect.Y+rect.Height/2); err != nil {
					t.Fatal(err)
				}
				rest()
			}
			answer := find(hitAIAnswerText.At(1))
			if answer.Y < panel.list.Y {
				t.Errorf("answer hit starts at %v, above message viewport at %v", answer.Y, panel.list.Y)
			}
			click(hitAIHistory)
			if !panel.history {
				t.Error("History click did not reach the title button")
			}
			if panel.history {
				click(hitAIHistory)
			}
			click(hitAINew)
			if len(state.ai.items) != 0 {
				t.Error("New conversation click did not reach the title button")
			}
		})
	}
}
