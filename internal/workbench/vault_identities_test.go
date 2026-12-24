package workbench

import (
	"path/filepath"
	"testing"

	"motty/internal/sshconn"
	"motty/internal/vault"
)

func seedVaultWithStoredKey(t *testing.T, path string, keys vault.Keystore) {
	t.Helper()
	seeded, err := vault.Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	ref := sshconn.StoredKeyPrefix + "deploy"
	if err := seeded.Set(ref, marshalStoredKey(storedKey{Name: "deploy", Key: "not a key"})); err != nil {
		t.Fatal(err)
	}
}

func storedIdentityCount(state *State) int {
	count := 0
	for _, identity := range state.identities {
		if identity.Stored {
			count++
		}
	}
	return count
}

func TestStartupDoesNotAskALockedKeyStoreForIdentities(t *testing.T) {
	for _, locked := range []bool{true, false} {
		name := "unlocked"
		if locked {
			name = "locked"
		}
		t.Run(name, func(t *testing.T) {
			keys := &memKeys{locked: locked}
			options := freshOptions(t)
			dir := filepath.Dir(options.KnownHostsPath)
			options.StatePath = filepath.Join(dir, "state.json")
			options.Keystore = keys
			seedVaultWithStoredKey(t, filepath.Join(dir, "vault.json"), keys)
			keys.mu.Lock()
			keys.loads = 0
			keys.mu.Unlock()

			state := newTestState(t, options)
			if keys.loadCount() != 0 {
				t.Fatalf("start-up asked the unlocking path %d times", keys.loadCount())
			}
			if keys.unlockedLoadCount() == 0 {
				t.Fatal("start-up did not try to read an already-unlocked store")
			}
			if !locked {
				if storedIdentityCount(state) != 1 {
					t.Fatalf("stored identities at start-up = %d, want 1", storedIdentityCount(state))
				}
				return
			}
			if storedIdentityCount(state) != 0 {
				t.Fatalf("stored identities with a locked store = %d, want 0", storedIdentityCount(state))
			}
			keys.locked = false
			state.setActiveSection(sectionKeys)
			if keys.loadCount() == 0 {
				t.Fatal("opening the Keychain page did not ask the store to unlock")
			}
			if storedIdentityCount(state) != 1 {
				t.Fatalf("stored identities after opening the Keychain page = %d, want 1", storedIdentityCount(state))
			}
		})
	}
}

func TestBackgroundReadsDoNotAskALockedKeyStoreToUnlock(t *testing.T) {
	keys := &memKeys{locked: true}
	options := freshOptions(t)
	dir := filepath.Dir(options.KnownHostsPath)
	options.StatePath = filepath.Join(dir, "state.json")
	options.Keystore = keys
	seedVaultWithStoredKey(t, filepath.Join(dir, "vault.json"), keys)
	keys.mu.Lock()
	keys.loads = 0
	keys.mu.Unlock()

	state := newTestState(t, options)
	ref := sshconn.StoredKeyPrefix + "deploy"
	if _, found, err := state.connectionEnv(nil).Passwords.Get(ref); err != nil || found {
		t.Fatalf("connection read of a locked store = found %v, err %v; want not found without a prompt", found, err)
	}
	if _, result := state.vaultSecret(ref); result != vaultLocked {
		t.Fatalf("autofill read of a locked store = %v, want vaultLocked", result)
	}
	state.offerToSave()
	if state.secrets.canSave {
		t.Fatal("a password prompt offered to save while the system store is locked")
	}
	if keys.loadCount() != 0 {
		t.Fatalf("background reads asked the store to unlock %d times", keys.loadCount())
	}
}
