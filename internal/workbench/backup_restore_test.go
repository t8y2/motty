package workbench

import (
	"bytes"
	"testing"

	"golang.org/x/crypto/ssh"

	"motty/internal/backup"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

func TestRestoreMakesKeyAvailableToPinnedHostImmediately(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	key := identityPEM(t, "")
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	host := Host{Auth: authPrivateKey, Identity: ssh.FingerprintSHA256(signer.PublicKey())}
	ref := sshconn.StoredKeyPrefix + "restored"
	document := backup.Document{Format: configFormat, Secrets: []vault.Secret{{
		Name: ref, Value: marshalStoredKey(storedKey{Name: "deploy", Key: string(key)}),
	}}}

	// A scoped restore can leave identities on this device untouched.
	if _, err := state.applyBackupScope(document, newSyncScope([]syncCategory{syncCategoryKeys})); err != nil {
		t.Fatal(err)
	}
	if _, found, err := state.secrets.vault.Get(ref); err != nil || found {
		t.Fatalf("excluded key: found=%v, err=%v", found, err)
	}
	if _, err := state.applyBackup(document); err != nil {
		t.Fatal(err)
	}
	auth := state.hostCatalog.authenticationFor(host)
	if len(auth.IdentityFiles) != 1 || auth.IdentityFiles[0] != ref {
		t.Fatalf("host could not resolve its restored identity: %v", auth.IdentityFiles)
	}
	data, err := readStoredKey(state.connectionEnv(nil).Passwords, ref)
	if err != nil || !bytes.Equal(data, key) {
		t.Fatalf("dial could not read the restored key: %v", err)
	}
}
