package workbench

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"

	"motty/internal/sshconn"
	"motty/internal/trigger"
)

func expectFixture(t *testing.T, steps ...expectStep) (*State, *Session, *fakeShell, func(time.Duration)) {
	t.Helper()
	state, advance := totpTerminals(t)
	s := &state.sessions[0]
	s.host.Address, s.host.Port, s.host.User = s.endpoint.Host, s.endpoint.Port, s.endpoint.User
	b, _ := json.Marshal(expectPlan{Steps: steps})
	s.host.loginSteps.Approval = state.expectApproval(s.host, string(b))
	s.dialedTarget, s.dialedStepApproval = s.endpoint, s.host.loginSteps.Approval
	state.hosts = []Host{s.host}
	if err := state.secrets.vault.Set(expectName(s.host), string(b)); err != nil {
		t.Fatal(err)
	}
	s.term.armInitialization(state, s)
	if s.term.expect == nil {
		t.Fatal("failed to arm")
	}
	return state, s, s.term.shell.(*fakeShell), advance
}

func saveLoginHost(t *testing.T, state *State) Host {
	t.Helper()
	id := state.hostDialogID
	state.Click(hitDialogSubmit)
	host, ok := state.hostByID(id)
	if !ok || state.modal != modalNone {
		t.Fatalf("save host %d: %s", id, state.dialogError)
	}
	return host
}

func enableLoginSteps(t *testing.T, state *State) Host {
	t.Helper()
	state.Click(hitExpectEnable)
	typeInto(state, hitExpectField.At(0), "2")
	return saveLoginHost(t, state)
}

func TestLoginExpectEditDuringDial(t *testing.T) {
	for _, edit := range []string{"address", "port", "account", "plan", "label"} {
		t.Run(edit, func(t *testing.T) {
			state, world := otpState(t)
			var now time.Duration
			state.options.Now = func() time.Duration { return now }
			editProduction(t, state)
			h := enableLoginSteps(t, state)
			conn := connect(t, state, world)
			state.openEditHostID(h.ID)
			switch edit {
			case "address":
				state.editor.address = text.Editor{}
				state.editor.address.Insert("other.example.com")
			case "port":
				state.editor.port = text.Editor{}
				state.editor.port.Insert("2222")
			case "account":
				state.editor.user.Insert("2")
			case "plan":
				state.editor.expect.rows[0].reply.input.SetText("3")
			case "label":
				state.editor.label.Insert("2")
			}
			saveLoginHost(t, state)
			conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := conn.shell(t)
			shell.say("Select: ")
			now += time.Second
			state.Wake()
			want := ""
			if edit == "label" {
				want = "2\r"
			}
			if shell.typed() != want {
				t.Fatal("unexpected input on the original connection")
			}
		})
	}
}

func TestLoginExpectInheritedAccount(t *testing.T) {
	state, _ := otpState(t)
	state.openCredentialDialog("")
	state.credentialForm.name.Insert("shared")
	state.credentialForm.user.Insert("alice")
	state.credentialForm.password.Insert("fixture")
	state.submitCredential()
	editProduction(t, state)
	state.editor.credential = state.credentials[0].ID
	state.editor.user = text.Editor{}
	h := enableLoginSteps(t, state)
	if state.login(h) != "alice" {
		t.Fatal("host did not inherit the credential's login")
	}
	state.openCredentialDialog(h.Credential)
	state.credentialForm.user.Insert("2")
	state.submitCredential()
	if _, ok := state.readExpect(h, h.loginSteps.Approval); ok || state.login(h) == "alice" {
		t.Fatal("old approval accepted after a change of login")
	}
	editProduction(t, state)
	if d := state.editor.expect; d.enabled || !d.review || len(d.rows) != 1 {
		t.Fatal("expected the original steps to be ready for review")
	}
	state.Click(hitExpectEnable)
	h = saveLoginHost(t, state)
	if _, ok := state.readExpect(h, h.loginSteps.Approval); !ok {
		t.Fatal("could not approve the new login")
	}
}

func TestLoginExpectEnabledDuringDial(t *testing.T) {
	state, world := otpState(t)
	conn := connect(t, state, world)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	s.workspaceCommand.Command = "pwd"
	state.openEditHostID(s.host.ID)
	enableLoginSteps(t, state)
	conn.set(func(st *sshconn.Status) { st.Phase = sshconn.PhaseConnected })
	state.Wake()
	if s.term.expectGuard || s.term.expect != nil || s.term.login.workspace != "pwd" {
		t.Fatal("enabling steps interrupted an ordinary connection")
	}
}

func TestLoginExpectUnavailable(t *testing.T) {
	for _, mode := range []string{"locked", "missing", "damaged"} {
		t.Run(mode, func(t *testing.T) {
			state, _ := otpState(t)
			editProduction(t, state)
			h := enableLoginSteps(t, state)
			v := state.secrets.vault
			switch mode {
			case "locked":
				v.DropKeyForTests()
				state.options.Keystore.(*memKeys).unavailable = true
			case "missing":
				if err := v.Delete(expectName(h)); err != nil {
					t.Fatal(err)
				}
			case "damaged":
				if err := v.Set(expectName(h), "invalid"); err != nil {
					t.Fatal(err)
				}
			}
			editProduction(t, state)
			state.editor.port.Insert("2")
			state.editor.loginCommand.Insert("pwd")
			saved := saveLoginHost(t, state)
			if saved.loginSteps.Draft != h.loginSteps.Approval || saved.loginSteps.Approval != "" || saved.LoginCommand != "pwd" {
				t.Fatal("unreadable steps should pause without blocking edits")
			}
			editProduction(t, state)
			if mode == "locked" {
				state.options.Keystore.(*memKeys).unavailable = false
				state.Click(hitExpectRetry)
				if d := state.editor.expect; d.enabled || len(d.rows) != 1 {
					t.Fatal("unlock should restore the draft without enabling it")
				}
				return
			}
			state.Click(hitExpectClear)
			if saveLoginHost(t, state).loginSteps.key() != "" {
				t.Fatal("could not clear the broken steps")
			}
			if _, found, err := v.Get(expectName(h)); found || err != nil {
				t.Fatal("cleared steps still in vault", err)
			}
		})
	}
}

