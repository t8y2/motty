package workbench

import (
	"os"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/sshconn"
)

// showIdentities opens the Keychain page on its identities tab.
func showIdentities(state *State) {
	state.activeSection = sectionKeys
	state.keychainTab = keychainIdentities
	state.modal = modalNone
}

// addCredential makes a shared password on the Keychain page, the way the user does.
func addCredential(t *testing.T, state *State, name, password string) credential {
	t.Helper()
	showIdentities(state)
	state.Click(hitCredentialAdd)
	typeInto(state, hitCredentialName, name)
	typeInto(state, hitCredentialPassword, password)
	state.Click(hitCredentialSubmit)
	if state.modal != modalNone {
		t.Fatalf("the dialog stayed open: %q", state.credentialForm.dialogError)
	}
	entry, ok := state.credentials[len(state.credentials)-1], true
	if !ok || entry.Name != name {
		t.Fatalf("credentials = %+v", state.credentials)
	}
	return entry
}

// useCredential edits a host so that it takes its password from a saved one.
func useCredential(t *testing.T, state *State, host Host, entry credential) {
	t.Helper()
	state.activeSection = sectionHosts
	state.Click(hitHostList.At(int(host.ID)))
	state.Click(hitEditHost)
	index := -1
	for position, have := range state.credentials {
		if have.ID == entry.ID {
			index = position
		}
	}
	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialItemList.At(index))
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("the host was not saved: %q", state.dialogError)
	}
}

func hostLabeled(t *testing.T, state *State, label string) Host {
	t.Helper()
	return savedHostNamed(t, state, label)
}

func askStagingForPassword(state *State, fake *fakeConn, attempt int) {
	fake.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt = sshconn.PhasePasswordPrompt, attempt
		s.Questions = []sshconn.Question{{Secret: true}}
		s.Endpoint = sshconn.Endpoint{Host: "staging.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
}

func connectHost(t *testing.T, state *State, world *world, label string) *fakeConn {
	t.Helper()
	state.activeSection = sectionHosts
	state.selectedHostID = hostLabeled(t, state, label).ID
	return connect(t, state, world)
}

func TestASavedPasswordIsKeptInTheVaultNotTheStateFile(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	entry := addCredential(t, state, "Internal", "s3cret-shared")
	if value, found := vaultValue(t, state, credentialSecretName(entry.ID)); !found || value != "s3cret-shared" {
		t.Fatalf("the vault holds %q, %v", value, found)
	}
	data, err := os.ReadFile(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "s3cret-shared") {
		t.Fatal("the password reached the state file")
	}
	restarted := newTestState(t, options)
	if len(restarted.credentials) != 1 || restarted.credentials[0] != entry {
		t.Fatalf("after a restart: %+v", restarted.credentials)
	}
}

func TestHostsShareASavedPasswordAndChangingItReachesBoth(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	// This test covers credentials on new connections, not the separate
	// preference that reuses an already-open host session.
	state.startupReuse = false
	entry := addCredential(t, state, "Internal", "first-password")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)
	useCredential(t, state, hostLabeled(t, state, "Staging"), entry)
	if got := hostLabeled(t, state, "Staging").Credential; got != entry.ID {
		t.Fatalf("Staging uses %q", got)
	}
	if _, found := vaultValue(t, state, hostSecretName(hostLabeled(t, state, "Production").CatalogID, hostPasswordPart)); found {
		t.Fatal("choosing a shared password wrote a password of the host's own")
	}

	prod := connectHost(t, state, world, "Production")
	askForPassword(state, prod, 1)
	if state.modal != modalNone || len(prod.passwords) != 1 || prod.passwords[0] != "first-password" {
		t.Fatalf("Production: modal %d, sent %v", state.modal, prod.passwords)
	}
	staging := connectHost(t, state, world, "Staging")
	askStagingForPassword(state, staging, 1)
	if len(staging.passwords) != 1 || staging.passwords[0] != "first-password" {
		t.Fatalf("Staging sent %v", staging.passwords)
	}

	// One change, both follow.
	showIdentities(state)
	state.selectedCredentialID = state.credentials[0].ID
	state.Click(hitCredentialEdit)
	if got := state.credentialForm.password.String(); got != "first-password" {
		t.Fatalf("the edit dialog shows %q, want what is saved", got)
	}
	state.credentialForm.password = text.Editor{}
	typeInto(state, hitCredentialPassword, "second-password")
	state.Click(hitCredentialSubmit)
	if state.modal != modalNone {
		t.Fatalf("the edit was refused: %q", state.credentialForm.dialogError)
	}
	again := connectHost(t, state, world, "Production")
	askForPassword(state, again, 1)
	if len(again.passwords) != 1 || again.passwords[0] != "second-password" {
		t.Fatalf("after the change Production sent %v", again.passwords)
	}
}

