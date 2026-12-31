package remotetools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type shellRunner struct{ commands []string }

func (runner *shellRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	runner.commands = append(runner.commands, command)
	output, err := exec.CommandContext(ctx, "/bin/sh", "-c", command).Output()
	return output, err
}

type fixedRunner struct {
	output string
	err    error
	asked  string
}

func (runner *fixedRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	runner.asked = command
	return []byte(runner.output), runner.err
}

type scriptedResult struct {
	output string
	err    error
}

type scriptedRunner struct {
	commands []string
	results  []scriptedResult
}

func (runner *scriptedRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	runner.commands = append(runner.commands, command)
	if len(runner.commands) > len(runner.results) {
		return nil, fmt.Errorf("unexpected command %q", command)
	}
	result := runner.results[len(runner.commands)-1]
	return []byte(result.output), result.err
}

func TestParsingTheProcessListSortsAndSkipsItsOwnPipeline(t *testing.T) {
	output := "" +
		"    1 root      0.1  0.2    10-02:03:04 /sbin/init splash\n" +
		" 2211 www-data  42.5 1.3       01:02:03 nginx: worker process   (with   spaces)\n" +
		" 3000 alice      7.0 30.9          05:01 /usr/bin/python3 /srv/app.py --flag\n" +
		" 9001 alice      0.0  0.0          00:00 sh -c " + processCommand(SortCPU) + "\n" +
		" 9003 alice      0.0  0.0          00:00 sort -k3,3nr\n" +
		" 9004 alice      0.0  0.0          00:00 head -n 68\n"
	byCPU, err := ParseProcesses([]byte(output), SortCPU)
	if err != nil || len(byCPU) != 3 {
		t.Fatalf("%d processes, %v", len(byCPU), err)
	}
	if byCPU[0].PID != 2211 || byCPU[0].CPU != 42.5 || byCPU[0].User != "www-data" || byCPU[0].Elapsed != "01:02:03" ||
		byCPU[0].Command != "nginx: worker process   (with   spaces)" {
		t.Fatalf("first by CPU: %+v", byCPU[0])
	}
	byMemory, _ := ParseProcesses([]byte(output), SortMemory)
	if byMemory[0].PID != 3000 {
		t.Fatalf("first by memory: %+v", byMemory[0])
	}
}

func TestAListingThatIsAnErrorMessageIsReportedAsUnsupported(t *testing.T) {
	_, err := ParseProcesses([]byte("ps: invalid option -- 'e'\nBusyBox v1.35\n"), SortCPU)
	var failure *Failure
	if !errors.Is(err, ErrUnsupported) || !errors.As(err, &failure) || !strings.Contains(failure.Message, "invalid option") {
		t.Fatalf("got %v", err)
	}
	if _, err := ParseProcesses(nil, SortCPU); !errors.Is(err, ErrMalformed) {
		t.Fatalf("empty output: %v", err)
	}
}

func TestTheProcessListRunsOnThisComputer(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	runner := &shellRunner{}
	list, err := Processes(context.Background(), runner, SortMemory)
	if err != nil || len(list) == 0 {
		t.Fatalf("%d processes, %v", len(list), err)
	}
	if len(list) > maxProcesses {
		t.Fatalf("%d processes returned", len(list))
	}
	for _, process := range list {
		if ownPipeline(process.Command) {
			t.Fatalf("the listing's own process is in it: %+v", process)
		}
	}
}

