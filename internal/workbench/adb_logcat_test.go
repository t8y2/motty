package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/adb"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
)

type fakeADBLogcatConn struct {
	*fakeConn
	mu          sync.Mutex
	streamCalls []adb.LogcatOptions
	clearCalls  []adb.LogcatBuffer
	pidofCalls  []string
	streamFn    func(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error
	clearFn     func(ctx context.Context, buffer adb.LogcatBuffer) error
	pidofFn     func(ctx context.Context, pkg string) ([]int, error)
}

func (c *fakeADBLogcatConn) StreamLogcat(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
	c.mu.Lock()
	c.streamCalls = append(c.streamCalls, options)
	fn := c.streamFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, options, maxLineBytes, onStart, onLine)
	}
	if onStart != nil {
		onStart()
	}
	<-ctx.Done()
	return ctx.Err()
}

func (c *fakeADBLogcatConn) ClearLogcat(ctx context.Context, buffer adb.LogcatBuffer) error {
	c.mu.Lock()
	c.clearCalls = append(c.clearCalls, buffer)
	fn := c.clearFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, buffer)
	}
	return nil
}

func (c *fakeADBLogcatConn) ResolvePackagePIDs(ctx context.Context, pkg string) ([]int, error) {
	c.mu.Lock()
	c.pidofCalls = append(c.pidofCalls, pkg)
	fn := c.pidofFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, pkg)
	}
	return nil, adb.ErrProcessNotFound
}

func newTestADBSession(t *testing.T, address string, conn *fakeADBLogcatConn) (*State, *Session) {
	t.Helper()
	if conn != nil && conn.fakeConn == nil {
		conn.fakeConn = &fakeConn{}
	}
	state := newTestState(t, Options{Invalidate: func() {}})
	host := Host{
		ID:       42,
		Label:    "Pixel 8",
		Address:  address,
		Protocol: protocolADB,
	}
	session := Session{
		ID:     1,
		Title:  host.Label,
		HostID: host.ID,
		host:   host,
		conn:   conn,
		phase:  sshconn.PhaseConnected,
	}
	state.sessions = append(state.sessions, session)
	state.activeSessionID = session.ID
	return state, &state.sessions[0]
}

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool, description string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func TestParseLogcatThreadtime(t *testing.T) {
	t.Run("standard threadtime line", func(t *testing.T) {
		line := "12-24 20:45:01.123  1234  5678 I ActivityManager: Start proc 9012:com.example.app"
		meta, ok := parseLogcatThreadtime(line)
		if !ok {
			t.Fatal("expected parsed=true")
		}
		if meta.pid != 1234 || meta.tid != 5678 || meta.level != logcatLevelInfo || meta.tag != "ActivityManager" || meta.message != "Start proc 9012:com.example.app" {
			t.Fatalf("unexpected meta = %+v", meta)
		}
		if meta.critical {
			t.Fatal("normal info line must not be critical")
		}
	})

	t.Run("year prefix and microseconds and padded tag", func(t *testing.T) {
		line := "2026-12-24 20:45:01.123456 9012 9012 F DEBUG   : *** *** *** *** ***"
		meta, ok := parseLogcatThreadtime(line)
		if !ok {
			t.Fatal("expected parsed=true")
		}
		if meta.pid != 9012 || meta.level != logcatLevelFatal || meta.tag != "DEBUG" || !meta.critical {
			t.Fatalf("unexpected meta = %+v", meta)
		}
	})

	t.Run("tag with colon and empty message", func(t *testing.T) {
		meta, ok := parseLogcatThreadtime("12-24 20:45:01.123  100  200 W IPC:Service: slow call")
		if !ok || meta.tag != "IPC:Service" || meta.message != "slow call" || meta.level != logcatLevelWarn {
			t.Fatalf("unexpected meta = %+v, ok=%v", meta, ok)
		}
		meta, ok = parseLogcatThreadtime("12-24 20:45:01.123  100  200 D EmptyTag:")
		if !ok || meta.tag != "EmptyTag" || meta.message != "" {
			t.Fatalf("unexpected empty-msg meta = %+v, ok=%v", meta, ok)
		}
	})

	t.Run("assert level maps to fatal and banner resets", func(t *testing.T) {
		meta, ok := parseLogcatThreadtime("12-24 20:45:01.123  100  200 A AssertTag: impossible")
		if !ok || meta.level != logcatLevelFatal || !meta.critical {
			t.Fatalf("assert meta = %+v, ok=%v", meta, ok)
		}
		banner, ok := parseLogcatThreadtime("--------- beginning of crash")
		if ok || !banner.banner {
			t.Fatalf("banner = %+v, ok=%v", banner, ok)
		}
	})
}

