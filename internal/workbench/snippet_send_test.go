package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestSnippetSendFillAndEdit(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	start, other := shell.typed(), peer.typed()
	state.snippets.list = []snippet{{Name: "Load", Command: "uptime", Run: true}}
	state.refreshSnippets()
	state.snippetSend.target = sendAll
	state.openSnippetPicker()
	view := openWorkbenchHeadless(t, state)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	clickRectCenter(t, view, findPaintedText(t, view, "Load"))
	if got := view.Snapshot().Focused; got != hitSnippetSendInput {
		t.Fatalf("focus %v (row %v, search %v), draft %q", got, state.commandPalette.rowID(0), hitCommandPaletteSearch, state.snippetSend.input.String())
	}
	check(view.Type(" -p"))
	check(view.Rest())
	if got := state.snippetSend.input.String(); got != "uptime -p" || shell.typed() != start || peer.typed() != other {
		t.Fatalf("draft %q, terminals %q, %q", got, shell.typed(), peer.typed())
	}
	check(view.Keys("enter"))
	check(view.Rest())
	if got := state.snippetSend.input.String(); got != "uptime -p\n" || shell.typed() != start || peer.typed() != other {
		t.Fatalf("Enter in a batch draft must only insert a newline: %q", got)
	}
	check(view.Keys("backspace"))
	check(view.Rest())
	check(view.ClickLabel(state.messages.Tools.SendCommandButton + " (2)"))
	check(view.Rest())
	if shell.typed() != start+"uptime -p\r" || peer.typed() != other+"uptime -p\r" || state.modal != modalNone {
		t.Fatalf("broadcast duplicated or missed a target: %q, %q", shell.typed(), peer.typed())
	}
	state.openSnippetPicker()
	if state.snippetSend.input.String() != "" || state.snippetSend.target != sendAll || state.snippets.list[0].Command != "uptime" {
		t.Fatal("draft was retained, target lost or stored command changed")
	}
}

func TestSnippetSendChosenVariables(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	start, other := shell.typed(), peer.typed()
	state.snippets.list = []snippet{{Name: "Log", Command: "tail -n {{count:50}} log"}}
	state.refreshSnippets()
	sender := &state.snippetSend
	sender.target = sendChosen
	state.openSnippetPicker()
	sender.input.Insert("draft")
	state.submitSend()
	if state.modal != modalCommandPalette || state.sendTargets(nil) != 0 {
		t.Fatal("submitted without a target")
	}
	state.toggleSendSession(state.activeSessionID)
	state.fillSnippetSend(0)
	state.clickSnippetVariablesDialog(hitSnippetVarCancel)
	if state.modal != modalCommandPalette || sender.input.String() != "draft" || state.sendTargets(nil) != 1 {
		t.Fatal("cancel lost the draft or target")
	}
	state.fillSnippetSend(0)
	state.snippets.list[0].Command = "changed"
	state.submitSnippetVariables()
	if state.snippetPrompt.dialogError == "" || sender.input.String() != "draft" {
		t.Fatal("accepted stale template")
	}
	state.clickSnippetVariablesDialog(hitSnippetVarCancel)
	state.snippets.list[0].Command = "tail -n {{count:50}} log"
	state.fillSnippetSend(0)
	state.submitSnippetVariables()
	if state.modal != modalCommandPalette || sender.input.String() != "tail -n 50 log" || sender.runs() || shell.typed() != start || peer.typed() != other {
		t.Fatalf("filled %q, run=%v, modal=%v", sender.input.String(), sender.runs(), state.modal)
	}
	state.submitSend()
	if shell.typed() != start+"tail -n 50 log" || peer.typed() != other {
		t.Fatalf("terminals: %q, %q", shell.typed(), peer.typed())
	}
}

