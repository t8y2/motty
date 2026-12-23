package workbench

import (
	"slices"
	"testing"

	"motty/internal/sshconn"
)

func TestSSHContainerToolRoundTrip(t *testing.T) {
	for _, tool := range []string{"", "docker", "podman", "nerdctl", "crictl"} {
		host := Host{Protocol: protocolSSH, ContainerTool: tool, Address: "example.org", Port: 22}
		var editor hostEditor
		editor.load(host)
		var restored Host
		if !restored.applyTransport(editor.host(1).transport()) || restored.ContainerTool != tool {
			t.Fatalf("%q restored as %q", tool, restored.ContainerTool)
		}
		editor.reset()
		if editor.containerTool != "" {
			t.Fatal("tool carried over to new host")
		}
	}
}

func TestHostContainerToolsBySystem(t *testing.T) {
	if !slices.Equal(hostContainerTools(sshconn.SystemWindows), []string{"", "docker", "podman", "nerdctl"}) {
		t.Fatal("unexpected Windows tools")
	}
	if !slices.Equal(hostContainerTools(sshconn.SystemUnknown), []string{"", "docker", "podman", "nerdctl", "crictl"}) {
		t.Fatal("new hosts must offer all tools")
	}
}