func TestIsLogcatCriticalLine(t *testing.T) {
	criticalLines := []string{
		"12-24 20:45:01.456  9012  9012 E AndroidRuntime: FATAL EXCEPTION: main",
		"12-24 20:45:01.457  1234  1289 E ActivityManager: ANR in com.example.app (com.example.app/.MainActivity)",
		"12-24 20:45:01.458  9012  9012 F DEBUG   : *** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***",
		"12-24 20:45:01.459  9012  9012 F libc    : Fatal signal 11 (SIGSEGV), code 1 (SEGV_MAPERR)",
		"12-24 20:45:01.460  9012  9012 E DEBUG   : Abort message: 'JNI DETECTED ERROR IN APPLICATION: bad ref'",
		"12-24 20:45:01.461  9012  9012 E DEBUG   :       #00 pc 000000000001a2b4  /system/lib64/libc.so",
		"12-24 20:45:01.462  9012  9012 E art     : Check failed: x != nullptr",
	}
	for _, line := range criticalLines {
		meta, _ := parseLogcatThreadtime(line)
		if !meta.critical {
			t.Errorf("expected critical highlight for %q", line)
		}
	}
	normalLines := []string{
		"12-24 20:45:01.100  1234  5678 I ActivityManager: Displayed com.example.app/.MainActivity",
		"12-24 20:45:01.101  1234  5678 W OkHttp  : Retrying request",
		"12-24 20:45:01.102  1234  5678 E Network : HTTP 500 internal error",
	}
	for _, line := range normalLines {
		meta, _ := parseLogcatThreadtime(line)
		if meta.critical {
			t.Errorf("did not expect critical highlight for %q", line)
		}
	}
}

func TestLogcatTagFilterSemantics(t *testing.T) {
	amWarn, _ := parseLogcatThreadtime("12-24 20:45:01.000  100  100 W ActivityManager: slow")
	amInfo, _ := parseLogcatThreadtime("12-24 20:45:01.000  100  100 I ActivityManager: ok")
	okDebug, _ := parseLogcatThreadtime("12-24 20:45:01.000  100  100 D OkHttp: GET /api")
	chattyErr, _ := parseLogcatThreadtime("12-24 20:45:01.000  100  100 E Chatty: identical 5 lines")
	appInfo, _ := parseLogcatThreadtime("12-24 20:45:01.000  100  100 I MyApp.Net: connected")

	f := parseLogcatTagFilter("ActivityManager:W, OkHttp:D")
	if !f.matches(amWarn, logcatLevelVerbose) {
		t.Fatal("ActivityManager:W should match W")
	}
	if f.matches(amInfo, logcatLevelVerbose) {
		t.Fatal("ActivityManager:W should reject I")
	}
	if !f.matches(okDebug, logcatLevelVerbose) {
		t.Fatal("OkHttp:D should match D")
	}
	if f.matches(chattyErr, logcatLevelVerbose) {
		t.Fatal("unlisted tag should be excluded when positive tags are given")
	}

	for _, spec := range []string{"ActivityManager:W *:S", "*:S ActivityManager:W"} {
		filter := parseLogcatTagFilter(spec)
		if !filter.matches(amWarn, logcatLevelVerbose) || filter.matches(amInfo, logcatLevelVerbose) || filter.matches(chattyErr, logcatLevelVerbose) {
			t.Errorf("%q should only allow ActivityManager at W or higher", spec)
		}
	}
	if parseLogcatTagFilter("*:S").matches(chattyErr, logcatLevelVerbose) {
		t.Error("*:S should suppress all tags")
	}

	// Silent-only rule hides listed tag and leaves others governed by minLevel.
	silentOnly := parseLogcatTagFilter("Chatty:S")
	if silentOnly.matches(chattyErr, logcatLevelVerbose) {
		t.Fatal("Chatty:S must hide Chatty even at Error")
	}
	if !silentOnly.matches(amWarn, logcatLevelWarn) {
		t.Fatal("non-silenced W should pass at minLevel W")
	}
	if silentOnly.matches(amInfo, logcatLevelWarn) {
		t.Fatal("non-silenced I should fail at minLevel W")
	}

	// Wildcard tag pattern and *:E fallback.
	wild := parseLogcatTagFilter("MyApp*:I *:E")
	if !wild.matches(appInfo, logcatLevelVerbose) {
		t.Fatal("MyApp*:I should match MyApp.Net I")
	}
	if !wild.matches(chattyErr, logcatLevelVerbose) {
		t.Fatal("*:E should match Chatty E")
	}
	if wild.matches(okDebug, logcatLevelVerbose) {
		t.Fatal("*:E should reject OkHttp D")
	}
}

func TestFindCaseInsensitiveRangesHandlesASCIIAndUnicodeSafely(t *testing.T) {
	if got := findCaseInsensitiveRanges("Error: error ERROR", "error"); !reflect.DeepEqual(got, [][2]int{{0, 5}, {7, 12}, {13, 18}}) {
		t.Fatalf("ASCII ranges = %v", got)
	}
	// Turkish dotted I (U+0130, 2 UTF-8 bytes) changes byte length under strings.ToLower;
	// verify ranges stay exact UTF-8 byte offsets in the original string without panicking.
	trLine := "prefix İ crash 中文Crash"
	ranges := findCaseInsensitiveRanges(trLine, "crash")
	if len(ranges) != 2 {
		t.Fatalf("Unicode ranges = %v, want 2 matches", ranges)
	}
	for _, r := range ranges {
		sub := trLine[r[0]:r[1]]
		if !strings.EqualFold(sub, "crash") {
			t.Fatalf("range %v sliced %q, want case-insensitive 'crash'", r, sub)
		}
	}
}

