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
	if remotetools.ValidName(name) {
		label := title + " · " + name
		state.renameSession(created, label)
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}

// openLocalContainerTab starts a new tab in the WSL distribution source runs in,
// with command as its shell. Only a distribution is a container environment: a
// plain local terminal has none to enter.
func (state *State) openLocalContainerTab(source *Session, name, command string) error {
	distro := source.wslDistro()
	if distro == "" {
		return errors.New("container shells need a WSL distribution")
	}
	title := source.Title
	host, address := source.host, source.Address
	if host.isWSL() {
		// Pin the tab to the distribution the source named, even when the host
		// follows this computer's default.
		host.Address = distro
	} else {
		host.localShell = localshell.WSLShell(distro)
	}
	pendingWorkspace, pendingPane := state.pendingWorkspace, state.pendingPane
	state.pendingWorkspace, state.pendingPane = 0, 0
	created := state.createHostSessionWithConnection(host, address, nil, command, nil)
	if created == nil {
		state.pendingWorkspace, state.pendingPane = pendingWorkspace, pendingPane
		return errors.New("unable to create a new terminal tab")
	}
	if remotetools.ValidName(name) {
		label := title + " · " + name
		state.renameSession(created, label)
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}
