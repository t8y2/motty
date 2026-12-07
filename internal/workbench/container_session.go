package workbench

import (
	"errors"

	"motty/internal/localshell"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
)

// openContainerTab opens a shell inside a container in a new tab. An SSH host's
// tab borrows its authenticated transport, never another matching host or a new
// login; a WSL host's tab starts in the same distribution, which runs the
// container engine there. The command is constructed by remotetools.
func (state *State) openContainerTab(sourceID uint32, name, command string) error {
	source, ok := state.sessionByIDPointer(sourceID)
	if !ok || !state.remoteToolsOffered(source) {
		return errors.New("the host is no longer connected")
	}
	if commandSystem(source) == sshconn.SystemWindows {
		return errors.New("container shells are not supported on Windows hosts")
	}
	if source.isLocal() {
		return state.openLocalContainerTab(source, name, command)
	}
	label := ""
	if remotetools.ValidName(name) {
		label = name
	}
	// The tools' sudo switch is the authorization this terminal borrows: the
	// engine's socket refused the login user, so the command starts under sudo
	// with the password the switch already holds, without asking again. The
	// session that opens takes both, and clears them once its shell starts.
	if source.sudoCommands && sudoCommandsAvailable(source) {
		state.pendingContainerSudo, state.pendingContainerSudoPassword = true, source.sudoPassword
		defer func() {
			state.pendingContainerSudo, state.pendingContainerSudoPassword = false, ""
		}()
	}
	return state.openCommandTab(source, label, command)
}

// openCommandTab runs command in a new tab of source's host. A server's tab
// borrows the source's authenticated transport, never another matching host or
// a new login; a local one starts the same shell on this computer. A non-empty
// label follows the host's name in the tab's title.
func (state *State) openCommandTab(source *Session, label, command string) error {
	if source.isLocal() {
		return state.openLocalCommandTab(source, label, command)
	}
	lender, ok := source.conn.(sharer)
	if !ok {
		return errors.New("this SSH connection cannot open another terminal")
	}
	relay := newNotifyRelay(state.options.Invalidate)
	conn, err := lender.Share(relay.call)
	if err != nil {
		return err
	}
	title := source.Title
	host, address := source.host, source.Address
	pendingWorkspace, pendingPane := state.pendingWorkspace, state.pendingPane
	state.pendingWorkspace, state.pendingPane = 0, 0
	created := state.createHostSessionWithConnection(host, address, conn, command, relay)
	if created == nil {
		state.pendingWorkspace, state.pendingPane = pendingWorkspace, pendingPane
		conn.Cancel()
		return errors.New("unable to create a new terminal tab")
	}
	if label != "" {
		state.renameSession(created, title+" · "+label)
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}

// openLocalContainerTab starts a new tab in the WSL distribution source runs in,
// with command as its shell. Only a distribution is a container environment: a
// plain local terminal has none to enter.
func (state *State) openLocalContainerTab(source *Session, name, command string) error {
	if source.wslDistro() == "" {
		return errors.New("container shells need a WSL distribution")
	}
	label := ""
	if remotetools.ValidName(name) {
		label = name
	}
	return state.openLocalCommandTab(source, label, command)
}

// openLocalCommandTab starts a new tab on this computer, or in the WSL
// distribution source runs in, with command as its shell.
func (state *State) openLocalCommandTab(source *Session, label, command string) error {
	title := source.Title
	host, address := source.host, source.Address
	if distro := source.wslDistro(); distro != "" {
		if host.isWSL() {
			// Pin the tab to the distribution the source named, even when the host
			// follows this computer's default.
			host.Address = distro
		} else {
			host.localShell = localshell.WSLShell(distro)
		}
	}
	pendingWorkspace, pendingPane := state.pendingWorkspace, state.pendingPane
	state.pendingWorkspace, state.pendingPane = 0, 0
	created := state.createHostSessionWithConnection(host, address, nil, command, nil)
	if created == nil {
		state.pendingWorkspace, state.pendingPane = pendingWorkspace, pendingPane
		return errors.New("unable to create a new terminal tab")
	}
	if label != "" {
		state.renameSession(created, title+" · "+label)
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}
