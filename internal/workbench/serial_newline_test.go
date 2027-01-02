package workbench

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"motty/internal/serial"
)

func TestSerialReceiveNewline(t *testing.T) {
	for _, tc := range []struct {
		name, settings, want string
		column               int
	}{
		{"default", `{"protocol":"serial","line":"115200"}`, "ab\nc\r\nd\r\n\n\re", 3},
		{"convert", `{"protocol":"serial","line":"115200","receive_crlf":true}`, "ab\r\nc\r\nd\r\n\r\n\re", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var transport savedTransport
			if err := json.Unmarshal([]byte(tc.settings), &transport); err != nil {
				t.Fatal(err)
			}
			host := Host{Label: "Console", Address: "/dev/ttyUSB0"}
			if !host.applyTransport(transport) {
				t.Fatal("invalid serial transport")
			}
			state := newTestState(t, testOptions(t))
			streams := &streamWorld{}
			streams.install(state)
			addStreamHost(state, host)
			openHost(state)
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("missing serial session")
			}
			waitUntil(t, state, "serial shell", func() bool { return session.term.shell != nil })
			file, err := os.CreateTemp(t.TempDir(), "serial")
			if err != nil {
				t.Fatal(err)
			}
			session.term.outputLog = terminalOutputLog{active: true, file: file}

			// Drain each read separately, including an idle pass between CR and LF.
			for i, chunk := range []string{"ab\nc", "\r\nd\r", "", "\n\n\re"} {
				streams.shells[0].say(chunk)
				state.pump(session)
				if got := session.term.screen.Cursor().X; i == 0 && got != tc.column {
					t.Errorf("column after ab\\nc = %d, want %d", got, tc.column)
				}
			}
			state.stopTerminalOutputLog(session.term)
			got, err := os.ReadFile(file.Name())
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("logged %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSerialReceiveNewlinePersistence(t *testing.T) {
	host := Host{Protocol: protocolSerial, Line: serial.Default}
	var state State
	state.hosts = []Host{host}
	previous, _ := state.snapshotHosts(nil)
	for _, enabled := range []bool{true, false} {
		var editor hostEditor
		editor.load(host)
		editor.receiveCRLF = enabled
		state.hosts[0] = editor.host(0)
		previous, _ = state.snapshotHosts(previous)
		data, err := json.Marshal(previous[0])
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(`"receive_crlf"`)) != enabled {
			t.Fatalf("receive_crlf enabled = %t, saved %s", enabled, data)
		}
		var saved savedHost
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		if !host.applyTransport(saved.savedTransport) {
			t.Fatal("invalid saved serial transport")
		}
		editor.load(host)
		if editor.receiveCRLF != enabled || editor.enterCRLF {
			t.Fatalf("restored receive = %t, enter = %t, want %t, false", editor.receiveCRLF, editor.enterCRLF, enabled)
		}
	}
}