func TestLoginExpectDelayGuards(t *testing.T) {
	m := (&State{}).expectText()
	for _, invalid := range []expectStep{
		{DelayMS: 1, TOTP: true, Prompt: "OTP:\nPassword:"},
		{TOTP: true}, {Reply: "2"}, {DelayMS: -1, Reply: "2"}, {DelayMS: 60001, Reply: "2"},
		{DelayMS: 1, Reply: "  "}, {DelayMS: 1, TOTP: true, Reply: "2"}, {DelayMS: 50, Reply: "2\n3"},
	} {
		if msg, _ := (expectPlan{Steps: []expectStep{invalid}}).validate(m); msg == "" {
			t.Fatal(invalid)
		}
	}
	for _, reason := range []string{"password", "timeout", "cancel", "manual", "changed", "disconnect"} {
		t.Run(reason, func(t *testing.T) {
			state, s, sh, advance := expectFixture(t, expectStep{DelayMS: 1000, Reply: "2"})
			want := ""
			switch reason {
			case "password":
				sh.say("Password: ")
			case "timeout":
				s.term.expect.deadline = 0
			case "cancel":
				state.clickExpectCancel(hitExpectCancel.At(int(s.ID)))
			case "manual":
				s.term.sendKey([]byte("x"))
				want = "x"
			case "changed":
				state.hosts[0].loginSteps.Approval = ""
			case "disconnect":
				s.disconnected = true
			}
			advance(time.Second)
			if s.term.expect != nil || sh.typed() != want {
				t.Fatal("delayed step did not stop")
			}
		})
	}
}

// Drive the remaining five digits and Enter after the first digit.
func finishExpectCode(advance func(time.Duration)) {
	for range 6 {
		advance(30 * time.Millisecond)
	}
}

func TestLoginExpectCodePacing(t *testing.T) {
	state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 1000, Prompt: "请输入手机令牌OTP:"})
	s.term.enterCRLF = true
	sh.say("请输入手机令牌OTP: ")
	advance(time.Second)
	const code = "359152"
	for i := 1; i <= len(code); i++ {
		sh.say("*")
		advance(29 * time.Millisecond)
		if sh.typed() != code[:i] || s.term.expect == nil || s.term.expect.wakeAt != state.now()+time.Millisecond {
			t.Fatalf("expected exactly %d digits and a scheduled wake", i)
		}
		advance(time.Millisecond)
	}
	if sh.typed() != code+"\r\n" || s.term.expect != nil || state.status != state.expectText().done {
		t.Fatal("did not submit the masked code using the host line ending")
	}
}

func TestLoginExpectCodeEcho(t *testing.T) {
	for _, tc := range []struct {
		name string
		echo []string
		want string
	}{
		{"bullets", []string{"•", "•", "•", "•", "•", "•"}, "359152\r"},
		{"digits", []string{"3", "5", "9", "1", "5", "2"}, "359152\r"},
		{"delayed", []string{"", "3", "59", "", "15", "2"}, "359152\r"},
		{"wrong digit", []string{"3", "6"}, "35"},
		{"unsent digit", []string{"35"}, "3"},
		{"extra mask", []string{"••"}, "3"},
		{"wrong final digit", []string{"3", "5", "9", "1", "5", "0"}, "359152"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 1000, Prompt: "OTP:"})
			sh.say("OTP: ")
			advance(time.Second)
			for _, echo := range tc.echo {
				sh.say(echo)
				advance(30 * time.Millisecond)
			}
			wantStatus := state.expectText().cancelled
			if strings.HasSuffix(tc.want, "\r") {
				wantStatus = state.expectText().done
			}
			if sh.typed() != tc.want || s.term.expect != nil || state.status != wantStatus {
				t.Fatal("unexpected input or completion after echo")
			}
		})
	}
}

func TestLoginExpectCodePromptDeadline(t *testing.T) {
	for _, remaining := range []time.Duration{180 * time.Millisecond, 100 * time.Millisecond, time.Millisecond, 0} {
		t.Run(remaining.String(), func(t *testing.T) {
			state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 1000})
			// The prompt deadline falls at Unix second 96, well inside the fourth code window.
			state.options.WallNow = func() time.Time { return time.Unix(65, 0).Add(state.now()) }
			advance(time.Second)
			sh.say("OTP: ")
			advance(expectTimeout - remaining)
			if remaining == 0 {
				if sh.typed() != "" || s.term.expect != nil {
					t.Fatal("started typing at the deadline")
				}
				return
			}
			// Allow for wakes later than the requested 30 ms.
			for range 6 {
				advance(33 * time.Millisecond)
			}
			if sh.typed() != "969429\r" || s.term.expect != nil || state.status != state.expectText().done {
				t.Fatalf("sent %d bytes, status %q", len(sh.typed()), state.status)
			}
		})
	}
}

