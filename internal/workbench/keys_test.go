package workbench

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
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

func TestKeysPageImportsPersistsAndRemovesIdentities(t *testing.T) {
	plain := writeWorkbenchIdentity(t, "id_plain", "")
	encrypted := writeWorkbenchIdentity(t, "id_locked", "secret")
	invalid := filepath.Join(t.TempDir(), "not-a-key")
	if err := os.WriteFile(invalid, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}

	options := freshOptions(t)
	var request app.OpenFileOptions
	options.OpenFiles = func(options app.OpenFileOptions) ([]string, error) {
		request = options
		return []string{plain, encrypted, invalid, plain}, nil
	}
	state := newTestState(t, options)
	state.Click(hitKeychain)
	if state.activeSection != sectionKeys {
		t.Fatal("Keychain did not open the keys page")
	}
	state.Click(hitKeysImport)
	if request.Title != state.messages.KeyImportTitle || !request.AllowMultiple {
		t.Fatalf("open options = %+v", request)
	}
	if len(state.identities) != 2 {
		t.Fatalf("identities = %+v", state.identities)
	}
	if state.identities[0].Encrypted || !state.identities[1].Encrypted {
		t.Fatalf("protection metadata = %+v", state.identities)
	}
	if state.identities[0].Algorithm != ssh.KeyAlgoED25519 || state.identities[0].Fingerprint == "" {
		t.Fatalf("plain metadata = %+v", state.identities[0])
	}

	// The keys are kept in the vault, not named by their files: the files can go.
	for _, path := range []string{plain, encrypted} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	restarted := newTestState(t, options)
	if len(restarted.identities) != 2 || restarted.identities[0].Name != "id_locked" || restarted.identities[1].Name != "id_plain" {
		t.Fatalf("restored identities = %+v", restarted.identities)
	}
	for _, identity := range restarted.identities {
		if !identity.Stored || identity.Error != "" || identity.Fingerprint == "" {
			t.Fatalf("key lost with its file: %+v", identity)
		}
	}
	restarted.Click(hitKeychain)
	restarted.selectedIdentityID = restarted.identities[1].ID
	restarted.Click(hitKeysRemove)
	if restarted.modal != modalForm || len(restarted.identities) != 2 {
		t.Fatalf("removing a key that exists only in Motty did not ask: modal %d", restarted.modal)
	}
	restarted.Click(hitFormSubmit)
	if len(restarted.identities) != 1 || restarted.identities[0].Name != "id_locked" {
		t.Fatalf("after remove = %+v", restarted.identities)
	}
	third := newTestState(t, options)
	if len(third.identities) != 1 || third.identities[0].Name != "id_locked" {
		t.Fatalf("remove was not persisted: %+v", third.identities)
	}
}

func TestKeyImportedFromAFileSurvivesItsFileAndStillConnects(t *testing.T) {
	identity := writeWorkbenchIdentity(t, "id_ed25519", "")
	original, err := os.ReadFile(identity)
	if err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{identity}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	if err := os.Remove(identity); err != nil {
		t.Fatal(err)
	}
	restarted := newTestState(t, options)
	if len(restarted.identities) != 1 || restarted.identities[0].Error != "" || !restarted.identities[0].Stored {
		t.Fatalf("identities after the file is gone = %+v", restarted.identities)
	}
	// The same file chosen again is the key already there, not a second copy.
	if err := os.WriteFile(identity, original, 0o600); err != nil {
		t.Fatal(err)
	}
	restarted.Click(hitKeychain)
	restarted.Click(hitKeysImport)
	if len(restarted.identities) != 1 {
		t.Fatalf("the same key was added twice: %+v", restarted.identities)
	}
}

