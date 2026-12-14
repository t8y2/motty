package workbench

import (
	"context"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	"motty/internal/sshconn"
)

func TestSSHAppendsCurrentTOTPWithoutSavingTheCode(t *testing.T) {
	state, world := otpState(t)
	editProduction(t, state)
	state.Click(hitDialogAppendTOTP)
	state.Click(hitDialogSubmit)
	if state.dialogError != state.messages.Tools.ErrPasswordTOTPRequired {
		t.Fatalf("missing seed error = %q", state.dialogError)
	}
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not save the SSH host: %s", state.dialogError)
	}

	first := signInSavingThePassword(t, state, world, "passwd")
	if len(first.passwords) != 1 || first.passwords[0] != "passwd"+testOTPCode {
		t.Fatal("SSH did not receive the password with its TOTP suffix")
	}
	state.Click(hitHosts)
	state.startupReuse = false
	state.options.WallNow = func() time.Time { return time.Unix(60, 0) }
	second := connect(t, state, world)
	askForPassword(state, second, 1)
	if len(second.passwords) != 1 || second.passwords[0] != "passwd359152" {
		t.Fatal("SSH autofill did not generate a fresh TOTP code")
	}
	askForPassword(state, second, 2)
	if state.modal != modalPassword || state.passwordError != state.messages.PasswordRetryFactor || len(second.passwords) != 1 {
		t.Fatal("a refused combined answer did not wait for manual input")
	}
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "passwd" {
		t.Fatal("the original password was not kept after a combined answer was refused")
	}
}

func TestPasswordTOTPCheckboxSitsBetweenPasswordAndNextRow(t *testing.T) {
	for _, protocol := range []hostProtocol{protocolRDP, protocolSSH} {
		state, _ := otpState(t)
		state.openHostDialog()
		state.editor.setProtocol(protocol)
		for _, enabled := range []bool{false, true} {
			state.editor.appendTOTP = enabled
			canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
			address, hasAddress := hitByID(canvas, hitDialogAddress)
			user, hasUser := hitByID(canvas, hitDialogUser)
			password, hasPassword := hitByID(canvas, hitDialogPassword)
			check, hasCheck := hitByID(canvas, hitDialogAppendTOTP)
			if !hasAddress || !hasUser || !hasPassword || !hasCheck {
				t.Fatalf("missing an address or login control for protocol %v", protocol)
			}
			// Each form field puts its title and a gap above its input.
			const fieldTitleAndGap = 22
			// The least air the option keeps from the field it belongs to, where
			// the old cramped layout left almost none, and from the row under it,
			// where its enlarged hit may reach a little into the gap.
			const minAboveGap = 8
			const minBelowGap = 2
			if address.Bounds.Y+address.Bounds.Height >= user.Bounds.Y-fieldTitleAndGap {
				t.Fatalf("protocol %v: the address input crowds the username title", protocol)
			}
			// The address row keeps the form's normal gap above the credentials;
			// the TOTP option may not steal it to make room for itself.
			if gap := user.Bounds.Y - fieldTitleAndGap - (address.Bounds.Y + address.Bounds.Height); gap < minAboveGap {
				t.Fatalf("protocol %v: the address input keeps only %.1f above the username title, want %d", protocol, gap, minAboveGap)
			}
			bottom := password.Bounds.Y + password.Bounds.Height
			nextID := hitDialogGroup
			if enabled {
				nextID = hitDialogOTP
			}
			next, ok := hitByID(canvas, nextID)
			if !ok {
				t.Fatalf("missing next field for protocol %v", protocol)
			}
			titleY := next.Bounds.Y - fieldTitleAndGap
			if gap := check.Bounds.Y - bottom; gap < minAboveGap {
				t.Fatalf("protocol %v enabled=%v: checkbox crowds the password field by %.1f, want at least %d", protocol, enabled, gap, minAboveGap)
			}
			if gap := titleY - (check.Bounds.Y + check.Bounds.Height); gap < minBelowGap {
				t.Fatalf("protocol %v enabled=%v: checkbox crowds the next row by %.1f, want at least %d", protocol, enabled, gap, minBelowGap)
			}
		}
	}
}

