package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/remotetools"

	"github.com/vivaui/viva/components"
)

func TestRemoteProcessColumnsSortByTheirDisplayedTypes(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.procs = []remotetools.Process{
		{PID: 2, User: "zoe", CPU: 2, Memory: 9, Elapsed: "2:00", ListeningPorts: "22, 8080", Command: "/z"},
		{PID: 10, User: "Alice", CPU: 12, Memory: 3, Elapsed: "1-00:00:00", Command: "/a"},
		{PID: 100, User: "bob", CPU: 9, Memory: 12, Elapsed: "01:02:03", ListeningPorts: "443", Command: "/b"},
	}
	state.remote.selected = "10"
	for column, want := range [][2]string{{"2", "100"}, {"10", "2"}, {"2", "10"}, {"10", "100"}, {"2", "10"}, {"2", "100"}, {"10", "2"}} {
		for i, direction := range []components.TableSortDirection{components.TableSortAscending, components.TableSortDescending} {
			state.remote.ordering[remoteProcesses] = components.TableSortState{Column: column, Direction: direction}
			state.rebuildRemoteRows()
			if state.remote.rows[0].key != want[i] {
				t.Fatalf("column=%d direction=%v: first=%v want=%s", column, direction, state.remote.rows[0], want[i])
			}
			if selected, ok := state.selectedProcess(); !ok || selected.PID != 10 {
				t.Fatal("sorting changed the selected operation target")
			}
		}
	}
}

func TestRemoteImageSizeAndCreationSortNumericallyWithMissingValuesLast(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteImages
	state.remote.resources = []remotetools.Resource{
		{Key: "a", Cells: []string{"a", "aa", "9GB", "2 weeks ago"}, InUse: true},
		{Key: "b", Cells: []string{"b", "bb", "800MB", "3 months ago"}},
		{Key: "c", Cells: []string{"c", "cc", "1.5GB", "About a minute ago"}, InUse: true},
		{Key: "missing", Cells: []string{"missing", "zz", "N/A", "N/A"}},
	}
	for _, test := range []struct {
		column    int
		direction components.TableSortDirection
		first     string
	}{
		{2, components.TableSortAscending, "b"}, {2, components.TableSortDescending, "a"},
		{3, components.TableSortAscending, "b"}, {3, components.TableSortDescending, "c"},
	} {
		state.remote.ordering[remoteImages] = components.TableSortState{Column: test.column, Direction: test.direction}
		state.rebuildRemoteRows()
		if state.remote.rows[0].key != test.first || state.remote.rows[3].key != "missing" {
			t.Fatalf("%+v: rows=%+v", test, state.remote.rows)
		}
	}
}

func TestRemoteSortCoversWholeSnapshotAndKeepsConfirmationTarget(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.procs = nil
	for i := 0; i < 30; i++ {
		state.remote.procs = append(state.remote.procs, remotetools.Process{PID: 1000 - i, User: "same", CPU: float64(i), Elapsed: "00:01", Command: "worker"})
	}
	state.rebuildRemoteRows()
	state.remote.procs[0].StartIdentity = "linux:12345678-1234-1234-1234-123456789abc:100001"
	state.rebuildRemoteRows()
	state.remote.selected = remotetools.ProcessKey(state.remote.procs[0])
	remoteToolsPaint(t, state)
	if scroll := state.remote.tableScroll; scroll != nil {
		scroll.ScrollTo(100)
	}
	clickRemoteToolsHeader(t, state, remoteTableHeaderID(remoteProcesses, 0))
	if state.remote.rows[0].key != "971" {
		t.Fatal("PID sorted lexically or sorted only visible rows")
	}
	remoteToolsPaint(t, state)
	if scroll := state.remote.tableScroll; scroll != nil && scroll.Offset != 0 {
		t.Fatalf("sort did not return the table to the top: offset %g", scroll.Offset)
	}
	clickRemoteToolsAction(t, state, hitRemoteKill)
	if state.modal != modalForm || !strings.Contains(state.form.description, "1000") {
		t.Fatal("confirmation targeted a row index instead of the selected PID")
	}
	state.Click(hitFormCancel)
}