func TestProcessListingReadsAllColumnsOnProcps3310(t *testing.T) {
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("no POSIX shell")
	}
	bin := t.TempDir()
	fixture := `#!/bin/sh
case "$*" in
  '-eo pid=,user=,pcpu=,pmem=,etime=,args=')
    printf ',user=,pcpu=,pmem=,etime=,args=\n1\n2\n3\n'
    ;;
  '-e -o pid= -o user= -o pcpu= -o pmem= -o etime= -o args=')
    printf '1 root 0.1 0.2 981-05:50:28 /usr/lib/systemd/systemd\n'
    printf '2211 www-data 42.5 1.3 01:02:03 nginx: worker process\n'
    printf '3000 alice 7.0 30.9 05:01 /usr/bin/python3 /srv/app.py --flag\n'
    ;;
  *)
    printf 'unexpected ps arguments: %s\n' "$*" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(fixture), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, test := range []struct {
		name string
		key  SortKey
		want Process
	}{
		{"cpu", SortCPU, Process{PID: 2211, User: "www-data", CPU: 42.5, Memory: 1.3, Elapsed: "01:02:03", Command: "nginx: worker process"}},
		{"memory", SortMemory, Process{PID: 3000, User: "alice", CPU: 7.0, Memory: 30.9, Elapsed: "05:01", Command: "/usr/bin/python3 /srv/app.py --flag"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			list, err := Processes(context.Background(), &shellRunner{}, test.key)
			if err != nil || len(list) != 3 {
				t.Fatalf("procps 3.3.10 listing: rows=%+v err=%v", list, err)
			}
			if list[0] != test.want {
				t.Fatalf("first process=%+v, want %+v", list[0], test.want)
			}
		})
	}
}

func TestProcessListingSkipsItsSeparateOutputOptionPipeline(t *testing.T) {
	output := "2211 www-data 42.5 1.3 01:02:03 nginx: worker process\n" +
		"9001 alice 99.0 0.0 00:00 sh -c " + processCommand(SortCPU) + "\n"
	list, err := ParseProcesses([]byte(output), SortCPU)
	if err != nil || len(list) != 1 || list[0].PID != 2211 {
		t.Fatalf("listing retained its own pipeline: rows=%+v err=%v", list, err)
	}
}

func TestLegacyProcessFallbackKeepsCPUAndMemoryWithoutInventingElapsedTime(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "ps: invalid option -- e\n"},
		{output: "USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND\n" +
			"root 2 1.5 2.3 1832 256 ? S 08:00 0:01 /sbin/init\n" +
			"www 9 22.7 5.4 9182 128 ? S 08:15 0:02 nginx: worker\n"},
	}}
	got, err := Processes(context.Background(), runner, SortCPU)
	if err != nil || len(got) != 2 || len(runner.commands) != 2 || got[0].PID != 9 ||
		got[0].User != "www" || got[0].CPU != 22.7 || got[0].Memory != 5.4 || got[0].Command != "nginx: worker" || got[0].Elapsed != "" {
		t.Fatalf("processes=%+v commands=%q err=%v", got, runner.commands, err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "ps: invalid option -- e\n"}, {output: "ps: invalid option -- a\n"}}}
	if got, err := Processes(context.Background(), runner, SortCPU); len(got) != 0 || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported ps returned rows=%+v err=%v", got, err)
	}
	runner = &scriptedRunner{results: []scriptedResult{
		{output: "ps: invalid option -- e\n"},
		{output: "root 2 1.5 2.3 1832 256 ? S 08:00 0:01 /sbin/init\nps: aborted\n", err: errors.New("exit status 1")},
	}}
	if got, err := Processes(context.Background(), runner, SortCPU); len(got) != 0 || err == nil {
		t.Fatalf("partial failed ps output became successful rows=%+v err=%v", got, err)
	}
}

func TestLegacyProcessDoesNotRetryPermissionErrors(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: "permission denied\n", err: errors.New("exit status 1")}}}
	if _, err := Processes(context.Background(), runner, SortCPU); err == nil || len(runner.commands) != 1 {
		t.Fatalf("permission error=%v commands=%q", err, runner.commands)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: " 2211 www 42.5 1.3 01:02:03 nginx: worker\n", err: errors.New("exit status 1")}}}
	if got, err := Processes(context.Background(), runner, SortCPU); len(got) != 0 || err == nil {
		t.Fatalf("failed modern ps returned partial success=%+v err=%v", got, err)
	}
}

func TestSignalsRefuseWhatCouldReachMoreThanOneProcess(t *testing.T) {
	runner := &fixedRunner{}
	for _, pid := range []int{-1, 0, 1} {
		if err := SendSignal(context.Background(), runner, pid, Kill); err == nil {
			t.Fatalf("pid %d was accepted", pid)
		}
	}
	if runner.asked != "" {
		t.Fatalf("a command was sent: %q", runner.asked)
	}
	if err := SendSignal(context.Background(), runner, 4242, Terminate); err != nil || runner.asked != "kill -TERM 4242 2>&1" {
		t.Fatalf("%q, %v", runner.asked, err)
	}
	runner.err, runner.output = errors.New("exit status 1"), "sh: line 1: kill: (4242) - Operation not permitted\nmore\n"
	err := SendSignal(context.Background(), runner, 4242, Kill)
	var failure *Failure
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "Operation not permitted") || strings.Contains(failure.Message, "more") {
		t.Fatalf("got %v", err)
	}
}

func TestParsingTheContainerListPutsRunningOnesFirst(t *testing.T) {
	output := "" +
		"a1b2c3d4e5f6|old-job|alpine:3.19|exited|Exited (0) 3 days ago\n" +
		"0f1e2d3c4b5a|web|nginx:latest|running|Up 2 hours (healthy)\n"
	list, err := ParseContainers([]byte(output))
	if err != nil || len(list) != 2 || list[0].Name != "web" || list[0].Status != "Up 2 hours (healthy)" || !list[0].Running() || list[1].Running() {
		t.Fatalf("%+v, %v", list, err)
	}
	if _, err := ParseContainers([]byte("Cannot connect to the Docker daemon\n")); !errors.Is(err, ErrMalformed) {
		t.Fatalf("a message was read as a container: %v", err)
	}
}

func TestContainersExplainAMissingOrRefusedDocker(t *testing.T) {
	missing := &fixedRunner{output: "sh: 1: docker: not found\n", err: errors.New("exit status 127")}
	if _, err := Containers(context.Background(), missing); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing docker: %v", err)
	}
	refused := &fixedRunner{output: "permission denied while trying to connect to the Docker daemon socket\nsecond line\n", err: errors.New("exit status 1")}
	_, err := Containers(context.Background(), refused)
	var failure *Failure
	if !errors.As(err, &failure) || !strings.HasPrefix(failure.Message, "permission denied") || strings.Contains(failure.Message, "second") {
		t.Fatalf("refused: %v", err)
	}
}

type versionedDockerRunner struct {
	commands  []string
	modern    string
	modernErr error
	legacy    string
	legacyErr error
}

func (runner *versionedDockerRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	runner.commands = append(runner.commands, command)
	if strings.Contains(command, "{{.State}}") {
		return []byte(runner.modern), runner.modernErr
	}
	return []byte(runner.legacy), runner.legacyErr
}

func TestContainersLegacyStateTemplateFallsBackWithoutLosingRows(t *testing.T) {
	runner := &versionedDockerRunner{
		modern:    "Template parsing error: template: :1:32: executing \"\" at <.State>: can't evaluate field State in type *formatter.containerContext\n",
		modernErr: errors.New("exit status 1"),
		legacy: "a1b2c3d4e5f6|job|alpine:3.19|Exited (0) 3 days ago\n" +
			"0f1e2d3c4b5a|web|registry.example.com/nginx:1.27|Up 2 hours (healthy)\n",
	}
	got, err := Containers(context.Background(), runner)
	if err != nil || len(got) != 2 || len(runner.commands) != 2 ||
		got[0].Name != "web" || got[0].Image != "registry.example.com/nginx:1.27" || got[0].State != "running" ||
		got[1].ID != "a1b2c3d4e5f6" || got[1].State != "exited" || strings.Contains(runner.commands[1], "{{.State}}") {
		t.Fatalf("rows=%+v commands=%q err=%v", got, runner.commands, err)
	}
}

func TestContainersLegacyStatesAndMalformedFallback(t *testing.T) {
	fixture := "000000000001|up|image:1|Up 5 minutes (healthy)\n" +
		"000000000002|paused|image:2|Up 5 minutes (Paused)\n" +
		"000000000003|created|image:3|Created\n" +
		"000000000004|restart|image:4|Restarting (1) 10 seconds ago\n" +
		"000000000005|dead|image:5|Dead\n" +
		"000000000006|other|image:6|Something New\n"
	runner := &versionedDockerRunner{modern: "template error at <.State>: can't evaluate field State in type *formatter.containerContext", modernErr: errors.New("exit status 1"), legacy: fixture}
	got, err := Containers(context.Background(), runner)
	if err != nil || len(got) != 6 {
		t.Fatalf("rows=%+v err=%v", got, err)
	}
	states := map[string]string{"up": "running", "paused": "paused", "created": "created", "restart": "restarting", "dead": "dead", "other": "unknown"}
	for _, row := range got {
		if row.State != states[row.Name] {
			t.Errorf("%s: state=%s want=%s", row.Name, row.State, states[row.Name])
		}
	}
	runner.legacy = "this is not a container row\n"
	if _, err := Containers(context.Background(), runner); !errors.Is(err, ErrMalformed) {
		t.Fatalf("malformed fallback became empty list: %v", err)
	}
}

func TestContainersVersionFallbackIsNotUsedForModernOrDaemonFailures(t *testing.T) {
	modern := &versionedDockerRunner{modern: "0f1e2d3c4b5a|web|nginx:1|running|Up 1 hour\n"}
	if got, err := Containers(context.Background(), modern); err != nil || len(got) != 1 || len(modern.commands) != 1 {
		t.Fatalf("modern rows=%+v commands=%q err=%v", got, modern.commands, err)
	}
	modern.modern = ""
	if got, err := Containers(context.Background(), modern); err != nil || len(got) != 0 || len(modern.commands) != 2 {
		t.Fatalf("empty rows=%+v commands=%q err=%v", got, modern.commands, err)
	}
	daemon := &versionedDockerRunner{modern: "Cannot connect to the Docker daemon", modernErr: errors.New("exit status 1")}
	if _, err := Containers(context.Background(), daemon); err == nil || len(daemon.commands) != 1 {
		t.Fatalf("daemon error=%v commands=%q", err, daemon.commands)
	}
	failed := &versionedDockerRunner{modern: "error at <.State>: can't evaluate field State", modernErr: errors.New("exit status 1"), legacy: "daemon unavailable", legacyErr: errors.New("exit status 1")}
	if _, err := Containers(context.Background(), failed); err == nil || len(failed.commands) != 2 {
		t.Fatalf("failed fallback error=%v commands=%q", err, failed.commands)
	}
}

type shellProbeRunner struct {
	commands     []string
	missing      map[string]bool
	refused      bool
	runtimeError string
	localeOutput string
}

func (runner *shellProbeRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	runner.commands = append(runner.commands, command)
	if strings.HasPrefix(command, "docker inspect --format") {
		return []byte("0f1e2d3c4b5a" + strings.Repeat("0", 52) + "\n"), nil
	}
	if runner.refused {
		return []byte("permission denied while connecting to the Docker daemon"), errors.New("exit status 1")
	}
	if runner.runtimeError != "" {
		return []byte(runner.runtimeError), errors.New("exit status 1")
	}
	for shell := range runner.missing {
		if strings.Contains(command, " "+shell+" -c ") && runner.missing[shell] {
			return []byte(fmt.Sprintf("OCI runtime exec failed: exec: %q: executable file not found", shell)), errors.New("exit status 126")
		}
	}
	if runner.localeOutput != "" {
		return []byte(runner.localeOutput), nil
	}
	return nil, nil
}

func wantContainerExec(runtime Runtime, id, shell, locale string) string {
	return containerShellExecCommand(runtime, id, shell, locale)
}

func TestContainerShellUsesAPresentBashWithoutLoginFlags(t *testing.T) {
	runner := &shellProbeRunner{}
	command, err := ShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a")
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	want := "docker exec -it " + full + " bash -c 'stty iutf8 2>/dev/null; exec bash'"
	wantProbe := "docker exec " + full + " bash -c '" + containerLocaleProbeScript + "' 2>&1"
	if err != nil || command != want || len(runner.commands) != 2 ||
		runner.commands[0] != "docker inspect --format '{{.Id}}' 0f1e2d3c4b5a 2>&1" ||
		runner.commands[1] != wantProbe {
		t.Fatalf("command=%q probe=%q err=%v", command, runner.commands, err)
	}
}

func TestContainerShellFallsBackOnlyBeforeTheInteractiveSessionStarts(t *testing.T) {
	runner := &shellProbeRunner{missing: map[string]bool{"bash": true}}
	command, err := ShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a")
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	if err != nil || command != wantContainerExec(RuntimeDocker, full, "sh", "") || len(runner.commands) != 3 {
		t.Fatalf("command=%q probes=%q err=%v", command, runner.commands, err)
	}
	runner.missing = map[string]bool{"sh": true, "bash": true, "ash": true}
	if command, err := ShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a"); command != "" || !errors.Is(err, ErrNoShell) {
		t.Fatalf("shell-less container returned %q, %v", command, err)
	}
}

func TestContainerShellWithExplicitChoice(t *testing.T) {
	const id = "0f1e2d3c4b5a"
	full := id + strings.Repeat("0", 52)
	for _, shell := range []string{"bash", "sh", "ash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			runner := &shellProbeRunner{}
			command, err := ShellCommandWith(context.Background(), runner, RuntimeDocker, full, shell)
			if err != nil || command != wantContainerExec(RuntimeDocker, full, shell, "") || len(runner.commands) != 1 {
				t.Fatalf("command=%q probes=%q err=%v", command, runner.commands, err)
			}
		})
	}
	runner := &shellProbeRunner{missing: map[string]bool{"zsh": true}}
	if command, err := ShellCommandWith(context.Background(), runner, RuntimeDocker, full, "zsh"); command != "" || !errors.Is(err, ErrNoShell) {
		t.Fatalf("missing explicit shell returned %q, %v", command, err)
	}
}

func TestContainerShellPrefer(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	for _, tc := range []struct {
		name      string
		preferred string
		missing   map[string]bool
		want      string
	}{
		{"prefer_bash_present", "bash", nil, "bash"},
		{"prefer_bash_missing_falls_back_to_sh", "bash", map[string]bool{"bash": true}, "sh"},
		{"prefer_zsh_present", "zsh", nil, "zsh"},
		{"prefer_zsh_missing_falls_back_to_bash", "zsh", map[string]bool{"zsh": true}, "bash"},
		{"prefer_ash_present", "ash", nil, "ash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &shellProbeRunner{missing: tc.missing}
			got, err := ShellCommandPrefer(context.Background(), runner, RuntimeDocker, full, tc.preferred)
			if err != nil || got != wantContainerExec(RuntimeDocker, full, tc.want, "") {
				t.Fatalf("ShellCommandPrefer(%q) = %q, %v; want %q", tc.preferred, got, err, wantContainerExec(RuntimeDocker, full, tc.want, ""))
			}
		})
	}
}

func TestContainerCustomShellCommand(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	for _, tc := range []struct {
		input string
		want  string
	}{
		{"/bin/sh", "docker exec -it " + full + " /bin/sh"},
		{"bash -l", "docker exec -it " + full + " bash -l"},
		{`sh -c "cd /app && exec sh"`, "docker exec -it " + full + " sh -c 'cd /app && exec sh'"},
		{`python3 -c 'print("hi")'`, "docker exec -it " + full + ` python3 -c 'print("hi")'`},
		{"bash; whoami", "docker exec -it " + full + " 'bash;' whoami"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			runner := &shellProbeRunner{}
			got, err := CustomShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a", tc.input)
			if err != nil || got != tc.want {
				t.Fatalf("CustomShellCommand(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
			}
			if len(runner.commands) != 1 || runner.commands[0] != "docker inspect --format '{{.Id}}' 0f1e2d3c4b5a 2>&1" {
				t.Fatalf("expected only inspect command, got %q", runner.commands)
			}
		})
	}
	for _, bad := range []string{"", "   ", "sh -c 'unterminated", `sh -c "unterminated`, "sh\nid", "sh\\"} {
		if _, ok := ParseCustomShellCommand(bad); ok {
			t.Fatalf("ParseCustomShellCommand(%q) unexpectedly accepted", bad)
		}
	}
}