func TestRDPHostSavesTOTPAndAppendsItToThePassword(t *testing.T) {
	state, _ := otpState(t)
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	size := gfx.Size{Width: 1200, Height: 1050}
	paintAt(state, size)
	typeInto(state, hitDialogLabel, "Windows TOTP")
	typeInto(state, hitDialogAddress, "win-totp.example")
	typeInto(state, hitDialogUser, "alice")
	typeInto(state, hitDialogPassword, "passwd")
	canvas, _ := paintAt(state, size)
	password, hasPassword := hitByID(canvas, hitDialogPassword)
	toggle, hasToggle := hitByID(canvas, hitDialogAppendTOTP)
	if !hasPassword || !hasToggle || toggle.Bounds.Y < password.Bounds.Y+password.Bounds.Height {
		t.Fatalf("expected the TOTP option under the password, password=%v toggle=%v", password.Bounds, toggle.Bounds)
	}
	if _, visible := hitByID(canvas, hitDialogOTP); visible {
		t.Fatal("the disabled RDP option showed its secret field")
	}
	state.Click(hitDialogAppendTOTP)
	canvas, _ = paintAt(state, size)
	if _, visible := hitByID(canvas, hitDialogOTP); !visible {
		t.Fatal("the enabled RDP option did not reveal its secret field")
	}
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not save the RDP host: %s", state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "win-totp.example", User: "alice", Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not saved")
	}
	host := state.hosts[index]
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.AppendTOTP {
		t.Fatal("the RDP setting did not round-trip")
	}

	received := make(chan string, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		password, err := request.Ask()
		if err != nil {
			return nil, err
		}
		received <- password
		return newPictureOnly(), nil
	}
	state.selectedHostID = host.ID
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	t.Cleanup(session.conn.Cancel)
	waitUntil(t, state, "RDP password", func() bool { return len(received) != 0 })
	if <-received != "passwd"+testOTPCode {
		t.Fatal("RDP did not receive the password with its TOTP suffix")
	}
}

func TestSavedPasswordTOTPLeavesTwoSeparateQuestionsSeparate(t *testing.T) {
	state, _ := otpState(t)
	host := Host{Protocol: protocolSSH, CatalogID: prodCatalogID, AppendTOTP: true}
	if err := state.secrets.vault.Set(prodPasswordName, "passwd"); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(otpName(host), testOTPSeed); err != nil {
		t.Fatal(err)
	}
	session := &Session{host: host, attempt: 1, questions: []sshconn.Question{
		{Text: "Password:", Secret: true},
		{Text: "Verification code:", Secret: true},
	}}
	state.preparePassword(session)
	if state.passwordTitle() != state.messages.PasswordTitle {
		t.Fatal("a round with a separate password field should show the password title")
	}
	if state.promptPasswordTOTP(session, session.questions) != "" ||
		state.passwordFields[0].String() != "passwd" || state.passwordFields[1].String() != testOTPCode {
		t.Fatal("separate password and code fields were not kept separate")
	}
}

