package workbench

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseTerminalMiddleClickMigratesLegacyAndRejectsUnknownValues(t *testing.T) {
	tests := []struct {
		value    string
		legacy   bool
		expected terminalMiddleClickAction
	}{
		{value: "paste", legacy: true, expected: terminalMiddleClickPaste},
		{value: "menu", legacy: true, expected: terminalMiddleClickMenu},
		{value: "off", legacy: false, expected: terminalMiddleClickOff},
		{value: "", legacy: true, expected: terminalMiddleClickOff},
		{value: "", legacy: false, expected: terminalMiddleClickPaste},
		{value: "broken", legacy: true, expected: terminalMiddleClickPaste},
	}
	for _, test := range tests {
		if got := parseTerminalMiddleClick(test.value, test.legacy); got != test.expected {
			t.Errorf("parseTerminalMiddleClick(%q, %v) = %q, want %q", test.value, test.legacy, got, test.expected)
		}
	}
}

func TestTerminalMiddleClickSnapshotWritesOnlyTheNewExplicitSetting(t *testing.T) {
	for _, test := range []struct {
		action terminalMiddleClickAction
		legacy bool
	}{
		{terminalMiddleClickPaste, false},
		{terminalMiddleClickMenu, true},
		{terminalMiddleClickOff, true},
	} {
		state := &State{terminalMiddleClick: test.action}
		snapshot := state.snapshot()
		if snapshot.TerminalMiddleClick != test.action || snapshot.TerminalMiddleClickPasteOff != test.legacy {
			t.Fatalf("snapshot %q = new %q legacy %v, want new %q legacy %v", test.action, snapshot.TerminalMiddleClick, snapshot.TerminalMiddleClickPasteOff, test.action, test.legacy)
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) == "" || !strings.Contains(string(data), "terminal_middle_click") {
			t.Fatalf("snapshot JSON omitted middle-click keys: %s", data)
		}
	}
}
