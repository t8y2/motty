package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

func addCredentialWithUser(t *testing.T, state *State, name, user, password string) credential {
	t.Helper()
	showIdentities(state)
	state.Click(hitCredentialAdd)
	typeInto(state, hitCredentialName, name)
	if user != "" {
		typeInto(state, hitCredentialUser, user)
	}
	typeInto(state, hitCredentialPassword, password)
	state.Click(hitCredentialSubmit)
	if state.modal != modalNone {
		t.Fatalf("the credential dialog stayed open: %q", state.credentialForm.dialogError)
	}
	state.activeSection = sectionHosts
	return state.credentials[len(state.credentials)-1]
}

func TestPasswordDialogCredentialOrderingAndSelection(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	other := addCredentialWithUser(t, state, "OtherUser", "admin", "pw-admin")
	generic := addCredentialWithUser(t, state, "Generic", "", "pw-generic")
	matched := addCredentialWithUser(t, state, "DeployKey", "deploy", "pw-deploy")

	fake := connect(t, state, world)
	askStagingForPassword(state, fake, 1)
	if state.modal != modalPassword {
		t.Fatalf("modal = %d, want modalPassword", state.modal)
	}

	session := state.promptSession()
	candidates := state.passwordCredentialCandidates(session)
	if len(candidates) != 3 {
		t.Fatalf("candidates len = %d, want 3", len(candidates))
	}
	if candidates[0].ID != generic.ID || candidates[1].ID != matched.ID || candidates[2].ID != other.ID {
		t.Fatalf("unexpected candidate order: got [%s, %s, %s], want [%s, %s, %s]",
			candidates[0].Name, candidates[1].Name, candidates[2].Name,
			generic.Name, matched.Name, other.Name)
	}

	// 打开下拉菜单并检查显示文本包含用户名提示，同时验证下拉按钮与密码框垂直对齐。
	canvas, _ := paintedTexts(state)
	fieldRect, okField := canvas.HitBounds(hitPasswordField)
	btnRect, okBtn := canvas.HitBounds(hitPasswordCredential)
	if !okField || !okBtn {
		t.Fatalf("missing hit rect: field=%v btn=%v", okField, okBtn)
	}
	if diff := fieldRect.Y - btnRect.Y; diff < -1 || diff > 1 {
		t.Fatalf("credential button Y=%v not aligned with password field Y=%v", btnRect.Y, fieldRect.Y)
	}
	if diff := fieldRect.Height - btnRect.Height; diff < -1 || diff > 1 {
		t.Fatalf("credential button Height=%v not aligned with password field Height=%v", btnRect.Height, fieldRect.Height)
	}
	state.Click(hitPasswordCredential)
	if !state.passwordCredentialOpen {
		t.Fatal("clicking password credential chevron did not open menu")
	}
	_, menuTexts := paintedTexts(state)
	for _, want := range []string{state.messages.Credentials.SourceOwn, "Generic", "DeployKey (deploy)", "OtherUser (admin)"} {
		if !contains(menuTexts, want) {
			t.Fatalf("credential menu missing %q: %v", want, menuTexts)
		}
	}

	// 点选凭证后停留在弹窗，不自动提交；切为只读展示，并可点 × 切回手输。
	state.Click(hitPasswordCredentialItems.At(1))
	if state.modal != modalPassword || state.passwordCredentialOpen || len(fake.answers) != 0 {
		t.Fatalf("selecting credential should stay in dialog without submitting: modal=%d open=%v answers=%v",
			state.modal, state.passwordCredentialOpen, fake.answers)
	}
	if state.passwordCredential != matched.ID {
		t.Fatalf("passwordCredential = %q, want %q", state.passwordCredential, matched.ID)
	}
	_, bodyTexts := paintedTexts(state)
	if !contains(bodyTexts, "DeployKey") {
		t.Fatalf("selected credential name not painted: %v", bodyTexts)
	}

	// 切回手动输入再重新选中。
	state.Click(hitPasswordCredentialClear)
	if state.passwordCredential != "" {
		t.Fatalf("clearing credential did not reset to manual input: %q", state.passwordCredential)
	}
	state.Click(hitPasswordCredential)
	state.Click(hitPasswordCredentialItems.At(2)) // 选择 OtherUser

	// 在只读凭证框上按回车提交。
	res := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitPasswordCredentialValue})
	if !res.Handled {
		t.Fatal("Enter on read-only selected credential was not handled")
	}
	if state.modal != modalNone {
		t.Fatalf("dialog did not close after submitting credential: modal=%d err=%q", state.modal, state.passwordError)
	}
	if len(fake.answers) != 1 || len(fake.answers[0]) != 1 || fake.answers[0][0] != "pw-admin" {
		t.Fatalf("submitted answers = %v, want [[pw-admin]]", fake.answers)
	}
}

