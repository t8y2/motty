package workbench

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

const twoStoppedContainers = "a1b2c3d4e5f6|old-job|alpine:3.19|exited|Exited (0) 3 days ago\n" +
	"0f1e2d3c4b5a|web|nginx:latest|exited|Exited (1) 2 hours ago\n"

func awaitRemoteCommand(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func remoteActionDisabled(actions [10]components.ButtonAction, count int, id gfx.ID) bool {
	for index := 1; index < count; index++ {
		if actions[index].ID == id {
			return actions[index].Disabled
		}
	}
	return true
}

func selectRemoteRowNamed(t *testing.T, state *State, name string) {
	t.Helper()
	for _, row := range state.remote.rows {
		if row.containerID != "" && row.cells[0] == name {
			state.remote.selected = row.key
			return
		}
	}
	t.Fatalf("no container row named %q in %d rows", name, len(state.remote.rows))
}

// Starting one container must leave the other containers usable: their rows
// and footer actions stay enabled, their changes run alongside the first, and
// a change finishes while a read is in flight without losing either result.
func TestContainerActionsRunIndependently(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	startedOld := make(chan struct{})
	startedWeb := make(chan struct{})
	releaseOld := make(chan struct{})
	var (
		startsMu sync.Mutex
		starts   []string
		onceOld  sync.Once
		onceWeb  sync.Once
	)
	server := &remoteServer{containers: twoStoppedContainers}
	fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		switch {
		case strings.Contains(command, "docker start a1b2c3d4e5f6"):
			startsMu.Lock()
			starts = append(starts, "old-job")
			startsMu.Unlock()
			onceOld.Do(func() { close(startedOld) })
			<-releaseOld
			return nil, nil
		case strings.Contains(command, "docker start 0f1e2d3c4b5a"):
			startsMu.Lock()
			starts = append(starts, "web")
			startsMu.Unlock()
			onceWeb.Do(func() { close(startedWeb) })
			return nil, nil
		default:
			return server.run(ctx, command, limit)
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })

	selectRemoteRowNamed(t, state, "old-job")
	state.clickRemoteTools(hitRemoteStart)
	awaitRemoteCommand(t, startedOld, "the first container's start")
	if state.remote.loading {
		t.Fatal("a container change must not hold the listing read busy")
	}
	oldPending := remoteContainerPendingKey("a1b2c3d4e5f6")
	webPending := remoteContainerPendingKey("0f1e2d3c4b5a")
	if !state.remote.actionPending(oldPending) || state.remote.actionPending(webPending) {
		t.Fatalf("pending after starting old-job = %v, want only old-job", state.remote.pendingActions)
	}
	oldRow, _ := state.remoteSelectedRow()
	if !state.remoteRowActionPending(&oldRow, remoteContainers) {
		t.Fatal("the changing row does not report pending")
	}
	if actions, count := state.remoteToolActions(); !remoteActionDisabled(actions, count, hitRemoteStart) {
		t.Fatal("the changing container's Start stayed enabled")
	}
	// A second click on the same container is ignored while its change runs.
	state.clickRemoteTools(hitRemoteStart)

	selectRemoteRowNamed(t, state, "web")
	webRow, _ := state.remoteSelectedRow()
	if state.remoteRowActionPending(&webRow, remoteContainers) {
		t.Fatal("the other container's row reports pending")
	}
	if actions, count := state.remoteToolActions(); remoteActionDisabled(actions, count, hitRemoteStart) {
		t.Fatal("another container's Start was disabled by the first container's change")
	}
	state.clickRemoteTools(hitRemoteStart)
	awaitRemoteCommand(t, startedWeb, "the second container's start")

	// The second change finishes and refreshes while the first still runs.
	waitFor(t, state, func() bool {
		return !state.remote.actionPending(webPending) && !state.remote.loading
	})
	if !state.remote.actionPending(oldPending) {
		t.Fatal("the first container's change ended with the second's")
	}
	if !strings.Contains(state.remote.status, "web") {
		t.Fatalf("status after the second container finished = %q, want its completion", state.remote.status)
	}

	close(releaseOld)
	waitFor(t, state, func() bool {
		return !state.remote.actionPending(oldPending) && len(state.remote.pendingActions) == 0 && !state.remote.loading
	})
	if !strings.Contains(state.remote.status, "old-job") {
		t.Fatalf("status after the first container finished = %q, want its completion", state.remote.status)
	}
	startsMu.Lock()
	got := append([]string(nil), starts...)
	startsMu.Unlock()
	if len(got) != 2 || (!strings.Contains(strings.Join(got, ","), "old-job") || !strings.Contains(strings.Join(got, ","), "web")) {
		t.Fatalf("container start commands = %q, want one for each container", got)
	}
}

// A snapshot whose last read failed is not acted on until a read succeeds: the
// old guard still refuses a change with the refresh-required notice.
func TestRemoteMutationsRequireAFreshSnapshot(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{
		containers:      twoStoppedContainers,
		failures:        map[string]error{},
		psFailureOutput: "Cannot connect to the Docker daemon",
	}
	starts := 0
	var startsMu sync.Mutex
	fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		if strings.Contains(command, "docker start ") {
			startsMu.Lock()
			starts++
			startsMu.Unlock()
			return nil, nil
		}
		return server.run(ctx, command, limit)
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })

	server.mu.Lock()
	server.failures["docker ps"] = errors.New("exit status 1")
	server.mu.Unlock()
	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading && state.remote.stale })

	selectRemoteRowNamed(t, state, "old-job")
	state.clickRemoteTools(hitRemoteStart)
	if !state.remote.failed || state.remote.status != state.messages.Tools.RemoteRefreshRequired {
		t.Fatalf("stale snapshot action status = %q failed=%v, want refresh required", state.remote.status, state.remote.failed)
	}
	if len(state.remote.pendingActions) != 0 {
		t.Fatalf("a refused action left pending targets: %v", state.remote.pendingActions)
	}
	startsMu.Lock()
	ran := starts
	startsMu.Unlock()
	if ran != 0 {
		t.Fatalf("a stale snapshot started %d containers", ran)
	}
}
