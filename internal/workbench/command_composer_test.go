package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestCommandComposerKeyboard(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.commands.shown = false
	driver := paneDriver(t, state, gfx.Size{Width: 1024, Height: 680})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(driver.Paint())
	toggle := hitOf(t, driver, hitComposeToggle).Bounds
	check(driver.Click(toggle.X+toggle.Width/2, toggle.Y+toggle.Height/2))
	check(driver.Paint())
	s := state.composerSession()
	state.commands.shown = true
	state.setCommandsPlacement(commandsPlacementSide)
	check(driver.Paint())
	side := state.commandsSidebarBounds(state.viewport)
	divider := hitOf(t, driver, hitComposeResize).Bounds
	input := hitOf(t, driver, hitComposeInput.At(int(s.ID))).Bounds
	if side.Y+side.Height > divider.Y || divider.Y+divider.Height > input.Y {
		t.Fatalf("overlap between sidebar %v, divider %v and input %v", side, divider, input)
	}
	field := s.term.draftField()
	before := shell.typed()
	check(driver.Type("echo first"))
	check(driver.Key(gfx.KeyEnter, gfx.ModifierShift))
	check(driver.Type("echo second"))
	check(driver.Paint())
	if hitOf(t, driver, hitComposeInput.At(int(s.ID))).Bounds.Height <= input.Height {
		t.Fatal("second line did not expand the draft")
	}
	if field.Text() != "echo first\necho second" || shell.typed() != before {
		t.Fatalf("draft %q, shell %q", field.Text(), shell.typed())
	}
	check(driver.Key(gfx.KeyEnter, 0))
	if state.modal != modalPasteReview || shell.typed() != before {
		t.Fatal("wrote before review")
	}
	state.closeModal()
	if field.Text() == "" {
		t.Fatal("cancel lost draft")
	}
	check(driver.Paint())
	state.loadCommandDraft(s, "pwd")
	check(driver.Paint())
	check(driver.Key(gfx.KeyEnter, 0))
	check(driver.Type("date"))
	if field.Text() != "date" || shell.typed() != before+"pwd\r" {
		t.Fatalf("after submit: draft %q, shell %q", field.Text(), shell.typed())
	}
	field.GetEditor().SetMarkedText("候选", text.Range{})
	state.submitComposer(s)
	if shell.typed() != before+"pwd\r" {
		t.Fatal("submitted uncommitted IME text")
	}
}

func TestCommandComposerIsolatedReview(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	s := state.composerSession()
	if !state.broadcasting(s.ID) {
		t.Fatal("expected broadcasting")
	}
	peerBefore, before := peer.typed(), shell.typed()
	state.loadCommandDraft(s, "one\ntwo")
	s.term.screen.Write([]byte("\x1b[?2004h"))
	s.term.enterCRLF = true
	state.submitComposer(s)
	if state.modal != modalPasteReview || shell.typed() != before {
		t.Fatal("review missing or sent early")
	}
	state.confirmPasteWhole()
	if got := shell.typed(); got != before+"\x1b[200~one\r\ntwo\x1b[201~\r\n" || peer.typed() != peerBefore || s.term.draftField().Text() != "" {
		t.Fatalf("whole: %q peer %q", got, peer.typed())
	}
	state.loadCommandDraft(s, "three\nfour")
	state.submitComposer(s)
	state.confirmPasteLines()
	if !s.term.pasteQueue.active {
		t.Fatal("no queued line")
	}
	s.term.draftField().SetText("new draft")
	state.advancePasteQueue(s, s.term.pasteQueue.due)
	if got := shell.typed(); got != before+"\x1b[200~one\r\ntwo\x1b[201~\r\nthree\r\nfour\r\n" || peer.typed() != peerBefore || s.term.draftField().Text() != "new draft" {
		t.Fatalf("queued: %q peer %q draft %q", got, peer.typed(), s.term.draftField().Text())
	}
	state.ActivatePane(state.sessions[0].ID)
	if state.composerSession().term.draftField().Text() != "" {
		t.Fatal("draft leaked across panes")
	}
	state.ActivatePane(s.ID)
	shell.refuse = true
	state.submitComposer(s)
	if s.term.draftField().Text() != "new draft" {
		t.Fatal("refused send cleared draft")
	}
}