func TestPasswordDialogCredentialSaveBindsSavedHostAndProtectsRefusedSecret(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	cred := addCredentialWithUser(t, state, "SharedOps", "deploy", "pw-shared")
	host := hostLabeled(t, state, "Staging")

	// 1) 临时主机（无保存主机 ID）选中共享凭证时，不显示保存复选框。
	tempConn := connect(t, state, world)
	if s, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		s.host.ID = 0
	}
	askStagingForPassword(state, tempConn, 1)
	state.Click(hitPasswordCredential)
	state.Click(hitPasswordCredentialItems.At(0))
	if state.secrets.canSave {
		t.Fatal("temporary connection should not offer saving credential binding")
	}
	state.Click(hitPasswordCancel)

	// 2) 已保存主机选中共享凭证，先模拟服务器拒绝：共享凭证不能被删除且不能绑定。
	fake := connectHost(t, state, world, "Staging")
	askStagingForPassword(state, fake, 1)
	if state.passwordBindableHostID(state.promptSession()) != host.ID {
		t.Fatalf("bindable host id = %d, want %d", state.passwordBindableHostID(state.promptSession()), host.ID)
	}
	state.Click(hitPasswordCredential)
	state.Click(hitPasswordCredentialItems.At(0))
	if !state.secrets.canSave {
		t.Fatal("saved host should offer binding the chosen credential")
	}
	state.Click(hitPasswordSave)
	state.Click(hitPasswordSubmit)
	askStagingForPassword(state, fake, 2)
	if value, found := vaultValue(t, state, credentialSecretName(cred.ID)); !found || value != "pw-shared" {
		t.Fatalf("refused shared credential was modified or deleted: value=%q found=%v", value, found)
	}
	if updated, _ := state.hostByID(host.ID); updated.Credential != "" {
		t.Fatalf("refused login must not bind credential: %q", updated.Credential)
	}

	// 3) 再次选中并认证成功：绑定 host.Credential，且不写入主机独立密码副本。
	state.Click(hitPasswordCredential)
	state.Click(hitPasswordCredentialItems.At(0))
	state.Click(hitPasswordSave)
	state.Click(hitPasswordSubmit)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()

	updated, ok := state.hostByID(host.ID)
	if !ok || updated.Credential != cred.ID {
		t.Fatalf("host credential after accepted login = %q, want %q", updated.Credential, cred.ID)
	}
	if _, found := vaultValue(t, state, hostSecretName(updated.CatalogID, "password")); found {
		t.Fatal("binding a shared credential must not duplicate a host-own password")
	}
}

