//go:build darwin || windows || linux

package workbench

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
)

func approvalPopupHit(view *headless.Session, id gfx.ID) (gfx.Hit, bool) {
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func openApprovalPopupWindow(t *testing.T, state *State, width, height int) *headless.Session {
	t.Helper()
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
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestAIApproverShowsFloatingBottomRightPopupWithoutOpeningSidebar(t *testing.T) {
	state := New(freshOptions(t))
	defer state.Close()
	state.ai.open = false

	done := make(chan bool, 1)
	go func() {
		approved, _, err := state.aiApprover(context.Background(), gate.Request{
			Tool:         tools.NameTerminalExec,
			Kind:         tools.Write,
			Summary:      "rm -rf /tmp/demo",
			SessionLabel: "prod-web",
			Assessment: risk.Assessment{
				Level:   risk.High,
				Reasons: []string{"deletes files"},
			},
		})
		if err != nil {
			done <- false
			return
		}
		done <- approved
	}()

	pumpUntil(t, state, "approval queued", func() bool { return len(state.ai.approvals) == 1 })
	if state.aiPanelVisible() {
		t.Fatal("aiApprover should not open the AI sidebar when it is closed")
	}
	if !state.aiApprovalPopupVisible() {
		t.Fatal("floating approval popup should be visible when sidebar is closed")
	}

	view := openApprovalPopupWindow(t, state, 1100, 720)
	rect := state.ai.panel.approvalPopupRect
	if rect.Width <= 0 || rect.Height <= 0 {
		t.Fatalf("floating approval popup did not lay out: %+v", rect)
	}
	// Card sits in the bottom-right quadrant inside the window.
	if rect.X < 600 || rect.Y < 300 || rect.X+rect.Width > 1100.01 || rect.Y+rect.Height > 720.01 {
		t.Fatalf("floating approval popup bounds %+v are not in the bottom-right corner", rect)
	}
	if state.ai.panel.rect.Width != 0 {
		t.Fatalf("sidebar panel rect should remain empty, got %+v", state.ai.panel.rect)
	}

	approve, ok := approvalPopupHit(view, hitAIApprove)
	if !ok {
		t.Fatal("missing Approve button inside floating popup")
	}
	if approve.Layer != aiApprovalPopupLayer {
		t.Fatalf("Approve button layer = %d, want %d", approve.Layer, aiApprovalPopupLayer)
	}
	if !pointInRect(approve.Bounds.X+approve.Bounds.Width/2, approve.Bounds.Y+approve.Bounds.Height/2, rect) {
		t.Fatalf("Approve button %+v is outside popup rect %+v", approve.Bounds, rect)
	}

	// Click Approve and verify the request completes and the popup dismisses cleanly.
	approvalRoomClick(t, view, approve)
	select {
	case approved := <-done:
		if !approved {
			t.Fatal("expected approval to be granted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval answer")
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.aiPanelVisible() || state.aiApprovalPopupVisible() || state.ai.panel.approvalPopupRect.Width != 0 {
		t.Fatalf("popup did not dismiss cleanly: panelOpen=%v popupVisible=%v rect=%+v",
			state.aiPanelVisible(), state.aiApprovalPopupVisible(), state.ai.panel.approvalPopupRect)
	}
}

func TestAIApprovalPopupSupportsConfirmWordExpandScrollAndOpenSidebar(t *testing.T) {
	state := New(freshOptions(t))
	defer state.Close()
	state.ai.open = false

	var lines []string
	for i := 1; i <= 36; i++ {
		lines = append(lines, fmt.Sprintf("echo step_%02d_preparing_deployment", i))
	}
	approval := &aiApproval{
		request: gate.Request{
			Tool:         tools.NameTerminalExec,
			Kind:         tools.Write,
			Summary:      strings.Join(lines, "\n"),
			SessionLabel: "prod-db",
			NeedsText:    true,
			Confirm:      "DELETE",
			Assessment: risk.Assessment{
				Level:   risk.Critical,
				Reasons: []string{"destructive change"},
			},
		},
		reply: make(chan aiAnswer, 1),
	}
	state.ai.approvals = append(state.ai.approvals, approval)

	view := openApprovalPopupWindow(t, state, 1100, 720)
	initialHeight := state.ai.panel.approvalPopupRect.Height
	if initialHeight <= 0 {
		t.Fatal("expected non-empty popup height")
	}

	// Expand button grows the floating popup; collapse restores it.
	expand, ok := approvalPopupHit(view, hitAIApprovalSize)
	if !ok {
		t.Fatal("expected expand button for long command in floating popup")
	}
	approvalRoomClick(t, view, expand)
	if expanded := state.ai.panel.approvalPopupRect.Height; expanded <= initialHeight+1 {
		t.Fatalf("expanding floating popup did not grow height: %v -> %v", initialHeight, expanded)
	}
	collapse, ok := approvalPopupHit(view, hitAIApprovalSize)
	if !ok {
		t.Fatal("expected collapse button after expanding floating popup")
	}
	approvalRoomClick(t, view, collapse)
	if collapsed := state.ai.panel.approvalPopupRect.Height; collapsed > initialHeight+1 {
		t.Fatalf("collapsing floating popup did not shrink back: %v (initial %v)", collapsed, initialHeight)
	}

	// Wheel scrolling over the floating popup details scrolls it and is consumed.
	details := state.ai.panel.approvalLay.bounds
	if details.Width <= 0 || details.Height <= 0 {
		t.Fatalf("floating popup details bounds not recorded: %+v", details)
	}
	res, handled := state.aiPanelScroll(gfx.ScrollEvent{
		X: details.X + details.Width/2, Y: details.Y + details.Height/2, DeltaY: 40,
	})
	if !handled || !res.Handled {
		t.Fatalf("scroll over floating popup was not handled: %+v handled=%v", res, handled)
	}

	// Approve stays disabled until the confirmation word is typed into the popup's field.
	approve, ok := approvalPopupHit(view, hitAIApprove)
	if !ok || !approve.Disabled {
		t.Fatalf("Approve should be disabled before typing confirm word: %+v ok=%v", approve, ok)
	}
	field, ok := approvalPopupHit(view, hitAIConfirm)
	if !ok {
		t.Fatal("missing confirmation text field inside floating popup")
	}
	approvalRoomClick(t, view, field)
	if err := view.Type("DELETE"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	approve, ok = approvalPopupHit(view, hitAIApprove)
	if !ok || approve.Disabled {
		t.Fatalf("Approve should be enabled after typing confirm word: %+v ok=%v", approve, ok)
	}

	// Clicking the open-sidebar icon transitions the pending approval seamlessly into the sidebar.
	openPanel, ok := approvalPopupHit(view, hitAIApprovalOpenPanel)
	if !ok {
		t.Fatal("missing open-panel button inside floating popup")
	}
	approvalRoomClick(t, view, openPanel)
	if !state.aiPanelVisible() {
		t.Fatal("open-panel button did not open the AI sidebar")
	}
	if state.aiApprovalPopupVisible() || state.ai.panel.approvalPopupRect.Width != 0 {
		t.Fatalf("floating popup should clear once sidebar opens: visible=%v rect=%+v",
			state.aiApprovalPopupVisible(), state.ai.panel.approvalPopupRect)
	}
	if len(state.ai.approvals) != 1 {
		t.Fatalf("pending approval was lost when opening sidebar: %d", len(state.ai.approvals))
	}
	state.aiAnswerApproval(true)
	answer := <-approval.reply
	if !answer.approved || answer.text != "DELETE" {
		t.Fatalf("unexpected approval answer: %+v", answer)
	}
}

func TestAIApprovalPopupWorksOverNarrowMonitorDrawer(t *testing.T) {
	state := agentPanel(t)
	state.ai.open = false
	id := state.deck.ActiveWorkspace()
	ctx, _ := state.deck.Context(id)
	ctx.MonitorOpen = true
	if err := state.deck.SetContext(id, ctx); err != nil {
		t.Fatal(err)
	}

	first := &aiApproval{
		request: gate.Request{
			Tool:         tools.NameTerminalExec,
			Kind:         tools.Write,
			Summary:      "rm -rf /tmp/narrow-drawer-test",
			SessionLabel: "prod-web",
			NeedsText:    true,
			Confirm:      "DELETE",
			Assessment:   risk.Assessment{Level: risk.Critical, Reasons: []string{"destructive"}},
		},
		reply: make(chan aiAnswer, 1),
	}
	state.ai.approvals = append(state.ai.approvals, first)

	view := openApprovalPopupWindow(t, state, 760, 700)
	if !state.monitorShown(id) || !state.monitorDrawer(state.viewport) {
		t.Fatal("expected narrow monitor drawer to be open")
	}
	if !state.aiApprovalPopupVisible() || state.aiPanelVisible() {
		t.Fatalf("expected floating popup without sidebar: popup=%v sidebar=%v",
			state.aiApprovalPopupVisible(), state.aiPanelVisible())
	}

	// Real pointer click and typing into the confirmation field must not be blocked by the monitor drawer.
	field, ok := approvalPopupHit(view, hitAIConfirm)
	if !ok {
		t.Fatal("missing confirmation field over narrow monitor drawer")
	}
	approvalRoomClick(t, view, field)
	if view.Snapshot().Focused != hitAIConfirm {
		t.Fatalf("monitor drawer trapped focus: focused=%v, want %v", view.Snapshot().Focused, hitAIConfirm)
	}
	if err := view.Type("DELETE"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	approve, ok := approvalPopupHit(view, hitAIApprove)
	if !ok || approve.Disabled {
		t.Fatalf("Approve should be clickable after typing confirmation over monitor drawer: %+v ok=%v", approve, ok)
	}
	approvalRoomClick(t, view, approve)
	answer := <-first.reply
	if !answer.approved || answer.text != "DELETE" {
		t.Fatalf("unexpected approval answer over narrow monitor drawer: %+v", answer)
	}
	if !state.monitorShown(id) {
		t.Fatal("answering the floating popup should leave the monitor drawer open")
	}

	// A second approval's open-sidebar button switches to the sidebar and reconciles the narrow monitor drawer.
	second := &aiApproval{
		request: gate.Request{
			Tool:         tools.NameTerminalExec,
			Kind:         tools.Write,
			Summary:      "touch /tmp/second",
			SessionLabel: "prod-web",
			Assessment:   risk.Assessment{Level: risk.Medium},
		},
		reply: make(chan aiAnswer, 1),
	}
	state.ai.approvals = append(state.ai.approvals, second)
	if err := view.Resize(760, 701); err != nil {
		t.Fatal(err)
	}
	if err := view.Resize(760, 700); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	openPanel, ok := approvalPopupHit(view, hitAIApprovalOpenPanel)
	if !ok {
		t.Fatal("missing open-sidebar button over narrow monitor drawer")
	}
	approvalRoomClick(t, view, openPanel)
	if !state.aiPanelVisible() {
		t.Fatal("clicking open-sidebar over narrow monitor drawer did not open AI sidebar")
	}
	if state.monitorShown(id) {
		t.Fatal("opening the AI sidebar must close the narrow monitor drawer")
	}
	state.aiAnswerApproval(false)
	<-second.reply
}

func TestAIApprovalPopupWorksInFullscreenDesktop(t *testing.T) {
	source := &measuredDesktop{followingDesktop: newFollowingDesktop(1280, 720, false), sampled: time.Now(), rtt: 12 * time.Millisecond}
	desk := newDesktopView(source, false)
	defer desk.close()
	desk.fullscreen = true
	state := fullscreenDesktopState(t, Session{ID: 1, Address: "desktop.example", desk: desk, phase: sshconn.PhaseConnected})
	state.ai.open = true // even if the sidebar was open before entering fullscreen, fullscreen must still show the popup

	approval := &aiApproval{
		request: gate.Request{
			Tool:         tools.NameTerminalExec,
			Kind:         tools.Write,
			Summary:      "systemctl restart nginx",
			SessionLabel: "prod-web",
			NeedsText:    true,
			Confirm:      "ALLOW",
			Assessment:   risk.Assessment{Level: risk.Critical, Reasons: []string{"service restart"}},
		},
		reply: make(chan aiAnswer, 1),
	}
	state.ai.approvals = append(state.ai.approvals, approval)

	view := openApprovalPopupWindow(t, state, 1100, 720)
	if state.fullscreenDesktop() == nil {
		t.Fatal("expected active fullscreen desktop")
	}
	if !state.aiApprovalPopupVisible() || state.ai.panel.approvalPopupRect.Width <= 0 {
		t.Fatalf("floating approval popup did not show in fullscreen desktop: visible=%v rect=%+v",
			state.aiApprovalPopupVisible(), state.ai.panel.approvalPopupRect)
	}
	if _, hasOpenPanel := approvalPopupHit(view, hitAIApprovalOpenPanel); hasOpenPanel {
		t.Fatal("open-sidebar button should not be offered in fullscreen desktop")
	}

	// Clicking open-sidebar programmatically in fullscreen must not hide the popup.
	state.Click(hitAIApprovalOpenPanel)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !state.aiApprovalPopupVisible() {
		t.Fatal("fullscreen desktop lost the floating approval popup")
	}

	// Real confirmation typing and Approve click complete the approval in fullscreen desktop.
	field, ok := approvalPopupHit(view, hitAIConfirm)
	if !ok {
		t.Fatal("missing confirmation field in fullscreen desktop")
	}
	approvalRoomClick(t, view, field)
	if err := view.Type("ALLOW"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	approve, ok := approvalPopupHit(view, hitAIApprove)
	if !ok || approve.Disabled {
		t.Fatalf("Approve should be enabled in fullscreen desktop: %+v ok=%v", approve, ok)
	}
	approvalRoomClick(t, view, approve)
	answer := <-approval.reply
	if !answer.approved || answer.text != "ALLOW" {
		t.Fatalf("unexpected fullscreen approval answer: %+v", answer)
	}
}