func TestSnippetSendRestrictedAndQueued(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	start, other := shell.typed(), peer.typed()
	state.snippets.list = []snippet{
		{Name: "Bound", BoundHost: "prod", Command: "pwd"},
		{Name: "Job", Background: true, Command: "date"},
		{Name: "Script", Lines: true, Command: "one\ntwo", Run: true},
	}
	state.refreshSnippets()
	sender := &state.snippetSend
	sender.target, sender.noRun = sendAll, true
	state.openSnippetPicker()
	state.fillSnippetSend(0)
	state.fillSnippetSend(1)
	if sender.input.String() != "" {
		t.Fatal("retargeted a bound or background command")
	}
	state.sessions[0].term.transferHoldsInput = true
	state.fillSnippetSend(2)
	if state.sendTargets(nil) != 1 || sender.runs() {
		t.Fatal("count included a transfer or fill enabled execution")
	}
	state.submitSend()
	s := &state.sessions[1]
	state.advancePasteQueue(s, s.term.pasteQueue.due)
	if shell.typed() != start+"one\rtwo" || peer.typed() != other {
		t.Fatalf("queued: %q, %q", shell.typed(), peer.typed())
	}
}

func TestSnippetSendMultilineAndComposition(t *testing.T) {
	state, _, _, shell := liveSession(t)
	start := shell.typed()
	state.openSnippetPicker()
	driver := paneDriver(t, state, gfx.Size{Width: 650, Height: 500})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(driver.Paint())
	input := hitOf(t, driver, hitSnippetSendInput).Bounds
	check(driver.Click(input.X+12, input.Y+12))
	check(driver.Type("first"))
	check(driver.Key(gfx.KeyEnter, gfx.ModifierShift))
	check(driver.Type("second"))
	check(driver.Paint())
	if got := state.snippetSend.input.String(); got != "first\nsecond" || hitOf(t, driver, hitSnippetSendInput).Bounds.Height <= input.Height {
		t.Fatalf("second line failed to grow: %q", got)
	}
	state.snippetSend.input.SetMarkedText("候选", text.Range{})
	state.submitSend()
	if shell.typed() != start || state.modal != modalCommandPalette {
		t.Fatal("submitted while editing")
	}
}

func TestSnippetSendRowStillRunsOnCurrentTerminal(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	start, other := shell.typed(), peer.typed()
	state.snippets.list = []snippet{{Name: "Print", Command: "pwd", Run: true}}
	state.refreshSnippets()
	state.openSnippetPicker()
	state.executeCommandPalette(0)
	if state.modal != modalNone || shell.typed() != start+"pwd\r" || peer.typed() != other {
		t.Fatalf("ordinary row: modal=%v, terminals %q, %q", state.modal, shell.typed(), peer.typed())
	}
}

func TestSnippetSendBatchSearchAndGroups(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	start, other := shell.typed(), peer.typed()
	state.snippets.list = []snippet{
		{Name: "Bound", Command: "pwd", BoundHost: "prod", Group: "Tools"},
		{Name: "Job", Command: "date", Background: true, Group: "Jobs"},
		{Name: "Load", Command: "uptime", Run: true, Group: "Tools/Nested"},
	}
	state.refreshSnippets()
	state.snippetSend.target = sendAll
	state.openSnippetPicker()
	palette := &state.commandPalette
	if len(palette.visible) != 1 || palette.entries[palette.visible[0]].detail != "1" {
		t.Fatalf("expected one collapsed group with one eligible command: %v", palette.visible)
	}
	if found := setCommandPaletteQuery(state, "Bound"); len(found) != 0 {
		t.Fatalf("listed bound command: %v", found)
	}
	setCommandPaletteQuery(state, "Load")
	state.commandPaletteKey(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
	if state.modal != modalCommandPalette || state.snippetSend.input.String() != "uptime" || state.snippetSend.sourceID != state.snippets.list[2].recordID || shell.typed() != start || peer.typed() != other {
		t.Fatal("search result must only fill the batch draft")
	}
	state.snippetSend.target = sendCurrent
	state.applySendTarget(sendAll)
	if palette.search.String() != "Load" || len(palette.visible) != 1 {
		t.Fatal("switching between command lists lost the search")
	}
}