func TestPasswordDialogCredentialMissingSecretAndMultiField(t *testing.T) {
	t.Run("missing vault secret keeps dialog open with error", func(t *testing.T) {
		world, options := newWorld(t)
		state := newTestState(t, options)
		cred := addCredentialWithUser(t, state, "Ghost", "deploy", "pw-ghost")
		if err := state.secrets.vault.Delete(credentialSecretName(cred.ID)); err != nil {
			t.Fatal(err)
		}
		fake := connect(t, state, world)
		askStagingForPassword(state, fake, 1)
		state.Click(hitPasswordCredential)
		state.Click(hitPasswordCredentialItems.At(0))
		state.Click(hitPasswordSubmit)
		if state.modal != modalPassword || state.passwordError == "" || len(fake.answers) != 0 {
			t.Fatalf("missing secret should stay open with error: modal=%d err=%q answers=%v",
				state.modal, state.passwordError, fake.answers)
		}
	})

	t.Run("MFA round combines selected credential with typed OTP", func(t *testing.T) {
		world, options := newWorld(t)
		state := newTestState(t, options)
		addCredentialWithUser(t, state, "MFACred", "deploy", "pw-mfa")
		fake := connect(t, state, world)
		fake.set(func(s *sshconn.Status) {
			s.Phase, s.Attempt = sshconn.PhasePasswordPrompt, 1
			s.Endpoint = sshconn.Endpoint{Host: "staging.example.com", Port: 22, User: "deploy"}
			s.Questions = []sshconn.Question{
				{Text: "Password:", Secret: true},
				{Text: "Verification code:", Secret: true},
			}
		})
		state.Wake()

		state.Click(hitPasswordCredential)
		state.Click(hitPasswordCredentialItems.At(0))
		typeInto(state, hitPasswordFields.At(2), "654321")
		state.Click(hitPasswordSubmit)

		if state.modal != modalNone || len(fake.answers) != 1 || len(fake.answers[0]) != 2 {
			t.Fatalf("MFA submit failed: modal=%d answers=%v", state.modal, fake.answers)
		}
		if fake.answers[0][0] != "pw-mfa" || fake.answers[0][1] != "654321" {
			t.Fatalf("MFA answers = %v, want [pw-mfa 654321]", fake.answers[0])
		}
	})
}

// Choosing a shared credential swaps the password field for a read-only
// group; Enter must still submit from there without clicking anything first.
func TestPasswordDialogEnterSubmitsTheChosenCredential(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addCredentialWithUser(t, state, "DeployKey", "deploy", "pw-deploy")
	fake := connect(t, state, world)
	askStagingForPassword(state, fake, 1)
	driver := modalEventDriver(t, state)
	clickPaintedHit(t, driver, hitPasswordCredential)
	if err := driver.Advance(500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == "DeployKey (deploy)" {
			if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if state.passwordCredential == "" || state.modal != modalPassword {
		t.Fatalf("choosing a credential: id=%q modal=%d", state.passwordCredential, state.modal)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalNone {
		t.Fatalf("Enter did not submit the chosen credential: modal=%d", state.modal)
	}
	if len(fake.answers) != 1 || len(fake.answers[0]) != 1 || fake.answers[0][0] != "pw-deploy" {
		t.Fatalf("submitted answers = %v, want [[pw-deploy]]", fake.answers)
	}
}

// A server may accept one factor and ask the next through a method whose
// attempt and round both start again at 1. The question that follows must be
// asked, even though it looks like the one just answered.
func TestAPromptAfterAPartialSuccessIsAskedAgain(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	first := func(status *sshconn.Status) {
		status.Phase, status.Attempt, status.Round = sshconn.PhasePasswordPrompt, 1, 1
		status.Questions = []sshconn.Question{{Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	}
	fake.set(first)
	state.Wake()
	if state.modal != modalPassword {
		t.Fatalf("the password question was not asked: modal %d", state.modal)
	}
	typeInto(state, hitPasswordField, "first-factor")
	state.Click(hitPasswordSubmit)

	// The accepted factor advances the server, and the next one is asked in a
	// new exchange: same endpoint, same attempt, same first round.
	fake.set(func(status *sshconn.Status) {
		first(status)
		status.Questions = []sshconn.Question{{Text: "Option> ", Secret: false}}
	})
	state.Wake()
	if state.modal != modalPassword {
		t.Fatalf("the second factor was skipped: modal %d", state.modal)
	}
	if _, texts := paintedTexts(state); !contains(texts, "Option>") {
		t.Fatalf("the second factor's question was not painted: %q", texts)
	}
}
