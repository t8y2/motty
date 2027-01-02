package workbench

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
)

func TestCredentialRowContextMenuEditsOrDeletesTheRightClickedIdentity(t *testing.T) {
	for _, test := range []struct {
		name string
		item gfx.ID
	}{
		{name: "edit", item: hitCredentialEdit},
		{name: "delete", item: hitCredentialDelete},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.setActiveSection(sectionKeys)
			state.keychainTab = keychainIdentities
			state.credentials = []credential{
				{ID: "cred_first", Name: "first", User: "alice"},
				{ID: "cred_second", Name: "second", User: "bob"},
			}
			state.selectedCredentialID = "cred_first"

			canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
			row := hitCredentialRowList.At(1)
			at := hitCenter(t, canvas, row)
			result := pointer(state, gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
				Target: row, X: at.X, Y: at.Y, Viewport: gfx.Size{Width: 1400, Height: 900},
			})
			if !result.Handled || !result.Repaint {
				t.Fatalf("right-click = %+v, want handled repaint", result)
			}
			if state.selectedCredentialID != "cred_second" || !state.credentialRowMenu {
				t.Fatalf("selected=%q menu=%v; want right-clicked identity and its menu", state.selectedCredentialID, state.credentialRowMenu)
			}

			canvas, _ = paintAt(state, gfx.Size{Width: 1400, Height: 900})
			wantLabels := []string{state.messages.Credentials.Edit, state.messages.Credentials.Delete}
			for _, label := range wantLabels {
				if !canvasHasMenuRow(canvas, label) {
					t.Errorf("context menu is missing %q", label)
				}
			}

			label := state.messages.Credentials.Edit
			if test.item == hitCredentialDelete {
				label = state.messages.Credentials.Delete
			}
			clickPageMenuRow(t, state, label)
			if test.item == hitCredentialEdit {
				if state.modal != modalCredential || state.credentialForm.editing != "cred_second" {
					t.Fatalf("edit opened modal=%d for %q; want second identity", state.modal, state.credentialForm.editing)
				}
				return
			}
			if state.modal != modalDeleteRule || state.ruleDelete.kind != ruleDeleteCredential || state.ruleDelete.credential != "cred_second" {
				t.Fatalf("delete confirmation = modal %d, rule %+v; want second identity", state.modal, state.ruleDelete)
			}
		})
	}
}

func TestKeychainSelectionsStayIndependentAcrossTabs(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.identities = []identityRecord{
		{ID: 1, Path: "/keys/one", Name: "one"},
		{ID: 2, Path: "/keys/two", Name: "two"},
		{ID: 3, Path: "/keys/three", Name: "three"},
	}
	state.selectedIdentityID = 1
	state.keySelection.sync(&state.keysTable, len(state.identities), "/keys/one", func(row int) string { return state.identities[row].Path })
	state.keySelection.checked.Add(1)
	state.credentials = []credential{{ID: "cred_one", Name: "one"}, {ID: "cred_two", Name: "two"}}
	state.selectedCredentialID = "cred_one"
	state.keychainTab = keychainIdentities
	state.credentialSelection.sync(&state.credentialsTable, len(state.credentials), state.selectedCredentialID, func(row int) string { return state.credentials[row].ID })
	state.credentialSelection.checked.Add(1)

	if state.keySelection.checked.Len() != 2 || state.credentialSelection.checked.Len() != 2 {
		t.Fatalf("selection counts = keys %d, identities %d", state.keySelection.checked.Len(), state.credentialSelection.checked.Len())
	}
	if got := state.keySelection.selectedIDs(); !slices.Equal(got, []string{"/keys/one", "/keys/two"}) {
		t.Fatalf("selected key IDs = %v", got)
	}
	if got := state.credentialSelection.selectedIDs(); !slices.Equal(got, []string{"cred_one", "cred_two"}) {
		t.Fatalf("selected identity IDs = %v", got)
	}
}

