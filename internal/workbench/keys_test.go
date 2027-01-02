package workbench

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"motty/internal/vault"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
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

const spacedKeyPassphrase = "  spaced passphrase  "

func checkKeyPassphrase(t *testing.T, state *State, identity identityRecord, want string) {
	t.Helper()
	saved, found, err := state.secrets.vault.Get(passphraseSecretName(identity.Path))
	if err != nil || found != (want != "") || saved != want {
		t.Fatalf("unexpected saved passphrase for %s (found %v, error %v)", identity.Name, found, err)
	}
}

func TestPasteKeyOpenSSH(t *testing.T) {
	key := string(identityPEM(t, spacedKeyPassphrase))
	for _, passphrase := range []string{"", spacedKeyPassphrase} {
		state := newTestState(t, testOptions(t))
		state.openPasteKeyForm()
		form := &state.form
		if form.count != 3 || !form.fields[0].multiline || !form.fields[2].secure || form.fields[2].label != state.messages.KeyGeneratePassphraseLabel {
			t.Fatal("expected private key, name and optional secure passphrase")
		}
		form.set(0, key)
		form.set(1, "pasted")
		form.set(2, strings.TrimSpace(spacedKeyPassphrase))
		state.submitForm()
		if state.modal != modalForm || form.dialogError != state.messages.KeyPassphraseWrong || state.secrets.vault.Len() != 0 || len(state.identities) != 0 {
			t.Fatal("wrong passphrase must leave the form open without saving")
		}
		if form.value(0) != key || form.value(1) != "pasted" || form.value(2) != strings.TrimSpace(spacedKeyPassphrase) {
			t.Fatal("failed paste discarded input")
		}
		form.set(2, passphrase)
		state.submitForm()
		identity, ok := state.identityByID(state.selectedIdentityID)
		if !ok || !identity.Stored || !identity.Encrypted || identity.Name != "pasted" || state.modal != modalNone {
			t.Fatalf("paste failed: %s", form.dialogError)
		}
		checkKeyPassphrase(t, state, identity, passphrase)
		if err := state.keyPassphraseOpens(identity, []byte(spacedKeyPassphrase)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPasteKeyAndPassphraseAreAtomic(t *testing.T) {
	state := newTestState(t, testOptions(t))
	// Fail the second mutation in Apply. The key alone must not survive.
	stamps := 0
	state.secrets.vault.SetStamper(func() (string, error) {
		stamps++
		if stamps == 2 {
			return "", errors.New("second stamp failed")
		}
		return "1", nil
	})
	message := state.pasteKey("", string(identityPEM(t, spacedKeyPassphrase)), spacedKeyPassphrase)
	if message == "" || stamps != 2 || state.secrets.vault.Len() != 0 || len(state.identities) != 0 {
		t.Fatalf("failed transaction: message %q, stamps %d, records %d", message, stamps, state.secrets.vault.Len())
	}
}

func pkcs8KeyText(t *testing.T) string {
	t.Helper()
	key, err := os.ReadFile(filepath.Join("..", "keyidentity", "testdata", "pkcs8_ed25519_aes256_sha256.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return string(key)
}

func TestPasteKeyEncryptedPEMAndPKCS8(t *testing.T) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	block, err := x509.EncryptPEMBlock(rand.Reader, "EC PRIVATE KEY", der, []byte(pkcs8Passphrase), x509.PEMCipherAES256) //nolint:staticcheck
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, algorithm, fingerprint string }{
		{string(pem.EncodeToMemory(block)), public.Type(), ssh.FingerprintSHA256(public)},
		{pkcs8KeyText(t), ssh.KeyAlgoED25519, pkcs8PublicFingerprint(t)},
	} {
		t.Run(tc.algorithm, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			if got := state.pasteKey("", tc.key, "wrong"); got != state.messages.KeyPassphraseWrong || state.secrets.vault.Len() != 0 {
				t.Fatalf("wrong passphrase: %q, records %d", got, state.secrets.vault.Len())
			}
			if got := state.pasteKey("", tc.key, pkcs8Passphrase); got != "" {
				t.Fatal(got)
			}
			identity, ok := state.identityByID(state.selectedIdentityID)
			name := strings.TrimPrefix(tc.algorithm, "ssh-") + "-" + strings.TrimPrefix(tc.fingerprint, "SHA256:")[:6]
			if !ok || identity.Name != name || identity.Algorithm != tc.algorithm || identity.Fingerprint != tc.fingerprint || identity.PublicKey == "" || !identity.UnlockedByPassphrase {
				t.Fatalf("identity = %s %s, want %s %s", identity.Name, identity.Fingerprint, name, tc.fingerprint)
			}
			if got := state.pasteKey("copy", tc.key, pkcs8Passphrase); got != fmt.Sprintf(state.messages.KeyDuplicateFmt, name) || state.secrets.vault.Len() != 2 {
				t.Fatalf("duplicate paste: %q, records %d", got, state.secrets.vault.Len())
			}
		})
	}
}

func encryptedSecurityKeyPEM() []byte {
	// An encrypted OpenSSH security-key handle still exposes its sk-* public key.
	public := ssh.Marshal(struct {
		Type        string
		Key         []byte
		Application string
	}{ssh.KeyAlgoSKED25519, make([]byte, ed25519.PublicKeySize), "ssh:"})
	container := ssh.Marshal(struct {
		Cipher, KDF    string
		Options        []byte
		Count          uint32
		Public, Handle []byte
	}{"aes256-ctr", "none", nil, 1, public, []byte("handle")})
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: append([]byte("openssh-key-v1\x00"), container...)})
}