func TestCommandComposerTimedSend(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	s := state.composerSession()
	before, peerBefore := shell.typed(), peer.typed()
	draft := "echo one\necho two\necho three"
	state.loadCommandDraft(s, draft)

	view := openWorkbenchHeadless(t, state)
	click := func(id gfx.ID) {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				clickRectCenter(t, view, hit.Bounds)
				return
			}
		}
		t.Fatalf("missing hit %v", id)
	}
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitComposeGap.At(int(s.ID)) {
			t.Fatal("interval visible before opening send options")
		}
	}
	click(hitComposeOptions)
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	click(hitComposeOptions)
	click(hitComposeGap.At(int(s.ID)))
	if err := view.Type("1200"); err != nil {
		t.Fatal(err)
	}
	click(hitComposeLines)
	q := &s.term.pasteQueue
	if state.modal != modalNone || !q.active || q.gap != 1200*time.Millisecond || shell.typed() != before+"echo one\r" {
		t.Fatalf("first send: modal %v, queue %+v, terminal %q", state.modal, *q, shell.typed())
	}
	state.advancePasteQueue(s, q.due-time.Nanosecond)
	if q.next != 1 {
		t.Fatalf("sent %d lines before the interval elapsed", q.next)
	}
	state.advancePasteQueue(s, q.due)
	if shell.typed() != before+"echo one\recho two\r" || peer.typed() != peerBefore {
		t.Fatalf("timed send: terminal %q, peer %q", shell.typed(), peer.typed())
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	label := fmt.Sprintf(state.messages.PasteReview.StopCommandFmt, 2, 3)
	if node, ok := view.AccessByRole(gfx.RoleButton, label); !ok || node.ID != hitPasteStop.At(int(s.ID)) {
		t.Fatalf("missing stop button named %q in the accessibility tree", label)
	}
	findPaintedText(t, view, "2/3")
	click(hitPasteStop.At(int(s.ID)))
	state.advancePasteQueue(s, state.now()+10*time.Second)
	if q.active || shell.typed() != before+"echo one\recho two\r" || s.term.draftField().Text() != draft {
		t.Fatalf("stop: queue %+v, terminal %q, draft %q", *q, shell.typed(), s.term.draftField().Text())
	}
}

func TestSnippetDraftAction(t *testing.T) {
	for _, tc := range []struct {
		name, draft, want string
		pin, batch        bool
	}{
		{"empty", "", "echo 22", false, false},
		{"replace", "pwd", "echo 22", false, false},
		{"pin", "sudo ", "sudo echo 22", true, false},
		{"batch empty", "", "echo 22", false, true},
		{"batch replace", "pwd", "echo 22", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			before := shell.typed()
			state.snippets.list = []snippet{{Name: "port", Command: "echo {{port:22}}"}}
			state.refreshSnippets()
			s := state.composerSession()
			field := s.term.draftField()
			if tc.batch {
				state.snippetSend.target = sendAll
				state.openSnippetPicker()
				field = &state.snippetSend.field
				field.SetText(tc.draft)
				state.fillSnippetSend(0)
			} else {
				state.loadCommandDraft(s, tc.draft)
				state.editCommandDraft(0, tc.pin)
			}
			label := state.messages.Tools.ReplaceDraft
			if tc.pin || tc.draft == "" {
				label = state.messages.Tools.LoadDraft
			}
			view := openWorkbenchHeadless(t, state)
			clickRectCenter(t, view, findPaintedText(t, view, label))
			if field.Text() != tc.want || shell.typed() != before {
				t.Fatalf("draft %q, want %q; shell %q", field.Text(), tc.want, shell.typed())
			}
		})
	}
}

func TestCommandComposerSnippet(t *testing.T) {
	state, _, _, shell := liveSession(t)
	before := shell.typed()
	state.snippets.list = []snippet{{Name: "port", Command: "echo {{port:22}}"}, {BoundHost: "other", Command: "pwd"}, {Background: true, Command: "date"}}
	state.refreshSnippets()
	state.composeSnippet(0)
	if state.modal != modalSnippetVariables {
		t.Fatal("variable prompt missing")
	}
	state.submitSnippetVariables()
	field := state.composerSession().term.draftField()
	if field.Text() != "echo 22" || shell.typed() != before {
		t.Fatalf("draft %q shell %q", field.Text(), shell.typed())
	}
	field.SetText("echo 23")
	state.composeSnippet(1)
	state.composeSnippet(2)
	if field.Text() != "echo 23" || state.snippets.list[0].Command != "echo {{port:22}}" {
		t.Fatal("changed saved snippet or redirected a bound/background command")
	}
}
