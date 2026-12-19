package workbench

import "motty/internal/sshconn"

// shellIntegrationMode controls whether and how Motty injects its shell
// integration script into a remote SSH shell.
type shellIntegrationMode string

const (
	// shellIntegrationFollowGlobal is the zero value on Host (inherit the
	// global setting) and the omitted serialized default on savedState.
	shellIntegrationFollowGlobal    shellIntegrationMode = ""
	shellIntegrationStandard        shellIntegrationMode = "standard"
	shellIntegrationPreserveHistory shellIntegrationMode = "preserve_history"
	shellIntegrationOff             shellIntegrationMode = "off"
)

var (
	settingsShellIntegrationChoices = [...]shellIntegrationMode{
		shellIntegrationStandard,
		shellIntegrationPreserveHistory,
		shellIntegrationOff,
	}
	hostShellIntegrationChoices = [...]shellIntegrationMode{
		shellIntegrationFollowGlobal,
		shellIntegrationStandard,
		shellIntegrationPreserveHistory,
		shellIntegrationOff,
	}
)

func parseGlobalShellIntegration(mode string, legacyOff bool) shellIntegrationMode {
	switch shellIntegrationMode(mode) {
	case shellIntegrationStandard:
		return shellIntegrationStandard
	case shellIntegrationPreserveHistory:
		return shellIntegrationPreserveHistory
	case shellIntegrationOff:
		return shellIntegrationOff
	case shellIntegrationFollowGlobal:
		if legacyOff {
			return shellIntegrationOff
		}
		return shellIntegrationStandard
	default:
		// Fail-safe for an unknown future non-empty mode synced from a newer
		// client: avoid downgrading to remote history manipulation.
		return shellIntegrationPreserveHistory
	}
}

func parseHostShellIntegration(mode string, legacyOff bool) shellIntegrationMode {
	switch shellIntegrationMode(mode) {
	case shellIntegrationStandard:
		return shellIntegrationStandard
	case shellIntegrationPreserveHistory:
		return shellIntegrationPreserveHistory
	case shellIntegrationOff:
		return shellIntegrationOff
	case shellIntegrationFollowGlobal:
		if legacyOff {
			return shellIntegrationOff
		}
		return shellIntegrationFollowGlobal
	default:
		// Fail-safe for an unknown future non-empty host override.
		return shellIntegrationPreserveHistory
	}
}

func (mode shellIntegrationMode) savedGlobal() string {
	switch mode {
	case shellIntegrationPreserveHistory, shellIntegrationOff:
		return string(mode)
	default:
		return ""
	}
}

func (mode shellIntegrationMode) savedHost() string {
	switch mode {
	case shellIntegrationStandard, shellIntegrationPreserveHistory, shellIntegrationOff:
		return string(mode)
	default:
		return ""
	}
}

func (state *State) globalShellIntegration() shellIntegrationMode {
	switch state.shellIntegration {
	case shellIntegrationPreserveHistory, shellIntegrationOff:
		return state.shellIntegration
	default:
		return shellIntegrationStandard
	}
}

func (state *State) effectiveShellIntegration(host Host) shellIntegrationMode {
	switch host.ShellIntegration {
	case shellIntegrationStandard, shellIntegrationPreserveHistory, shellIntegrationOff:
		return host.ShellIntegration
	default:
		return state.globalShellIntegration()
	}
}

func (state *State) shellIntegrationOptions(host Host) sshconn.IntegrationOptions {
	return sshconn.IntegrationOptions{
		PreserveHistory: state.effectiveShellIntegration(host) == shellIntegrationPreserveHistory,
	}
}

func (state *State) settingsShellIntegrationLabel(mode shellIntegrationMode) string {
	m := state.messages
	switch mode {
	case shellIntegrationPreserveHistory:
		return m.SettingsShellIntegrationPreserveHistory
	case shellIntegrationOff:
		return m.SettingsShellIntegrationOff
	default:
		return m.SettingsShellIntegrationStandard
	}
}

func (state *State) hostShellIntegrationChoiceLabel(mode shellIntegrationMode) string {
	if mode == shellIntegrationFollowGlobal {
		return state.messages.SettingsShellIntegrationFollowGlobal
	}
	return state.settingsShellIntegrationLabel(mode)
}