func TestPasteKeyPassphraseNotNeeded(t *testing.T) {
	for _, key := range [][]byte{identityPEM(t, ""), encryptedSecurityKeyPEM()} {
		state := newTestState(t, testOptions(t))
		if got := state.pasteKey("", string(key), " "); got != state.messages.KeyPassphraseNotNeeded || state.secrets.vault.Len() != 0 {
			t.Fatalf("unexpected response %q, records %d", got, state.secrets.vault.Len())
		}
		if got := state.pasteKey("", string(key), ""); got != "" {
			t.Fatal(got)
		}
		state.openKeyPassphraseForm()
		if state.modal != modalNone {
			t.Fatal("plain keys and security keys cannot have a saved passphrase")
		}
	}
}

func TestPasteKeyLegacyVault(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		state := newTestState(t, testOptions(t))
		v := state.secrets.vault
		if err := v.LegacyForTests("legacy"); err != nil {
			t.Fatal(err)
		}
		state.openPasteKeyForm()
		state.form.set(0, string(identityPEM(t, spacedKeyPassphrase)))
		state.form.set(2, "wrong")
		state.submitForm()
		if state.modal != modalForm || state.form.dialogError != state.messages.KeyPassphraseWrong || state.secrets.after != nil {
			t.Fatal("wrong passphrase must fail before prompting for the master password")
		}
		state.form.set(2, spacedKeyPassphrase)
		state.submitForm()
		if state.modal != modalVaultUnlock || state.form.count != 3 || state.form.value(0) != "" || state.form.value(2) != "" || v.Len() != 0 {
			t.Fatal("expected unlock prompt with cleared paste fields and no writes")
		}
		if cancel {
			state.clickVaultUnlock(hitVaultUnlockCancel)
			if state.secrets.after != nil || v.Len() != 0 || len(state.identities) != 0 || !v.NeedsConversion() {
				t.Fatal("cancelled conversion retained the save callback or changed the vault")
			}
			continue
		}
		state.secrets.unlock.Insert("legacy")
		state.submitVaultUnlock()
		if state.modal != modalNone || state.secrets.after != nil || v.Len() != 2 || len(state.identities) != 1 || state.status != fmt.Sprintf(state.messages.KeyAddedFmt, state.identities[0].Name) {
			t.Fatal("conversion did not save the key and passphrase exactly once")
		}
		checkKeyPassphrase(t, state, state.identities[0], spacedKeyPassphrase)
	}
}

func keyFormEye(t *testing.T, view *headless.Session, label string) gfx.Hit {
	t.Helper()
	hit, ok := hitByLabelSnapshot(view.Snapshot().Hits, label)
	if !ok || hit.Bounds.Height == 0 || hit.Bounds.Width == 0 {
		t.Fatalf("missing visible button %q", label)
	}
	return hit
}