func TestLoginExpectCodeInterrupted(t *testing.T) {
	for _, change := range []string{"takeover", "prompt", "approval", "shell", "write", "expired", "secret"} {
		t.Run(change, func(t *testing.T) {
			state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 1000})
			sh.say("OTP: ")
			advance(time.Second)
			next := &fakeShell{}
			switch change {
			case "takeover":
				state.clickExpectCancel(hitExpectCancel.At(int(s.ID)))
			case "prompt":
				sh.say("\rPassword: ")
			case "approval":
				state.hosts[0].loginSteps.Approval = ""
			case "shell":
				s.term.shell = next
			case "write":
				sh.refuse = true
			case "expired":
				state.options.WallNow = func() time.Time { return time.Unix(90, 0) }
			case "secret":
				if err := state.secrets.vault.Set(otpName(s.host), "otpauth://totp/A?secret="+testOTPSeed+"&digits=8"); err != nil {
					t.Fatal(err)
				}
			}
			finishExpectCode(advance)
			if sh.typed() != "3" || next.typed() != "" || s.term.expect != nil || state.status == state.expectText().done {
				t.Fatal("continued after interruption")
			}
		})
	}
}

func TestLoginExpectCodeLateWake(t *testing.T) {
	state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 1000})
	sh.say("OTP: ")
	advance(time.Second)
	confirmRule(t, state, 1, "Code:", "otp")
	if state.sessions[1].term.totpWait == nil {
		t.Fatal("another terminal reused a partially sent code")
	}
	advance(100 * time.Millisecond)
	advance(29 * time.Millisecond)
	if sh.typed() != "35" {
		t.Fatal("late wake bunched up digits")
	}
	advance(time.Millisecond)
	for range 3 {
		advance(30 * time.Millisecond)
	}
	sh.refuse = true
	advance(30 * time.Millisecond)
	if sh.typed() != "359152" || s.term.expect != nil || state.status != state.expectText().cancelled {
		t.Fatal("reported success after Enter was refused")
	}
}

func TestLoginExpectCodeRollover(t *testing.T) {
	_, _, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 900})
	sh.say("OTP: ")
	advance(900 * time.Millisecond)
	if sh.typed() != "" {
		t.Fatal("started a code too close to expiry")
	}
	advance(100 * time.Millisecond)
	finishExpectCode(advance)
	if sh.typed() != "359152\r" {
		t.Fatal("did not use the next code")
	}
}

func TestLoginExpectTimedOTPRetry(t *testing.T) {
	state, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 500}, expectStep{Reply: "101", DelayMS: 250})
	confirmRule(t, state, 1, "Code:", "otp")
	sh.say("Code: ")
	advance(500 * time.Millisecond)
	if s.term.expect == nil || s.term.expect.waitAccount == nil || s.term.expect.wakeAt != s.term.expect.sendAt || sh.typed() != "" {
		t.Fatal("no wake scheduled for fresh code")
	}
	advance(500 * time.Millisecond)
	finishExpectCode(advance)
	if sh.typed() != "359152\r" || s.term.expect == nil || s.term.expect.sendAt != state.now()+250*time.Millisecond {
		t.Fatal("target timer did not start after OTP")
	}
	sh.say("\r\nInvalid code\r\n> ")
	advance(250 * time.Millisecond)
	if sh.typed() != "359152\r" || s.term.expect != nil {
		t.Fatal("sent target after rejection")
	}
}

func TestLoginExpectRechecksTargetBeforeCode(t *testing.T) {
	for _, change := range []string{"account", "role", "approval"} {
		t.Run(change, func(t *testing.T) {
			_, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 500})
			sh.say("Code: ")
			advance(400 * time.Millisecond)
			switch change {
			case "account":
				s.endpoint.User = "other"
			case "role":
				s.role = sshconn.EndpointProxyJump
			case "approval":
				s.host.loginSteps.Approval = ""
			}
			advance(100 * time.Millisecond)
			if s.term.expect != nil || sh.typed() != "" {
				t.Fatal("code step survived a change to the connection or its approval")
			}
		})
	}
}

func TestLoginExpectEditor(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.Click(hitExpectEnable)
	typeInto(state, hitExpectField.At(0), "2")
	state.Click(hitExpectCode)
	state.Click(hitExpectAdd)
	typeInto(state, hitExpectField.At(4), "103")
	state.Click(hitExpectUp.At(2))
	if state.editor.expect.rows[1].code {
		t.Fatal("step did not move up")
	}
	state.Click(hitExpectDown.At(1))
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.expectText().noCode {
		t.Fatal("missing TOTP key accepted", state.dialogError)
	}
	typeInto(state, hitDialogOTP, testOTPSeed)
	h := saveLoginHost(t, state)
	want := []expectStep{{Reply: "2", DelayMS: 1000}, {TOTP: true, DelayMS: 1000}, {Reply: "103", DelayMS: 1000}}
	saved := state.snapshot()
	if saved.LoginSteps[h.CatalogID].Approval == "" {
		t.Fatal("approval missing")
	}
	raw, _ := json.Marshal(saved)
	if strings.Contains(string(raw), "DelayMS") || strings.Contains(string(raw), testOTPSeed) {
		t.Fatal("plan or OTP saved outside vault")
	}
	editProduction(t, state)
	if !state.editor.expect.enabled || !slices.Equal(state.editor.expect.plan().Steps, want) {
		t.Fatal("lost steps")
	}
	state.Click(hitExpectEnable)
	h = saveLoginHost(t, state)
	if h.loginSteps.Approval != "" || h.loginSteps.Draft == "" {
		t.Fatal("disabled steps still authorized")
	}
	editProduction(t, state)
	state.Click(hitExpectEnable)
	state.Click(hitExpectRemove.At(2))
	h = saveLoginHost(t, state)
	if p, ok := state.readExpect(h, h.loginSteps.Approval); !ok || !slices.Equal(p.Steps, want[:2]) {
		t.Fatal("lost draft")
	}
	h.Address = "other.example.org"
	if _, ok := state.readExpect(h, h.loginSteps.Approval); ok {
		t.Fatal("approval followed changed endpoint")
	}
}

