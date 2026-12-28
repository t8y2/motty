package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestContainerMenuCopiesIDAndName(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openRemoteToolsWindowTab(source, remoteContainers, true)
		w := state.remoteWindows[0]
		view := &w.ui.remote
		host.until(t, func() bool { return !view.loading })
		size := gfx.Size{Width: 1700, Height: 950}
		var initial gfx.Canvas
		w.paint(&initial, size)
		selectRemoteToolsWindowRow(w, 0)
		container, ok := w.ui.selectedContainer()
		if !ok {
			t.Fatal("first container row is missing")
		}
		var copied string
		state.options.SetClipboardText = func(value string) error {
			copied = value
			return nil
		}
		for _, tc := range []struct{ label, want string }{
			{state.messages.Tools.RemoteContainerCopyID, container.ID},
			{state.messages.Tools.RemoteContainerCopyName, container.Name},
		} {
			view.menuRow, view.rowMenuOpen = 0, true
			view.rowMenuAt = gfx.Point{X: 420, Y: 220}
			var canvas gfx.Canvas
			w.paint(&canvas, size)
			clickPageControl(t, w, &canvas, tc.label, gfx.RoleMenuItem, size)
			if copied != tc.want || copied == "" {
				t.Fatalf("%s copied %q, want %q", tc.label, copied, tc.want)
			}
		}
	})
}
