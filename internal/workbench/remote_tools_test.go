package workbench

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/remotetools"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

const processFixture = `    1 root      0.1  0.2    10-02:03:04 /sbin/init
 2211 www-data  42.5  1.3       01:02:03 nginx: worker process
 3000 alice      7.0 30.9          05:01 /usr/bin/python3 /srv/app.py
`

const processIdentityFixture = "boot 12345678-1234-1234-1234-123456789abc\n1 101\n2211 221101\n3000 300001\n"

var processGuardMarker = regexp.MustCompile(`motty-guard-[0-9a-f]{32}:`)
var processGuardAction = regexp.MustCompile(`\n(kill -(TERM|KILL|HUP) ([0-9]+)|renice (-?[0-9]+) -p ([0-9]+)) 2>&1\n`)
var processEnvironmentPID = regexp.MustCompile(`(?m)^pid=([0-9]+)$`)

const imageFixture = `d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago|0
cf001c2f8af7|registry.example.com/library/python:<none>|1GB|3 months ago|0
`

const containerFixture = `a1b2c3d4e5f6|old-job|alpine:3.19|exited|Exited (0) 3 days ago
0f1e2d3c4b5a|web|nginx:latest|running|Up 2 hours
`

const containerUsageFixture = `0f1e2d3c4b5a|1.25%|12.5MiB / 7.6GiB|0.16%|1.2kB / 648B|0B / 0B|5
`

const containerInspectFixture = `[{"Id":"0f1e2d3c4b5a0f1e2d3c4b5a0f1e2d3c4b5a0f1e2d3c4b5a0f1e2d3c4b5a0f1e","Created":"2026-11-19T08:14:02.123456789Z","Image":"sha256:0f1e2d3c4b5a0000000000000000000000000000000000000000000000000000","Config":{"Entrypoint":["/docker-entrypoint.sh"],"Cmd":["nginx","-g","daemon off;"]},"HostConfig":{"RestartPolicy":{"Name":"always"}},"Mounts":[{"Type":"bind","Source":"/srv/www","Destination":"/usr/share/nginx/html","RW":true}],"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}]},"Networks":{"bridge":{"IPAddress":"172.17.0.2"}}}}]`

const composeFixture = `[{"Name":"web","Status":"running(2)","ConfigFiles":"/srv/web/compose.yml"},{"Name":"batch","Status":"exited(1)","ConfigFiles":"/srv/batch/compose.yml"}]`

type remoteServer struct {
	mu       sync.Mutex
	commands []string
	failures map[string]error
	// psFailureOutput is what a failing docker ps prints; empty means the
	// missing-docker line.
	psFailureOutput string
	// containers replaces the default container fixture when non-empty, so a
	// test can show a container appearing while a tool window stays open.
	containers           string
	containerUsage       string
	containerInspect     string
	identities           string
	environment          string
	containerEnvironment string
	environmentFailure   string
	processCommand       string
	commandFailure       string
	contexts             string
	onRun                func(command string) ([]byte, error, bool)
}

// unwrapRemoteShell strips the POSIX `exec /bin/sh -c '...'` wrapper that
// remotetools.ForSystem adds on Unix hosts so test fixtures can match the inner
// script directly.
func unwrapRemoteShell(command string) string {
	const prefix = "exec /bin/sh -c '"
	if strings.HasPrefix(command, prefix) && strings.HasSuffix(command, "'") {
		return strings.ReplaceAll(command[len(prefix):len(command)-1], `'\''`, "'")
	}
	return command
}

