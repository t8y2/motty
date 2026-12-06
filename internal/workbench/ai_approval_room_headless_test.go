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
)

// openApprovalRoomView opens a real headless window on an Agent panel at its
// narrowest, with a long conversation, a message box the user dragged tall and
// a pending question whose command has the given number of lines (#2328).
func openApprovalRoomView(t *testing.T, width, height, lines int) (*State, *headless.Session, *aiApproval) {
	t.Helper()
	state := agentPanel(t)
	state.ai.panelWidth = aiPanelMin
	for range 20 {
		state.ai.items = append(state.ai.items,
			aiItem{kind: aiUser, text: "a question with enough words in it that it wraps over more than one line"},
			aiItem{kind: aiAssistant, text: "an answer with enough words in it that it wraps over more than one line of the panel"})
	}
	state.ai.composerHeight = 320
	approval := approvalFixture(state, risk.High, false)
	command := make([]string, 0, lines)
	for i := range lines {
		command = append(command, fmt.Sprintf("ssh web-%02d.example.com 'sudo systemctl restart nginx && tail -n 50 /var/log/nginx/error.log'", i))
	}
	approval.request.Summary = strings.Join(command, "\n")
	approval.request.SessionLabel = "production-web"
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
	t.Cleanup(func() { view.Close() })
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return state, view, approval
}

func approvalRoomShot(t *testing.T, view *headless.Session, name string) {
	t.Helper()
	if dir := os.Getenv("MOTTY_AI_APPROVAL_SCREENSHOTS"); dir != "" {
		if err := view.Screenshot(filepath.Join(dir, name+".png")); err != nil {
			t.Logf("screenshot unavailable: %v", err)
		}
	}
}

func approvalRoomHit(t *testing.T, state *State, view *headless.Session, id gfx.ID) (gfx.Hit, bool) {
	t.Helper()
	panel := state.ai.panel.rect
	for _, hit := range view.Snapshot().Hits {
		if hit.ID != id {
			continue
		}
		box := hit.Bounds
		if box.Width <= 0 || box.Height <= 0 || box.X < panel.X || box.X+box.Width > panel.X+panel.Width ||
			box.Y < panel.Y || box.Y+box.Height > panel.Y+panel.Height {
			t.Fatalf("%q is outside the assistant panel: bounds=%+v panel=%+v", hit.Label, box, panel)
		}
		return hit, true
	}
	return gfx.Hit{}, false
}

