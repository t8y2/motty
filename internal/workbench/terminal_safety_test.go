package workbench

import (
	"bytes"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/commandsafety"
	"motty/internal/i18n"
	"testing"
	"time"
)

func TestSafetyPolicyRules(t *testing.T) {
	cases := []struct{ cmd, rule string }{{"rm notes.txt", "rm"}, {"rm -rf -- /", "rm"}, {"sudo -u root rm -rf /opt/build", "rm"}, {"ls; rm -rf ./dist", "rm"}, {"rm -rf 'dir with spaces'", "rm"}, {"dd if=image.img of=/dev/sda bs=4M", "dd"}, {"truncate -s 0 ./app.log", "truncate"}, {"truncate -s0 file", "truncate"}, {"git clean -fd", "git-clean"}, {"bash -c 'rm -rf /tmp/x'", "rm"}}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			r := commandsafety.Classify(tc.cmd, 2)
			if !r.Submits() {
				t.Fatalf("no finding for %q", tc.cmd)
			}
			found := false
			for _, f := range r.Findings {
				if f.Rule == tc.rule {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %s, got %+v", tc.rule, r.Findings)
			}
		})
	}
	for _, safe := range []string{"", "ls -la", "printf ok", "echo 'rm -rf /'", "echo rm -rf /", "dd of=./image.img", "git reset --soft HEAD~1", "rm --help"} {
		r := commandsafety.Classify(safe, 2)
		if r.Submits() {
			t.Fatalf("safe %q produced %+v", safe, r.Findings)
		}
	}
	for _, s := range []string{"rm 'open", "rm notes\\", "rm notes\r\nrm -rf /"} {
		_ = commandsafety.Classify(s, 2)
	}
}

func safetyGateReadyForTest(state *State, session *Session) {
	state.activeSessionID = session.ID
	state.activeSection = sectionTerminal
	state.messages = i18n.For(i18n.English)
	state.installTerminalHandlers(session)
}
func safetyArgumentsForTest(command string) injectionInput {
	return injectionInput{bytes: append([]byte(nil), command...), logical: append([]byte(nil), command...), typing: true}
}

func TestSafetyConfirmationExactPayload(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	session := &state.sessions[0]
	safetyGateReadyForTest(state, session)
	payload := safetyArgumentsForTest("rm -rf -- '/tmp/app copy'\r")
	if session.term.deliverLogicalInput(payload, false) || shell.typed() != "" || state.modal != modalCommandSafety {
		t.Fatalf("original input not held: sent=%q modal=%v", shell.typed(), state.modal)
	}
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.CommandSafety.Title) {
		t.Fatalf("dialog title missing: %+#v", texts)
	}
	if _, ok := hitByID(canvas, hitSafetyEdit); !ok {
		t.Fatal("cancel missing")
	}
	if _, ok := hitByID(canvas, hitSafetySend); !ok {
		t.Fatal("send missing")
	}
	state.typed(session, []byte("\r"))
	if state.modal != modalCommandSafety {
		t.Fatal("dismissing the dialog from a terminal keystroke")
	}
	state.confirmCommandSafety(hitSafetyEdit)
	if shell.typed() != "" || state.modal != modalNone {
		t.Fatalf("cancel emitted %q modal=%v", shell.typed(), state.modal)
	}
	if state.modal != modalNone {
		t.Fatal("cancel left review open")
	}
	if session.term.deliverLogicalInput(payload, false) || shell.typed() != "" || state.modal != modalCommandSafety {
		t.Fatalf("retry not held: %q modal=%v", shell.typed(), state.modal)
	}
	state.confirmCommandSafety(hitSafetySend)
	if !bytes.Equal([]byte(shell.typed()), payload.bytes) || state.modal != modalNone {
		t.Fatalf("approved data changed or blocked: %q modal=%v", shell.typed(), state.modal)
	}
	state.confirmCommandSafety(hitSafetySend)
	if !bytes.Equal([]byte(shell.typed()), payload.bytes) {
		t.Fatalf("second approval added input: %q", shell.typed())
	}
	if session.term.deliverLogicalInput(payload, false) || !bytes.Equal([]byte(shell.typed()), payload.bytes) || state.modal != modalCommandSafety {
		t.Fatalf("same risky payload later not reviewed: %q", shell.typed())
	}
}

func TestSafetyPhysicalTextAndEnterAreChecked(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	session := &state.sessions[0]
	safetyGateReadyForTest(state, session)
	for _, b := range []string{"l", "l", "s", "s"} {
		result := state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: b})
		_ = result
	}
	if shell.typed() != "llss" {
		t.Fatalf("input repeated or lost: %q", shell.typed())
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.say("\r\nuser@host:~$ ")
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	state.Wake()
	now += time.Second // allow the unmarked prompt to settle
	for _, char := range []rune("rm /tmp/test") {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: string(char)})
		shell.say(string(char))
		state.Wake()
	}
	before := shell.typed()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got := shell.typed(); got != before || state.modal != modalCommandSafety {
		t.Fatalf("Enter sent risky command: %q modal=%v", got, state.modal)
	}
	state.confirmCommandSafety(hitSafetyEdit)
	if state.modal != modalNone {
		t.Fatal("cancel left review open")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal != modalCommandSafety || shell.typed() != before {
		t.Fatalf("retry bypass: %q modal=%v", shell.typed(), state.modal)
	}
	// The stale anchor from the blocked first line cannot prove the rm draft:
	// the review holds the Enter again as unreviewable and refuses every
	// confirmation, so nothing reaches the shell without a fresh draft.
	pending := state.commandSafety.pending
	if pending.rule != "unreviewable" || !pending.noSend || pending.preview != "" {
		t.Fatalf("unprovable retry offered a review it cannot vouch for: rule=%q noSend=%v preview=%q", pending.rule, pending.noSend, pending.preview)
	}
	state.confirmCommandSafety(hitSafetySend)
	if shell.typed() != before {
		t.Fatalf("unreviewable retry confirmation sent: %q", shell.typed())
	}
	state.confirmCommandSafety(hitSafetyClose)
	if state.modal != modalNone || shell.typed() != before {
		t.Fatalf("close left state behind: modal=%v wire=%q", state.modal, shell.typed())
	}
}
