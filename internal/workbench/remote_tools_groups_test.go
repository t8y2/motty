package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// The shared paint helpers were pruned from this package, so the group tests
// carry their own.
var groupToolsPageSize = gfx.Size{Width: 1400, Height: 900}

func paintGroupToolsPage(t testing.TB, state *State) *gfx.Canvas {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, groupToolsPageSize)
	return &canvas
}

func groupToolsPageHasText(canvas *gfx.Canvas, text string) bool {
	for _, painted := range canvas.Texts() {
		if strings.Contains(painted.Value, text) {
			return true
		}
	}
	return false
}

const groupToolsInspect = `[{"Name":"app_default","Id":"aaaaaaaaaaaa` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `",` +
	`"IPAM":{"Config":[{"Subnet":"172.18.0.0/16"}]},` +
	`"Containers":{"9a4f1b2c8e01` + "0000000000000000000000000000000000000000000000000000" + `":` +
	`{"Name":"shop-api","IPv4Address":"172.18.0.2/16","MacAddress":"02:42:ac:12:00:02"}}},` +
	`{"Name":"host","Id":"bbbbbbbbbbbb` + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" + `",` +
	`"IPAM":{"Config":null},"Containers":{}}]`

const groupToolsListing = "aaaaaaaaaaaa|app_default|bridge|local\nbbbbbbbbbbbb|host|host|local\n"

const groupToolsContainerLine = "9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours|0.0.0.0:8080->8080/tcp|app_default|" +
	`{"com.docker.compose.project":"shop","com.docker.compose.service":"api"}`

// groupToolsMountSource is longer than the overview's value column, so the row
// can only show it in part.
const groupToolsMountSource = "/home/cheese/docker/kafka/kafka-data-with-a-name-far-longer-than-the-row-shows/kraft-combined-logs"

// groupToolsDetails is what docker inspect prints for the listed container.
const groupToolsDetails = `[{"Created":"2026-12-01T03:26:11.000000000Z",` +
	`"Image":"sha256:5c78edb6f4111111111111111111111111111111111111111111111111111111",` +
	`"Config":{"Entrypoint":["/__cacert_entrypoint.sh"],"Cmd":["./etc/kafka/docker/run"]},` +
	`"Mounts":[{"Type":"bind","Source":"` + groupToolsMountSource + `","Destination":"/tmp/kraft-combined-logs","RW":true}],` +
	`"NetworkSettings":{"Networks":{"app_default":{"IPAddress":"172.18.0.2"}}},` +
	`"HostConfig":{"RestartPolicy":{"Name":"unless-stopped","MaximumRetryCount":0}}}]`

// openGroupToolsTab opens the container tools on a tab whose listing has two
// rows, only the first of which anything uses.
func openGroupToolsTab(t *testing.T, tab remoteTab) (*State, *fakeConn) {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "{{json .NetworkSettings.Networks}}"):
			return []byte(`{"app_default":{"IPAddress":"172.18.0.2","Gateway":"172.18.0.1",` +
				`"MacAddress":"02:42:ac:12:00:02","Aliases":["shop-api"]}}`), nil
		case strings.Contains(command, "network ls") && strings.Contains(command, "{{.Name}}|{{.Driver}}") &&
			!strings.Contains(command, "{{.ID}}") && !strings.Contains(command, "{{.Scope}}"):
			// The details' own network listing: name and driver, nothing else.
			return []byte("bridge|bridge\napp_default|bridge\nhost|host\n"), nil
		case strings.Contains(command, "docker network ls"):
			return []byte(groupToolsListing), nil
		case strings.Contains(command, "docker network inspect"):
			return []byte(groupToolsInspect), nil
		case strings.Contains(command, "docker images"):
			return []byte("sha256:1111111111|shop/api:v2|180 MB|3 days|1\n" +
				"sha256:2222222222|shop/web:v2|90 MB|3 days|0\n"), nil
		case strings.Contains(command, "docker volume ls"):
			return []byte("shop_data|local|/var/lib/docker/volumes/shop_data/_data\n" +
				"spare_data|local|/var/lib/docker/volumes/spare_data/_data\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte(groupToolsContainerLine + "\n"), nil
		case strings.Contains(command, "docker inspect ") && !strings.Contains(command, "--format"):
			return []byte(groupToolsDetails), nil
		case strings.Contains(command, "docker stats") && strings.Contains(command, "9a4f1b2c8e01 2>&1"):
			// The details sample one container of its own.
			return []byte("9a4f1b2c8e01|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, tab, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	return state, fake
}

func TestNetworkGroupsExpandShowsAttachedContainers(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteNetworks)
	view := &state.remote
	if len(view.rows) != 2 || view.rows[0].kind != remoteRowResourceGroup || view.rows[0].memberCount != 1 {
		t.Fatalf("collapsed network rows = %+v", view.rows)
	}
	if view.rows[0].expanded || view.rows[1].memberCount != 0 {
		t.Fatalf("networks must start folded: %+v", view.rows)
	}
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	if len(view.rows) != 3 || view.rows[1].kind != remoteRowContainerChild {
		t.Fatalf("expanded network rows = %+v", view.rows)
	}
	child := view.rows[1]
	if child.parentKey != "aaaaaaaaaaaa" || child.cells[0] != "shop-api" || !child.listed {
		t.Fatalf("member row = %+v", child)
	}
	if child.ipv4 != "172.18.0.2" || child.mac != "02:42:ac:12:00:02" {
		t.Fatalf("member address = %+v", child)
	}
	// The port tip names the network the member hangs under, as the container
	// tab's own tip names the networks of its row.
	if child.networks != "app_default" {
		t.Fatalf("member networks = %q, want the network it hangs under", child.networks)
	}
	if child.cells[4] != "shop/api:v2" || child.cells[5] != "0.0.0.0:8080->8080/tcp" {
		t.Fatalf("member facts = %+v", child.cells[:6])
	}
	canvas := paintGroupToolsPage(t, state)
	for _, text := range []string{"shop-api", "172.18.0.2", "02:42:ac:12:00:02", "shop/api:v2"} {
		if !groupToolsPageHasText(canvas, text) {
			t.Errorf("the painted member line has no %q", text)
		}
	}
}

func TestImageGroupsExpandShowsContainersBuiltFromThem(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteImages)
	view := &state.remote
	if len(view.rows) != 2 || view.rows[0].memberCount != 1 || view.rows[1].memberCount != 0 {
		t.Fatalf("image rows = %+v", view.rows)
	}
	if view.rows[0].cells[0] != "shop/api:v2" {
		t.Fatalf("first image = %+v", view.rows[0].cells[:5])
	}
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	if len(view.rows) != 3 || view.rows[1].kind != remoteRowContainerChild {
		t.Fatalf("expanded image rows = %+v", view.rows)
	}
	child := view.rows[1]
	if child.cells[0] != "shop-api" || child.state != "running" || child.cells[4] != "shop/api:v2" {
		t.Fatalf("image member = %+v", child)
	}
	// The unused image folds nothing open.
	state.clickRemoteTools(hitRemoteRowExpand.At(2))
	if rows := view.rows; len(rows) != 3 {
		t.Fatalf("an unused image opened: %+v", rows)
	}
}

func TestGroupSearchExpandsOnlyTheMatchingMembers(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteNetworks)
	state.remote.searches[remoteNetworks].queryEditor().Insert("shop-api")
	state.rebuildRemoteRows()
	rows := state.remote.rows
	if len(rows) != 2 || !rows[0].expanded || rows[1].kind != remoteRowContainerChild {
		t.Fatalf("search rows = %+v", rows)
	}
	if state.remote.sourceTotal != 2 {
		t.Fatalf("the search counts %d source entries, want the two networks", state.remote.sourceTotal)
	}
	state.clearRemoteSearch()
	if rows := state.remote.rows; len(rows) != 2 || rows[0].expanded {
		t.Fatalf("clearing the search kept it folded: %+v", rows)
	}
}

func TestGroupSortKeepsMembersUnderTheirResource(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteNetworks)
	state.ensureRemoteMaps()
	state.remote.resourceExpanded[state.resourceGroupKey("aaaaaaaaaaaa")] = true
	state.remote.ordering[remoteNetworks] = components.TableSortState{
		Column: 0, Direction: components.TableSortDescending,
	}
	state.rebuildRemoteRows()
	rows := state.remote.rows
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].key != "bbbbbbbbbbbb" {
		t.Fatalf("descending order did not put host first: %+v", rows)
	}
	if rows[1].key != "aaaaaaaaaaaa" || rows[2].kind != remoteRowContainerChild {
		t.Fatalf("a member left its resource: %+v", rows)
	}
}

func TestGroupMembersDoNotJoinTheBatchSelection(t *testing.T) {
	for _, tab := range []remoteTab{remoteNetworks, remoteImages} {
		t.Run(fmt.Sprint(tab), func(t *testing.T) {
			state, _ := openGroupToolsTab(t, tab)
			state.clickRemoteTools(hitRemoteRowExpand.At(0))
			state.clickRemoteTools(hitRemoteSelectAll)
			if checked := state.checkedCount(); checked != 2 {
				t.Fatalf("select all checked %d entries, want the two resources", checked)
			}
			for key := range state.remote.checkedKeys {
				if strings.HasPrefix(key, containerChildRowPrefix) {
					t.Fatalf("a member was checked: %q", key)
				}
			}
		})
	}
}

func TestGroupExpansionSurvivesATabSwitch(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteImages)
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	state.storeRemoteTab(remoteImages)
	state.remote.resourceGroups, state.remote.resources, state.remote.containers = nil, nil, nil
	state.restoreRemoteTab(remoteImages)
	state.rebuildRemoteRows()
	rows := state.remote.rows
	if len(rows) != 3 || !rows[0].expanded || rows[1].kind != remoteRowContainerChild {
		t.Fatalf("a tab switch folded the tree: %+v", rows)
	}
}

func TestGroupExpandAllSkipsResourcesNobodyUses(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteNetworks)
	state.clickRemoteTools(hitRemoteRowExpand.At(1))
	if rows := state.remote.rows; len(rows) != 2 || rows[1].expanded {
		t.Fatalf("an empty network opened: %+v", rows)
	}
	state.clickRemoteTools(hitRemoteGroupExpandAll)
	if rows := state.remote.rows; len(rows) != 3 || !rows[0].expanded || rows[1].kind != remoteRowContainerChild {
		t.Fatalf("expand all = %+v", rows)
	}
	state.clickRemoteTools(hitRemoteGroupCollapseAll)
	if rows := state.remote.rows; len(rows) != 2 || rows[0].expanded {
		t.Fatalf("collapse all = %+v", rows)
	}
}

// A member row is a container, so the tab's actions address that container
// rather than the resource it hangs under: details open, remove asks about the
// container, and the terminal actions hold the member row's own key.
func TestGroupMemberRowActsOnItsContainer(t *testing.T) {
	for _, tab := range []remoteTab{remoteImages, remoteNetworks} {
		t.Run(fmt.Sprint(tab), func(t *testing.T) {
			state, _ := openGroupToolsTab(t, tab)
			view := &state.remote
			state.clickRemoteTools(hitRemoteRowExpand.At(0))
			child := view.rows[1]
			view.selected = child.key
			container, ok := state.selectedGroupChildContainer()
			if !ok {
				t.Fatalf("the member row does not resolve to a container: %+v", child)
			}
			if key := state.containerRowKey(container.ID); key != child.key {
				t.Fatalf("the action holds %q, want the member row %q", key, child.key)
			}
			state.clickRemoteRowAction(hitRemoteContainerDetails)
			if !view.containerDetails.open {
				t.Fatal("the details action did not open the container")
			}
			state.closeRemoteContainerDetails()
			state.clickRemoteRowAction(hitRemoteShell)
			if !view.actionPending(remoteContainerPendingKey(container.ID)) {
				t.Fatal("the shell action did not reach the member's container")
			}
			waitFor(t, state, func() bool { return len(state.remote.pendingActions) == 0 && !state.remote.loading })
			view.status, view.failed = "", false
			state.clickRemoteRowAction(hitRemoteRemove)
			if view.status == state.messages.Tools.RemoteNeedSelection {
				t.Fatal("remove asked for a row the member row already is")
			}
			if state.modal != modalForm {
				t.Fatalf("remove left modal %d, want the container confirmation", state.modal)
			}
		})
	}
}

// openGroupMemberDetails opens the first member's details from a resource tab,
// where the tab itself sampled no usage.
func openGroupMemberDetails(t *testing.T, tab remoteTab) (*State, *fakeConn) {
	t.Helper()
	state, fake := openGroupToolsTab(t, tab)
	view := &state.remote
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	if len(view.rows) < 2 || view.rows[1].kind != remoteRowContainerChild {
		t.Fatalf("rows = %+v", view.rows)
	}
	view.selected = view.rows[1].key
	container, ok := state.selectedGroupChildContainer()
	if !ok {
		t.Fatalf("the member row does not resolve to a container: %+v", view.rows[1])
	}
	state.openRemoteContainerDetails(container)
	t.Cleanup(func() { state.closeRemoteContainerDetails() })
	return state, fake
}

// A resource tab samples no usage, so the details ask docker stats for the one
// container they show rather than leaving every figure a dash.
func TestAGroupMemberDetailsSampleTheirContainersUsage(t *testing.T) {
	state, _ := openGroupMemberDetails(t, remoteImages)
	waitFor(t, state, func() bool { return state.remote.containerDetails.usageKnown })
	details := &state.remote.containerDetails
	if details.usage.CPUPercent != 1.25 || details.usage.PIDs != "5" {
		t.Fatalf("usage = %+v", details.usage)
	}
	if usage, ok := state.remote.containerUsage["9a4f1b2c8e01"]; !ok || usage.MemoryUsed != "12.5MiB" {
		t.Fatalf("the sample did not reach the listing's own figures: %+v", usage)
	}
}

// The overview trims a mount path to its column, so the row carries the whole
// path as the text an ellipsis tooltip shows.
func TestATrimmedOverviewValueKeepsItsWholeText(t *testing.T) {
	state, _ := openGroupMemberDetails(t, remoteImages)
	waitFor(t, state, func() bool { return state.remote.containerDetails.inspectLoaded })
	canvas := paintGroupToolsPage(t, state)
	trimmed := false
	for _, painted := range canvas.Texts() {
		if strings.HasPrefix(painted.Value, groupToolsMountSource[:24]) && strings.HasSuffix(painted.Value, "…") {
			trimmed = true
			break
		}
	}
	if !trimmed {
		t.Fatalf("the mount path is not drawn trimmed")
	}
}

// A pill only offers its whole address when the row had to cut it: a port that
// fits asks for no tooltip.
func TestAPillHintAppearsOnlyWhereTheRowCutsIt(t *testing.T) {
	const address = "0.0.0.0:8848->8848/tcp"
	for _, c := range []struct {
		width float32
		want  bool
	}{
		{width: 400, want: false},
		{width: 60, want: true},
	} {
		var canvas gfx.Canvas
		owner := gfx.Scope(1)
		canvas.SetHoverHintOwner(owner)
		hintRemotePillValue(&canvas, address, gfx.TextStyle{Size: 11, Mono: true},
			gfx.Rect{Width: c.width, Height: 20}, false)
		if got := canvas.HoverHintAt(owner, 1, 1).Text != ""; got != c.want {
			t.Errorf("width %v: hint = %v, want %v", c.width, got, c.want)
		}
	}
}

// The network tab reads where the container is attached, and the two changes it
// offers run the engine's own commands.
func TestAContainerJoinsAndLeavesANetwork(t *testing.T) {
	state, fake := openGroupMemberDetails(t, remoteImages)
	details := &state.remote.containerDetails
	waitFor(t, state, func() bool { return state.remote.containerDetails.usageKnown })
	waitFor(t, state, func() bool { return state.remote.containerDetails.inspectLoaded })

	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsNetworks)
	waitFor(t, state, func() bool { return state.remote.containerDetails.networksLoaded })
	if len(details.networks.Attached) != 1 {
		t.Fatalf("attached = %+v", details.networks.Attached)
	}
	link := details.networks.Attached[0]
	if link.Name != "app_default" || link.IPAddress != "172.18.0.2" || link.Gateway != "172.18.0.1" {
		t.Fatalf("endpoint = %+v", link)
	}
	if len(details.networks.Available) != 3 {
		t.Fatalf("available = %+v", details.networks.Available)
	}

	var mu sync.Mutex
	var ran []string
	inner := fake.runCommand
	fake.runCommand = func(ctx context.Context, command string, max int) ([]byte, error) {
		mu.Lock()
		ran = append(ran, command)
		mu.Unlock()
		return inner(ctx, command, max)
	}
	sawCommand := func(want string) bool {
		deadline := time.Now().Add(waitBudget())
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, command := range ran {
				if strings.Contains(command, want) {
					mu.Unlock()
					return true
				}
			}
			mu.Unlock()
			state.Wake()
			time.Sleep(2 * time.Millisecond)
		}
		return false
	}

	state.askJoinContainerNetwork()
	state.form.set(0, "app_default")
	state.form.set(1, "172.18.0.9")
	state.submitForm()
	if !sawCommand("docker network connect --ip 172.18.0.9 app_default 9a4f1b2c8e01") {
		t.Fatal("joining a network did not reach the engine")
	}
	// The change reads the listing and the endpoints again before the next one.
	waitFor(t, state, func() bool {
		return !state.remote.loading && !state.remote.stale && len(state.remote.pendingActions) == 0 &&
			!details.networksLoading && !details.networksFailed
	})

	state.askLeaveContainerNetwork("app_default")
	state.submitForm()
	if !sawCommand("docker network disconnect app_default 9a4f1b2c8e01") {
		t.Fatal("leaving a network did not reach the engine")
	}
}

// groupToolsAddressing is what docker network inspect reports once another
// container already holds an address on the network.
const groupToolsAddressing = `[{"Name":"app_default",` +
	`"IPAM":{"Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]},` +
	`"Containers":{"9a4f1b2c8e01":{"Name":"shop-api","IPv4Address":"172.18.0.2/16"},` +
	`"bbbbbbbbbbbb":{"Name":"shop-web","IPv4Address":"172.18.0.3/16"}}}]`

// A static address is checked against its network before it is sent: its
// subnet, its gateway and the addresses already in use.
func TestAStaticAddressIsCheckedBeforeItIsSent(t *testing.T) {
	state, fake := openGroupMemberDetails(t, remoteImages)
	inner := fake.runCommand
	fake.runCommand = func(ctx context.Context, command string, max int) ([]byte, error) {
		if strings.Contains(command, "docker network inspect") {
			return []byte(groupToolsAddressing), nil
		}
		return inner(ctx, command, max)
	}
	details := &state.remote.containerDetails
	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsNetworks)
	waitFor(t, state, func() bool { return details.networksLoaded })
	if got := details.networks.Addressing["app_default"].Gateway; got != "172.18.0.1" {
		t.Fatalf("the network's addressing = %+v", details.networks.Addressing)
	}

	m := state.messages.Tools
	state.askJoinContainerNetwork()
	state.form.set(0, "app_default")
	state.form.set(1, "172.18.0.3")
	state.submitForm()
	if want := fmt.Sprintf(m.RemoteContainerNetworkAddressTakenFmt, "172.18.0.3", "shop-web"); state.form.dialogError != want {
		t.Fatalf("a taken address = %q, want %q", state.form.dialogError, want)
	}
	if state.modal != modalForm {
		t.Fatalf("the form closed on a refused address: modal %d", state.modal)
	}

	state.form.set(1, "172.18.0.1")
	state.submitForm()
	if state.form.dialogError != m.RemoteContainerNetworkAddressReserved {
		t.Fatalf("the gateway = %q, want it refused", state.form.dialogError)
	}

	state.form.set(1, "10.0.0.5")
	state.submitForm()
	if want := fmt.Sprintf(m.RemoteContainerNetworkAddressOutsideFmt, "10.0.0.5", "172.18.0.0/16"); state.form.dialogError != want {
		t.Fatalf("an address outside the subnet = %q, want %q", state.form.dialogError, want)
	}

	// The free address goes through, and the form gives way to the tools.
	state.form.set(1, "172.18.0.9")
	state.submitForm()
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.pendingActions) == 0 })
}

