package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/systemproxy"
)

// errLocalOnly is what the remote-only capabilities say to a local terminal.
var errLocalOnly = errors.New("workbench: not available in a local terminal")

// localHostID marks a session that runs a shell on this machine. It is not a
// saved host: no catalog entry has it.
const localHostID = ^uint32(0)

// localConn is the Connection of a local terminal: connected from the start, no
// credentials to ask for, and a shell on this machine instead of a remote one.
// Everything that needs a server (files, forwarding, commands) refuses.
type localConn struct {
	mu                sync.Mutex
	status            sshconn.Status
	dir               string
	shell             string
	fallbackShells    []string // alternative default shells when shell is blocked by system policy
	args              []string // the user's launch arguments for shell, frozen when the connection was made
	env               []string // the user's environment variables for shell, frozen when the connection was made
	startErr          error
	wslUser           string
	wslDirectory      string
	wslNoGUI          bool
	backgroundShell   bool
	prepareOnWake     bool // first-frame screen exists; resolve its shell once the window is available
	pickedAtStartup   bool // only a new tab chosen by the startup picker needs its title resolved
	networkProxy      networkProxyMode
	lookupSystemProxy func() systemproxy.Settings
	sshAgentAddress   string
}

func newLocalConn(shell string, networkProxy networkProxyMode) *localConn {
	return &localConn{
		status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnected, Method: "local"}, shell: shell,
		networkProxy: networkProxy, lookupSystemProxy: systemproxy.Lookup,
	}
}

func (conn *localConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *localConn) TrustHostKey(bool)          {}
func (conn *localConn) RejectHostKey()             {}
func (conn *localConn) SubmitPassword(string)      {}
func (conn *localConn) SubmitAnswers([]string)     {}
func (conn *localConn) SubmitKeyPassphrase(string) {}
func (conn *localConn) SkipIdentity()              {}
func (conn *localConn) Cancel()                    {}

func (conn *localConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	if conn.startErr != nil {
		return nil, conn.startErr
	}
	shell, err := localshell.Start(conn.shellConfig(config, runtime.GOOS))
	if err != nil {
		// A nil *localshell.Shell inside the interface would not be nil to the
		// caller that closes whatever a failed open handed back.
		return nil, err
	}
	return shell, nil
}

// shellFailureLine says why a shell could not start. A Windows too old for a
// pseudo console is a platform limit, not a failure of the chosen shell, so it
// reads as the requirement instead of the shell's internal error chain.
func (state *State) shellFailureLine(err error) string {
	if errors.Is(err, localshell.ErrPseudoConsoleUnsupported) {
		return state.messages.ConnLocalShellUnsupported
	}
	return fmt.Sprintf(state.messages.ConnShellFailedFmt, err)
}

// opensShellSlowly reports that starting a local shell may wait on the desktop
// or the shell process itself. Startup restores set backgroundShell so the
// first frame can publish its text input surface without waiting for the
// process; system-proxy shells keep the older asynchronous behavior as well.
func (conn *localConn) opensShellSlowly() bool {
	return conn.backgroundShell || conn.networkProxy == networkProxySystem
}

// proxyEnvironment is the proxy variables the shell is started with on top of
// the ones it inherits: none unless the terminal follows the system. A WSL
// distribution gets none either: its own network may not reach a proxy on this
// computer's loopback, and WSL has its own proxy setting.
func (conn *localConn) proxyEnvironment() []string {
	if _, wsl := localshell.WSLDistro(conn.shell); wsl {
		return nil
	}
	if conn.networkProxy != networkProxySystem || conn.lookupSystemProxy == nil {
		return nil
	}
	if proxy := conn.lookupSystemProxy(); proxy.Enabled() {
		return systemproxy.Environment(proxy)
	}
	return nil
}

