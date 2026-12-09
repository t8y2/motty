package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/remotetools"
)

func TestToolbarMigratesLegacyRemoteToolsEntry(t *testing.T) {
	entries := normalizeToolbar(toolbarTerminal, []toolbarEntry{
		{Key: "files", Enabled: true},
		{Key: "remote-tools", Enabled: false},
		{Key: "mux", Enabled: true},
	})
	var containersEntry, processesEntry toolbarEntry
	foundC, foundP := false, false
	for _, e := range entries {
		if e.Key == "containers" {
			containersEntry, foundC = e, true
		}
		if e.Key == "processes" {
			processesEntry, foundP = e, true
		}
		if e.Key == "remote-tools" {
			t.Fatal("legacy remote-tools key survived normalization")
		}
	}
	if !foundC || !foundP || containersEntry.Enabled || processesEntry.Enabled {
		t.Fatalf("legacy migration failed: containers=(%v,%+v) processes=(%v,%+v)", foundC, containersEntry, foundP, processesEntry)
	}

	var prefs toolbarPreferences
	prefs.restore(&savedToolbars{
		Terminal: []toolbarEntry{{Key: "remote-tools", Enabled: true}},
		Dock:     []toolbarDockEntry{{Group: toolbarTerminal, Key: "remote-tools", Zone: toolbarDockLeftBottom}},
	})
	hasDock := func(key string) bool {
		return slices.ContainsFunc(prefs.dock, func(d toolbarDockEntry) bool {
			return d.Group == toolbarTerminal && d.Key == key && d.Zone == toolbarDockLeftBottom
		})
	}
	if !hasDock("containers") || !hasDock("processes") {
		t.Fatalf("legacy dock migration failed: %+v", prefs.dock)
	}
}

func TestRemoteBatchContainerRestartAndPartialRemove(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	if len(state.remote.rows) != 2 {
		t.Fatalf("got %d container rows, want 2", len(state.remote.rows))
	}
	// Select all containers via select-all toggle.
	state.clickRemoteTools(hitRemoteSelectAll)
	if state.checkedCount() != 2 {
		t.Fatalf("checkedCount = %d, want 2", state.checkedCount())
	}
	// Batch restart requires confirmation and then runs docker restart for each container.
	state.clickRemoteTools(hitRemoteRestart)
	if state.modal != modalForm {
		t.Fatalf("batch restart did not open confirmation dialog: modal=%v", state.modal)
	}
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if server.ranPart("docker restart") != 2 {
		t.Fatalf("ran docker restart %d times, want 2", server.ranPart("docker restart"))
	}
	if state.checkedCount() != 0 {
		t.Fatalf("succeeded batch items should clear selection, got %d", state.checkedCount())
	}
}

func TestRemoteDanglingImageFilterAndPrune(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	pruned := false
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "docker images"):
			if pruned {
				return []byte("4d1f9b3a2e11|nginx:1.27|47MB|1 week ago\n"), nil
			}
			return []byte("4d1f9b3a2e11|nginx:1.27|47MB|1 week ago\na7c9e1d20011|<none>:<none>|412MB|9 days ago\nf4b8c2a10022|<none>:<none>|230MB|18 days ago\n"), nil
		case strings.Contains(command, "docker image prune -f"):
			pruned = true
			return []byte("Total reclaimed space: 642MB\n"), nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteImages, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if state.danglingImageCount() != 2 {
		t.Fatalf("danglingImageCount = %d, want 2", state.danglingImageCount())
	}
	state.remote.imageFilter = imageFilterDangling
	state.rebuildRemoteRows()
	if len(state.remote.rows) != 2 {
		t.Fatalf("dangling filter rows = %d, want 2", len(state.remote.rows))
	}
	state.clickRemoteTools(hitRemotePruneDangling)
	if state.modal != modalForm {
		t.Fatalf("prune dangling did not open confirmation dialog")
	}
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !pruned || state.danglingImageCount() != 0 {
		t.Fatalf("prune dangling did not remove untagged images: pruned=%v remaining=%d", pruned, state.danglingImageCount())
	}
	if !strings.Contains(state.remote.status, "642MB") {
		t.Fatalf("status did not report reclaimed space: %q", state.remote.status)
	}
}

