package remotetools

import (
	"strings"
	"testing"
)

func TestContainerExecCommandQuotesScriptAndValidatesInputs(t *testing.T) {
	command, err := ContainerExecCommand(RuntimeDocker, "docker", "prod", "123456789abc", "ls -lA -- '/a b'")
	if err != nil {
		t.Fatalf("ContainerExecCommand: %v", err)
	}
	if !strings.HasPrefix(command, "exec /bin/sh -c '") {
		t.Fatalf("command is not wrapped in a POSIX shell: %q", command)
	}
	for _, want := range []string{
		"docker --context prod exec 123456789abc /bin/sh -c",
		"ls -lA -- ",
		"a b",
		" motty",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("command %q does not contain %q", command, want)
		}
	}
	if strings.Contains(command, " exec -i ") {
		t.Errorf("command without input attached stdin: %q", command)
	}

	inputCommand, err := ContainerExecCommandInput(RuntimePodman, "podman", "", "abcdef123456", "cat > /tmp/x")
	if err != nil {
		t.Fatalf("ContainerExecCommandInput: %v", err)
	}
	if !strings.Contains(inputCommand, "podman exec -i abcdef123456 /bin/sh -c") {
		t.Errorf("input command = %q", inputCommand)
	}
	if strings.Contains(inputCommand, "--context") {
		t.Errorf("empty context leaked into command: %q", inputCommand)
	}

	k8sCommand, err := ContainerExecCommand(RuntimeContainerdK8s, "/usr/local/bin/nerdctl", "", "123456789abc", "ls")
	if err != nil {
		t.Fatalf("ContainerExecCommand k8s: %v", err)
	}
	if !strings.Contains(k8sCommand, "/usr/local/bin/nerdctl --namespace k8s.io exec 123456789abc /bin/sh -c") {
		t.Errorf("k8s nerdctl command lacks its namespace: %q", k8sCommand)
	}
	if strings.Contains(command, "--namespace") {
		t.Errorf("Docker command gained a namespace: %q", command)
	}
}

func TestContainerExecCommandRejectsUnsafeValues(t *testing.T) {
	cases := []struct {
		name    string
		program string
		context string
		id      string
		script  string
	}{
		{"shell in id", "docker", "", "123456789abc; rm -rf /", "ls"},
		{"short id", "docker", "", "abc", "ls"},
		{"non hex id", "docker", "", "123456789xyz", "ls"},
		{"program not engine", "sh", "", "123456789abc", "ls"},
		{"program with shell", "docker;id", "", "123456789abc", "ls"},
		{"bad context", "docker", "prod;id", "123456789abc", "ls"},
		{"empty script", "docker", "", "123456789abc", ""},
		{"nul in script", "docker", "", "123456789abc", "ls\x00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ContainerExecCommand(RuntimeDocker, tc.program, tc.context, tc.id, tc.script); err == nil {
				t.Fatalf("ContainerExecCommand(%q, %q, %q, %q) succeeded", tc.program, tc.context, tc.id, tc.script)
			}
		})
	}
}

func TestResolvedEngine(t *testing.T) {
	program, runtime, dockerContext, ok := ResolvedEngine(&engineRunner{
		program:       "/usr/local/bin/docker",
		runtime:       RuntimePodman,
		dockerContext: "prod",
	})
	if !ok || program != "/usr/local/bin/docker" || runtime != RuntimePodman || dockerContext != "prod" {
		t.Fatalf("ResolvedEngine = %q, %v, %q, %v", program, runtime, dockerContext, ok)
	}
	if _, _, _, ok := ResolvedEngine(&systemRunner{system: "windows"}); ok {
		t.Fatal("Windows system runner should not build a POSIX container command")
	}
	if _, _, _, ok := ResolvedEngine(nil); ok {
		t.Fatal("nil runner resolved as an engine")
	}
}

func TestValidContainerFileID(t *testing.T) {
	if !ValidContainerFileID("123456789abc") || !ValidContainerFileID(strings.Repeat("a", 64)) {
		t.Fatal("valid container IDs were refused")
	}
	if ValidContainerFileID("../../etc/passwd") || ValidContainerFileID("123456789abc\n") {
		t.Fatal("invalid container IDs were accepted")
	}
}
