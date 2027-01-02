package remotetools

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func decodePowerShell(t *testing.T, command string) string {
	t.Helper()
	parts := strings.Fields(command)
	if len(parts) != 6 {
		t.Fatalf("unexpected invocation: %d arguments", len(parts))
	}
	b, err := base64.StdEncoding.DecodeString(parts[5])
	if err != nil || len(b)%2 != 0 {
		t.Fatal("invalid UTF-16LE command")
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

func TestWindowsProcessSnapshotUsesEncodedCommandAndStaysReadOnly(t *testing.T) {
	r := &captureRunner{output: []byte(`[{"pid":42,"parent":4,"user":"域\\操作员","state":3,"cpu":12.5,"memory":2,"rss":67108864,"virtual":134217728,"elapsed":90061,"command":"C:\\程序\\服务.exe --名字 中文"}]`)}
	snapshot, err := ReadSafeProcessSnapshot(context.Background(), ForSystem(r, "windows"), SortCPU)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Processes) != 1 || snapshot.Processes[0].Elapsed != "1-01:01:01" ||
		snapshot.Processes[0].ParentPID != 4 || snapshot.Processes[0].State != "Running" ||
		snapshot.Processes[0].ResidentBytes != 64<<20 || snapshot.Processes[0].VirtualBytes != 128<<20 ||
		snapshot.Processes[0].StartIdentity != "" {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	// The bounded snapshot must fit cmd.exe's command-line budget.
	if len(encodePowerShell(windowsProcessScript)) >= 7800 {
		t.Fatal("script exceeds SSH cmd.exe budget")
	}
}

func TestWindowsProcessStateLabelsMatchCIMExecutionStates(t *testing.T) {
	for code, want := range map[int]string{
		0: "Unknown", 2: "Ready", 3: "Running", 4: "Blocked",
		5: "Suspended", 6: "Terminated", 7: "Stopped", 8: "Growing",
		9: "Not Responding",
	} {
		if got := windowsProcessState(code); got != want {
			t.Errorf("ExecutionState %d = %q, want %q", code, got, want)
		}
	}
}

func TestUnixSnapshotReadsProcessDetailsForTheListAndDialog(t *testing.T) {
	r := &captureRunner{output: []byte("42 7 alice S< 8.5 2.25 2048 8192 01:02:03 worker --job daily\n")}
	snapshot, err := ReadProcessSnapshot(context.Background(), ForSystem(r, "linux"), SortCPU)
	if err != nil || len(snapshot.Processes) != 1 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	got := snapshot.Processes[0]
	if got.PID != 42 || got.ParentPID != 7 || got.User != "alice" || got.State != "S<" ||
		got.CPU != 8.5 || got.Memory != 2.25 || got.ResidentBytes != 2<<20 ||
		got.VirtualBytes != 8<<20 || got.Elapsed != "01:02:03" || got.Command != "worker --job daily" {
		t.Fatalf("process=%+v", got)
	}
	if !strings.Contains(r.command, "-o ppid=") || !strings.Contains(r.command, "-o rss=") ||
		!strings.Contains(r.command, "-o vsz=") {
		t.Fatalf("snapshot command lacks detail columns: %s", r.command)
	}
}

func TestWindowsSnapshotRejectsMalformedAndLabelsLimits(t *testing.T) {
	for _, s := range []string{`null`, `{}`, `[{"pid":0,"cpu":1}]`, `[{"pid":2,"cpu":null}]`, `[{"pid":2,"cpu":-1}]`, `[{"pid":2,"cpu":0,"memory":101}]`, `[{"pid":0,"cpu":0},{"pid":-1,"cpu":0}]`} {
		if _, err := parseWindowsProcesses([]byte(s), SortCPU); !errors.Is(err, ErrMalformed) {
			t.Fatalf("accepted %s: %v", s, err)
		}
	}
	// A row that went bad between the CIM query and the perf counters must not
	// discard the machine's readable processes.
	rows, err := parseWindowsProcesses([]byte(`[{"pid":2,"cpu":1,"memory":1,"command":"a","truncated":true},{"pid":3,"cpu":null},{"pid":4,"cpu":0,"memory":2,"command":"b"},{"pid":4,"cpu":0,"memory":2,"command":"dup"}]`), SortMemory)
	if err != nil || !rows.CommandsTruncated || len(rows.Processes) != 2 || rows.Processes[0].PID != 4 || rows.Processes[1].PID != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}

type captureRunner struct {
	command string
	output  []byte
	err     error
}

func (r *captureRunner) RunCommand(_ context.Context, c string, _ int) ([]byte, error) {
	r.command = c
	return r.output, r.err
}

func TestDockerCommandSurvivesWindowsDefaultShellAndMissingCLI(t *testing.T) {
	r := &captureRunner{output: []byte("motty-docker-missing\n"), err: errors.New("exit 127")}
	_, err := Containers(context.Background(), ForSystem(r, "windows"))
	if !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatal(err)
	}
	script := decodePowerShell(t, r.command)
	if !strings.Contains(script, "'{{.ID}}|{{.Names}}|") || !strings.Contains(script, "exit $LASTEXITCODE") || !strings.Contains(script, "Docker\\Docker\\resources") {
		t.Fatal("Docker arguments or exit status lost")
	}
}

func TestDarwinSnapshotSkipsProcfsAndDockerFindsDesktop(t *testing.T) {
	r := &captureRunner{output: []byte("42 alice 2.0 1.0 01:20 /Applications/应用.app/Contents/MacOS/server\n")}
	rows, err := ReadSafeProcessSnapshot(context.Background(), ForSystem(r, "darwin"), SortCPU)
	if err != nil || len(rows.Processes) != 1 || rows.Processes[0].StartIdentity != "" {
		t.Fatalf("%+v %v", rows, err)
	}
	if strings.Contains(r.command, "/proc") || !strings.Contains(r.command, "/bin/ps -A") {
		t.Fatal(r.command)
	}
	r.output = nil
	_, _ = Containers(context.Background(), ForSystem(r, "darwin"))
	if !strings.Contains(r.command, "/Applications/Docker.app/Contents/Resources/bin/docker") {
		t.Fatal("missing Desktop fallback")
	}
}

func TestDarwinMissingDockerMarksTheCommandOutput(t *testing.T) {
	r := &captureRunner{output: []byte("motty-docker-missing\n"), err: errors.New("exit 127")}
	if _, err := Containers(context.Background(), ForSystem(r, "darwin")); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing macOS Docker = %v", err)
	}
	// A command runner returns standard output only, so the marker must not be
	// redirected to stderr: a missing Docker would then surface as a bare exit
	// status instead of the explicit "not installed" state.
	script := unwrapPOSIXShell(t, r.command)
	if strings.Contains(script, ">&2") || !strings.Contains(script, "printf 'motty-docker-missing") {
		t.Fatalf("missing-CLI marker is not on stdout: %s", script)
	}
}