func TestRemoteComposeTreeExpandAndYAMLPreview(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker compose ls"):
			return []byte(`[{"Name":"shop","Status":"running(1), exited(1)","ConfigFiles":"/srv/shop/compose.yml"}]`), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte("9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours|0.0.0.0:8080->8080/tcp|com.docker.compose.project=shop,com.docker.compose.service=api\n" +
				"3c8e7a1f4b02|shop-worker|shop/worker:v2|exited|Exited (0) 1 hour ago||com.docker.compose.project=shop,com.docker.compose.service=worker\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "head -c"):
			return []byte("services:\n  api:\n    image: shop/api:v2\n"), nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteCompose, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if len(state.remote.rows) != 1 || state.remote.rows[0].kind != remoteRowComposeProject {
		t.Fatalf("collapsed compose tree rows = %+v, want 1 project row", state.remote.rows)
	}
	// Expand project node to reveal its child containers.
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	if len(state.remote.rows) != 3 || state.remote.rows[1].kind != remoteRowComposeChild || state.remote.rows[2].kind != remoteRowComposeChild {
		t.Fatalf("expanded compose tree rows = %+v, want project + 2 children", state.remote.rows)
	}
	// Checking the project row checks both child containers.
	state.clickRemoteTools(hitRemoteRowCheck.At(0))
	if state.checkedCount() != 2 {
		t.Fatalf("checking project row checked %d containers, want 2", state.checkedCount())
	}
	state.clearRemoteSelection()
	// Selecting project row and opening YAML config preview loads compose.yml.
	state.remote.selected = "shop"
	state.clickRemoteTools(hitRemoteComposeViewConfig)
	waitFor(t, state, func() bool { return !state.remote.composeConfig.loading })
	if !state.remote.composeConfig.open || !strings.Contains(state.remote.composeConfig.content, "shop/api:v2") {
		t.Fatalf("compose YAML preview failed: %+v", state.remote.composeConfig)
	}
}

func TestRemoteContainerDetailsShowsContainerProcesses(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte("9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker inspect"):
			return []byte(`[{"Created":"2026-11-19T09:14:22Z","Image":"sha256:4d1f9b3a2e11","Config":{"Cmd":["/app/server"]},"HostConfig":{"RestartPolicy":{"Name":"always"}},"Mounts":[],"NetworkSettings":{"Ports":{},"Networks":{}}}]`), nil
		case strings.Contains(command, "docker top"):
			return []byte("PID USER %CPU %MEM ELAPSED COMMAND\n18412 app 11.8 19.6 14-03:11 /app/server\n"), nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	state.remote.selected = "9a4f1b2c8e01"
	state.clickRemoteTools(hitRemoteContainerDetails)
	state.selectRemoteContainerDetailTab(hitRemoteContainerDetailsProcesses)
	waitFor(t, state, func() bool { return !state.remote.containerDetails.processesLoading })
	if len(state.remote.containerDetails.processes) != 1 || state.remote.containerDetails.processes[0].PID != 18412 {
		t.Fatalf("container processes = %+v, want PID 18412", state.remote.containerDetails.processes)
	}
}

func TestRemoteDiskUsageModalAndRiskyPrunePhraseGate(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	prunedAll := false
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte("9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker system df"):
			return []byte("{\"Type\":\"Images\",\"TotalCount\":\"8\",\"Active\":\"5\",\"Size\":\"1.99GB\",\"Reclaimable\":\"642MB\"}\n"), nil
		case strings.Contains(command, "docker image prune -a -f"):
			prunedAll = true
			return []byte("Total reclaimed space: 1.1GB\n"), nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	state.clickRemoteTools(hitRemoteDiskUsage)
	waitFor(t, state, func() bool { return !state.remote.diskUsage.loading })
	if !state.remote.diskUsage.open || len(state.remote.diskUsage.rows) != 1 {
		t.Fatalf("disk usage dialog failed: %+v", state.remote.diskUsage)
	}
	// Risky prune requires typing the exact confirmation phrase.
	state.askPruneFromDiskUsage(remotetools.PruneUnusedImages, state.messages.Tools.RemotePruneUnusedImages, true)
	if state.modal != modalForm {
		t.Fatalf("risky prune did not open phrase form")
	}
	state.form.set(0, "wrong")
	state.submitForm()
	if state.modal != modalForm || prunedAll {
		t.Fatal("risky prune ran with wrong confirmation phrase")
	}
	state.form.set(0, state.messages.Tools.RemotePrunePhrase)
	state.submitForm()
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !prunedAll {
		t.Fatal("risky prune did not run after exact confirmation phrase")
	}
}

func TestRemoteProcessesScopeFiltersHostAndContainerProcesses(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.hasContainerEngine = true
	state.remote.procs = []remotetools.Process{
		{PID: 100, User: "root", CPU: 2.0, Memory: 1.0, Command: "/usr/bin/dockerd", StartIdentity: "b1:1"},
		{PID: 200, User: "app", CPU: 9.0, Memory: 4.0, Command: "/app/server", StartIdentity: "b1:2", ContainerID: "9a4f1b2c8e01", ContainerName: "shop-api"},
	}
	state.remote.processScope = processScopeAll
	state.rebuildRemoteRows()
	if len(state.remote.rows) != 2 {
		t.Fatalf("all scope rows = %d, want 2", len(state.remote.rows))
	}
	state.remote.processScope = processScopeContainer
	state.rebuildRemoteRows()
	if len(state.remote.rows) != 1 || state.remote.rows[0].containerName != "shop-api" {
		t.Fatalf("container scope rows = %+v", state.remote.rows)
	}
	state.remote.processScope = processScopeHost
	state.rebuildRemoteRows()
	if len(state.remote.rows) != 1 || state.remote.rows[0].cells[0] != "100" {
		t.Fatalf("host scope rows = %+v", state.remote.rows)
	}
}

func TestRemoteDualIndependentWindowsHaveNoPeerTitlebarJumpAndSyncLightControls(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.mu.Lock()
		fake.runCommand = server.run
		fake.mu.Unlock()
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		session.conn = &sudoRunnerTestConn{fakeConn: fake, run: server.run}
		state.options.OpenContentWindow = application.OpenContentWindow
		state.setAppearance(appearanceDark)
		state.Click(hitContainerToolsOpen)
		state.Click(hitProcessToolsOpen)
		if len(state.remoteWindows) != 2 || state.remoteWindows[0].mode != remoteModeContainers || state.remoteWindows[1].mode != remoteModeProcesses {
			t.Fatalf("expected independent containers + processes windows, got %d", len(state.remoteWindows))
		}
		cw, pw := state.remoteWindows[0], state.remoteWindows[1]
		host.until(t, func() bool { return !cw.ui.remote.loading && !pw.ui.remote.loading })

		// Switching appearance to Light updates WindowControls foreground dynamically so
		// minimize/maximize/close caption buttons never stay white on a light titlebar.
		state.setAppearance(appearanceLight)
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1100, Height: 780}
		cw.paint(&canvas, size)
		if _, hasPeer := hitByID(&canvas, hitRemoteOpenPeerWindow); hasPeer {
			t.Fatal("containers window should not render peer process button in titlebar")
		}
		ctrlStyle := host.windows[0].config.WindowControls()
		if ctrlStyle.Foreground != state.pal.text {
			t.Fatalf("light mode WindowControls foreground = %+v, want %+v", ctrlStyle.Foreground, state.pal.text)
		}

		canvas.Reset()
		pw.paint(&canvas, size)
		if _, hasPeer := hitByID(&canvas, hitRemoteOpenPeerWindow); hasPeer {
			t.Fatal("processes window should not render peer containers button in titlebar")
		}

		// Sudo dialog uses clean concise title & confirm button without trailing ellipsis.
		cw.act(hitRemoteSudo)
		canvas.Reset()
		cw.paint(&canvas, size)
		if !remoteCanvasHasText(&canvas, cw.ui.messages.SudoCommandsTitle) || !remoteCanvasHasText(&canvas, cw.ui.messages.SudoConfirmEnable) {
			t.Fatal("sudo dialog did not render refined title and confirm button")
		}
		if remoteCanvasHasText(&canvas, cw.ui.messages.SudoCommandsEnable) {
			t.Fatal("sudo dialog still renders menu label with trailing ellipsis")
		}
	})
}

