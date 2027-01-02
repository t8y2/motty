package remotetools

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"path"
	"strings"
	"unicode/utf16"
)

// ForSystem applies the remote host's command syntax, independently of the
// client's OS. Windows gets PowerShell; every other system is a POSIX shell,
// whatever distribution the host names, so Docker and Podman are both reached.
// Only the package's fixed-text commands may pass through it: a container command
// is spliced into a PowerShell script and a POSIX shell chain, so a caller that
// put user text in it would turn that text into remote shell syntax.
func ForSystem(runner Runner, system string) Runner {
	return &systemRunner{Runner: runner, system: system}
}

// ForContainerTool pins container commands to one CLI. Empty keeps automatic discovery.
func ForContainerTool(runner Runner, system, tool string) Runner {
	return &systemRunner{Runner: runner, system: system, tool: tool}
}

type systemRunner struct {
	tool string
	Runner
	system        string
	dockerContext string
}

func systemOf(runner Runner) (*systemRunner, bool) {
	r, ok := runner.(*systemRunner)
	return r, ok
}

func runnerSystem(runner Runner) string {
	switch r := runner.(type) {
	case *systemRunner:
		return r.system
	case *engineRunner:
		return r.system
	case *contextRunner:
		return runnerSystem(r.Runner)
	default:
		return ""
	}
}

