package workbench

import (
	"context"
	"sync"
	"testing"
	"time"

	"motty/internal/adb"
	"motty/internal/ai/tools"
	"motty/internal/portforward"
)

type fakeADBForwardClient struct {
	mu       sync.Mutex
	forwards []adb.ForwardEntry
	reverses []adb.ForwardEntry
	err      error
	removed  []adb.ForwardEntry
}

func (f *fakeADBForwardClient) Forward(_ context.Context, serial string, direction adb.ForwardDirection, listen, target int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	entry := adb.ForwardEntry{Serial: serial, Listen: listen, Target: target}
	if direction == adb.ReverseToHost {
		f.reverses = append(f.reverses, entry)
	} else {
		f.forwards = append(f.forwards, entry)
	}
	return nil
}

func (f *fakeADBForwardClient) RemoveForward(_ context.Context, serial string, _ adb.ForwardDirection, listen int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, adb.ForwardEntry{Serial: serial, Listen: listen})
	return nil
}

func (f *fakeADBForwardClient) ListForwards(_ context.Context, serial string, direction adb.ForwardDirection) ([]adb.ForwardEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var src []adb.ForwardEntry
	if direction == adb.ReverseToHost {
		src = f.reverses
	} else {
		src = f.forwards
	}
	var out []adb.ForwardEntry
	for _, entry := range src {
		if entry.Serial == serial {
			out = append(out, entry)
		}
	}
	return out, nil
}

