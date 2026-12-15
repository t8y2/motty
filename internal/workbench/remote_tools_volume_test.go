package workbench

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/remotetools"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
)

func TestRemoteVolumeTableShowsContainersAndSorts(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.remote.tab = remoteVolumes
	state.remote.resources = []remotetools.Resource{
		{Key: "unused_v", Cells: []string{"unused_v", "local", "local"}},
		{Key: "db_v", Cells: []string{"db_v", "local", "local", "postgres"}, InUse: true},
		{Key: "app_v", Cells: []string{"app_v", "local", "local", "api, worker"}, InUse: true},
	}
	state.rebuildRemoteRows()
	columns, headings := state.objectTableSchema(remoteVolumes, 700)
	if len(headings) != 4 || headings[3] != state.messages.Tools.RemoteColContainers {
		t.Fatalf("volume headings = %q", headings)
	}
	if columns[3].Width != 0 {
		t.Fatalf("volume containers column must be flexible (Width: 0), got %+v", columns[3])
	}
	if state.remote.rows[0].cells[3] != state.messages.Tools.RemoteUnused || state.remote.rows[0].inUse {
		t.Fatalf("unused volume row = %+v", state.remote.rows[0])
	}
	if state.remote.rows[2].cells[3] != "api, worker" || !state.remote.rows[2].inUse {
		t.Fatalf("used volume row = %+v", state.remote.rows[2])
	}

	// Ascending: used volumes sorted by container names ("api, worker" before "postgres"), unused last.
	state.remote.ordering[remoteVolumes] = components.TableSortState{Column: 3, Direction: components.TableSortAscending}
	state.sortRemoteRows()
	if state.remote.rows[0].key != "app_v" || state.remote.rows[1].key != "db_v" || state.remote.rows[2].key != "unused_v" {
		t.Fatalf("volume containers ascending = %+v", state.remote.rows)
	}

	// Descending: "postgres" before "api, worker", unused still last.
	state.remote.ordering[remoteVolumes] = components.TableSortState{Column: 3, Direction: components.TableSortDescending}
	state.sortRemoteRows()
	if state.remote.rows[0].key != "db_v" || state.remote.rows[1].key != "app_v" || state.remote.rows[2].key != "unused_v" {
		t.Fatalf("volume containers descending = %+v", state.remote.rows)
	}
}

func TestRemoteVolumeInUseAndUnknownUsageCannotBeRemoved(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.remote.session = state.activeSessionID
	state.remote.collectedAt = time.Now()
	state.remote.tab = remoteVolumes
	state.remote.resources = []remotetools.Resource{
		{Key: "used_v", Cells: []string{"used_v", "local", "local", "web"}, InUse: true},
		{Key: "free_v", Cells: []string{"free_v", "local", "local"}},
		{Key: "unknown_v", Cells: []string{"unknown_v", "local", "local"}, VolumeUsageError: remotetools.ErrMalformed},
		{Key: "partial_v", Cells: []string{"partial_v", "local", "local", "web"}, InUse: true, VolumeUsageError: remotetools.ErrMalformed},
	}
	state.remote.selected = "used_v"
	state.rebuildRemoteRows()
	removeDisabled := func(actions []components.ButtonAction, count int) bool {
		for index := 0; index < count; index++ {
			if actions[index].ID == hitRemoteRemove {
				return actions[index].Disabled
			}
		}
		t.Fatal("the footer has no Remove")
		return false
	}
	actions, count := state.remoteToolActionsMode(false)
	if !removeDisabled(actions[:], count) {
		t.Fatal("an in-use volume's Remove is not disabled")
	}
	state.remote.checkedKeys = map[string]bool{"free_v": true, "used_v": true}
	actions, count = state.remoteToolActionsMode(true)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a mixed batch holding an in-use volume can be removed")
	}
	state.remote.checkedKeys = map[string]bool{"free_v": true}
	actions, count = state.remoteToolActionsMode(true)
	if removeDisabled(actions[:], count) {
		t.Fatal("a batch of unused volumes cannot be removed")
	}
	state.remote.checkedKeys = nil
	state.removeSelectedResource()
	if state.modal == modalForm || !state.remote.failed || state.remote.status != state.messages.Tools.RemoteVolumeInUseRemove {
		t.Fatalf("in-use volume removal was not refused: modal=%v status=%q", state.modal, state.remote.status)
	}

	state.remote.selected = "unknown_v"
	wantPartialCell := fmt.Sprintf(state.messages.Tools.RemoteVolumeUsagePartialFmt, "web")
	for _, row := range state.remote.rows {
		if row.key == "unknown_v" && (!row.usageUnknown || row.cells[3] != state.messages.Tools.RemoteVolumeUsageUnknown) {
			t.Fatalf("unknown volume displayed as %+v", row)
		}
		if row.key == "partial_v" && (!row.inUse || !row.usageUnknown || row.cells[3] != wantPartialCell) {
			t.Fatalf("partial-failure volume displayed as %+v, want cell %q", row, wantPartialCell)
		}
	}
	actions, count = state.remoteToolActionsMode(false)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a volume with unknown usage can be removed")
	}
	state.removeSelectedResource()
	wantStatus := state.volumeUsageErrorText(remotetools.ErrMalformed)
	if state.modal == modalForm || !state.remote.failed || state.remote.status != wantStatus {
		t.Fatalf("unknown volume removal was not refused: modal=%v status=%q", state.modal, state.remote.status)
	}
	state.remote.checkedKeys = map[string]bool{"free_v": true, "unknown_v": true}
	actions, count = state.remoteToolActionsMode(true)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a batch with unknown volume usage can be removed")
	}
	state.confirmBatchRemoveResources()
	if state.modal == modalForm || !state.remote.failed || state.remote.status != wantStatus {
		t.Fatalf("unknown batch removal was not refused: modal=%v status=%q", state.modal, state.remote.status)
	}
	state.remote.checkedKeys = nil

	state.remote.selected = "partial_v"
	state.remote.failed = false
	actions, count = state.remoteToolActionsMode(false)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a partial-failure in-use volume can be removed")
	}
	state.removeSelectedResource()
	if state.modal == modalForm || !state.remote.failed || state.remote.status != state.messages.Tools.RemoteVolumeInUseRemove {
		t.Fatalf("partial-failure in-use volume removal was not refused with in-use reason: modal=%v status=%q", state.modal, state.remote.status)
	}

	state.remote.selected = "free_v"
	state.remote.failed = false
	actions, count = state.remoteToolActionsMode(false)
	if removeDisabled(actions[:], count) {
		t.Fatal("an unused volume's Remove is disabled")
	}
}

