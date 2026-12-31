package workbench

import (
	"math"
	"strings"
	"testing"

	"motty/internal/i18n"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
)

func hostGroupDeleteRadioCircle(t *testing.T, canvas *gfx.Canvas, hit gfx.Hit, diameter float32) gfx.Rect {
	t.Helper()
	var found gfx.Rect
	matches := 0
	for _, rect := range canvas.Rectangles() {
		if rect.Layer != dialogLayer {
			continue
		}
		if math.Abs(float64(rect.Bounds.Width-diameter)) > 0.5 || math.Abs(float64(rect.Bounds.Height-diameter)) > 0.5 {
			continue
		}
		if rect.Radius < diameter/2-0.5 || !rectContains(hit.Bounds, rect.Bounds) {
			continue
		}
		found = rect.Bounds
		matches++
	}
	if matches != 1 {
		t.Fatalf("radio %q hit %v matched %d circles of diameter %v", hit.Label, hit.Bounds, matches, diameter)
	}
	return found
}

func hostGroupDeleteRadioLabel(t *testing.T, canvas *gfx.Canvas, hit gfx.Hit, label string) gfx.Text {
	t.Helper()
	for _, text := range canvas.Texts() {
		if text.Layer == dialogLayer && text.Value == label && rectContains(hit.Bounds, text.Bounds) {
			return text
		}
	}
	t.Fatalf("radio label %q not found inside %v", label, hit.Bounds)
	return gfx.Text{}
}

func TestHostGroupDeleteDialogCentersLeftAlignedRadios(t *testing.T) {
	viewport := gfx.Rect{Width: 1280, Height: 800}
	cases := []struct {
		name      string
		lang      i18n.Language
		groupPath string
		notice    string
		longLabel bool
	}{
		{
			name:      "zh-default",
			lang:      i18n.Chinese,
			groupPath: "Organization/Engineering/Platform/Prod",
		},
		{
			name:      "en-default",
			lang:      i18n.English,
			groupPath: "Organization/Engineering/Platform/Prod",
		},
		{
			name:      "en-with-error",
			lang:      i18n.English,
			groupPath: "Organization/Engineering/Platform/Prod",
			notice:    "Cannot move host web-01 into the parent group because another host already uses that name.",
		},
		{
			name:      "en-long-parent",
			lang:      i18n.English,
			groupPath: strings.Repeat("VeryLongSegmentName/", 4) + "Leaf",
			longLabel: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.setLanguage(tc.lang)
			state.hosts = []Host{
				{ID: 1, CatalogID: "host_one", Label: "web-01", Address: "10.0.0.1", User: "root", Port: 22, Group: tc.groupPath},
			}
			state.nextHostID = 2
			state.hosts[0].normalizeEndpoint()
			state.hosts[0].finish()
			state.hostDataChanged()

			state.openHostGroupActions(tc.groupPath, gfx.Point{X: 120, Y: 80})
			state.chooseHostGroupAction(hitGroupDelete)
			state.dialogError = tc.notice
			if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupDelete {
				t.Fatalf("delete dialog did not open: modal=%d op=%d", state.modal, state.groupActions.op)
			}

			canvas, _ := paintAt(state, gfx.Size{Width: viewport.Width, Height: viewport.Height})
			parentHit, ok := hitByID(canvas, hitGroupDeleteParent)
			if !ok {
				t.Fatalf("parent radio hit not found")
			}
			ungroupHit, ok := hitByID(canvas, hitGroupDeleteUngroup)
			if !ok {
				t.Fatalf("ungroup radio hit not found")
			}

			theme := state.Theme()
			rowHeight := theme.Metrics.ControlHeight
			for _, hit := range []gfx.Hit{parentHit, ungroupHit} {
				if math.Abs(float64(hit.Bounds.Height-rowHeight)) > 0.5 {
					t.Errorf("radio %q height = %v, want the standard control height %v", hit.Label, hit.Bounds.Height, rowHeight)
				}
			}

			const radioGap = 12 // Viva's default RadioGroup gap.
			gap := ungroupHit.Bounds.Y - parentHit.Bounds.Bottom()
			if math.Abs(float64(gap-radioGap)) > 0.5 {
				t.Errorf("radio gap = %v, want %v", gap, radioGap)
			}
			probe := dialogContentRect(canvas, theme, viewport, 480, "", 0)
			bodyHeight := 2*rowHeight + radioGap
			if tc.notice != "" {
				var scratch [8]string
				lines := canvas.WrapLines(scratch[:0], tc.notice, metrics.FontSizeS, gfx.WeightMedium, max(probe.Body.Width, 1), math.MaxInt32)
				bodyHeight += float32(len(lines))*groupDeleteNoticeLine + groupDeleteNoticeGap
			}
			description := elide(canvas, tc.groupPath, theme.Metrics.FontSizeM, gfx.WeightRegular, probe.Header.Width)
			layout := dialogContentRect(canvas, theme, viewport, 480, description, bodyHeight)
			body := layout.Body

			if !rectContains(body, parentHit.Bounds) {
				t.Errorf("parent radio hit %v overflows dialog body %v", parentHit.Bounds, body)
			}
			if !rectContains(body, ungroupHit.Bounds) {
				t.Errorf("ungroup radio hit %v overflows dialog body %v", ungroupHit.Bounds, body)
			}

			diameter := style.RadioDiameter * rowHeight / 32
			parentCircle := hostGroupDeleteRadioCircle(t, canvas, parentHit, diameter)
			ungroupCircle := hostGroupDeleteRadioCircle(t, canvas, ungroupHit, diameter)
			if math.Abs(float64(parentCircle.X-ungroupCircle.X)) > 0.5 {
				t.Errorf("radio circles not left-aligned: parent X=%v, ungroup X=%v", parentCircle.X, ungroupCircle.X)
			}

			choices := state.groupDeleteChoices()
			ungroupLabel := hostGroupDeleteRadioLabel(t, canvas, ungroupHit, choices[1])
			var parentLabel gfx.Text
			if tc.longLabel {
				found := false
				for _, text := range canvas.Texts() {
					if text.Layer == dialogLayer && rectContains(parentHit.Bounds, text.Bounds) && strings.HasSuffix(text.Value, "…") {
						parentLabel = text
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected long parent radio label to be truncated with ellipsis inside %v", parentHit.Bounds)
				}
			} else {
				parentLabel = hostGroupDeleteRadioLabel(t, canvas, parentHit, choices[0])
			}

			if math.Abs(float64(parentLabel.Bounds.X-ungroupLabel.Bounds.X)) > 0.5 {
				t.Errorf("radio labels not left-aligned: parent X=%v, ungroup X=%v", parentLabel.Bounds.X, ungroupLabel.Bounds.X)
			}

			if !tc.longLabel {
				// The option block spans from the shared circle edge to the widest label's right edge.
				blockLeft := min(parentCircle.X, ungroupCircle.X)
				blockRight := max(parentLabel.Bounds.X+parentLabel.Bounds.Width, ungroupLabel.Bounds.X+ungroupLabel.Bounds.Width)
				blockCenter := (blockLeft + blockRight) / 2
				bodyCenter := body.X + body.Width/2
				if math.Abs(float64(blockCenter-bodyCenter)) > 1.5 {
					t.Errorf("radio block [%v, %v] center=%v is not centered in body [%v, %v] center=%v",
						blockLeft, blockRight, blockCenter, body.X, body.X+body.Width, bodyCenter)
				}
			}

			if tc.notice != "" {
				foundNotice := false
				for _, text := range canvas.Texts() {
					if text.Layer == dialogLayer && text.Bounds.Y < parentHit.Bounds.Y && strings.HasPrefix(tc.notice, strings.TrimSpace(text.Value)) && len(strings.TrimSpace(text.Value)) > 0 {
						if math.Abs(float64(text.Bounds.X-body.X)) > 1.0 {
							t.Errorf("dialog error line %q X=%v, want left-aligned at body X=%v", text.Value, text.Bounds.X, body.X)
						}
						foundNotice = true
						break
					}
				}
				if !foundNotice {
					t.Errorf("dialog error text not found above radio options")
				}
			}
		})
	}
}