func TestTheUseOfASavedPasswordSurvivesARestart(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	entry := addCredential(t, state, "Internal", "pw")
	useCredential(t, state, hostLabeled(t, state, "Router"), entry)
	restarted := newTestState(t, options)
	if got := hostLabeled(t, restarted, "Router").Credential; got != entry.ID {
		t.Fatalf("Router uses %q after a restart, want %q", got, entry.ID)
	}
}

func TestASharedPasswordTheServerRefusesIsKeptForTheOtherHosts(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	entry := addCredential(t, state, "Internal", "pw")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)

	fake := connectHost(t, state, world, "Production")
	askForPassword(state, fake, 1)
	askForPassword(state, fake, 2) // this host's password is different
	if state.modal != modalPassword {
		t.Fatalf("modal %d, want the password dialog", state.modal)
	}
	if value, found := vaultValue(t, state, credentialSecretName(entry.ID)); !found || value != "pw" {
		t.Fatalf("one host's refusal changed the shared password: %q, %v", value, found)
	}
	if state.secrets.canSave {
		t.Fatal("the prompt offered to overwrite a shared password with what one host was given")
	}
}

func TestDeletingASavedPasswordReleasesItsHostsAndRemovesTheSecret(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	entry := addCredential(t, state, "Internal", "pw")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)

	showIdentities(state)
	state.selectedCredentialID = state.credentials[0].ID
	state.Click(hitCredentialDelete)
	if state.modal != modalDeleteRule || state.ruleDelete.uses != 1 {
		t.Fatalf("modal %d, uses %d", state.modal, state.ruleDelete.uses)
	}
	state.Click(hitRuleDeleteConfirm)
	if len(state.credentials) != 0 {
		t.Fatalf("credentials = %+v", state.credentials)
	}
	if _, found := vaultValue(t, state, credentialSecretName(entry.ID)); found {
		t.Fatal("the secret of a deleted shared password stayed in the vault")
	}
	if got := hostLabeled(t, state, "Production").Credential; got != "" {
		t.Fatalf("Production still names the deleted password: %q", got)
	}
}

func TestAHostWhoseSavedPasswordIsGoneFallsBackToItsOwn(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	prod := hostLabeled(t, state, "Production")
	state.hosts[state.hostIndex(prod.ID)].Credential = "cred_missing"
	if err := state.secrets.vault.Set(prodPasswordName, "own"); err != nil {
		t.Fatal(err)
	}
	fake := connectHost(t, state, world, "Production")
	askForPassword(state, fake, 1)
	if len(fake.passwords) != 1 || fake.passwords[0] != "own" {
		t.Fatalf("sent %v, want the host's own password", fake.passwords)
	}
}

func TestASavedPasswordNeedsANameAndAPassword(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addCredential(t, state, "Internal", "pw")
	state.Click(hitCredentialAdd)
	state.Click(hitCredentialSubmit)
	if state.modal != modalCredential || state.credentialForm.dialogError != state.messages.Credentials.ErrorName {
		t.Fatalf("an empty name: modal %d, %q", state.modal, state.credentialForm.dialogError)
	}
	// A name that differs only in case is another identity, shown as written.
	typeInto(state, hitCredentialName, "internal")
	state.Click(hitCredentialSubmit)
	if state.credentialForm.dialogError != state.messages.Credentials.ErrorPassword {
		t.Fatalf("an empty password: %q", state.credentialForm.dialogError)
	}
	typeInto(state, hitCredentialPassword, "x")
	state.Click(hitCredentialSubmit)
	if state.modal != modalNone || len(state.credentials) != 2 || state.credentials[1].Name != "internal" {
		t.Fatalf("a name in another case was refused: modal %d, identities %+v", state.modal, state.credentials)
	}
	// The name itself is still unique.
	state.Click(hitCredentialAdd)
	typeInto(state, hitCredentialName, "internal")
	typeInto(state, hitCredentialPassword, "y")
	state.Click(hitCredentialSubmit)
	if state.modal != modalCredential || state.credentialForm.dialogError != state.messages.Credentials.ErrorNameTaken {
		t.Fatalf("a repeated name: modal %d, %q", state.modal, state.credentialForm.dialogError)
	}
}

