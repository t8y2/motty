package workbench

import (
	"testing"
)

// The FTP form is the endpoint layout's default case: it reserves a password
// row, so the paint must fill it (the RDP/VNC/SSH branches used to be the only
// ones that painted the field).
func TestFTPFormPaintsAPasswordField(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolFTP)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogPassword); !ok {
		t.Fatal("FTP form has no password field")
	}

	state.editor.label.Insert("Files")
	state.editor.address.Insert("files.example.com")
	state.editor.user.Insert("ops")
	typeInto(state, hitDialogPassword, "ftp secret")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("FTP host was not saved: error=%q", state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Protocol != protocolFTP {
		t.Fatalf("saved protocol = %d", host.Protocol)
	}
	name, ok := hostPasswordSecretName(host)
	if !ok {
		t.Fatal("FTP host has no password secret name")
	}
	if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "ftp secret" {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
}

func TestFTPFormChoosesFilenameEncoding(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolFTP)
	if !state.hostShowsEncoding() {
		t.Fatal("FTP form does not offer the filename encoding")
	}
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogEncoding); !ok {
		t.Fatal("FTP form paints no encoding picker")
	}
	state.editor.label.Insert("Files")
	state.editor.address.Insert("files.example.com")
	state.editor.user.Insert("ops")
	typeInto(state, hitDialogPassword, "ftp secret")
	chooseSelectOption(t, state, state.messages.FieldEncoding, "GBK")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("FTP host was not saved: error=%q", state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Protocol != protocolFTP || host.Encoding != "GBK" {
		t.Fatalf("saved host protocol=%d encoding=%q", host.Protocol, host.Encoding)
	}
}