func TestHostGroupDeleteDialogRadioSelectionToggles(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_one", Label: "web-01", Address: "10.0.0.1", User: "root", Port: 22, Group: "Team/Prod"},
	}
	state.nextHostID = 2
	state.hosts[0].normalizeEndpoint()
	state.hosts[0].finish()
	state.hostDataChanged()

	state.openHostGroupActions("Team/Prod", gfx.Point{X: 120, Y: 80})
	state.chooseHostGroupAction(hitGroupDelete)
	canvas, _ := paintAt(state, gfx.Size{Width: 1280, Height: 800})
	parentHit, ok := hitByID(canvas, hitGroupDeleteParent)
	if !ok || !parentHit.Checked {
		t.Fatalf("expected parent radio initially checked: hit=%+v ok=%v", parentHit, ok)
	}
	ungroupHit, ok := hitByID(canvas, hitGroupDeleteUngroup)
	if !ok || ungroupHit.Checked {
		t.Fatalf("expected ungroup radio initially unchecked: hit=%+v ok=%v", ungroupHit, ok)
	}

	choices := state.groupDeleteChoices()
	clickPageLabelIn(t, state, gfx.Size{Width: 1280, Height: 800}, gfx.RoleRadio, choices[1])
	if !state.groupActions.ungroup {
		t.Fatalf("clicking ungroup radio did not select ungroup")
	}
	canvas, _ = paintAt(state, gfx.Size{Width: 1280, Height: 800})
	ungroupHit, _ = hitByID(canvas, hitGroupDeleteUngroup)
	if !ungroupHit.Checked {
		t.Fatalf("expected ungroup radio checked after click: %+v", ungroupHit)
	}

	clickPageLabelIn(t, state, gfx.Size{Width: 1280, Height: 800}, gfx.RoleRadio, choices[0])
	if state.groupActions.ungroup {
		t.Fatalf("clicking parent radio did not select parent")
	}
}