func TestADBForwardLifecycleAndDeviceDisconnect(t *testing.T) {
	state := newTestState(t, Options{})
	client := &fakeADBForwardClient{}
	state.adbForwardClient = client
	state.hosts = []Host{{ID: 1, Label: "Pixel 8", Protocol: protocolADB, Address: "R58M123"}}
	state.selectedHostID = 1

	// Create adb forward (computer -> device) via dialog.
	state.openForwardDialog()
	if state.forwardEditor.mode != portforward.ModeADBForward {
		t.Fatalf("default mode for ADB host = %v, want ModeADBForward", state.forwardEditor.mode)
	}
	state.forwardEditor.label.Insert("DevTools")
	replaceForwardField(state, hitForwardDialogLocalPort, "9222")
	replaceForwardField(state, hitForwardDialogDestinationPort, "9222")
	state.submitForwardDialog()
	if state.forwardDialogError != "" || len(state.forwards) != 1 {
		t.Fatalf("submit failed: err=%q count=%d", state.forwardDialogError, len(state.forwards))
	}

	// Start and pump start result.
	id := state.forwards[0].ID
	state.toggleForwardByID(id)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		state.pumpForwards()
		if state.forwards[0].status == forwardRunning {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state.forwards[0].status != forwardRunning || !state.forwards[0].adbActive {
		t.Fatalf("expected running ADB forward, got status=%v detail=%q", state.forwards[0].status, state.forwards[0].detail)
	}
	if got := state.forwards[0].listenerURL(); got != "http://127.0.0.1:9222" {
		t.Fatalf("listenerURL() = %q, want http://127.0.0.1:9222", got)
	}

	// A list taken before activation cannot prove this rule disappeared.
	state.applyADBForwardCheck(adbForwardCheck{serial: "R58M123", startedAt: state.forwards[0].adbActivatedAt.Add(-time.Second)})
	if !state.forwards[0].adbActive {
		t.Fatal("stale check stopped a new forward")
	}

	// Losing the CLI does not terminate the server's listener.
	state.applyADBForwardCheck(adbForwardCheck{serial: "R58M123", startedAt: time.Now(), err: adb.ErrADBNotFound})
	if !state.forwards[0].adbActive {
		t.Fatal("lost track of listener when CLI was unavailable")
	}

	// Simulate device offline during periodic check.
	state.applyADBForwardCheck(adbForwardCheck{
		serial:    "R58M123",
		startedAt: time.Now(),
		err:       &adb.ForwardError{Kind: adb.ForwardErrDeviceOffline, Message: "device offline"},
	})
	if state.forwards[0].adbActive || state.forwards[0].status != forwardStoppedError {
		t.Fatalf("expected stoppedError on offline, got active=%v status=%v", state.forwards[0].adbActive, state.forwards[0].status)
	}
	if state.forwards[0].lastError != state.messages.ForwardADBDeviceOffline {
		t.Fatalf("lastError = %q, want %q", state.forwards[0].lastError, state.messages.ForwardADBDeviceOffline)
	}
}

func TestADBForwardSaveRestoreAndReverseConflict(t *testing.T) {
	state := newTestState(t, Options{})
	state.hosts = []Host{
		{ID: 1, Label: "Pixel 8", Protocol: protocolADB, Address: "R58M123"},
		{ID: 2, Label: "Pixel 9", Protocol: protocolADB, Address: "R58M999"},
	}
	entry := savedForward{
		ID: 1, Label: "API", Mode: "adb-reverse",
		HostLabel: "Pixel 8", HostAddress: "R58M123",
		LocalPort: 8081, DestinationPort: 3000, AutoStart: true,
	}
	state.restoreForwards([]savedForward{entry})
	if len(state.forwards) != 1 || state.forwards[0].Mode != portforward.ModeADBReverse {
		t.Fatalf("restoreForwards failed: %+v", state.forwards)
	}

	// Same device + same device port conflicts; different device does not.
	state.forwards[0].adbActive = true
	sameDevice := forwardRecord{ID: 2, Mode: portforward.ModeADBReverse, HostAddress: "R58M123", LocalPort: 8081, DestinationPort: 4000}
	if msg := state.forwardPortConflict(sameDevice); msg == "" {
		t.Fatal("expected reverse conflict on same device port")
	}
	otherDevice := forwardRecord{ID: 3, Mode: portforward.ModeADBReverse, HostAddress: "R58M999", LocalPort: 8081, DestinationPort: 4000}
	if msg := state.forwardPortConflict(otherDevice); msg != "" {
		t.Fatalf("unexpected reverse conflict on different device: %q", msg)
	}
}

func TestADBForwardListenerSide(t *testing.T) {
	state := newTestState(t, Options{})
	f := forwardRecord{Mode: portforward.ModeADBForward, HostAddress: "device", LocalPort: 9081, DestinationPort: 80}
	err := &adb.ForwardError{Kind: adb.ForwardErrPortInUse}
	local := adbForwardMessage(state.messages, f, err)
	if f.matchesHost(Host{Address: "device", Protocol: protocolSSH}) {
		t.Error("ADB rule matched SSH host")
	}
	f.Mode = portforward.ModeADBReverse
	if local == adbForwardMessage(state.messages, f, err) {
		t.Error("ambiguous port conflict")
	}
	if adbForwardOpKey("A", adb.ForwardToDevice, 9081) != adbForwardOpKey("B", adb.ForwardToDevice, 9081) {
		t.Error("local port queue split by device")
	}
}

func TestADBForwardCloseBeforePump(t *testing.T) {
	state := newTestState(t, Options{})
	client := &fakeADBForwardClient{}
	state.adbForwardClient = client
	state.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBForward, LocalPort: 19081, DestinationPort: 9081}}
	state.startADBForward(&state.forwards[0], Host{Address: "device", Protocol: protocolADB})
	select {
	case <-state.forwardStarts:
	case <-time.After(time.Second):
		t.Fatal("start timed out")
	}
	state.Close()
	state.adbForwardJobs.Wait()
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.removed) != 1 {
		t.Fatal("window closed with a live ADB listener")
	}
}

func TestADBForwardStopPreservesReplacement(t *testing.T) {
	state := newTestState(t, Options{})
	client := &fakeADBForwardClient{}
	state.adbForwardClient = client
	state.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBReverse, LocalPort: 19081, DestinationPort: 9081}}
	state.startADBForward(&state.forwards[0], Host{Address: "device", Protocol: protocolADB})
	state.applyForwardStartResult(&state.forwards[0], <-state.forwardStarts)
	client.mu.Lock()
	client.reverses[0].Target = 3000
	client.mu.Unlock()
	state.Close()
	state.adbForwardJobs.Wait()
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.removed) != 0 {
		t.Fatal("removed external replacement")
	}
}