func TestContainerShellUsesResolvedEnginePath(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	for _, tc := range []struct {
		name        string
		system      string
		program     string
		runtime     Runtime
		wrapContext bool
		wantPrefix  string
	}{
		{"docker_usr_local_bin", "linux", "/usr/local/bin/docker", RuntimeDocker, false, "/usr/local/bin/docker exec -it "},
		{"docker_homebrew_with_context_runner", "darwin", "/opt/homebrew/bin/docker", RuntimeDocker, true, "/opt/homebrew/bin/docker exec -it "},
		{"podman_usr_local_bin", "linux", "/usr/local/bin/podman", RuntimePodman, false, "/usr/local/bin/podman exec -it "},
		{"nerdctl_k8s_usr_local_bin", "linux", "/usr/local/bin/nerdctl", RuntimeContainerdK8s, false, "/usr/local/bin/nerdctl --namespace k8s.io exec -it "},
		{"crictl_kube_bin", "linux", "/opt/kube/bin/crictl", RuntimeContainerdCRI, false, "/opt/kube/bin/crictl exec -it "},
		{"windows_keeps_runtime_command", "windows", "docker", RuntimeDocker, false, "docker exec -it "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var runner Runner = &engineRunner{
				Runner:  &shellProbeRunner{},
				system:  tc.system,
				runtime: tc.runtime,
				program: tc.program,
			}
			if tc.wrapContext {
				runner = ForContext(runner, "colima")
			}
			got, err := ShellCommand(context.Background(), runner, tc.runtime, full)
			if err != nil {
				t.Fatalf("ShellCommand: %v", err)
			}
			if !strings.HasPrefix(got, tc.wantPrefix+full+" ") {
				t.Fatalf("ShellCommand = %q, want prefix %q", got, tc.wantPrefix+full+" ")
			}
			custom, err := CustomShellCommand(context.Background(), runner, tc.runtime, full, "bash -l")
			if err != nil {
				t.Fatalf("CustomShellCommand: %v", err)
			}
			if !strings.HasPrefix(custom, tc.wantPrefix+full+" bash -l") {
				t.Fatalf("CustomShellCommand = %q, want prefix %q", custom, tc.wantPrefix+full+" bash -l")
			}
		})
	}
}

func TestWindowsContainerShellArgv(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	base := &shellProbeRunner{}

	dockerPath := `C:\Program Files\Docker\Docker\resources\bin\docker.exe`
	dockerRunner := ForContext(&engineRunner{
		Runner:  base,
		system:  "windows",
		runtime: RuntimeDocker,
		program: dockerPath,
	}, "desktop-linux")
	_, argv, err := ShellCommandArgv(context.Background(), dockerRunner, RuntimeDocker, full)
	if err != nil {
		t.Fatalf("ShellCommandArgv(docker): %v", err)
	}
	wantDocker := []string{
		dockerPath, "--context", "desktop-linux",
		"exec", "-it",
		full, "bash", "-c", "stty iutf8 2>/dev/null; exec bash",
	}
	if !slices.Equal(argv, wantDocker) {
		t.Fatalf("ShellCommandArgv(docker) = %#v, want %#v", argv, wantDocker)
	}

	podmanPath := `C:\Program Files\RedHat\Podman\podman.exe`
	podmanRunner := &engineRunner{
		Runner:  base,
		system:  "windows",
		runtime: RuntimePodman,
		program: podmanPath,
	}
	_, customArgv, err := CustomShellCommandArgv(context.Background(), podmanRunner, RuntimePodman, full, `sh -c "echo it's ok"`)
	if err != nil {
		t.Fatalf("CustomShellCommandArgv(podman): %v", err)
	}
	wantCustom := []string{podmanPath, "exec", "-it", full, "sh", "-c", "echo it's ok"}
	if !slices.Equal(customArgv, wantCustom) {
		t.Fatalf("CustomShellCommandArgv(podman) = %#v, want %#v", customArgv, wantCustom)
	}

	// Verify production ResolveEngine on Windows preserves an absolute path
	// returned by the probe and passes it through ShellCommandArgv.
	probe := &scriptedRunner{
		results: []scriptedResult{
			{output: dockerPath + "\r\n"},
			{output: ""},
		},
	}
	resolved, runtime, err := ResolveEngine(context.Background(), ForSystem(probe, "windows"))
	if err != nil || runtime != RuntimeDocker {
		t.Fatalf("ResolveEngine(windows) = %v, %v", runtime, err)
	}
	_, resolvedArgv, err := ShellCommandArgv(context.Background(), resolved, runtime, full)
	if err != nil {
		t.Fatalf("ShellCommandArgv(resolved windows): %v", err)
	}
	if len(resolvedArgv) == 0 || resolvedArgv[0] != dockerPath {
		t.Fatalf("resolved windows argv[0] = %#v, want %q", resolvedArgv, dockerPath)
	}

	for _, bad := range []string{`C:\Windows\System32\cmd.exe`, `..\docker.exe`, `docker.exe`} {
		if program, _, ok := resolveEngineProgram("windows", bad); ok {
			t.Fatalf("resolveEngineProgram(windows, %q) unexpectedly accepted %q", bad, program)
		}
	}
}