func TestKeychainReviewKeepsReferencedKeysAndDeletesUnusedOnes(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.keychainTab = keychainKeys
	used := inspectIdentity(1, writeWorkbenchIdentity(t, "used", ""), state.keyMessages(), state.secrets.vault)
	free := inspectIdentity(2, writeWorkbenchIdentity(t, "free", ""), state.keyMessages(), state.secrets.vault)
	state.identities = []identityRecord{used, free}
	state.hosts = []Host{{ID: 1, CatalogID: "production", Label: "production", Address: "production.example.com", User: "deploy", Port: 22, Auth: authPrivateKey, Identity: used.Fingerprint}}
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	state.syncKeyTable()
	state.keySelection.checked.Add(1)

	state.askDeleteSelectedKeys()
	if state.modal != modalDeleteRule || !state.keychainDeleteReview.confirm {
		t.Fatalf("key removal review = %+v, modal %d", state.keychainDeleteReview, state.modal)
	}
	if got := state.eligibleKeyPaths(state.keychainDeleteReview.ids); !slices.Equal(got, []string{free.Path}) {
		t.Fatalf("eligible paths = %v", got)
	}
	if got := state.keychainDeleteReview.ids; !slices.Equal(got, []string{used.Path, free.Path}) {
		t.Fatalf("reviewed paths = %v", got)
	}
	if !state.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm) {
		t.Fatal("review confirmation was not handled")
	}
	if len(state.identities) != 1 || state.identities[0].Path != used.Path {
		t.Fatalf("identities after confirmation = %+v", state.identities)
	}
}

