package workbench

import (
	"strings"
	"testing"
)

// An Eternal Terminal host is an SSH host that keeps every SSH field and gains
// the transport and etserver's port; it has no SSH server once connected.
func TestETTransportRoundTrip(t *testing.T) {
	host := Host{Protocol: protocolSSH, Terminal: terminalET, ETPort: 2200, Address: "example.test", User: "skyler", Port: 22}
	host.finish()
	saved := host.transport()
	if saved.Terminal != "et" || saved.ETPort != 2200 {
		t.Fatalf("saved = terminal %q port %d", saved.Terminal, saved.ETPort)
	}
	var restored Host
	if !restored.applyTransport(saved) {
		t.Fatal("applyTransport rejected an et record")
	}
	if !restored.et() || restored.ETPort != 2200 {
		t.Fatalf("restored et = %v, port %d", restored.et(), restored.ETPort)
	}
	if (&Session{host: restored}).hasServer() {
		t.Fatal("an Eternal Terminal session reports an SSH server")
	}

	// The default port is not written, and reads back as the default.
	host.ETPort = defaultETPort
	saved = host.transport()
	if saved.ETPort != 0 {
		t.Fatalf("default port saved as %d", saved.ETPort)
	}
	restored = Host{}
	restored.applyTransport(saved)
	if restored.ETPort != defaultETPort {
		t.Fatalf("restored port = %d", restored.ETPort)
	}
}

func TestETBootstrapCommand(t *testing.T) {
	first, err := etBootstrapCommand()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := etBootstrapCommand()
	if first == second {
		t.Fatal("two bootstraps used the same credentials")
	}
	// etterminal splits its input on '_' and reads the id and key before it.
	line := first[strings.Index(first, "echo '")+len("echo '") : strings.Index(first, "' |")]
	id, rest, _ := strings.Cut(line, "/")
	key, term, _ := strings.Cut(rest, "_")
	if !strings.HasPrefix(id, "XXX") || len(id) != 16 || len(key) != 32 || term != etTerm || strings.Contains(term, "_") {
		t.Fatalf("bootstrap line = %q", line)
	}
}

func TestETCredentialLine(t *testing.T) {
	const id, key = "abcdefghijklmnop", "0123456789ABCDEFGHIJKLMNOPQRSTUV"
	for name, output := range map[string]string{
		"bare":   "IDPASSKEY:" + id + "/" + key + "\n",
		"banner": "Welcome to host\r\nlast login\r\nIDPASSKEY:" + id + "/" + key + "\r\n",
	} {
		match := etCredentialLine.FindStringSubmatch(output)
		if match == nil || match[1] != id || match[2] != key {
			t.Errorf("%s: match = %v", name, match)
		}
	}
	for name, output := range map[string]string{
		"short key":    "IDPASSKEY:" + id + "/short\n",
		"trailing":     "IDPASSKEY:" + id + "/" + key + "extra\n",
		"no marker":    id + "/" + key,
		"bad id chars": "IDPASSKEY:abcdefghijklmno-/" + key + "\n",
	} {
		if match := etCredentialLine.FindStringSubmatch(output); match != nil {
			t.Errorf("%s: matched %v", name, match)
		}
	}
}