// fakeEngineDir holds scripts named after the engines, each printing its own
// name and arguments, so the chain a server would run is executed, not just read.
func fakeEngineDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		writeFakeEngine(t, dir, name, "#!/bin/sh\necho \""+name+" $*\"\n")
	}
	return dir
}

func writeFakeEngine(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

type localShellRunner struct{ path string }

func (r localShellRunner) RunCommand(ctx context.Context, command string, _ int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Env = []string{"PATH=" + r.path}
	return cmd.Output()
}

func skipWithoutUnixEngines(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX engine chain runs on the remote Unix shell")
	}
	for _, system := range []string{"linux", "darwin"} {
		for _, engine := range containerEngines(system) {
			for _, path := range engine.paths {
				if _, err := os.Stat(path); err == nil {
					t.Skip(path + " exists on this machine and would answer instead of the fixture")
				}
			}
		}
	}
}

func TestContainerCommandFallsBackToPodmanOnAUnixServer(t *testing.T) {
	skipWithoutUnixEngines(t)
	runner := ForSystem(localShellRunner{path: fakeEngineDir(t, "podman")}, "linux")
	output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
	if err != nil || strings.TrimSpace(string(output)) != "podman ps -a" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimePodman {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

// containerd is reached through nerdctl. The chain probes it after Docker and
// Podman and its resolved runtime runs nerdctl with the package's command.
func TestContainerCommandFallsBackToNerdctlOnAUnixServer(t *testing.T) {
	skipWithoutUnixEngines(t)
	runner := ForSystem(localShellRunner{path: fakeEngineDir(t, "nerdctl")}, "linux")
	output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
	if err != nil || strings.TrimSpace(string(output)) != "nerdctl ps -a" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimeContainerd {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

// A Docker or Podman CLI that cannot reach its engine must not hide a working
// nerdctl: the probe counts the engine that answers version.
func TestContainerCommandUsesNerdctlAfterEnginesThatCannotConnect(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	writeFakeEngine(t, dir, "docker", "#!/bin/sh\necho 'failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine'\nexit 1\n")
	writeFakeEngine(t, dir, "podman", "#!/bin/sh\necho 'Cannot connect to Podman'\nexit 1\n")
	writeFakeEngine(t, dir, "nerdctl", "#!/bin/sh\necho \"nerdctl $*\"\n")
	runner := ForSystem(localShellRunner{path: dir}, "linux")
	output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
	if err != nil || strings.TrimSpace(string(output)) != "nerdctl ps -a" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimeContainerd {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

func TestResolvedNerdctlEngineRunsCommandsDirectly(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	writeTracedEngine(t, dir, "nerdctl", trace, "exit 0\n")
	bound, runtime, err := ResolveEngine(context.Background(), ForSystem(localShellRunner{path: dir}, "linux"))
	if err != nil || runtime != RuntimeContainerd {
		t.Fatalf("ResolveEngine = %v %v", runtime, err)
	}
	if err := os.WriteFile(trace, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := bound.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(trace)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(data), "version") || strings.TrimSpace(string(data)) != "nerdctl ps -a" {
		t.Fatalf("the resolved nerdctl ran:\n%s", data)
	}
}

// A host reports its distribution ("fedora", "ubuntu"), not only "linux", and
// Podman is the engine on many of them. Every Unix system must reach it.
func TestContainerCommandFallsBackToPodmanOnEveryUnixDistribution(t *testing.T) {
	skipWithoutUnixEngines(t)
	for _, system := range []string{"linux", "ubuntu", "debian", "fedora", "rhel", "alpine", "freebsd", ""} {
		t.Run(system, func(t *testing.T) {
			runner := ForSystem(localShellRunner{path: fakeEngineDir(t, "podman")}, system)
			output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
			if err != nil || strings.TrimSpace(string(output)) != "podman ps -a" {
				t.Fatalf("output=%q err=%v", output, err)
			}
			if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimePodman {
				t.Fatalf("runtime=%v err=%v", got, err)
			}
		})
	}
}

func TestContainerCommandPrefersDockerWhenBothExist(t *testing.T) {
	skipWithoutUnixEngines(t)
	runner := ForSystem(localShellRunner{path: fakeEngineDir(t, "docker", "podman")}, "linux")
	output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
	if err != nil || strings.TrimSpace(string(output)) != "docker ps -a" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimeDocker {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

func TestAutoUsesNativePodmanBehindDockerWrapper(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	writeFakeEngine(t, dir, "docker", `#!/bin/sh
echo 'Emulate Docker CLI using podman. Create /etc/containers/nodocker to quiet msg.' >&2
exec podman "$@"
`)
	writeFakeEngine(t, dir, "podman", `#!/bin/sh
case "$1" in
version) echo 'Client:       Podman Engine' ;;
ps) echo '2452aaf857d3|motty4767|localhost/motty4767:latest|created|Created|||""' ;;
esac
`)
	ctx := context.Background()
	for _, tc := range []struct {
		tool string
		want Runtime
	}{{"", RuntimePodman}, {"docker", RuntimeDocker}, {"podman", RuntimePodman}} {
		runner := ForContainerTool(localShellRunner{path: dir}, "linux", tc.tool)
		resolved, got, err := ResolveEngine(ctx, runner)
		if err != nil || got != tc.want {
			t.Errorf("tool %q: runtime=%v err=%v, want %v", tc.tool, got, err, tc.want)
		}
		if tc.tool == "" {
			rows, err := Containers(ctx, resolved)
			if err != nil || len(rows) != 1 || rows[0].Name != "motty4767" {
				t.Errorf("automatic listing=%+v err=%v", rows, err)
			}
		}
	}
}

// The Docker a WSL distribution inherits from Docker Desktop on Windows is on
// PATH but reaches no engine there, while Podman runs inside the distribution
// (#2006). Being installed is not enough: the engine that answers is used.
func TestContainerCommandSkipsADockerThatReachesNoEngine(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	writeFakeEngine(t, dir, "docker", "#!/bin/sh\necho 'failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine; "+
		"check if the path is correct and if the daemon is running: open //./pipe/dockerDesktopLinuxEngine: The system cannot find the file specified.'\nexit 1\n")
	writeFakeEngine(t, dir, "podman", "#!/bin/sh\necho \"podman $*\"\n")
	runner := ForSystem(localShellRunner{path: dir}, "linux")
	output, err := runner.RunCommand(context.Background(), "docker ps -a", 1024)
	if err != nil || strings.TrimSpace(string(output)) != "podman ps -a" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimePodman {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

// With no other engine to use, a Docker that reaches none still runs, so the
// user reads its own message instead of "not installed".
func TestContainerCommandRunsASilentEngineWhenItIsTheOnlyOne(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	writeFakeEngine(t, dir, "docker", "#!/bin/sh\necho 'failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine'\nexit 1\n")
	runner := ForSystem(localShellRunner{path: dir}, "linux")
	_, err := Containers(context.Background(), runner)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Message != "failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine" {
		t.Fatalf("Containers = %v, want the engine's own message", err)
	}
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimeDocker {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
}

// A socket that refuses the login user is an engine that is there: Docker keeps
// coming first when Podman is installed too, and its refusal is what surfaces
// for the sudo switch.
func TestContainerCommandKeepsADockerThatRefusesTheUser(t *testing.T) {
	skipWithoutUnixEngines(t)
	const refused = "Got permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock"
	dir := t.TempDir()
	writeFakeEngine(t, dir, "docker", "#!/bin/sh\necho '"+refused+"'\nexit 1\n")
	writeFakeEngine(t, dir, "podman", "#!/bin/sh\necho \"podman $*\"\n")
	runner := ForSystem(localShellRunner{path: dir}, "linux")
	if got, err := DetectRuntime(context.Background(), runner); err != nil || got != RuntimeDocker {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
	if _, err := Containers(context.Background(), runner); !errors.Is(err, ErrContainerPermission) {
		t.Fatalf("Containers = %v, want the permission refusal", err)
	}
}

func TestNeitherEngineIsReportedAsMissingRuntime(t *testing.T) {
	skipWithoutUnixEngines(t)
	runner := ForSystem(localShellRunner{path: t.TempDir()}, "linux")
	if _, err := Containers(context.Background(), runner); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("Containers = %v", err)
	}
	if _, err := DetectRuntime(context.Background(), runner); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("DetectRuntime = %v", err)
	}
}

func TestWindowsProbeAndCommandShareTheEngineSearch(t *testing.T) {
	r := &captureRunner{output: []byte("podman\n")}
	if got, err := DetectRuntime(context.Background(), ForSystem(r, "windows")); err != nil || got != RuntimePodman {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
	script := decodePowerShell(t, r.command)
	if !strings.Contains(script, "podman") || !strings.Contains(script, "WriteLine($docker)") {
		t.Fatal("the probe does not search for Podman")
	}
}

func TestWindowsProbeFindsAndRunsNerdctl(t *testing.T) {
	r := &captureRunner{output: []byte("nerdctl\n")}
	if got, err := DetectRuntime(context.Background(), ForSystem(r, "windows")); err != nil || got != RuntimeContainerd {
		t.Fatalf("runtime=%v err=%v", got, err)
	}
	script := decodePowerShell(t, r.command)
	if !strings.Contains(script, "'docker','podman','nerdctl'") || !strings.Contains(script, "WriteLine($docker)") {
		t.Fatal("the probe does not search for nerdctl")
	}
	bound, runtime, err := ResolveEngine(context.Background(), ForSystem(r, "windows"))
	if err != nil || runtime != RuntimeContainerd {
		t.Fatalf("ResolveEngine = %v %v", runtime, err)
	}
	r.output = nil
	if _, err := bound.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	script = decodePowerShell(t, r.command)
	if !strings.Contains(script, "$mottyEngine='nerdctl'") || !strings.Contains(script, "& $docker ps -a") {
		t.Fatalf("the bound engine does not run nerdctl directly:\n%s", script)
	}
}

func TestWindowsResolvedEngineKeepsSelectedPath(t *testing.T) {
	// Simulate version rejecting the first Docker on PATH and selecting the
	// working copy in another location. Later commands must not search PATH.
	const working = `C:\Program Files\Owner's Docker\docker.exe`
	raw := &captureRunner{output: []byte(working + "\r\n")}
	runner, runtime, err := ResolveEngine(context.Background(), ForSystem(raw, "windows"))
	if err != nil || runtime != RuntimeDocker {
		t.Fatalf("ResolveEngine = %v, %v", runtime, err)
	}
	raw.output = nil
	if _, err := runner.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	script := decodePowerShell(t, raw.command)
	pathData := base64.StdEncoding.EncodeToString([]byte(working))
	if strings.Contains(script, "Get-Command") ||
		!strings.Contains(script, "FromBase64String('"+pathData+"')") ||
		!strings.Contains(script, "Test-Path -LiteralPath $docker -PathType Leaf") ||
		!strings.Contains(script, "[Console]::WriteLine('motty-docker-missing'); exit 127") ||
		!strings.Contains(script, "& $docker ps -a") {
		t.Fatalf("resolved Windows command did not use only the selected executable:\n%s", script)
	}
}

func TestTerminalCommandsUseTheDetectedEngine(t *testing.T) {
	if command, ok := LogsCommand(RuntimePodman, "web-1"); !ok || command != "podman logs -f --tail 200 web-1" {
		t.Fatalf("logs: %q", command)
	}
	if command, ok := PullCommand(RuntimePodman, "nginx:1"); !ok || command != "podman pull nginx:1" {
		t.Fatalf("pull: %q", command)
	}
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	command, err := ShellCommand(context.Background(), &shellProbeRunner{}, RuntimePodman, full)
	if err != nil || command != wantContainerExec(RuntimePodman, full, "bash", "") {
		t.Fatalf("shell: %q %v", command, err)
	}
	if command, ok := LogsCommand(RuntimeContainerd, "web-1"); !ok || command != "nerdctl logs -f --tail 200 web-1" {
		t.Fatalf("nerdctl logs: %q", command)
	}
	if command, ok := PullCommand(RuntimeContainerd, "nginx:1"); !ok || command != "nerdctl pull nginx:1" {
		t.Fatalf("nerdctl pull: %q", command)
	}
	if command, err := ShellCommand(context.Background(), &shellProbeRunner{}, RuntimeContainerd, full); err != nil || command != wantContainerExec(RuntimeContainerd, full, "bash", "") {
		t.Fatalf("nerdctl shell: %q %v", command, err)
	}
}

// PowerShell 5.1 does not escape double quotes inside native command arguments,
// so the container shell probe script must contain no double quotes, single
// quotes, or backslashes inside its single-quoted -c argument.
func TestWindowsContainerShellProbeIsPowerShell51Safe(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	r := &captureRunner{output: []byte("C.UTF-8\n")}
	got, err := ShellCommand(context.Background(), ForSystem(r, "windows"), RuntimeDocker, full)
	if err != nil {
		t.Fatalf("ShellCommand on windows: %v", err)
	}
	want := "docker exec -it -e LANG=C.UTF-8 -e LC_CTYPE=C.UTF-8 -e LC_ALL= " + full + " bash -c 'stty iutf8 2>/dev/null; exec bash'"
	if got != want {
		t.Fatalf("ShellCommand on windows = %q, want %q", got, want)
	}
	script := decodePowerShell(t, r.command)
	prefix := "& $docker exec " + full + " bash -c '"
	_, after, ok := strings.Cut(script, prefix)
	if !ok {
		t.Fatalf("decoded PowerShell missing expected probe invocation:\n%s", script)
	}
	arg, _, ok := strings.Cut(after, "' 2>&1")
	if !ok || arg != containerLocaleProbeScript {
		t.Fatalf("probe arg = %q, want %q", arg, containerLocaleProbeScript)
	}
	if strings.ContainsAny(arg, "\"'\\") {
		t.Fatalf("probe arg contains characters that PowerShell 5.1 mishandles in native calls: %q", arg)
	}
}

// Verify on a real POSIX /bin/sh that the probe detects a UTF-8 locale when
// LC_ALL=C overrides LANG, and that clearing LC_ALL while setting LANG and
// LC_CTYPE restores UTF-8 precedence.
func TestContainerLocaleProbeScriptHandlesLCAllC(t *testing.T) {
	skipWithoutUnixEngines(t)
	out, err := localShellRunner{path: "/usr/bin:/bin"}.RunCommand(
		context.Background(),
		"LC_ALL=C LC_CTYPE=C LANG=C /bin/sh -c '"+containerLocaleProbeScript+"'",
		1024,
	)
	if err != nil {
		t.Fatalf("probe under LC_ALL=C failed: %v (%q)", err, out)
	}
	locale := parseProbedUTF8Locale(out)
	if locale == "" {
		t.Fatalf("probe under LC_ALL=C returned no UTF-8 locale: %q", out)
	}
	// Once -e LANG=<locale> -e LC_CTYPE=<locale> -e LC_ALL= is applied, the
	// probe should treat the environment as UTF-8 and emit nothing.
	after, err := localShellRunner{path: "/usr/bin:/bin"}.RunCommand(
		context.Background(),
		"LC_ALL= LC_CTYPE="+locale+" LANG="+locale+" /bin/sh -c '"+containerLocaleProbeScript+"'",
		1024,
	)
	if err != nil {
		t.Fatalf("probe after UTF-8 override failed: %v (%q)", err, after)
	}
	if got := parseProbedUTF8Locale(after); got != "" {
		t.Fatalf("probe after UTF-8 override unexpectedly returned %q", got)
	}
}

// writeTracedEngine writes a fake engine that records every invocation, so a
// test can count what one read costs the server.
func writeTracedEngine(t *testing.T, dir, name, trace, body string) {
	t.Helper()
	writeFakeEngine(t, dir, name, "#!/bin/sh\necho \""+name+" $*\" >> '"+trace+"'\n"+body)
}

// A CLI that reaches no engine can be slow to fail. The probe asks each
// candidate once, not twice, before moving on to the engine that answers.
func TestEngineProbeAsksEachCandidateOnce(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	writeTracedEngine(t, dir, "docker", trace, "echo 'failed to connect to the docker API at npipe:////./pipe/dockerDesktopLinuxEngine'\nexit 1\n")
	writeTracedEngine(t, dir, "podman", trace, "exit 0\n")
	runner := ForSystem(localShellRunner{path: dir}, "linux")
	bound, runtime, err := ResolveEngine(context.Background(), runner)
	if err != nil || runtime != RuntimePodman || bound == nil {
		t.Fatalf("ResolveEngine = %v %v", runtime, err)
	}
	data, readErr := os.ReadFile(trace)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if got := strings.Count(string(data), "docker version"); got != 1 {
		t.Fatalf("docker version ran %d times for one probe:\n%s", got, data)
	}
	if got := strings.Count(string(data), "podman version"); got != 1 {
		t.Fatalf("podman version ran %d times for one probe:\n%s", got, data)
	}
}

// The resolved engine runs the commands that follow without the discovery
// chain: a container listing and its usage sample must not each ask the
// engines again.
func TestResolvedEngineRunsFollowingCommandsDirectly(t *testing.T) {
	skipWithoutUnixEngines(t)
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	writeTracedEngine(t, dir, "docker", trace, "echo 'failed to connect to the docker API'\nexit 1\n")
	writeTracedEngine(t, dir, "podman", trace, "exit 0\n")
	bound, runtime, err := ResolveEngine(context.Background(), ForSystem(localShellRunner{path: dir}, "linux"))
	if err != nil || runtime != RuntimePodman {
		t.Fatalf("ResolveEngine = %v %v", runtime, err)
	}
	if err := os.WriteFile(trace, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := bound.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := bound.RunCommand(context.Background(), "docker stats --no-stream", 1024); err != nil {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(trace)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(data), "version") {
		t.Fatalf("a resolved engine ran the discovery chain again:\n%s", data)
	}
	if strings.TrimSpace(string(data)) != "podman ps -a\npodman stats --no-stream" {
		t.Fatalf("following commands ran as:\n%s", data)
	}
}

func TestResolvedWindowsEngineSkipsTheVersionProbe(t *testing.T) {
	r := &captureRunner{output: []byte("podman\n")}
	bound, runtime, err := ResolveEngine(context.Background(), ForSystem(r, "windows"))
	if err != nil || runtime != RuntimePodman {
		t.Fatalf("ResolveEngine = %v %v", runtime, err)
	}
	r.output = nil
	if _, err := bound.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	script := decodePowerShell(t, r.command)
	if strings.Contains(script, " version ") || strings.Contains(script, "version 2>&1") {
		t.Fatalf("the bound engine asks version again:\n%s", script)
	}
	if !strings.Contains(script, "$mottyEngine='podman'") || !strings.Contains(script, "& $docker ps -a") {
		t.Fatalf("the bound engine does not run podman directly:\n%s", script)
	}
}

func unwrapPOSIXShell(t *testing.T, command string) string {
	t.Helper()
	const prefix = "exec /bin/sh -c '"
	if !strings.HasPrefix(command, prefix) || !strings.HasSuffix(command, "'") {
		t.Fatalf("command is not wrapped in POSIX /bin/sh -c: %q", command)
	}
	body := command[len(prefix) : len(command)-1]
	return strings.NewReplacer(`'\\'`, `\`, `'\''`, "'").Replace(body)
}

// parseFishCommandArg simulates fish's tokenization of `exec /bin/sh -c <arg>`.
// Unlike POSIX sh, fish treats `\'` and `\\` as escape sequences inside single
// quotes, so any `\'` inside single quotes would break fish parsing.
func parseFishCommandArg(t *testing.T, command string) string {
	t.Helper()
	const prefix = "exec /bin/sh -c "
	if !strings.HasPrefix(command, prefix) {
		t.Fatalf("command does not start with %q: %q", prefix, command)
	}
	s := command[len(prefix):]
	var out strings.Builder
	inSingle := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\\' && i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '\\') {
				out.WriteByte(s[i+1])
				i++
				continue
			}
			if c == '\'' {
				inSingle = false
				continue
			}
			out.WriteByte(c)
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '\\':
			if i+1 >= len(s) {
				t.Fatalf("dangling backslash outside quotes in fish command: %q", command)
			}
			out.WriteByte(s[i+1])
			i++
		case ' ', '\t', '\n':
			t.Fatalf("unexpected unquoted whitespace at byte %d in fish command: %q", i, command)
		default:
			out.WriteByte(c)
		}
	}
	if inSingle {
		t.Fatalf("unterminated single quote under fish lexing rules: %q", command)
	}
	return out.String()
}

func TestUnixCommandsAreWrappedForNonPOSIXLoginShells(t *testing.T) {
	ctx := context.Background()
	proc := Process{PID: 42, StartIdentity: "linux:" + guardBoot + ":100"}

	t.Run("container probe and commands", func(t *testing.T) {
		r := &captureRunner{output: []byte("docker\n")}
		if _, err := DetectRuntime(ctx, ForSystem(r, "linux")); err != nil {
			t.Fatal(err)
		}
		probeScript := unwrapPOSIXShell(t, r.command)
		if !strings.HasPrefix(probeScript, probeMarker+"\n") || !strings.Contains(probeScript, "motty_engine_answers()") {
			t.Fatalf("probe script = %q", probeScript)
		}
		if fishArg := parseFishCommandArg(t, r.command); fishArg != probeScript {
			t.Fatalf("fish decoded probe differently:\ngot:  %q\nwant: %q", fishArg, probeScript)
		}

		// Resolved engine commands must also run under /bin/sh -c so 2>&1 and
		// single-quoted templates survive non-POSIX login shells.
		bound, _, err := ResolveEngine(ctx, ForSystem(r, "linux"))
		if err != nil {
			t.Fatal(err)
		}
		r.output = []byte("0f1e2d3c4b5a|web|nginx:1|running|Up 1h|80/tcp|{}\n")
		if _, err := Containers(ctx, bound); err != nil {
			t.Fatal(err)
		}
		psScript := unwrapPOSIXShell(t, r.command)
		if !strings.HasPrefix(psScript, "docker ps -a --format '") {
			t.Fatalf("resolved container command = %q", psScript)
		}
		if fishArg := parseFishCommandArg(t, r.command); fishArg != psScript {
			t.Fatalf("fish decoded resolved command differently:\ngot:  %q\nwant: %q", fishArg, psScript)
		}
	})

	t.Run("all unix process and compose commands", func(t *testing.T) {
		cases := []struct {
			name   string
			system string
			want   string
			run    func(Runner)
		}{
			{"processes", "linux", psTextLocale + "ps -e ", func(r Runner) { _, _ = Processes(ctx, r, SortCPU) }},
			{"snapshot-linux", "linux", psTextLocale + "ps -e ", func(r Runner) { _, _ = ReadProcessSnapshot(ctx, r, SortCPU) }},
			{"snapshot-darwin", "darwin", psTextLocale + "/bin/ps -A ", func(r Runner) { _, _ = ReadProcessSnapshot(ctx, r, SortCPU) }},
			{"signal", "linux", "kill -TERM 42 2>&1", func(r Runner) { _ = SendSignal(ctx, r, 42, Terminate) }},
			{"renice", "linux", "renice 5 -p 42 2>&1", func(r Runner) { _ = Renice(ctx, r, 42, 5) }},
			{"process-guard", "linux", "# motty-process-guard\n", func(r Runner) { _ = SendSignalToProcess(ctx, r, proc, Terminate) }},
			{"process-env", "linux", "# motty-process-environment\n", func(r Runner) { _, _ = ReadProcessEnvironment(ctx, r, proc) }},
			{"process-cmd", "linux", "# motty-process-command\n", func(r Runner) { _, _ = ReadProcessCommand(ctx, r, proc) }},
			{"ports-linux", "linux", "# motty-process-ports\n", func(r Runner) { _ = ReadProcessPorts(ctx, r) }},
			{"ports-darwin", "darwin", "# motty-process-ports\n", func(r Runner) { _ = ReadProcessPorts(ctx, r) }},
			{"compose-file-with-quote", "linux", "LC_ALL=C head -c ", func(r Runner) { _, _, _ = ReadComposeFile(ctx, r, "/srv/it's/compose.yml") }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := &captureRunner{}
				tc.run(ForSystem(r, tc.system))
				script := unwrapPOSIXShell(t, r.command)
				if !strings.HasPrefix(script, tc.want) {
					t.Fatalf("unwrapped script = %q, want prefix %q", script, tc.want)
				}
				if fishArg := parseFishCommandArg(t, r.command); fishArg != script {
					t.Fatalf("fish decoded command differently:\ngot:  %q\nwant: %q", fishArg, script)
				}
			})
		}

		// Verify AnnotateProcessContainers wraps both the container query and
		// the /proc/[0-9]*/cgroup glob probe under /bin/sh -c.
		fullID := strings.Repeat("a", 64)
		var captured []string
		rec := &stubRunner{handler: func(cmd string) ([]byte, error) {
			captured = append(captured, cmd)
			unwrapped := unwrapPOSIXShell(t, cmd)
			if fishArg := parseFishCommandArg(t, cmd); fishArg != unwrapped {
				t.Fatalf("fish decoded annotate command differently:\ngot:  %q\nwant: %q", fishArg, unwrapped)
			}
			switch {
			case strings.HasPrefix(unwrapped, probeMarker+"\n"):
				return []byte("docker\n"), nil
			case strings.HasPrefix(unwrapped, "docker ps --no-trunc"):
				return []byte(fullID + "|web\n"), nil
			case strings.Contains(unwrapped, "/proc/[0-9]*/cgroup"):
				return []byte("/proc/42/cgroup:0::/system.slice/docker-" + fullID + ".scope\n"), nil
			}
			return nil, nil
		}}
		annotated, hasEngine := AnnotateProcessContainers(ctx, ForSystem(rec, "linux"), []Process{proc})
		if !hasEngine || len(captured) != 3 || annotated[0].ContainerName != "web" {
			t.Fatalf("annotated=%+v hasEngine=%v captured=%d", annotated, hasEngine, len(captured))
		}
	})

	t.Run("windows commands stay PowerShell without sh wrapper", func(t *testing.T) {
		cases := []struct {
			name string
			run  func(Runner)
		}{
			{"containers", func(r Runner) { _, _ = Containers(ctx, r) }},
			{"probe", func(r Runner) { _, _ = DetectRuntime(ctx, r) }},
			{"processes", func(r Runner) { _, _ = ReadProcessSnapshot(ctx, r, SortCPU) }},
			{"ports", func(r Runner) { _ = ReadProcessPorts(ctx, r) }},
			{"compose-file", func(r Runner) { _, _, _ = ReadComposeFile(ctx, r, `C:\srv\compose.yml`) }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := &captureRunner{output: []byte("docker\n")}
				tc.run(ForSystem(r, "windows"))
				if strings.Contains(r.command, "/bin/sh") {
					t.Fatalf("Windows command was wrapped in /bin/sh: %q", r.command)
				}
				if !strings.HasPrefix(r.command, "powershell.exe ") {
					t.Fatalf("Windows command is not PowerShell: %q", r.command)
				}
			})
		}
		// Resolved Windows engineRunner must also keep PowerShell untouched.
		r := &captureRunner{output: []byte("docker\n")}
		bound, _, err := ResolveEngine(ctx, ForSystem(r, "windows"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = Containers(ctx, bound)
		if strings.Contains(r.command, "/bin/sh") || !strings.HasPrefix(r.command, "powershell.exe ") {
			t.Fatalf("resolved Windows command = %q", r.command)
		}
		if runnerSystem(bound) != "windows" {
			t.Fatalf("runnerSystem(bound) = %q, want windows", runnerSystem(bound))
		}
	})
}

func TestPosixShellCommandPreservesBackslashesInFish(t *testing.T) {
	ctx := context.Background()
	t.Run("crio exec commands", func(t *testing.T) {
		cases := []struct {
			name string
			args string
			want string
		}{
			{
				name: "double backslash",
				args: "docker exec " + crioRunningID + ` sh -c 'printf "a\\b"' 2>&1`,
				want: "crictl exec --sync " + crioRunningID + ` sh -c 'printf "a\\b"' 2>&1`,
			},
			{
				name: "backslash before quote",
				args: "docker exec " + crioRunningID + ` grep 'a\' /tmp/f 2>&1`,
				want: "crictl exec --sync " + crioRunningID + ` grep 'a\' /tmp/f 2>&1`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &scriptedRunner{results: []scriptedResult{{output: ""}}}
				if _, err := crioEngine(rec).RunCommand(ctx, tc.args, 1024); err != nil {
					t.Fatal(err)
				}
				cmd := rec.commands[0]
				if got := unwrapPOSIXShell(t, cmd); got != tc.want {
					t.Fatalf("POSIX decoded command differently:\n cmd: %s\n got: %s\nwant: %s", cmd, got, tc.want)
				}
				if got := parseFishCommandArg(t, cmd); got != tc.want {
					t.Fatalf("fish decoded command differently:\n cmd: %s\n got: %s\nwant: %s", cmd, got, tc.want)
				}
			})
		}
	})

	t.Run("backslash and quote edge cases", func(t *testing.T) {
		scripts := []string{
			"",
			`\`,
			`\\`,
			`\a`,
			`a\`,
			`\'`,
			`'\`,
			`'\'`,
			`a'\\'b`,
			`a'\''b`,
		}
		for _, script := range scripts {
			cmd := posixShellCommand(script)
			if got := unwrapPOSIXShell(t, cmd); got != script {
				t.Fatalf("unwrapPOSIXShell(%q) = %q, want %q", cmd, got, script)
			}
			if got := parseFishCommandArg(t, cmd); got != script {
				t.Fatalf("parseFishCommandArg(%q) = %q, want %q", cmd, got, script)
			}
		}
	})
}

func TestPOSIXWrappedCommandsRunThroughInstalledShells(t *testing.T) {
	skipWithoutUnixEngines(t)
	ctx := context.Background()
	dir := fakeEngineDir(t, "podman")

	// Compose file containing a single quote in its directory name verifies
	// nested single-quote escaping end-to-end.
	composeDir := filepath.Join(dir, "it's")
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	composeFile := filepath.Join(composeDir, "compose.yml")
	if err := os.WriteFile(composeFile, []byte("services:\n  web:\n    image: nginx\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	type shellSpec struct {
		name string
		path string
		args []string
	}
	shells := []shellSpec{{name: "sh-no-sh-on-path", path: "/bin/sh"}}
	if fish, err := exec.LookPath("fish"); err == nil {
		shells = append(shells, shellSpec{name: "fish", path: fish})
	}
	if zsh, err := exec.LookPath("zsh"); err == nil {
		shells = append(shells, shellSpec{name: "zsh-nomatch", path: zsh, args: []string{"-f", "-o", "nomatch"}})
	}
	for _, sh := range shells {
		t.Run(sh.name, func(t *testing.T) {
			runThrough := func(pathEnv string) Runner {
				return &stubRunner{handler: func(command string) ([]byte, error) {
					args := append(append([]string(nil), sh.args...), "-c", command)
					cmd := exec.CommandContext(ctx, sh.path, args...)
					cmd.Env = []string{"PATH=" + pathEnv, "HOME=" + dir}
					return cmd.Output()
				}}
			}
			// Engine probe and command run with only the fixture dir on PATH
			// (no `sh` on PATH), proving /bin/sh is invoked by absolute path.
			runner := ForSystem(runThrough(dir), "linux")
			got, err := DetectRuntime(ctx, runner)
			if err != nil || got != RuntimePodman {
				t.Fatalf("DetectRuntime via %s = %v, %v", sh.name, got, err)
			}
			bound, runtime, err := ResolveEngine(ctx, runner)
			if err != nil || runtime != RuntimePodman {
				t.Fatalf("ResolveEngine via %s = %v, %v", sh.name, runtime, err)
			}
			out, err := bound.RunCommand(ctx, "docker ps -a", 1024)
			if err != nil || strings.TrimSpace(string(out)) != "podman ps -a" {
				t.Fatalf("bound command via %s = %q, %v", sh.name, out, err)
			}
			// ReadComposeFile uses `head` from the system PATH.
			content, truncated, err := ReadComposeFile(ctx, ForSystem(runThrough(os.Getenv("PATH")), "linux"), composeFile)
			if err != nil || truncated || !strings.Contains(content, "image: nginx") {
				t.Fatalf("ReadComposeFile via %s = %q, truncated=%v, err=%v", sh.name, content, truncated, err)
			}
		})
	}
}

func TestWindowsVolumeInspectEscapesDoubleQuotes(t *testing.T) {
	ctx := context.Background()
	wantWinFormat := `'motty-vol:{{.Name}}|{{range .Mounts}}{{if eq .Type \"volume\"}}{{.Name}},{{end}}{{end}}'`
	wantUnixFormat := `'motty-vol:{{.Name}}|{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}},{{end}}{{end}}'`

	for _, resolved := range []bool{false, true} {
		name := "systemRunner"
		if resolved {
			name = "engineRunner"
		}
		t.Run(name, func(t *testing.T) {
			results := []scriptedResult{
				{output: "pgdata|local|local\n"},
				{output: "c11111111111\n"},
				{output: "motty-vol:/db|pgdata,\n"},
			}
			if resolved {
				results = append([]scriptedResult{{output: "docker\n"}}, results...)
			}
			raw := &scriptedRunner{results: results}
			runner := ForSystem(raw, "windows")
			if resolved {
				var err error
				runner, _, err = ResolveEngine(ctx, runner)
				if err != nil {
					t.Fatalf("ResolveEngine: %v", err)
				}
			}
			volumes, err := Resources(ctx, runner, Volumes)
			if err != nil || len(volumes) != 1 || !volumes[0].InUse || volumes[0].Cells[3] != "db" || volumes[0].VolumeUsageError != nil {
				t.Fatalf("volumes = %+v, err = %v", volumes, err)
			}
			inspectCmd := raw.commands[len(raw.commands)-1]
			script := decodePowerShell(t, inspectCmd)
			if !strings.Contains(script, "& $docker inspect --format "+wantWinFormat+" c11111111111 2>&1") {
				t.Fatalf("Windows PowerShell volume inspect command did not escape double quotes:\n%s", script)
			}
			if strings.Contains(script, wantUnixFormat) {
				t.Fatalf("Windows PowerShell volume inspect command kept unescaped double quotes:\n%s", script)
			}
		})
	}

	t.Run("unix keeps unescaped double quotes", func(t *testing.T) {
		raw := &scriptedRunner{results: []scriptedResult{
			{output: "pgdata|local|local\n"},
			{output: "c11111111111\n"},
			{output: "motty-vol:/db|pgdata,\n"},
		}}
		volumes, err := Resources(ctx, ForSystem(raw, "linux"), Volumes)
		if err != nil || len(volumes) != 1 || !volumes[0].InUse || volumes[0].Cells[3] != "db" {
			t.Fatalf("volumes = %+v, err = %v", volumes, err)
		}
		script := unwrapPOSIXShell(t, raw.commands[len(raw.commands)-1])
		if !strings.Contains(script, "inspect --format "+wantUnixFormat+" c11111111111 2>&1") {
			t.Fatalf("Unix volume inspect command = %s", script)
		}
	})
}

func TestKubernetesContainerRuntimeAnswers(t *testing.T) {
	cases := []struct {
		answer  string
		program string
		runtime Runtime
	}{
		{"motty-cri-engine /usr/bin/crictl containerd\n", "/usr/bin/crictl", RuntimeContainerdCRI},
		{"motty-cri-engine crictl cri-o\n", "crictl", RuntimeCRIO},
		{"motty-cri-engine /usr/local/bin/crictl cri\n", "/usr/local/bin/crictl", RuntimeCRIO},
		{"motty-k8s-engine /usr/local/bin/nerdctl\n", "/usr/local/bin/nerdctl", RuntimeContainerdK8s},
		{"motty-k8s-engine nerdctl\n", "nerdctl", RuntimeContainerdK8s},
		{"nerdctl\n", "nerdctl", RuntimeContainerd},
		{"crictl\n", "crictl", RuntimeCRIO},
	}
	for _, tc := range cases {
		program, runtime, ok := resolveEngineProgram("linux", tc.answer)
		if !ok || program != tc.program || runtime != tc.runtime {
			t.Fatalf("resolveEngineProgram(%q) = %q, %v, %v; want %q, %v", tc.answer, program, runtime, ok, tc.program, tc.runtime)
		}
	}
	for _, answer := range []string{"motty-k8s-engine /tmp/not-an-engine\n", "motty-k8s-engine /usr/bin/docker\n", "motty-cri-engine /tmp/crictl containerd\n"} {
		if program, runtime, ok := resolveEngineProgram("linux", answer); ok {
			t.Fatalf("resolveEngineProgram accepted %q as %q, %v", answer, program, runtime)
		}
	}
}

func TestNerdctlKubernetesNodeTargetsK8sNamespace(t *testing.T) {
	if RuntimeContainerdK8s.Command() != "nerdctl --namespace k8s.io" || RuntimeContainerdK8s.DisplayName() != "containerd" {
		t.Fatalf("Kubernetes nerdctl command/name = %q/%q", RuntimeContainerdK8s.Command(), RuntimeContainerdK8s.DisplayName())
	}
	rec := &scriptedRunner{results: []scriptedResult{{output: ""}}}
	engine := &engineRunner{Runner: rec, system: "linux", runtime: RuntimeContainerdK8s, program: "/usr/local/bin/nerdctl"}
	if _, err := engine.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	if got := unwrapPOSIXShell(t, rec.commands[0]); got != "/usr/local/bin/nerdctl --namespace k8s.io ps -a" {
		t.Fatalf("Kubernetes nerdctl command = %q", got)
	}
	if command, ok := LogsCommand(RuntimeContainerdK8s, "123456789abc"); !ok || command != "nerdctl --namespace k8s.io logs -f --tail 200 123456789abc" {
		t.Fatalf("Kubernetes nerdctl logs command = %q %v", command, ok)
	}
	if command, ok := PullCommand(RuntimeContainerdK8s, "nginx:1"); !ok || command != "nerdctl --namespace k8s.io pull nginx:1" {
		t.Fatalf("Kubernetes nerdctl pull command = %q %v", command, ok)
	}
}

// The shell probe tells a Kubernetes node before choosing nerdctl, and tries
// crictl there before the default-namespace nerdctl. Both scripts must remain
// readable by a non-POSIX login shell through the POSIX wrapper.
func TestKubernetesProbeAndCommandScripts(t *testing.T) {
	probe := unixContainerCommand("linux", "", true, "")
	for _, want := range []string{
		"motty_k8s_node()", "/var/lib/kubelet", "/etc/kubernetes/kubelet.conf",
		"motty_cri_runtime()", "motty-cri-engine", "motty-k8s-engine",
	} {
		if !strings.Contains(probe, want) {
			t.Fatalf("probe script lacks %q:\n%s", want, probe)
		}
	}
	early := strings.Index(probe, "motty_k8s_node && command -v crictl")
	nerdctl := strings.Index(probe, "command -v nerdctl")
	late := strings.Index(probe, "! motty_k8s_node && command -v crictl")
	if early < 0 || nerdctl < 0 || late < 0 || !(early < nerdctl && nerdctl < late) {
		t.Fatalf("crictl/nerdctl probe order is wrong: early=%d nerdctl=%d late=%d", early, nerdctl, late)
	}
	if fishArg := parseFishCommandArg(t, posixShellCommand(probe)); fishArg != probe {
		t.Fatalf("fish decoded probe differently:\ngot:  %q\nwant: %q", fishArg, probe)
	}

	command := unixContainerCommand("linux", "ps -a", false, "")
	if !strings.Contains(command, "' --namespace k8s.io ps -a; else '") || !strings.Contains(command, "motty-cri-engine") {
		t.Fatalf("command script lacks the Kubernetes namespace or CRI marker:\n%s", command)
	}
	if fishArg := parseFishCommandArg(t, posixShellCommand(command)); fishArg != command {
		t.Fatalf("fish decoded command differently:\ngot:  %q\nwant: %q", fishArg, command)
	}
}

func TestHostContainerTool(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	if _, err := os.Stat("/usr/local/bin/podman"); err == nil {
		t.Skip("installed Podman would answer the missing-tool probe")
	}
	ctx := context.Background()
	dir := fakeEngineDir(t, "docker", "podman", "nerdctl", "crictl")
	for _, tool := range []string{"docker", "podman", "nerdctl", "crictl"} {
		runner := ForContainerTool(localShellRunner{path: dir}, "linux", tool)
		resolved, rt, err := ResolveEngine(ctx, ForContext(runner, "desktop"))
		if err != nil || rt.CLI() != tool {
			t.Fatalf("%s: %v %v", tool, rt, err)
		}
		program, _, dc, ok := ResolvedEngine(resolved)
		if !ok || program != tool || (dc != "") != (tool == "docker") {
			t.Fatalf("%s: %q %q", tool, program, dc)
		}
	}
	runner := ForContainerTool(localShellRunner{path: dir}, "linux", "podman")
	for _, reason := range []string{"connection refused", "permission denied", "command not found"} {
		if reason == "command not found" {
			if err := os.Remove(filepath.Join(dir, "podman")); err != nil {
				t.Fatal(err)
			}
		} else {
			writeFakeEngine(t, dir, "podman", "#!/bin/sh\necho '"+reason+"' >&2\nexit 1\n")
		}
		_, _, err := ResolveEngine(ctx, runner)
		if err == nil || !strings.Contains(err.Error(), "podman: "+reason) {
			t.Fatalf("%s: %v", reason, err)
		}
	}
}

func TestInvalidContainerToolDoesNotRun(t *testing.T) {
	r := &captureRunner{}
	_, _, err := ResolveEngine(context.Background(), ForContainerTool(r, "windows", "invalid"))
	if !errors.Is(err, ErrEngineUnsupported) || r.command != "" {
		t.Fatalf("%v %q", err, r.command)
	}
}

func TestPinnedToolFailureIsSingleLine(t *testing.T) {
	r := &captureRunner{output: []byte("connection refused\r\nmore details\n"), err: errors.New("exit 1")}
	_, _, err := ResolveEngine(context.Background(), ForContainerTool(r, "linux", "podman"))
	if err == nil || err.Error() != "podman: connection refused" {
		t.Fatalf("failure = %v", err)
	}
}

// Map the node's install directory into a fixture without adding it to PATH.
type kubeBinRunner struct {
	localShellRunner
	dir, program string
}

func (r kubeBinRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	for _, engine := range containerEngines("ubuntu") {
		for _, program := range engine.paths {
			target := r.path + "/missing"
			if program == r.program {
				target = r.dir + "/crictl"
			}
			command = strings.ReplaceAll(command, program, target)
		}
	}
	out, err := r.localShellRunner.RunCommand(ctx, command, limit)
	return []byte(strings.ReplaceAll(string(out), r.dir+"/crictl", r.program)), err
}

func TestCrictlOutsideSSHPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	ctx := context.Background()
	raw := kubeBinRunner{localShellRunner: localShellRunner{path: t.TempDir()}, dir: t.TempDir()}
	writeFakeEngine(t, raw.dir, "crictl", `#!/bin/sh
case "$*" in
version) echo 'RuntimeName: containerd' ;;
"ps -a -q") echo abc123 ;;
*) exit 1 ;;
esac
`)
	for _, program := range []string{"/opt/kube/bin/crictl", "/opt/bin/crictl", "/var/lib/rancher/k3s/data/current/bin/crictl"} {
		t.Run(program, func(t *testing.T) {
			raw.program = program
			for _, tool := range []string{"", "crictl"} {
				runner, rt, err := ResolveEngine(ctx, ForContainerTool(raw, "ubuntu", tool))
				if err != nil || rt != RuntimeContainerdCRI {
					t.Fatalf("tool %q: runtime=%v err=%v", tool, rt, err)
				}
				out, err := runner.RunCommand(ctx, "docker ps -a -q", 1024)
				if err != nil || strings.TrimSpace(string(out)) != "abc123" {
					t.Fatalf("tool %q: output=%q err=%v", tool, out, err)
				}
			}
		})
	}
}

type inputCaptureRunner struct {
	commands []string
	inputs   []string
	output   []byte
	err      error
}

func (r *inputCaptureRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	r.commands = append(r.commands, command)
	r.inputs = append(r.inputs, "")
	return r.output, r.err
}

func (r *inputCaptureRunner) RunCommandInput(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
	r.commands = append(r.commands, command)
	r.inputs = append(r.inputs, string(input))
	return r.output, r.err
}

func TestSystemRunnerSendsUnixScriptsOverStdin(t *testing.T) {
	raw := &inputCaptureRunner{output: []byte("docker\n")}
	runner := ForContainerTool(raw, "linux", "")
	resolved, rt, err := ResolveEngine(context.Background(), runner)
	if err != nil || rt != RuntimeDocker {
		t.Fatalf("ResolveEngine: rt=%v err=%v", rt, err)
	}
	if _, err := Contexts(context.Background(), runner); err != nil {
		t.Fatalf("Contexts: %v", err)
	}
	if _, err := resolved.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatalf("resolved RunCommand: %v", err)
	}
	if len(raw.commands) != 3 {
		t.Fatalf("got %d commands, want 3", len(raw.commands))
	}
	for i, cmd := range raw.commands {
		if cmd != unixInputCommand {
			t.Fatalf("command[%d] = %q, want %q", i, cmd, unixInputCommand)
		}
		if !strings.HasSuffix(raw.inputs[i], "\n") {
			t.Fatalf("input[%d] missing trailing newline", i)
		}
	}
	if !strings.HasPrefix(raw.inputs[0], probeMarker+"\n") || len(raw.inputs[0]) <= 9000 {
		t.Fatalf("probe input unexpected: len=%d", len(raw.inputs[0]))
	}
	if !strings.Contains(raw.inputs[1], "context ls") {
		t.Fatalf("context input missing context ls: %q", raw.inputs[1])
	}
	if !strings.Contains(raw.inputs[2], "docker ps -a") {
		t.Fatalf("resolved input missing command: %q", raw.inputs[2])
	}
}

func TestSystemRunnerFallsBackToPosixShellCommandWithoutInput(t *testing.T) {
	raw := &captureRunner{output: []byte("docker\n")}
	runner := ForContainerTool(raw, "linux", "")
	if _, _, err := ResolveEngine(context.Background(), runner); err != nil {
		t.Fatalf("ResolveEngine: %v", err)
	}
	if !strings.HasPrefix(raw.command, "exec /bin/sh -c '") {
		t.Fatalf("expected posixShellCommand fallback, got %q", raw.command)
	}
}
