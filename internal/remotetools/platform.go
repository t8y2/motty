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

type systemRunner struct {
	Runner
	system string
}

func runnerSystem(runner Runner) string {
	if r, ok := runner.(*systemRunner); ok {
		return r.system
	}
	return ""
}

func (r *systemRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	args, isEngine := strings.CutPrefix(command, "docker ")
	if command == runtimeProbeCommand {
		args, isEngine = "", true
	}
	if isEngine {
		probe := command == runtimeProbeCommand
		switch r.system {
		case "windows":
			invoke := "& $docker " + args + " | ForEach-Object { [Console]::WriteLine([string]$_) }; exit $LASTEXITCODE"
			if probe {
				invoke = "[Console]::WriteLine($engine); exit 0"
			}
			command = encodePowerShell(windowsContainerPrelude + "\n" + invoke)
		default:
			command = unixContainerCommand(r.system, args, probe)
		}
	}
	return r.Runner.RunCommand(ctx, command, limit)
}

// unixContainerCommand runs args with the engine the server can actually use.
// The engines are tried in order, Docker then Podman, each by name on PATH and
// then at the places a login shell over SSH often lacks (Homebrew and the
// Docker Desktop bundle on macOS). A CLI counts when its engine answers
// `version`: one that is installed but reaches no engine, such as the Docker a
// WSL distribution inherits from Docker Desktop on Windows while Podman runs
// inside the distribution, is skipped for a later one that works. When none
// works, the first installed one runs, so its own message is what the user
// reads. A socket that refuses the login user counts as answering, so Docker
// still comes first when both are installed and the tools can offer sudo.
// A probe prints the engine's name instead of running it.
func unixContainerCommand(system, args string, probe bool) string {
	type engine struct {
		name  string
		paths []string
	}
	engines := []engine{{"docker", []string{"/usr/local/bin/docker"}}, {"podman", []string{"/usr/local/bin/podman"}}}
	if system == "darwin" {
		engines[0].paths = append(engines[0].paths, "/opt/homebrew/bin/docker", "/Applications/Docker.app/Contents/Resources/bin/docker")
		engines[1].paths = append(engines[1].paths, "/opt/homebrew/bin/podman")
	}
	// A candidate is a CLI, reached by its name on PATH or by its path, with
	// the condition under which it is installed.
	type candidate struct{ condition, program string }
	var candidates []candidate
	for _, e := range engines {
		candidates = append(candidates, candidate{"command -v " + e.name + " >/dev/null 2>&1", e.name})
		for _, path := range e.paths {
			candidates = append(candidates, candidate{"[ -x " + path + " ]", path})
		}
	}
	// A candidate whose engine answers version, or whose socket refuses the
	// login user, is one the server can use.
	answers := func(c candidate) string {
		return c.condition + " && { " + c.program + " version >/dev/null 2>&1 || case \"$(" + c.program +
			" version 2>&1)\" in *\"permission denied\"*) true;; *) false;; esac; }"
	}
	installed := func(c candidate) string { return c.condition }
	emit := func(chain *strings.Builder, keyword, condition, program string) {
		chain.WriteString(keyword + " " + condition + "; then ")
		if probe {
			chain.WriteString("printf '" + path.Base(program) + "\\n'; ")
		} else {
			chain.WriteString(program + " " + args + "; ")
		}
	}
	var chain strings.Builder
	keyword := "if"
	for _, reach := range []func(candidate) string{answers, installed} {
		for _, c := range candidates {
			emit(&chain, keyword, reach(c), c.program)
			keyword = "elif"
		}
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

const windowsContainerPrelude = `$ErrorActionPreference='Continue'
$ProgressPreference='SilentlyContinue'
[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding($false)
$OutputEncoding=[Console]::OutputEncoding
$mottyCandidates=@()
foreach ($name in @('docker','podman')) {
  $mottyFound=Get-Command ($name+'.exe') -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($mottyFound) { $mottyCandidates+=$mottyFound.Source }
}
foreach ($root in @($env:ProgramW6432,$env:ProgramFiles)) {
  if ($root) {
    $mottyPath=Join-Path $root 'Docker\Docker\resources\bin\docker.exe'
    if (Test-Path -LiteralPath $mottyPath -PathType Leaf) { $mottyCandidates+=$mottyPath }
    $mottyPath=Join-Path $root 'RedHat\Podman\podman.exe'
    if (Test-Path -LiteralPath $mottyPath -PathType Leaf) { $mottyCandidates+=$mottyPath }
  }
}
$docker=$null
$engine=$null
$mottySilent=$null
foreach ($mottyCli in $mottyCandidates) {
  if (!$mottySilent) { $mottySilent=$mottyCli }
  $mottyOut=(& $mottyCli version 2>&1 | Out-String)
  if ($LASTEXITCODE -eq 0 -or $mottyOut -match 'permission denied') { $docker=$mottyCli; break }
}
if (!$docker) { $docker=$mottySilent }
if ($docker) {
  $engine=(Split-Path -Leaf $docker) -replace '\.exe$',''
} else {
  [Console]::WriteLine('motty-docker-missing'); exit 127
}
`