func TestExplicitPasswordPlusOTPUsesBothFactors(t *testing.T) {
	state, world := otpState(t)
	editProduction(t, state)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)

	conn := connect(t, state, world)
	askForCode(state, conn, 1, "Password + OTP:")
	if state.passwordTitle() != state.messages.VerificationTitle {
		t.Fatal("a combined challenge should keep its verification title")
	}
	if state.modal != modalPassword || !state.secrets.canSave || len(conn.passwords) != 0 {
		t.Fatal("a combined challenge without a saved password should wait for the base password")
	}
	state.Click(hitPasswordSave)
	typeInto(state, hitPasswordField, "original")
	state.Click(hitPasswordSubmit)
	if len(conn.passwords) != 1 || conn.passwords[0] != "original"+testOTPCode {
		t.Fatal("the manual answer did not include both factors")
	}
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "original" {
		t.Fatal("the vault should save only the base password")
	}

	state.Click(hitHosts)
	state.startupReuse = false
	conn = connect(t, state, world)
	state.options.WallNow = func() time.Time { return time.Unix(60, 0) }
	askForCode(state, conn, 1, "Password + OTP:")
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if !state.canAutofill(session, conn.Status()) {
		t.Fatal("restore should recognize the saved password and TOTP for this challenge")
	}
	if len(conn.passwords) != 1 || conn.passwords[0] != "original359152" {
		t.Fatal("autofill did not combine the saved password and the current TOTP")
	}
	askForCode(state, conn, 2, "Password + OTP:")
	if state.modal != modalPassword || state.passwordError != state.messages.PasswordRetryFactor || len(conn.passwords) != 1 {
		t.Fatal("a refused combined answer should wait for a manual retry")
	}
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "original" {
		t.Fatal("a refused combined answer deleted the base password")
	}
	typeInto(state, hitPasswordField, "original")
	state.Click(hitPasswordSubmit)
	askForCode(state, conn, 3, "Verification code:")
	if state.canAutofill(session, conn.Status()) || state.modal != modalPassword || len(conn.passwords) != 2 {
		t.Fatal("a code already submitted in the combined field was automatically sent again")
	}
}

func TestTargetOTPAutofillsAfterCombinedJumpPassword(t *testing.T) {
	state, world := otpState(t)
	addTestProxyRoute(t, state)
	state.Click(hitHosts)
	state.hosts[1].AppendTOTP = true
	jump, target := state.hosts[1], state.hosts[0]
	jumpEndpoint := sshconn.Endpoint{Host: jump.Address, Port: jump.Port, User: jump.User}
	targetEndpoint := sshconn.Endpoint{Host: target.Address, Port: target.Port, User: target.User}
	jumpPassword := state.passwordSecret(target, jumpEndpoint, sshconn.EndpointProxyJump)
	const targetSeed, targetCode = "JBSWY3DPEHPK3PXP", "996554"
	for name, value := range map[string]string{
		jumpPassword:    "jump-password",
		otpName(jump):   testOTPSeed,
		otpName(target): targetSeed,
	} {
		if err := state.secrets.vault.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	conn := connect(t, state, world)
	conn.set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Endpoint, status.EndpointRole = jumpEndpoint, sshconn.EndpointProxyJump
		status.Questions = []sshconn.Question{{Text: "Password + OTP:", Secret: true}}
	})
	state.Wake()
	if state.modal != modalNone || len(conn.passwords) != 1 || conn.passwords[0] != "jump-password"+testOTPCode {
		t.Fatal("the jump host did not receive its combined password and code")
	}

	conn.set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Endpoint, status.EndpointRole = targetEndpoint, sshconn.EndpointTarget
		status.Questions = []sshconn.Question{{Text: "Verification code:", Secret: true}}
	})
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if !state.canAutofill(session, conn.Status()) {
		t.Error("restore should recognize the target host's independent OTP challenge")
	}
	state.Wake()
	if state.modal != modalNone || len(conn.passwords) != 2 || conn.passwords[1] != targetCode {
		t.Fatal("the target host did not receive its own code")
	}

	conn.set(func(status *sshconn.Status) { status.Attempt++ })
	state.Wake()
	if state.canAutofill(session, conn.Status()) || state.modal != modalPassword || len(conn.passwords) != 2 {
		t.Fatal("a rejected target code was automatically sent again")
	}
}