func TestTheHostFormOffersTheChoiceEvenWhenNothingIsSaved(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	clickHostAction(state, hitEditHost)
	if !state.hostOffersCredential() {
		t.Fatal("the form offers no way to make the first identity")
	}
	state.modal = modalNone
	addCredential(t, state, "Internal", "pw")
	state.activeSection = sectionHosts
	clickHostAction(state, hitEditHost)
	if !state.hostOffersCredential() {
		t.Fatal("the form does not offer the shared password")
	}
	state.editor.auth = authPrivateKey
	if state.hostOffersCredential() {
		t.Fatal("a host that signs in with a key was offered a password")
	}
}

func TestAnIdentityMadeFromTheHostFormIsChosenWhenItSaves(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	clickHostAction(state, hitEditHost)
	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialNew)
	if state.modal != modalCredential {
		t.Fatalf("modal %d, want the identity dialog over the host form", state.modal)
	}
	typeInto(state, hitCredentialName, "Made here")
	typeInto(state, hitCredentialUser, "ops")
	typeInto(state, hitCredentialPassword, "pw")
	state.Click(hitCredentialSubmit)
	if state.modal != modalNewHost {
		t.Fatalf("modal %d after saving, want the host form back", state.modal)
	}
	if len(state.credentials) != 1 || state.editor.credential != state.credentials[0].ID {
		t.Fatalf("the form chose %q, identities %+v", state.editor.credential, state.credentials)
	}
	if !state.hostTakesCredential() {
		t.Fatal("the host form does not take the identity it made")
	}
}

func TestCancellingAnIdentityMadeFromTheHostFormReturnsWithoutOne(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	clickHostAction(state, hitEditHost)
	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialNew)
	state.Click(hitCredentialCancel)
	if state.modal != modalNewHost {
		t.Fatalf("modal %d after cancelling, want the host form back", state.modal)
	}
	if len(state.credentials) != 0 || state.editor.credential != "" {
		t.Fatalf("identities %+v, the form chose %q", state.credentials, state.editor.credential)
	}
}

// drawDialogPage draws a dialog declaration in a page of its own, as the
// window's page declares it, for tests of the page's event pass.
func drawDialogPage(t *testing.T, state *State, view func()) (*ui.Page, *gfx.Canvas) {
	t.Helper()
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: shellPageRoot, Theme: &state.theme, View: view})
	state.chrome.windowPage = page
	canvas := &gfx.Canvas{}
	page.Draw(canvas, gfx.Rect{Width: 1400, Height: 900}, view)
	return page, canvas
}

