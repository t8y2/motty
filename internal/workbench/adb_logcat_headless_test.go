//go:build darwin || linux || windows

package workbench

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/adb"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

func TestBorderlessADBLogcatOpenCloseAndReopen(t *testing.T) {
	started := make(chan struct{}, 2)
	stopped := make(chan struct{}, 2)
	state, _, fake, _ := liveSession(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing active session")
	}
	session.host.Protocol = protocolADB
	session.host.Address = "192.168.1.8:5555"
	session.conn = &fakeADBLogcatConn{
		fakeConn: fake,
		streamFn: func(ctx context.Context, _ adb.LogcatOptions, _ int, onStart func(), _ func([]byte) bool) error {
			if onStart != nil {
				onStart()
			}
			started <- struct{}{}
			<-ctx.Done()
			stopped <- struct{}{}
			return ctx.Err()
		},
	}
	state.setBorderless(true)
	if !state.borderlessActive() {
		t.Fatal("borderless mode did not activate for the terminal workspace")
	}
	t.Cleanup(func() { state.closeRemoteLogs(session) })

	for cycle := range 2 {
		if !state.clickRemoteLogs(hitServerLogs) {
			t.Fatal("Logcat toolbar action was not handled")
		}
		view := session.remoteLogs
		if view == nil || view.logcat == nil || !view.borderless {
			t.Fatal("opening Logcat did not create a borderless log view")
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("Logcat stream %d did not start", cycle+1)
		}
		state.closeRemoteLogs(session)
		if session.remoteLogs != nil {
			t.Fatal("closing Logcat retained its view")
		}
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatalf("closing Logcat did not stop stream %d", cycle+1)
		}
	}
}

