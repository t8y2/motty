package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// A Docker daemon that is not running answers with its whole error: the socket
// it tried and the system's reason, longer than the window is wide. The empty
// table shows it wrapped inside the window, once, instead of on one line that
// ran past both edges while the line under the table repeated it (#1825).
func TestRemoteNativeWindowWrapsAReadFailureInsideTheEmptyTable(t *testing.T) {
	const daemonDown = "failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine; " +
		"check if the path is correct and if the daemon is running: open //./pipe/dockerDesktopLinuxEngine: " +
		"The system cannot find the file specified."
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.mu.Lock()
		fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
			if strings.Contains(command, "docker ps -a") {
				return []byte(daemonDown + "\n"), errors.New("exit status 1")
			}
			return server.run(ctx, command, limit)
		}
		fake.mu.Unlock()
		state.options.OpenContentWindow = application.OpenContentWindow
		state.Click(hitRemoteToolsOpen)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading })
		if !w.ui.remote.failed || w.ui.remote.noDocker {
			t.Fatalf("a daemon that is not running read as failed=%v noDocker=%v", w.ui.remote.failed, w.ui.remote.noDocker)
		}

		size := gfx.Size{Width: 1000, Height: 700}
		var canvas gfx.Canvas
		w.paint(&canvas, size)
		var lines []gfx.Text
		for _, text := range canvas.Texts() {
			if text.Value != "" && strings.Contains(daemonDown, strings.TrimSpace(text.Value)) || strings.Contains(text.Value, "docker API") {
				lines = append(lines, text)
			}
		}
		if len(lines) < 2 {
			t.Fatalf("the failure was not wrapped: %+v", lines)
		}
		shown := 0
		for _, line := range lines {
			if line.Bounds.X < 0 || line.Bounds.X+line.Bounds.Width > size.Width {
				t.Fatalf("a line of the failure runs past the window: %q at %+v", line.Value, line.Bounds)
			}
			if strings.Contains(line.Value, "docker API") {
				shown++
			}
		}
		if shown != 1 {
			t.Fatalf("the failure is shown %d times", shown)
		}
	})
}