func TestSharedCredentialAndSplitUseFreshCodesForCombinedPrompts(t *testing.T) {
	state, world := otpState(t)
	addCredentialWithUser(t, state, "Shared login", "deploy", "shared-base")
	editProduction(t, state)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)

	conn := connect(t, state, world)
	askForCode(state, conn, 1, "Password + OTP:")
	canvas, _ := paintedTexts(state)
	if _, ok := canvas.HitBounds(hitPasswordCredential); !ok {
		t.Fatal("the combined field should offer a shared password")
	}
	state.Click(hitPasswordCredential)
	state.Click(hitPasswordCredentialItems.At(0))
	state.Click(hitPasswordSubmit)
	if len(conn.passwords) != 1 || conn.passwords[0] != "shared-base"+testOTPCode {
		t.Fatal("the selected credential and the current code were not submitted together")
	}
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	lender, _ := state.sessionByIDPointer(state.activeSessionID)
	if lender.typedPassword != "shared-base" {
		t.Fatal("only the accepted base password should be available to a split")
	}

	state.options.WallNow = func() time.Time { return time.Unix(60, 0) }
	splitConn := &fakeConn{}
	split := &Session{
		host: lender.host, endpoint: lender.endpoint, role: lender.role, conn: splitConn,
		phase: sshconn.PhasePasswordPrompt, attempt: 1,
		questions:             []sshconn.Question{{Text: "Password + OTP:", Secret: true}},
		inheritedPasswordName: lender.typedPasswordName, inheritedPassword: lender.typedPassword,
	}
	if state.autofill(split) != autofillSent || len(splitConn.passwords) != 1 || splitConn.passwords[0] != "shared-base359152" {
		t.Fatal("the split should append a fresh code to the inherited base password")
	}
	if split.inheritedPassword != "" || split.typedPendingValue != "shared-base" {
		t.Fatal("the split retained the borrowed password or cached its code")
	}
}

func TestInheritedPasswordSurvivesJumpHostPrompt(t *testing.T) {
	state, _ := otpState(t)
	host := Host{Label: "Desktop", Address: "desktop.example.com", User: "alice", Protocol: protocolRDP}
	target := sshconn.Endpoint{Host: host.Address, Port: 3389, User: host.User}
	jump := sshconn.Endpoint{Host: "jump.example.com", Port: 22, User: "bob"}
	conn := &fakeConn{}
	session := &Session{
		host: host, endpoint: target, role: sshconn.EndpointTarget, conn: conn,
		phase: sshconn.PhasePasswordPrompt, attempt: 1,
		questions: []sshconn.Question{{Text: "Password:", Secret: true}},
	}
	session.inheritedPasswordName = state.passwordName(session)
	session.inheritedPassword = "desktop-password"
	session.endpoint, session.role = jump, sshconn.EndpointProxyJump
	if err := state.secrets.vault.Set(state.passwordName(session), "jump-password"); err != nil {
		t.Fatal(err)
	}
	if state.autofill(session) != autofillSent || len(conn.passwords) != 1 || conn.passwords[0] != "jump-password" {
		t.Fatal("the gateway did not receive its own saved password")
	}
	session.endpoint, session.role = target, sshconn.EndpointTarget
	if state.autofill(session) != autofillSent || len(conn.passwords) != 2 || conn.passwords[1] != "desktop-password" {
		t.Fatal("the target did not receive the inherited password after the gateway")
	}
	if session.inheritedPassword != "" {
		t.Fatal("the target password remained available after being submitted")
	}
}

func TestPasswordAndCodePromptWording(t *testing.T) {
	for _, tc := range []struct {
		wording                          string
		secret, password, combined, code bool
	}{
		{wording: "Password:", secret: true, password: true, combined: true},
		{wording: "One-time password:", secret: true, code: true},
		{wording: "One-Time-Password:", secret: true, code: true},
		{wording: "Verification code:", code: true},
		{wording: "Password + OTP:", secret: true, combined: true},
		{wording: "Password + OTP:"}, // The server would echo the account password.
		{wording: "PASSWORD and one-time password:", secret: true, combined: true},
		{wording: "密码＋验证码：", secret: true, combined: true},
		{wording: "OTP + Password:", secret: true},
		{wording: "Password or OTP:", secret: true},
	} {
		t.Run(tc.wording, func(t *testing.T) {
			questions := []sshconn.Question{{Text: tc.wording, Secret: tc.secret}}
			if isPasswordQuestion(questions, false) != tc.password || isPasswordQuestion(questions, true) != tc.combined || isOTPQuestion(questions) != tc.code {
				t.Fatal("incorrect credential selection for this challenge")
			}
		})
	}
}