func TestADBForwardCheckSeparatesDirections(t *testing.T) {
	state := newTestState(t, Options{})
	state.forwards = []forwardRecord{
		{ID: 1, Mode: portforward.ModeADBForward, adbSerial: "device", adbActive: true},
		{ID: 2, Mode: portforward.ModeADBReverse, adbSerial: "device", adbActive: true},
	}
	state.applyADBForwardCheck(adbForwardCheck{serial: "device", direction: adb.ForwardToDevice, startedAt: time.Now()})
	if state.forwards[0].adbActive || !state.forwards[1].adbActive {
		t.Fatal("forward list changed reverse status")
	}
}

func TestADBForwardDeviceChangeStopsOldListener(t *testing.T) {
	state := newTestState(t, Options{})
	client := &fakeADBForwardClient{}
	state.adbForwardClient = client
	state.hosts = []Host{{ID: 1, Address: "old", Protocol: protocolADB}}
	state.forwards = []forwardRecord{{ID: 1, HostAddress: "old", Mode: portforward.ModeADBForward, LocalPort: 19081, DestinationPort: 9081}}
	f := &state.forwards[0]
	state.beginForwardStart(f, nil)
	state.applyForwardStartResult(f, <-state.forwardStarts)
	state.replaceHost(0, state.hosts[0], Host{ID: 1, Address: "new", Protocol: protocolADB})
	if state.forwardActive(f) {
		t.Fatal("old listener reported as running on new device")
	}
}

func TestADBForwardUpdateOnlyAcceptsPort(t *testing.T) {
	for _, mode := range []string{"adb-forward", "adb-reverse"} {
		t.Run(mode, func(t *testing.T) {
			rule := savedForward{ID: 1, Label: "API", Mode: mode, HostAddress: "device", LocalPort: 8081, DestinationPort: 3000}
			saved := savedState{Forwards: []savedForward{rule}}
			host, port := "example.com", 4000
			args := tools.ForwardUpdateArgs{ForwardID: 1, DestinationHost: &host, DestinationPort: &port}
			if got := applySavedForwardUpdate(&saved, args); got.status != "validation_error" || saved.Forwards[0] != rule {
				t.Fatalf("host update = %+v, saved = %+v", got, saved.Forwards[0])
			}
			args.DestinationHost = nil
			if got := applySavedForwardUpdate(&saved, args); got.status != "saved" || saved.Forwards[0].DestinationPort != 4000 {
				t.Fatalf("port update = %+v, saved = %+v", got, saved.Forwards[0])
			}
		})
	}
}

func resetADBForwardCleanups() {
	adbForwardCommands.mu.Lock()
	adbForwardCommands.pending = nil
	adbForwardCommands.gen = nil
	adbForwardCommands.mu.Unlock()
}

func TestADBForwardStopAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name        string
		err         error
		wantWarning bool
	}{
		{"offline", &adb.ForwardError{Kind: adb.ForwardErrDeviceOffline}, false},
		{"missing", &adb.ForwardError{Kind: adb.ForwardErrDeviceMissing}, false},
		{"timeout", context.DeadlineExceeded, true},
		{"missing CLI", adb.ErrADBNotFound, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(resetADBForwardCleanups)
			state := newTestState(t, Options{})
			client := &fakeADBForwardClient{err: tc.err}
			run := &adbForwardRun{
				owner: state, stopped: make(chan struct{}), created: true,
				adbForwardMapping: adbForwardMapping{
					client: client, serial: "device", direction: adb.ReverseToHost, listen: 8081, target: 3000,
				},
			}
			run.stop()
			state.adbForwardJobs.Wait()
			state.drainAI()
			if got := len(state.fileNotices.items) > 0; got != tc.wantWarning {
				t.Fatalf("stop warning = %v, want %v", got, tc.wantWarning)
			}
		})
	}
}