func TestRemoteFilteredGroupSelectAllAndBatchRemoveExcludesHiddenContainers(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	var removed []string
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte(
				"111111111111|shop-api|shop/api:v2|running|Up 2 hours||com.docker.compose.project=shop,com.docker.compose.service=api\n" +
					"222222222222|shop-worker|shop/worker:v2|exited|Exited (0) 1 hour ago||com.docker.compose.project=shop,com.docker.compose.service=worker\n" +
					"333333333333|standalone-old|alpine:3|exited|Exited (0) 3 hours ago||\n",
			), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker rm "):
			removed = append(removed, command)
			return nil, nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading })

	// Enable Compose grouping and filter to Stopped containers only.
	state.remote.containerGroupMode = true
	state.remote.containerFilter = containerFilterStopped
	state.rebuildRemoteRows()

	// Select all must only check stopped containers, never the hidden running container in group "shop".
	state.clickRemoteTools(hitRemoteSelectAll)
	if state.checkedCount() != 2 || state.remote.checkedKeys["111111111111"] ||
		!state.remote.checkedKeys["222222222222"] || !state.remote.checkedKeys["333333333333"] {
		t.Fatalf("filtered select-all checked hidden running container: %+v", state.remote.checkedKeys)
	}

	// Destructive batch remove must only remove the 2 matching stopped containers.
	state.clickRemoteTools(hitRemoteRemove)
	if state.modal != modalForm {
		t.Fatalf("batch remove did not open confirmation dialog: modal=%v", state.modal)
	}
	if strings.Contains(state.form.description, "shop-api") {
		t.Fatalf("batch remove confirmation included hidden running container: %q", state.form.description)
	}
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if len(removed) != 2 {
		t.Fatalf("removed %d containers (%v), want 2", len(removed), removed)
	}
	for _, cmd := range removed {
		if strings.Contains(cmd, "111111111111") {
			t.Fatalf("destructive batch remove touched hidden running container: %q", cmd)
		}
	}

	// Switching search query in Compose tab must also restrict group/select-all selection to matching members.
	state.clearRemoteSelection()
	state.remote.tab = remoteCompose
	state.remote.compose = []remotetools.ComposeProject{{Name: "shop", Status: "running(1), exited(1)", ConfigFiles: "/srv/shop/compose.yml"}}
	state.remote.composeGroups = remotetools.BuildComposeGroups(state.remote.compose, state.remote.containers)
	state.remote.searches[remoteCompose].queryEditor().Insert("worker")
	state.rebuildRemoteRows()
	state.clickRemoteTools(hitRemoteSelectAll)
	if state.checkedCount() != 1 || !state.remote.checkedKeys["222222222222"] || state.remote.checkedKeys["111111111111"] {
		t.Fatalf("compose search select-all included non-matching container: %+v", state.remote.checkedKeys)
	}
}