func approvalRoomClick(t *testing.T, view *headless.Session, hit gfx.Hit) {
	t.Helper()
	box := hit.Bounds
	if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

// Through a real window: the long command is given room ahead of the tall
// message box, the card's copy button puts the whole command on the clipboard,
// the size button gives the details everything the panel can spare and back,
// and answering returns the message box to the height the user dragged it to.
func TestHeadlessApprovalDetailsRoomCopyAndExpand(t *testing.T) {
	for _, size := range []struct{ width, height int }{{1280, 800}, {MinimumWindowWidth, MinimumWindowHeight}} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			state, view, approval := openApprovalRoomView(t, size.width, size.height, 40)
			var copied string
			state.options.SetClipboardText = func(value string) error { copied = value; return nil }
			panel := &state.ai.panel
			minimumComposer := aiComposerMinimum(panel.pageScratch.composerBarHeight, state.Theme().Metrics.FontSizeM)
			shot := func(step string) {
				approvalRoomShot(t, view, fmt.Sprintf("approval-%dx%d-%s", size.width, size.height, step))
			}
			shot("1-pending")

			details := panel.approvalLay.bounds
			want := min(panel.approvalLay.detailsH, panel.rect.Height*aiApprovalDetailsShare)
			spare := details.Height
			if details.Height+1 < want && panel.boxHeight > minimumComposer+1 {
				t.Fatalf("details %v high, want %v, while the message box keeps %v above its minimum %v",
					details.Height, want, panel.boxHeight, minimumComposer)
			}
			if details.Height < aiApprovalMinDetails-1 {
				t.Fatalf("details squeezed below their minimum: %v", details.Height)
			}
			approve, ok := approvalRoomHit(t, state, view, hitAIApprove)
			if !ok || approve.Bounds.Y+approve.Bounds.Height > panel.composer.Y {
				t.Fatalf("Approve is not visible above the message box: %+v composer=%+v", approve.Bounds, panel.composer)
			}

			copyButton, ok := approvalRoomHit(t, state, view, hitAIApprovalCopy)
			if !ok {
				t.Fatal("the card has no copy button")
			}
			approvalRoomClick(t, view, copyButton)
			if copied != approval.request.Summary {
				t.Fatalf("copied %d bytes, want the whole %d-byte command", len(copied), len(approval.request.Summary))
			}
			shot("2-copied")

			expand, ok := approvalRoomHit(t, state, view, hitAIApprovalSize)
			if !ok {
				// A window too short to give more: the details already have all
				// the room the message box's minimum leaves.
				if layout := &panel.approvalLay; layout.roomExpanded > layout.room+1 {
					t.Fatalf("no expand button although expanding gives %v over %v", layout.roomExpanded, layout.room)
				}
			} else {
				approvalRoomClick(t, view, expand)
				expanded := panel.approvalLay.bounds
				if expanded.Height <= spare+1 {
					t.Fatalf("expanding did not grow the details: %v -> %v (need %v)", spare, expanded.Height, panel.approvalLay.detailsH)
				}
				if panel.boxHeight+1 < minimumComposer {
					t.Fatalf("expanding squeezed the message box below its minimum: %v < %v", panel.boxHeight, minimumComposer)
				}
				if after, ok := approvalRoomHit(t, state, view, hitAIApprove); !ok || after.Bounds.Y+after.Bounds.Height > panel.composer.Y {
					t.Fatalf("Approve left the view after expanding: %+v composer=%+v", after.Bounds, panel.composer)
				}
				collapse, ok := approvalRoomHit(t, state, view, hitAIApprovalSize)
				if !ok || !collapse.Expanded || collapse.Label != state.messages.AIPanel.ApprovalCollapse {
					t.Fatalf("the size button does not offer to collapse: %+v", collapse)
				}
				shot("3-expanded")
				approvalRoomClick(t, view, collapse)
				if got := panel.approvalLay.bounds.Height; got > spare+1 {
					t.Fatalf("collapsing kept the expanded height: %v, was %v", got, spare)
				}
			}

			approvalRoomClick(t, view, approve)
			select {
			case answer := <-approval.reply:
				if !answer.approved {
					t.Fatalf("Approve answered %+v", answer)
				}
			default:
				t.Fatal("clicking Approve did not answer the question")
			}
			if state.ai.composerHeight != 320 {
				t.Fatalf("the preferred message box height changed to %v", state.ai.composerHeight)
			}
			if limit := panel.rect.Height * 0.6; panel.boxHeight+1 < min(320, limit) {
				t.Fatalf("the message box did not get its height back: %v", panel.boxHeight)
			}
			shot("4-answered")
		})
	}
}

// A question whose details fit offers no size button: there is nothing to expand.
func TestHeadlessApprovalShortCommandHasNoExpandButton(t *testing.T) {
	state, view, _ := openApprovalRoomView(t, 1280, 800, 1)
	if _, ok := approvalRoomHit(t, state, view, hitAIApprovalCopy); !ok {
		t.Fatal("the copy button is missing")
	}
	if _, ok := approvalRoomHit(t, state, view, hitAIApprovalSize); ok {
		t.Fatal("details that fit offer an expand button")
	}
	if scroll := state.ai.panel.approvalLay.scroll; scroll != nil && scroll.Max() > 0 {
		t.Fatalf("a short question scrolls: max %v", scroll.Max())
	}
	approvalRoomShot(t, view, "approval-1280x800-short")
}