// A form opened over the details dialog keeps the keyboard in its own scope:
// the details controls beneath it stay in the dialog scope, so a press or Tab
// cannot reach them while the form is on top.
func TestFormOverDetailsTrapsFocusInItsOwnScope(t *testing.T) {
	state, _ := openGroupMemberDetails(t, remoteImages)
	details := &state.remote.containerDetails
	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsNetworks)
	waitFor(t, state, func() bool { return details.networksLoaded })
	state.askJoinContainerNetwork()
	if state.modal != modalForm {
		t.Fatalf("modal = %d, want the join form", state.modal)
	}
	canvas := paintGroupToolsPage(t, state)
	if canvas.TrappedFocusScope() != formDialogScope {
		t.Fatalf("trapped scope = %v, want the form's own scope %v", canvas.TrappedFocusScope(), formDialogScope)
	}
	var formHit, detailsHit bool
	for _, hit := range canvas.Hits() {
		switch hit.ID {
		case hitFormSubmit:
			formHit = true
			if hit.Scope != formDialogScope {
				t.Fatalf("form control is in scope %v, want %v", hit.Scope, formDialogScope)
			}
		case hitRemoteContainerDetailsClose:
			detailsHit = true
			if hit.Scope != dialogScope {
				t.Fatalf("details close is in scope %v, want %v", hit.Scope, dialogScope)
			}
		}
	}
	if !formHit || !detailsHit {
		t.Fatalf("missing hits: form=%v details=%v", formHit, detailsHit)
	}
	// Cancelling the form returns to the details dialog it came from.
	state.Click(hitFormCancel)
	if state.modal != modalRemoteTools || !state.remote.containerDetails.open {
		t.Fatalf("after cancel modal=%d detailsOpen=%v", state.modal, state.remote.containerDetails.open)
	}
}

