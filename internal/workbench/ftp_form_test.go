package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/ftpclient"
	"motty/internal/sessionimport"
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

// clickFTPEncryption delivers one complete event pass on an encryption radio,
// as the runtime does for a pointer or key press.
func clickFTPEncryption(t *testing.T, state *State, label string) {
	t.Helper()
	canvas, _ := paintedTexts(state)
	var hit gfx.Hit
	for _, h := range canvas.Hits() {
		if h.Role == gfx.RoleRadio && h.Label == label {
			hit = h
			break
		}
	}
	if hit.ID == (gfx.ID{}) {
		t.Fatal("no encryption choice " + label)
	}
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// clickImportDialogButton delivers one complete event pass on a footer button,
// so the button's deferred action runs as it does on a pointer or key press.
func clickImportDialogButton(t *testing.T, state *State, label string) {
	t.Helper()
	canvas, _ := paintedTexts(state)
	var hit gfx.Hit
	for _, h := range canvas.Hits() {
		if h.Role == gfx.RoleButton && h.Label == label {
			hit = h
			break
		}
	}
	if hit.ID == (gfx.ID{}) {
		t.Fatal("no dialog button " + label)
	}
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

func chooseFTPConnection(t *testing.T, state *State) {
	t.Helper()
	state.Click(hitDialogConnectionType)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, h := range canvas.Hits() {
		if h.Label == state.messages.Tools.ProtocolFTP && h.ID.Scope() == hitHostTypeChoice {
			state.Click(h.ID)
			return
		}
	}
	t.Fatal("no FTP connection type in the chooser")
}

// A host imported from FileZilla starts on explicit FTPS. Editing its
// encryption choice must survive saving and reloading the configuration, and
// its default port must follow the newly chosen mode.
func TestFTPEditPersistsEncryptionChoice(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	plan := state.sessionImportPlan(sessionimport.Result{Entries: []sessionimport.Entry{
		{Protocol: sessionimport.FTP, Name: "files", Host: "files.example.com", Port: 21, User: "ops"},
	}})
	if err := state.stageSessionImport(plan, true); err != nil {
		t.Fatal(err)
	}
	state.save()
	h := state.hosts[0]

	edit := newTestState(t, opts)
	edit.openEditHostID(h.ID)
	chooseFTPConnection(t, edit)
	edit.dialogError = "stale error"
	clickFTPEncryption(t, edit, edit.messages.Tools.FTPPlain)
	if edit.dialogError != "" {
		t.Fatalf("choosing encryption kept an old error: %q", edit.dialogError)
	}
	edit.Click(hitDialogSubmit)
	if edit.modal != modalNone {
		t.Fatalf("edit failed: %q", edit.dialogError)
	}
	edit.save()

	reloaded := newTestState(t, opts)
	got := reloaded.hosts[0]
	if got.FTPMode != "plain" || got.Port != 21 {
		t.Fatalf("persisted FTP host = mode %q port %d, want plain 21", got.FTPMode, got.Port)
	}
}

// Editing a saved FTP host's encryption alone must rewrite its host record;
// incremental saves reuse cached payloads when sameSavedHost says nothing
// changed, so FTPMode has to be part of that comparison.
func TestFTPModeChangePersistsThroughIncrementalSave(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	original := Host{
		ID: 1, CatalogID: "files-1", Label: "Files", Address: "files.example.com",
		User: "ops", Port: 21, Protocol: protocolFTP, FTPMode: ftpclient.TLSRequired,
	}
	original = addStreamHost(state, original)
	state.save()
	updated := original
	updated.FTPMode = ftpclient.TLSOff
	if err := state.saveEditedHost(updated, original, true); err != nil {
		t.Fatal(err)
	}

	found := false
	reloaded := newTestState(t, opts)
	for _, h := range reloaded.hosts {
		if h.CatalogID == "files-1" {
			found = true
			if h.FTPMode != ftpclient.TLSOff {
				t.Fatalf("persisted FTP mode = %q, want plain", h.FTPMode)
			}
		}
	}
	if !found {
		t.Fatal("saved FTP host is missing after restart")
	}
	if sameSavedHost(savedHost{}, savedHost{savedTransport: savedTransport{FTPMode: ftpclient.TLSOff}}) {
		t.Fatal("sameSavedHost ignored FTPMode")
	}
}

// Choosing implicit FTPS on an explicit FTPS host switches its default port.
func TestFTPEncryptionChoiceUpdatesDefaultPort(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	chooseFTPConnection(t, state)
	state.editor.label.Insert("Files")
	state.editor.address.Insert("files.example.com")
	state.editor.user.Insert("ops")
	port := text.Editor{}
	port.Insert("21")
	state.editor.port = port
	typeInto(state, hitDialogPassword, "ftp secret")
	clickFTPEncryption(t, state, state.messages.Tools.FTPImplicit)
	if got := state.editor.value(fieldPort); got != "990" {
		t.Fatalf("port after implicit FTPS = %q, want 990", got)
	}
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("save failed: %q", state.dialogError)
	}
	if host := state.hosts[len(state.hosts)-1]; host.FTPMode != "implicit" || host.Port != 990 {
		t.Fatalf("saved FTP host = mode %q port %d, want implicit 990", host.FTPMode, host.Port)
	}
}

// The FileZilla import prompt applies the chosen encryption to FTP sites whose
// export leaves it unspecified and closes on the import action.
func TestFileZillaEncryptionPromptAppliesChoice(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	dir := t.TempDir()
	path := filepath.Join(dir, "sitemanager.xml")
	content := `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3><Servers>
	<Server><Host>plain.example.com</Host><Protocol>0</Protocol><User>u</User></Server>
	<Server><Host>explicit.example.com</Host><Protocol>4</Protocol><User>u</User></Server>
</Servers></FileZilla3>`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline := len(state.hosts)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.clickImportSessions(hitImportFileZilla)
	clickFTPEncryption(t, state, state.messages.Tools.FTPPlain)
	if state.modal != modalFileZillaEncryption {
		t.Fatalf("changing the encryption choice closed the prompt without importing: modal=%v err=%q", state.modal, state.dialogError)
	}
	if _, texts := paintedTexts(state); !contains(texts, state.messages.Tools.FTPPlaintext) {
		t.Fatal("missing cleartext warning")
	}
	if state.fileZillaFTPMode.mode != ftpclient.TLSOff {
		t.Fatalf("chosen mode = %q, want plain", state.fileZillaFTPMode.mode)
	}
	if len(state.hosts) != baseline {
		t.Fatal("changing the encryption choice imported the file")
	}
	clickFTPEncryption(t, state, state.messages.Tools.FTPImplicit)
	if _, texts := paintedTexts(state); contains(texts, state.messages.Tools.FTPPlaintext) {
		t.Fatal("stale cleartext warning")
	}
	if state.modal != modalFileZillaEncryption || state.fileZillaFTPMode.mode != ftpclient.TLSImplicit {
		t.Fatalf("second choice closed the prompt: modal=%v mode=%q", state.modal, state.fileZillaFTPMode.mode)
	}
	clickFTPEncryption(t, state, state.messages.Tools.FTPPlain)
	clickImportDialogButton(t, state, state.messages.Cancel)
	if state.modal != modalNone || state.fileZillaFTPMode.result.Entries != nil || len(state.hosts) != baseline {
		t.Fatal("cancelling after changing the selection was not honoured")
	}
	state.clickImportSessions(hitImportFileZilla)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	clickFTPEncryption(t, state, state.messages.Tools.FTPPlain)
	clickImportDialogButton(t, state, state.messages.Tools.ImportFTPEncryptionAction)
	if state.modal != modalHostImportResult {
		t.Fatalf("prompt did not import: modal=%v err=%q", state.modal, state.dialogError)
	}
	byAddress := map[string]Host{}
	for _, h := range state.hosts {
		byAddress[h.Address] = h
	}
	if h, ok := byAddress["plain.example.com"]; !ok || h.FTPMode != ftpclient.TLSOff {
		t.Fatalf("plain site = %+v, want plain FTP", h)
	}
	if h, ok := byAddress["explicit.example.com"]; !ok || h.FTPMode != ftpclient.TLSRequired {
		t.Fatalf("explicit site = %+v, want explicit FTPS", h)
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

func TestFileZillaSkipsEncryptionPromptForKnownModes(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	path := filepath.Join(t.TempDir(), "sitemanager.xml")
	const content = `<FileZilla3><Servers>
 <Server><Host>ssh.example.com</Host><Protocol>1</Protocol></Server>
 <Server><Host>secure.example.com</Host><Protocol>4</Protocol></Server>
 <Server><Host>marked.example.com</Host><Protocol>0</Protocol><Encryption>Require implicit FTP over TLS</Encryption></Server>
 </Servers></FileZilla3>`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	before := len(state.hosts)
	state.clickImportSessions(hitImportFileZilla)
	if state.modal != modalHostImportResult || len(state.hosts) != before+3 {
		t.Fatalf("expected direct import, modal=%v added=%d", state.modal, len(state.hosts)-before)
	}
}