// shellConfig is how the shell starts on goos, with the folder and prompt
// reporting the shell supports there.
func (conn *localConn) shellConfig(config sshconn.ShellConfig, goos string) localshell.Config {
	shell := localshell.Config{
		Shell: conn.shell, FallbackShells: conn.fallbackShells, Args: localshell.ArgsFor(conn.shell), Cols: config.Cols, Rows: config.Rows,
		PixelWidth: config.PixelWidth, PixelHeight: config.PixelHeight, Dir: conn.dir, Notify: config.Notify,
		WSLUser: conn.wslUser, WSLDirectory: conn.wslDirectory, UserArgs: conn.args,
	}
	shell.Env = append(conn.proxyEnvironment(), conn.env...)
	if conn.sshAgentAddress != "" {
		if _, wsl := localshell.WSLDistro(conn.shell); !wsl {
			shell.Env = append(shell.Env, "SSH_AUTH_SOCK="+conn.sshAgentAddress)
		}
	}
	if config.Command != "" || len(config.CommandArgv) > 0 {
		shell.FallbackShells = nil
		shell.UserArgs = nil
		// A container shell runs the command instead of a login shell. wsl.exe
		// starts the distribution's /bin/sh with it, and exec leaves the
		// terminal and its signals to the container's shell.
		shell.Args = []string{"/bin/sh", "-c", "exec " + config.Command}
		if _, wsl := localshell.WSLDistro(conn.shell); !wsl {
			// A program on this computer is started by the shell itself, not
			// handed to the user's shell as a script to read. On native
			// Windows, launch the resolved executable and argument vector
			// directly so absolute paths outside PATH and arguments with
			// quotes do not pass through PowerShell quoting.
			if goos == "windows" {
				if len(config.CommandArgv) > 0 {
					shell.Shell = config.CommandArgv[0]
					shell.Args = slices.Clone(config.CommandArgv[1:])
				} else {
					shell.Shell, shell.Args = "powershell.exe", []string{"-NoProfile", "-Command", config.Command}
				}
			} else {
				shell.Shell, shell.Args = "/bin/sh", []string{"-c", "exec " + config.Command}
			}
		}
		return shell
	}
	if config.IntegrateShell && goos == "windows" {
		shell.DirectoryToken = config.IntegrationToken
		if _, wsl := localshell.WSLDistro(conn.shell); wsl {
			// A distribution's shell reports through a script it runs itself.
			shell.WSLScript = sshconn.WSLIntegrationScript(config.IntegrationToken, localshell.WSLDirectoryVariable)
		}
	}
	if conn.wslNoGUI && goos == "windows" {
		if shell.WSLScript == "" {
			shell.WSLScript = `exec "${SHELL:-/bin/sh}" -l`
		}
		shell.WSLScript = "unset DISPLAY WAYLAND_DISPLAY PULSE_SERVER\n" + shell.WSLScript
	}
	if config.IntegrateShell && goos != "windows" {
		program := conn.shell
		if program == "" {
			program = os.Getenv("SHELL")
		}
		// Bash and Zsh report their folder when started through this shim, so
		// the files panel can open and follow where the terminal is.
		// Its startup script owns the shell's own arguments, so a shell the user
		// gave arguments starts as itself with them and reports no folder.
		if args := sshconn.IntegrationArgs(program, config.IntegrationToken); args != nil && len(conn.args) == 0 {
			shell.Shell, shell.Args = "/bin/sh", args
			shell.Integrated = true
		}
	}
	return shell
}

// A remembered path is process startup data, never text sent to the shell.
// Deleted/unmounted folders fall back to the normal home-directory startup.
func localStartupDirectory(directory, shell string) string {
	if !validLocalDirectory(directory) {
		return ""
	}
	if _, wsl := localshell.WSLDistro(shell); wsl {
		// Looking at a distribution's files from Windows starts the distribution
		// if it is stopped, which can take seconds; its own start script already
		// stays where it is when the folder is gone.
		return filepath.Clean(directory)
	}
	if localshell.IsWSLUNC(directory) {
		return "" // a distribution's folder is no place for a Windows shell to start
	}
	if info, err := os.Stat(directory); err == nil && info.IsDir() {
		return filepath.Clean(directory)
	}
	return ""
}