func TestPasteKeyMinimumWindow(t *testing.T) {
	for _, problem := range []string{"", strings.Repeat("A long validation error. ", 16)} {
		state := newTestState(t, testOptions(t))
		state.openPasteKeyForm()
		state.form.dialogError = problem
		view := openWorkbenchHeadless(t, state)
		field := func(index int) gfx.Rect {
			t.Helper()
			for _, hit := range view.Snapshot().Hits {
				if hit.ID == hitFormFieldList.At(index) && hit.Role == gfx.RoleTextField {
					return hit.Bounds
				}
			}
			t.Fatalf("missing field %d", index)
			return gfx.Rect{}
		}
		// Compare each focused control with its full size in the larger window.
		full := [3]gfx.Rect{field(0), field(1), field(2)}
		fullEye := keyFormEye(t, view, state.messages.ShowSecret).Bounds
		if err := view.Resize(MinimumWindowWidth, MinimumWindowHeight); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		cancel, add := paintedRect(t, view, hitFormCancel), paintedRect(t, view, hitFormSubmit)
		if cancel.X+cancel.Width > add.X || cancel.Y != add.Y || add.Y+add.Height > MinimumWindowHeight || add.X+add.Width > MinimumWindowWidth {
			t.Fatalf("invalid footer: cancel %+v, add %+v", cancel, add)
		}
		wheel := func(delta float32) {
			t.Helper()
			if err := view.Scroll(gfx.ScrollEvent{X: 300, Y: 350, DeltaY: delta, Precise: true}); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
		}
		key := field(0)
		if key.Height != full[0].Height || key.Y+key.Height > field(1).Y {
			t.Fatalf("private key field clipped or overlapping: %+v", key)
		}
		for i := range 3 {
			id := hitFormFieldList.At(i)
			tabTo(t, view, id)
			box := field(i)
			if box.Height != full[i].Height || box.Width != full[i].Width || box.Y+box.Height > cancel.Y {
				t.Fatalf("field %d clipped or under footer: %+v", i, box)
			}
			clickRectCenter(t, view, box)
			if view.Snapshot().Focused != id {
				t.Fatalf("click missed field %d", i)
			}
		}
		eye := keyFormEye(t, view, state.messages.ShowSecret)
		tabTo(t, view, eye.ID)
		wheel(1000)
		name, pass := field(1), field(2)
		eye = keyFormEye(t, view, state.messages.ShowSecret)
		if name.Y+name.Height > pass.Y || pass.Y+pass.Height > add.Y ||
			eye.Bounds.Y < pass.Y || eye.Bounds.Y+eye.Bounds.Height > pass.Y+pass.Height ||
			eye.Bounds.Height != fullEye.Height || eye.Bounds.Width != fullEye.Width {
			t.Fatalf("invalid scrolled layout: name %+v, passphrase %+v, eye %+v", name, pass, eye.Bounds)
		}
		if problem != "" {
			lines := 0
			for _, text := range view.Snapshot().Texts {
				if strings.Contains(text.Value, "error.") {
					lines++
					if text.Bounds.Y < pass.Y+pass.Height || text.Bounds.Y+text.Bounds.Height > cancel.Y {
						t.Fatalf("error line overlaps fields or footer: %+v", text.Bounds)
					}
				}
			}
			if lines < 2 {
				t.Fatal("expected wrapped error")
			}
		}
		clickRectCenter(t, view, eye.Bounds)
		if state.form.fields[2].pageField.Secure || !state.form.fields[2].shown {
			t.Fatal("eye did not reveal the passphrase")
		}
		wheel(-1000)
		if field(0) != key || paintedRect(t, view, hitFormCancel) != cancel || paintedRect(t, view, hitFormSubmit) != add {
			t.Fatal("wheel did not restore the private key or moved the footer")
		}
		tabTo(t, view, hitFormCancel)
		tabTo(t, view, hitFormSubmit)
		var previous string
		for attempt := range 2 {
			wheel(-1000)
			if field(0) != key {
				t.Fatal("expected the top of the form before submitting")
			}
			clickRectCenter(t, view, add)
			message := state.form.dialogError
			if state.modal != modalForm || message == "" || message == problem || (attempt > 0 && message != previous) {
				t.Fatal("Add did not repeat the empty key validation")
			}
			previous = message
			visible := false
			for _, text := range view.Snapshot().Texts {
				if text.Value == message && (!text.HasClip || rectContains(text.ClipOf, text.Bounds)) && text.Bounds.Y+text.Bounds.Height <= cancel.Y {
					visible = true
					break
				}
			}
			if !visible {
				t.Fatalf("validation error not fully visible after submission %d", attempt+1)
			}
		}
		// Replace the scrolled form without painting a frame with no modal.
		state.openPasteKeyForm()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if field(0) != key {
			t.Fatal("replacement form inherited the previous scroll offset")
		}
		clickRectCenter(t, view, cancel)
		if state.modal != modalNone {
			t.Fatal("Cancel did not dismiss the form")
		}
	}
}

