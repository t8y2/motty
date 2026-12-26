package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

func TestRemoteContainerPanelLabelsFit(t *testing.T) {
	state, _, _, _ := liveSession(t)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	setup := func(s *State) {
		s.modal = modalRemoteTools
		s.remote = remoteToolsView{
			session: source.ID, mode: remoteModeContainers, tab: remoteContainers,
			collectedAt: time.Unix(100, 0),
			containers: []remotetools.Container{
				{ID: "abc123456789", Name: "web", State: "running"},
				{ID: "def123456789", Name: "db", State: "exited"},
				{ID: "123456789abc", Name: "api", State: "restarting"},
				{ID: "23456789abcd", Name: "worker", State: "paused"},
				{ID: "3456789abcde", Name: "cache", State: "dead"},
			},
		}
		s.rebuildRemoteRows()
	}
	for _, language := range []i18n.Language{i18n.Russian, i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		t.Run(language.String(), func(t *testing.T) {
			state.setLanguage(language)
			setup(state)
			m := state.messages.Tools
			size := gfx.Size{Width: 1040, Height: 720}
			check := func(canvas *gfx.Canvas, labels ...string) {
				t.Helper()
				for _, label := range labels {
					found := false
					for _, text := range canvas.Texts() {
						if text.Value != label {
							continue
						}
						found = true
						width := canvas.TextWidthStyle(label, text.Style)
						if width > text.Bounds.Width+1 || text.Bounds.X < 0 || text.Bounds.X+width > size.Width+1 {
							t.Errorf("%q needs %.1f px, painted in %+v", label, width, text.Bounds)
						}
					}
					if !found {
						t.Errorf("missing full label %q", label)
					}
				}
			}
			var modal gfx.Canvas
			state.Paint(&modal, size)
			check(&modal, m.RemoteAutoRefresh, m.RemoteFilterRunning, m.RemoteFilterStopped)
			actions, count := state.remoteToolActions()
			if language == i18n.Russian {
				check(&modal, m.RemoteColStatus, m.RemoteStateRunning, m.RemoteStateExited,
					m.RemoteStateRestarting, m.RemoteStatePaused, m.RemoteStateDead)
			}
			inset := (size.Width-min(remoteToolsModalWidth, size.Width-32))/2 + state.Theme().Metrics.PadSurface
			for _, action := range actions[:count] {
				check(&modal, action.Label)
				hit, ok := hitByLabel(&modal, action.Label)
				b := hit.Bounds
				if !ok || b.Width <= 0 || b.X < inset || b.X+b.Width > size.Width-inset || b.Y < 0 || b.Y+b.Height > size.Height {
					t.Errorf("button %q outside dialog content: %+v", action.Label, b)
				}
			}
			all, ok := modal.HitBounds(state.remoteSelectAllID())
			name, named := modal.HitBounds(state.remote.tableHeaderCells[0].ID)
			if !ok || !named || all.X+all.Width > name.X {
				t.Errorf("select all and name must have separate targets: %+v, %+v", all, name)
			}

			w := &remoteToolsWindow{owner: state, connection: source.conn, mode: remoteModeContainers}
			w.session.ID = source.ID
			w.bind(state, source)
			w.ui.remoteWindow = w
			w.syncWindow()
			setup(&w.ui)
			w.ui.remote.checkedKeys = map[string]bool{w.ui.remote.rows[0].key: true}
			var window gfx.Canvas
			w.paint(&window, size)
			check(&window, m.RemoteAutoRefresh, m.RemoteClearSelection, m.RemoteStart, m.RemoteStop, m.RemoteRestart, m.RemoteRemove)
		})
	}
}