func TestRemoteVolumeWindowSurfacesFullAndPartialUsageErrors(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{
			failures:        map[string]error{"docker ps": errors.New("exit status 1")},
			psFailureOutput: "permission denied while trying to connect to the Docker daemon socket",
		}
		fake.runCommand = server.run
		useTestApplication(state, application)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openRemoteToolsWindowTab(source, remoteVolumes, true)
		if len(state.remoteWindows) != 1 {
			t.Fatal("tools window did not open")
		}
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 1 })
		if row := w.ui.remote.rows[0]; !row.usageUnknown || row.cells[3] != w.ui.messages.Tools.RemoteVolumeUsageUnknown ||
			!w.ui.remote.failed || !strings.Contains(w.ui.remote.status, "permission denied") {
			t.Fatalf("full failure volume row = %+v, status = %q", row, w.ui.remote.status)
		}

		// Partial inspect failure: the only volume already has a known user ("web"),
		// yet another container fails inspection. The error must still surface and
		// the container list must be marked incomplete.
		delete(server.failures, "docker ps")
		server.onRun = func(command string) ([]byte, error, bool) {
			if !strings.Contains(command, "motty-vol:") {
				return nil, nil, false
			}
			if strings.Contains(command, "a1b2c3d4e5f6") && !strings.Contains(command, "0f1e2d3c4b5a") {
				return []byte("Error: No such object: a1b2c3d4e5f6\n"), errors.New("exit status 1"), true
			}
			if strings.Contains(command, "0f1e2d3c4b5a") && !strings.Contains(command, "a1b2c3d4e5f6") {
				return []byte("motty-vol:/web|pgdata,\n"), nil, true
			}
			return []byte("motty-vol:/web|pgdata,\nError: No such object: a1b2c3d4e5f6\n"), errors.New("exit status 1"), true
		}
		w.ui.refreshRemoteTools()
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 1 })
		wantPartial := fmt.Sprintf(w.ui.messages.Tools.RemoteVolumeUsagePartialFmt, "web")
		if row := w.ui.remote.rows[0]; !row.inUse || !row.usageUnknown || row.cells[3] != wantPartial ||
			!w.ui.remote.failed || !strings.Contains(w.ui.remote.status, "No such object: a1b2c3d4e5f6") {
			t.Fatalf("partial failure volume row = %+v, status = %q", row, w.ui.remote.status)
		}

		// Complete lookup with no users marks the volume unused and clears the error.
		server.onRun = nil
		w.ui.refreshRemoteTools()
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.rows) == 1 })
		if row := w.ui.remote.rows[0]; row.inUse || row.usageUnknown || row.cells[3] != w.ui.messages.Tools.RemoteUnused || w.ui.remote.failed {
			t.Fatalf("clean volume row = %+v, status = %q", row, w.ui.remote.status)
		}
	})
}
