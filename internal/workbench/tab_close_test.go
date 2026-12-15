package workbench

// confirmRunningClose answers the question that closing a session which still
// runs asks, for tests about what closing does rather than about the question.
func confirmRunningClose(state *State) {
	if state.modal == modalCloseTabs {
		state.Click(hitTabsCloseConfirm)
	}
}

// promptMark is one shell-integration marker for the session's own token, as the
// injected Bash or Zsh prompt prints it.
func promptMark(shell *fakeShell, token, mark string) {
	shell.say("\x1b]133;" + mark + ";motty=" + token + "\x07")
}