func TestADBLogcatStreamFilterPauseResumeCopyExportAndCleanup(t *testing.T) {
	lineCh := make(chan string, 16)
	streamStarted := make(chan struct{}, 4)
	streamCanceled := make(chan struct{}, 4)
	conn := &fakeADBLogcatConn{
		fakeConn: &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}},
		streamFn: func(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
			if onStart != nil {
				onStart()
			}
			streamStarted <- struct{}{}
			for {
				select {
				case <-ctx.Done():
					streamCanceled <- struct{}{}
					return ctx.Err()
				case line := <-lineCh:
					if !onLine([]byte(line)) {
						return nil
					}
				}
			}
		},
	}

	// Wireless ip:port selector must work through the exact same ADB host path.
	state, session := newTestADBSession(t, "192.168.1.8:5555", conn)
	if !session.remoteLogHost() || !session.canViewRemoteLogs() {
		t.Fatal("ADB session must be eligible for logcat panel")
	}

	if !state.clickRemoteLogs(hitServerLogs) {
		t.Fatal("clickRemoteLogs did not handle hitServerLogs")
	}
	if session.remoteLogs == nil || session.remoteLogs.logcat == nil {
		t.Fatal("opening logs on ADB session did not initialize logcat view")
	}
	<-streamStarted

	lineCh <- "12-24 20:45:01.001  1000  1001 D DemoTag: debug noise\r\n"
	lineCh <- "12-24 20:45:01.002  1000  1001 E AndroidRuntime: FATAL EXCEPTION: main\n"
	lineCh <- "    at com.example.App.crash(App.java:42)\n"
	lineCh <- "12-24 20:45:01.003  2000  2001 W ActivityManager: slow broadcast\n"

	view := session.remoteLogs
	waitForCondition(t, 2*time.Second, func() bool {
		view.buffer.snapshot(&view.snapshot)
		return len(view.snapshot.lines) == 4
	}, "4 logcat lines to arrive")

	// Filter to Error+: FATAL EXCEPTION + its stack-trace continuation line must both remain visible.
	view.logcat.minLevel = logcatLevelError
	view.updateMatches()
	view.refreshRows(120)
	if !reflect.DeepEqual(view.matches, []int{1, 2}) {
		t.Fatalf("Error+ matches = %v, want [1 2] (header + stack trace continuation)", view.matches)
	}

	// Select All + Copy must copy ONLY the filtered visible lines (not hidden D/W lines).
	if !view.selectAll() {
		t.Fatal("selectAll returned false")
	}
	copied, ok := view.selectedText()
	if !ok {
		t.Fatal("selectedText returned false")
	}
	wantCopied := "12-24 20:45:01.002  1000  1001 E AndroidRuntime: FATAL EXCEPTION: main\n    at com.example.App.crash(App.java:42)"
	if copied != wantCopied {
		t.Fatalf("copied = %q, want %q", copied, wantCopied)
	}

	// Pause freezes buffer; incoming lines increment droppedWhilePaused without rotating buffer.
	state.toggleADBLogcatPause(session, view)
	if !view.logcat.paused.Load() {
		t.Fatal("logcat should be paused")
	}
	lineCh <- "12-24 20:45:01.004  1000  1001 E AndroidRuntime: dropped while paused\n"
	waitForCondition(t, 2*time.Second, func() bool {
		return view.logcat.droppedWhilePaused.Load() == 1
	}, "paused drop counter")
	view.buffer.snapshot(&view.snapshot)
	if len(view.snapshot.lines) != 4 {
		t.Fatalf("paused buffer changed length to %d, want 4", len(view.snapshot.lines))
	}

	// Resume re-enables ingestion without restarting the adb stream.
	state.toggleADBLogcatPause(session, view)
	lineCh <- "12-24 20:45:01.005  1000  1001 E AndroidRuntime: after resume\n"
	waitForCondition(t, 2*time.Second, func() bool {
		view.buffer.snapshot(&view.snapshot)
		return len(view.snapshot.lines) == 5
	}, "post-resume line")
	conn.mu.Lock()
	streamCount := len(conn.streamCalls)
	conn.mu.Unlock()
	if streamCount != 1 {
		t.Fatalf("pause/resume restarted stream %d times, want 1", streamCount)
	}

	// Export writes currently visible filtered lines to disk.
	exportPath := filepath.Join(t.TempDir(), "captured.log")
	state.options.SaveFile = func(opts app.SaveFileOptions) (string, error) {
		if !strings.HasSuffix(opts.SuggestedName, ".log") {
			t.Errorf("suggested export name = %q, want .log", opts.SuggestedName)
		}
		return exportPath, nil
	}
	state.exportADBLogcat(session, view)
	exported, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "FATAL EXCEPTION: main") ||
		!strings.Contains(string(exported), "after resume") ||
		strings.Contains(string(exported), "debug noise") {
		t.Fatalf("unexpected exported contents:\n%s", exported)
	}

	// Closing the panel cancels the active stream cleanly.
	state.closeRemoteLogs(session)
	select {
	case <-streamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("closing logcat panel did not cancel stream")
	}
}