func (server *remoteServer) run(_ context.Context, command string, _ int) ([]byte, error) {
	server.mu.Lock()
	defer server.mu.Unlock()
	command = unwrapRemoteShell(command)
	server.commands = append(server.commands, command)
	if server.onRun != nil {
		if out, err, handled := server.onRun(command); handled {
			return out, err
		}
	}
	if strings.Contains(command, "docker context ls") && server.contexts != "" {
		return []byte(server.contexts), nil
	}
	switch {
	case strings.HasPrefix(command, "# motty-process-ports\n"):
		return []byte("2211 443\n2211 80\n2211 443\n0 22\n1 0\n3000 443\n"), nil
	case strings.HasPrefix(command, "# motty-process-identities\n"):
		if server.identities != "" {
			return []byte(server.identities), nil
		}
		return []byte(processIdentityFixture), nil
	case strings.HasPrefix(command, "# motty-process-environment\n"):
		if err := server.failures["environment"]; err != nil {
			if server.environmentFailure != "" {
				return []byte(server.environmentFailure), err
			}
			return []byte("permission denied\n"), err
		}
		match := processEnvironmentPID.FindStringSubmatch(command)
		if len(match) != 2 {
			return nil, errors.New("malformed environment protocol")
		}
		identities := server.identities
		if identities == "" {
			identities = processIdentityFixture
		}
		ticks := ""
		for _, line := range strings.Split(identities, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == match[1] {
				ticks = fields[1]
			}
		}
		if ticks == "" {
			return nil, errors.New("process identity is missing")
		}
		environment := server.environment
		if environment == "" {
			environment = "LANG=zh_CN.UTF-8\x00PATH=/usr/local/bin:/usr/bin\x00SERVICE=api=blue\x00"
		}
		const boot = "12345678-1234-1234-1234-123456789abc"
		return []byte(
			"motty-env-before " + boot + " " + ticks + "\n" +
				base64.StdEncoding.EncodeToString([]byte(environment)) +
				"\nmotty-env-after " + boot + " " + ticks + "\n",
		), nil
	case strings.HasPrefix(command, "# motty-process-command\n"):
		if err := server.failures["command"]; err != nil {
			if server.commandFailure != "" {
				return []byte(server.commandFailure), err
			}
			return []byte("permission denied\n"), err
		}
		match := processEnvironmentPID.FindStringSubmatch(command)
		if len(match) != 2 {
			return nil, errors.New("malformed command protocol")
		}
		identities := server.identities
		if identities == "" {
			identities = processIdentityFixture
		}
		ticks := ""
		for _, line := range strings.Split(identities, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == match[1] {
				ticks = fields[1]
			}
		}
		if ticks == "" {
			return nil, errors.New("process identity is missing")
		}
		processCommand := server.processCommand
		if processCommand == "" {
			switch match[1] {
			case "1":
				processCommand = "/sbin/init"
			case "2211":
				processCommand = "nginx: worker process"
			case "3000":
				processCommand = "/usr/bin/python3 /srv/app.py"
			}
		}
		if processCommand == "" {
			return nil, errors.New("process command is missing")
		}
		const boot = "12345678-1234-1234-1234-123456789abc"
		return []byte(
			"motty-command-before " + boot + " " + ticks + "\n" +
				base64.StdEncoding.EncodeToString([]byte(processCommand)) +
				"\nmotty-command-after " + boot + " " + ticks + "\n",
		), nil
	case strings.HasPrefix(command, "# motty-process-guard\n"):
		marker, action := processGuardMarker.FindString(command), processGuardAction.FindStringSubmatch(command)
		if marker == "" || len(action) != 6 {
			return nil, errors.New("malformed guard protocol")
		}
		pid := action[3]
		if pid == "" {
			pid = action[5]
		}
		identities := server.identities
		if identities == "" {
			identities = processIdentityFixture
		}
		ticks := ""
		for _, line := range strings.Split(identities, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == pid {
				ticks = fields[1]
			}
		}
		if ticks == "" || !strings.Contains(command, "pid="+pid+"\npath=/proc/"+pid+"/stat\n") ||
			!strings.Contains(command, `[ "$boot" = '12345678-1234-1234-1234-123456789abc' ]`) || !strings.Contains(command, `[ "$ticks" = '`+ticks+`' ]`) {
			return []byte(marker + "changed\n"), errors.New("identity changed")
		}
		server.commands = append(server.commands, action[1])
		for fragment, err := range server.failures {
			if strings.Contains(action[1], fragment) {
				return []byte("denied by the test\nsecond line"), err
			}
		}
		return []byte(marker + "ok\n"), nil
	case strings.Contains(command, "ps -e "):
		if err := server.failures["processes"]; err != nil {
			return nil, err
		}
		return []byte(processFixture), nil
	case strings.Contains(command, "docker ps -a"):
		if err := server.failures["docker ps"]; err != nil {
			if server.psFailureOutput != "" {
				return []byte(server.psFailureOutput), err
			}
			return []byte("sh: 1: docker: not found"), err
		}
		if strings.Contains(command, "docker ps -a -q") {
			return []byte("a1b2c3d4e5f6\n0f1e2d3c4b5a\n"), nil
		}
		if server.containers != "" {
			return []byte(server.containers), nil
		}
		return []byte(containerFixture), nil
	case strings.Contains(command, "docker stats"):
		if err := server.failures["docker stats"]; err != nil {
			return []byte("denied by the test\nsecond line"), err
		}
		if server.containerUsage != "" {
			return []byte(server.containerUsage), nil
		}
		return []byte(containerUsageFixture), nil
	case strings.Contains(command, "docker inspect --format '{{json .Config.Env}}'"):
		if err := server.failures["docker inspect --format '{{json .Config.Env}}'"]; err != nil {
			return []byte("denied by the test\nsecond line"), err
		}
		if server.containerEnvironment != "" {
			return []byte(server.containerEnvironment), nil
		}
		return []byte(`["PATH=/usr/local/sbin:/usr/local/bin","SERVICE=web","EMPTY="]`), nil
	case strings.Contains(command, "docker inspect --format") && strings.Contains(command, "motty-vol:"):
		return []byte("motty-vol:/old-job|\nmotty-vol:/web|\n"), nil
	case strings.Contains(command, "docker inspect --format"):
		return []byte("0f1e2d3c4b5a" + strings.Repeat("0", 52) + "\n"), nil
	case strings.Contains(command, "docker inspect "):
		if err := server.failures["docker inspect"]; err != nil {
			return []byte("denied by the test\nsecond line"), err
		}
		if server.containerInspect != "" {
			return []byte(server.containerInspect), nil
		}
		return []byte(containerInspectFixture), nil
	case strings.Contains(command, "docker images"):
		return []byte(imageFixture), nil
	case strings.Contains(command, "docker volume ls"):
		return []byte("pgdata|local|local\n"), nil
	case strings.Contains(command, "docker compose ls"):
		return []byte(composeFixture), nil
	// The engine probe names the container CLI: its chain prints the name
	// instead of running a subcommand, so it is matched on that print rather
	// than on the wrapper every container command shares.
	case command == "motty-container-runtime", strings.HasPrefix(command, "# motty-container-runtime"):
		return []byte("docker\n"), nil
	case strings.HasPrefix(command, "kill -"), strings.HasPrefix(command, "renice "), strings.Contains(command, "docker "):
		for fragment, err := range server.failures {
			if strings.Contains(command, fragment) {
				return []byte("denied by the test\nsecond line"), err
			}
		}
		return nil, nil
	}
	return nil, errors.New("unexpected command " + command)
}

// ran counts the commands that start with prefix. A guarded action is recorded
// as the bare action it ran, which is what a test names.
func (server *remoteServer) ran(prefix string) int {
	return server.countCommands(func(command string) bool { return strings.HasPrefix(command, prefix) })
}

// ranPart counts the commands that name a fragment anywhere: a container
// command is wrapped in the engine probe, so the command a test names is not at
// its start.
func (server *remoteServer) ranPart(fragment string) int {
	return server.countCommands(func(command string) bool { return strings.Contains(command, fragment) })
}