func TestContainerShellLocaleDetectionAndValidation(t *testing.T) {
	full := "0f1e2d3c4b5a" + strings.Repeat("0", 52)
	for _, tc := range []struct {
		name         string
		shell        string
		localeOutput string
		want         string
	}{
		{
			name:         "preserve_existing_utf8_locale",
			shell:        "bash",
			localeOutput: "",
			want:         "docker exec -it " + full + " bash -c 'stty iutf8 2>/dev/null; exec bash'",
		},
		{
			name:         "inject_probed_C_UTF8_and_override_LC_ALL_and_LC_CTYPE",
			shell:        "bash",
			localeOutput: "C.UTF-8\n",
			want:         "docker exec -it -e LANG=C.UTF-8 -e LC_CTYPE=C.UTF-8 -e LC_ALL= " + full + " bash -c 'stty iutf8 2>/dev/null; exec bash'",
		},
		{
			name:         "inject_centos_en_US_utf8",
			shell:        "sh",
			localeOutput: "en_US.utf8\n",
			want:         "docker exec -it -e LANG=en_US.utf8 -e LC_CTYPE=en_US.utf8 -e LC_ALL= " + full + " sh -c 'stty iutf8 2>/dev/null; exec sh'",
		},
		{
			name:         "ignore_warning_line_and_extract_locale",
			shell:        "bash",
			localeOutput: "warning: something\nC.utf8\n",
			want:         "docker exec -it -e LANG=C.utf8 -e LC_CTYPE=C.utf8 -e LC_ALL= " + full + " bash -c 'stty iutf8 2>/dev/null; exec bash'",
		},
		{
			name:         "reject_command_injection_output",
			shell:        "sh",
			localeOutput: "C.UTF-8;id\n",
			want:         "docker exec -it " + full + " sh -c 'stty iutf8 2>/dev/null; exec sh'",
		},
		{
			name:         "reject_non_utf8_locale_output",
			shell:        "sh",
			localeOutput: "POSIX\n",
			want:         "docker exec -it " + full + " sh -c 'stty iutf8 2>/dev/null; exec sh'",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &shellProbeRunner{localeOutput: tc.localeOutput}
			got, err := ShellCommandWith(context.Background(), runner, RuntimeDocker, full, tc.shell)
			if err != nil || got != tc.want {
				t.Fatalf("ShellCommandWith(%q, output=%q) = %q, %v; want %q", tc.shell, tc.localeOutput, got, err, tc.want)
			}
		})
	}
}

func TestContainerShellFallsBackFromMissingBashWithCrun(t *testing.T) {
	ctx := context.Background()
	id := strings.Repeat("a", 64)
	source := &scriptedRunner{results: []scriptedResult{
		{output: "podman\n"},
		{output: "Error: crun: executable file `bash` not found in $PATH: No such file or directory: OCI runtime attempted to invoke a command that was not found", err: errors.New("exit status 127")},
		{},
	}}
	runner, runtime, err := ResolveEngine(ctx, ForSystem(source, "linux"))
	if err != nil {
		t.Fatal(err)
	}
	command, err := ShellCommand(ctx, runner, runtime, id)
	if err != nil || command != wantContainerExec(RuntimePodman, id, "sh", "") {
		t.Fatalf("command=%q err=%v", command, err)
	}
	if len(source.commands) != 3 || source.commands[1] != posixShellCommand("podman exec "+id+" bash -c '"+containerLocaleProbeScript+"' 2>&1") ||
		source.commands[2] != posixShellCommand("podman exec "+id+" sh -c '"+containerLocaleProbeScript+"' 2>&1") {
		t.Fatalf("probes after discovery: %q", source.commands[1:])
	}
}

func TestContainerShellPreservesOtherCrunErrors(t *testing.T) {
	for _, message := range []string{
		"crun: executable file `catatonit` not found in $PATH: No such file or directory",
		"crun: executable file `bash` not found in $PATH: Permission denied",
	} {
		runner := &scriptedRunner{results: []scriptedResult{{output: message, err: errors.New("exit status 126")}}}
		command, err := ShellCommandWith(context.Background(), runner, RuntimePodman, strings.Repeat("a", 64), "bash")
		if command != "" || err == nil || !strings.Contains(err.Error(), message) || len(runner.commands) != 1 {
			t.Fatalf("for %q: command=%q probes=%q err=%v", message, command, runner.commands, err)
		}
	}
}

func TestContainerShellRefusesBadIDsAndDaemonErrors(t *testing.T) {
	runner := &shellProbeRunner{}
	for _, id := range []string{"web", "a;exit", "-f", "ABCDEF123456"} {
		if command, err := ShellCommand(context.Background(), runner, RuntimeDocker, id); command != "" || err == nil {
			t.Fatalf("invalid ID %q: command=%q err=%v", id, command, err)
		}
	}
	if len(runner.commands) != 0 {
		t.Fatalf("invalid IDs reached the host: %q", runner.commands)
	}
	runner.refused = true
	if command, err := ShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a"); command != "" || err == nil || errors.Is(err, ErrNoShell) || len(runner.commands) != 2 {
		t.Fatalf("daemon error became no-shell: command=%q err=%v probes=%q", command, err, runner.commands)
	}
}

func TestContainerShellDoesNotMisreportADeletedWorkingDirectoryAsNoShell(t *testing.T) {
	runner := &shellProbeRunner{runtimeError: "OCI runtime exec failed: chdir to cwd /app: no such file or directory"}
	command, err := ShellCommand(context.Background(), runner, RuntimeDocker, "0f1e2d3c4b5a")
	if command != "" || err == nil || errors.Is(err, ErrNoShell) || len(runner.commands) != 2 || !strings.Contains(err.Error(), "chdir to cwd") {
		t.Fatalf("runtime failure hidden as shell absence: command=%q err=%v probes=%q", command, err, runner.commands)
	}
}

func TestContainerActionsOnlyTakeValidNames(t *testing.T) {
	runner := &fixedRunner{}
	for _, id := range []string{"", "web; rm -rf /", "$(reboot)", "a b", "-rf", strings.Repeat("a", 200), "web\nx"} {
		if err := Do(context.Background(), runner, Stop, id); err == nil {
			t.Fatalf("%q was accepted", id)
		}
		if _, ok := LogsCommand(RuntimeDocker, id); ok {
			t.Fatalf("logs for %q", id)
		}
	}
	if runner.asked != "" {
		t.Fatalf("a command was sent: %q", runner.asked)
	}
	for action, want := range map[Action]string{Start: "docker start web-1 2>&1", Stop: "docker stop web-1 2>&1", Restart: "docker restart web-1 2>&1", Remove: "docker rm web-1 2>&1"} {
		if err := Do(context.Background(), runner, action, "web-1"); err != nil || runner.asked != want {
			t.Fatalf("%q, %v", runner.asked, err)
		}
	}
	if command, ok := LogsCommand(RuntimeDocker, "web-1"); !ok || command != "docker logs -f --tail 200 web-1" {
		t.Fatalf("logs: %q", command)
	}
}

