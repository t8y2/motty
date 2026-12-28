package workbench

import (
	"motty/internal/sshconn"
	"testing"
)

func TestSSHRetrySavedPassword(t *testing.T) {
	w, o := newWorld(t)
	st := newTestState(t, o)
	c := connect(t, st, w)
	s, _ := st.sessionByIDPointer(st.activeSessionID)
	name := st.passwordName(s)
	if err := st.secrets.vault.Set(name, "old"); err != nil {
		t.Fatal(err)
	}
	askForPassword(st, c, 1)
	askForPassword(st, c, 2)
	if st.modal != modalForm || st.form.checked {
		t.Fatalf("retry modal %d", st.modal)
	}
	if v, ok, e := st.secrets.vault.Get(name); e != nil || !ok || v != "old" {
		t.Fatal("saved password lost")
	}
}
func TestSSHRetryDualAuth(t *testing.T) {
	h := Host{Protocol: protocolSSH, Auth: authAutomatic, Identity: "SHA256:test"}
	var restored Host
	if !restored.applyTransport(h.transport()) || restored.Identity != h.Identity {
		t.Fatal("lost key")
	}
	var catalog hostCatalog
	catalog.identities = []identityRecord{{Fingerprint: h.Identity, Path: "key"}}
	a := catalog.authenticationFor(restored)
	if a.RequirePublicKey || a.Methods&sshconn.AuthPassword == 0 || a.Methods&sshconn.AuthPublicKey == 0 || len(a.IdentityFiles) != 1 || a.IdentityFiles[0] != "key" {
		t.Fatal("expected selected key with password fallback")
	}
}
func TestSSHRetryCommit(t *testing.T) {
	for _, save := range []bool{false, true} {
		w, o := newWorld(t)
		st := newTestState(t, o)
		c := connect(t, st, w)
		s, _ := st.sessionByIDPointer(st.activeSessionID)
		name := st.passwordName(s)
		if err := st.secrets.vault.Set(name, "old"); err != nil {
			t.Fatal(err)
		}
		askForPassword(st, c, 1)
		askForPassword(st, c, 2)
		st.form.set(0, "new")
		st.form.checked = save
		st.submitForm()
		if len(w.conns) != 2 {
			t.Fatalf("retry not started: %s", st.form.dialogError)
		}
		c = w.conns[1]
		askForPassword(st, c, 1)
		if v, _, _ := st.secrets.vault.Get(name); v != "old" {
			t.Fatal("premature write")
		}
		c.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		st.Wake()
		want := "old"
		if save {
			want = "new"
		}
		if v, _, _ := st.secrets.vault.Get(name); v != want {
			t.Fatalf("wrong persistence with save=%v", save)
		}
	}
}