func TestKeychainDeleteRechecksReferencesAndRollsBackOnSaveFailure(t *testing.T) {
	t.Run("new host reference", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.setActiveSection(sectionKeys)
		path := writeWorkbenchIdentity(t, "newly-used", "")
		identity := inspectIdentity(1, path, state.keyMessages(), state.secrets.vault)
		state.identities = []identityRecord{identity}
		state.selectedIdentityID = identity.ID
		state.keySelection.rows = []string{identity.Path}
		state.keySelection.checked.Add(0)
		state.keySelection.initialized = true
		if err := state.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		state.askDeleteSelectedKeys()
		state.hosts[0].Auth, state.hosts[0].Identity = authPrivateKey, identity.Fingerprint
		if err := state.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if !state.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm) {
			t.Fatal("confirmation was not handled")
		}
		if len(state.identities) != 1 || state.identities[0].Path != path {
			t.Fatalf("newly referenced key was removed: %+v", state.identities)
		}
	})

	t.Run("new reference in another window", func(t *testing.T) {
		_, options := newWorld(t)
		seed := newTestState(t, options)
		path := writeWorkbenchIdentity(t, "race", "")
		identity := inspectIdentity(1, path, seed.keyMessages(), seed.secrets.vault)
		seed.identities = []identityRecord{identity}
		seed.selectedIdentityID = identity.ID
		if err := seed.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		first := newTestState(t, options)
		second := newTestState(t, options)
		if len(first.identities) != 1 || len(second.identities) != 1 {
			t.Fatalf("key fixture not restored: first=%+v second=%+v", first.identities, second.identities)
		}
		first.syncKeyTable()
		first.askDeleteSelectedKeys()
		second.hosts[0].Auth, second.hosts[0].Identity = authPrivateKey, identity.Fingerprint
		if err := second.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		other := newTestState(t, options)
		if len(other.hosts) == 0 || other.hosts[0].Identity != identity.Fingerprint {
			t.Fatalf("second window did not persist the key reference: %+v; status=%q", other.hosts, second.status)
		}
		first.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm)
		if len(first.identities) != 1 || first.identities[0].Path != path {
			t.Fatalf("concurrent key reference was removed: identities=%+v hosts=%+v status=%q", first.identities, first.hosts, first.status)
		}
	})

	t.Run("concurrent credential update", func(t *testing.T) {
		_, options := newWorld(t)
		seed := newTestState(t, options)
		seed.credentials = []credential{{ID: "cred_race", Name: "race", User: "deploy"}}
		seed.hosts[0].Credential, seed.hosts[0].User = "cred_race", ""
		if err := seed.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		first := newTestState(t, options)
		second := newTestState(t, options)
		first.keychainTab = keychainIdentities
		first.credentialSelection.sync(&first.credentialsTable, len(first.credentials), first.credentials[0].ID, func(row int) string { return first.credentials[row].ID })
		first.credentialSelection.checked.Add(0)
		if err := first.secrets.vault.Set(credentialSecretName("cred_race"), "shared-password"); err != nil {
			t.Fatal(err)
		}
		first.askDeleteSelectedCredentials()
		if err := second.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		second.credentials[0].User = "deployer2"
		if err := second.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		first.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm)
		if len(first.credentials) != 0 || first.hosts[0].Credential != "" || first.hosts[0].User != "deployer2" {
			t.Fatalf("identity deletion lost the latest host fallback: credentials=%+v host=%+v status=%q", first.credentials, first.hosts[0], first.status)
		}
	})

	t.Run("save failure", func(t *testing.T) {
		state := newTestState(t, freshOptions(t))
		state.setActiveSection(sectionKeys)
		const passphrase = "transaction-passphrase"
		if message := state.generateKey("transaction", passphrase, true); message != "" {
			t.Fatal(message)
		}
		identity, ok := state.identityByID(state.selectedIdentityID)
		if !ok || !identity.Stored {
			t.Fatalf("generated key = %+v, found %v", identity, ok)
		}
		passphraseName := passphraseSecretName(identity.Path)
		state.pauseSave++
		state.askDeleteSelectedKeys()
		state.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm)
		state.pauseSave--
		if len(state.identities) != 1 || state.identities[0].Path != identity.Path {
			t.Fatalf("metadata after failed save = %+v", state.identities)
		}
		if value, found, err := state.secrets.vault.Get(identity.Path); err != nil || !found {
			t.Fatalf("stored key after failed save = %q found=%v err=%v", value, found, err)
		}
		if value, found, err := state.secrets.vault.Get(passphraseName); err != nil || !found || value != passphrase {
			t.Fatalf("passphrase after failed save = %q found=%v err=%v", value, found, err)
		}
	})

	t.Run("lost vault key", func(t *testing.T) {
		_, options := newWorld(t)
		keys := options.Keystore.(*memKeys)
		state := newTestState(t, options)
		state.credentials = []credential{{ID: "cred_lost", Name: "lost", User: "deploy"}}
		state.hosts[0].Credential, state.hosts[0].User = "cred_lost", ""
		if err := state.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		loseVaultKey(t, state, keys, credentialSecretName("cred_lost"), "lost password")
		state.keychainTab = keychainIdentities
		state.credentialSelection.sync(&state.credentialsTable, len(state.credentials), "cred_lost", func(row int) string { return state.credentials[row].ID })
		state.credentialSelection.checked.Add(0)
		state.credentialSelection.rows = []string{"cred_lost"}
		state.keychainDeleteReview = keychainDeleteReview{ids: []string{"cred_lost"}, confirm: true}
		state.modal = modalDeleteRule
		state.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm)
		if len(state.credentials) != 0 || state.hosts[0].Credential != "" || state.hosts[0].User != "deploy" {
			t.Fatalf("lost-key deletion state: credentials=%+v host=%+v", state.credentials, state.hosts[0])
		}
	})
}

