package workbench

import (
	"errors"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/style"
)

// The failure card's footer holds the retry countdown and up to five actions.
// At fractional display scaling (125% on Windows) the measured labels are a
// little wider, and the old single row shrank every button to fit, which cut
// the labels off. Each button must keep the width its label needs; when the
// card is too narrow the buttons wrap instead (#3772).
func TestConnectionFailureFooterKeepsEveryButtonLabelWhole(t *testing.T) {
	for _, test := range []struct {
		name      string
		width     int
		scale     float64
		reconnect bool
	}{
		{"reconnect at 125%", 1000, 1.25, true},
		{"narrow card wraps buttons", 460, 1.25, true},
		{"plain failure", 1000, 1.0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.setLanguage(i18n.Chinese)
			fake := connect(t, state, world)
			fake.set(func(s *sshconn.Status) {
				s.Phase = sshconn.PhaseFailed
				s.Err = errors.New("connect to 192.168.138.253:22: dial tcp 192.168.138.253:22: i/o timeout")
			})
			state.Wake()
			session := &state.sessions[0]
			session.conn = &timingTestConnection{fakeConn: fake, values: []sshconn.ConnectTiming{{Stage: sshconn.ConnectTCP, Elapsed: 100 * time.Millisecond}}}
			if test.reconnect {
				session.reconnectPending = true
				session.reconnectAttempt = 5
				session.reconnectDue = state.now() + 1500*time.Millisecond
				session.reconnectText = ""
			}
			state.Wake()
			var invalidator app.Invalidator
			view, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Motty", Width: test.width, Height: 700, Tree: Tree(),
				Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
				Invalidator: &invalidator,
			}), nil, headless.Options{Scale: test.scale})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			if err := view.Driver().Pump(); err != nil {
				t.Fatal(err)
			}
			snap := view.Snapshot()
			_, padding, _, _ := style.ButtonGeometry(state.theme.Metrics, style.SizeSmall)
			actions := []struct {
				id    gfx.ID
				label string
			}{
				{hitConnectionTimings, state.messages.ConnectionTimings.Title},
				{hitConnLog, state.messages.ConnShowLog},
				{hitConnExport, state.messages.ConnExportLog},
				{hitConnClose, state.messages.ConnClose},
				{hitConnCancelReconnect, state.messages.ConnCancelReconnect},
			}
			if !test.reconnect {
				actions = []struct {
					id    gfx.ID
					label string
				}{
					{hitConnectionTimings, state.messages.ConnectionTimings.Title},
					{hitConnLog, state.messages.ConnShowLog},
					{hitConnClose, state.messages.ConnClose},
				}
			}
			for _, action := range actions {
				var hit gfx.Hit
				for _, candidate := range snap.Hits {
					if candidate.ID == action.id && candidate.Label == action.label &&
						(hit.ID.IsZero() || candidate.Bounds.Width*candidate.Bounds.Height > hit.Bounds.Width*hit.Bounds.Height) {
						hit = candidate
					}
				}
				if hit.ID.IsZero() {
					t.Fatalf("footer button %q was not painted", action.label)
				}
				natural := float32(0)
				for index, text := range snap.Texts {
					if text.Value != action.label {
						continue
					}
					if text.Bounds.X+text.Bounds.Width <= hit.Bounds.X || text.Bounds.X >= hit.Bounds.X+hit.Bounds.Width {
						continue
					}
					if text.Bounds.Y+text.Bounds.Height <= hit.Bounds.Y || text.Bounds.Y >= hit.Bounds.Y+hit.Bounds.Height {
						continue
					}
					if index < len(snap.TextWidths) {
						natural = max(natural, snap.TextWidths[index])
					}
				}
				if natural == 0 {
					t.Fatalf("footer button %q painted no label", action.label)
				}
				if need := natural + 2*padding; hit.Bounds.Width+0.5 < need {
					t.Errorf("footer button %q is %v wide but its label needs %v (%v text + 2*%v padding)", action.label, hit.Bounds.Width, need, natural, padding)
				}
			}
		})
	}
}