func (server *remoteServer) countCommands(match func(string) bool) int {
	server.mu.Lock()
	defer server.mu.Unlock()
	count := 0
	for _, command := range server.commands {
		if match(command) {
			count++
		}
	}
	return count
}

func (server *remoteServer) setContainers(fixture string) {
	server.mu.Lock()
	server.containers = fixture
	server.mu.Unlock()
}

func openRemoteToolsDialog(t *testing.T) (*State, *remoteServer, *fakeShell) {
	t.Helper()
	state, _, fake, shell := liveSession(t)
	server := &remoteServer{failures: map[string]error{}}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	// Open via the dedicated Processes entry so the process dialog runs in
	// remoteModeProcesses without mixing container tabs into process views.
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	rightClick(state, session, 400, 300)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	chooseMenu(t, state, hitTerminalMenuProcesses)
	if state.modal != modalRemoteTools {
		t.Fatalf("the dialog did not open: modal %d", state.modal)
	}
	waitFor(t, state, func() bool { return !state.remote.loading })
	return state, server, shell
}

func openRemoteContainersDialog(t *testing.T) (*State, *remoteServer, *fakeShell) {
	t.Helper()
	state, _, fake, shell := liveSession(t)
	server := &remoteServer{failures: map[string]error{}}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	rightClick(state, session, 400, 300)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	chooseMenu(t, state, hitTerminalMenuTools)
	if state.modal != modalRemoteTools {
		t.Fatalf("the containers dialog did not open: modal %d", state.modal)
	}
	waitFor(t, state, func() bool { return !state.remote.loading })
	return state, server, shell
}

// openRemoteToolsOnProcesses opens the dialog on its process tab, so a test can
// watch the first visit to a Docker tab.
func openRemoteToolsOnProcesses(t *testing.T) (*State, *remoteServer) {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{failures: map[string]error{}}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteToolsTab(session, remoteProcesses, true)
	waitFor(t, state, func() bool { return !state.remote.loading })
	return state, server
}

func TestNetworkTableListsTheSubnetBesideEachName(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteNetworks
	state.remote.resources = []remotetools.Resource{
		{Key: "21ac7f25775c", Cells: []string{"bridge", "172.17.0.0/16", "21ac7f25775c", "bridge", "local"}},
		{Key: "efa8b6418c02", Cells: []string{"host", "", "efa8b6418c02", "host", "local"}},
	}
	state.rebuildRemoteRows()
	canvas := remoteToolsPaint(t, state)
	view := &state.remote
	if view.tableCount != 5 || view.tableHeadings[1] != state.messages.Tools.RemoteColSubnet || view.rows[0].cells[1] != "172.17.0.0/16" {
		t.Fatalf("network table: count %d, headings %q, first row %+v", view.tableCount, view.tableHeadings, view.rows[0])
	}
	if !remoteCanvasHasText(canvas, "172.17.0.0/16") {
		t.Fatal("the painted network row has no subnet")
	}
}

func TestProcessTableShowsOnlyPortsReportedForEachPID(t *testing.T) {
	state, server := openRemoteToolsOnProcesses(t)
	canvas := remoteToolsPaint(t, state)
	view := &state.remote
	if view.tableCount != 7 || view.tableHeadings[5] != state.messages.Tools.RemoteColPorts {
		t.Fatalf("process table headings: %v", view.tableHeadings[:view.tableCount])
	}
	want := map[string]string{"2211": "80, 443", "3000": "443", "1": ""}
	if len(view.rows) != len(want) {
		t.Fatalf("got %d process rows, want %d", len(view.rows), len(want))
	}
	for _, row := range view.rows {
		if got := row.cells[5]; got != want[row.cells[0]] {
			t.Errorf("ports for PID %s = %q, want %q", row.cells[0], got, want[row.cells[0]])
		}
	}
	if !remoteCanvasHasText(canvas, "80, 443") {
		t.Error("the listener ports were not drawn")
	}
	clickRemoteToolsHeader(t, state, remoteTableHeaderID(remoteProcesses, 5))
	if view.rows[0].cells[0] != "2211" || view.rows[2].cells[0] != "1" {
		t.Errorf("sorting by port did not order by the lowest known port: %v", view.rows)
	}
	if probes := server.ran("# motty-process-ports"); probes != 1 {
		t.Errorf("port probes for one snapshot = %d, want 1", probes)
	}
}

func TestRemoteToolsListProcessesOnceAndNeverPoll(t *testing.T) {
	state, server, _ := openRemoteToolsDialog(t)
	if len(state.remote.rows) != 3 || state.remote.rows[0].cells[0] != "2211" || state.remote.rows[0].cells[2] != "42.5" {
		t.Fatalf("rows %+v", state.remote.rows)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	m := state.messages.Tools
	for _, id := range []gfx.ID{hitRemoteSortMemory, remoteTableHeaderID(remoteProcesses, 0)} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Errorf("control %d is not painted", id)
		}
	}
	for _, label := range []string{
		m.RemoteRefresh, m.RemoteClose, m.RemoteTerminate, m.RemoteForceKill,
		m.RemoteReniceLower, m.RemoteReniceNormal, m.RemoteReniceHigher,
	} {
		if _, ok := hitByLabelRoleLast(&canvas, label, gfx.RoleButton); !ok {
			t.Errorf("control %q is not painted", label)
		}
	}
	if _, ok := hitByLabelRole(&canvas, m.RemoteTabProcesses, gfx.RoleListBox); !ok {
		t.Error("the process table is not a page control")
	}
	if _, ok := hitByLabelRole(&canvas, state.messages.Tools.RemoteStop, gfx.RoleButton); ok {
		t.Error("a container action shows on the process tab")
	}
	for index := 0; index < 5; index++ {
		state.Wake()
		state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	}
	if server.ran("LC_ALL=C ps") != 1 {
		t.Fatalf("%d listings for one open", server.ran("LC_ALL=C ps"))
	}
	clickRemoteToolsHeader(t, state, hitRemoteSortMemory)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if server.ran("LC_ALL=C ps") != 1 || state.remote.rows[0].cells[0] != "1" {
		t.Fatalf("after sorting by memory: %q, first %q", server.commands, state.remote.rows[0].cells[0])
	}
	clickRemoteToolsHeader(t, state, hitRemoteSortMemory)
	if state.remote.rows[0].cells[0] != "3000" || server.ran("LC_ALL=C ps") != 1 {
		t.Fatal("descending should reorder the loaded snapshot without another command")
	}
}