func TestRemoteRowQuickActionAndContextMenuTargetClickedRowIgnoringCheckedRows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		var dockerCalls []string
		fake.mu.Lock()
		fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
			dockerCalls = append(dockerCalls, command)
			switch {
			case strings.Contains(command, "motty-container-runtime"):
				return []byte("docker\n"), nil
			case strings.Contains(command, "docker ps -a"):
				return []byte(
					"aaaaaaaaaaaa|container-a|nginx:latest|exited|Exited (0) 1 hour ago||\n" +
						"bbbbbbbbbbbb|container-b|redis:7|exited|Exited (0) 2 hours ago||\n",
				), nil
			case strings.Contains(command, "docker stats"):
				return nil, errors.New("no stats")
			default:
				return nil, nil
			}
		}
		fake.mu.Unlock()
		state.options.OpenContentWindow = application.OpenContentWindow
		state.Click(hitContainerToolsOpen)
		cw := state.remoteWindows[0]
		host.until(t, func() bool { return !cw.ui.remote.loading })

		// Check container A via checkbox.
		cw.ui.toggleRemoteRowCheck("aaaaaaaaaaaa", remoteRowNormal)
		if !cw.ui.remote.checkedKeys["aaaaaaaaaaaa"] {
			t.Fatal("container A was not checked")
		}

		// Row context menu for container B must list single-row actions rather than the batch bar.
		cw.ui.remote.selected = "bbbbbbbbbbbb"
		rowActions, rowCount := cw.ui.remoteRowToolActions()
		for i := 0; i < rowCount; i++ {
			if rowActions[i].ID == hitRemoteClearSelection {
				t.Fatal("row context menu actions returned the batch bar instead of single-row actions")
			}
		}

		// Clicking Start on container B must start B, never checked container A.
		cw.actRow(hitRemoteStart)
		host.until(t, func() bool { return !cw.ui.remote.loading })
		startedA, startedB := false, false
		for _, cmd := range dockerCalls {
			if strings.Contains(cmd, "docker start aaaaaaaaaaaa") {
				startedA = true
			}
			if strings.Contains(cmd, "docker start bbbbbbbbbbbb") {
				startedB = true
			}
		}
		if startedA || !startedB {
			t.Fatalf("row action targeted wrong container: startedA=%v startedB=%v calls=%v", startedA, startedB, dockerCalls)
		}
		if !cw.ui.remote.checkedKeys["aaaaaaaaaaaa"] {
			t.Fatal("row action on B unexpectedly cleared A's checkbox")
		}
	})
}