// posixShellCommand runs a POSIX command independently of the SSH account's
// login shell (such as fish, csh, or zsh with nomatch). The host must provide
// /bin/sh, matching internal/remotestats.
func posixShellCommand(script string) string {
	// Fish consumes pairs of backslashes even inside single quotes, unlike
	// POSIX shells. Quote backslashes outside the single-quoted segments so
	// both kinds of login shell pass the script to /bin/sh byte for byte.
	return "exec /bin/sh -c '" + strings.NewReplacer(`\`, `'\\'`, "'", `'\''`).Replace(script) + "'"
}

// unixInputCommand runs a POSIX script read from standard input so long scripts
// (such as the container engine discovery chain) never enter the SSH exec
// command line. Dropbear limits exec commands to 9,000 bytes and drops the
// entire connection when exceeded.
const unixInputCommand = "exec /bin/sh -s"

// commandInputRunner is a Runner that can feed a script over stdin.
type commandInputRunner interface {
	RunCommandInput(ctx context.Context, command string, input []byte, maxOutputBytes int) ([]byte, error)
}

func runPosixShell(ctx context.Context, runner Runner, script string, limit int) ([]byte, error) {
	if input, ok := runner.(commandInputRunner); ok {
		if !strings.HasSuffix(script, "\n") {
			script += "\n"
		}
		return input.RunCommandInput(ctx, unixInputCommand, []byte(script), limit)
	}
	return runner.RunCommand(ctx, posixShellCommand(script), limit)
}

// probeMarker starts the probe script (inside posixShellCommand on Unix), so a
// caller (and a test server) can tell the one engine discovery apart from the
// commands that follow it.
const probeMarker = "# motty-container-runtime"

func (r *systemRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	args, isEngine := strings.CutPrefix(command, "docker ")
	if command == runtimeProbeCommand {
		args, isEngine = "", true
	} else if isEngine && r.dockerContext != "" && !strings.HasPrefix(args, "--context ") && !strings.HasPrefix(args, "context ") {
		args = "--context " + r.dockerContext + " " + args
	}
	if isEngine && r.tool != "" {
		switch r.tool {
		case "docker", "podman", "nerdctl", "crictl":
		default:
			return nil, ErrEngineUnsupported
		}
		if r.system == "windows" && r.tool == "crictl" {
			return nil, ErrEngineUnsupported
		}
		if command != runtimeProbeCommand {
			resolved, _, err := ResolveEngine(ctx, r)
			if err != nil {
				return nil, err
			}
			return resolved.RunCommand(ctx, command, limit)
		}
	}
	if r.system == "windows" {
		if isEngine {
			invoke := "& $docker " + args + " | ForEach-Object { [Console]::WriteLine([string]$_) }; exit $LASTEXITCODE"
			if command == runtimeProbeCommand {
				invoke = "[Console]::WriteLine($docker); exit 0"
			}
			command = encodePowerShell(windowsToolPrelude(r.dockerContext, r.tool) + "\n" + invoke)
		}
		return r.Runner.RunCommand(ctx, command, limit)
	}
	probe := command == runtimeProbeCommand
	if isEngine {
		command = unixToolCommand(r.system, args, probe, r.dockerContext, r.tool)
	}
	output, err := runPosixShell(ctx, r.Runner, command, limit)
	if isEngine && !probe {
		if program, _, ok := criEngineMarker(output); ok {
			return runCRICommand(ctx, r.Runner, r.system, program, args, limit)
		}
	}
	return output, err
}

// ResolveEngine discovers the container engine once and returns a Runner that
// runs the package's container commands with the CLI that answered, without
// running the discovery chain again for each command. A tab that lists
// containers and then samples their usage, or a network listing that then
// inspects each subnet, otherwise pays for the whole chain — and, on a WSL
// distribution whose Docker Desktop CLI reaches no engine, two failed
// `docker version` runs — before every single command. A Runner that does not
// know the server's system has only the portable Docker command, so it is
// returned unchanged.
func ResolveEngine(ctx context.Context, runner Runner) (Runner, Runtime, error) {
	system, ok := systemOf(runner)
	if !ok {
		return runner, RuntimeDocker, nil
	}
	limit := 256
	if system.tool != "" || system.system == "windows" {
		limit = 4096
	}
	output, err := runner.RunCommand(ctx, runtimeProbeCommand, limit)
	text := strings.TrimSpace(string(output))
	if err != nil {
		if system.tool != "" && text != "" {
			text, _, _ = strings.Cut(text, "\n")
			text = strings.TrimSpace(text)
			if text == "motty-docker-missing" {
				text = "command not found"
			}
			return runner, RuntimeDocker, &Failure{Message: system.tool + ": " + text, Err: err}
		}
		if missingContainerCLI(output) {
			return runner, RuntimeDocker, ErrNoContainerRuntime
		}
		if line, _, _ := strings.Cut(text, "\n"); line != "" {
			return runner, RuntimeDocker, &Failure{Message: line, Err: err}
		}
		return runner, RuntimeDocker, err
	}
	program, runtime, ok := resolveEngineProgram(system.system, text)
	if !ok || system.tool != "" && runtime.CLI() != system.tool {
		if missingContainerCLI(output) {
			return runner, RuntimeDocker, ErrNoContainerRuntime
		}
		return runner, RuntimeDocker, ErrMalformed
	}
	return &engineRunner{
		Runner:        system.Runner,
		system:        system.system,
		runtime:       runtime,
		program:       program,
		dockerContext: system.dockerContext,
	}, runtime, nil
}

// engineRunner runs container commands with the engine ResolveEngine found.
type engineRunner struct {
	Runner
	system        string
	runtime       Runtime
	program       string
	dockerContext string
}

func (r *engineRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	if command == runtimeProbeCommand {
		return []byte(r.program + "\n"), nil
	}
	args, isEngine := strings.CutPrefix(command, "docker ")
	if isEngine && r.runtime == RuntimeDocker && r.dockerContext != "" && !strings.HasPrefix(args, "--context ") && !strings.HasPrefix(args, "context ") {
		args = "--context " + r.dockerContext + " " + args
	}
	if r.system == "windows" {
		if isEngine {
			command = encodePowerShell(windowsEngineCommand(r.program, r.runtime, args))
		}
		return r.Runner.RunCommand(ctx, command, limit)
	}
	if isEngine && r.runtime.IsCRI() {
		return runCRICommand(ctx, r.Runner, r.system, r.program, args, limit)
	}
	if isEngine {
		if r.runtime == RuntimeContainerdK8s {
			args = "--namespace k8s.io " + args
		}
		command = r.program + " " + args
	}
	return runPosixShell(ctx, r.Runner, command, limit)
}

// containerEngine is one CLI the tools run: the name it is reached by, and the
// extra places a login shell over SSH often lacks.
type containerEngine struct {
	name  string
	paths []string
}

func containerEngines(system string) []containerEngine {
	engines := []containerEngine{
		{name: "docker", paths: []string{"/usr/local/bin/docker"}},
		{name: "podman", paths: []string{"/usr/local/bin/podman"}},
		{name: "nerdctl", paths: []string{"/usr/local/bin/nerdctl"}},
	}
	if system == "darwin" {
		engines[0].paths = append(engines[0].paths, "/opt/homebrew/bin/docker", "/Applications/Docker.app/Contents/Resources/bin/docker")
		engines[1].paths = append(engines[1].paths, "/opt/homebrew/bin/podman")
		engines[2].paths = append(engines[2].paths, "/opt/homebrew/bin/nerdctl")
	}
	if system != "windows" {
		crioPaths := []string{"/usr/local/bin/crictl", "/usr/bin/crictl"}
		if system == "darwin" {
			crioPaths = append(crioPaths, "/opt/homebrew/bin/crictl")
		} else {
			// Non-interactive SSH sessions may lack Kubernetes install
			// directories that the user's login profile adds to PATH.
			crioPaths = append(crioPaths, "/opt/kube/bin/crictl", "/opt/kubernetes/bin/crictl",
				"/var/lib/rancher/rke2/bin/crictl", "/opt/bin/crictl",
				"/var/lib/rancher/k3s/data/current/bin/crictl", "/usr/local/sbin/crictl", "/usr/sbin/crictl")
		}
		engines = append(engines, containerEngine{name: "crictl", paths: crioPaths})
	}
	return engines
}

// engineCandidate is one way to reach an engine: the condition under which it
// is installed and the program to run when it is.
type engineCandidate struct {
	condition string
	program   string
}

func engineCandidates(system string) []engineCandidate {
	return engineCandidatesForContext(system, "")
}

func engineCandidatesForContext(system, dockerContext string) []engineCandidate {
	engines := containerEngines(system)
	var crictl *containerEngine
	for i := range engines {
		if engines[i].name == "crictl" {
			engine := engines[i]
			crictl = &engine
		}
	}
	var candidates []engineCandidate
	add := func(engine containerEngine, prefix string) {
		if dockerContext != "" && engine.name != "docker" {
			return
		}
		candidates = append(candidates, engineCandidate{prefix + "command -v " + engine.name + " >/dev/null 2>&1", engine.name})
		for _, path := range engine.paths {
			candidates = append(candidates, engineCandidate{prefix + "[ -x " + path + " ]", path})
		}
	}
	for _, engine := range engines {
		if engine.name == "docker" || engine.name == "podman" {
			add(engine, "")
		}
	}
	// On a Kubernetes node the CRI containers are the node's workload; reach
	// them through crictl before a default-namespace nerdctl, which would
	// otherwise look in the empty default containerd namespace.
	if crictl != nil && system != "windows" {
		add(*crictl, "motty_k8s_node && ")
	}
	for _, engine := range engines {
		if engine.name == "nerdctl" {
			add(engine, "")
			break
		}
	}
	if crictl != nil && system != "windows" {
		add(*crictl, "! motty_k8s_node && ")
	}
	return candidates
}

func engineRuntime(program string) Runtime {
	switch path.Base(program) {
	case "podman":
		return RuntimePodman
	case "nerdctl":
		return RuntimeContainerd
	case "crictl":
		return RuntimeCRIO
	}
	return RuntimeDocker
}

func engineCandidateNamed(system, program, name string) bool {
	if path.Base(program) != name {
		return false
	}
	for _, candidate := range engineCandidates(system) {
		if candidate.program == program {
			return true
		}
	}
	return false
}

func criRuntimeKind(kind string) Runtime {
	switch kind {
	case "containerd":
		return RuntimeContainerdCRI
	case "cri-o":
		return RuntimeCRIO
	}
	return RuntimeCRIO
}

// resolveEngineProgram reads the probe's answer: a Unix probe prints the
// program it would run, or an engine marker when the runtime needs a special
// driver or namespace. A Windows probe prints the resolved executable path
// (or the bare engine name in older mocks). Anything else is not an answer.
func resolveEngineProgram(system, answer string) (string, Runtime, bool) {
	line, _, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	line = strings.TrimSpace(line)
	if system == "windows" {
		switch line {
		case "docker", "podman", "nerdctl":
			return line, engineRuntime(line), true
		}
		if runtime, ok := windowsEnginePathRuntime(line); ok {
			return line, runtime, true
		}
		return "", 0, false
	}
	if program, kind, ok := criEngineMarker([]byte(line)); ok {
		if !engineCandidateNamed(system, program, "crictl") {
			return "", 0, false
		}
		return program, criRuntimeKind(kind), true
	}
	if program, ok := k8sEngineMarker([]byte(line)); ok {
		if !engineCandidateNamed(system, program, "nerdctl") {
			return "", 0, false
		}
		return program, RuntimeContainerdK8s, true
	}
	for _, candidate := range engineCandidates(system) {
		if line == candidate.program {
			return line, engineRuntime(line), true
		}
	}
	return "", 0, false
}

func windowsEnginePathRuntime(program string) (Runtime, bool) {
	if len(program) < 3 || len(program) > 1024 {
		return 0, false
	}
	if strings.IndexFunc(program, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return 0, false
	}
	isDrive := ((program[0] >= 'A' && program[0] <= 'Z') || (program[0] >= 'a' && program[0] <= 'z')) &&
		program[1] == ':' && (program[2] == '\\' || program[2] == '/')
	isUNC := strings.HasPrefix(program, `\\`)
	if !isDrive && !isUNC {
		return 0, false
	}
	normalized := strings.ReplaceAll(program, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return 0, false
		}
	}
	leaf := strings.ToLower(path.Base(normalized))
	switch leaf {
	case "docker.exe":
		return RuntimeDocker, true
	case "podman.exe":
		return RuntimePodman, true
	case "nerdctl.exe":
		return RuntimeContainerd, true
	}
	return 0, false
}

// unixContainerCommand runs args with the engine the server can actually use.
// The engines are tried in order, Docker, Podman then nerdctl for containerd,
// each by name on PATH and then at the places a login shell over SSH often
// lacks (Homebrew and the Docker Desktop bundle on macOS). A CLI counts when
// its engine answers `version`: one that is installed but reaches no engine,
// such as the Docker a WSL distribution inherits from Docker Desktop on Windows
// while Podman runs inside the distribution, is skipped for a later one that
// works. When none
// works, the first installed one runs, so its own message is what the user
// reads. A socket that refuses the login user counts as answering, so Docker
// still comes first when both are installed and the tools can offer sudo.
// A probe prints the engine's name instead of running it.
func unixContainerCommand(system, args string, probe bool, dockerContext string) string {
	return unixToolCommand(system, args, probe, dockerContext, "")
}

func unixToolCommand(system, args string, probe bool, dockerContext, tool string) string {
	// A candidate whose engine answers version, or whose socket refuses the
	// login user, is one the server can use. version runs once per candidate and
	// keeps its answer, because a CLI that reaches no engine can take a second
	// to fail and a listing must not pay that twice.
	answers := func(c engineCandidate) string {
		return c.condition + " && motty_engine_answers " + c.program
	}
	installed := func(c engineCandidate) string { return c.condition }
	emit := func(chain *strings.Builder, keyword, condition, program string) {
		chain.WriteString(keyword + " " + condition + "; then ")
		switch base := path.Base(program); {
		case probe && base == "crictl":
			chain.WriteString("printf '" + criEngineMarkerPrefix + "%s %s\\n' '" + program + "' \"$(motty_cri_runtime '" + program + "')\"; ")
		case probe && base == "nerdctl":
			chain.WriteString("if motty_k8s_node; then printf 'motty-k8s-engine %s\\n' '" + program + "'; else printf '%s\\n' '" + program + "'; fi; ")
		case probe:
			chain.WriteString("printf '%s\\n' '" + program + "'; ")
		case base == "crictl":
			// crictl speaks CRI JSON, not Docker templates: the controller
			// adapts the command once the shell has chosen crictl.
			chain.WriteString("printf '" + criEngineMarkerPrefix + "%s\\n' '" + program + "'; ")
		case base == "nerdctl":
			// Kubernetes keeps its containers in the k8s.io namespace; plain
			// nerdctl would list the empty default namespace instead.
			chain.WriteString("if motty_k8s_node; then '" + program + "' --namespace k8s.io " + args + "; else '" + program + "' " + args + "; fi; ")
		default:
			chain.WriteString(program + " " + args + "; ")
		}
	}
	var chain strings.Builder
	if probe {
		chain.WriteString(probeMarker + "\n")
	}
	chain.WriteString(`motty_k8s_node() {
[ -d /var/lib/kubelet ] || [ -f /etc/kubernetes/kubelet.conf ] || [ -d /var/lib/rancher/k3s ] || [ -d /var/lib/rancher/rke2 ] || [ -d /var/lib/k0s ]
}
`)
	if probe {
		chain.WriteString(`motty_cri_runtime() {
motty_cri_output=$motty_version
case "$motty_cri_output" in
*"RuntimeName:"*|*containerd.sock*|*crio.sock*) ;;
*) motty_cri_output=$("$1" version 2>&1) ;;
esac
motty_cri_name=
while IFS= read -r motty_cri_line; do
case "$motty_cri_line" in
*"RuntimeName:"*) motty_cri_name=${motty_cri_line#*RuntimeName:}; break ;;
esac
done <<EOF
$motty_cri_output
EOF
case "$motty_cri_name" in
*containerd*) printf 'containerd' ;;
*cri-o*) printf 'cri-o' ;;
*) case "$motty_cri_output" in
*containerd.sock*) printf 'containerd' ;;
*crio.sock*) printf 'cri-o' ;;
*) printf 'cri' ;;
esac ;;
esac
}
`)
	}
	versionArgs := "version"
	if dockerContext != "" && validName(dockerContext) {
		versionArgs = "--context " + dockerContext + " version"
	}
	permissionFallback := `case "$motty_version" in