func TestRemoteProcessFooterSeparatesCollectionTimeFromSearchSummary(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	summary, ok := hitByID(&canvas, hitRemoteSearchScope)
	if !ok {
		t.Fatal("search summary is missing")
	}
	if strings.Contains(summary.Hint, state.remote.collectedAt.Format("2006-01-02 15:04:05")) {
		t.Fatalf("collection time remains in the search summary: %q", summary.Hint)
	}
	snapshot, ok := hitByID(&canvas, hitRemoteSnapshotStatus)
	if !ok || !strings.Contains(snapshot.Label, state.remote.collectedAt.Format("2006-01-02 15:04:05")) {
		t.Fatalf("collection time is missing from the footer: %+v", snapshot)
	}
	count := fmt.Sprintf(state.messages.Tools.RemoteLoadedFmt, len(state.remote.rows))
	countBounds, found := remoteCanvasExactTextBounds(&canvas, count)
	if !found {
		t.Fatalf("footer does not show %q", count)
	}
	table, ok := hitByLabelRole(&canvas, state.messages.Tools.RemoteTabProcesses, gfx.RoleListBox)
	if !ok {
		t.Fatal("the process table is not painted")
	}
	if countBounds.Y < table.Bounds.Bottom()-1 ||
		snapshot.Bounds.Y < table.Bounds.Bottom()-1 {
		t.Fatalf("footer is not below the process table: count=%+v snapshot=%+v table=%+v",
			countBounds, snapshot.Bounds, table.Bounds)
	}
}

func TestSignallingAProcessAsksFirstAndReturnsToTheList(t *testing.T) {
	state, server, _ := openRemoteToolsDialog(t)
	canvas := remoteToolsPaint(t, state)
	terminate, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemoteTerminate, gfx.RoleButton)
	if !ok || !terminate.Disabled {
		t.Fatalf("no-selection Terminate is offered: %+v found=%v", terminate, ok)
	}
	if state.modal != modalRemoteTools {
		t.Fatalf("no selection: modal %d", state.modal)
	}
	selectRemoteToolsRow(state, 0) // the busiest, process 2211
	clickRemoteToolsAction(t, state, hitRemoteKill)
	if state.modal != modalForm || state.form.title != state.messages.Tools.RemoteConfirmKillTitle || !strings.Contains(state.form.description, "2211") {
		t.Fatalf("no confirmation: modal %d %q %q", state.modal, state.form.title, state.form.description)
	}
	state.Click(hitFormCancel)
	if state.modal != modalRemoteTools || server.ran("kill") != 0 {
		t.Fatalf("cancelling: modal %d, %d signals", state.modal, server.ran("kill"))
	}
	clickRemoteToolsAction(t, state, hitRemoteKill)
	state.Click(hitFormSubmit)
	if state.modal != modalRemoteTools {
		t.Fatalf("confirming left modal %d", state.modal)
	}
	waitFor(t, state, func() bool {
		return server.ran("kill -KILL 2211") == 1 && !state.remote.loading && server.ran("LC_ALL=C ps") == 2
	})
	if !strings.Contains(state.remote.status, "KILL") || state.remote.failed {
		t.Fatalf("status %q", state.remote.status)
	}
}

func TestAServerThatRefusesASignalIsReportedInTheDialog(t *testing.T) {
	state, server, _ := openRemoteToolsDialog(t)
	server.failures["kill -TERM"] = errors.New("exit status 1")
	selectRemoteToolsRow(state, 1)
	clickRemoteToolsAction(t, state, hitRemoteTerminate)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return state.remote.failed && !state.remote.loading })
	if !strings.Contains(state.remote.status, "denied by the test") || strings.Contains(state.remote.status, "second line") {
		t.Fatalf("status %q", state.remote.status)
	}
}

func TestRemoteToolsManageContainers(t *testing.T) {
	state, server, shell := openRemoteContainersDialog(t)
	listed := server.ranPart("docker ps")
	if state.remote.rows[0].cells[0] != "web" || server.ranPart("docker ps") != listed {
		t.Fatalf("rows %+v", state.remote.rows)
	}
	selectRemoteToolsRow(state, 1) // old-job, stopped
	clickRemoteToolsAction(t, state, hitRemoteStart)
	waitFor(t, state, func() bool {
		return server.ranPart("docker start a1b2c3d4e5f6") == 1 && !state.remote.loading && server.ranPart("docker ps") == listed+1
	})

	rightClickRemoteToolsRow(t, state, 1)
	clickRemoteToolsMenuItem(t, state, state.messages.Tools.RemoteRemove)
	if state.modal != modalForm || !strings.Contains(state.form.description, "old-job") {
		t.Fatalf("no confirmation before removing: modal %d", state.modal)
	}
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return server.ranPart("docker rm a1b2c3d4e5f6") == 1 })

	waitFor(t, state, func() bool { return !state.remote.loading })
	selectRemoteToolsRow(state, 0) // web
	clickRemoteToolsAction(t, state, hitRemoteLogs)
	// The command is built for the server's engine off the window thread.
	waitFor(t, state, func() bool { return strings.Contains(shell.typed(), "docker logs -f --tail 200 0f1e2d3c4b5a\r") })
	if state.modal != modalNone || !strings.Contains(shell.typed(), "docker logs -f --tail 200 0f1e2d3c4b5a\r") {
		t.Fatalf("modal %d, the terminal got %q", state.modal, shell.typed())
	}
}