func TestADBLogcatPackagePIDResolutionAndClear(t *testing.T) {
	var streamSeq atomic.Int32
	conn := &fakeADBLogcatConn{
		fakeConn: &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}},
		pidofFn: func(ctx context.Context, pkg string) ([]int, error) {
			switch pkg {
			case "com.example.single":
				return []int{9012}, nil
			case "com.example.multi":
				return []int{9012, 9099}, nil
			default:
				return nil, adb.ErrProcessNotFound
			}
		},
		streamFn: func(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
			if onStart != nil {
				onStart()
			}
			streamSeq.Add(1)
			<-ctx.Done()
			return ctx.Err()
		},
	}

	state, session := newTestADBSession(t, "R58M123", conn)
	state.clickRemoteLogs(hitServerLogs)
	view := session.remoteLogs
	waitForCondition(t, 2*time.Second, func() bool { return streamSeq.Load() == 1 }, "initial stream")

	// Single PID package resolves via pidof and passes --pid=9012 to StreamLogcat.
	view.logcat.processField.SetText("com.example.single")
	state.applyADBLogcatProcess(session, view)
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return streamSeq.Load() == 2
	}, "single-pid stream start")
	conn.mu.Lock()
	lastOpts := conn.streamCalls[len(conn.streamCalls)-1]
	conn.mu.Unlock()
	if lastOpts.PID != 9012 {
		t.Fatalf("stream PID = %d, want 9012", lastOpts.PID)
	}
	if badge := view.logcat.pidBadge(); badge != "PID 9012" {
		t.Fatalf("pidBadge = %q, want PID 9012", badge)
	}

	// Multiple PIDs keep PID=0 on device side and filter all resolved PIDs client-side.
	view.logcat.processField.SetText("com.example.multi")
	state.applyADBLogcatProcess(session, view)
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return streamSeq.Load() == 3
	}, "multi-pid stream start")
	conn.mu.Lock()
	lastOpts = conn.streamCalls[len(conn.streamCalls)-1]
	conn.mu.Unlock()
	if lastOpts.PID != 0 || !reflect.DeepEqual(view.logcat.resolvedPIDs, []int{9012, 9099}) {
		t.Fatalf("multi-pid opts=%+v resolved=%v", lastOpts, view.logcat.resolvedPIDs)
	}

	// A failed lookup must keep the previous multi-PID stream and its data.
	previous := view.buffer
	previous.append([]byte("12-24 12:00:00.000 9012 1 W Foo: keep"))
	previous.append([]byte("12-24 12:00:00.000 3 1 W Bar: hidden"))
	view.logcat.processField.SetText("com.example.stopped")
	state.applyADBLogcatProcess(session, view)
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return view.logcat.processMissing == "com.example.stopped"
	}, "missing process status")
	if view.buffer != previous || view.cancel == nil || view.logcat.appliedProcess != "com.example.multi" || refreshedLogcatExport(view) != "12-24 12:00:00.000 9012 1 W Foo: keep\n" {
		t.Fatal("failed package lookup replaced capture or filter")
	}

	// Clear runs adb logcat -b crash -c and restarts capture.
	view.logcat.processField.SetText("9012")
	state.applyADBLogcatProcess(session, view)
	waitForCondition(t, 2*time.Second, func() bool { return streamSeq.Load() == 4 }, "numeric pid stream")

	view.logcat.buffer = adb.LogcatBufferCrash
	state.clearADBLogcat(session, view)
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return streamSeq.Load() == 5
	}, "stream restarted after clear")
	conn.mu.Lock()
	clearCalls := append([]adb.LogcatBuffer(nil), conn.clearCalls...)
	lastOpts = conn.streamCalls[len(conn.streamCalls)-1]
	conn.mu.Unlock()
	if !reflect.DeepEqual(clearCalls, []adb.LogcatBuffer{adb.LogcatBufferCrash}) {
		t.Fatalf("clearCalls = %v, want [crash]", clearCalls)
	}
	if lastOpts.Buffer != adb.LogcatBufferCrash || lastOpts.PID != 9012 {
		t.Fatalf("post-clear stream opts = %+v, want buffer=crash pid=9012", lastOpts)
	}

	// Clearing process filter back to empty restarts unfiltered logcat.
	view.logcat.processField.SetText("")
	state.applyADBLogcatProcess(session, view)
	waitForCondition(t, 2*time.Second, func() bool { return streamSeq.Load() == 6 }, "unfiltered stream")
	conn.mu.Lock()
	lastOpts = conn.streamCalls[len(conn.streamCalls)-1]
	conn.mu.Unlock()
	if lastOpts.PID != 0 || len(view.logcat.resolvedPIDs) != 0 {
		t.Fatalf("cleared process filter kept PID=%d resolved=%v", lastOpts.PID, view.logcat.resolvedPIDs)
	}

	// Invalid PID or package name reports validation error without spawning adb.
	for _, invalid := range []string{"0", "-42", "bad;pkg"} {
		view.logcat.processField.SetText(invalid)
		state.applyADBLogcatProcess(session, view)
		if view.logcat.actionErr != state.messages.RemoteLogs.LogcatInvalidProcess {
			t.Fatalf("invalid process %q gave actionErr=%q, want %q", invalid, view.logcat.actionErr, state.messages.RemoteLogs.LogcatInvalidProcess)
		}
	}
}

