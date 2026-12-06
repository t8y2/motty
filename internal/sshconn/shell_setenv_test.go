package sshconn

import (
	"strings"
	"testing"
)

func TestShellRequestsExplicitSetEnvBeforeStarting(t *testing.T) {
	for _, banner := range []string{"SSH-2.0-OpenSSH_9.6", "SSH-2.0-custom-gateway"} {
		t.Run(banner, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.version, server.password, server.shell = banner, "secret", echoShell
				server.rejectEnv = "DECLINED"
			})
			h := connect(t, server)
			values := map[string]string{"ROUTE": "$(literal) a=b", "EMPTY": "", "LANG": "custom", "TERM": "vt100", "DECLINED": "value"}
			w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, SetEnv: values})
			w.until("shell greeting", func(output string) bool { return strings.Contains(output, "welcome") })
			term, _, _, got, _ := fakeShellState(server)
			if term != "vt100" {
				t.Errorf("PTY terminal = %q, want vt100", term)
			}
			for key, want := range values {
				if key == "DECLINED" {
					continue
				}
				if val, ok := got[key]; !ok || val != want {
					t.Errorf("%s = %q, present %t", key, val, ok)
				}
			}
			if _, present := got["DECLINED"]; present {
				t.Fatal("server accepted a declined variable")
			}
			if banner == "SSH-2.0-custom-gateway" && len(got) != len(values)-1 {
				t.Fatal("gateway received unconfigured variables")
			}
		})
	}
}