func TestLoginExpectBatchEdit(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.Click(hitExpectEnable)
	typeInto(state, hitExpectField.At(0), "2")
	old := saveLoginHost(t, state)
	ids := []uint32{old.ID, state.hosts[1].ID}
	apply := func(field int, value string) Host {
		t.Helper()
		state.openHostsPanelBatchEdit(ids)
		state.form.selectedFields[field] = true
		state.form.set(field, value)
		if msg := state.applyHostsPanelBatchEdit(ids, &state.form); msg != "" {
			t.Fatal(msg)
		}
		state.closeModal()
		h, _ := state.hostByID(old.ID)
		return h
	}
	h := apply(batchLoginCommand, "pwd")
	other, _ := state.hostByID(ids[1])
	if h.LoginCommand != "" || other.LoginCommand != "pwd" || h.loginSteps != old.loginSteps {
		t.Fatal("batch command should skip only the host with active steps")
	}
	h = apply(batchPort, "2222")
	if h.Port != 2222 || h.loginSteps.Approval != "" || h.loginSteps.Draft == "" {
		t.Fatal("port change did not pause the plan")
	}
	editProduction(t, state)
	d := &state.editor.expect
	if d.enabled || !d.expanded() || len(d.rows) != 1 || d.plan().Steps[0].Reply != "2" {
		t.Fatal("paused steps must be visible for review")
	}
	if saved := saveLoginHost(t, state); saved.loginSteps != h.loginSteps {
		t.Fatal("saving without confirmation changed the draft")
	}
	editProduction(t, state)
	state.Click(hitExpectEnable)
	h = saveLoginHost(t, state)
	if _, ok := state.readExpect(h, h.loginSteps.Approval); !ok || h.loginSteps.Approval == old.loginSteps.Approval {
		t.Fatal("confirmation did not bind the plan to the new port")
	}
}

func TestLoginExpectDeleteHost(t *testing.T) {
	for _, source := range []string{"dialog", "assistant"} {
		t.Run(source, func(t *testing.T) {
			state, _ := otpState(t)
			plan := func(id uint32) Host {
				state.openEditHostID(id)
				state.Click(hitExpectEnable)
				typeInto(state, hitExpectField.At(0), "2")
				return saveLoginHost(t, state)
			}
			keep := plan(state.hosts[0].ID)
			remove := plan(state.hosts[1].ID)
			if source == "assistant" {
				status, _ := hostEditResult(t, state, `{"action":"delete","host_id":"`+remove.CatalogID+`"}`)
				if status != "saved" {
					t.Fatal(status)
				}
			} else {
				state.Click(hitHostCheckList.At(int(remove.ID)))
				clickHostAction(state, hitDeleteHost)
				state.Click(hitHostDeleteConfirm)
			}
			saved := savedCatalogOnDisk(t, state)
			if savedHostExists(saved.Hosts, remove.CatalogID) || saved.LoginSteps[remove.CatalogID].key() != "" {
				t.Fatal("deleted host or its steps remained on disk")
			}
			if _, found, err := state.secrets.vault.Get(expectName(remove)); err != nil || found {
				t.Fatal("deleted host's plan remained in the vault", err)
			}
			if _, ok := state.readExpect(keep, saved.LoginSteps[keep.CatalogID].Approval); !ok {
				t.Fatal("deleting a host lost another host's login steps")
			}
		})
	}
}

func TestLoginExpectClearStaleApproval(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	h := enableLoginSteps(t, state)
	// Simulate a host saved with a stale approval by an earlier version.
	state.hosts[state.hostIndex(h.ID)].User = "other"
	editProduction(t, state)
	if state.editor.expect.enabled || !state.editor.expect.expanded() {
		t.Fatal("stale approval should open for review without enabling it")
	}
	state.Click(hitExpectRemove.At(0))
	if saved := saveLoginHost(t, state); saved.loginSteps.key() != "" {
		t.Fatal("stale steps retained")
	}
	if _, found, err := state.secrets.vault.Get(expectName(h)); err != nil || found {
		t.Fatal("removed plan still in vault", err)
	}
}