func TestDockerObjectListingsBecomeRowsKeyedByWhatRemovesThem(t *testing.T) {
	images, err := ParseResources(Images, []byte("d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago\ncf001c2f8af7|docker.m.example.com/library/python:<none>|1GB|3 months ago\n"), 4)
	if err != nil || len(images) != 2 {
		t.Fatalf("%d images, %v", len(images), err)
	}
	if images[0].Key != "debian:bookworm-slim" || images[0].Cells[0] != "debian:bookworm-slim" || images[0].Cells[1] != "d4c45f66efc5" {
		t.Errorf("a tagged image: %+v", images[0])
	}
	if images[1].Key != "cf001c2f8af7" {
		t.Errorf("an untagged image must be removed by its ID, got %q", images[1].Key)
	}
	volumes, err := ParseResources(Volumes, []byte("pgdata|local|local\n"), 3)
	if err != nil || volumes[0].Key != "pgdata" {
		t.Errorf("volume: %+v, %v", volumes, err)
	}
	networks, err := ParseResources(Networks, []byte("4cb549b7e5e0|app_default|bridge|local\n"), 4)
	if err != nil || networks[0].Key != "4cb549b7e5e0" || networks[0].Cells[0] != "app_default" ||
		len(networks[0].Cells) != 5 || networks[0].Cells[networkSubnetCell] != "" ||
		networks[0].Cells[2] != "4cb549b7e5e0" || networks[0].Cells[3] != "bridge" || networks[0].Cells[4] != "local" {
		t.Errorf("network: %+v, %v", networks, err)
	}
	if _, err := ParseResources(Volumes, []byte("only|two\n"), 3); !errors.Is(err, ErrMalformed) {
		t.Errorf("a short line: %v", err)
	}
	if _, err := ParseResources(Volumes, []byte("a b; rm -rf /|local|local\n"), 3); !errors.Is(err, ErrMalformed) {
		t.Errorf("a name that could become shell syntax was accepted: %v", err)
	}
}

func TestLegacyResourceOptionalFieldsFallBackWithoutChangingKeys(t *testing.T) {
	tests := []struct {
		kind    Kind
		missing string
		legacy  string
		key     string
		name    string
		subnet  string
	}{
		{Images, ".Containers", "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago\n", "debian:bookworm-slim", "debian:bookworm-slim", ""},
		{Volumes, ".Scope", "pgdata|local\r\n", "pgdata", "pgdata", ""},
		{Networks, ".Scope", "4cb549b7e5e0|app_default|bridge\n", "4cb549b7e5e0", "app_default", "172.18.0.0/16"},
	}
	for _, test := range tests {
		t.Run(test.missing+test.name, func(t *testing.T) {
			results := []scriptedResult{
				{output: "Template parsing error: executing at <" + test.missing + ">: can't evaluate field " + strings.TrimPrefix(test.missing, ".") + " in type *formatter.context\n", err: errors.New("exit status 1")},
				{output: test.legacy},
			}
			if test.kind == Networks {
				results = append(results, scriptedResult{output: `[{"Name":"app_default","Id":"4cb549b7e5e0` +
					strings.Repeat("0", 52) + `","IPAM":{"Config":[{"Subnet":"172.18.0.0/16"}]}}]`})
			}
			if test.kind == Images || test.kind == Volumes {
				results = append(results, scriptedResult{output: ""})
			}
			runner := &scriptedRunner{results: results}
			rows, err := Resources(context.Background(), runner, test.kind)
			if err != nil || len(rows) != 1 || len(runner.commands) != len(results) || rows[0].Key != test.key || rows[0].Cells[0] != test.name ||
				len(rows[0].Cells) < 3 || rows[0].Cells[len(rows[0].Cells)-1] != "" || strings.Contains(runner.commands[1], test.missing) {
				t.Fatalf("rows=%+v commands=%q err=%v", rows, runner.commands, err)
			}
			if test.kind == Volumes && rows[0].Cells[1] != "local" {
				t.Fatalf("Windows CRLF leaked into driver field: %+v", rows[0])
			}
			if test.kind == Networks && rows[0].Cells[networkSubnetCell] != test.subnet {
				t.Fatalf("subnet = %q, want %q", rows[0].Cells[networkSubnetCell], test.subnet)
			}
		})
	}
}

func TestNetworkRowsCarryEverySubnetTheirEngineReports(t *testing.T) {
	subnets := map[string]string{
		"bridge": "172.17.0.0/16",
		"dual":   "10.20.0.0/16, fd00:20::/64",
		"host":   "",
	}
	listing := "aaaaaaaaaaaa|bridge|bridge|local\nbbbbbbbbbbbb|dual|bridge|local\ncccccccccccc|host|host|local\n"
	// Docker reports the ranges under IPAM.Config and spells the fields with a
	// capital.
	docker := `[{"Name":"bridge","Id":"` + strings.Repeat("a", 64) + `","IPAM":{"Config":[{"Subnet":"172.17.0.0/16","Gateway":"172.17.0.1"}]}},` +
		`{"Name":"dual","Id":"` + strings.Repeat("b", 64) + `","IPAM":{"Config":[{"Subnet":"10.20.0.0/16"},{"Subnet":"fd00:20::/64"}]}},` +
		`{"Name":"host","Id":"` + strings.Repeat("c", 64) + `","IPAM":{"Config":null}}]`
	runner := &scriptedRunner{results: []scriptedResult{{output: listing}, {output: docker}}}
	rows, err := Resources(context.Background(), runner, Networks)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d networks, %v", len(rows), err)
	}
	if runner.commands[1] != "docker network inspect aaaaaaaaaaaa bbbbbbbbbbbb cccccccccccc" {
		t.Fatalf("subnets are read with %q", runner.commands[1])
	}
	for index, name := range []string{"bridge", "dual", "host"} {
		if rows[index].Cells[0] != name || rows[index].Cells[networkSubnetCell] != subnets[name] {
			t.Fatalf("row %d = %+v, want subnet %q", index, rows[index], subnets[name])
		}
		if rows[index].Cells[2] != rows[index].Key {
			t.Fatalf("row %d lost the ID it removes by: %+v", index, rows[index])
		}
	}

	// Podman reports the same information in lowercase fields of its own.
	podman := `[{"name":"podman","id":"` + strings.Repeat("d", 64) + `","driver":"bridge","subnets":[{"subnet":"10.88.0.0/16","gateway":"10.88.0.1"}]}]`
	runner = &scriptedRunner{results: []scriptedResult{
		{output: "dddddddddddd|podman|bridge|local\n"},
		{output: podman},
	}}
	rows, err = Resources(context.Background(), runner, Networks)
	if err != nil || len(rows) != 1 || rows[0].Cells[networkSubnetCell] != "10.88.0.0/16" {
		t.Fatalf("Podman subnets = %+v, %v", rows, err)
	}

	// A refused or unreadable inspect keeps every row and leaves only the
	// subnet blank, rather than taking the whole tab down.
	runner = &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: "Error response from daemon: network bbbbbbbbbbbb not found", err: errors.New("exit status 1")},
	}}
	rows, err = Resources(context.Background(), runner, Networks)
	if err != nil || len(rows) != 3 || rows[0].Key != "aaaaaaaaaaaa" || rows[0].Cells[networkSubnetCell] != "" {
		t.Fatalf("failed inspect = %+v, %v", rows, err)
	}

	// Networks are listed without another command when there are none.
	runner = &scriptedRunner{results: []scriptedResult{{output: ""}}}
	if rows, err := Resources(context.Background(), runner, Networks); err != nil || len(rows) != 0 || len(runner.commands) != 1 {
		t.Fatalf("empty listing = %+v, commands %q, %v", rows, runner.commands, err)
	}
}

