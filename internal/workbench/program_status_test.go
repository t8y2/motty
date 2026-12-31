package workbench

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

func workbenchProgramStatusOSC(body string) string {
	return "\x1b]7501;" + body + "\x1b\\"
}

func workbenchProgramText(value string) string {
	return base64.RawStdEncoding.EncodeToString([]byte(value))
}

func TestProgramStatusBackgroundTabAlertAndHint(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	m := state.messages.ProgramStatus

	// The active terminal shows its own state; the tab uses the alert only once
	// the user looks somewhere else.
	state.applyOutput(session, []byte(workbenchProgramStatusOSC(
		"state=working:progress=40:app=cargo:title="+workbenchProgramText("Build wheel")+":msg="+workbenchProgramText("Compiling core"))))
	if session.programStatus.State != term.ProgramWorking || session.programStatus.Progress != 40 {
		t.Fatalf("session status = %+v", session.programStatus)
	}
	if detail := state.tabHoverDetail(session, ""); !strings.Contains(detail, m.Working+" 40%") {
		t.Fatalf("tab detail = %q", detail)
	}
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("visible terminal raised tab alert %v", got)
	}
	hint := state.programStatusHint(session)
	if !strings.Contains(hint, m.Working+" 40%") || !strings.Contains(hint, "cargo") || !strings.Contains(hint, "Build wheel") || !strings.Contains(hint, "Compiling core") {
		t.Fatalf("hint = %q", hint)
	}

	state.activeSection = sectionSettings
	if got := state.workspaceProgramAlert(workspace); got != programAlertWorking {
		t.Fatalf("background working alert = %v", got)
	}
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=permission:app=terraform")))
	if got := state.workspaceProgramAlert(workspace); got != programAlertBlocked {
		t.Fatalf("background blocked alert = %v", got)
	}
	blocked := m.Blocked + " · " + m.Permission + " · terraform"
	if hint := state.programStatusHint(session); !strings.Contains(hint, blocked) {
		t.Fatalf("blocked hint = %q", hint)
	}
	if detail := state.tabHoverDetail(session, ""); !strings.Contains(detail, blocked) || strings.Contains(detail, m.Working+" 40%") {
		t.Fatalf("updated tab detail = %q", detail)
	}

	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=done:app=cargo:title="+workbenchProgramText("Safe\u202Eevil"))))
	if got := state.workspaceProgramAlert(workspace); got != programAlertDone {
		t.Fatalf("background done alert = %v", got)
	}
	hint = state.programStatusHint(session)
	if !strings.Contains(hint, m.Done+" · cargo") || strings.ContainsAny(hint, "\u202e\u202c\u2066\u2069") {
		t.Fatalf("done hint = %q", hint)
	}

	// Painting the bar uses the program alert even when background output
	// alerts are off.
	state.backgroundOutputAlerts = false
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	found := false
	for _, tab := range state.chrome.bar.tabs {
		if tab.workspace.ID == workspace {
			found = true
			if tab.program != programAlertDone {
				t.Fatalf("painted tab program = %v, want done", tab.program)
			}
		}
	}
	if !found {
		t.Fatal("workspace tab not painted")
	}

	// Returning to the terminal marks done/error records seen.
	state.setActiveSection(sectionTerminal)
	if session.programStatusOK {
		t.Fatalf("returning to the terminal left status %+v", session.programStatus)
	}
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("seen done record still raised alert %v", got)
	}
}

func TestProgramStatusKeyAndShellEndLifecycle(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=working")))
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("id=done:state=done")))

	// A key in the terminal clears done/error but leaves the working record.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	if session.programStatus.State != term.ProgramWorking || session.programStatus.ID != "" {
		t.Fatalf("after key status = %+v, %v", session.programStatus, session.programStatusOK)
	}

	// The process ending drops working/blocked/idle and keeps done/error.
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=auth")))
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("id=failed:state=error")))
	shell.end(errors.New("connection lost"))
	state.shellEnded(session)
	if !session.programStatusOK || session.programStatus.State != term.ProgramError || session.programStatus.ID != "failed" {
		t.Fatalf("after shell end status = %+v, %v", session.programStatus, session.programStatusOK)
	}
}