// snapshotButton finds the painted button a label names in a headless snapshot,
// for a dialog whose buttons the page names by place.
func snapshotButton(snapshot app.Snapshot, label string) (gfx.Hit, bool) {
	for _, hit := range snapshot.Hits {
		if hit.Label == label && hit.Role == gfx.RoleButton && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// pageHitByLabel finds the hit a page painted with label.
func pageHitByLabel(t *testing.T, canvas *gfx.Canvas, label string) gfx.Hit {
	t.Helper()
	var fallback gfx.Hit
	for _, hit := range canvas.Hits() {
		if hit.Label != label || hit.ID.IsZero() {
			continue
		}
		if hit.Role == gfx.RoleButton {
			return hit
		}
		if fallback.ID.IsZero() {
			fallback = hit
		}
	}
	if !fallback.ID.IsZero() {
		return fallback
	}
	t.Fatalf("no painted control named %q", label)
	return gfx.Hit{}
}

// clickPageHit delivers an event pass on a page hit, repaints the page and runs
// the window's click dispatch for the target, as state.Paint's AfterPaint does.
func clickPageHit(t *testing.T, state *State, page *ui.Page, canvas *gfx.Canvas, view func(), hit gfx.Hit) {
	t.Helper()
	canvas.Reset()
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	page.Draw(canvas, gfx.Rect{Width: 1400, Height: 900}, view)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// TestCredentialDialogPageServesItsFieldsAndSaves drives the shared-password
// dialog through the workbench page: the fields are the page's editors and the
// Save button is a page control read in the event pass.
func TestCredentialDialogPageServesItsFieldsAndSaves(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openCredentialDialog("")
	view := func() { state.declareCredentialDialog() }
	page, canvas := drawDialogPage(t, state, view)
	config := desktop.Configure(page, app.Config{})
	name := config.TextInput(app.TextInputContext{ID: hitCredentialName})
	if name == nil || name.Editor != &state.credentialForm.name {
		t.Fatalf("the page does not serve the name field: %+v", name)
	}
	password := config.TextInput(app.TextInputContext{ID: hitCredentialPassword})
	if password == nil || password.Editor != &state.credentialForm.password {
		t.Fatalf("the page does not serve the password field: %+v", password)
	}
	name.Editor.Insert("Page password")
	password.Editor.Insert("s3cret")
	save := pageHitByLabel(t, canvas, state.messages.Credentials.Save)
	clickPageHit(t, state, page, canvas, view, save)
	if state.modal != modalNone {
		t.Fatalf("Save left the dialog open: %q", state.credentialForm.dialogError)
	}
	if len(state.credentials) != 1 || state.credentials[0].Name != "Page password" {
		t.Fatalf("credentials after the page save = %+v", state.credentials)
	}
}

// addIdentity makes an identity with a login name on the Keychain page.
func addIdentity(t *testing.T, state *State, name, user, password string) credential {
	t.Helper()
	showIdentities(state)
	state.Click(hitCredentialAdd)
	typeInto(state, hitCredentialName, name)
	typeInto(state, hitCredentialUser, user)
	typeInto(state, hitCredentialPassword, password)
	state.Click(hitCredentialSubmit)
	if state.modal != modalNone {
		t.Fatalf("the dialog stayed open: %q", state.credentialForm.dialogError)
	}
	return state.credentials[len(state.credentials)-1]
}

// clearHostUser empties a sample host's own login name, so the identity's name
// is the one a connection signs in with.
func clearHostUser(t *testing.T, state *State, label string) {
	t.Helper()
	index := state.hostIndex(hostLabeled(t, state, label).ID)
	state.hosts[index].User = ""
}

func TestAHostSignsInWithTheLoginNameOfItsIdentity(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	entry := addIdentity(t, state, "Deploy", "ops", "pw")
	clearHostUser(t, state, "Production")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)

	prod := connectHost(t, state, world, "Production")
	askForPassword(state, prod, 1)
	if got := world.configs[len(world.configs)-1].User; got != "ops" {
		t.Fatalf("signed in as %q, want the identity's login name", got)
	}
}

func TestAHostsOwnLoginNameWinsOverItsIdentity(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	entry := addIdentity(t, state, "Deploy", "ops", "pw")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)

	prod := connectHost(t, state, world, "Production")
	askForPassword(state, prod, 1)
	if got := world.configs[len(world.configs)-1].User; got != "deploy" {
		t.Fatalf("signed in as %q, want the host's own login name", got)
	}
}

func TestDeletingAnIdentityKeepsItsLoginNameOnItsHosts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	entry := addIdentity(t, state, "Deploy", "ops", "pw")
	clearHostUser(t, state, "Production")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)

	state.deleteCredential(entry.ID)
	if got := hostLabeled(t, state, "Production").User; got != "ops" {
		t.Fatalf("Production signs in as %q after its identity was deleted, want ops", got)
	}
}

func TestAHostWithNoIdentityKeepsTheSystemLoginName(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	clearHostUser(t, state, "Production")
	host := hostLabeled(t, state, "Production")
	if got := state.login(host); got != state.hostCatalog.systemUser {
		t.Fatalf("login = %q, want the system user %q", got, state.hostCatalog.systemUser)
	}
}