func TestRemoteToolsContainerShellOpensSharedTabWithoutTypingIntoOriginal(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	server := &remoteServer{failures: map[string]error{}}
	original.runCommand = server.run
	state.openRemoteTools(source)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	selectRemoteToolsRow(state, 0) // running web
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	button, painted := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteEnterShell, gfx.RoleButton)
	if !painted || button.Disabled {
		t.Fatalf("container Shell action missing or disabled: %+v, painted=%v", button, painted)
	}
	clickRemoteToolsAction(t, state, hitRemoteShell)
	waitFor(t, state, func() bool { return len(state.sessions) == 2 && state.modal == modalNone })
	if len(world.conns) != 1 || len(world.shared) != 1 ||
		len(original.shells) != 1 || len(world.shared[0].configs) != 1 ||
		world.shared[0].configs[0].Command != "docker exec -it 0f1e2d3c4b5a"+strings.Repeat("0", 52)+" sh" ||
		server.ranPart("docker exec 0f1e2d3c4b5a"+strings.Repeat("0", 52)+" sh -c :") != 1 {
		t.Fatalf("dials=%d shares=%d originalShells=%d childConfigs=%+v probes=%q", len(world.conns), len(world.shared), len(original.shells), world.shared[0].configs, server.commands)
	}
}

func TestRemoteToolsContainerShellUsesConfiguredCustomCommand(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.containerShellMode = containerShellCustom
	state.containerShellCommand = `sh -c "cd /app && exec sh"`
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	server := &remoteServer{}
	original.runCommand = server.run
	state.openRemoteTools(source)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteShell)
	waitFor(t, state, func() bool { return len(state.sessions) == 2 && state.modal == modalNone })
	want := "docker exec -it 0f1e2d3c4b5a" + strings.Repeat("0", 52) + " sh -c 'cd /app && exec sh'"
	if len(world.shared) != 1 || len(world.shared[0].configs) != 1 || world.shared[0].configs[0].Command != want {
		t.Fatalf("configured custom container command = %+v, want %q", world.shared, want)
	}
}

func TestRemoteToolsContainerShellCustomDialog(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	server := &remoteServer{}
	original.runCommand = server.run
	state.openRemoteTools(source)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	selectRemoteToolsRow(state, 0)
	ct, ok := state.selectedContainer()
	if !ok {
		t.Fatal("missing selected container")
	}
	state.askCustomContainerShell(ct)
	if state.modal != modalForm {
		t.Fatalf("askCustomContainerShell did not open form modal: modal=%d", state.modal)
	}
	state.form.set(0, "bash 'unclosed")
	state.submitForm()
	if state.modal != modalForm || state.form.dialogError == "" {
		t.Fatalf("invalid custom command was not rejected: modal=%d err=%q", state.modal, state.form.dialogError)
	}
	state.form.set(0, `sh -c "cd /app && exec sh"`)
	state.submitForm()
	waitFor(t, state, func() bool { return len(state.sessions) == 2 && state.modal == modalNone })
	want := "docker exec -it 0f1e2d3c4b5a" + strings.Repeat("0", 52) + " sh -c 'cd /app && exec sh'"
	if len(world.shared) != 1 || len(world.shared[0].configs) != 1 || world.shared[0].configs[0].Command != want {
		t.Fatalf("custom container command = %+v, want %q", world.shared, want)
	}
}

func TestRemoteToolsContainerShellRejectsStoppedSelection(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	selectRemoteToolsRow(state, 1) // exited job
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	button, painted := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteEnterShell, gfx.RoleButton)
	if !painted || !button.Disabled {
		t.Fatalf("stopped container offered Shell: button=%+v painted=%v", button, painted)
	}
	clickRemoteToolsAction(t, state, hitRemoteShell)
	if server.ranPart("docker exec") != 0 || len(state.sessions) != 1 || state.modal != modalRemoteTools {
		t.Fatalf("stopped container opened a Shell: probes=%q tabs=%d modal=%d", server.commands, len(state.sessions), state.modal)
	}
}

func TestRemoteToolsWindowsHostNeverProbesPOSIXContainerShell(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	source, _ := state.remoteSession()
	source.host.System = sshconn.SystemWindows
	selectRemoteToolsRow(state, 0)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	button, painted := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteEnterShell, gfx.RoleButton)
	if !painted || !button.Disabled {
		t.Fatalf("Windows SSH host offered Shell: button=%+v painted=%v", button, painted)
	}
	clickRemoteToolsAction(t, state, hitRemoteShell)
	if server.ranPart("docker inspect") != 0 || server.ranPart("docker exec") != 0 || len(state.sessions) != 1 {
		t.Fatalf("Windows host probed a POSIX container Shell: commands=%q", server.commands)
	}
}

func TestRemoteToolsContainerShellFailureDoesNotCreateATab(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	server := &remoteServer{failures: map[string]error{"docker exec": errors.New("exit status 1")}}
	original.runCommand = server.run
	state.openRemoteTools(source)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteShell)
	waitFor(t, state, func() bool { return !state.remote.loading && state.remote.failed })
	if len(state.sessions) != 1 || len(world.shared) != 0 || state.modal != modalRemoteTools {
		t.Fatalf("failed probe opened tab: sessions=%d shares=%d modal=%d", len(state.sessions), len(world.shared), state.modal)
	}
}