func TestLoginExpectMenu(t *testing.T) {
	state, s, sh, advance := expectFixture(t, expectStep{Reply: "2", DelayMS: 1000}, expectStep{TOTP: true, DelayMS: 500}, expectStep{Reply: "103", DelayMS: 750})
	var writes []string
	sh.onWrite = func(p []byte) { writes = append(writes, string(p)) }
	check := func(ms int, output, want string) {
		t.Helper()
		if output != "" {
			sh.say(output)
		}
		advance(time.Duration(ms)*time.Millisecond - state.now())
		if got := sh.typed(); got != want {
			t.Fatalf("after %dms got %q want %q", ms, got, want)
		}
	}
	check(999, "请选择多因子认证方式：\r\n[2] 手机令牌OTP\r\n> ", "")
	check(1000, "", "2\r")
	if got := s.term.expect.progressLabel(state.expectText(), 500*time.Millisecond); got != "2/3 · Checking for code prompt in 1s · Take over" {
		t.Fatal(got)
	}
	check(1500, "2\r\n正在连接...", "2\r")
	check(2100, "\r\n[2] 手机令牌OTP\r\n> ", "2\r")
	if got := s.term.expect.progressLabel(state.expectText(), 0); got != "2/3 · Waiting for code prompt · Take over" {
		t.Fatal(got)
	}
	code := "2\r359152\r"
	check(2400, "\r\n请输入手机令牌OTP: ", "2\r3")
	finishExpectCode(advance)
	check(3329, "\r\n资产列表\r\n> ", code)
	check(3330, "", code+"103\r")
	if !slices.Equal(writes, []string{"2", "\r", "3", "5", "9", "1", "5", "2", "\r", "103", "\r"}) {
		t.Fatalf("unexpected write boundaries: %q", writes)
	}
	if s.term.expect != nil {
		t.Fatal("still running")
	}
}

func TestLoginExpectMenuEnter(t *testing.T) {
	for _, refuseEnter := range []bool{false, true} {
		state, s, sh, advance := expectFixture(t, expectStep{Reply: "2", DelayMS: 100})
		s.term.enterCRLF = true
		sh.onWrite = func(p []byte) { sh.refuse = refuseEnter }
		sh.say("Select: ")
		advance(100 * time.Millisecond)
		want, status := "2\r\n", state.expectText().done
		if refuseEnter {
			want, status = "2", state.expectText().cancelled
		}
		if s.term.expect != nil || sh.typed() != want || state.status != status {
			t.Fatalf("refuseEnter=%v: input %q, status %q", refuseEnter, sh.typed(), state.status)
		}
	}
}

func TestLoginExpectProgress(t *testing.T) {
	state, world := otpState(t)
	var now time.Duration
	state.options.Now = func() time.Duration { return now }
	editProduction(t, state)
	enableLoginSteps(t, state)
	conn := connect(t, state, world)
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	sh := conn.shell(t)
	cancel := hitExpectCancel.At(int(state.activeSessionID))
	check := func(at time.Duration, label string, canTakeOver bool) {
		t.Helper()
		now = at
		state.Wake()
		canvas, texts := paintedTexts(state)
		hit, ok := hitByID(canvas, cancel)
		if !contains(texts, label) || ok != canTakeOver || ok && hit.Label != label {
			t.Fatalf("at %v expected %q, take over=%v, got %q, take over=%v", at, label, canTakeOver, hit.Label, ok)
		}
	}
	sh.say("Welcome\r\n> ")
	check(0, "1/1 · Checking for menu in 1s · Take over", true)
	check(time.Second, "1/1 · Waiting for menu · Take over", true)
	if sh.typed() != "" {
		t.Fatal("delay expired without a recognized menu")
	}
	sh.say("\r\n[2] Token\r\n> ")
	check(2*time.Second, state.expectText().done, false)
	now += 2 * time.Second
	_, texts := paintedTexts(state)
	if contains(texts, state.expectText().done) {
		t.Fatal("sent notice did not expire")
	}
}

func TestLoginExpectTextNeedsMenu(t *testing.T) {
	choice := expectStep{Reply: "2", DelayMS: 100}
	code := expectStep{TOTP: true, DelayMS: 100}
	asset := expectStep{Reply: "103", DelayMS: 100}
	_, s, sh, advance := expectFixture(t, choice, code, asset)
	send := func(line string, replies int) {
		t.Helper()
		sh.say(line)
		advance(time.Second)
		if strings.Count(sh.typed(), "\r") != replies {
			t.Fatalf("unexpected reply count at %q", line)
		}
	}
	send("Welcome to SSHD", 0)
	send("\r\n> ", 0)
	send("\r\nSelect: ", 0)
	send("\r\nPlease select: ", 0)
	send("\r\nAfter verification, choose a server.\r\n请选择多因子认证方式：\r\n[2] 手机令牌OTP", 0)
	send("\r\n> ", 1)
	sh.say("\r\nCode: ")
	advance(time.Second)
	finishExpectCode(advance)
	send("\r\n正在验证，请稍候...", 2)
	send("\r\n> ", 2)
	send("\r\nSelect: ", 2)
	send("\r\nPlease select: ", 2)
	send("\r\n1) Choose a server\r\n2) Exit\r\n> ", 2)
	send("\r\n请输入主机名进行搜索，按 q 退出\r\n> ", 2)
	send("\r\n资产列表\r\n[103] web-03\r\n> ", 3)
	if s.term.expect != nil || !strings.HasSuffix(sh.typed(), "103\r") {
		t.Fatal("asset selection did not complete")
	}
	for _, line := range []string{"user@host:~$ ", "请选择多因子认证方式：\r\n[2] 手机令牌OTP\r\n> "} {
		_, s, sh, advance := expectFixture(t, code, asset)
		sh.say("Code: ")
		advance(time.Second)
		finishExpectCode(advance)
		sh.say("\r\n" + line)
		advance(time.Second)
		if s.term.expect != nil || strings.Count(sh.typed(), "\r") != 1 {
			t.Fatalf("did not stop at %q", line)
		}
	}
}

