package workbench

// setSSHDebugLog changes the detailed SSH trace switch for this window and for
// every connection already opened by the process. A shared Group owns the
// process-wide value: a connection's runtime check must not keep reading a
// State that may be reloaded or closed.
func (state *State) setSSHDebugLog(enabled bool) {
	state.sshDebugLog.Store(enabled)
	if state.sshDebugLogProcess != nil {
		state.sshDebugLogProcess.Store(enabled)
	}
}