func TestRemoteSortSurvivesRefreshAndIsRememberedForEachTab(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	clickRemoteToolsHeader(t, state, remoteTableHeaderID(remoteProcesses, 1))
	clickRemoteToolsHeader(t, state, remoteTableHeaderID(remoteProcesses, 1)) // username descending
	selectedOrder := state.remote.tableSort()
	clickRemoteToolsInterval(t, state, 0)
	state.tickRemoteRefresh(5 * time.Second)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if state.remote.tableSort() != selectedOrder || state.remote.rows[0].cells[0] != "2211" {
		t.Fatal("auto refresh reset the selected column or direction")
	}
	cState, _, _ := openRemoteContainersDialog(t)
	for column := 0; column < remoteColumnCounts[remoteContainers]; column++ {
		clickRemoteToolsHeader(t, cState, remoteTableHeaderID(remoteContainers, column))
		if order := cState.remote.tableSort(); order.Column != column || order.Direction != components.TableSortAscending {
			t.Fatal("Docker header did not start in ascending order")
		}
		clickRemoteToolsHeader(t, cState, remoteTableHeaderID(remoteContainers, column))
		if cState.remote.tableSort().Direction != components.TableSortDescending {
			t.Fatal("Docker header did not switch to descending")
		}
	}
	containerOrder := cState.remote.tableSort()
	clickSettingsChoice(t, cState, cState.messages.Tools.RemoteTabImages)
	waitFor(t, cState, func() bool { return !cState.remote.loading })
	clickSettingsChoice(t, cState, cState.messages.Tools.RemoteTabContainers)
	waitFor(t, cState, func() bool { return !cState.remote.loading })
	if cState.remote.tableSort() != containerOrder {
		t.Fatal("switching tabs discarded the container table's ordering")
	}
}

func TestRemoteSortValueParsers(t *testing.T) {
	for _, test := range []struct {
		value string
		parse func(string) (float64, bool)
		want  float64
		valid bool
	}{
		{"10-02:03:04", remoteElapsedSeconds, 10*86400 + 2*3600 + 3*60 + 4, true},
		{"02:10", remoteElapsedSeconds, 130, true}, {"-", remoteElapsedSeconds, 0, false},
		{"1.5 GiB", remoteSizeBytes, 1.5 * (1 << 30), true}, {"900MB", remoteSizeBytes, 9e8, true}, {"N/A", remoteSizeBytes, 0, false},
		{"About an hour ago", remoteCreatedAge, 3600, true}, {"Less than a second ago", remoteCreatedAge, 0, true},
		{"3 months ago", remoteCreatedAge, 90 * 86400, true}, {"unknown", remoteCreatedAge, 0, false},
		{"12.5MiB / 7.6GiB", remoteContainerMemoryBytes, 12.5 * (1 << 20), true}, {"—", remoteContainerMemoryBytes, 0, false},
	} {
		t.Run(fmt.Sprintf("%s/%v", test.value, test.want), func(t *testing.T) {
			got, ok := test.parse(test.value)
			if ok != test.valid || ok && got != test.want {
				t.Fatalf("got %v,%v want %v,%v", got, ok, test.want, test.valid)
			}
		})
	}
}

// The images table says which images a container uses, after the age,
// from the engine's container count or the containers' image references.
func TestRemoteImageTableShowsWhichImagesAreInUse(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteImages
	state.remote.resources = []remotetools.Resource{
		{Key: "used", Cells: []string{"used:1", "aaaaaaaaaaaa", "1GB", "1 day ago"}, InUse: true},
		{Key: "free", Cells: []string{"free:1", "bbbbbbbbbbbb", "2GB", "2 days ago"}},
		{Key: "old", Cells: []string{"old:1", "cccccccccccc", "3GB", "3 days ago"}},
	}
	state.rebuildRemoteRows()
	_, headings := state.objectTableSchema(remoteImages, 1000)
	if len(headings) != 5 || headings[3] != state.messages.Tools.RemoteColCreated || headings[4] != state.messages.Tools.RemoteColUsage {
		t.Fatalf("image headings = %q", headings)
	}
	if row := state.remote.rows[0]; row.cells[2] != "1GB" || row.cells[3] != "1 day ago" || row.cells[4] != state.messages.Tools.RemoteColInUse || !row.inUse {
		t.Fatalf("image row = %+v", row)
	}
	state.remote.ordering[remoteImages] = components.TableSortState{Column: 4, Direction: components.TableSortAscending}
	state.sortRemoteRows()
	if state.remote.rows[0].key != "free" || state.remote.rows[2].key != "used" {
		t.Fatalf("usage sort = %+v", state.remote.rows)
	}
	state.remote.ordering[remoteImages] = components.TableSortState{Column: 4, Direction: components.TableSortDescending}
	state.sortRemoteRows()
	if state.remote.rows[0].key != "used" || state.remote.rows[2].key != "old" {
		t.Fatalf("usage descending sort = %+v", state.remote.rows)
	}
}