func TestADBLogcatPanelHeadlessLayoutAndControls(t *testing.T) {
	var clearCount atomic.Int32
	state, _, fake, _ := liveSession(t)
	conn := &fakeADBLogcatConn{
		fakeConn: fake,
		streamFn: func(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
			if onStart != nil {
				onStart()
			}
			onLine([]byte("12-24 20:45:01.100  1000  1001 I DemoTag: hello logcat\n"))
			onLine([]byte("12-24 20:45:01.200  1000  1001 E AndroidRuntime: FATAL EXCEPTION: main\n"))
			<-ctx.Done()
			return ctx.Err()
		},
		clearFn: func(ctx context.Context, buffer adb.LogcatBuffer) error {
			clearCount.Add(1)
			return nil
		},
	}

	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing active session")
	}
	session.host.Protocol = protocolADB
	session.host.Address = "192.168.1.8:5555"
	session.conn = conn
	session.phase = sshconn.PhaseConnected

	var tools [maxBarTools]barTool
	foundLogcat := false
	for _, tool := range state.activeTerminalTools(session, &tools) {
		if tool.id == hitServerLogs && tool.hint == state.messages.RemoteLogs.LogcatTitle {
			foundLogcat = true
		}
		if tool.id == hitConnExport || tool.id == hitLogcatExport {
			t.Fatal("ADB navigation should only offer Logcat, not export")
		}
	}
	if !foundLogcat {
		t.Fatal("ADB toolbar missing Logcat")
	}
	if state.terminalToolbarOffers(session, hitConnExport) {
		t.Fatal("ADB dock offers connection log export")
	}
	state.clickRemoteLogs(hitServerLogs)
	t.Cleanup(func() { state.closeRemoteLogs(session) })
	waitForCondition(t, 2*time.Second, func() bool {
		if session.remoteLogs == nil || session.remoteLogs.buffer == nil {
			return false
		}
		session.remoteLogs.buffer.snapshot(&session.remoteLogs.snapshot)
		return len(session.remoteLogs.snapshot.lines) == 2
	}, "headless logcat lines")

	view := openSFTPColumnPreview(t, state)
	snap := view.Snapshot()

	// Verify all ADB logcat controls render and SSH-only controls (sudo) do not.
	for _, want := range []struct {
		name string
		id   gfx.ID
	}{
		{"buffer", hitLogcatBuffer},
		{"level", hitLogcatLevel},
		{"tag", hitLogcatTag},
		{"process", hitLogcatProcess},
		{"process-apply", hitLogcatProcessApply},
		{"search", hitLogcatSearch},
		{"pause", hitLogcatPause},
		{"clear", hitLogcatClear},
		{"copy", hitLogcatCopy},
		{"export", hitLogcatExport},
		{"output", hitRemoteLogOutput},
		{"auto-scroll", hitRemoteLogAutoScroll},
	} {
		if _, ok := hitByIDSnapshot(snap.Hits, want.id); !ok {
			t.Errorf("expected ADB logcat hit %q to be visible", want.name)
		}
	}
	if _, ok := hitByIDSnapshot(snap.Hits, hitRemoteLogSudo); ok {
		t.Fatal("ADB logcat panel must not show SSH sudo button")
	}

	// Reaching the bottom must not opt back into following new lines.
	logs := session.remoteLogs
	for range 100 {
		logs.buffer.append([]byte("scroll test"))
	}
	toggle := func() {
		t.Helper()
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitRemoteLogAutoScroll)
		if !ok {
			t.Fatal("missing auto-scroll switch")
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	toggle()
	if logs.follow || logs.scroll.Max() <= 0 {
		t.Fatal("expected scrollable output with follow disabled")
	}
	for _, offset := range []float32{0, logs.scroll.Max()} {
		logs.scroll.ScrollTo(offset)
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if logs.follow {
			t.Fatal("scrolling to bottom re-enabled following")
		}
	}
	for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyPageDown, gfx.KeyHome, gfx.KeyEnd} {
		logs.keyLogOutput(gfx.KeyEvent{Key: key})
		if logs.follow {
			t.Fatalf("key %v re-enabled following", key)
		}
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !logs.scroll.AtEnd() {
		t.Fatal("End did not reach the bottom")
	}
	previous := logs.scroll.Offset
	logs.buffer.append([]byte("new line"))
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if logs.follow || logs.scroll.Offset != previous || logs.scroll.AtEnd() {
		t.Fatal("new line moved detached viewport")
	}
	toggle()
	if !logs.follow || !logs.scroll.AtEnd() {
		t.Fatal("explicitly enabling follow did not reach bottom")
	}

	// Clicking Pause toggles pause state cleanly through the UI button.
	pauseHit, ok := hitByIDSnapshot(snap.Hits, hitLogcatPause)
	if !ok {
		t.Fatal("pause button missing")
	}
	if err := view.Click(pauseHit.Bounds.X+pauseHit.Bounds.Width/2, pauseHit.Bounds.Y+pauseHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !session.remoteLogs.logcat.paused.Load() {
		t.Fatal("clicking pause button did not pause logcat capture")
	}

	// Clearing device logs requires an explicit confirmation. Cancel never
	// changes the active capture or invokes adb.
	click := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("missing hit %v", id)
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	capture := logs.buffer
	click(hitLogcatClear)
	if state.modal != modalForm || logs.logcat.clearing || clearCount.Load() != 0 {
		t.Fatal("clear ran before confirmation")
	}
	if view.Snapshot().Focused != hitFormCancel || !view.HasText(session.host.Address) ||
		!view.HasText(state.logcatBufferLabel(adb.LogcatBufferDefault)) {
		t.Fatalf("clear confirmation must identify the device and buffer and focus Cancel: %q", view.Texts())
	}
	click(hitFormCancel)
	if state.modal != modalNone || logs.logcat.clearing || clearCount.Load() != 0 ||
		!logs.logcat.paused.Load() || logs.buffer != capture {
		t.Fatal("canceling the clear changed the paused capture")
	}

	click(hitLogcatClear)
	click(hitFormSubmit)
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return clearCount.Load() == 1 && !logs.logcat.clearing
	}, "confirmed clear")
	if !logs.logcat.paused.Load() || logs.buffer != nil || state.logcatEmptyStateLabel(logs) != "" {
		t.Fatal("clear should discard logs and leave paused capture stopped")
	}

	// Narrow window width (< 760px) wraps toolbar to 2 rows without dropping controls.
	if err := view.Resize(640, 700); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	narrowSnap := view.Snapshot()
	for _, want := range []gfx.ID{hitLogcatBuffer, hitLogcatLevel, hitLogcatTag, hitLogcatProcess, hitLogcatSearch, hitRemoteLogAutoScroll} {
		if _, ok := hitByIDSnapshot(narrowSnap.Hits, want); !ok {
			t.Errorf("narrow layout dropped hit %v", want)
		}
	}
}