func TestADBLogcatDisconnectAndStaleAsyncIgnored(t *testing.T) {
	pidofStarted := make(chan struct{}, 1)
	pidofRelease := make(chan struct{})
	conn := &fakeADBLogcatConn{
		fakeConn: &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}},
		pidofFn: func(ctx context.Context, pkg string) ([]int, error) {
			pidofStarted <- struct{}{}
			<-pidofRelease
			return []int{7777}, nil
		},
	}

	state, session := newTestADBSession(t, "R58M123", conn)
	state.clickRemoteLogs(hitServerLogs)
	view := session.remoteLogs
	view.logcat.processField.SetText("com.example.slow")
	state.applyADBLogcatProcess(session, view)
	<-pidofStarted

	// Closing panel before pidof returns must discard the stale callback cleanly.
	state.closeRemoteLogs(session)
	close(pidofRelease)
	time.Sleep(30 * time.Millisecond)
	state.drainAI()
	if session.remoteLogs != nil {
		t.Fatal("stale pidof callback reopened closed logcat view")
	}

	// Disconnecting stops logcat and surfaces ADB disconnected status.
	state.clickRemoteLogs(hitServerLogs)
	view = session.remoteLogs
	session.disconnected = true
	session.stopRemoteLogs()
	status, _, retry, shown := state.remoteLogStatus(session, view)
	if !shown || retry || status != state.messages.RemoteLogs.LogcatDisconnected {
		t.Fatalf("disconnected status = (%q, retry=%v, shown=%v), want (%q, false, true)", status, retry, shown, state.messages.RemoteLogs.LogcatDisconnected)
	}
}

func TestADBLogcatRestartPreservesUnsavedProcessDraftAndSSHBoundary(t *testing.T) {
	conn := &fakeADBLogcatConn{
		fakeConn: &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}},
	}
	state, session := newTestADBSession(t, "R58M123", conn)
	state.clickRemoteLogs(hitServerLogs)
	view := session.remoteLogs

	view.logcat.processField.SetText("9012")
	state.applyADBLogcatProcess(session, view)
	// User starts typing a new package name without pressing Enter, then switches buffer.
	view.logcat.processField.SetText("com.draft.in.progress")
	view.logcat.buffer = adb.LogcatBufferSystem
	state.restartADBLogcat(session, view)
	if got := view.logcat.processField.Text(); got != "com.draft.in.progress" {
		t.Fatalf("restartADBLogcat overwrote unsaved draft: got %q", got)
	}
	if view.logcat.appliedProcess != "9012" {
		t.Fatalf("appliedProcess = %q, want 9012", view.logcat.appliedProcess)
	}

	// Guard: SSH path persistence refuses ADB sessions.
	if err := state.saveRemoteLogPath(session, remoteLogPath{}, remoteLogPath{Name: "app", Path: "/var/log/app.log"}, false); err == nil {
		t.Fatal("saveRemoteLogPath should reject ADB sessions")
	}

	// Verify remoteLogHost eligibility boundaries stay intact across protocols.
	sshLinux := &Session{HostID: 1, host: Host{Protocol: protocolSSH, System: sshconn.SystemLinux}}
	sshWin := &Session{HostID: 2, host: Host{Protocol: protocolSSH, System: sshconn.SystemWindows}}
	adbQuick := &Session{HostID: 0, host: Host{Protocol: protocolADB}}
	localSess := &Session{HostID: localHostID, host: Host{ID: localHostID}}
	if !sshLinux.remoteLogHost() {
		t.Fatal("Linux SSH host should support remote logs")
	}
	if sshWin.remoteLogHost() {
		t.Fatal("Windows SSH host must not support remote logs")
	}
	if !adbQuick.remoteLogHost() {
		t.Fatal("ADB session (even without saved HostID) should support logcat")
	}
	if localSess.remoteLogHost() {
		t.Fatal("local shell session must not support remote logs")
	}
}

func TestLogcatNotifierCoalescesBurstsAndStopsCleanly(t *testing.T) {
	var calls atomic.Int32
	n := newLogcatNotifier(func() { calls.Add(1) })
	for range 200 {
		n.trigger()
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("immediate burst triggered %d notifications, want 1", got)
	}
	waitForCondition(t, time.Second, func() bool { return calls.Load() == 2 }, "trailing coalesced wakeup")
	n.stop(false)
	n.trigger()
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("stopped notifier fired again: %d", got)
	}
}

func refreshedLogcatExport(v *remoteLogView) string {
	v.buffer.snapshot(&v.snapshot)
	return v.adbLogcatExportText()
}

