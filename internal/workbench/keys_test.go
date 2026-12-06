package workbench

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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
	state.identities = []identityRecord{inspectIdentity(1, locked, state.keyMessages(), state.secrets.vault)}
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

// A key pasted or imported into Motty whose public half is locked by an old PEM
// or PKCS#8 encryption is named once its passphrase is saved: the vault can open
// it, so the list shows its fingerprint and a host can choose it. The passphrase
// is what names it after a restart too.
func TestSavedPassphraseNamesAnImportedEncryptedKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "apis.js.37")
	if err := os.WriteFile(file, []byte(lockedPKCS8(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitKeychain)
	state.Click(hitKeysImport)
	if len(state.identities) != 1 {
		t.Fatalf("identities = %+v", state.identities)
	}
	key := state.identities[0]
	if !key.Stored || !key.Encrypted || key.Fingerprint != "" {
		t.Fatalf("the key was not imported locked: %+v", key)
	}
	state.selectedIdentityID = key.ID
	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	if state.modal != modalForm {
		t.Fatalf("the passphrase form did not open: modal %d", state.modal)
	}
	state.form.set(0, pkcs8Passphrase)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the form stayed open: %q", state.form.dialogError)
	}

	want := pkcs8PublicFingerprint(t)
	named := state.identities[0]
	if named.Fingerprint != want || named.Algorithm != ssh.KeyAlgoED25519 || !strings.HasPrefix(named.PublicKey, ssh.KeyAlgoED25519+" ") {
		t.Fatalf("the saved passphrase left the key unnamed: %+v", named)
	}
	// The named key is now a key a host can pin: its fingerprint resolves to it.
	if authentication := state.hostCatalog.authenticationFor(Host{Auth: authPrivateKey, Identity: named.Fingerprint}); len(authentication.IdentityFiles) != 1 || authentication.IdentityFiles[0] != named.Path {
		t.Fatalf("a host cannot use the named key: %+v", authentication)
	}

	// The passphrase is in the vault, so the key is named again at the next start.
	restarted := newTestState(t, options)
	if len(restarted.identities) != 1 || restarted.identities[0].Fingerprint != want {
		t.Fatalf("after restart: %+v", restarted.identities)
	}
}

// A key that stays a file is named the same way: the passphrase the vault keeps
// under its path opens it, at the save and at every later start.
func TestSavedPassphraseNamesAnEncryptedKeyFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "id_pkcs8")
	if err := os.WriteFile(file, []byte(lockedPKCS8(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	state := newTestState(t, options)
	state.identities = []identityRecord{inspectIdentity(1, file, state.keyMessages(), nil)}
	state.nextIdentityID = 2
	state.selectedIdentityID = 1
	state.save()
	state.Click(hitKeychain)
	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	state.form.set(0, pkcs8Passphrase)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("the form stayed open: %q", state.form.dialogError)
	}
	want := pkcs8PublicFingerprint(t)
	if got := state.identities[0]; got.Fingerprint != want {
		t.Fatalf("the saved passphrase left the key unnamed: %+v", got)
	}
	restarted := newTestState(t, options)
	if len(restarted.identities) != 1 || restarted.identities[0].Fingerprint != want {
		t.Fatalf("after restart: %+v", restarted.identities)
	}
}

// Forgetting the passphrase that names a key would leave the hosts pinned to it
// with a fingerprint nothing resolves, so it is refused the way removing a key
// a host uses is.
func TestAKeyNamedByItsSavedPassphraseStaysWhileAHostUsesIt(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	addKeyByHand(t, state, lockedPKCS8(t), "box key")
	state.selectedIdentityID = state.identities[0].ID
	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	state.form.set(0, pkcs8Passphrase)
	state.Click(hitFormSubmit)
	named := state.identities[0]
	state.hosts = append(state.hosts, Host{ID: 1, Label: "box", Auth: authPrivateKey, Identity: named.Fingerprint})

	chooseKeyAction(t, state, state.messages.KeySavePassphrase)
	state.form.set(0, "")
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError != fmt.Sprintf(state.messages.KeyInUseFmt, "box") {
		t.Fatalf("forgetting the passphrase that names the key: modal %d, error %q", state.modal, state.form.dialogError)
	}
	if _, found, _ := state.secrets.vault.Get(passphraseSecretName(named.Path)); !found {
		t.Fatal("the refused forget removed the passphrase")
	}
	if got := state.identities[0]; got.Fingerprint != named.Fingerprint || !got.UnlockedByPassphrase {
		t.Fatalf("the refused forget changed the key: %+v", got)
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
