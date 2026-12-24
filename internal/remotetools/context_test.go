package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseContexts(t *testing.T) {
	output := "" +
		"default|true|unix:///var/run/docker.sock|Current DOCKER_HOST based configuration\n" +
		"orbstack|false|unix:///Users/me/.orbstack/run/docker.sock|OrbStack | local\n" +
		"colima|*|unix:///Users/me/.colima/default/docker.sock|\n" +
		"bad name|false|unix:///tmp/bad.sock|ignored\n" +
		"incomplete\n"

	got := ParseContexts([]byte(output))
	if len(got) != 3 {
		t.Fatalf("ParseContexts len = %d, want 3: %+v", len(got), got)
	}
	if got[0].Name != "default" || !got[0].Current || got[0].Endpoint != "unix:///var/run/docker.sock" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].Name != "orbstack" || got[1].Current || got[1].Description != "OrbStack | local" {
		t.Fatalf("got[1] = %+v", got[1])
	}
	if got[2].Name != "colima" || !got[2].Current {
		t.Fatalf("got[2] = %+v", got[2])
	}
}

func TestContextsCommandAndErrors(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "default|true|unix:///var/run/docker.sock|\norbstack|false|unix:///tmp/orb.sock|\n"},
	}}
	list, err := Contexts(context.Background(), runner)
	if err != nil || len(list) != 2 {
		t.Fatalf("Contexts = %+v, %v", list, err)
	}
	if runner.commands[0] != contextListCommand {
		t.Fatalf("command = %q, want %q", runner.commands[0], contextListCommand)
	}

	missing := &scriptedRunner{results: []scriptedResult{
		{output: "sh: 1: docker: not found", err: errors.New("exit status 127")},
	}}
	if _, err := Contexts(context.Background(), missing); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing err = %v, want ErrNoContainerRuntime", err)
	}
}

func TestForContextWithSystemAndResolveEngine(t *testing.T) {
	// Use scriptedRunner to capture every exact wrapped command.
	rec := &scriptedRunner{results: []scriptedResult{
		{output: "docker\n"},
		{output: ""},
		{output: ""},
		{output: ""},
	}}
	sys := ForContext(ForSystem(rec, "linux"), "orbstack")
	resolved, runtime, err := ResolveEngine(context.Background(), sys)
	if err != nil || runtime != RuntimeDocker {
		t.Fatalf("ResolveEngine = %v, %v", runtime, err)
	}
	if _, err := resolved.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := resolved.RunCommand(context.Background(), contextListCommand, 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := resolved.RunCommand(context.Background(), "ps -e", 1024); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(rec.commands[1], "docker --context orbstack ps -a") {
		t.Fatalf("docker ps command = %q, want --context orbstack", rec.commands[1])
	}
	if strings.Contains(rec.commands[2], "--context orbstack") {
		t.Fatalf("docker context ls should not carry --context: %q", rec.commands[2])
	}
	if strings.Contains(rec.commands[3], "--context orbstack") {
		t.Fatalf("non-docker command should not carry --context: %q", rec.commands[3])
	}
}

func TestForContextSkipsPodmanAndInvalidNames(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: "podman\n"},
		{output: ""},
	}}
	sys := ForContext(ForSystem(rec, "linux"), "orbstack")
	resolved, runtime, err := ResolveEngine(context.Background(), sys)
	if err != nil || runtime != RuntimePodman {
		t.Fatalf("ResolveEngine = %v, %v", runtime, err)
	}
	if _, err := resolved.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.commands[1], "--context") {
		t.Fatalf("podman command should not carry --context: %q", rec.commands[1])
	}

	plain := &scriptedRunner{results: []scriptedResult{{output: ""}}}
	if ForContext(plain, "bad name") != plain {
		t.Fatal("invalid context name should return runner unchanged")
	}
	if ForContext(plain, "") != plain {
		t.Fatal("empty context name should return runner unchanged")
	}
}