func TestADBLogcatFailedActionsPreserveFilteredOutput(t *testing.T) {
	conn := &fakeADBLogcatConn{fakeConn: &fakeConn{}, clearFn: func(context.Context, adb.LogcatBuffer) error { return errors.New("denied") }}
	state, session := newTestADBSession(t, "pixel", conn)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	view := &remoteLogView{buffer: new(remoteLogBuffer), logcat: newADBLogcatState(), cancel: cancel}
	session.remoteLogs = view
	lc := view.logcat
	lc.appliedProcess = "com.example"
	lc.resolvedPIDs = []int{1, 2}
	const visible = "12-24 12:00:00.000 1 1 W Foo: yes\n"
	view.buffer.append([]byte(visible))
	view.buffer.append([]byte("12-24 12:00:00.000 3 3 W Bar: no"))
	for _, raw := range []string{"0", "-42", "bad;pkg", "999999999999999999999999"} {
		state.applyADBLogcatProcessValue(session, view, raw)
		if _, _, retry, shown := state.adbLogcatStatus(session, view); !shown || retry {
			t.Errorf("invalid input %q should show an error without restarting capture", raw)
		}
		if ctx.Err() != nil || lc.appliedProcess != "com.example" || lc.actionErr != state.messages.RemoteLogs.LogcatInvalidProcess || refreshedLogcatExport(view) != visible {
			t.Errorf("invalid input %q changed capture or filtered output", raw)
		}
	}
	state.clearADBLogcat(session, view)
	waitForCondition(t, time.Second, func() bool { state.drainAI(); return !lc.clearing }, "clear failure")
	if !strings.Contains(lc.actionErr, "denied") || refreshedLogcatExport(view) != visible {
		t.Error("failed clear should report the error and retain filtered logs")
	}
	state.retryADBLogcat(session, view)
	waitForCondition(t, time.Second, func() bool { state.drainAI(); return !lc.clearing }, "retry clear")
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if len(conn.clearCalls) != 2 || len(conn.pidofCalls) != 0 || len(conn.streamCalls) != 0 {
		t.Fatal("retry did not repeat the failed clear")
	}
}

func BenchmarkADBLogcatRolling(b *testing.B) {
	for _, filtered := range []bool{false, true} {
		name := "plain"
		if filtered {
			name = "filtered"
		}
		b.Run(name, func(b *testing.B) {
			v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
			if filtered {
				v.query.SetText("连接")
				v.logcat.tagField.SetText("Network*:I *:S")
			}
			line := []byte("12-24 12:00:00.000 123 456 I NetworkService: 连接成功 /api/status")
			for range remoteLogBufferLines {
				v.buffer.append(line)
			}
			v.buffer.snapshot(&v.snapshot)
			v.updateMatches()
			v.refreshRows(100)
			b.ResetTimer()
			for range b.N {
				for range 32 {
					v.buffer.append(line)
				}
				v.buffer.snapshot(&v.snapshot)
				v.updateMatches()
				v.refreshRows(100)
			}
		})
	}
}

func TestADBLogcatRollingMatches(t *testing.T) {
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	v.logcat.tagField.SetText("Foo:W *:S")
	v.query.SetText("i连接")
	const hit = "12-24 12:00:00.000 1 1 W Foo: İ连接"
	const miss = "12-24 12:00:00.000 2 2 E Bar: i连接"
	for _, batch := range []int{1, 31, remoteLogBufferLines - 32, 1, 37, remoteLogBufferLines + 19} {
		for i := range batch {
			if i%3 == 0 {
				v.buffer.append([]byte(hit))
			} else {
				v.buffer.append([]byte(miss))
			}
		}
		got := refreshedLogcatExport(v)
		var want strings.Builder
		for _, line := range v.snapshot.lines {
			if line == hit {
				want.WriteString(hit + "\n")
			}
		}
		if got != want.String() {
			t.Fatalf("stale matches at first=%d batch=%d", v.snapshot.first, batch)
		}
		v.refreshRows(100)
		if len(v.rows) != len(v.matches) {
			t.Fatal("display and export disagree")
		}
	}
	v.logcat.tagField.SetText("Bar")
	if got := refreshedLogcatExport(v); got != strings.Repeat(miss+"\n", remoteLogBufferLines-strings.Count(strings.Join(v.snapshot.lines, "\n"), hit)) {
		t.Fatal("tag change did not refilter retained lines")
	}
	v.query.SetText("absent")
	if refreshedLogcatExport(v) != "" {
		t.Fatal("stale query matches")
	}
	v.query.SetText("")
	v.logcat.resolvedPIDs = []int{1, 3}
	if refreshedLogcatExport(v) != "" {
		t.Fatal("stale PID matches")
	}
}

func TestADBLogcatRollingContinuations(t *testing.T) {
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	v.logcat.tagField.SetText("Foo")
	v.buffer.append([]byte("12-24 12:00:00.000 1 1 W Foo: trace"))
	refreshedLogcatExport(v)
	v.buffer.append([]byte("at Foo.run"))
	v.buffer.append([]byte("--------- beginning of main"))
	filler := []byte(strings.Repeat("x", 1024))
	for range remoteLogBufferSize/1024 - 1 {
		v.buffer.append(filler)
	}
	refreshedLogcatExport(v)
	v.buffer.append([]byte(strings.Repeat("y", 1024-len("at Foo.run")-len("--------- beginning of main"))))
	if got := refreshedLogcatExport(v); v.snapshot.first != 1 || got != "at Foo.run\n" {
		t.Fatalf("lost continuation after byte eviction: first=%d, bytes=%d", v.snapshot.first, len(got))
	}
	v.buffer.append([]byte("12-24 12:00:00.000 1 1 W Foo: trace"))
	refreshedLogcatExport(v)
	for range remoteLogBufferLines + 1 {
		v.buffer.append([]byte("unknown"))
	}
	if refreshedLogcatExport(v) != "" {
		t.Fatal("inherited across missing lines")
	}
	v.resetOutput()
	v.buffer = new(remoteLogBuffer)
	v.buffer.append([]byte("unrelated"))
	if refreshedLogcatExport(v) != "" {
		t.Fatal("inherited across restart")
	}
}

