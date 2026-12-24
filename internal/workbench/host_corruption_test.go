//go:build !js

package workbench

import (
	"database/sql"
	"testing"
)

// Point the metadata table of a disposable profile at a missing page after
// startup. The next version stamp must fail before the vault writes a secret.
func TestHostSaveWithDamagedConfig(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	defer state.Close()
	if err := state.secrets.vault.Set(prodPasswordName, "saved"); err != nil {
		t.Fatal(err)
	}
	fillNewHost(state, "Edge", "edge.example.com", "ops", "draft")
	db, err := sql.Open("sqlite", options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`PRAGMA writable_schema=ON;
        UPDATE sqlite_schema SET rootpage=2147483646 WHERE name='meta';
        PRAGMA schema_version=10000;
        PRAGMA writable_schema=OFF;`); err != nil {
		t.Fatal(err)
	}
	state.Click(hitDialogSubmit)
	if state.dialogError != state.messages.ConfigDamaged || state.isHostDialogKeyLost() {
		t.Fatalf("wrong recovery advice: %q", state.dialogError)
	}
	if state.modal != modalNewHost || state.editor.password.String() != "draft" || len(state.hosts) != len(sampleHosts) {
		t.Fatal("failed save changed hosts or lost the draft")
	}
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "saved" || state.secrets.vault.Len() != 1 {
		t.Fatal("failed save changed saved passwords")
	}
}