func TestRemoteDiskUsagePruneStoppedContainersRequiresWritableLayerConfirmation(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	pruned := false
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte("9a4f1b2c8e01|shop-api|shop/api:v2|exited|Exited (0) 2 hours ago\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker system df"):
			return []byte("{\"Type\":\"Containers\",\"TotalCount\":\"1\",\"Active\":\"0\",\"Size\":\"120MB\",\"Reclaimable\":\"120MB\"}\n"), nil
		case strings.Contains(command, "docker container prune -f"):
			pruned = true
			return []byte("Total reclaimed space: 120MB\n"), nil
		default:
			return nil, nil
		}
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading })

	// Verify stopped-container prune card is flagged for confirmation and warns about writable layers.
	var stoppedCard pruneOptionCard
	for _, opt := range state.pruneOptionCards() {
		if opt.target == remotetools.PruneStoppedContainers {
			stoppedCard = opt
		}
	}
	if !stoppedCard.confirm || !strings.Contains(strings.ToLower(stoppedCard.desc), "writable") {
		t.Fatalf("stopped container prune card missing confirm or writable-layer warning: %+v", stoppedCard)
	}

	state.clickRemoteTools(hitRemoteDiskUsage)
	waitFor(t, state, func() bool { return !state.remote.diskUsage.loading })
	state.remote.diskUsage.selected = remotetools.PruneStoppedContainers

	// Clicking the prune button in the Disk Usage dialog must open an explicit confirmation dialog first.
	canvas := remoteToolsPaint(t, state)
	runHit, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemotePruneStoppedContainers, gfx.RoleButton)
	if !ok {
		t.Fatal("disk usage dialog missing stopped-container prune button")
	}
	clickRemoteToolsPageHit(t, state, runHit)
	if pruned {
		t.Fatal("stopped-container prune executed without confirmation")
	}
	if state.modal != modalForm || !state.form.danger || !strings.Contains(strings.ToLower(state.form.description), "writable") {
		t.Fatalf("stopped-container prune confirmation missing writable-layer warning: modal=%v danger=%v desc=%q", state.modal, state.form.danger, state.form.description)
	}

	// Canceling must not execute prune.
	state.Click(hitFormCancel)
	if pruned {
		t.Fatal("canceled stopped-container prune still executed")
	}

	// Confirming executes docker container prune -f.
	state.askPruneFromDiskUsage(remotetools.PruneStoppedContainers, state.messages.Tools.RemotePruneStoppedContainers, false)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !pruned {
		t.Fatal("confirmed stopped-container prune did not execute")
	}
}