func TestADBLogcatExportKeepsSelectionSnapshot(t *testing.T) {
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	v.buffer.append([]byte("one"))
	v.buffer.snapshot(&v.snapshot)
	v.updateMatches()
	v.refreshRows(80)
	v.selectAll()
	v.buffer.append([]byte("two"))
	if got := v.adbLogcatExportText(); got != "one\n" {
		t.Fatalf("export changed displayed snapshot: %q", got)
	}
	if got, ok := v.selectedText(); !ok || got != "one" {
		t.Fatalf("copy after export %q", got)
	}
}

func TestADBLogcatSessionMove(t *testing.T) {
	for _, op := range []string{"lookup", "clear"} {
		t.Run(op, func(t *testing.T) {
			conn := &fakeADBLogcatConn{fakeConn: &fakeConn{}, pidofFn: func(context.Context, string) ([]int, error) { return []int{42}, nil }}
			state, h := newTestADBSession(t, "pixel", conn)
			state.sessions = []Session{{ID: 99}, *h}
			session := &state.sessions[1]
			v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
			session.remoteLogs = v
			if op == "lookup" {
				state.applyADBLogcatProcessValue(session, v, "com.app")
			} else {
				state.clearADBLogcat(session, v)
			}
			state.sessions = slices.Delete(state.sessions, 0, 1)
			waitForCondition(t, time.Second, func() bool { state.drainAI(); return !v.logcat.clearing && !v.logcat.resolvingPID }, "operation after closing earlier tab")
			if v.cancel == nil || (op == "lookup" && v.logcat.appliedProcess != "com.app") {
				t.Fatal("stream did not restart")
			}
		})
	}
}

func TestADBLogcatBusyProcessSubmit(t *testing.T) {
	state, h := newTestADBSession(t, "pixel", &fakeADBLogcatConn{fakeConn: &fakeConn{}})
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	h.remoteLogs = v
	v.logcat.processField.SetText("42")
	for _, clearing := range []bool{true, false} {
		v.logcat.clearing = clearing
		v.logcat.resolvingPID = !clearing
		state.applyADBLogcatProcess(h, v)
		if v.cancel != nil || v.logcat.appliedProcess != "" {
			t.Fatal("submit interrupted pending operation")
		}
	}
}

func TestADBLogcatScrollEviction(t *testing.T) {
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer), scroll: &ui.ScrollState{}}
	v.query.SetText("x")
	v.buffer.append([]byte("xxxxxx"))
	v.buffer.append([]byte("hidden"))
	for range remoteLogBufferLines - 2 {
		v.buffer.append([]byte("x"))
	}
	v.buffer.snapshot(&v.snapshot)
	v.updateMatches()
	v.refreshRows(3)
	v.resetScroll = false
	v.scroll.Offset = 5*remoteLogRowHeight + 2
	v.lastOffset = v.scroll.Offset
	for range 2 {
		v.buffer.append([]byte("x"))
	}
	v.buffer.snapshot(&v.snapshot)
	v.updateMatches()
	v.refreshRows(3)
	if v.scroll.Offset != 3*remoteLogRowHeight+2 {
		t.Fatalf("lost wrapped scroll position: %v", v.scroll.Offset)
	}
	for range remoteLogBufferLines {
		v.buffer.append([]byte("x"))
	}
	v.buffer.snapshot(&v.snapshot)
	v.updateMatches()
	v.refreshRows(3)
	if v.scroll.Offset != 0 {
		t.Fatalf("expired anchor offset %v", v.scroll.Offset)
	}
}

func TestADBLogcatWindowTransfer(t *testing.T) {
	for _, op := range []string{"lookup", "clear"} {
		t.Run(op, func(t *testing.T) {
			s, _, fake, _ := liveSession(t)
			h, _ := s.sessionByIDPointer(s.activeSessionID)
			h.host.Protocol = protocolADB
			h.conn = &fakeADBLogcatConn{fakeConn: fake, pidofFn: func(context.Context, string) ([]int, error) { return []int{42}, nil }}
			dest := newTestState(t, Options{Invalidate: func() {}})
			v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
			h.remoteLogs = v
			posted := make(chan func(), 1)
			s.SetPost(func(f func()) { posted <- f })
			if op == "lookup" {
				s.applyADBLogcatProcessValue(h, v, "com.app")
			} else {
				s.clearADBLogcat(h, v)
			}
			select {
			case fn := <-posted:
				payload, ok := s.detachWorkspace(s.deck.ActiveWorkspace())
				if !ok || !dest.attachPayload(payload, tabDrop{kind: dropReorder}) {
					t.Fatal("transfer failed")
				}
				fn()
				dest.drainAI()
				if v.logcat.clearing || v.logcat.resolvingPID {
					t.Errorf("after move and callback: resolving=%v clearing=%v", v.logcat.resolvingPID, v.logcat.clearing)
				}
			case <-time.After(time.Second):
				t.Fatal("no callback")
			}
		})
	}
}

