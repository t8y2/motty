package workbench

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestDefaultSSHPortSettingPrefillsNewHosts(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	id := hitSettingsSSHDefaultPort
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 1800}
	state.Paint(&canvas, size)
	if field, ok := hitByID(&canvas, id); !ok || field.Label == "" || !field.Focusable {
		t.Fatal("connection settings lacks a labeled, focusable SSH port field")
	}
	for _, value := range []string{"2222", "0", "65536"} {
		state.Click(id)
		state.Paint(&canvas, size)
		input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: id})
		if input == nil {
			t.Fatal("SSH port field has no editor")
		}
		input.Editor.Insert(value)
		state.Key(gfx.KeyEvent{Target: id, Key: gfx.KeyEnter})
		if value != "2222" && state.status != state.messages.ErrPortInvalid {
			t.Fatalf("invalid port %s did not show the valid range", value)
		}
	}
	state = newTestState(t, options)
	state.Click(hitAddHost)
	if got := state.editor.value(fieldPort); got != "2222" {
		t.Fatalf("new SSH host after restart has port %s, want 2222", got)
	}
	state.editor.setProtocol(protocolRDP)
	if got := state.editor.value(fieldPort); got != "3389" {
		t.Fatalf("new RDP host has port %s", got)
	}
	state.editor.setProtocol(protocolSSH)
	if got := state.editor.value(fieldPort); got != "2222" {
		t.Fatalf("switching back to SSH filled in %s", got)
	}
	state.editor.port = text.Editor{}
	if got, ok := state.editor.portNumber(); !ok || got != 2222 {
		t.Fatalf("blank new SSH host port resolved to %d, valid %v", got, ok)
	}
	state.editor.port.Insert("2244")
	state.editor.setProtocol(protocolTelnet)
	if got := state.editor.value(fieldPort); got != "2244" {
		t.Fatalf("switching protocols overwrote the typed port with %s", got)
	}
	host := state.hosts[0]
	for _, open := range []func(uint32){state.openEditHostID, state.openCopyHostID} {
		open(host.ID)
		if got := state.editor.value(fieldPort); got != strconv.Itoa(int(host.Port)) {
			t.Fatalf("opening an existing host changed port %d to %s", host.Port, got)
		}
	}
	state.restoreSettingsDefaults(settingsConnection)
	state.openHostDialog()
	if got := state.editor.value(fieldPort); got != "22" {
		t.Fatalf("restoring connection defaults left new SSH hosts at %s", got)
	}
}

func TestDefaultSSHPortReadsOlderAndOutOfRangeSettings(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, tc := range []struct{ saved, want string }{
		{`{}`, "22"}, {`{"default_ssh_port":-1}`, "22"}, {`{"default_ssh_port":65536}`, "22"},
		{`{"default_ssh_port":1}`, "1"}, {`{"default_ssh_port":65535}`, "65535"},
	} {
		var saved savedState
		if err := json.Unmarshal([]byte(tc.saved), &saved); err != nil {
			t.Fatal(err)
		}
		state.restoreShared(saved)
		state.openHostDialog()
		if got := state.editor.value(fieldPort); got != tc.want {
			t.Errorf("with %s the new host port is %s, want %s", tc.saved, got, tc.want)
		}
	}
}