func TestRemoteComposeChildContainerShellAndLogs(t *testing.T) {
	containerID := "9a4f1b2c8e01" + strings.Repeat("0", 52)
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	shell := original.shell(t)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true

	original.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker compose ls"):
			return []byte(`[{"Name":"shop","Status":"running(1)","ConfigFiles":"/srv/shop/compose.yml"}]`), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte(containerID + "|shop-api|shop/api:v2|running|Up 2 hours||com.docker.compose.project=shop,com.docker.compose.service=api\n"), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "for s in bash sh ash zsh;"):
			return []byte("sh\n"), nil
		case strings.Contains(command, "docker exec "+containerID+" sh -c :"):
			return nil, nil
		default:
			return nil, errors.New("unexpected command: " + command)
		}
	}

	// Logs action from an expanded Compose child row clears loading and types into the source shell.
	state.openRemoteToolsTab(source, remoteCompose, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 1 })
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	if len(state.remote.rows) != 2 || state.remote.rows[1].key != composeChildRowPrefix+containerID {
		t.Fatalf("expanded compose rows = %+v", state.remote.rows)
	}
	selectRemoteToolsRow(state, 1)
	clickRemoteToolsAction(t, state, hitRemoteLogs)
	waitFor(t, state, func() bool { return !state.remote.loading && state.modal == modalNone })
	wantLog := "docker logs -f --tail 200 " + containerID + "\r"
	if !strings.Contains(shell.typed(), wantLog) {
		t.Fatalf("compose child logs typed %q, want %q", shell.typed(), wantLog)
	}

	// Enter Shell action from an expanded Compose child row clears loading and opens the container tab.
	state.openRemoteToolsTab(source, remoteCompose, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 1 })
	state.clickRemoteTools(hitRemoteRowExpand.At(0))
	selectRemoteToolsRow(state, 1)
	clickRemoteToolsAction(t, state, hitRemoteShell)
	waitFor(t, state, func() bool { return !state.remote.shellProbeLoading })
	clickRemoteToolsMenuItem(t, state, "sh")
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.sessions) == 2 && state.modal == modalNone })
	if len(world.shared) != 1 || len(world.shared[0].configs) != 1 ||
		world.shared[0].configs[0].Command != "docker exec -it "+containerID+" sh" {
		t.Fatalf("compose child shell configs = %+v", world.shared)
	}
}