func TestForContextSkipsNerdctl(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: "nerdctl\n"},
		{output: ""},
	}}
	sys := ForContext(ForSystem(rec, "linux"), "orbstack")
	resolved, runtime, err := ResolveEngine(context.Background(), sys)
	if err != nil || runtime != RuntimeContainerd {
		t.Fatalf("ResolveEngine = %v, %v", runtime, err)
	}
	if _, err := resolved.RunCommand(context.Background(), "docker ps -a", 1024); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.commands[1], "--context") || !strings.Contains(rec.commands[1], "nerdctl ps -a") {
		t.Fatalf("nerdctl command should not carry a Docker context: %q", rec.commands[1])
	}
	if got := ForContext(resolved, "orbstack"); got != resolved {
		t.Fatal("a Docker context should not wrap a nerdctl runner")
	}
}

func TestCommandWithContext(t *testing.T) {
	cases := []struct {
		runtime Runtime
		cmd     string
		ctx     string
		want    string
	}{
		{RuntimeDocker, "docker logs -f --tail 200 web", "orbstack", "docker --context orbstack logs -f --tail 200 web"},
		{RuntimeDocker, "docker exec -it abc sh", "colima", "docker --context colima exec -it abc sh"},
		{RuntimeDocker, "/usr/local/bin/docker exec -it abc sh", "colima", "/usr/local/bin/docker --context colima exec -it abc sh"},
		{RuntimeDocker, "/opt/homebrew/bin/docker exec -it abc sh", "orbstack", "/opt/homebrew/bin/docker --context orbstack exec -it abc sh"},
		{RuntimeDocker, "/usr/local/bin/docker --context already exec -it abc sh", "colima", "/usr/local/bin/docker --context already exec -it abc sh"},
		{RuntimeDocker, "/usr/local/bin/podman exec -it abc sh", "colima", "/usr/local/bin/podman exec -it abc sh"},
		{RuntimeDocker, "docker pull nginx:latest", "", "docker pull nginx:latest"},
		{RuntimeDocker, "docker pull nginx:latest", "bad;ctx", "docker pull nginx:latest"},
		{RuntimeDocker, "docker --context already ps", "orbstack", "docker --context already ps"},
		{RuntimePodman, "docker logs -f web", "orbstack", "docker logs -f web"},
		{RuntimeContainerd, "docker logs -f web", "orbstack", "docker logs -f web"},
	}
	for _, tc := range cases {
		if got := CommandWithContext(tc.runtime, tc.cmd, tc.ctx); got != tc.want {
			t.Fatalf("CommandWithContext(%v, %q, %q) = %q, want %q", tc.runtime, tc.cmd, tc.ctx, got, tc.want)
		}
	}
}

func TestResolveEngineProbeScopesToDockerContext(t *testing.T) {
	unixRec := &scriptedRunner{results: []scriptedResult{{output: "docker\n"}}}
	if _, _, err := ResolveEngine(context.Background(), ForContext(ForSystem(unixRec, "linux"), "orbstack")); err != nil {
		t.Fatal(err)
	}
	probe := unixRec.commands[0]
	if !strings.Contains(probe, "--context orbstack version") {
		t.Fatalf("unix probe did not scope version to context: %q", probe)
	}
	if strings.Contains(probe, "podman") {
		t.Fatalf("unix probe with explicit Docker context should not fall back to podman: %q", probe)
	}

	winRec := &scriptedRunner{results: []scriptedResult{{output: "docker\n"}}}
	if _, _, err := ResolveEngine(context.Background(), ForContext(ForSystem(winRec, "windows"), "orbstack")); err != nil {
		t.Fatal(err)
	}
	winProbe := winRec.commands[0]
	if !strings.Contains(winProbe, "powershell.exe") {
		t.Fatalf("expected encoded powershell command: %q", winProbe)
	}
	prelude := windowsContainerPrelude("orbstack")
	if !strings.Contains(prelude, "--context orbstack version") || strings.Contains(prelude, "podman") {
		t.Fatalf("windows prelude did not scope to Docker context: %q", prelude)
	}
}