func TestExplicitPasswordPlusOTPWithoutAppendingIsManual(t *testing.T) {
	state, world := otpState(t)
	if err := state.secrets.vault.Set(prodPasswordName, "saved"); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(prodOTPName, testOTPSeed); err != nil {
		t.Fatal(err)
	}
	conn := connect(t, state, world)
	askForCode(state, conn, 1, "Password + OTP:")
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if state.canAutofill(session, conn.Status()) || state.modal != modalPassword || state.secrets.canSave || len(conn.passwords) != 0 {
		t.Fatal("with appending disabled the full answer is the user's to enter")
	}
	typeInto(state, hitPasswordField, "entered-by-user")
	state.Click(hitPasswordSubmit)
	if len(conn.passwords) != 1 || conn.passwords[0] != "entered-by-user" {
		t.Fatal("the manual combined answer should be submitted unchanged")
	}
}

func TestLinkPasswordAnswersExplicitPasswordPlusOTPOnce(t *testing.T) {
	state, _ := otpState(t)
	if err := state.secrets.vault.Set(prodOTPName, testOTPSeed); err != nil {
		t.Fatal(err)
	}
	conn := &fakeConn{}
	session := &Session{
		host: Host{CatalogID: prodCatalogID, Protocol: protocolSSH, AppendTOTP: true, linkPassword: "from-link"},
		conn: conn, phase: sshconn.PhasePasswordPrompt, attempt: 1, role: sshconn.EndpointTarget,
		questions: []sshconn.Question{{Text: "Password + OTP:", Secret: true}},
	}
	if state.autofill(session) != autofillSent || len(conn.passwords) != 1 || conn.passwords[0] != "from-link"+testOTPCode {
		t.Fatal("the password carried by the link was not combined with the code")
	}
	if session.host.linkPassword != "" || session.filledSecret != "" || !session.hasSentOTP(session.endpoint, session.role) {
		t.Fatal("the link password or one-time code remained available for reuse")
	}
}

func TestHostTestUsesTheDraftTOTPSecret(t *testing.T) {
	state, world := openTestableHostForm(t, "passwd")
	state.options.WallNow = func() time.Time { return time.Unix(59, 0) }
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogTest)
	if len(world.conns) != 1 {
		t.Fatal("the connection test did not start")
	}
	conn := world.conns[0]
	conn.set(func(status *sshconn.Status) {
		passwordPrompt(1)(status)
		status.Questions[0].Text = "Password + OTP:"
	})
	state.Wake()
	if len(conn.passwords) != 1 || conn.passwords[0] != "passwd"+testOTPCode {
		t.Fatal("the connection test did not append the draft TOTP code")
	}
}

func TestMissingPasswordTOTPDoesNotSendTheBasePassword(t *testing.T) {
	state, _ := otpState(t)
	if err := state.secrets.vault.Set(prodPasswordName, "passwd"); err != nil {
		t.Fatal(err)
	}
	conn := &fakeConn{}
	session := &Session{
		host:      Host{Protocol: protocolSSH, CatalogID: prodCatalogID, AppendTOTP: true},
		conn:      conn,
		phase:     sshconn.PhasePasswordPrompt,
		attempt:   1,
		questions: []sshconn.Question{{Secret: true}},
	}
	if state.autofill(session) != autofillNone || len(conn.passwords) != 0 {
		t.Fatal("the password was sent without its required TOTP code")
	}
}

