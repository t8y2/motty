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
)

func TestRemoteLogOpenCloseStopsSSHStream(t *testing.T) {
	stopped := make(chan struct{})
	state, _, fake, _ := liveSession(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing active session")
	}
	if session.isADBLogcatHost() || !session.host.isSSH() {
		t.Fatal("fixture is not an ordinary SSH host")
	}
	path := remoteLogPath{Name: "App log", Path: "/var/log/app.log"}
	state.hosts[state.hostIndex(session.HostID)].RemoteLogPaths = []remoteLogPath{path}
	fake.streamCommand = func(ctx context.Context, _ string, _ int, _ func([]byte) bool) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	if !state.clickRemoteLogs(hitServerLogs) || session.remoteLogs == nil {
		t.Fatal("opening remote logs did not create a view")
	}
	view := session.remoteLogs
	if view.logcat != nil {
		t.Fatal("ordinary SSH logs initialized the ADB logcat view")
	}
	state.followRemoteLog(session, view, path)
	if view.selected != path || view.cancel == nil {
		t.Fatal("opening an SSH log path did not start its stream")
	}
	state.closeRemoteLogs(session)
	if session.remoteLogs != nil {
		t.Fatal("closing remote logs retained its view")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("closing remote logs did not stop the SSH stream")
	}
}

// TestRemoteLogAutoScrollPauseStaysOffAfterScrollingToEnd guards the explicit
// pause: the switch stays off when the user scrolls back to the newest line or
// when more lines arrive, until the switch (or End) asks for the tail again.
func TestRemoteLogAutoScrollPauseStaysOffAfterScrollingToEnd(t *testing.T) {
	state, session, view, controller := openRemoteLogFollowProbe(t)
	defer view.Close()
	defer controller.close()
	rv := session.remoteLogs

	controller.send(t, 0, 100)
	controller.wait(t, state, session, view, 100)
	if !rv.follow || !rv.scroll.AtEnd() {
		t.Fatalf("initial view did not follow the tail: follow=%v atEnd=%v", rv.follow, rv.scroll.AtEnd())
	}

	clickRemoteLogAutoScroll(t, state, view)
	if rv.follow || remoteLogAutoScrollChecked(t, view) {
		t.Fatal("auto-scroll switch did not pause following")
	}
	paused := rv.scroll.Offset

	controller.send(t, 100, 200)
	controller.wait(t, state, session, view, 200)
	if rv.follow || rv.scroll.Offset != paused {
		t.Fatalf("new lines moved a paused log: follow=%v offset=%g paused=%g", rv.follow, rv.scroll.Offset, paused)
	}

	// Scrolling back to the newest line must not turn auto-scroll on again:
	// the explicit pause stays until the switch or End asks for the tail.
	output := remoteLogOutputRect(t, view)
	if err := view.Scroll(gfx.ScrollEvent{
		X: output.X + output.Width/2, Y: output.Y + output.Height/2, DeltaY: 1e6,
	}); err != nil {
		t.Fatal(err)
	}
	paintRemoteLogs(t, state, view)
	if rv.follow || remoteLogAutoScrollChecked(t, view) {
		t.Fatal("scrolling to the end re-enabled a paused auto-scroll")
	}
	atEnd := rv.scroll.Offset

	controller.send(t, 200, 250)
	controller.wait(t, state, session, view, 250)
	if rv.follow || rv.scroll.Offset != atEnd {
		t.Fatalf("streaming re-enabled auto-scroll after reaching the end: follow=%v offset=%g atEnd=%g", rv.follow, rv.scroll.Offset, atEnd)
	}

	clickRemoteLogAutoScroll(t, state, view)
	if !rv.follow || !remoteLogAutoScrollChecked(t, view) {
		t.Fatal("auto-scroll switch did not resume following")
	}
	if !rv.scroll.AtEnd() {
		t.Fatalf("resuming auto-scroll did not return to the tail: offset=%g max=%g", rv.scroll.Offset, rv.scroll.Max())
	}
}