func TestRemoteComposeWindowChildContainerShellAndLogs(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		containerID := "9a4f1b2c8e01" + strings.Repeat("0", 52)
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		shell := original.shell(t)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true

		original.mu.Lock()
		original.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(command, "motty-container-runtime"):
				return []byte("docker\n"), nil
			case strings.Contains(command, "docker compose ls"):
				return []byte(`[{"Name":"shop","Status":"running(1)","ConfigFiles":"/srv/shop/compose.yml"}]`), nil
			case strings.Contains(command, "docker ps -a"):
				return []byte(containerID + "|shop-api|shop/api:v2|running|Up 2 hours||com.docker.compose.project=shop,com.docker.compose.service=api\n"), nil
			case strings.Contains(command, "docker stats"):
				return nil, errors.New("no stats")
			case strings.Contains(command, "for s in bash sh ash zsh;"):
			return []byte("sh\n"), nil
		case strings.Contains(command, "docker exec "+containerID+" sh -c :"):
				return nil, nil
			default:
				return nil, errors.New("unexpected command: " + command)
			}
		}
		original.mu.Unlock()

		state.Click(hitContainerToolsOpen)
		cw := state.remoteWindows[0]
		host.until(t, func() bool { return !cw.ui.remote.loading })
		clickRemoteTabChoice(t, cw, cw.owner.messages.Tools.RemoteTabCompose)
		host.until(t, func() bool { return !cw.ui.remote.loading && len(cw.ui.remote.rows) == 1 })

		cw.act(hitRemoteRowExpand.At(0))
		if len(cw.ui.remote.rows) != 2 {
			t.Fatalf("compose window rows = %+v", cw.ui.remote.rows)
		}
		cw.ui.remote.selected = cw.ui.remote.rows[1].key
		cw.actRow(hitRemoteLogs)
		host.until(t, func() bool { return !cw.ui.remote.loading })
		if cw.ui.remote.failed || !strings.Contains(shell.typed(), "docker logs -f --tail 200 "+containerID+"\r") {
			t.Fatalf("compose window logs failed=%v status=%q typed=%q", cw.ui.remote.failed, cw.ui.remote.status, shell.typed())
		}

		cw.ui.remote.selected = cw.ui.remote.rows[1].key
		cw.actRow(hitRemoteShell)
		host.until(t, func() bool { return !cw.ui.remote.loading && len(state.sessions) == 2 })
		if cw.ui.remote.failed || cw.closed || len(world.shared) != 1 ||
			world.shared[0].configs[0].Command != "docker exec -it "+containerID+" sh" {
			t.Fatalf("compose window shell failed=%v status=%q closed=%v shared=%+v", cw.ui.remote.failed, cw.ui.remote.status, cw.closed, world.shared)
		}
	})
}

func TestRemoteComposeContainerDetailsHeaderActionsTargetChildRow(t *testing.T) {
	apiID := "9a4f1b2c8e01" + strings.Repeat("0", 52)
	workerID := "3c8e7a1f4b02" + strings.Repeat("0", 52)
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true

	var (
		callsMu sync.Mutex
		calls   []string
	)
	original.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		callsMu.Lock()
		calls = append(calls, command)
		callsMu.Unlock()
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker compose ls"):
			return []byte(`[{"Name":"shop","Status":"running(2)","ConfigFiles":"/srv/shop/compose.yml"}]`), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte(
				apiID + "|shop-api|shop/api:v2|running|Up 2 hours||com.docker.compose.project=shop,com.docker.compose.service=api\n" +
					workerID + "|shop-worker|shop/worker:v2|running|Up 2 hours||com.docker.compose.project=shop,com.docker.compose.service=worker\n",
			), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker inspect"):
			return []byte(`[{"Created":"2026-11-19T09:14:22Z","Image":"sha256:4d1f9b3a2e11","Config":{"Cmd":["/app/server"]},"HostConfig":{"RestartPolicy":{"Name":"always"}},"Mounts":[],"NetworkSettings":{"Ports":{},"Networks":{}}}]`), nil
		case strings.Contains(command, "docker restart "):
			return []byte("ok\n"), nil
		case strings.Contains(command, "for s in bash sh ash zsh;"):
			return []byte("sh\n"), nil
		case strings.Contains(command, "docker exec "+apiID+" sh -c :"):
			return nil, nil
		default:
			return nil, nil
		}
	}

	state.openRemoteToolsTab(source, remoteCompose, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 1 })
	state.clickRemoteTools(hitRemoteRowExpand.At(0))

	// Check worker container, then open Container Details for api container.
	state.toggleRemoteRowCheck(composeChildRowPrefix+workerID, remoteRowComposeChild)
	state.remote.selected = composeChildRowPrefix + apiID
	state.clickRemoteRowAction(hitRemoteContainerDetails)
	waitFor(t, state, func() bool { return !state.remote.containerDetails.inspectLoading })

	// Clicking Restart inside Container Details restarts only apiID (not checked workerID).
	canvas := remoteToolsPaint(t, state)
	restartHit, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemoteRestart, gfx.RoleButton)
	if !ok {
		t.Fatal("container details missing Restart button")
	}
	clickRemoteToolsPageHit(t, state, restartHit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	callsMu.Lock()
	snapshot := slices.Clone(calls)
	callsMu.Unlock()
	restartedAPI, restartedWorker := false, false
	for _, cmd := range snapshot {
		if strings.Contains(cmd, "docker restart "+apiID) {
			restartedAPI = true
		}
		if strings.Contains(cmd, "docker restart "+workerID) {
			restartedWorker = true
		}
	}
	if !restartedAPI || restartedWorker {
		t.Fatalf("details Restart targeted wrong container: api=%v worker=%v calls=%v", restartedAPI, restartedWorker, snapshot)
	}

	// Reopen Container Details on apiID from Compose tab and click Enter Shell.
	state.remote.selected = composeChildRowPrefix + apiID
	state.clickRemoteRowAction(hitRemoteContainerDetails)
	waitFor(t, state, func() bool { return !state.remote.containerDetails.inspectLoading })
	canvas = remoteToolsPaint(t, state)
	shellHit, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemoteEnterShell, gfx.RoleButton)
	if !ok {
		t.Fatal("container details missing Enter Shell button")
	}
	clickRemoteToolsPageHit(t, state, shellHit)
	waitFor(t, state, func() bool { return !state.remote.shellProbeLoading })
	clickRemoteToolsMenuItem(t, state, "sh")
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.sessions) == 2 && state.modal == modalNone })
	if len(world.shared) != 1 || world.shared[0].configs[0].Command != "docker exec -it "+apiID+" sh" {
		t.Fatalf("details Enter Shell failed from Compose tab: shared=%+v", world.shared)
	}
}