func TestKeysAddedByPathBeforeAreKeptInTheVaultWhenImportedAgain(t *testing.T) {
	locked := writeWorkbenchIdentity(t, "id_locked", "secret")
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{locked}, nil }
	state := newTestState(t, options)
	// What an earlier version saved: the key named by its path, with its passphrase.
	state.identities = []identityRecord{inspectIdentity(1, locked, state.keyMessages())}
	state.nextIdentityID = 2
	state.selectedIdentityID = 1
	if err := state.secrets.vault.Set(passphraseSecretName(locked), "secret"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	if len(state.identities) != 1 || !state.identities[0].Stored || state.identities[0].ID != 1 || state.selectedIdentityID != 1 {
		t.Fatalf("the listed file was not upgraded in place: %+v", state.identities)
	}
	ref := state.identities[0].Path
	if value, found, _ := state.secrets.vault.Get(passphraseSecretName(ref)); !found || value != "secret" {
		t.Fatalf("the saved passphrase did not follow the key: %q, %v", value, found)
	}
	if _, found, _ := state.secrets.vault.Get(passphraseSecretName(locked)); found {
		t.Fatal("the passphrase stayed under the file's path")
	}
	if saved := state.snapshot(); len(saved.IdentityFiles) != 0 {
		t.Fatalf("the saved state still names the file: %v", saved.IdentityFiles)
	}
}

func TestKeyExportWritesTheKeyAsKeptAndWorksAfterItsFileIsGone(t *testing.T) {
	locked := writeWorkbenchIdentity(t, "id_locked", "secret")
	original, err := os.ReadFile(locked)
	if err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{locked}, nil }
	destination := filepath.Join(t.TempDir(), "exported")
	var request app.SaveFileOptions
	options.SaveFile = func(options app.SaveFileOptions) (string, error) { request = options; return destination, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	if err := os.Remove(locked); err != nil {
		t.Fatal(err)
	}
	chooseKeyAction(t, state, state.messages.KeyExport)
	got, err := os.ReadFile(destination)
	if err != nil || string(got) != string(original) {
		t.Fatalf("exported key differs from the imported one: %v", err)
	}
	if info, err := os.Stat(destination); err != nil || info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Fatalf("the exported private key is readable by others: %v %v", info, err)
	}
	if request.SuggestedName != "id_locked" || request.Title != state.messages.KeyExportTitle {
		t.Fatalf("save request = %+v", request)
	}
}

func TestImportedIdentityPathsReachConnections(t *testing.T) {
	identity := writeWorkbenchIdentity(t, "id_ed25519", "")
	world, options := newWorld(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{identity}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	state.Click(hitHosts)
	connect(t, state, world)
	if len(world.configs) != 1 || len(state.identities) != 1 || !slices.Equal(world.configs[0].AdditionalIdentityFiles, []string{state.identities[0].Path}) || world.configs[0].StoredKey == nil {
		t.Fatalf("dial config = %+v", world.configs)
	}
}

func TestMissingRestoredIdentityIsVisibleButNotOffered(t *testing.T) {
	options := freshOptions(t)
	options = options.withDefaults()
	missing := filepath.Join(t.TempDir(), "missing-key")
	if err := saveState(options.StatePath, savedState{IdentityFiles: []string{missing}}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if len(state.identities) != 1 || state.identities[0].Error == "" {
		t.Fatalf("missing identity = %+v", state.identities)
	}
	if paths := state.identityPaths(); len(paths) != 0 {
		t.Fatalf("missing key was offered: %v", paths)
	}
}

func TestKeyImportCancelAndFailure(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "cancel", err: app.ErrCanceled},
		{name: "failure", err: errors.New("picker failed")},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := freshOptions(t)
			options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return nil, test.err }
			state := newTestState(t, options)
			state.Click(hitKeychain)
			state.Click(hitKeysImport)
			if len(state.identities) != 0 || state.status == "" {
				t.Fatalf("identities=%v status=%q", state.identities, state.status)
			}
		})
	}
}

func TestLanguageSwitchRefreshesIdentityCells(t *testing.T) {
	identity := writeWorkbenchIdentity(t, "id_ed25519", "secret")
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{identity}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	if got := state.identities[0].cells[2]; got != state.messages.KeyPassphraseProtected {
		t.Fatalf("English protection = %q", got)
	}
	useChinese(t, state)
	if got := state.identities[0].cells[2]; got != state.messages.KeyPassphraseProtected {
		t.Fatalf("Chinese protection = %q", got)
	}
}