func TestKeyPassphraseReadFailureDoesNotOfferRemoval(t *testing.T) {
	options := testOptions(t)
	keys := options.Keystore.(*memKeys)
	state := newTestState(t, options)
	state.restoreIdentities([]string{writeWorkbenchIdentity(t, "file", spacedKeyPassphrase)})
	v := state.secrets.vault
	identity := state.identities[0]
	name := passphraseSecretName(identity.Path)
	if err := v.Set(name, spacedKeyPassphrase); err != nil {
		t.Fatal(err)
	}
	before, err := v.Revision(name)
	if err != nil {
		t.Fatal(err)
	}
	serial := state.formSerial
	checkBlocked := func(want string) {
		t.Helper()
		state.status = ""
		state.openKeyPassphraseForm()
		if state.modal != modalNone || state.formSerial != serial || state.form.run != nil || state.status != want {
			t.Fatalf("read failure: modal %v, status %q, want %q", state.modal, state.status, want)
		}
	}
	state.secrets.vault = nil
	checkBlocked(state.messages.VaultUnavailable)
	state.secrets.vault = v
	key, err := keys.Load(vault.KeyService, vault.KeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	v.DropKeyForTests()
	keys.unavailable = true
	checkBlocked(state.messages.VaultUnavailable)
	keys.unavailable = false
	if err := keys.Delete(vault.KeyService, vault.KeyAccount); err != nil {
		t.Fatal(err)
	}
	checkBlocked(state.messages.VaultKeyLost)
	if err := keys.Store(vault.KeyService, vault.KeyAccount, key); err != nil {
		t.Fatal(err)
	}
	checkKeyPassphrase(t, state, identity, spacedKeyPassphrase)
	if after, err := v.Revision(name); err != nil || after != before {
		t.Fatalf("saved record changed after read failure: %v", err)
	}
}

func selectKeyForPassphrase(t *testing.T, state *State, stored bool, key []byte) identityRecord {
	t.Helper()
	if stored {
		if got := state.pasteKey("stored", string(key), ""); got != "" {
			t.Fatal(got)
		}
	} else {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, key, 0o600); err != nil {
			t.Fatal(err)
		}
		state.restoreIdentities([]string{path})
	}
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || !identity.Encrypted || identity.Stored != stored {
		t.Fatal("missing encrypted identity")
	}
	return identity
}