// validLocalShell reports whether a saved shell names something Start can run:
// a WSL distribution, or an absolute program path. What it names may be gone by
// now; that is reported when the tab starts, not here.
func validLocalShell(shell string) bool {
	if _, wsl := localshell.WSLDistro(shell); wsl {
		return true
	}
	return filepath.IsAbs(shell) && len(shell) <= 2048 && strings.IndexFunc(shell, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

func validLocalDirectory(directory string) bool {
	return filepath.IsAbs(directory) && len(directory) <= 2048 && strings.IndexFunc(directory, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

func localDirectoryHost(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	name, err := os.Hostname()
	if err != nil {
		return false
	}
	return strings.EqualFold(host, name) || strings.EqualFold(shortHostName(host), shortHostName(name))
}

// shortHostName drops a domain suffix, so a shell that reports its FQDN still
// names the same machine as a short hostname.
func shortHostName(name string) string {
	if index := strings.IndexByte(name, '.'); index > 0 {
		return name[:index]
	}
	return name
}

// Coalesce reports from one output drain. Terminal callbacks themselves only
// update memory, without reentering persistence while the parser is running.
func (state *State) flushTerminalDirectories() {
	if state.terminalDirectoryDirty {
		state.terminalDirectoryDirty = false
		state.save()
	}
}

func (conn *localConn) OpenSFTP() (sftpclient.Remote, error) { return nil, errLocalOnly }

func (conn *localConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errLocalOnly
}

func (conn *localConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errLocalOnly
}

func (conn *localConn) Listen(string, string) (net.Listener, error) { return nil, errLocalOnly }

func (conn *localConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errLocalOnly
}

func (conn *localConn) RunCommand(context.Context, string, int) ([]byte, error) {
	return nil, errLocalOnly
}

func (conn *localConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errLocalOnly
}

func (conn *localConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errLocalOnly
}

// openLocalTerminal opens a shell on this computer, in the empty pane the user
// is looking at or else in a new tab, like any other host.
func (state *State) openLocalTerminal() *Session {
	return state.openLocalTerminalWith(localshell.Choice{})
}

// openLocalTerminalWith opens a local terminal that runs shell, whatever the
// default shell is. A zero Choice starts the default one, which stays the
// default for this tab on a reconnect, so changing the setting later moves it.
// It starts in the folder the setting picks (newLocalTerminalDirectory) unless
// the caller already chose one.
func (state *State) openLocalTerminalWith(shell localshell.Choice) *Session {
	label := state.messages.LocalTerminalTitle
	if shell.Path != "" {
		label = shell.Name
	}
	host := localHost(label)
	host.localShell = shell.Path
	if state.pendingDirectory == "" {
		state.pendingDirectory = state.newLocalTerminalDirectory()
	}
	return state.createHostSession(host, host.Address)
}

// defaultLocalShellFallbacks lists alternative local shells to try when the
// automatically selected default shell is blocked by system policy (for example
// Windows AppLocker or Software Restriction Policies blocking powershell.exe).
// Explicit shell choices do not use fallbacks.
func (state *State) defaultLocalShellFallbacks(primary string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var fallbacks []string
	add := func(program string) {
		program = strings.TrimSpace(program)
		if program == "" {
			return
		}
		if _, wsl := localshell.WSLDistro(program); wsl {
			return
		}
		cleaned := filepath.Clean(program)
		if primary != "" && strings.EqualFold(filepath.Clean(primary), cleaned) {
			return
		}
		for _, existing := range fallbacks {
			if strings.EqualFold(filepath.Clean(existing), cleaned) {
				return
			}
		}
		fallbacks = append(fallbacks, program)
	}
	for _, choice := range state.localShellMenu.shells {
		add(choice.Path)
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		add(comspec)
	} else {
		add("cmd.exe")
	}
	return fallbacks
}

// localSystem is the operating system this program runs on, so the tab wears
// the same badge a remote machine of that kind would. localshell reads this
// machine's own files through the same systemid classification a remote probe
// uses, so a local Deepin terminal wears Deepin's badge.
func localSystem() sshconn.RemoteSystem {
	return localshell.LocalSystem()
}

// sessionAddress is what a session shows as its address: user, host and port for
// an SSH host, the computer's name for a shell on this one.
func (state *State) sessionAddress(host Host) string {
	switch {
	case host.isWSL():
		return host.wslTarget(state.messages.WSL.DefaultDistribution)
	case host.ID == localHostID, host.Protocol == protocolLocal:
		if host.ID == localHostID {
			return host.Address
		}
		name, _ := localMachineName()
		return name
	case host.Protocol == protocolSerial, host.Protocol == protocolADB, host.Protocol == protocolWeb:
		return host.Address
	case host.Protocol == protocolTelnet || host.isDesktop() || host.Protocol == protocolFTP && host.PromptCredentials:
		return fmt.Sprintf("%s:%d", host.Address, host.Port)
	case state.asksSSHUsername(host):
		// The login is not known until the tab asks for it.
		return fmt.Sprintf("%s:%d", host.Address, host.Port)
	}
	return fmt.Sprintf("%s@%s:%d", state.login(host), host.Address, host.Port)
}

// isLocal reports whether a session runs on this machine. A local connection
// proves it even when the session is a presenter copy that does not carry the
// tab's dialed protocol, as the tools window's is.
func (session *Session) isLocal() bool {
	if session.HostID == localHostID {
		return true
	}
	if session.conn != nil {
		if _, local := session.conn.(*localConn); local {
			return true
		}
		return session.dialedProtocol == protocolWSL || session.dialedProtocol == protocolLocal
	}
	return session.host.isLocal()
}

// localMachineName is how the local terminal names this computer. The tests
// replace it so what a page paints does not depend on the machine that runs
// them.
var localMachineName = os.Hostname

// localHost is the Host a local session carries, so the code that shows or saves
// a session's host has something to read.
func localHost(label string) Host {
	name, _ := localMachineName()
	host := Host{ID: localHostID, Label: label, Address: name, System: localSystem()}
	host.finish()
	return host
}
