package workbench

import "testing"

func safetyLiveSession(t *testing.T) (*State, *world, *fakeConn, *fakeShell) {
	t.Helper()
	state, world, conn, shell := liveSession(t)
	state.commandSafetyEnabled = true
	return state, world, conn, shell
}

func safetyTwoPanes(t *testing.T) (*State, *fakeShell, *fakeShell) {
	t.Helper()
	state, left, right := twoLivePanes(t)
	state.commandSafetyEnabled = true
	return state, left, right
}

func TestSafetyDefaultOffAndPersistsOptIn(t *testing.T) {
	state, _, _, shell := liveSession(t)
	if state.commandSafetyEnabled || state.safetyOn(&state.sessions[0]) {
		t.Fatal("missing configuration enabled command safety")
	}
	if !state.typed(&state.sessions[0], []byte("rm sample.txt\r")) || shell.typed() != "rm sample.txt\r" || state.modal == modalCommandSafety {
		t.Fatal("default configuration changed SSH input")
	}
	options := testOptions(t)
	state = newTestState(t, options)
	state.activeSection = sectionSettings
	if !state.clickSettings(safetyMasterToggle) || !state.commandSafetyEnabled {
		t.Fatal("explicit opt-in not applied")
	}
	state = newTestState(t, options)
	if !state.commandSafetyEnabled {
		t.Fatal("opt-in did not survive reload")
	}
	state.activeSection = sectionSettings
	state.clickSettings(safetyMasterToggle)
	if newTestState(t, options).commandSafetyEnabled {
		t.Fatal("opt-out did not survive reload")
	}
}