func TestADBLogcatBufferSwitchLookupFailure(t *testing.T) {
	s, h := newTestADBSession(t, "pixel", &fakeADBLogcatConn{fakeConn: &fakeConn{}})
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	h.remoteLogs = v
	v.logcat.buffer = adb.LogcatBufferMain
	v.logcat.appliedProcess = "com.app"
	v.logcat.resolvedPIDs = []int{42}
	v.buffer.append([]byte("main-only"))
	v.buffer.snapshot(&v.snapshot)
	s.requestADBLogcat(h, v, adb.LogcatBufferCrash, v.logcat.appliedProcess)
	waitForCondition(t, time.Second, func() bool { s.drainAI(); return !v.logcat.resolvingPID }, "lookup")
	if got := v.adbLogcatExportText(); got != "main-only\n" || v.logcat.buffer != adb.LogcatBufferMain {
		t.Errorf("selected=%s missing=%s exported=%q", v.logcat.buffer, v.logcat.processMissing, got)
	}
}

func TestADBLogcatStartFailure(t *testing.T) {
	var attempts atomic.Int32
	conn := &fakeADBLogcatConn{fakeConn: &fakeConn{}, streamFn: func(ctx context.Context, options adb.LogcatOptions, limit int, start func(), line func([]byte) bool) error {
		attempt := attempts.Add(1)
		if attempt == 1 {
			return errors.New("spawn failed")
		}
		start()
		if attempt == 2 {
			return errors.New("device offline")
		}
		line([]byte("new capture"))
		<-ctx.Done()
		return ctx.Err()
	}}
	state, session := newTestADBSession(t, "pixel", conn)
	v := &remoteLogView{logcat: newADBLogcatState(), buffer: new(remoteLogBuffer)}
	session.remoteLogs = v
	v.logcat.buffer = adb.LogcatBufferMain
	v.buffer.append([]byte("important"))
	state.requestADBLogcat(session, v, adb.LogcatBufferCrash, "42")
	for _, want := range []string{"spawn failed", "device offline"} {
		waitForCondition(t, time.Second, func() bool { v.snapshotADBLogcat(); return v.logcat.actionErr == want }, "failed start")
		if got := v.adbLogcatExportText(); got != "important\n" || v.logcat.buffer != adb.LogcatBufferMain || v.logcat.appliedProcess != "" {
			t.Fatalf("after %s: buffer=%s process=%s logs=%q", want, v.logcat.buffer, v.logcat.appliedProcess, got)
		}
		state.retryADBLogcat(session, v)
	}
	waitForCondition(t, time.Second, func() bool { v.snapshotADBLogcat(); return v.adbLogcatExportText() == "new capture\n" }, "successful retry")
	if v.logcat.buffer != adb.LogcatBufferCrash || v.logcat.appliedProcess != "42" || v.logcat.previous != nil || v.follow {
		t.Fatal("retry did not commit requested source or preserve scroll preference")
	}
}

func TestADBLogcatInvalidProcessHidesRetryWhenStopped(t *testing.T) {
	state, session := newTestADBSession(t, "pixel", &fakeADBLogcatConn{})
	v := &remoteLogView{logcat: newADBLogcatState()}
	session.remoteLogs = v
	state.requestADBLogcat(session, v, adb.LogcatBufferMain, "bad name!")
	status, _, retry, shown := state.adbLogcatStatus(session, v)
	if !shown || status != state.messages.RemoteLogs.LogcatInvalidProcess || retry {
		t.Fatalf("status=%q retry=%v shown=%v", status, retry, shown)
	}
}

func TestADBLogcatAutoRetrackOnProcessRestart(t *testing.T) {
	var resolveCalls atomic.Int32
	conn := &fakeADBLogcatConn{
		pidofFn: func(_ context.Context, pkg string) ([]int, error) {
			switch resolveCalls.Add(1) {
			case 1:
				return []int{101}, nil
			case 2:
				return nil, adb.ErrProcessNotFound
			default:
				return []int{202}, nil
			}
		},
		streamFn: func(ctx context.Context, opts adb.LogcatOptions, _ int, start func(), line func([]byte) bool) error {
			start()
			if opts.PID == 101 {
				line([]byte("12-24 10:00:00.000   101   101 I App: first run"))
				return nil // simulate process exit
			}
			line([]byte("12-24 10:00:02.000   202   202 I App: restarted"))
			<-ctx.Done()
			return ctx.Err()
		},
	}
	state, session := newTestADBSession(t, "pixel", conn)
	v := &remoteLogView{logcat: newADBLogcatState()}
	v.logcat.retrackInterval = 10 * time.Millisecond
	session.remoteLogs = v

	state.requestADBLogcat(session, v, adb.LogcatBufferMain, "com.example.app")
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		v.snapshotADBLogcat()
		return len(v.logcat.resolvedPIDs) == 1 && v.logcat.resolvedPIDs[0] == 202 &&
			strings.Contains(v.adbLogcatExportText(), "restarted")
	}, "auto retrack resumed with new PID")
	session.stopRemoteLogs()
}