func TestKeychainTableSupportsPrimaryAndShiftSelection(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.identities = []identityRecord{
		{ID: 1, Path: "/keys/one", Name: "one"},
		{ID: 2, Path: "/keys/two", Name: "two"},
		{ID: 3, Path: "/keys/three", Name: "three"},
	}
	state.selectedIdentityID = state.identities[0].ID
	viewport := gfx.Size{Width: 1400, Height: 900}
	canvas, _ := paintAt(state, viewport)
	clickRow := func(row int, modifiers gfx.Modifiers) {
		t.Helper()
		id := hitKeyRowList.At(row)
		clickCanvas := canvas
		clickCanvas.BeginEventPass(id, gfx.ClickInfo{Modifiers: modifiers, Clicks: 1})
		state.Paint(clickCanvas, viewport)
		clickCanvas.EndEventPass()
		clickCanvas.RunAfterPaint()
		canvas, _ = paintAt(state, viewport)
	}
	clickRow(0, 0)
	clickRow(1, keymap.Primary)
	if state.keySelection.checked.Len() != 2 || !state.keySelection.checked.Has(0) || !state.keySelection.checked.Has(1) {
		t.Fatalf("Primary selection: len=%d rows=%v,%v", state.keySelection.checked.Len(), state.keySelection.checked.Has(0), state.keySelection.checked.Has(1))
	}
	clickRow(2, gfx.ModifierShift)
	if state.keySelection.checked.Len() < 2 || !state.keySelection.checked.Has(1) || !state.keySelection.checked.Has(2) {
		t.Fatalf("Shift range selection: len=%d rows=%v,%v,%v", state.keySelection.checked.Len(), state.keySelection.checked.Has(0), state.keySelection.checked.Has(1), state.keySelection.checked.Has(2))
	}
	if state.selectedIdentityID != state.identities[2].ID {
		t.Fatalf("detail cursor selected key %d; want %d", state.selectedIdentityID, state.identities[2].ID)
	}
}

func TestCredentialTableSupportsPrimaryAndShiftSelection(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.keychainTab = keychainIdentities
	state.credentials = []credential{
		{ID: "one", Name: "one", User: "alice"},
		{ID: "two", Name: "two", User: "bob"},
		{ID: "three", Name: "three", User: "carol"},
	}
	state.selectedCredentialID = "one"
	viewport := gfx.Size{Width: 1400, Height: 900}
	canvas, _ := paintAt(state, viewport)
	clickRow := func(row int, modifiers gfx.Modifiers) {
		t.Helper()
		clickCanvas := canvas
		clickCanvas.BeginEventPass(hitCredentialRowList.At(row), gfx.ClickInfo{Modifiers: modifiers, Clicks: 1})
		state.Paint(clickCanvas, viewport)
		clickCanvas.EndEventPass()
		clickCanvas.RunAfterPaint()
		canvas, _ = paintAt(state, viewport)
	}
	clickRow(0, 0)
	clickRow(1, keymap.Primary)
	if state.credentialSelection.checked.Len() != 2 || !state.credentialSelection.checked.Has(0) || !state.credentialSelection.checked.Has(1) {
		t.Fatalf("Primary selection: len=%d rows=%v,%v", state.credentialSelection.checked.Len(), state.credentialSelection.checked.Has(0), state.credentialSelection.checked.Has(1))
	}
	if !state.clickCredentialPage(hitCredentialClearSelection) || state.credentialSelection.checked.Len() != 0 {
		t.Fatalf("clear selection: selected=%v", state.credentialSelection.selectedIDs())
	}
	canvas, _ = paintAt(state, viewport)
	clickRow(2, gfx.ModifierShift)
	if state.credentialSelection.checked.Len() != 2 || !state.credentialSelection.checked.Has(1) || !state.credentialSelection.checked.Has(2) {
		t.Fatalf("Shift selection: len=%d rows=%v,%v,%v", state.credentialSelection.checked.Len(), state.credentialSelection.checked.Has(0), state.credentialSelection.checked.Has(1), state.credentialSelection.checked.Has(2))
	}
	if state.selectedCredentialID != "three" {
		t.Fatalf("detail cursor selected %q, want three", state.selectedCredentialID)
	}
}

