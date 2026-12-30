package workbench

import (
	"encoding/json"
	"testing"

	"motty/internal/term"
)

func TestHostDeleteKeysSurviveSavedTransport(t *testing.T) {
	for _, tt := range []struct {
		name  string
		data  string
		want  term.DeleteKeys
		erase byte
	}{
		{"old SSH defaults", "{}", term.DeleteKeys{}, term.DeleteByte},
		{"old SSH Ctrl+H", "{\"backspace\":\"ctrl-h\"}", term.DeleteKeys{Backspace: term.DeleteSequenceCtrlH}, term.CtrlHByte},
		{"SSH VT220 Backspace", "{\"backspace\":\"vt220\",\"delete_key\":\"ctrl-h\"}", term.DeleteKeys{Backspace: term.DeleteSequenceVT220, Delete: term.DeleteSequenceCtrlH}, term.DeleteByte},
		{"Telnet DEL for Delete", "{\"protocol\":\"telnet\",\"delete_key\":\"del\"}", term.DeleteKeys{Delete: term.DeleteSequenceDEL}, term.DeleteByte},
		{"serial custom keys", "{\"protocol\":\"serial\",\"line\":\"9600 8N1\",\"backspace\":\"vt220\",\"delete_key\":\"del\"}", term.DeleteKeys{Backspace: term.DeleteSequenceVT220, Delete: term.DeleteSequenceDEL}, term.DeleteByte},
		{"unknown mappings", "{\"backspace\":\"other\",\"delete_key\":\"other\"}", term.DeleteKeys{}, term.DeleteByte},
		{"mosh uses defaults", "{\"terminal\":\"mosh\",\"backspace\":\"ctrl-h\",\"delete_key\":\"del\"}", term.DeleteKeys{}, term.DeleteByte},
		{"Eternal Terminal uses defaults", "{\"terminal\":\"et\",\"backspace\":\"ctrl-h\",\"delete_key\":\"del\"}", term.DeleteKeys{}, term.DeleteByte},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var saved savedTransport
			if err := json.Unmarshal([]byte(tt.data), &saved); err != nil {
				t.Fatal(err)
			}
			var host, reopened Host
			if !host.applyTransport(saved) || !reopened.applyTransport(host.transport()) {
				t.Fatal("host transport could not be restored")
			}
			if host.DeleteKeys != tt.want || reopened.DeleteKeys != tt.want {
				t.Fatalf("restored mappings: %v, reopened mappings: %v, want %v", host.DeleteKeys, reopened.DeleteKeys, tt.want)
			}
			if got := reopened.DeleteKeys.EraseByte(); got != tt.erase {
				t.Fatalf("erase byte = %d, want %d", got, tt.erase)
			}
		})
	}
}