// A network action reports its result in the details tab that started it: a
// success survives the reload that follows, and a failure shows the reason there
// rather than only in the tools status line behind the dialog.
func TestNetworkActionFeedbackIsVisibleInContainerDetails(t *testing.T) {
	state, fake := openGroupMemberDetails(t, remoteImages)
	details := &state.remote.containerDetails
	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsNetworks)
	waitFor(t, state, func() bool { return details.networksLoaded })
	m := state.messages.Tools

	state.askJoinContainerNetwork()
	state.form.set(0, "app_default")
	state.submitForm()
	done := fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteContainerNetworkJoin+" app_default")
	waitFor(t, state, func() bool {
		return !state.remote.loading && !details.networksLoading && details.networksLoaded && details.networksNotice == done
	})
	if canvas := paintGroupToolsPage(t, state); !groupToolsPageHasText(canvas, done) {
		t.Fatalf("the join result is not painted in the details tab")
	}

	inner := fake.runCommand
	fake.runCommand = func(ctx context.Context, command string, max int) ([]byte, error) {
		if strings.Contains(command, "docker network connect") {
			return []byte("Error response from daemon: network is busy"), errors.New("exit status 1")
		}
		return inner(ctx, command, max)
	}
	state.askJoinContainerNetwork()
	state.form.set(0, "app_default")
	state.submitForm()
	waitFor(t, state, func() bool { return !state.remote.loading && details.networksFailed && details.networksLoaded })
	if !strings.Contains(details.networksStatus, "network is busy") {
		t.Fatalf("details status = %q, want the failure reason", details.networksStatus)
	}
	if details.networksNotice != "" {
		t.Fatalf("a failed action kept the previous notice %q", details.networksNotice)
	}
	if canvas := paintGroupToolsPage(t, state); !groupToolsPageHasText(canvas, details.networksStatus) {
		t.Fatalf("the failure %q is not painted in the details tab", details.networksStatus)
	}
}