func TestKeychainSelectionKeepsRecordAcrossReorder(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.keySelection.rows = []string{"/keys/one", "/keys/two", "/keys/three"}
	state.keySelection.checked.Add(0)
	state.keySelection.checked.Add(2)
	state.keySelection.active = "/keys/three"
	state.keySelection.initialized = true
	state.identities = []identityRecord{{ID: 3, Path: "/keys/three"}, {ID: 2, Path: "/keys/two"}, {ID: 1, Path: "/keys/one"}}
	state.keySelection.sync(&state.keysTable, len(state.identities), "/keys/three", func(row int) string { return state.identities[row].Path })
	if !slices.Equal(state.keySelection.selectedIDs(), []string{"/keys/three", "/keys/one"}) {
		t.Fatalf("selected IDs after reorder = %v", state.keySelection.selectedIDs())
	}
	if state.keysTable.Selected() != 0 || state.keySelection.active != "/keys/three" {
		t.Fatalf("cursor after reorder = row %d active %q", state.keysTable.Selected(), state.keySelection.active)
	}
}

func TestSelectedPublicKeysCopyInTableOrder(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.identities = []identityRecord{
		{ID: 1, Path: "/keys/first", Name: "first", PublicKey: "ssh-ed25519 AAAA first"},
		{ID: 2, Path: "/keys/second", Name: "second", PublicKey: "ssh-ed25519 BBBB second"},
		{ID: 3, Path: "/keys/third", Name: "third", PublicKey: "ssh-ed25519 CCCC third"},
	}
	state.keySelection.rows = []string{"/keys/first", "/keys/second", "/keys/third"}
	state.keySelection.checked.Add(2)
	state.keySelection.checked.Add(0)
	want := "ssh-ed25519 AAAA first\nssh-ed25519 CCCC third"
	state.options.SetClipboardText = func(got string) error {
		if got != want {
			t.Fatalf("clipboard text = %q, want %q", got, want)
		}
		return nil
	}
	state.copySelectedPublicKeys()
}

func TestRightClickingSelectedIdentityKeepsTheBatch(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.keychainTab = keychainIdentities
	state.credentials = []credential{{ID: "one", Name: "one"}, {ID: "two", Name: "two"}}
	state.credentialSelection.rows = []string{"one", "two"}
	state.credentialSelection.active = "one"
	state.credentialSelection.initialized = true
	state.credentialSelection.checked.Add(0)
	state.credentialSelection.checked.Add(1)
	state.selectedCredentialID = "one"
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	row := hitCredentialRowList.At(1)
	at := hitCenter(t, canvas, row)
	result := pointer(state, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: row,
		X: at.X, Y: at.Y, Viewport: gfx.Size{Width: 1400, Height: 900},
	})
	if !result.Handled || state.credentialSelection.checked.Len() != 2 {
		t.Fatalf("right-click result=%+v selected=%v", result, state.credentialSelection.selectedIDs())
	}
	clickPageMenuRow(t, state, state.messages.Credentials.Delete)
	if len(state.keychainDeleteReview.ids) != 2 {
		t.Fatalf("row-menu delete reviewed %v; want both selected identities", state.keychainDeleteReview.ids)
	}
}

func TestRightClickingSelectedKeyKeepsBatchDeleteInContextMenu(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionKeys)
	state.identities = []identityRecord{
		{ID: 1, Path: "/keys/one", Name: "one"},
		{ID: 2, Path: "/keys/two", Name: "two"},
	}
	state.selectedIdentityID = 1
	state.keySelection.rows = []string{"/keys/one", "/keys/two"}
	state.keySelection.active = "/keys/one"
	state.keySelection.initialized = true
	state.keySelection.checked.Add(0)
	state.keySelection.checked.Add(1)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	row := hitKeyRowList.At(1)
	at := hitCenter(t, canvas, row)
	result := pointer(state, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: row,
		X: at.X, Y: at.Y, Viewport: gfx.Size{Width: 1400, Height: 900},
	})
	if !result.Handled || state.keySelection.checked.Len() != 2 {
		t.Fatalf("right-click result=%+v selected=%v", result, state.keySelection.selectedIDs())
	}
	clickPageMenuRow(t, state, state.messages.KeyRemove)
	if len(state.keychainDeleteReview.ids) != 2 || state.modal != modalDeleteRule {
		t.Fatalf("row-menu delete reviewed %v with modal %d; want batch review", state.keychainDeleteReview.ids, state.modal)
	}
}

