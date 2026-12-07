package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/i18n"
)

// The pinned question is a card, and the card's own background is one of the
// page's children. The confirming buttons are slots painted by hand, so they
// must be painted after those children; a review found the Allow button reduced
// to its label, near-black on the dark card, because the card's fill covered
// every button surface. This asserts the invariant that matters: whatever is
// painted last over the middle of the button is the button's own surface, not
// something behind it.
func TestTheApprovalButtonsSurfaceIsPaintedOverTheCard(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.mode = agent.ModeAgent
	state.setAIPanelOpen(true)
	state.ai.approvals = append(state.ai.approvals, &aiApproval{request: gate.Request{
		Tool:         "terminal_exec",
		Summary:      "touch created-by-assistant",
		SessionLabel: "staging-web",
		Assessment:   risk.Assessment{Level: risk.Medium},
	}})

	canvas, _ := paintAt(state, panelWide)
	approve := panelHit(t, canvas, hitAIApprove)
	want := components.ButtonRecipe(state.Theme(), components.ButtonDefault, gfx.State{}).Background
	center := gfx.Point{
		X: approve.Bounds.X + approve.Bounds.Width/2,
		Y: approve.Bounds.Y + approve.Bounds.Height/2,
	}

	var last gfx.Rectangle
	found := false
	for _, rectangle := range canvas.Rectangles() {
		bounds := rectangle.Bounds
		if center.X < bounds.X || center.Y < bounds.Y ||
			center.X >= bounds.X+bounds.Width || center.Y >= bounds.Y+bounds.Height {
			continue
		}
		// A translucent tint lets the layers under it show; only an opaque fill
		// can hide the button's surface.
		if rectangle.Color.Alpha < 1 {
			continue
		}
		last, found = rectangle, true
	}
	if !found || last.Bounds != approve.Bounds || last.Color != want {
		t.Fatalf("what is painted last over the approval button's middle is %+v, want the button's own fill %+v at %+v",
			last, want, approve.Bounds)
	}
}

func TestAIApprovalAndEscalationButtonsFitTheirLabels(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		for _, escalation := range []bool{false, true} {
			for _, width := range []float32{aiPanelMin, 420} {
				for _, queued := range []int{1, 2} {
					t.Run(fmt.Sprintf("lang-%d/esc-%t/w-%g/q-%d", language, escalation, width, queued), func(t *testing.T) {
						state, _ := panelState(t, nil)
						withModel(t, state)
						state.messages = i18n.For(language)
						state.ai.mode = agent.ModeAsk
						state.ai.panelWidth = width
						state.setAIPanelOpen(true)
						for range queued {
							state.ai.approvals = append(state.ai.approvals, &aiApproval{
								escalation: escalation,
								request: gate.Request{
									Tool:       "request_agent_mode",
									Summary:    "ls",
									Assessment: risk.Assessment{Level: risk.Medium, Reasons: []string{"needs terminal"}},
								},
							})
						}

						canvas, _ := paintAt(state, panelWide)
						decline := panelHit(t, canvas, hitAIDecline)
						approve := panelHit(t, canvas, hitAIApprove)

						_, padding, fontSize, _ := style.ButtonGeometry(state.Theme().Metrics, style.SizeSmall)
						checkFits := func(name string, hit gfx.Hit) {
							t.Helper()
							need := canvas.TextWidthWeight(hit.Label, fontSize, gfx.WeightMedium)
							room := hit.Bounds.Width - 2*padding
							if need > room+0.01 {
								t.Errorf("%s button %q is too narrow: bounds width %.2f leaves %.2fpx content room, label needs %.2fpx",
									name, hit.Label, hit.Bounds.Width, room, need)
							}
							if hit.Bounds.X < state.ai.panel.rect.X || hit.Bounds.X+hit.Bounds.Width > state.ai.panel.rect.X+state.ai.panel.rect.Width+0.01 {
								t.Errorf("%s button %+v overflows AI panel %+v", name, hit.Bounds, state.ai.panel.rect)
							}
						}
						checkFits("decline", decline)
						checkFits("approve", approve)
						if decline.Bounds.X+decline.Bounds.Width > approve.Bounds.X+0.01 {
							t.Errorf("decline %+v overlaps approve %+v", decline.Bounds, approve.Bounds)
						}
					})
				}
			}
		}
	}
}