func TestLoginExpectMenuFormats(t *testing.T) {
	for _, tc := range []struct{ output, reply, want string }{
		{"Please select: ", "2", "2\r"},
		{"Please choose an option: ", "2", "2\r"},
		{"A) Servers\r\n> ", "A", "A\r"},
		{"b) Servers\r\n> ", "b", "b\r"},
		{"A) Servers\r\n> ", "B", ""},
		{"A) Servers\r\nrouter> ", "A", ""},
		{"2 name\r\n> ", "2", ""},
	} {
		_, _, sh, advance := expectFixture(t, expectStep{Reply: tc.reply, DelayMS: 100})
		sh.say(tc.output)
		advance(time.Second)
		if got := sh.typed(); got != tc.want {
			t.Errorf("at %q got %q, want %q", tc.output, got, tc.want)
		}
	}
}

func TestLoginExpectNestedMenus(t *testing.T) {
	_, s, sh, advance := expectFixture(t, expectStep{Reply: "1", DelayMS: 100}, expectStep{Reply: "x", DelayMS: 100})
	sh.say("[1] Servers\r\n> ")
	advance(time.Second)
	sh.say("1\r\n> ")
	advance(time.Second)
	if sh.typed() != "1\r" {
		t.Fatal("previous menu carried over")
	}
	sh.say("\r\n[x] example\r\n> ")
	advance(time.Second)
	if s.term.expect != nil || sh.typed() != "1\rx\r" {
		t.Fatal("second menu did not complete")
	}
}

func TestLoginExpectStops(t *testing.T) {
	for _, line := range []string{"Password: ", "2nd Password: ", "Password + OTP: ", "demo@bastion:~$ ", "\x1b[?1049hCode: ", "认证失败\r\nCode: ", "Invalid code\r\n请输入手机令牌OTP: "} {
		_, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 100})
		sh.say(line)
		advance(time.Second)
		if sh.typed() != "" || s.term.expect != nil {
			t.Fatalf("not stopped at %q", line)
		}
	}
}

func TestLoginExpectOwnsMenu(t *testing.T) {
	state, s, sh, advance := expectFixture(t, expectStep{Reply: "2", DelayMS: 1000})
	rule := &trigger.Rule{ID: "menu", Name: "menu", Pattern: "^Select:", Instant: true, Enabled: true, Enter: true, Once: true, DelayMS: 1500}
	state.restoreTriggers(savedState{Triggers: []*trigger.Rule{rule}})
	if !state.triggers.armed {
		t.Fatal("trigger not armed")
	}
	if err := state.secrets.vault.Set(triggerSecretName(rule), "3"); err != nil {
		t.Fatal(err)
	}
	state.autofillRules.rules[1].SkipConfirm = true // Select A in totpTerminals
	sh.say("Select: ")
	state.Wake()
	advance(time.Second)
	sh.say("\r\n请选择资产：\r\nSelect: ")
	advance(2 * time.Second)
	advance(2 * time.Second)
	if sh.typed() != "2\r" {
		t.Fatalf("competing replies %q", sh.typed())
	}
	s.term.sendKey([]byte("101\r"))
	if s.term.expectGuard {
		t.Fatal("manual submission did not restore normal rules")
	}
}

func TestLoginExpectCustomPrompts(t *testing.T) {
	state, s, sh, advance := expectFixture(t,
		expectStep{TOTP: true, DelayMS: 1000, Prompt: "2nd Password:"},
		expectStep{Reply: "1", DelayMS: 500, Prompt: "请选择目标资产："})
	sh.say("OTP: ")
	advance(time.Second)
	if sh.typed() != "" || s.term.expect == nil {
		t.Fatal("custom prompt must replace automatic detection")
	}
	sh.say("\r\n  2ND Password")
	advance(0)
	if sh.typed() != "" || s.term.expect == nil {
		t.Fatal("acted on a partial prompt")
	}
	sh.say("： ")
	advance(0)
	finishExpectCode(advance)
	if sh.typed() != "359152\r" {
		t.Fatal("missing code at the configured second factor prompt")
	}
	sh.say("\r\n请选择资产： ")
	advance(time.Second)
	if sh.typed() != "359152\r" || s.term.expect == nil {
		t.Fatal("selected a different menu")
	}
	sh.say("\r\n请选择目标资产: ")
	advance(0)
	if sh.typed() != "359152\r1\r" || state.status != state.expectText().done {
		t.Fatal("did not complete the configured sequence")
	}
}

func TestLoginExpectLiteralPrompt(t *testing.T) {
	step := expectStep{Reply: "1", DelayMS: 100, Prompt: "Node (A):"}
	_, s, sh, advance := expectFixture(t, step)
	sh.say("Node A:\r\nSelect Node (A): ")
	advance(time.Second)
	if sh.typed() != "" || s.term.expect == nil {
		t.Fatal("matched a substring or pattern")
	}
	sh.say("\r\nNode (A): ")
	advance(0)
	if sh.typed() != "1\r" {
		t.Fatal("literal prompt didn't match")
	}
	state, s, sh, advance := expectFixture(t, step)
	sh.say("Select: ")
	advance(time.Second)
	advance(expectTimeout)
	if sh.typed() != "" || s.term.expect != nil || !strings.Contains(state.status, "timed out") {
		t.Fatal("unmatched prompt should time out")
	}
}

