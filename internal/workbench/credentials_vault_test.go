package workbench

import (
	"fmt"
	"strings"
	"testing"

	"motty/internal/vault"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// loseVaultKey puts state in the condition of a data directory copied from
// another computer: its vault records are here, but the system store it lives in
// does not have the data key that opens them.
func loseVaultKey(t *testing.T, state *State, keys *memKeys, seedName, seedValue string) {
	t.Helper()
	if err := state.secrets.vault.Set(seedName, seedValue); err != nil {
		t.Fatal(err)
	}
	if err := keys.Delete(vault.KeyService, vault.KeyAccount); err != nil {
		t.Fatal(err)
	}
	state.secrets.vault.DropKeyForTests()
}

func TestDeletePasswordIdentityWhenVaultKeyIsLost(t *testing.T) {
	_, options := newWorld(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "cred_1", Name: "shared", User: "root"}}
	state.hosts[0].Credential, state.hosts[0].User = "cred_1", ""
	loseVaultKey(t, state, keys, credentialSecretName("cred_1"), "secret")

	state.deleteCredential("cred_1")

	if len(state.credentials) != 0 {
		t.Fatalf("identities after delete = %d, want 0", len(state.credentials))
	}
	if state.hosts[0].Credential != "" {
		t.Fatalf("host still names the deleted identity %q", state.hosts[0].Credential)
	}
	if state.hosts[0].User != "root" {
		t.Fatalf("host login after delete = %q, want the identity's login", state.hosts[0].User)
	}
}

func TestEditPasswordIdentityMetadataWhenVaultKeyIsLost(t *testing.T) {
	_, options := newWorld(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "cred_1", Name: "shared", User: "root"}}
	loseVaultKey(t, state, keys, credentialSecretName("cred_1"), "secret")

	state.openCredentialDialog("cred_1")
	state.credentialForm.name.Insert("2")
	state.submitCredential()

	if state.modal != modalNone || state.credentialForm.dialogError != "" {
		t.Fatalf("edit kept password: modal=%d error=%q", state.modal, state.credentialForm.dialogError)
	}
	if len(state.credentials) != 1 || state.credentials[0].Name != "shared2" || state.credentials[0].User != "root" {
		t.Fatalf("identity after rename = %+v", state.credentials)
	}
}

func TestPasswordIdentityRecoversWhenVaultKeyIsLost(t *testing.T) {
	_, options := newWorld(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "cred_1", Name: "shared", User: "root"}}
	loseVaultKey(t, state, keys, credentialSecretName("cred_1"), "old secret")

	state.openCredentialDialog("cred_1")
	state.credentialForm.password.Insert("new secret")
	state.submitCredential()

	wantError := fmt.Sprintf(state.messages.Credentials.ErrorVaultFmt, state.messages.VaultKeyLost)
	if state.modal != modalCredential || !state.credentialForm.keyLost || state.credentialForm.dialogError != wantError {
		t.Fatalf("save with lost key: modal=%d keyLost=%v error=%q", state.modal, state.credentialForm.keyLost, state.credentialForm.dialogError)
	}
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogVaultForget); !ok {
		t.Fatal("the lost-key error did not offer the vault reset button")
	}
	// The lost-key explanation is a full sentence; it must wrap inside the
	// dialog and grow the dialog to its lines rather than be clipped at the edge.
	snapshot := app.Snapshot{Width: 1400, Height: 900, Texts: canvas.Texts(), Hits: canvas.Hits()}
	if problems := headless.CheckLayout(snapshot); len(problems) != 0 {
		t.Fatalf("identity dialog with a long vault error has layout problems: %+v", problems)
	}

	// Cancelling the vault reset comes back to the identity dialog with what was typed.
	state.Click(hitDialogVaultForget)
	if state.modal != modalVaultForget {
		t.Fatalf("forget dialog modal = %d", state.modal)
	}
	state.Click(hitVaultForgetCancel)
	if state.modal != modalCredential || state.credentialForm.password.String() != "new secret" {
		t.Fatalf("after cancelling reset: modal=%d password=%q", state.modal, state.credentialForm.password.String())
	}

	// Confirming clears the unreadable vault and saves the new password.
	state.Click(hitDialogVaultForget)
	state.Click(hitVaultForgetConfirm)
	if state.modal != modalNone {
		t.Fatalf("after reset modal=%d error=%q", state.modal, state.credentialForm.dialogError)
	}
	if len(state.credentials) != 1 || state.credentials[0].Name != "shared" {
		t.Fatalf("identity after reset = %+v", state.credentials)
	}
	value, found, err := state.secrets.vault.Get(credentialSecretName("cred_1"))
	if err != nil || !found || value != "new secret" {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
}

func TestAddingPasswordIdentityRecoversWhenVaultKeyIsLost(t *testing.T) {
	_, options := newWorld(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	loseVaultKey(t, state, keys, hostSecretName(prodCatalogID, hostPasswordPart), "old secret")

	state.openCredentialDialog("")
	state.credentialForm.name.Insert("fresh")
	state.credentialForm.user.Insert("deploy")
	state.credentialForm.password.Insert("new secret")
	state.submitCredential()
	if state.modal != modalCredential || !state.credentialForm.keyLost || len(state.credentials) != 0 {
		t.Fatalf("add with lost key: modal=%d keyLost=%v identities=%d", state.modal, state.credentialForm.keyLost, len(state.credentials))
	}

	state.Click(hitDialogVaultForget)
	state.Click(hitVaultForgetConfirm)
	if state.modal != modalNone || len(state.credentials) != 1 || state.credentials[0].Name != "fresh" {
		t.Fatalf("add after reset: modal=%d identities=%+v error=%q", state.modal, state.credentials, state.credentialForm.dialogError)
	}
	value, found, err := state.secrets.vault.Get(credentialSecretName(state.credentials[0].ID))
	if err != nil || !found || value != "new secret" {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
}

func TestHostDialogStillRecoversWhenVaultKeyIsLost(t *testing.T) {
	_, options := newWorld(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	before := len(state.hosts)
	loseVaultKey(t, state, keys, hostSecretName(prodCatalogID, hostPasswordPart), "old secret")

	fillNewHost(state, "Edge", "edge.example.com", "ops", "new secret")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || !strings.Contains(state.dialogError, state.messages.VaultKeyLost) {
		t.Fatalf("host save with lost key: modal=%d error=%q", state.modal, state.dialogError)
	}

	state.Click(hitDialogVaultForget)
	state.Click(hitVaultForgetConfirm)
	if state.modal != modalNone || len(state.hosts) != before+1 {
		t.Fatalf("host save after reset: modal=%d hosts=%d error=%q", state.modal, len(state.hosts), state.dialogError)
	}
}
