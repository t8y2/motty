package workbench

import (
	"reflect"
	"testing"
)

func TestParseLocalTerminalLaunchCommand(t *testing.T) {
	command := `echo "hello world" && FOO=1 env`
	request, ok := ParseLocalTerminalLaunch([]string{"--reuse-window", "--local-shell=/bin/zsh", "--dir", "project", "--command", command})
	if !ok {
		t.Fatal("a local launch with a command was not recognized")
	}
	if request.Shell != "/bin/zsh" || !request.ReuseWindow || request.Command != command {
		t.Fatalf("request = %+v", request)
	}
	if request.Directory == "" {
		t.Fatal("the directory was not resolved")
	}
	roundTrip, ok := ParseLocalTerminalLaunch(request.Arguments())
	if !ok || !reflect.DeepEqual(roundTrip, request) {
		t.Fatalf("round trip = %+v, %v; want %+v", roundTrip, ok, request)
	}

	alone, ok := ParseLocalTerminalLaunch([]string{"--command=" + command})
	if !ok || alone.Command != command || alone.Shell != "" || alone.Directory != "" || alone.ReuseWindow {
		t.Fatalf("a command by itself = %+v, %v", alone, ok)
	}
}

func TestParseLocalTerminalLaunchRejectsInvalidCommands(t *testing.T) {
	for _, args := range [][]string{
		{"--command"},
		{"--command="},
		{"--command", "   "},
		{"--command", "--dir", "/tmp"},
		{"--command", "echo one", "--command", "echo two"},
		{"--command", "echo one\necho two"},
		{"--command", "echo \x1b[31m"},
	} {
		if request, ok := ParseLocalTerminalLaunch(args); ok {
			t.Errorf("%q parsed as %+v, want rejection", args, request)
		}
	}
}
