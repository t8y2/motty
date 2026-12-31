package workbench

import (
	"errors"
	"fmt"

	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
)

// containerShellSupported reports whether session can run an interactive
// container shell. Windows SSH hosts have no POSIX shell, while a local
// Windows terminal runs the command through PowerShell.
func containerShellSupported(session *Session) bool {
	if session == nil {
		return false
	}
	return commandSystem(session) != sshconn.SystemWindows || session.isLocal()
}

// openContainerTab opens a shell inside a container in a new tab. An SSH host's
// tab borrows its authenticated transport, never another matching host or a new
// login; a local terminal, including a WSL distribution, starts in the same
// environment, which runs the container engine there. The command is
// constructed by remotetools.
func (state *State) openContainerTab(sourceID uint32, target sftpContainerTarget, command string) error {
	name := target.name
	// What the tab is a shell for goes to this tab only, opened or not.
	defer func() {
		state.pendingContainer, state.pendingContainerTools, state.pendingContainerArgv = nil, nil, nil
	}()
	source, ok := state.sessionByIDPointer(sourceID)
	if !ok || !state.remoteToolsOffered(source) {
		return errors.New("the host is no longer connected")
	}
	if !containerShellSupported(source) {
		return errors.New("container shells are not supported on Windows hosts")
	}
	if remotetools.ValidName(name) {
		state.pendingContainer = &target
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
	created := state.createHostSessionWithConnection(host, address, conn, command, relay, nil)
	if created == nil {
		state.pendingWorkspace, state.pendingPane = pendingWorkspace, pendingPane
		conn.Cancel()
		return errors.New("unable to create a new terminal tab")
	}
	created.inheritDialedSSHPolicy(source)
	if label != "" {
		state.renameSession(created, label+" ("+title+")")
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}

// openLocalContainerTab starts a new tab on this computer, or in the WSL
// distribution source runs in, with command as its shell.
func (state *State) openLocalContainerTab(source *Session, name, command string) error {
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
	created := state.createHostSessionWithConnection(host, address, nil, command, nil, nil)
	if created == nil {
		state.pendingWorkspace, state.pendingPane = pendingWorkspace, pendingPane
		return errors.New("unable to create a new terminal tab")
	}
	if label != "" {
		state.renameSession(created, label+" ("+title+")")
		state.rebuildTabOptions()
		state.save()
	}
	return nil
}

// containerBarHeight is the strip under a container shell's terminal.
const containerBarHeight = 24

// declareContainerBar says, at the bottom left of a container shell's tab,
// which container the shell runs in: a container's prompt often names only a
// generated host name, or nothing at all.
func (state *State) declareContainerBar(session *Session, height float32) {
	// One line of plain text in the terminal's own colours: it names the
	// container without a badge competing with the terminal for attention.
	ui.Row().Height(height).FillWidth().Shrink(0).Items(ui.Center).PadSides(0, 12, 0, 12).
		Background(state.terminalGround()).Children(func() {
		ui.Text(fmt.Sprintf(state.messages.SessionContainerFmt, session.containerName)).
			FontSize(metrics.FontSizeS).Color(withAlpha(state.termPal.termFG, 0.55)).LineHeight(height).Shrink(0)
	})
}