func TestADBForwardStopRecovery(t *testing.T) {
	for _, scenario := range []string{"retry", "close", "delete", "stale check during start"} {
		t.Run(scenario, func(t *testing.T) {
			t.Cleanup(resetADBForwardCleanups)
			state := newTestState(t, Options{})
			client := &fakeADBForwardClient{}
			state.adbForwardClient = client
			state.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBForward, LocalPort: 19082, DestinationPort: 9081}}
			f := &state.forwards[0]
			old := adbForwardCheck{serial: "device", direction: adb.ForwardToDevice, startedAt: time.Now()}
			state.startADBForward(f, Host{Address: "device", Protocol: protocolADB})
			result := <-state.forwardStarts
			if scenario != "stale check during start" {
				state.applyForwardStartResult(f, result)
			}
			client.mu.Lock()
			client.err = adb.ErrADBNotFound
			client.mu.Unlock()
			state.toggleForwardByID(1)
			state.adbForwardJobs.Wait()
			state.drainAI()
			if !f.adbActive || f.adbRun == nil {
				t.Fatal("failed stop lost ownership")
			}
			switch scenario {
			case "delete":
				state.removeForwardByID(1)
				state.adbForwardJobs.Wait()
				state.drainAI()
				if len(state.forwards) != 0 {
					t.Fatal("rule was not deleted")
				}
			case "stale check during start":
				state.applyADBForwardCheck(old)
				if !f.adbActive || f.adbRun == nil {
					t.Fatal("old check discarded a live mapping")
				}
			}
			client.mu.Lock()
			client.err = nil
			client.mu.Unlock()
			if scenario != "retry" {
				state.Close()
			} else {
				state.toggleForwardByID(1)
			}
			state.adbForwardJobs.Wait()
			state.drainAI()
			if len(client.removed) != 1 || (scenario == "retry" && f.adbActive) {
				t.Fatal("recovery did not stop listener")
			}
		})
	}
}

func TestADBForwardCleanupRetriedAfterOwningWindowCloses(t *testing.T) {
	t.Cleanup(resetADBForwardCleanups)
	other := newTestState(t, Options{WindowID: 2})
	owner := newTestState(t, Options{})
	client := &fakeADBForwardClient{}
	owner.adbForwardClient = client
	owner.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBForward, LocalPort: 19084, DestinationPort: 9081}}
	f := &owner.forwards[0]
	owner.startADBForward(f, Host{Address: "device", Protocol: protocolADB})
	owner.applyForwardStartResult(f, <-owner.forwardStarts)
	client.mu.Lock()
	client.err = adb.ErrADBNotFound
	client.mu.Unlock()
	owner.Close()
	owner.adbForwardJobs.Wait()
	owner.drainAI()
	client.mu.Lock()
	if len(client.removed) != 0 {
		client.mu.Unlock()
		t.Fatal("remove unexpectedly succeeded while adb was unavailable")
	}
	client.mu.Unlock()

	// Waiting at exit stays bounded while adb is still unavailable.
	started := time.Now()
	WaitForADBForwards(50 * time.Millisecond)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("exit wait exceeded its bound: %v", elapsed)
	}
	client.mu.Lock()
	if len(client.removed) != 0 {
		client.mu.Unlock()
		t.Fatal("removed while adb was unavailable")
	}
	client.err = nil
	client.mu.Unlock()

	// After adb recovers, shutting down the remaining window and exiting must
	// retry the cleanup the closed owner could not confirm.
	other.Close()
	WaitForADBForwards(time.Second)
	// A confirmed removal must not be retried on the next wait.
	WaitForADBForwards(time.Second)
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.removed) != 1 {
		t.Fatalf("removed = %d, want 1 retried cleanup", len(client.removed))
	}
}