func TestKeyPassphraseForm(t *testing.T) {
	for _, source := range []string{"file", "stored"} {
		t.Run(source, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			identity := selectKeyForPassphrase(t, state, source == "stored", identityPEM(t, spacedKeyPassphrase))
			state.openKeyPassphraseForm()
			if state.modal != modalForm || state.form.count != 1 || state.form.value(0) != "" {
				t.Fatal("expected an empty passphrase form")
			}
			view := openWorkbenchHeadless(t, state)
			if err := view.Type(spacedKeyPassphrase); err != nil {
				t.Fatal(err)
			}
			checkClosed := func() {
				t.Helper()
				if state.modal != modalNone || state.form.count != 0 || state.form.fields[0].editor.String() != "" || state.form.fields[0].shown {
					t.Fatal("closing the form retained the passphrase or reveal state")
				}
				checkKeyPassphrase(t, state, identity, spacedKeyPassphrase)
			}
			clickRectCenter(t, view, paintedRect(t, view, hitFormSubmit))
			checkClosed()
			for _, dismiss := range []gfx.ID{hitFormCancel, hitFormClose, hitFormSubmit} {
				state.openKeyPassphraseForm()
				if err := view.Frame(); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				checkMasked := func(masked bool) {
					t.Helper()
					field := &state.form.fields[0]
					editor := view.Snapshot().Editor
					if state.form.value(0) != spacedKeyPassphrase || field.shown == masked || field.pageField.Secure != masked ||
						editor == nil || editor.Secure != masked {
						t.Fatalf("expected exact prefilled value with masking %v", masked)
					}
				}
				checkMasked(true)
				clickRectCenter(t, view, keyFormEye(t, view, state.messages.ShowSecret).Bounds)
				checkMasked(false)
				clickRectCenter(t, view, keyFormEye(t, view, state.messages.HideSecret).Bounds)
				checkMasked(true)
				clickRectCenter(t, view, keyFormEye(t, view, state.messages.ShowSecret).Bounds)
				clickRectCenter(t, view, paintedRect(t, view, dismiss))
				checkClosed()
			}

			state.openKeyPassphraseForm()
			state.form.set(0, "wrong")
			state.submitForm()
			if state.modal != modalForm || state.form.dialogError != state.messages.KeyPassphraseWrong || state.form.value(0) != "wrong" {
				t.Fatal("failed update must keep the submitted input")
			}
			checkKeyPassphrase(t, state, identity, spacedKeyPassphrase)

			// The same private key has since been re-encrypted outside the form.
			const next = " new passphrase "
			private, err := ssh.ParseRawPrivateKeyWithPassphrase(identityPEM(t, spacedKeyPassphrase), []byte(spacedKeyPassphrase))
			if err != nil {
				t.Fatal(err)
			}
			block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(next))
			if err != nil {
				t.Fatal(err)
			}
			updated := pem.EncodeToMemory(block)
			if identity.Stored {
				err = state.secrets.vault.Set(identity.Path, marshalStoredKey(storedKey{Name: identity.Name, Key: string(updated)}))
			} else {
				err = os.WriteFile(identity.Path, updated, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			state.form.set(0, next)
			state.submitForm()
			if state.modal != modalNone {
				t.Fatalf("failed to update passphrase: %s", state.form.dialogError)
			}
			checkKeyPassphrase(t, state, identity, next)

			state.hosts[0].Auth, state.hosts[0].Identity = authPrivateKey, identity.Fingerprint
			state.openKeyPassphraseForm()
			if state.form.value(0) != next {
				t.Fatal("new passphrase was not loaded")
			}
			state.form.set(0, "")
			state.submitForm()
			refreshed, ok := state.identityByID(identity.ID)
			if !ok || state.modal != modalNone || refreshed.Fingerprint == "" || refreshed.Fingerprint != identity.Fingerprint {
				t.Fatal("forgetting the passphrase must keep the OpenSSH fingerprint pinned by a host")
			}
			checkKeyPassphrase(t, state, identity, "")
		})
	}
}

func TestKeyPassphraseFormProtectsReferencedPKCS8(t *testing.T) {
	for _, stored := range []bool{false, true} {
		state := newTestState(t, testOptions(t))
		identity := selectKeyForPassphrase(t, state, stored, []byte(pkcs8KeyText(t)))
		state.openKeyPassphraseForm()
		if identity.Fingerprint != "" || state.modal != modalForm || state.form.value(0) != "" {
			t.Fatal("a key without a visible fingerprint must still accept a passphrase")
		}
		state.form.set(0, pkcs8Passphrase)
		state.submitForm()
		named, ok := state.identityByID(identity.ID)
		if !ok || !named.UnlockedByPassphrase || named.Fingerprint != pkcs8PublicFingerprint(t) {
			t.Fatal("saving a passphrase did not refresh the PKCS#8 identity")
		}
		host := &state.hosts[0]
		host.Auth, host.Identity = authPrivateKey, named.Fingerprint
		state.openKeyPassphraseForm()
		if state.form.value(0) != pkcs8Passphrase {
			t.Fatal("missing saved PKCS#8 passphrase")
		}
		state.form.set(0, "")
		state.submitForm()
		if state.modal != modalForm || state.form.dialogError != fmt.Sprintf(state.messages.KeyInUseFmt, host.Label) {
			t.Fatal("forgot the only way to identify a host's key")
		}
		checkKeyPassphrase(t, state, identity, pkcs8Passphrase)
		host.Identity = ""
		state.submitForm()
		checkKeyPassphrase(t, state, identity, "")
		if refreshed, ok := state.identityByID(identity.ID); !ok || refreshed.UnlockedByPassphrase || refreshed.Fingerprint != "" || state.modal != modalNone {
			t.Fatal("unreferenced PKCS#8 key was not refreshed on removal")
		}
	}
}