// TestRemoteLogScrollingUpPausesAutoScroll keeps the old behavior: a wheel
// gesture away from the tail pauses a following log and turns its switch off.
func TestRemoteLogScrollingUpPausesAutoScroll(t *testing.T) {
	state, session, view, controller := openRemoteLogFollowProbe(t)
	defer view.Close()
	defer controller.close()
	rv := session.remoteLogs

	controller.send(t, 0, 100)
	controller.wait(t, state, session, view, 100)
	if !rv.follow {
		t.Fatal("initial view is not following")
	}

	output := remoteLogOutputRect(t, view)
	if err := view.Scroll(gfx.ScrollEvent{
		X: output.X + output.Width/2, Y: output.Y + output.Height/2, DeltaY: -600,
	}); err != nil {
		t.Fatal(err)
	}
	paintRemoteLogs(t, state, view)
	if rv.follow || remoteLogAutoScrollChecked(t, view) {
		t.Fatal("scrolling up did not pause auto-scroll")
	}
	paused := rv.scroll.Offset

	controller.send(t, 100, 200)
	controller.wait(t, state, session, view, 200)
	if rv.follow || rv.scroll.Offset != paused {
		t.Fatalf("new lines moved a log paused by scrolling: follow=%v offset=%g paused=%g", rv.follow, rv.scroll.Offset, paused)
	}
}

type remoteLogFollowProbe struct {
	more chan [2]int
	stop chan struct{}
}

func (controller *remoteLogFollowProbe) send(t *testing.T, from, to int) {
	t.Helper()
	select {
	case controller.more <- [2]int{from, to}:
	case <-time.After(2 * time.Second):
		t.Fatalf("stream did not take lines %d..%d", from, to)
	}
}

func (controller *remoteLogFollowProbe) close() { close(controller.stop) }

func (controller *remoteLogFollowProbe) wait(t *testing.T, state *State, session *Session, view *headless.Session, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(session.remoteLogs.snapshot.lines) < want && time.Now().Before(deadline) {
		state.Wake()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if got := len(session.remoteLogs.snapshot.lines); got < want {
		t.Fatalf("stream reached %d lines, want %d", got, want)
	}
	paintRemoteLogs(t, state, view)
}

func openRemoteLogFollowProbe(t *testing.T) (*State, *Session, *headless.Session, *remoteLogFollowProbe) {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	path := remoteLogPath{Name: "App log", Path: "/var/log/app.log"}
	state.hosts[state.hostIndex(session.HostID)].RemoteLogPaths = []remoteLogPath{path}
	controller := &remoteLogFollowProbe{more: make(chan [2]int), stop: make(chan struct{})}
	fake.streamCommand = func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		line([]byte("\n"))
		for {
			select {
			case lines := <-controller.more:
				for i := lines[0]; i < lines[1]; i++ {
					line(fmt.Appendf(nil, "INFO row-%05d %s\n", i, strings.Repeat("x", 300)))
				}
			case <-controller.stop:
				return context.Canceled
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Server logs", Width: 960, Height: 620, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(state.messages.RemoteLogs.Title); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(path.Name + " " + path.Path); err != nil {
		t.Fatal(err)
	}
	return state, session, view, controller
}

func paintRemoteLogs(t *testing.T, state *State, view *headless.Session) {
	t.Helper()
	state.Wake()
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
}

func clickRemoteLogAutoScroll(t *testing.T, state *State, view *headless.Session) {
	t.Helper()
	hit := remoteLogAutoScrollHit(t, view)
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	paintRemoteLogs(t, state, view)
}

func remoteLogAutoScrollChecked(t *testing.T, view *headless.Session) bool {
	t.Helper()
	return remoteLogAutoScrollHit(t, view).Checked
}

func remoteLogAutoScrollHit(t *testing.T, view *headless.Session) gfx.Hit {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitRemoteLogAutoScroll {
			return hit
		}
	}
	t.Fatal("auto-scroll switch is not on the page")
	return gfx.Hit{}
}

func remoteLogOutputRect(t *testing.T, view *headless.Session) gfx.Rect {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitRemoteLogOutput {
			return hit.Bounds
		}
	}
	t.Fatal("log output is not on the page")
	return gfx.Rect{}
}