func TestLegacyResourceRetriesOnlyTemplateFieldFailures(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago|1\n"},
	}}
	if rows, err := Resources(context.Background(), runner, Images); err != nil || len(rows) != 1 || !rows[0].InUse || len(runner.commands) != 1 {
		t.Fatalf("modern resources=%+v commands=%q err=%v", rows, runner.commands, err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "permission denied while connecting to the daemon", err: errors.New("exit status 1")}}}
	if _, err := Resources(context.Background(), runner, Images); err == nil || len(runner.commands) != 1 {
		t.Fatalf("daemon error=%v commands=%q", err, runner.commands)
	}
	runner = &scriptedRunner{results: []scriptedResult{
		{output: "at <.Containers>: can't evaluate field Containers", err: errors.New("exit status 1")},
		{output: "at <.CreatedSince>: can't evaluate field CreatedSince", err: errors.New("exit status 1")},
		{output: "legacy format also failed", err: errors.New("exit status 1")},
	}}
	if _, err := Resources(context.Background(), runner, Images); err == nil || len(runner.commands) != 3 {
		t.Fatalf("failed fallback=%v commands=%q", err, runner.commands)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "Error response from daemon: No such file or directory", err: errors.New("exit status 1")}}}
	if _, err := Resources(context.Background(), runner, Images); errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("daemon error misdiagnosed as a missing Docker executable: %v", err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "sh: 1: docker: not found", err: errors.New("exit status 127")}}}
	if _, err := Resources(context.Background(), runner, Images); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing Docker executable was not identified: %v", err)
	}
}

func TestRemovingAnObjectRunsOneFixedCommandAndRefusesUnsafeNames(t *testing.T) {
	runner := &fixedRunner{}
	for kind, want := range map[Kind]string{Images: "docker rmi web:1 2>&1", Volumes: "docker volume rm web:1 2>&1", Networks: "docker network rm web:1 2>&1"} {
		if err := RemoveResource(context.Background(), runner, kind, "web:1"); err != nil || runner.asked != want {
			t.Errorf("kind %d ran %q (%v), want %q", kind, runner.asked, err, want)
		}
	}
	runner.asked = ""
	if err := RemoveResource(context.Background(), runner, Images, "x; reboot"); err == nil || runner.asked != "" {
		t.Errorf("an unsafe name reached the server: %q, %v", runner.asked, err)
	}
}

func TestNamedVolumesComeBeforeTheAnonymousOnesAndSurviveTheLimit(t *testing.T) {
	var listing strings.Builder
	for index := 0; index < maxItems+50; index++ {
		listing.WriteString(strings.Repeat("a", 60) + fmt.Sprintf("%04d", index) + "|local|local\n")
	}
	listing.WriteString("pgdata|local|local\n")
	volumes, err := ParseResources(Volumes, []byte(listing.String()), 3)
	if err != nil || len(volumes) != maxItems {
		t.Fatalf("%d volumes, %v", len(volumes), err)
	}
	if volumes[0].Key != "pgdata" {
		t.Errorf("the named volume is at the end, past the limit: first is %q", volumes[0].Key)
	}
}

func TestParseComposeReadsTheJSONListing(t *testing.T) {
	projects, err := ParseCompose([]byte(`[{"Name":"web","Status":"running(2)","ConfigFiles":"/a/compose.yml,/a/o.yml"},{"Name":"api","Status":"exited(1)","ConfigFiles":"/b/compose.yml"}]`))
	if err != nil || len(projects) != 2 || projects[0].Name != "api" || projects[1].Status != "running(2)" {
		t.Fatalf("%+v, %v", projects, err)
	}
	if projects, err := ParseCompose([]byte("[]\n")); err != nil || len(projects) != 0 {
		t.Errorf("empty: %+v, %v", projects, err)
	}
	if _, err := ParseCompose([]byte("not json")); !errors.Is(err, ErrMalformed) {
		t.Errorf("garbage: %v", err)
	}
}

func TestComposeNeedsThePluginAndActionsRefuseUnsafeNames(t *testing.T) {
	runner := &fixedRunner{output: "docker: 'compose' is not a docker command.\nSee 'docker --help'", err: errors.New("exit status 1")}
	if _, err := Compose(context.Background(), runner); !errors.Is(err, ErrNoCompose) {
		t.Errorf("no plugin: %v", err)
	}
	runner = &fixedRunner{}
	if err := DoCompose(context.Background(), runner, ComposeDown, "my-app_1"); err != nil || runner.asked != "docker compose -p my-app_1 down 2>&1" {
		t.Errorf("ran %q, %v", runner.asked, err)
	}
	runner.asked = ""
	for _, name := range []string{"", "Web", "a b", "x;reboot", "-f", "$(id)"} {
		if err := DoCompose(context.Background(), runner, ComposeStart, name); err == nil || runner.asked != "" {
			t.Errorf("%q reached the server: %q", name, runner.asked)
		}
	}
}

func TestComposeCompatibilityReportsUnsupportedFormatRatherThanEmptyProjects(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: "unknown flag: --format\n", err: errors.New("exit status 1")}}}
	if projects, err := Compose(context.Background(), runner); len(projects) != 0 || !errors.Is(err, ErrComposeListUnsupported) || len(runner.commands) != 1 {
		t.Fatalf("projects=%+v err=%v commands=%q", projects, err, runner.commands)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "docker: 'compose' is not a docker command", err: errors.New("exit status 1")}}}
	if _, err := Compose(context.Background(), runner); !errors.Is(err, ErrNoCompose) {
		t.Fatalf("missing plugin reported as an unsupported format: %v", err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{
		output: "Error: looking up compose provider failed\n7 errors occurred:\n\t* exec: \"docker-compose\": executable file not found in $PATH\n",
		err:    errors.New("exit status 125"),
	}}}
	if _, err := Compose(context.Background(), runner); !errors.Is(err, ErrNoCompose) {
		t.Fatalf("podman missing compose provider was not reported as ErrNoCompose: %v", err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "Name Status Config Files\nweb running /srv/web/compose.yml\n"}}}
	if projects, err := Compose(context.Background(), runner); len(projects) != 0 || !errors.Is(err, ErrMalformed) {
		t.Fatalf("non-JSON projects=%+v err=%v", projects, err)
	}
	if projects, err := ParseCompose([]byte("null")); len(projects) != 0 || !errors.Is(err, ErrMalformed) {
		t.Fatalf("null was interpreted as an empty project list: projects=%+v err=%v", projects, err)
	}
	runner = &scriptedRunner{results: []scriptedResult{{output: "unknown command \"ls\" for \"docker compose\"", err: errors.New("exit status 1")}}}
	if _, err := Compose(context.Background(), runner); !errors.Is(err, ErrComposeListUnsupported) {
		t.Fatalf("old compose plugin without ls was misdiagnosed: %v", err)
	}
}

func TestReniceIsOneFixedCommandWithBoundedNumbers(t *testing.T) {
	runner := &fixedRunner{}
	if err := Renice(context.Background(), runner, 4321, -5); err != nil || runner.asked != "renice -5 -p 4321 2>&1" {
		t.Errorf("ran %q, %v", runner.asked, err)
	}
	runner.asked = ""
	for _, bad := range [][2]int{{1, 0}, {0, 0}, {-3, 0}, {10, 20}, {10, -21}} {
		if err := Renice(context.Background(), runner, bad[0], bad[1]); err == nil || runner.asked != "" {
			t.Errorf("%v reached the server: %q", bad, runner.asked)
		}
	}
}