func TestRemoteToolsContainerShellIgnoresClosedDialogResult(t *testing.T) {
	world, options := newSharingWorld(t)
	notified := make(chan struct{}, 2)
	options.Invalidate = func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	}
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	server := &remoteServer{failures: map[string]error{}}
	started, release := make(chan struct{}), make(chan struct{})
	original.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		if strings.Contains(command, "docker exec") {
			close(started)
			<-release
		}
		return server.run(ctx, command, limit)
	}
	state.openRemoteTools(source)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteShell)
	<-started
	clickRemoteToolsAction(t, state, hitRemoteClose)
	for len(notified) > 0 {
		<-notified
	}
	close(release)
	select {
	case <-notified:
		state.Wake()
	case <-time.After(2 * time.Second):
		t.Fatal("probe result was never delivered")
	}
	if state.modal != modalNone || len(state.sessions) != 1 || len(world.shared) != 0 {
		t.Fatalf("closed dialog's stale probe opened a tab: modal=%d tabs=%d shares=%d", state.modal, len(state.sessions), len(world.shared))
	}
}

func TestRemoteToolsExplainWhyThereIsNothingToShow(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{failures: map[string]error{"docker ps": errors.New("exit status 127")}}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteTools(session)
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !state.remote.failed || state.remote.status != state.messages.Tools.RemoteErrNoDocker || len(state.remote.rows) != 0 {
		t.Fatalf("status %q, rows %d", state.remote.status, len(state.remote.rows))
	}
	text := state.remoteErrorText(remotetools.ErrNoContainerRuntime)
	if text != state.messages.Tools.RemoteErrNoDocker {
		t.Fatalf("text %q", text)
	}
	text = state.remoteErrorText(&remotetools.Failure{Message: "ps: bad option", Err: remotetools.ErrUnsupported})
	if !strings.Contains(text, "ps: bad option") {
		t.Fatalf("text %q", text)
	}
}

func TestAStaleAnswerDoesNotReplaceTheListTheUserIsLookingAt(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	before := len(state.remote.rows)
	state.remote.serial += 5
	state.aiPost(func(s *State) {}) // nothing to apply
	state.Wake()
	if len(state.remote.rows) != before {
		t.Fatalf("rows changed from %d to %d", before, len(state.remote.rows))
	}
}

func TestClosingRemoteToolsWhileALoadIsOnItsWayIgnoresTheAnswer(t *testing.T) {
	state, _, _, _ := liveSession(t)
	release := make(chan struct{})
	fake := state.sessions[0].conn.(*fakeConn)
	fake.runCommand = func(ctx context.Context, command string, _ int) ([]byte, error) {
		<-release
		return []byte(processFixture), nil
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteTools(session)
	clickRemoteToolsAction(t, state, hitRemoteClose)
	close(release)
	for index := 0; index < 50; index++ {
		state.Wake()
	}
	if len(state.remote.rows) != 0 || state.modal != modalNone {
		t.Fatalf("rows %d, modal %d", len(state.remote.rows), state.modal)
	}
}

func TestRemoteToolsReadFromOldHostCannotReplaceNewHostRows(t *testing.T) {
	world, options := newSharingWorld(t)
	notified := make(chan struct{}, 16)
	options.Invalidate = func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	}
	state := newTestState(t, options)
	world.connectFirst(t, state)
	a := &state.sessions[0]
	a.term.live = true
	aID := a.ID
	hostB := a.host
	hostB.ID, hostB.Label, hostB.Address = 0, "Host B", "host-b.example.test"
	b := state.newHostSession(hostB)
	a, _ = state.sessionByIDPointer(aID)
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	b.term.live = true
	startA, releaseA := make(chan struct{}), make(chan struct{})
	world.conns[0].runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		command = unwrapRemoteShell(command)
		switch {
		case strings.HasPrefix(command, "# motty-process-ports\n"):
			return []byte("9090 8080\n"), nil
		case strings.Contains(command, "ps -e "):
			close(startA)
			<-releaseA
			return []byte(processFixture), nil
		default:
			return nil, errors.New("identity unavailable")
		}
	}
	world.conns[1].runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		command = unwrapRemoteShell(command)
		switch {
		case strings.HasPrefix(command, "# motty-process-ports\n"):
			return []byte("9090 443\n"), nil
		case strings.Contains(command, "ps -e "):
			return []byte(" 9090 bob 9.0 3.0 00:01:00 b-service\n"), nil
		default:
			return nil, errors.New("identity unavailable")
		}
	}
	state.activeSessionID = a.ID
	state.remote.tab = remoteProcesses
	state.openRemoteTools(a)
	<-startA
	clickRemoteToolsAction(t, state, hitRemoteClose)
	state.activeSessionID = b.ID
	state.openRemoteTools(b)
	waitFor(t, state, func() bool {
		return !state.remote.loading && len(state.remote.procs) == 1 && state.remote.procs[0].PID == 9090
	})
	for len(notified) > 0 {
		<-notified
	}
	close(releaseA)
	select {
	case <-notified:
		state.Wake()
	case <-time.After(2 * time.Second):
		t.Fatal("old host result never returned")
	}
	if state.remote.session != b.ID || len(state.remote.procs) != 1 || state.remote.procs[0].PID != 9090 || state.remote.procs[0].ListeningPorts != "443" {
		t.Fatalf("old host replaced B: source=%d rows=%+v", state.remote.session, state.remote.procs)
	}
}