func TestLoginExpectAssetPrompts(t *testing.T) {
	for _, prompt := range []string{"请选择目标资产：", "请输入目标服务器编号：", "請選擇目標主機：", "Please choose a target server:", "Enter asset ID:"} {
		_, _, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 100}, expectStep{Reply: "1", DelayMS: 100})
		sh.say("OTP: ")
		advance(time.Second)
		finishExpectCode(advance)
		sh.say("\r\n" + prompt)
		advance(time.Second)
		if sh.typed() != "359152\r1\r" {
			t.Errorf("did not select asset at %q", prompt)
		}
	}
}

func TestLoginExpectLabeledPrompts(t *testing.T) {
	for _, prompt := range []string{"Select verification method:", "Enter asset code:", "[Bastion] 请选择目标资产："} {
		_, _, sh, advance := expectFixture(t, expectStep{Reply: "1", DelayMS: 100, Prompt: prompt})
		sh.say(prompt)
		advance(time.Second)
		if sh.typed() != "1\r" {
			t.Errorf("custom menu did not match %q", prompt)
		}
	}
	for _, prompt := range []string{"[MFA] OTP:", "[1] OTP:", "[A] OTP:", "[MFA] Password:"} {
		_, _, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 100, Prompt: prompt})
		sh.say(prompt)
		advance(time.Second)
		if (sh.typed() != "") != (prompt == "[MFA] OTP:") {
			t.Errorf("unexpected behavior at %q", prompt)
		}
	}
}

func TestLoginExpectQualifiedPassword(t *testing.T) {
	for _, line := range []string{"MFA password:", "OTP 密码：", "Enter your TOTP password:", "2FA 密碼："} {
		for _, prompt := range []string{"", "Other:", line} {
			_, _, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 100, Prompt: prompt})
			sh.say(line)
			advance(time.Second)
			want := ""
			if prompt == line {
				finishExpectCode(advance)
				want = "359152\r"
			}
			if sh.typed() != want {
				t.Errorf("unexpected input at %q with configured prompt %q", line, prompt)
			}
		}
	}
}

func TestLoginExpectPromptGuards(t *testing.T) {
	for _, line := range []string{
		"VSCode password:", "Unicode password:", "PIN + OTP password:", "Passphrase + MFA password:", "TOTP + OTP password:",
		"Password:", "Enter your password:", "Password + OTP:", "OTP + Password:", "OTP or password:",
		"密码＋验证码：", "OTP＋密码：", "Password + MFA password:", "demo@bastion:~$", "请选择目标资产：",
		"Enter asset code:", "Select verification method:", ">", "Authentication failed",
	} {
		_, s, sh, advance := expectFixture(t, expectStep{TOTP: true, DelayMS: 100, Prompt: line})
		sh.say(line)
		advance(time.Second)
		if sh.typed() != "" || s.term.expect != nil {
			t.Errorf("custom code prompt bypassed guard at %q", line)
		}
	}
	for _, line := range []string{"2nd Password:", "MFA password:", "OTP 密码：", "Enter your 6-digit TOTP:", "TOTP (6 digits):"} {
		_, s, sh, advance := expectFixture(t, expectStep{Reply: "1", DelayMS: 100, Prompt: line})
		sh.say(line)
		advance(time.Second)
		if sh.typed() != "" || s.term.expect != nil {
			t.Errorf("text step answered %q with %q", line, sh.typed())
		}
	}
}

func TestLoginExpectTextStepAnswersConfiguredPasswordPrompt(t *testing.T) {
	for _, prompt := range []string{"Password:", "[Bastion] Password:", "密码：", "Enter your Password:", "请输入密码："} {
		t.Run(prompt, func(t *testing.T) {
			state, s, sh, advance := expectFixture(t, expectStep{Reply: "123456", DelayMS: 100, Prompt: prompt})
			sh.say(prompt + " ")
			advance(time.Second)
			if got := sh.typed(); got != "123456\r" || s.term.expect != nil || state.status != state.expectText().done {
				t.Fatalf("configured password prompt %q got %q, status %q", prompt, got, state.status)
			}
		})
	}
}

func TestLoginExpectBastionTargetPassword(t *testing.T) {
	state, _, sh, advance := expectFixture(t,
		expectStep{Reply: "192.168.0.25", DelayMS: 100, Prompt: "admin@HAC-bash:~>"},
		expectStep{Reply: "1", DelayMS: 100, Prompt: "admin@HAC-bash:~>"},
		expectStep{Reply: "1", DelayMS: 100, Prompt: "admin@HAC-bash:~>"},
		expectStep{Reply: "root", DelayMS: 100, Prompt: "Server login:"},
		expectStep{Reply: "123456", DelayMS: 100, Prompt: "Password:"})
	settle := func(output string) {
		sh.say(output)
		advance(time.Second)
	}
	settle("1:192.168.0.25_ssh[192.168.0.25]\r\n2:192.168.0.32_ssh[10.52.5.32]\r\nadmin@HAC-bash:~> ")
	settle("192.168.0.25\r\n 1:192.168.0.25_ssh[192.168.0.25]\r\nadmin@HAC-bash:~> ")
	settle("1\r\n 1:[Other]\r\nadmin@HAC-bash:~> ")
	settle("1\r\nTrying 192.168.0.25...\r\nServer login: ")
	settle("root\r\nWarning: Permanently added '192.168.0.25' (RSA) to the list of known hosts.\r\nPassword: ")
	if got := sh.typed(); got != "192.168.0.25\r1\r1\rroot\r123456\r" || state.status != state.expectText().done {
		t.Fatalf("bastion sequence = %q, status = %q", got, state.status)
	}
}