func TestSwitchingSSHAuthToNonPasswordClearsAppendTOTPAndAllowsSaving(t *testing.T) {
	methods := []struct {
		name  string
		auth  hostAuth
		label func(*State) string
	}{
		{name: "private-key", auth: authPrivateKey, label: func(s *State) string { return s.messages.AuthPrivateKey }},
		{name: "agent", auth: authAgent, label: func(s *State) string { return s.messages.AuthAgent }},
	}
	if sshconn.KerberosAvailable {
		methods = append(methods, struct {
			name  string
			auth  hostAuth
			label func(*State) string
		}{name: "kerberos", auth: authKerberos, label: func(s *State) string { return s.messages.AuthKerberos }})
	}
	for _, method := range methods {
		t.Run(method.name, func(t *testing.T) {
			state, _ := otpState(t)
			state.Click(hitAddHost)
			paintAt(state, gfx.Size{Width: 1400, Height: 900})
			state.Click(hitDialogAppendTOTP)
			if !state.editor.appendTOTP {
				t.Fatal("append TOTP checkbox did not enable")
			}

			// Switching between password-capable methods keeps the toggle enabled.
			chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthPassword)
			if !state.editor.appendTOTP {
				t.Fatal("switching to password authentication unexpectedly cleared appendTOTP")
			}

			// Switching to a non-password method hides the checkbox, clears appendTOTP,
			// and lets the user save without entering a TOTP secret.
			chooseSelectOption(t, state, state.messages.FieldAuthentication, method.label(state))
			canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
			if _, visible := hitByID(canvas, hitDialogAppendTOTP); visible {
				t.Fatal("non-password authentication still shows the append TOTP checkbox")
			}
			if state.editor.appendTOTP {
				t.Fatal("switching to non-password authentication left editor.appendTOTP set")
			}

			typeInto(state, hitDialogLabel, "Keyed-"+method.name)
			typeInto(state, hitDialogAddress, method.name+".example.com")
			typeInto(state, hitDialogUser, "deploy")
			state.Click(hitDialogSubmit)
			if state.modal != modalNone {
				t.Fatalf("could not save host after switching to %s: %s", method.name, state.dialogError)
			}
			added := state.hosts[len(state.hosts)-1]
			if added.Auth != method.auth || added.AppendTOTP {
				t.Fatalf("saved host auth=%v appendTOTP=%v, want auth=%v appendTOTP=false", added.Auth, added.AppendTOTP, method.auth)
			}
		})
	}
}

func TestEditingAppendTOTPHostToNonPasswordAllowsRemovingOTP(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("setup save failed: %s", state.dialogError)
	}

	editProduction(t, state)
	paintAt(state, gfx.Size{Width: 1400, Height: 900})
	chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthPrivateKey)
	state.Click(hitDialogAdvanced)
	paintAt(state, gfx.Size{Width: 1400, Height: 1200})
	state.Click(hitDialogOTPRemove)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not remove OTP after switching to private key: %s", state.dialogError)
	}
	if state.hosts[0].Auth != authPrivateKey || state.hosts[0].AppendTOTP {
		t.Fatalf("edited host auth=%v appendTOTP=%v, want auth=private-key appendTOTP=false", state.hosts[0].Auth, state.hosts[0].AppendTOTP)
	}
	if _, found, err := state.secrets.vault.Get(prodOTPName); err != nil || found {
		t.Fatalf("OTP secret was not removed from vault (found=%v err=%v)", found, err)
	}
}

func TestNonPasswordSSHTransportDropsAppendTOTP(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth hostAuth
		wire string
	}{
		{name: "key", auth: authPrivateKey, wire: "key"},
		{name: "agent", auth: authAgent, wire: "agent"},
		{name: "kerberos", auth: authKerberos, wire: "kerberos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var restored Host
			if !restored.applyTransport(savedTransport{Protocol: "ssh", Authentication: tc.wire, AppendTOTP: true}) {
				t.Fatalf("applyTransport rejected %s", tc.wire)
			}
			if restored.AppendTOTP {
				t.Fatalf("applyTransport kept AppendTOTP for %s", tc.wire)
			}
			host := Host{Protocol: protocolSSH, CatalogID: prodCatalogID, Auth: tc.auth, AppendTOTP: true}
			if host.transport().AppendTOTP {
				t.Fatalf("transport() serialized AppendTOTP for %s", tc.wire)
			}
			catalog := hostCatalog{}
			if secret := catalog.passwordTOTPSecret(host, sshconn.Endpoint{}, sshconn.EndpointTarget); secret != "" {
				t.Fatalf("passwordTOTPSecret returned %q for %s", secret, tc.wire)
			}
		})
	}
}