// The host form's password field types this host's own password; only its
// arrow opens the list of identities.
func TestTheHostPasswordFieldTypesAndItsArrowOpensTheList(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addIdentity(t, state, "Deploy", "ops", "pw")
	state.activeSection = sectionHosts
	clickHostAction(state, hitEditHost)

	state.Click(hitDialogPassword)
	if state.editor.credentialOpen {
		t.Fatal("clicking the password field opened the identity list")
	}
	typeInto(state, hitDialogPassword, "own")
	if got := state.editor.password.String(); got != "own" {
		t.Fatalf("the field holds %q, want what was typed", got)
	}
	state.Click(hitDialogCredential)
	if !state.editor.credentialOpen {
		t.Fatal("the arrow did not open the identity list")
	}
}

// With an identity chosen, the field names it, and both the field and the arrow
// open the list; the clear button at its start goes back to the host's own password.
func TestAChosenIdentityOpensFromTheFieldAndClearsBack(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	entry := addIdentity(t, state, "Deploy", "ops", "pw")
	state.activeSection = sectionHosts
	clickHostAction(state, hitEditHost)
	state.editor.credential = entry.ID

	state.Click(hitDialogCredentialValue)
	if !state.editor.credentialOpen {
		t.Fatal("the chosen identity's field did not open the list")
	}
	state.editor.credentialOpen = false
	state.Click(hitDialogCredentialOwn)
	if state.editor.credential != "" {
		t.Fatalf("clear left the identity %q chosen", state.editor.credential)
	}
}

func TestIdentitiesTabSteadyStatePaintDoesNotAllocate(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addCredential(t, state, "Internal", "pw")
	showIdentities(state)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("identities steady-state paint allocations = %v", allocations)
	}
}

// TestKeyIdentitySharesKeyAndLogin guards the point of a key identity: a host
// that names it signs in with the identity's key and login name, even though its
// own login field is empty.
func TestKeyIdentitySharesKeyAndLogin(t *testing.T) {
	const fingerprint = "SHA256:test-key"
	catalog := hostCatalog{
		identities: []identityRecord{{ID: 1, Path: "/keys/id_ed25519", Name: "Work", Fingerprint: fingerprint}},
		credentials: []credential{{
			ID: "cred_key", Name: "Deploy", User: "deploy", Auth: authPrivateKey, Key: fingerprint,
		}},
	}
	host := Host{Auth: authPrivateKey, Credential: "cred_key"}
	if got := catalog.login(host); got != "deploy" {
		t.Fatalf("login = %q, want the identity's login name", got)
	}
	authentication := catalog.authenticationFor(host)
	if len(authentication.IdentityFiles) != 1 || authentication.IdentityFiles[0] != "/keys/id_ed25519" {
		t.Fatalf("identity files = %v, want the identity's key", authentication.IdentityFiles)
	}
}

// TestCredentialKeyIdentityRoundTrip guards the state file: a key identity keeps
// its key reference, a password identity writes no key fields, and a record without a
// method stays a password identity.
func TestCredentialKeyIdentityRoundTrip(t *testing.T) {
	saved := []savedCredential{
		{ID: "c1", Name: "Key", User: "deploy", Auth: "key", Key: "SHA256:abc"},
		{ID: "c2", Name: "Pw", User: "root"},
	}
	decoded := decodeCredentials(saved)
	if len(decoded) != 2 {
		t.Fatalf("decoded %d identities, want 2", len(decoded))
	}
	if !decoded[0].usesKey() || decoded[0].Key != "SHA256:abc" || decoded[0].User != "deploy" {
		t.Fatalf("key identity decoded as %+v", decoded[0])
	}
	if decoded[1].usesKey() {
		t.Fatalf("an identity without a key decoded as a key identity")
	}
	if back := decoded[0].saved(); back.Auth != "key" || back.Key != "SHA256:abc" || back.User != "deploy" {
		t.Fatalf("key identity saved as %+v", back)
	}
	if record := decoded[1].saved(); record.Auth != "" || record.Key != "" {
		t.Fatalf("a password identity wrote key fields: %+v", record)
	}
}
