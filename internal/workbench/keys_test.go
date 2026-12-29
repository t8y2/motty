package workbench

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// lockedIdentities holds one passphrase-protected key per passphrase: protecting
// a key with bcrypt costs about a tenth of a second, and no test depends on two
// locked keys being different.
var (
	lockedIdentitiesMu sync.Mutex
	lockedIdentities   = map[string][]byte{}
)

func identityPEM(t testing.TB, passphrase string) []byte {
	t.Helper()
	if passphrase != "" {
		lockedIdentitiesMu.Lock()
		defer lockedIdentitiesMu.Unlock()
		if data, ok := lockedIdentities[passphrase]; ok {
			return data
		}
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(private, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(block)
	if passphrase != "" {
		lockedIdentities[passphrase] = data
	}
	return data
}

func writeWorkbenchIdentity(t testing.TB, name, passphrase string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, identityPEM(t, passphrase), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// pkcs8Passphrase is what OpenSSL protected the encrypted PKCS#8 fixture with,
// and pkcs8PublicFingerprint is the fingerprint of the .pub written beside it:
// the key's public half is not readable from the private file until it opens.
const pkcs8Passphrase = "correct horse"

func pkcs8PublicFingerprint(t *testing.T) string {
	t.Helper()
	line, err := os.ReadFile(filepath.Join("..", "keyidentity", "testdata", "pkcs8_ed25519_aes256_sha256.pub"))
	if err != nil {
		t.Fatal(err)
	}
	public, _, _, _, err := ssh.ParseAuthorizedKey(line)
	if err != nil {
		t.Fatal(err)
	}
	return ssh.FingerprintSHA256(public)
}

func TestGenerateKeyOptionSavesPassphraseForVaultSSHAgent(t *testing.T) {
	for _, savePassphrase := range []bool{false, true} {
		name := "keeps passphrase separate by default"
		if savePassphrase {
			name = "saves passphrase when selected"
		}
		t.Run(name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.options.SetClipboardText = func(string) error { return nil }
			const passphrase = "generated-key-passphrase"
			if message := state.generateKey("test generated", passphrase, savePassphrase); message != "" {
				t.Fatalf("generateKey() = %q", message)
			}
			identity, ok := state.identityByID(state.selectedIdentityID)
			if !ok || !identity.Stored || !identity.Encrypted {
				t.Fatalf("generated identity = %+v, found %v", identity, ok)
			}
			value, found, err := state.secrets.vault.Get(passphraseSecretName(identity.Path))
			if err != nil {
				t.Fatal(err)
			}
			if savePassphrase {
				if !found || value != passphrase {
					t.Fatalf("saved passphrase = %q, found %v", value, found)
				}
				identities, err := state.vaultSSHAgentListOnWindow()
				if err != nil || len(identities) != 1 || identities[0].Comment != "test generated" {
					t.Fatalf("vault SSH agent identities = %+v, %v", identities, err)
				}
			} else {
				if found {
					t.Fatalf("passphrase was saved without opting in: %q", value)
				}
				identities, err := state.vaultSSHAgentListOnWindow()
				if err != nil || len(identities) != 0 {
					t.Fatalf("vault SSH agent identities without saved passphrase = %+v, %v", identities, err)
				}
			}
		})
	}
}

func TestGenerateKeyOptionKeepsPassphraseAcrossLegacyVaultConversion(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.SetClipboardText = func(string) error { return nil }
	if err := state.secrets.vault.LegacyForTests("legacy master password"); err != nil {
		t.Fatal(err)
	}

	const passphrase = "converted-generated-passphrase"
	if message := state.generateKey("converted key", passphrase, true); message != "" {
		t.Fatalf("generateKey() = %q", message)
	}
	if state.modal != modalVaultUnlock {
		t.Fatalf("modal = %v, want legacy vault unlock", state.modal)
	}
	state.secrets.unlock.Insert("legacy master password")
	state.submitVaultUnlock()
	if state.modal != modalNone {
		t.Fatalf("modal after vault conversion = %v, want closed", state.modal)
	}
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || !identity.Stored || identity.Name != "converted key" {
		t.Fatalf("generated identity = %+v, found %v", identity, ok)
	}
	saved, found, err := state.secrets.vault.Get(passphraseSecretName(identity.Path))
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved != passphrase {
		t.Fatalf("converted-vault passphrase = %q, found %v", saved, found)
	}
	identities, err := state.vaultSSHAgentListOnWindow()
	if err != nil || len(identities) != 1 || identities[0].Comment != "converted key" {
		t.Fatalf("vault SSH agent identities = %+v, %v", identities, err)
	}
}