func TestKeyPassphraseFormKeepsSecretSavedWhileOpen(t *testing.T) {
	state := newTestState(t, testOptions(t))
	identity := selectKeyForPassphrase(t, state, true, identityPEM(t, spacedKeyPassphrase))
	state.openKeyPassphraseForm()
	if state.modal != modalForm || state.form.value(0) != "" {
		t.Fatal("expected a form for a key with no saved passphrase")
	}
	if err := state.secrets.vault.Set(passphraseSecretName(identity.Path), spacedKeyPassphrase); err != nil {
		t.Fatal(err)
	}
	state.submitForm()
	want := fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.messages.VaultConflict)
	if state.modal != modalForm || state.form.dialogError != want {
		t.Fatalf("a stale form should report a conflict, got %q", state.form.dialogError)
	}
	checkKeyPassphrase(t, state, identity, spacedKeyPassphrase)
}

func TestKeyPassphraseFormLegacyVault(t *testing.T) {
	for _, removed := range []bool{false, true} {
		state := newTestState(t, testOptions(t))
		state.restoreIdentities([]string{writeWorkbenchIdentity(t, "original", spacedKeyPassphrase), writeWorkbenchIdentity(t, "other", "other")})
		original, other := state.identities[0], state.identities[1]
		v := state.secrets.vault
		if err := v.Set(passphraseSecretName(original.Path), spacedKeyPassphrase); err != nil {
			t.Fatal(err)
		}
		if err := v.LegacyForTests("legacy"); err != nil {
			t.Fatal(err)
		}
		state.selectedIdentityID = original.ID
		state.openKeyPassphraseForm()
		if state.modal != modalVaultUnlock || state.form.run != nil {
			t.Fatal("must unlock before editing a passphrase")
		}
		state.selectedIdentityID = other.ID
		if removed {
			state.identities = state.identities[1:]
		}
		state.secrets.unlock.Insert("legacy")
		state.submitVaultUnlock()
		if removed {
			if state.modal != modalNone || state.form.run != nil {
				t.Fatal("removed identity reopened after unlock")
			}
			checkKeyPassphrase(t, state, original, spacedKeyPassphrase)
		} else {
			if state.modal != modalForm || state.form.value(0) != spacedKeyPassphrase || state.selectedIdentityID != other.ID {
				t.Fatal("unlock did not reopen the original identity")
			}
			state.form.set(0, "")
			state.submitForm()
			checkKeyPassphrase(t, state, original, "")
		}
		checkKeyPassphrase(t, state, other, "")
	}
}

func TestKeyPassphraseFormRejectsUnavailableIdentity(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stored      bool
		replacement []byte
		securityKey bool
	}{
		{name: "removed file"},
		{name: "removed stored key", stored: true},
		{name: "plain key", replacement: identityPEM(t, "")},
		{name: "security key", stored: true, replacement: encryptedSecurityKeyPEM(), securityKey: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			identity := selectKeyForPassphrase(t, state, tc.stored, []byte(pkcs8KeyText(t)))
			state.openKeyPassphraseForm()
			if state.modal != modalForm {
				t.Fatal("missing passphrase form")
			}
			v := state.secrets.vault
			var paths []string
			switch {
			case tc.stored && tc.replacement == nil:
				if err := v.Delete(identity.Path); err != nil {
					t.Fatal(err)
				}
			case tc.stored:
				if err := v.Set(identity.Path, marshalStoredKey(storedKey{Name: identity.Name, Key: string(tc.replacement)})); err != nil {
					t.Fatal(err)
				}
			case tc.replacement != nil:
				if err := os.WriteFile(identity.Path, tc.replacement, 0o600); err != nil {
					t.Fatal(err)
				}
				paths = []string{identity.Path}
			}
			state.restoreIdentities(paths)
			if tc.replacement != nil {
				if len(state.identities) != 1 || state.identities[0].Error != "" ||
					state.identities[0].SecurityKey != tc.securityKey || state.identities[0].Encrypted != tc.securityKey {
					t.Fatal("replacement key was not loaded")
				}
			} else if len(state.identities) != 0 {
				t.Fatal("removed key is still listed")
			}

			checkRejected := func(input, wantSaved string) {
				t.Helper()
				state.form.set(0, input)
				state.submitForm()
				if state.modal != modalForm || state.form.dialogError != state.messages.AuthKeyUnavailable || state.form.value(0) != input {
					t.Fatalf("unavailable key: modal %v, error %q", state.modal, state.form.dialogError)
				}
				checkKeyPassphrase(t, state, identity, wantSaved)
			}
			checkRejected(pkcs8Passphrase, "")
			// An empty retry must not remove a secret saved by another window.
			if err := v.Set(passphraseSecretName(identity.Path), pkcs8Passphrase); err != nil {
				t.Fatal(err)
			}
			checkRejected("", pkcs8Passphrase)
		})
	}
}