// An image a container uses cannot be removed, neither from its row, the
// footer nor a batch selection.
func TestRemoteImageInUseCannotBeRemoved(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteImages
	state.remote.resources = []remotetools.Resource{
		{Key: "used:1", Cells: []string{"used:1", "aaaaaaaaaaaa", "1GB", "1 day ago"}, InUse: true},
		{Key: "free:1", Cells: []string{"free:1", "bbbbbbbbbbbb", "2GB", "2 days ago"}},
	}
	state.remote.selected = "used:1"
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
		t.Fatal("an in-use image's Remove is not disabled")
	}
	state.remote.checkedKeys = map[string]bool{"used:1": true}
	actions, count = state.remoteToolActionsMode(true)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a batch holding an in-use image can be removed")
	}
	state.remote.checkedKeys = map[string]bool{"free:1": true, "used:1": true}
	actions, count = state.remoteToolActionsMode(true)
	if !removeDisabled(actions[:], count) {
		t.Fatal("a mixed batch holding an in-use image can be removed")
	}
	state.remote.checkedKeys = map[string]bool{"free:1": true}
	actions, count = state.remoteToolActionsMode(true)
	if removeDisabled(actions[:], count) {
		t.Fatal("a batch of unused images cannot be removed")
	}
	// A direct action still refuses instead of asking.
	state.remote.checkedKeys = nil
	state.clickRemoteTools(hitRemoteRemove)
	if state.modal == modalForm || !state.remote.failed || state.remote.status != state.messages.Tools.RemoteImageInUseRemove {
		t.Fatalf("in-use removal was not refused: modal=%v status=%q", state.modal, state.remote.status)
	}
	// An unused image keeps its Remove.
	state.remote.selected = "free:1"
	state.remote.failed = false
	actions, count = state.remoteToolActionsMode(false)
	if removeDisabled(actions[:], count) {
		t.Fatal("an unused image's Remove is disabled")
	}
}

func TestRemoteVolumeTableShowsContainersAndSorts(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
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

func TestRemoteVolumeInUseCannotBeRemoved(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteVolumes
	state.remote.resources = []remotetools.Resource{
		{Key: "used_v", Cells: []string{"used_v", "local", "local", "web"}, InUse: true},
		{Key: "free_v", Cells: []string{"free_v", "local", "local"}},
		{Key: "unknown_v", Cells: []string{"unknown_v", "local", "local"}, VolumeUsageError: remotetools.ErrMalformed},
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
	state.clickRemoteTools(hitRemoteRemove)
	if state.modal == modalForm || !state.remote.failed || state.remote.status != state.messages.Tools.RemoteVolumeInUseRemove {
		t.Fatalf("in-use volume removal was not refused: modal=%v status=%q", state.modal, state.remote.status)
	}
	state.remote.selected = "unknown_v"
	for _, row := range state.remote.rows {
		if row.key == "unknown_v" && (!row.usageUnknown || row.cells[3] != state.messages.Tools.RemoteVolumeUsageUnknown) {
			t.Fatalf("unknown volume displayed as %+v", row)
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

	state.remote.selected = "free_v"
	state.remote.failed = false
	actions, count = state.remoteToolActionsMode(false)
	if removeDisabled(actions[:], count) {
		t.Fatal("an unused volume's Remove is disabled")
	}
}