func TestRemoteToolsListAndRemoveImagesVolumesAndNetworks(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabImages)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	if state.remote.rows[0].cells[0] != "debian:bookworm-slim" || state.remote.rows[0].cells[1] != "d4c45f66efc5" {
		t.Fatalf("image row %+v", state.remote.rows[0])
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteRemove, gfx.RoleButton); !ok {
		t.Error("an image tab has no Remove")
	}
	if _, ok := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteStart, gfx.RoleButton); ok {
		t.Error("a container action shows on the images tab")
	}

	// Remove asks first, and removes a tagged image by its reference.
	clickRemoteToolsAction(t, state, hitRemoteRemove)
	if state.remote.status != state.messages.Tools.RemoteNeedSelection {
		t.Fatalf("nothing selected, status %q", state.remote.status)
	}
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteRemove)
	if state.modal != modalForm || state.form.title != state.messages.Tools.RemoteConfirmRemoveImageTitle || !strings.Contains(state.form.description, "debian:bookworm-slim") {
		t.Fatalf("no confirmation: modal %d %q", state.modal, state.form.title)
	}
	state.Click(hitFormCancel)
	if server.ranPart("docker rmi") != 0 {
		t.Fatal("cancelling still removed the image")
	}
	clickRemoteToolsAction(t, state, hitRemoteRemove)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool {
		return server.ranPart("docker rmi debian:bookworm-slim") == 1 && !state.remote.loading && server.ranPart("docker images") == 2
	})

	// An image without a tag has nothing to be addressed by but its ID.
	selectRemoteToolsRow(state, 1)
	clickRemoteToolsAction(t, state, hitRemoteRemove)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return server.ranPart("docker rmi cf001c2f8af7") == 1 })

	waitFor(t, state, func() bool { return !state.remote.loading })
	server.failures["docker ps"] = errors.New("exit status 1")
	server.psFailureOutput = "permission denied while trying to connect to the Docker daemon socket"
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabVolumes)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 1 })
	if row := state.remote.rows[0]; !row.usageUnknown || row.cells[3] != state.messages.Tools.RemoteVolumeUsageUnknown ||
		!state.remote.failed || !strings.Contains(state.remote.status, "permission denied") {
		t.Fatalf("volume row = %+v, status = %q", row, state.remote.status)
	}
	delete(server.failures, "docker ps")
	state.refreshRemoteTools()
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 1 })
	if row := state.remote.rows[0]; row.usageUnknown || row.cells[3] != state.messages.Tools.RemoteUnused || state.remote.failed {
		t.Fatalf("volume row after refresh = %+v, status = %q", row, state.remote.status)
	}
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteRemove)
	if state.form.title != state.messages.Tools.RemoteConfirmRemoveVolumeTitle {
		t.Fatalf("a volume's confirmation is %q", state.form.title)
	}
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return server.ranPart("docker volume rm pgdata") == 1 })
}

func TestReniceUsesTheSelectedProcessAndShowsTheServersRefusal(t *testing.T) {
	state, server, _ := openRemoteToolsDialog(t)
	canvas := remoteToolsPaint(t, state)
	renice, ok := hitByLabelRoleLast(canvas, state.messages.Tools.RemoteReniceLower, gfx.RoleButton)
	if !ok || !renice.Disabled {
		t.Fatalf("no-selection renice is offered: %+v found=%v", renice, ok)
	}
	selectRemoteToolsRow(state, 0) // 2211
	clickRemoteToolsAction(t, state, hitRemoteNiceLower)
	waitFor(t, state, func() bool {
		return server.ran("renice 10 -p 2211") == 1 && !state.remote.loading && server.ran("LC_ALL=C ps") == 2
	})
	if state.remote.failed {
		t.Fatalf("status %q", state.remote.status)
	}
	server.failures["renice -5"] = errors.New("exit status 1")
	clickRemoteToolsAction(t, state, hitRemoteNiceHigher)
	waitFor(t, state, func() bool { return state.remote.failed && !state.remote.loading })
	if !strings.Contains(state.remote.status, "denied by the test") {
		t.Fatalf("status %q", state.remote.status)
	}
}

func TestRemoteToolsManageComposeProjects(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabCompose)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	if state.remote.rows[0].cells[0] != "batch" || state.remote.rows[1].cells[2] != "/srv/web/compose.yml" {
		t.Fatalf("rows %+v", state.remote.rows)
	}
	selectRemoteToolsRow(state, 0)
	clickRemoteToolsAction(t, state, hitRemoteRestart)
	waitFor(t, state, func() bool {
		return server.ranPart("docker compose -p batch restart") == 1 && !state.remote.loading && server.ranPart("docker compose ls") == 2
	})
	// Down asks first.
	clickRemoteToolsAction(t, state, hitRemoteDown)
	if state.modal != modalForm || !strings.Contains(state.form.description, "batch") {
		t.Fatalf("no confirmation: modal %d", state.modal)
	}
	state.Click(hitFormCancel)
	if server.ranPart("docker compose -p batch down") != 0 {
		t.Fatal("cancelling still ran down")
	}
	clickRemoteToolsAction(t, state, hitRemoteDown)
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return server.ranPart("docker compose -p batch down") == 1 })
}

func TestAServerWithoutComposeSaysSo(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	if got := state.remoteErrorText(remotetools.ErrNoCompose); got != state.messages.Tools.RemoteErrNoCompose {
		t.Fatalf("text %q", got)
	}
}

func TestPullingAnImageTypesTheCommandIntoTheTerminal(t *testing.T) {
	state, server, shell := openRemoteContainersDialog(t)
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabImages)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByLabelRoleLast(&canvas, state.messages.Tools.RemotePull, gfx.RoleButton); !ok {
		t.Fatal("the images tab has no Pull")
	}
	if _, ok := hitByLabelRoleLast(&canvas, state.messages.Tools.RemoteCreate, gfx.RoleButton); ok {
		t.Fatal("the images tab offers to create one")
	}

	clickRemoteToolsAction(t, state, hitRemotePull)
	if state.modal != modalForm {
		t.Fatalf("no question: modal %d", state.modal)
	}
	state.form.set(0, "nginx; reboot")
	state.Click(hitFormSubmit)
	if state.form.dialogError != state.messages.Tools.RemoteBadImage || shell.typed() != "" {
		t.Fatalf("a bad reference: error %q, typed %q", state.form.dialogError, shell.typed())
	}
	state.form.set(0, "ghcr.io/org/app:1.2")
	state.Click(hitFormSubmit)
	// The engine the server runs is found off the window thread, so the command
	// reaches the terminal a round trip after the form is submitted.
	waitFor(t, state, func() bool { return strings.Contains(shell.typed(), "docker pull ghcr.io/org/app:1.2\r") })
	if state.modal != modalNone {
		t.Fatalf("modal %d after the pull, typed %q", state.modal, shell.typed())
	}
	if server.ranPart("docker pull") != 0 {
		t.Fatal("the pull ran in the background instead of the terminal")
	}
}