func TestKeyPassphraseDialogSubmitsRetriesAndSkips(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	path := "/keys/id_ed25519"
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseKeyPassphrasePrompt
		status.Attempt = 1
		status.IdentityPath = path
	})
	state.Wake()
	if state.modal != modalKeyPassphrase || state.EditorFor(hitKeyPassphraseField) == nil || state.keyPassphraseDescription == "" {
		t.Fatalf("passphrase prompt = modal %d description %q", state.modal, state.keyPassphraseDescription)
	}
	typeInto(state, hitKeyPassphraseField, "once-only")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitKeyPassphraseField}); !result.Handled {
		t.Fatal("Enter did not submit key passphrase")
	}
	if !slices.Equal(fake.keyPassphrases, []string{"once-only"}) || state.keyPassphrase.String() != "" || state.modal != modalNone {
		t.Fatalf("submitted=%v retained=%q modal=%d", fake.keyPassphrases, state.keyPassphrase.String(), state.modal)
	}

	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseKeyPassphrasePrompt
		status.Attempt = 2
		status.IdentityPath = path
	})
	state.Wake()
	if state.modal != modalKeyPassphrase || state.keyPassphraseError != state.messages.KeyPassphraseRetry {
		t.Fatalf("retry modal=%d error=%q", state.modal, state.keyPassphraseError)
	}
	state.Click(hitKeyPassphraseSkip)
	if fake.skippedIdentities != 1 || state.modal != modalNone || state.keyPassphrase.String() != "" {
		t.Fatalf("skips=%d modal=%d retained=%q", fake.skippedIdentities, state.modal, state.keyPassphrase.String())
	}
}

func TestKeysSteadyStatePaintDoesNotAllocate(t *testing.T) {
	identity := writeWorkbenchIdentity(t, "id_ed25519", "secret")
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{identity}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("keys steady-state paint allocations = %v", allocations)
	}
}

func BenchmarkPaintKeysPage(b *testing.B) {
	identity := writeWorkbenchIdentity(b, "id_ed25519", "secret")
	options := freshOptions(b)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{identity}, nil }
	state := newTestState(b, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

func TestKeychainSavesAndForgetsAKeyPassphrase(t *testing.T) {
	plain := writeWorkbenchIdentity(t, "id_plain", "")
	locked := writeWorkbenchIdentity(t, "id_locked", "secret")
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{plain, locked}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)

	state.selectedIdentityID = state.identities[0].ID
	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	if state.modal != modalNone {
		t.Fatal("a key without a passphrase offered to save one")
	}

	state.selectedIdentityID = state.identities[1].ID
	locked = state.identities[1].Path
	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	if state.modal != modalForm {
		t.Fatal("the encrypted key did not open the passphrase form")
	}
	state.form.set(0, "not it")
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError != state.messages.KeyPassphraseWrong {
		t.Fatalf("a wrong passphrase was accepted: modal %d, error %q", state.modal, state.form.dialogError)
	}
	if _, found, _ := state.secrets.vault.Get(passphraseSecretName(locked)); found {
		t.Fatal("a wrong passphrase reached the vault")
	}

	state.form.set(0, "secret")
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the form stayed open: %q", state.form.dialogError)
	}
	if value, found, err := state.secrets.vault.Get(passphraseSecretName(locked)); err != nil || !found || value != "secret" {
		t.Fatalf("saved passphrase = %q, %v, %v", value, found, err)
	}

	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	state.form.set(0, "")
	state.Click(hitFormSubmit)
	if _, found, _ := state.secrets.vault.Get(passphraseSecretName(locked)); found {
		t.Fatal("an empty save did not forget the passphrase")
	}
}

func TestEncryptedKeyWithoutAFingerprintCannotBePinnedToAHost(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.identities = []identityRecord{
		{ID: 1, Name: "id_pkcs8", Path: "/keys/id_pkcs8", Encrypted: true},
		{ID: 2, Name: "id_ed25519", Path: "/keys/id_ed25519", Fingerprint: "SHA256:known", Encrypted: true},
	}
	state.nextIdentityID = 3
	state.hosts = append(state.hosts, Host{ID: 99, Label: "box", Auth: authPrivateKey})
	state.Click(hitKeychain)
	state.selectedIdentityID = 1
	state.Click(hitKeysRemove)
	if len(state.identities) != 1 {
		t.Fatalf("a host using any key blocked removing a key that cannot be pinned: %+v", state.identities)
	}
	if !state.hostKeyNeedsPassphrase("") || !state.hostKeyNeedsPassphrase("SHA256:known") || state.hostKeyNeedsPassphrase("SHA256:other") {
		t.Fatal("the host form's passphrase hint does not follow the chosen key")
	}
}