func TestCreatingAVolumeOrNetworkRunsOneFixedCommandAndRefusesUnsafeNames(t *testing.T) {
	runner := &fixedRunner{}
	for kind, want := range map[Kind]string{Volumes: "docker volume create data_1 2>&1", Networks: "docker network create data_1 2>&1"} {
		if err := CreateResource(context.Background(), runner, kind, "data_1"); err != nil || runner.asked != want {
			t.Errorf("kind %d ran %q (%v), want %q", kind, runner.asked, err, want)
		}
	}
	runner.asked = ""
	for _, name := range []string{"x; reboot", "a b", "-v", "web:1", ""} {
		if err := CreateResource(context.Background(), runner, Volumes, name); err == nil || runner.asked != "" {
			t.Errorf("%q reached the server: %q, %v", name, runner.asked, err)
		}
	}
	if err := CreateResource(context.Background(), runner, Images, "nginx"); err == nil || runner.asked != "" {
		t.Errorf("an image was created: %q, %v", runner.asked, err)
	}
}

func TestPullCommandIsOnlyBuiltForAnImageReference(t *testing.T) {
	if command, ok := PullCommand(RuntimeDocker, "ghcr.io/org/app:1.2@sha256:abc"); !ok || command != "docker pull ghcr.io/org/app:1.2@sha256:abc" {
		t.Errorf("got %q, %v", command, ok)
	}
	for _, reference := range []string{"nginx; reboot", "a b", "--all-tags", "", "$(id)"} {
		if command, ok := PullCommand(RuntimeDocker, reference); ok {
			t.Errorf("%q became %q", reference, command)
		}
	}
}

func TestSaveCommandQuotesThePathAndRefusesWhatEndsTheLine(t *testing.T) {
	for path, want := range map[string]string{
		"nginx.tar":         "docker save -o nginx.tar nginx:1",
		"~/my images/a.tar": "docker save -o ~/'my images/a.tar' nginx:1",
		"/tmp/a'b.tar":      `docker save -o '/tmp/a'\''b.tar' nginx:1`,
	} {
		if command, ok := SaveCommand(RuntimeDocker, "nginx:1", path); !ok || command != want {
			t.Errorf("SaveCommand(%q) = %q, %v; want %q", path, command, ok, want)
		}
	}
	for _, path := range []string{"", "~", "dir/", "-x.tar", "a\rrm -rf x", "a\nb"} {
		if command, ok := SaveCommand(RuntimeDocker, "nginx:1", path); ok {
			t.Errorf("SaveCommand(%q) = %q, want refusal", path, command)
		}
	}
	if _, ok := SaveCommand(RuntimeDocker, "nginx;1", "a.tar"); ok {
		t.Error("an invalid reference must be refused")
	}
}

func TestContainerPermissionDeniedIsRecognizedFromTheEnginesWording(t *testing.T) {
	for _, output := range []string{
		"permission denied while trying to connect to the docker API at unix:///var/run/docker.sock\n",
		"Got permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock: Get ...\n",
		"Error: permission denied: unix:///run/user/1000/podman/podman.sock\n",
	} {
		_, err := Containers(context.Background(), &fixedRunner{output: output, err: errors.New("exit status 1")})
		if !errors.Is(err, ErrContainerPermission) || errors.Is(err, ErrNoContainerRuntime) {
			t.Errorf("%q: %v", output, err)
		}
	}
	other := &Failure{Message: "permission denied: /etc/shadow", Err: errors.New("exit status 1")}
	if errors.Is(other, ErrContainerPermission) {
		t.Fatal("an unrelated permission error offered privilege")
	}
}

func TestImageInUseFromContainersField(t *testing.T) {
	// Docker 29+: .Containers is present, zero extra commands needed.
	listing := "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago|1\n" +
		"aaaaaaaaaaaa|nginx:1.27|47MB|1 week ago|0\n" +
		"cccccccccccc|<none>:<none>|412MB|9 days ago|2\n"
	runner := &scriptedRunner{results: []scriptedResult{{output: listing}}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 3 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	if !images[0].InUse || images[1].InUse || !images[2].InUse {
		t.Fatalf("InUse = %v %v %v, want true false true", images[0].InUse, images[1].InUse, images[2].InUse)
	}
	if len(runner.commands) != 1 {
		t.Fatalf("expected 1 command (no extra docker ps), got %d: %q", len(runner.commands), runner.commands)
	}
}

func TestImageInUseFallbackToReferences(t *testing.T) {
	// Older Docker: .Containers missing, falls back to 4-field + docker ps.
	listing := "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago\n" +
		"aaaaaaaaaaaa|nginx:1.27|47MB|1 week ago\n" +
		"aaaaaaaaaaaa|nginx:latest|47MB|1 week ago\n" +
		"cccccccccccc|<none>:<none>|412MB|9 days ago\n"
	templateErr := "template: :1:5: executing \"\" at <.Containers>: can't evaluate field Containers in type *formatter.imageContext\n"
	references := "debian:bookworm-slim\nnginx\ncccccccccccc\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: templateErr, err: errors.New("exit status 1")},
		{output: listing},
		{output: references},
	}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 4 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	// nginx without tag matches :latest; both tags of same ID are in use;
	// untagged image matched by ID reference.
	want := []bool{true, true, true, true}
	for i, img := range images {
		if img.InUse != want[i] {
			t.Fatalf("image %d InUse = %v, want %v", i, img.InUse, want[i])
		}
	}
	if len(runner.commands) != 3 {
		t.Fatalf("expected 3 commands, got %d", len(runner.commands))
	}
	if !strings.Contains(runner.commands[2], "docker ps -a") || !strings.Contains(runner.commands[2], "{{.Image}}") {
		t.Fatalf("reference command = %q", runner.commands[2])
	}
}

func TestImageInUseOldestDockerFallback(t *testing.T) {
	// Very old Docker: both .Containers and .CreatedSince missing.
	listing := "d4c45f66efc5|debian:bookworm-slim|74.9MB\n"
	errContainers := "at <.Containers>: can't evaluate field Containers\n"
	errCreated := "at <.CreatedSince>: can't evaluate field CreatedSince\n"
	references := "debian:bookworm-slim\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: errContainers, err: errors.New("exit status 1")},
		{output: errCreated, err: errors.New("exit status 1")},
		{output: listing},
		{output: references},
	}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 1 || !images[0].InUse {
		t.Fatalf("images = %+v, %v", images, err)
	}
	if len(runner.commands) != 4 {
		t.Fatalf("expected 4 commands, got %d", len(runner.commands))
	}
}

func TestImageInUseDockerPsFailureIsBestEffort(t *testing.T) {
	listing := "aaaaaaaaaaaa|nginx:latest|47MB|1 week ago\n"
	templateErr := "at <.Containers>: can't evaluate field Containers\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: templateErr, err: errors.New("exit status 1")},
		{output: listing},
		{output: "denied", err: errors.New("exit status 1")},
	}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 1 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	// docker ps failed: InUse stays false, listing still works.
	if images[0].InUse {
		t.Fatal("InUse should be false when docker ps fails")
	}
}

func TestImageInUseNotReadWithoutImages(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: ""}}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 0 || len(runner.commands) != 1 {
		t.Fatalf("images = %+v, commands = %q, %v", images, runner.commands, err)
	}
}

func TestImageInUseDaemonErrorNotRetried(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "permission denied while connecting to the daemon", err: errors.New("exit status 1")},
	}}
	_, err := Resources(context.Background(), runner, Images)
	if err == nil || len(runner.commands) != 1 {
		t.Fatalf("daemon error should not retry: err=%v commands=%d", err, len(runner.commands))
	}
}