// Readdressing leaves and rejoins the network; when the join fails, the
// container is put back on its previous address and the error is reported.
func TestReaddressFailureRestoresThePreviousNetworkAddress(t *testing.T) {
	state, fake := openGroupMemberDetails(t, remoteImages)
	details := &state.remote.containerDetails
	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsNetworks)
	waitFor(t, state, func() bool { return details.networksLoaded })

	var mu sync.Mutex
	var commands []string
	inner := fake.runCommand
	fake.runCommand = func(ctx context.Context, command string, max int) ([]byte, error) {
		mu.Lock()
		commands = append(commands, command)
		mu.Unlock()
		switch {
		case strings.Contains(command, "docker network connect --ip 172.18.0.9"):
			return []byte("Error response from daemon: address already in use"), errors.New("exit status 1")
		case strings.Contains(command, "docker network connect --ip 172.18.0.2"):
			return nil, nil
		case strings.Contains(command, "docker network disconnect app_default"):
			return nil, nil
		default:
			return inner(ctx, command, max)
		}
	}
	state.askReaddressContainerNetwork("app_default", "172.18.0.2")
	state.form.set(0, "172.18.0.9")
	state.submitForm()
	waitFor(t, state, func() bool { return !state.remote.loading && details.networksFailed })
	mu.Lock()
	seen := append([]string(nil), commands...)
	mu.Unlock()
	restored := false
	for _, command := range seen {
		if strings.Contains(command, "docker network connect --ip 172.18.0.2 app_default") {
			restored = true
		}
	}
	if !restored {
		t.Fatalf("the previous address was not restored: commands = %q", seen)
	}
	if !strings.Contains(details.networksStatus, "address already in use") {
		t.Fatalf("details status = %q, want the join failure", details.networksStatus)
	}
}