func TestCreatingAVolumeAndANetworkFromTheirTabs(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	for _, entry := range []struct {
		tab     string
		title   string
		command string
	}{
		{state.messages.Tools.RemoteTabVolumes, state.messages.Tools.RemoteCreateVolumeTitle, "docker volume create scratch"},
		{state.messages.Tools.RemoteTabNetworks, state.messages.Tools.RemoteCreateNetworkTitle, "docker network create scratch"},
	} {
		clickSettingsChoice(t, state, entry.tab)
		waitFor(t, state, func() bool { return !state.remote.loading })
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if _, ok := hitByLabelRoleLast(&canvas, state.messages.Tools.RemotePull, gfx.RoleButton); ok {
			t.Fatal("a tab that creates offers a pull")
		}
		clickRemoteToolsAction(t, state, hitRemoteCreate)
		if state.modal != modalForm || state.form.title != entry.title {
			t.Fatalf("modal %d, form %q, want %q", state.modal, state.form.title, entry.title)
		}
		state.form.set(0, "no good")
		state.Click(hitFormSubmit)
		if state.form.dialogError != state.messages.Tools.RemoteBadName || server.ranPart(entry.command) != 0 {
			t.Fatalf("a bad name: error %q", state.form.dialogError)
		}
		state.form.set(0, "scratch")
		state.Click(hitFormSubmit)
		waitFor(t, state, func() bool { return server.ranPart(entry.command) == 1 && !state.remote.loading })
		if state.modal != modalRemoteTools {
			t.Fatalf("after creating, modal %d, want the tools again", state.modal)
		}
	}
}

func TestRemoteToolsOpensOnTheContainersTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.Click(hitContainerToolsOpen)
	if state.remote.tab != remoteContainers || state.remote.mode != remoteModeContainers {
		t.Fatalf("containers entry opened tab=%d mode=%d, want containers", state.remote.tab, state.remote.mode)
	}
	if containerTabChoices[0] != remoteContainers {
		t.Fatalf("container tab strip order is %v", containerTabChoices)
	}
	state.closeRemoteToolsSurface()
	state.Click(hitProcessToolsOpen)
	if state.remote.tab != remoteProcesses || state.remote.mode != remoteModeProcesses {
		t.Fatalf("processes entry opened tab=%d mode=%d, want processes", state.remote.tab, state.remote.mode)
	}
}

func TestRemoteToolsOfferSudoWhenTheDockerSocketRefusesTheUser(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	server.failures["docker ps"] = errors.New("exit status 1")
	server.psFailureOutput = "permission denied while trying to connect to the docker API at unix:///var/run/docker.sock\n"
	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading })
	if !state.remote.failed || !state.remote.needsPrivilege || state.remote.noDocker {
		t.Fatalf("failed %v, needsPrivilege %v, noDocker %v", state.remote.failed, state.remote.needsPrivilege, state.remote.noDocker)
	}
	server.psFailureOutput = ""
	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading })
	if state.remote.needsPrivilege || !state.remote.noDocker {
		t.Fatalf("a missing docker kept the privilege offer: %v", state.remote.needsPrivilege)
	}
}

// One containers read is one engine probe: the listing and its usage sample
// share the engine that answered instead of running the discovery chain again.
func TestRemoteToolsReadsContainersWithOneEngineProbe(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{failures: map[string]error{}}
	fake.runCommand = server.run
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openRemoteTools(session)
	waitFor(t, state, func() bool { return !state.remote.loading })
	probes := server.countCommands(func(command string) bool {
		return strings.HasPrefix(command, "# motty-container-runtime")
	})
	if probes != 1 {
		t.Fatalf("%d engine probes for one containers read: %q", probes, server.commands)
	}
	if server.ranPart("docker ps") != 1 || server.ranPart("docker stats") != 1 {
		t.Fatalf("containers read commands: %q", server.commands)
	}
}

// Switching tabs shows what the tab listed before; it does not read the server
// again. Refresh and auto refresh are the ways to read it again.
func TestRemoteToolsKeepsEachTabsListingWhenSwitchingBack(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	containers := server.ranPart("{{.Names}}")
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabImages)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	images := server.ranPart("docker images")
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabContainers)
	if state.remote.loading || len(state.remote.rows) != 2 || server.ranPart("{{.Names}}") != containers {
		t.Fatalf("containers were read again: loading=%v rows=%d commands=%q", state.remote.loading, len(state.remote.rows), server.commands)
	}
	clickSettingsChoice(t, state, state.messages.Tools.RemoteTabImages)
	if state.remote.loading || server.ranPart("docker images") != images {
		t.Fatalf("images were read again: loading=%v commands=%q", state.remote.loading, server.commands)
	}
}

// Refresh is what reads a cached tab again.
func TestRemoteToolsRefreshReadsTheCachedTabAgain(t *testing.T) {
	state, server, _ := openRemoteContainersDialog(t)
	containers := server.ranPart("docker ps")
	state.refreshRemoteToolsExplicit()
	waitFor(t, state, func() bool { return !state.remote.loading })
	if server.ranPart("docker ps") != containers+1 {
		t.Fatalf("refresh did not read the tab: %q", server.commands)
	}
}