func TestKeyPassphraseFormRemovalDuringUnlock(t *testing.T) {
	state := newTestState(t, testOptions(t))
	target := selectKeyForPassphrase(t, state, false, []byte(pkcs8KeyText(t)))
	state.openKeyPassphraseForm()
	state.form.set(0, pkcs8Passphrase)
	if err := state.secrets.vault.LegacyForTests("legacy"); err != nil {
		t.Fatal(err)
	}
	state.submitForm()
	if state.modal != modalVaultUnlock {
		t.Fatal("expected conversion before saving the passphrase")
	}
	state.restoreIdentities(nil)
	state.secrets.unlock.Insert("legacy")
	state.submitVaultUnlock()
	if state.modal != modalNone || state.status != state.messages.AuthKeyUnavailable {
		t.Fatalf("removed key after unlock: modal %v, status %q", state.modal, state.status)
	}
	checkKeyPassphrase(t, state, target, "")
}

func TestKeyPassphraseFormRenumberedFile(t *testing.T) {
	state := newTestState(t, testOptions(t))
	target := selectKeyForPassphrase(t, state, false, []byte(pkcs8KeyText(t)))
	other := writeWorkbenchIdentity(t, "other", spacedKeyPassphrase)
	state.restoreIdentities([]string{writeWorkbenchIdentity(t, "first", ""), target.Path, other})
	state.selectedIdentityID = state.identities[1].ID
	state.openKeyPassphraseForm()
	// Removing the first file gives the old target ID to a different key.
	state.restoreIdentities([]string{target.Path, other})
	state.selectedIdentityID = state.identities[1].ID
	state.form.set(0, pkcs8Passphrase)
	state.submitForm()
	refreshed := state.identities[0]
	if state.modal != modalNone || refreshed.Path != target.Path || !refreshed.UnlockedByPassphrase || refreshed.Fingerprint != pkcs8PublicFingerprint(t) {
		t.Fatal("did not refresh the renumbered file")
	}
	checkKeyPassphrase(t, state, refreshed, pkcs8Passphrase)
	checkKeyPassphrase(t, state, state.identities[1], "")
}

func TestKeyPassphraseFormStoredVaultConversion(t *testing.T) {
	for _, stage := range []string{"open", "submit"} {
		t.Run(stage, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			key := pkcs8KeyText(t)
			target := selectKeyForPassphrase(t, state, true, []byte(key))
			v := state.secrets.vault
			if stage == "submit" {
				state.openKeyPassphraseForm()
				state.form.set(0, pkcs8Passphrase)
			}
			if err := v.Set(target.Path, marshalStoredKey(storedKey{Name: "renamed", Key: key})); err != nil {
				t.Fatal(err)
			}
			if err := v.LegacyForTests("legacy"); err != nil {
				t.Fatal(err)
			}
			if stage == "open" {
				state.openKeyPassphraseForm()
			} else {
				state.submitForm()
			}
			if state.modal != modalVaultUnlock {
				t.Fatalf("expected unlock, got modal %v, error %q", state.modal, state.form.dialogError)
			}
			state.secrets.unlock.Insert("legacy")
			state.submitVaultUnlock()
			current, ok := state.identityByID(state.selectedIdentityID)
			if !ok || current.ID == target.ID || current.Path != target.Path || current.Name != "renamed" {
				t.Fatal("conversion did not reload and renumber the stored key")
			}
			if stage == "open" {
				if state.modal != modalForm || state.form.description != fmt.Sprintf(state.messages.KeySavePassphraseFmt, current.Name) {
					t.Fatal("did not reopen the renumbered stored key")
				}
				state.form.set(0, pkcs8Passphrase)
				state.submitForm()
			}
			refreshed, ok := state.identityByID(current.ID)
			if !ok || state.modal != modalNone || !refreshed.UnlockedByPassphrase || refreshed.Fingerprint != pkcs8PublicFingerprint(t) ||
				state.status != fmt.Sprintf(state.messages.KeyPassphraseSavedFmt, current.Name) {
				t.Fatal("did not refresh the renumbered stored key after saving")
			}
			checkKeyPassphrase(t, state, refreshed, pkcs8Passphrase)
		})
	}
}