func TestLoginExpectPasswordPromptGuard(t *testing.T) {
	for _, tc := range []struct {
		name string
		step expectStep
		line string
	}{
		{"auto text step", expectStep{Reply: "1", DelayMS: 100}, "Password:"},
		{"text step other prompt", expectStep{Reply: "1", DelayMS: 100, Prompt: "Select:"}, "Password:"},
		{"totp step", expectStep{TOTP: true, DelayMS: 100, Prompt: "Password:"}, "Password:"},
		{"second password", expectStep{Reply: "123456", DelayMS: 100, Prompt: "2nd Password:"}, "2nd Password:"},
		{"labeled second password", expectStep{Reply: "example", DelayMS: 100, Prompt: "[Bastion] 2nd Password:"}, "[Bastion] 2nd Password:"},
		{"MFA label", expectStep{Reply: "example", DelayMS: 100, Prompt: "[MFA] Password:"}, "[MFA] Password:"},
		{"combined password", expectStep{Reply: "123456", DelayMS: 100, Prompt: "Password + OTP:"}, "Password + OTP:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, sh, advance := expectFixture(t, tc.step)
			sh.say(tc.line + " ")
			advance(time.Second)
			if sh.typed() != "" || s.term.expect != nil {
				t.Fatalf("answered %q with %q", tc.line, sh.typed())
			}
		})
	}
}

func TestLoginExpectLegacyPlan(t *testing.T) {
	const raw = `{"Steps":[{"Reply":"1","TOTP":false,"DelayMS":1000}]}`
	plan, ok := (&State{}).decodeExpect(raw)
	b, err := json.Marshal(plan)
	if !ok || err != nil || string(b) != raw {
		t.Fatal("saving unchanged steps would invalidate an existing approval")
	}
}

func TestLoginExpectPromptEditor(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.Click(hitDialogAdvanced)
	state.Click(hitExpectEnable)
	typeInto(state, hitExpectField.At(0), "1")
	driver := modalEventDriverSize(t, state, 1400, 1050)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.EditorFor(hitExpectPrompt.At(0)) != nil {
		t.Fatal("prompt visible by default")
	}
	scrollHostFormToControl(t, state, hitExpectField.At(0))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitExpectField.At(0))
	if err := driver.Key(gfx.KeyTab, gfx.ModifierShift); err != nil || driver.Snapshot().Focused != hitExpectPrompts {
		t.Fatal("prompt toggle missing from tab order", err)
	}
	if err := driver.Key(gfx.KeySpace, 0); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitExpectPrompt.At(0))
	if err := driver.Type("请选择目标资产："); err != nil {
		t.Fatal(err)
	}
	state.Click(hitExpectCode)
	typeInto(state, hitExpectPrompt.At(1), " 2nd Password: ")
	state.Click(hitExpectUp.At(1))
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitExpectPrompts)
	h := saveLoginHost(t, state)
	editProduction(t, state)
	want := []expectStep{{TOTP: true, DelayMS: 1000, Prompt: "2nd Password:"}, {Reply: "1", DelayMS: 1000, Prompt: "请选择目标资产："}}
	if !state.editor.expect.showPrompts || !slices.Equal(state.editor.expect.plan().Steps, want) {
		t.Fatal("custom prompts did not follow the steps through reorder, collapse and reload")
	}
	state.editor.expect.rows[0].prompt.input.SetText("OTP:")
	if saveLoginHost(t, state).loginSteps.Approval == h.loginSteps.Approval {
		t.Fatal("editing a prompt did not change the approval")
	}
}

func TestLoginExpectInvalidDraftPrompt(t *testing.T) {
	state := &State{modal: modalNewHost}
	state.editor.protocol = protocolSSH
	d := &state.editor.expect
	d.add(expectStep{Reply: "1", DelayMS: 100, Prompt: strings.Repeat("x", maxLoginCommand+1)})
	d.enabled = true
	state.Click(hitExpectPrompts)
	state.Click(hitExpectEnable)
	_, err := state.expectChanges(&Host{}, nil)
	if err != state.expectText().invalidPrompt || d.enabled || state.EditorFor(hitExpectPrompt.At(0)) == nil {
		t.Fatal("invalid prompt must be editable without enabling automation")
	}
}

func TestLoginExpectFirstInvalidField(t *testing.T) {
	state := &State{modal: modalNewHost}
	state.editor.protocol = protocolSSH
	d := &state.editor.expect
	d.enabled = true
	d.add(expectStep{DelayMS: 0})
	d.add(expectStep{DelayMS: 100, Reply: "2", Prompt: strings.Repeat("x", maxLoginCommand+1)})
	d.showPrompts = false
	m := state.expectText()
	check := func(message string, field gfx.ID, expanded bool) {
		t.Helper()
		_, got := state.expectChanges(&Host{}, nil)
		if got != message || d.focusField != field || d.showPrompts != expanded {
			t.Fatalf("validation %q and focus %v, want %q and %v", got, d.focusField, message, field)
		}
	}
	check(m.invalidDelay, hitExpectField.At(1), false)
	d.rows[0].delay.input.SetText("100")
	check(m.invalid, hitExpectField.At(0), false)
	d.rows[0].reply.input.SetText("1")
	check(m.invalidPrompt, hitExpectPrompt.At(1), true)
}