*"permission denied"*) return 0 ;;
esac`
	if tool != "" {
		permissionFallback = `: "${motty_version:=version check failed}"`
	}
	// podman-docker prints its notice on stderr before every command. The
	// listing merges stderr into its rows, so let automatic discovery try
	// native Podman when the successful Docker probe carries that notice.
	onSuccess := "return 0"
	if tool == "" && dockerContext == "" {
		onSuccess = `{
case "${1##*/}:$motty_version" in
"docker:Emulate Docker CLI using podman."*) return 1 ;;
esac
return 0
}`
	}
	chain.WriteString(`motty_engine_answers() {
motty_version=$("$1" ` + versionArgs + ` 2>&1) && ` + onSuccess + `
` + permissionFallback + `
return 1
}
`)
	keyword := "if"
	checks := []func(engineCandidate) string{answers, installed}
	if tool != "" {
		checks = checks[:1]
		chain.WriteString("motty_version=\n")
	}
	for _, reach := range checks {
		for _, candidate := range engineCandidatesForContext(system, dockerContext) {
			if tool != "" && path.Base(candidate.program) != tool {
				continue
			}
			emit(&chain, keyword, reach(candidate), candidate.program)
			keyword = "elif"
		}
	}
	if tool != "" {
		chain.WriteString(`elif [ -n "$motty_version" ]; then printf '%s\n' "$motty_version"; exit 1; `)
	}
	// The marker must reach standard output: a command runner returns stdout
	// only, so a stderr marker would be lost and the missing CLI would surface
	// as a bare exit status instead.
	chain.WriteString("else printf 'motty-docker-missing\\n'; exit 127; fi")
	return chain.String()
}

// EncodedCommand survives both cmd.exe and PowerShell OpenSSH default shells.
// Callers pass only fixed scripts and already validated Docker arguments.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	data := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(data[i*2:], u)
	}
	return "powershell.exe -NoLogo -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(data)
}

const windowsCommandPrelude = `$ErrorActionPreference='Continue'
$ProgressPreference='SilentlyContinue'
[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding($false)
$OutputEncoding=[Console]::OutputEncoding
`

// windowsCandidatePrelude finds every Docker, Podman and nerdctl CLI a Windows
// server may have, in the order a command runs them.
func windowsCandidatePrelude(dockerContext string) string {
	names := "@('docker','podman','nerdctl')"
	podmanCheck := `
    $mottyPath=Join-Path $root 'RedHat\Podman\podman.exe'
    if (Test-Path -LiteralPath $mottyPath -PathType Leaf) { $mottyCandidates+=$mottyPath }`
	if dockerContext != "" {
		names = "@('docker')"
		podmanCheck = ""
	}
	return windowsCommandPrelude + `$mottyCandidates=@()
foreach ($name in ` + names + `) {
  $mottyFound=Get-Command ($name+'.exe') -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($mottyFound) { $mottyCandidates+=$mottyFound.Source }
}
foreach ($root in @($env:ProgramW6432,$env:ProgramFiles)) {
  if ($root) {
    $mottyPath=Join-Path $root 'Docker\Docker\resources\bin\docker.exe'
    if (Test-Path -LiteralPath $mottyPath -PathType Leaf) { $mottyCandidates+=$mottyPath }` + podmanCheck + `
  }
}
`
}

func windowsContainerPrelude(dockerContext string) string {
	return windowsToolPrelude(dockerContext, "")
}

func windowsToolPrelude(dockerContext, tool string) string {
	versionCall := "& $mottyCli version 2>&1"
	if dockerContext != "" && validName(dockerContext) {
		versionCall = "& $mottyCli --context " + dockerContext + " version 2>&1"
	}
	prelude := windowsCandidatePrelude(dockerContext)
	success := "$LASTEXITCODE -eq 0"
	if tool == "" {
		success += " -or $mottyOut -match 'permission denied'"
	}
	fallback := "if (!$docker) { $docker=$mottySilent }"
	if tool != "" {
		prelude += `$mottyCandidates=@($mottyCandidates | Where-Object { ((Split-Path -Leaf $_) -replace '\.exe$','') -eq '` + tool + `' })
`
		fallback = "if (!$docker -and $mottySilent) { [Console]::WriteLine($mottyOut); exit 1 }"
	}
	return prelude + `$docker=$null
$engine=$null
$mottySilent=$null
foreach ($mottyCli in $mottyCandidates) {
  if (!$mottySilent) { $mottySilent=$mottyCli }
  $mottyOut=(` + versionCall + ` | Out-String)
  if (` + success + `) { $docker=$mottyCli; break }
}
` + fallback + `
if ($docker) {
  $engine=(Split-Path -Leaf $docker) -replace '\.exe$',''
} else {
  [Console]::WriteLine('motty-docker-missing'); exit 127
}
`
}

// windowsEngineCommand runs args with the exact executable selected by
// ResolveEngine. The path is decoded as data so spaces and quotes are literal.
func windowsEngineCommand(program string, runtime Runtime, args string) string {
	pathData := base64.StdEncoding.EncodeToString([]byte(program))
	selectEngine := windowsCommandPrelude + `$docker=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + pathData + `'))
`
	if program == runtime.CLI() {
		// Preserve bare names accepted by resolveEngineProgram for older mocks.
		selectEngine = windowsCandidatePrelude("") + `$mottyEngine='` + program + `'
$docker=$mottyCandidates | Where-Object { ((Split-Path -Leaf $_) -replace '\.exe$','') -eq $mottyEngine } | Select-Object -First 1
`
	}
	return selectEngine + `if (!$docker -or !(Test-Path -LiteralPath $docker -PathType Leaf)) { [Console]::WriteLine('motty-docker-missing'); exit 127 }
& $docker ` + args + ` | ForEach-Object { [Console]::WriteLine([string]$_) }; exit $LASTEXITCODE`
}