func TestADBForwardCloseDoesNotWaitForQueue(t *testing.T) {
	state := newTestState(t, Options{})
	key := adbForwardOpKey("device", adb.ForwardToDevice, 19083)
	_, block := adbForwardCommands.enqueue(key)
	var release sync.Once
	unblock := func() { release.Do(func() { adbForwardCommands.finish(key, block) }) }
	defer unblock()
	state.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBForward, LocalPort: 19083}}
	state.adbForwardClient = &fakeADBForwardClient{}
	state.startADBForward(&state.forwards[0], Host{Address: "device"})
	timer := time.AfterFunc(time.Second, unblock)
	state.Close()
	WaitForADBForwards(10 * time.Millisecond)
	if !timer.Stop() {
		t.Fatal("close blocked on listener queue")
	}
	unblock()
	state.adbForwardJobs.Wait()
}

type blockedADBForwardClient struct {
	fakeADBForwardClient
	entered chan struct{}
	release chan struct{}
}

func (c *blockedADBForwardClient) ListForwards(context.Context, string, adb.ForwardDirection) ([]adb.ForwardEntry, error) {
	close(c.entered)
	<-c.release
	return nil, nil
}

func TestADBForwardDetachedClosePreservesRecreatedMapping(t *testing.T) {
	t.Cleanup(resetADBForwardCleanups)
	first := newTestState(t, Options{})
	second := newTestState(t, Options{WindowID: 2})
	client := &fakeADBForwardClient{}
	first.adbForwardClient = client
	second.adbForwardClient = client
	host := Host{Address: "device", Protocol: protocolADB}
	first.forwards = []forwardRecord{{ID: 1, Mode: portforward.ModeADBForward, LocalPort: 19086, DestinationPort: 9081}}
	first.startADBForward(&first.forwards[0], host)
	first.applyForwardStartResult(&first.forwards[0], <-first.forwardStarts)

	client.mu.Lock()
	client.err = adb.ErrADBNotFound
	client.mu.Unlock()
	first.removeForwardByID(1)
	first.adbForwardJobs.Wait()
	first.drainAI()

	client.mu.Lock()
	client.err = nil
	client.mu.Unlock()
	second.forwards = []forwardRecord{{ID: 2, Mode: portforward.ModeADBForward, LocalPort: 19086, DestinationPort: 9081}}
	second.startADBForward(&second.forwards[0], host)
	second.applyForwardStartResult(&second.forwards[0], <-second.forwardStarts)

	// Closing the older window must not remove the mapping recreated by another window.
	first.Close()
	first.adbForwardJobs.Wait()
	first.drainAI()
	WaitForADBForwards(time.Second)
	client.mu.Lock()
	if len(client.removed) != 0 {
		client.mu.Unlock()
		t.Fatalf("closing superseded window removed live mapping: removed=%d", len(client.removed))
	}
	client.mu.Unlock()

	// Closing the new owner must still remove its mapping.
	second.Close()
	second.adbForwardJobs.Wait()
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.removed) != 1 {
		t.Fatalf("removed = %d, want 1 when new owner closes", len(client.removed))
	}
}

func TestADBForwardExitBoundsBlockedRetry(t *testing.T) {
	t.Cleanup(resetADBForwardCleanups)
	client := &blockedADBForwardClient{entered: make(chan struct{}), release: make(chan struct{})}
	m := adbForwardMapping{client: client, serial: "device", direction: adb.ReverseToHost, listen: 19085, target: 9081}
	adbForwardCommands.setPending(m, true)
	// Simulate an adb command that takes extra time to return after cancellation.
	timer := time.AfterFunc(time.Second, func() { close(client.release) })
	WaitForADBForwards(100 * time.Millisecond)
	bounded := timer.Stop()
	if bounded {
		close(client.release)
	}
	select {
	case <-client.entered:
	default:
		t.Error("cleanup was never attempted")
	}
	WaitForADBForwards(time.Second)
	if !bounded {
		t.Fatal("exit waited for the blocked adb command past its deadline")
	}
}
