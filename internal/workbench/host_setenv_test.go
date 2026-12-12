package workbench

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestHostSetEnvRoundTrip(t *testing.T) {
	var stored savedTransport
	if err := json.Unmarshal([]byte(`{"protocol":"ssh","set_env":"ROUTE=staging"}`), &stored); err != nil {
		t.Fatal(err)
	}
	var host Host
	if !host.applyTransport(stored) {
		t.Fatal("failed to restore SSH profile")
	}
	data, err := json.Marshal(host.transport())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["set_env"] != "ROUTE=staging" {
		t.Fatal("SSH environment was lost on save")
	}
}

func TestInvalidHostSetEnvPreservedAndEditable(t *testing.T) {
	for _, raw := range []string{"GOOD=one\nnot-an-assignment", "A=one\nA=two"} {
		t.Run(raw, func(t *testing.T) {
			entry := savedHost{ID: "h1", Label: "host", Address: "example.com", Port: 22,
				savedTransport: savedTransport{Protocol: "ssh", SetEnv: raw}}
			hosts, _ := decodeHosts([]savedHost{entry}, nil, 1)
			if len(hosts) != 1 || hosts[0].SetEnv != raw {
				t.Fatalf("restored hosts = %+v", hosts)
			}
			data, err := json.Marshal(hosts[0].transport())
			if err != nil {
				t.Fatal(err)
			}
			var saved savedTransport
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.SetEnv != raw {
				t.Fatalf("saved assignments = %q, want %q", saved.SetEnv, raw)
			}
			state, _, _, _ := liveSession(t)
			var editor hostEditor
			editor.load(hosts[0])
			if got := editor.setEnv.String(); got != raw {
				t.Fatalf("editor assignments = %q, want %q", got, raw)
			}
			if got := editor.validate(nil, 0, state.messages); got != state.messages.Tools.ErrSetEnv {
				t.Fatalf("validation error = %q", got)
			}
		})
	}
}

func TestInvalidHostSetEnvDoesNotOpenShell(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "dedicated", true: "shared"}[shared], func(t *testing.T) {
			state, _, fake, shell := liveSession(t)
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("missing session")
			}
			shell.Close()
			session.term.shell = nil
			session.host.SetEnv = "GOOD=one\ninvalid"
			session.shared = shared
			fake.mu.Lock()
			before := len(fake.configs)
			fake.mu.Unlock()
			state.openShell(session)
			fake.mu.Lock()
			after := len(fake.configs)
			fake.mu.Unlock()
			if before != after || !session.shellFailed || session.err == nil || session.err.Error() != state.messages.Tools.ErrSetEnv {
				t.Fatalf("shell requests %d -> %d, failed=%t, error=%v", before, after, session.shellFailed, session.err)
			}
		})
	}
}

func TestHostSetEnvEditorAndShell(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.openEditHostID(session.host.ID)
	state.editor.advancedOpen = true
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 1800})
	if state.EditorFor(hitDialogSetEnv) == nil {
		t.Fatal("missing SSH environment editor")
	}
	typeInto(state, hitDialogSetEnv, "bad name=value")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError == "" {
		t.Fatal("malformed entry saved")
	}
	state.editor.setEnv = text.Editor{}
	raw := "ROUTE= a=b $(literal) \nEMPTY=\nLANG=custom"
	typeInto(state, hitDialogSetEnv, raw)
	if r := state.Key(gfx.KeyEvent{Target: hitDialogSetEnv, Key: gfx.KeyEnter}); r.Handled || state.modal != modalNewHost {
		t.Fatal("Enter submitted a multiline field")
	}
	state.Click(hitDialogSubmit)
	if state.modal == modalNewHost {
		t.Fatalf("submit: %q", state.dialogError)
	}
	reloaded := newTestState(t, state.options)
	saved := hostByLabel(t, reloaded, session.host.Label)
	reloaded.openEditHostID(saved.ID)
	if got := reloaded.editor.setEnv.String(); got != raw {
		t.Fatalf("reloaded assignments %q", got)
	}
	reloaded.Click(hitDialogCancel)
	reloaded.Click(hitAddHost)
	if got := reloaded.editor.setEnv.String(); got != "" {
		t.Fatalf("new host inherited the previous environment: %q", got)
	}
	if session.reusePolicy == reusePolicyFor(saved) {
		t.Fatal("edited SetEnv would reuse a shell opened with the previous environment")
	}
	session.host = saved
	session.term.shell.Close()
	session.term.shell = nil
	state.openShell(session)
	fake.mu.Lock()
	config := fake.configs[len(fake.configs)-1]
	fake.mu.Unlock()
	if !maps.Equal(config.SetEnv, map[string]string{"ROUTE": " a=b $(literal) ", "EMPTY": "", "LANG": "custom"}) {
		t.Fatalf("shell environment %v", config.SetEnv)
	}
}

func TestSetEnvAssignmentSyntax(t *testing.T) {
	for _, raw := range []string{"=empty-name", "1BAD=value", "MISSING", "A=one\nA=two", "A=b\x00c"} {
		if _, ok := parseHostSetEnv(raw); ok {
			t.Errorf("accepted malformed entry %q", raw)
		}
	}
	got, ok := parseHostSetEnv("_A1=1\r\n\r\nB=\t =2")
	if !ok || !maps.Equal(got, map[string]string{"_A1": "1", "B": "\t =2"}) {
		t.Errorf("CRLF input produced %v, %t", got, ok)
	}
}