func TestKeychainMultiSelectLayoutFitsNarrowAndWideWindows(t *testing.T) {
	for _, size := range []gfx.Size{{Width: 460, Height: 640}, {Width: 620, Height: 700}, {Width: 720, Height: 760}, {Width: 1400, Height: 900}} {
		t.Run(fmt.Sprintf("%dx%d", int(size.Width), int(size.Height)), func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.setActiveSection(sectionKeys)
			state.identities = []identityRecord{{ID: 1, Path: "/keys/one", Name: "one"}, {ID: 2, Path: "/keys/two", Name: "two"}}
			state.selectedIdentityID = 1
			state.keySelection.sync(&state.keysTable, len(state.identities), "/keys/one", func(row int) string { return state.identities[row].Path })
			state.keySelection.checked.Add(1)
			state.Paint(&gfx.Canvas{}, size)
			canvas, _ := paintAt(state, size)
			keySnapshot := app.Snapshot{Width: int(size.Width), Height: int(size.Height), Texts: canvas.Texts(), Hits: canvas.Hits()}
			if problems := headless.CheckLayout(keySnapshot); len(problems) != 0 {
				t.Fatalf("key table layout at %v: %+v", size, problems)
			}
			keyCount := fmt.Sprintf(state.messages.Keychain.SelectedFmt, state.keySelection.checked.Len())
			if !slices.ContainsFunc(keySnapshot.Texts, func(text gfx.Text) bool { return text.Value == keyCount }) {
				t.Fatalf("key selection count %q is missing at %v", keyCount, size)
			}
			state.keychainTab = keychainIdentities
			state.credentials = []credential{{ID: "one", Name: "one", User: "alice"}, {ID: "two", Name: "two", User: "bob"}}
			state.selectedCredentialID = "one"
			state.credentialSelection.sync(&state.credentialsTable, len(state.credentials), "one", func(row int) string { return state.credentials[row].ID })
			state.Paint(&gfx.Canvas{}, size)
			canvas, _ = paintAt(state, size)
			snapshot := app.Snapshot{Width: int(size.Width), Height: int(size.Height), Texts: canvas.Texts(), Hits: canvas.Hits()}
			if problems := headless.CheckLayout(snapshot); len(problems) != 0 {
				t.Fatalf("identity table layout at %v: %+v", size, problems)
			}
			identityCount := fmt.Sprintf(state.messages.Credentials.Selection.SelectedFmt, state.credentialSelection.checked.Len())
			if !slices.ContainsFunc(snapshot.Texts, func(text gfx.Text) bool { return text.Value == identityCount }) {
				t.Fatalf("identity selection count %q is missing at %v", identityCount, size)
			}
		})
	}
}

func TestSelectedCredentialDeletionUnlinksHostsAndRemovesPasswords(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.credentials = []credential{{ID: "cred_batch", Name: "batch", User: "deploy"}}
	state.hosts[0].Credential = "cred_batch"
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(credentialSecretName("cred_batch"), "saved-password"); err != nil {
		t.Fatal(err)
	}
	state.credentialSelection.rows = []string{"cred_batch"}
	state.credentialSelection.checked.Add(0)
	state.credentialSelection.active = "cred_batch"
	state.credentialSelection.initialized = true
	state.keychainDeleteReview = keychainDeleteReview{ids: []string{"cred_batch"}, confirm: true}
	state.modal = modalDeleteRule
	if !state.clickKeychainDeleteReview(hitKeysDeleteReviewConfirm) {
		t.Fatal("confirmation was not handled")
	}
	if len(state.credentials) != 0 {
		t.Fatalf("credentials after delete = %+v", state.credentials)
	}
	if host := state.hosts[0]; host.Credential != "" || host.User != "deploy" {
		t.Fatalf("host after identity deletion = %+v", host)
	}
	if _, found, err := state.secrets.vault.Get(credentialSecretName("cred_batch")); err != nil || found {
		t.Fatalf("password remains after deletion: found=%v err=%v", found, err)
	}
}
