package workbench

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"sync"
)

// The fake remote host the tool window tests run commands against. main's test
// pruning removed the file that held it; these window tests still need it.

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

func selectRemoteToolsWindowRow(w *remoteToolsWindow, index int) {
	if index >= 0 && index < len(w.ui.remote.rows) {
		w.ui.remote.selected = w.ui.remote.rows[index].key
	}
	if w.ui.remote.processDetails.open {
		w.act(hitRemoteProcessDetailsDismiss)
	}
}
