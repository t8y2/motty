package workbench

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEnterKeyChoiceIsSavedPerTerminalHost(t *testing.T) {
	for _, protocol := range []hostProtocol{protocolSSH, protocolTelnet, protocolSerial} {
		state := newTestState(t, testOptions(t))
		state.Click(hitAddHost)
		choice := state.hostProtocolChoiceLabel(protocol)
		t.Run(choice, func(t *testing.T) {
			clickHostChoice(t, state, choice)
			typeInto(state, hitDialogLabel, "Console")
			typeInto(state, hitDialogAddress, "console.example")
			state.Click(hitDialogAdvanced)
			clickHostChoice(t, state, "CRLF")
			state.Click(hitDialogSubmit)
			if state.modal == modalNewHost {
				t.Fatalf("host was not saved: %s", state.dialogError)
			}
			host := state.hosts[len(state.hosts)-1]
			transport := host.transport()
			raw, err := json.Marshal(transport)
			if err != nil || !strings.Contains(string(raw), `"enter_crlf":true`) {
				t.Fatalf("saved transport = %s, %v", raw, err)
			}
			var restored Host
			if !restored.applyTransport(transport) || !restored.EnterCRLF {
				t.Fatal("CRLF did not survive a transport round trip")
			}
			state.openEditHostID(host.ID)
			state.Click(hitDialogAdvanced)
			clickHostChoice(t, state, "CR")
			state.Click(hitDialogSubmit)
			raw, err = json.Marshal(state.hosts[len(state.hosts)-1].transport())
			if err != nil || strings.Contains(string(raw), "enter_crlf") {
				t.Fatalf("default CR should be omitted: %s, %v", raw, err)
			}
		})
	}
}