// The networks tab's Usage column sorts by the derived running summary and is
// searchable like any other cell.
func TestNetworkUsageSortsAndMatchesSearch(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteNetworks)
	state.remote.ordering[remoteNetworks] = components.TableSortState{
		Column: 2, Direction: components.TableSortAscending,
	}
	state.rebuildRemoteRows()
	if rows := state.remote.rows; len(rows) != 2 || rows[0].key != "bbbbbbbbbbbb" {
		t.Fatalf("ascending usage did not put the unused network first: %+v", rows)
	}
	state.remote.ordering[remoteNetworks] = components.TableSortState{
		Column: 2, Direction: components.TableSortDescending,
	}
	state.rebuildRemoteRows()
	if rows := state.remote.rows; len(rows) != 2 || rows[0].key != "aaaaaaaaaaaa" {
		t.Fatalf("descending usage did not put the used network first: %+v", rows)
	}
	state.remote.searches[remoteNetworks].queryEditor().Insert("unused")
	state.rebuildRemoteRows()
	if rows := state.remote.rows; len(rows) != 1 || rows[0].key != "bbbbbbbbbbbb" {
		t.Fatalf("searching the usage column = %+v", rows)
	}
}

// The dangling filter counts only the images it shows in the search total.
func TestDanglingSearchCountsTheFilteredImages(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteImages)
	if len(state.remote.resourceGroups) != 2 {
		t.Fatalf("resource groups = %+v", state.remote.resourceGroups)
	}
	state.remote.resourceGroups[0].Resource.Dangling = true
	state.remote.imageFilter = imageFilterDangling
	state.remote.searches[remoteImages].queryEditor().Insert("shop")
	state.rebuildRemoteRows()
	if state.remote.sourceTotal != 1 {
		t.Fatalf("sourceTotal = %d, want only the dangling image", state.remote.sourceTotal)
	}
}
