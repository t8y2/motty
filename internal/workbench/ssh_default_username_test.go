//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

func TestDefaultSSHUsernameSettingPersistsAndResets(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	config := state.WindowConfig(app.Config{
		Width: 1280, Height: 1280, Tree: Tree(), Paint: state.Paint,
		OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
	})
	config.TextMenu = nil // Use the page's edit menu, as on Linux.
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	label := state.messages.SettingsDefaultSSHUsername
	if err := view.ClickLabel(label); err != nil {
		t.Fatal(err)
	}
	if focused := view.Snapshot().Focused; focused != hitSettingsSSHDefaultUsername {
		t.Fatalf("focus = %s, want the default username field", tree.Text(focused))
	}
	if err := view.Compose("draft"); err != nil {
		t.Fatal(err)
	}
	if state.defaultSSHUsername != "" {
		t.Fatal("uncommitted composition set the default username")
	}
	if err := view.Type(" deploy "); err != nil {
		t.Fatal(err)
	}
	if got := state.defaultSSHUsername; got != "deploy" {
		t.Fatalf("typed default username = %q, want deploy", got)
	}
	editMenu := func(item string) {
		t.Helper()
		if err := view.RightClickLabel(label); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(item); err != nil {
			t.Fatal(err)
		}
	}
	editMenu("Select All")
	editMenu("Cut")
	if got := state.defaultSSHUsername; got != "" {
		t.Fatalf("default username after Cut = %q, want empty", got)
	}
	editMenu("Paste")
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	reopened := newTestState(t, options)
	if got := reopened.sshUsernameField.Text(); got != "deploy" {
		t.Fatalf("reopened setting = %q, want deploy", got)
	}
	reopened.Click(hitAddHost)
	_, texts := paintedTexts(reopened)
	if hint := fmt.Sprintf(reopened.messages.FieldUserDefaultFmt, "deploy"); !contains(texts, hint) {
		t.Fatalf("new host form did not show %q", hint)
	}
	reopened.closeModal()
	reopened.restoreSettingsDefaults(settingsConnection)
	if got := reopened.sshUsernameField.Text(); got != "" {
		t.Fatalf("restoring Connection defaults left username %q", got)
	}
	reopened.Click(hitAddHost)
	if got := reopened.hostSSHUserHint(); got != reopened.hostSystemUserHint() {
		t.Fatalf("after reset the new host shows %q", got)
	}
}

func TestDefaultSSHUsernameAppliesToNewHostsAndTestConnection(t *testing.T) {
	for _, tt := range []struct {
		name       string
		parsedUser bool
		credential *credential
		wantSaved  string
		wantLogin  string
	}{
		{name: "default", wantSaved: "deploy", wantLogin: "deploy"},
		{name: "explicit user in target", parsedUser: true, wantSaved: "alice", wantLogin: "alice"},
		{name: "named credential", credential: &credential{ID: "saved", User: "ops"}, wantLogin: "ops"},
		{name: "password-only credential", credential: &credential{ID: "saved"}, wantSaved: "deploy", wantLogin: "deploy"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dialer, options := newWorld(t)
			state := newTestState(t, options)
			state.defaultSSHUsername = "deploy"
			if tt.parsedUser {
				state.openNewHostFromTarget("alice@new.example.com")
			} else {
				state.Click(hitAddHost)
				typeInto(state, hitDialogAddress, "new.example.com")
			}
			if tt.credential != nil {
				state.credentials = []credential{*tt.credential}
				state.editor.auth = authPassword
				state.editor.credential = tt.credential.ID
			}

			state.Click(hitDialogTest)
			if len(dialer.configs) != 1 || dialer.configs[0].User != tt.wantLogin {
				t.Fatalf("Test Connection did not dial as %q: %+v", tt.wantLogin, dialer.configs)
			}
			state.Click(hitDialogSubmit)
			host, ok := state.selectedHost()
			if !ok || host.Address != "new.example.com" || host.User != tt.wantSaved {
				t.Fatalf("saved host: ok=%v, address=%q, user=%q, form error=%q", ok, host.Address, host.User, state.dialogError)
			}
		})
	}
}

func TestDefaultSSHUsernamePreservesOtherHostForms(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.defaultSSHUsername = "deploy"
	state.Click(hitAddHost)
	state.editor.setProtocol(protocolRDP)
	if name := state.newSSHHostDefaultUser(); name != "" {
		t.Fatalf("RDP inherited SSH username %q", name)
	}

	host := state.hosts[0]
	for _, open := range []func(uint32){state.openEditHostID, state.openCopyHostID} {
		open(host.ID)
		if name := state.newSSHHostDefaultUser(); name != "" {
			t.Fatalf("existing host form inherited SSH username %q", name)
		}
	}
}