func TestImageInUseUnparseableContainersFallsBackToReferences(t *testing.T) {
	listing := "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago|N/A\n" +
		"aaaaaaaaaaaa|nginx:latest|47MB|1 week ago|0\n" +
		"bbbbbbbbbbbb|ghcr.io/org/app:v1|120MB|1 week ago|0\n" +
		"eeeeeeeeeeee|app:latest|80MB|2 days ago|0\n" +
		"dddddddddddd|app:v1|80MB|2 days ago|0\n" +
		"cccccccccccc|<none>:<none>|412MB|9 days ago|0\n"
	references := "c1|sha256:d4c45f66efc50000000000000000000000000000000000000000000000000000\n" +
		"c2|docker.io/library/nginx\n" +
		"c3|ghcr.io/org/app:v1@sha256:1111111111111111111111111111111111111111111111111111111111111111\n" +
		"c4|app@sha256:2222222222222222222222222222222222222222222222222222222222222222\n"
	inspectOut := "sha256:dddddddddddd0000000000000000000000000000000000000000000000000000\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: references},
		{output: inspectOut},
	}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 6 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	want := []bool{true, true, true, false, true, false}
	for i, img := range images {
		if img.InUse != want[i] {
			t.Fatalf("image %d (%s) InUse = %v, want %v", i, img.Key, img.InUse, want[i])
		}
	}
	if len(runner.commands) != 3 {
		t.Fatalf("expected 3 commands, got %d: %q", len(runner.commands), runner.commands)
	}
}

func TestImageInUsePreservesKnownCountsWhenDockerPsFails(t *testing.T) {
	listing := "d4c45f66efc5|debian:bookworm-slim|74.9MB|2 weeks ago|1\n" +
		"aaaaaaaaaaaa|nginx:latest|47MB|1 week ago|N/A\n" +
		"bbbbbbbbbbbb|alpine:3.19|8MB|1 week ago|2\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: "denied", err: errors.New("exit status 1")},
	}}
	images, err := Resources(context.Background(), runner, Images)
	if err != nil || len(images) != 3 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	if !images[0].InUse || images[1].InUse || !images[2].InUse {
		t.Fatalf("InUse = %v %v %v, want true false true", images[0].InUse, images[1].InUse, images[2].InUse)
	}
}

func TestVolumeUsedByContainersFromInspect(t *testing.T) {
	listing := "pgdata|local|local\n" +
		"shared_cache|local|local\n" +
		"unused_vol|local|local\n"
	ids := "c11111111111\nc22222222222\nc33333333333\n"
	// Typed inspect records only emit Type == "volume" mounts, so bind sources
	// (even with commas like /srv/cache,pgdata) never appear here.
	inspectOut := "motty-vol:/api|shared_cache,shared_cache,\n" +
		"motty-vol:/worker|shared_cache,\n" +
		"motty-vol:/db|pgdata,\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: ids},
		{output: inspectOut},
	}}
	volumes, err := Resources(context.Background(), runner, Volumes)
	if err != nil || len(volumes) != 3 {
		t.Fatalf("volumes = %+v, %v", volumes, err)
	}
	if len(runner.commands) != 3 {
		t.Fatalf("expected 3 O(1) commands, got %d: %q", len(runner.commands), runner.commands)
	}
	if !strings.Contains(runner.commands[2], `eq .Type "volume"`) {
		t.Fatalf("volume inspect command = %q", runner.commands[2])
	}
	if !volumes[0].InUse || len(volumes[0].Cells) != 4 || volumes[0].Cells[3] != "db" {
		t.Fatalf("pgdata = %+v", volumes[0])
	}
	// shared_cache used by api and worker, deduplicated and sorted.
	if !volumes[1].InUse || len(volumes[1].Cells) != 4 || volumes[1].Cells[3] != "api, worker" {
		t.Fatalf("shared_cache = %+v", volumes[1])
	}
	// unused_vol remains unused with 3 cells.
	if volumes[2].InUse || volumes[2].VolumeUsageError != nil || len(volumes[2].Cells) != 3 {
		t.Fatalf("unused_vol = %+v", volumes[2])
	}
}

func TestVolumeUsedByPartialInspectFailurePreservesSurvivors(t *testing.T) {
	listing := "pgdata|local|local\n" +
		"cache|local|local\n" +
		"unverified|local|local\n"
	ids := "c11111111111\nc99999999999\nc22222222222\n"
	batchErr := "motty-vol:/web|pgdata,\nError: No such object: c99999999999\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: ids},
		{output: batchErr, err: errors.New("exit status 1")},
		{err: context.DeadlineExceeded},
		{output: "Error: No such object: c99999999999\n", err: errors.New("exit status 1")},
		{output: "motty-vol:/worker|cache,\n"},
	}}
	volumes, err := Resources(context.Background(), runner, Volumes)
	if err != nil || len(volumes) != 3 {
		t.Fatalf("volumes = %+v, %v", volumes, err)
	}
	if !volumes[0].InUse || volumes[0].Cells[3] != "web" || volumes[0].VolumeUsageError == nil {
		t.Fatalf("pgdata = %+v", volumes[0])
	}
	if !volumes[1].InUse || volumes[1].Cells[3] != "worker" || volumes[1].VolumeUsageError == nil {
		t.Fatalf("cache = %+v", volumes[1])
	}
	if volumes[2].InUse || volumes[2].VolumeUsageError == nil {
		t.Fatalf("unverified = %+v", volumes[2])
	}
}

func TestVolumeUsedByPartialInspectFailureSurfacesErrorWhenAllVolumesInUse(t *testing.T) {
	listing := "pgdata|local|local\n"
	ids := "c11111111111\nc99999999999\n"
	runner := &scriptedRunner{results: []scriptedResult{
		{output: listing},
		{output: ids},
		{output: "motty-vol:/web|pgdata,\nError: No such object: c99999999999\n", err: errors.New("exit status 1")},
		{output: "motty-vol:/web|pgdata,\n"},
		{output: "Error: No such object: c99999999999\n", err: errors.New("exit status 1")},
	}}
	volumes, err := Resources(context.Background(), runner, Volumes)
	if err != nil || len(volumes) != 1 {
		t.Fatalf("volumes = %+v, %v", volumes, err)
	}
	if !volumes[0].InUse || volumes[0].Cells[3] != "web" || volumes[0].VolumeUsageError == nil {
		t.Fatalf("pgdata = %+v, want InUse=true, Cells[3]=web, and non-nil VolumeUsageError", volumes[0])
	}
}

func TestVolumeUsedByBestEffortAndEmpty(t *testing.T) {
	// Best effort: listing still succeeds when docker ps fails.
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "pgdata|local|local\n"},
		{output: "permission denied while trying to connect to the Docker daemon socket", err: errors.New("exit status 1")},
	}}
	volumes, err := Resources(context.Background(), runner, Volumes)
	if err != nil || len(volumes) != 1 || volumes[0].InUse || !errors.Is(volumes[0].VolumeUsageError, ErrContainerPermission) {
		t.Fatalf("volumes = %+v, %v", volumes, err)
	}

	// Empty volume list does not query docker ps.
	runner = &scriptedRunner{results: []scriptedResult{{output: ""}}}
	volumes, err = Resources(context.Background(), runner, Volumes)
	if err != nil || len(volumes) != 0 || len(runner.commands) != 1 {
		t.Fatalf("empty volumes = %+v, commands = %q, %v", volumes, runner.commands, err)
	}
}

func TestVolumeUsageDistinguishesEmptyAndFailedLookup(t *testing.T) {
	for _, test := range []struct {
		name    string
		results []scriptedResult
		wantErr error
	}{
		{name: "no containers", results: []scriptedResult{{}}},
		{name: "inspect timed out", results: []scriptedResult{{output: "c11111111111\n"}, {err: context.DeadlineExceeded}}, wantErr: context.DeadlineExceeded},
		{name: "missing inspect row", results: []scriptedResult{{output: "c11111111111\n"}, {}}, wantErr: ErrMalformed},
		{name: "truncated inspect row", results: []scriptedResult{{output: "c11111111111\n"}, {output: "motty-vol:/web|pgdat"}}, wantErr: ErrMalformed},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &scriptedRunner{results: append([]scriptedResult{{output: "pgdata|local|local\n"}}, test.results...)}
			volumes, err := Resources(context.Background(), runner, Volumes)
			if err != nil || len(volumes) != 1 || volumes[0].InUse || !errors.Is(volumes[0].VolumeUsageError, test.wantErr) {
				t.Fatalf("volumes = %+v, error = %v, want usage error %v", volumes, err, test.wantErr)
			}
		})
	}
}
