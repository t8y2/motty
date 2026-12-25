package workbench

// localStartPolicy is where a local shell starts when nothing more specific
// asks for a folder. A split always starts in its pane's folder, whichever is
// chosen; this is about tabs.
type localStartPolicy uint8

const (
	// localStartHome is the zero value and the default: every local tab starts
	// in the home folder, a restored tab forgets where it was (and still
	// starts), and a new one inherits nothing.
	localStartHome localStartPolicy = iota
	// localStartRemember starts a local tab brought back by reopening the app
	// in the folder it was last in, the way it was left, and starts a new local
	// terminal where the user is.
	localStartRemember
)

func (policy localStartPolicy) String() string {
	if policy == localStartRemember {
		return "remember"
	}
	return "home"
}

func localStartPolicyFromString(value string) localStartPolicy {
	if value == localStartRemember.String() {
		return localStartRemember
	}
	return localStartHome
}

// settingsLocalStartChoices are the choices the local folder row offers.
var settingsLocalStartChoices = [...]localStartPolicy{localStartHome, localStartRemember}

func (state *State) settingsLocalStartLabel(policy localStartPolicy) string {
	if policy == localStartHome {
		return state.messages.SettingsLocalStartHome
	}
	return state.messages.SettingsLocalStartRemember
}

// paintLocalStartSetting is the choice's row, beside the other local terminal
// settings.
func (state *State) paintLocalStartSetting(page *settingsPage) {
	policy := state.localStart
	page.editing("local_start")
	settingsChoiceRow(page, state.messages.SettingsLocalStart, state.messages.SettingsLocalStartDescription, &policy, settingsLocalStartChoices[:], state.settingsLocalStartLabel,
		func() { state.setLocalStartPolicy(policy); state.save() }, nil)
}

func (state *State) setLocalStartPolicy(policy localStartPolicy) bool {
	if state.localStart == policy {
		return false
	}
	state.localStart = policy
	return true
}

// newLocalTerminalDirectory is where a new local terminal starts: with the
// folder remembered, the one the local tab in front is in, or else the one a
// local shell was last in, so a terminal opened from a remote tab or after a
// relaunch still starts where the user left off. Empty means the home folder.
func (state *State) newLocalTerminalDirectory() string {
	if state.localStart == localStartHome {
		return ""
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.HostID == localHostID && session.localDirectory != "" {
		return session.localDirectory
	}
	return state.lastLocalDirectory
}

// noteLocalDirectory remembers the folder a local shell is in as the last one,
// which outlives the tab: it is where the next local terminal starts.
func (state *State) noteLocalDirectory(directory string) {
	if directory == "" || directory == state.lastLocalDirectory {
		return
	}
	state.lastLocalDirectory = directory
	state.terminalDirectoryDirty = true
}

// noteActiveLocalDirectory makes the local tab in front the last place, so a
// window closed with several local tabs reopens new ones where the user was
// looking rather than wherever a background shell last printed a prompt.
func (state *State) noteActiveLocalDirectory() {
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.HostID == localHostID {
		state.noteLocalDirectory(session.localDirectory)
	}
}

// startRestoredLocalSessions starts the shells of the local tabs the restore
// brought back. Starting one dials nothing, so the restore policy, which bounds
// network connections, never holds it back. The folder choice only decides
// where the shell starts: the folder the tab was left in, or home (the reconnect
// forgets the saved folder).
func (state *State) startRestoredLocalSessions() {
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.HostID != localHostID || !session.restored || !state.canReconnect(session) {
			continue
		}
		if session.muxName != "" {
			state.restoreMux(session)
			continue
		}
		session.autoRestore = true
		state.reconnect(session)
	}
}

// hasRestoredLocalSession reports whether a restored local tab waits for its
// shell, which the first Wake starts.
func (state *State) hasRestoredLocalSession() bool {
	for index := range state.sessions {
		if session := &state.sessions[index]; session.HostID == localHostID && session.restored {
			return true
		}
	}
	return false
}