// Container Details acts on the container it shows, not on rows checked in the
// list behind it, on the Containers tab as on the Compose tab.
func TestRemoteContainersDetailsHeaderActionsIgnoreCheckedRows(t *testing.T) {
	apiID := "9a4f1b2c8e01" + strings.Repeat("0", 52)
	workerID := "3c8e7a1f4b02" + strings.Repeat("0", 52)
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true

	var (
		callsMu sync.Mutex
		calls   []string
	)
	original.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		callsMu.Lock()
		calls = append(calls, command)
		callsMu.Unlock()
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a"):
			return []byte(
				apiID + "|shop-api|shop/api:v2|running|Up 2 hours||\n" +
					workerID + "|shop-worker|shop/worker:v2|running|Up 2 hours||\n",
			), nil
		case strings.Contains(command, "docker stats"):
			return nil, errors.New("no stats")
		case strings.Contains(command, "docker inspect"):
			return []byte(`[{"Created":"2026-11-19T09:14:22Z","Image":"sha256:4d1f9b3a2e11","Config":{"Cmd":["/app/server"]},"HostConfig":{"RestartPolicy":{"Name":"always"}},"Mounts":[],"NetworkSettings":{"Ports":{},"Networks":{}}}]`), nil
		case strings.Contains(command, "docker restart "):
			return []byte("ok\n"), nil
		default:
			return nil, nil
		}
	}

	state.openRemoteToolsTab(source, remoteContainers, true)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })

	state.toggleRemoteRowCheck(workerID, remoteRowNormal)
	state.remote.selected = apiID
	state.clickRemoteRowAction(hitRemoteContainerDetails)
	waitFor(t, state, func() bool { return !state.remote.containerDetails.inspectLoading })

	canvas := remoteToolsPaint(t, state)
	restartHit, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemoteRestart, gfx.RoleButton)
	if !ok {
		t.Fatal("container details missing Restart button")
	}
	clickRemoteToolsPageHit(t, state, restartHit)
	waitFor(t, state, func() bool { return !state.remote.loading })
	callsMu.Lock()
	snapshot := slices.Clone(calls)
	callsMu.Unlock()
	restartedAPI, restartedWorker := false, false
	for _, cmd := range snapshot {
		restartedAPI = restartedAPI || strings.Contains(cmd, "docker restart "+apiID)
		restartedWorker = restartedWorker || strings.Contains(cmd, "docker restart "+workerID)
	}
	if !restartedAPI || restartedWorker {
		t.Fatalf("details Restart targeted wrong container: api=%v worker=%v calls=%v", restartedAPI, restartedWorker, snapshot)
	}
}
