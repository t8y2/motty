package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/adb"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/aiproviderimport"
	"motty/internal/buildinfo"
	"motty/internal/diag"
	"motty/internal/hdc"
	"motty/internal/linkwatch"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/sshfiles"
	"motty/internal/tailscale"
	"motty/internal/update"
	"motty/internal/vault"
	layoutcore "motty/internal/workspace"
)

// Connection is what the workbench needs from one SSH connection. It is
// defined here, where it is used, so tests can stand in for the network;
// *sshconn.Conn satisfies it.
type Connection interface {
	Status() sshconn.Status
	TrustHostKey(save bool)
	RejectHostKey()
	SubmitPassword(password string)
	SubmitAnswers(answers []string)
	SubmitKeyPassphrase(passphrase string)
	SkipIdentity()
	Cancel()
	// OpenShell starts the interactive shell once the status says connected.
	OpenShell(config sshconn.ShellConfig) (Shell, error)
	// OpenSFTP starts an application-owned remote-file subsystem.
	OpenSFTP() (sftpclient.Remote, error)
	// DialContext opens a remote stream through the authenticated connection.
	DialContext(context.Context, string, string) (net.Conn, error)
	// DialShellContext runs a relay command in a shell on the server and returns
	// its input and output as a remote stream, for a server that refuses
	// forwarded channels.
	DialShellContext(context.Context, string, string) (net.Conn, error)
	// Listen asks the authenticated server to open a remote listener.
	Listen(string, string) (net.Listener, error)
	ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error)
	// RunCommand executes one bounded command on the authenticated server.
	RunCommand(context.Context, string, int) ([]byte, error)
	// Exec runs one command without a PTY and preserves its exit status.
	Exec(context.Context, string, int) (sshconn.ExecResult, error)
	// StreamCommand runs a long-lived command and hands over its stdout lines
	// as they arrive, until the callback stops or the context ends.
	StreamCommand(context.Context, string, int, func([]byte) bool) error
}

// sharer is a Connection that can lend its authenticated client to another tab.
// It is optional: a Connection that cannot (a shell on this computer) is simply
// dialed again.
type sharer interface {
	Share(notify func()) (Connection, error)
}

// debugTracer is a Connection that keeps the redacted SSH stages for its own
// exported connection log. It is optional so stand-ins need not implement it.
type debugTracer interface {
	DebugTrace() []string
}

// realConn adapts *sshconn.Conn, whose OpenShell returns the concrete shell
// type, to Connection.
type realConn struct{ *sshconn.Conn }

// NewConnection adapts an SSH connection for a host that dials it itself, such
// as one whose TCP stream comes from a WebSocket instead of the local stack.
func NewConnection(conn *sshconn.Conn) Connection { return realConn{conn} }

func (conn realConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	shell, err := conn.Conn.OpenShell(config)
	if err != nil {
		return nil, err
	}
	return shell, nil
}

// slowShellOpener marks a Connection whose OpenShell may wait, on the network
// or on a settings tool, so the workbench opens its shell off the window's
// thread when it says so.
type slowShellOpener interface{ opensShellSlowly() bool }

func (realConn) opensShellSlowly() bool { return true }

// pinger is a Connection that can measure its network round-trip time.
type pinger interface {
	Ping(context.Context) (time.Duration, error)
}

func (conn realConn) Ping(ctx context.Context) (time.Duration, error) {
	return conn.Conn.Ping(ctx)
}

// Share opens another tab on this connection's authenticated client.
func (conn realConn) Share(notify func()) (Connection, error) {
	child, err := conn.Conn.Share(notify)
	if err != nil {
		return nil, err
	}
	return realConn{child}, nil
}

// containerTransport is a Connection that reports the transport it shares with
// the tabs borrowing its client. A tab of a split or a copied tab is a
// Connection of its own on the same transport, so what the server counts per
// connection is keyed on the transport, not on the wrapper.
type containerTransport interface{ ContainerTransport() any }

func (conn realConn) ContainerTransport() any {
	if conn.Conn == nil {
		return nil
	}
	return conn.Conn.Transport()
}

// reusablePasswordSubmitter is an optional Connection method for submitting a
// static password known to be reusable (for example, a saved vault password
// with no OTP combined).
type reusablePasswordSubmitter interface {
	SubmitReusablePassword(password string)
}

func submitReusablePassword(conn Connection, password string) {
	if r, ok := conn.(reusablePasswordSubmitter); ok {
		r.SubmitReusablePassword(password)
		return
	}
	conn.SubmitPassword(password)
}

// The file backends use sshfiles, shared with the server-side session service.
func (conn realConn) OpenSFTP() (sftpclient.Remote, error) {
	return sshfiles.OpenSFTP(conn.Conn)
}

// OpenSFTPContext is OpenSFTP for a caller that may stop waiting, such as a file
// panel whose user left the folder. The shell and other file sessions stay up.
func (conn realConn) OpenSFTPContext(ctx context.Context) (sftpclient.Remote, error) {
	return sshfiles.OpenSFTPContext(ctx, conn.Conn)
}

func (conn realConn) OpenSudoSFTP(password string) (sftpclient.Remote, error) {
	return sshfiles.OpenSudoSFTP(conn.Conn, password)
}

func (conn realConn) OpenSudoSFTPContext(ctx context.Context, password string) (sftpclient.Remote, error) {
	return sshfiles.OpenSudoSFTPContext(ctx, conn.Conn, password)
}

// OpenSCP is the file backend for a server that has no SFTP subsystem.
func (conn realConn) OpenSCP() (sftpclient.Remote, error) {
	return sshfiles.OpenSCP(conn.Conn)
}

// Exec runs one bounded, non-PTY SSH command and preserves its exit status.
func (conn realConn) Exec(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
	return conn.Conn.Exec(ctx, command, limit)
}

// scpOpener is a Connection that can move files over SCP. It is optional: only
// a real SSH connection can.
type scpOpener interface {
	OpenSCP() (sftpclient.Remote, error)
}

var errNoSCP = errors.New("scp: this connection cannot use SCP")

// openRemoteFiles opens the file backend the host asks for. Automatic tries
// SFTP and falls back to SCP only when the server refuses the SFTP subsystem,
// never for a connection that failed.
func openRemoteFiles(conn Connection, mode transferMode) (sftpclient.Remote, error) {
	return openRemoteFilesContext(context.Background(), conn, mode)
}

// openRemoteFilesContext is openRemoteFiles for a caller that may stop waiting.
// The wait ends in the connection where that can be interrupted.
func openRemoteFilesContext(ctx context.Context, conn Connection, mode transferMode) (sftpclient.Remote, error) {
	openSFTP := func() (sftpclient.Remote, error) {
		if opener, ok := conn.(interface {
			OpenSFTPContext(context.Context) (sftpclient.Remote, error)
		}); ok {
			return opener.OpenSFTPContext(ctx)
		}
		return conn.OpenSFTP()
	}
	// The explicit subsystem exception overrides the host's normal transfer
	// preference. Preserve the SFTP error even when the server refuses it.
	if policy, ok := conn.(interface{ InteractiveSFTP() bool }); ok && policy.InteractiveSFTP() {
		return openSFTP()
	}
	scp, canSCP := conn.(scpOpener)
	switch mode {
	case transferSCP:
		if !canSCP {
			return nil, errNoSCP
		}
		return scp.OpenSCP()
	case transferAuto:
		remote, err := openSFTP()
		if err != nil && canSCP && sftpclient.IsSubsystemRefused(err) {
			return scp.OpenSCP()
		}
		return remote, err
	}
	return openSFTP()
}

// remoteFilesOpener opens connection's files the way mode asks for.
func remoteFilesOpener(connection Connection, mode transferMode) func(context.Context) (sftpclient.Remote, error) {
	return func(ctx context.Context) (sftpclient.Remote, error) {
		return openRemoteFilesContext(ctx, connection, mode)
	}
}

// Options configures the parts of the workbench that touch the outside world.
// DragPreview is a picture that follows a drag outside every window.
type DragPreview interface {
	// MoveTo puts the picture's top-left at origin, in screen coordinates.
	MoveTo(origin gfx.Point)
	Close()
}

type Options struct {
	// TerminalTransparency enables per-pixel desktop compositing for the main window.
	TerminalTransparency bool
	// DynamicWindowTransparency allows the main window to activate composition
	// only while a terminal has a transparent background.
	DynamicWindowTransparency bool
	// WindowBlur enables blurring what lies behind the main window, where the
	// platform offers it.
	WindowBlur bool
	// WindowBlurRadius reports that the platform honors a blur radius in points.
	// Without it blur is a switch at the system's own strength.
	WindowBlurRadius bool
	// WindowControls reports that the application draws the window's minimize,
	// maximize and close buttons itself (Windows and Linux), so the user may
	// choose their look. macOS draws its own traffic lights.
	WindowControls bool
	// DevelopmentSource offers a one-way import into an unused development
	// profile. Nil disables discovery, including for explicit test profiles.
	DevelopmentSource *DevelopmentSource
	// KnownHostsPath is where trusted host keys are remembered. Empty means
	// motty/known_hosts under the user's config directory.
	KnownHostsPath string
	// PortableRoot is the directory containing the portable executable.
	// Installed copies and explicit profiles leave it empty.
	PortableRoot string
	// SSHConfigPath is the OpenSSH config the sync with it reads and writes. Empty
	// means .ssh/config under the user's home directory.
	SSHConfigPath string
	// StatePath is the configuration store: the saved hosts and settings. Empty
	// means config.db next to the known-hosts file.
	StatePath string
	// Invalidate asks the window to repaint. Connection goroutines call it
	// when their status changes; the window then calls Wake.
	Invalidate func()
	// Post runs work on the window thread, from any goroutine. Nil keeps the
	// window's own inbox, which Wake drains; a window opened by the application
	// passes Viva's app.Application.Post.
	Post func(func())
	// PostAfter runs work on the window thread after a delay, from any
	// goroutine. It does not wait for a paint, so a timer advances the state of
	// a hidden, minimized, or covered window too. Nil means the host has no
	// event loop to schedule on, and a headless test drives Wake itself; a
	// window opened by the application passes Viva's app.Application.PostAfter.
	PostAfter func(time.Duration, func()) (stop func())
	// SetMenuBar installs the application's own menus; nil leaves the menu bar
	// to the host platform. Non-macOS hosts report app.ErrUnsupported.
	SetMenuBar func([]app.Menu) error
	// Invalidator is the same window's invalidator, for a page that declares a
	// ui.Effect: the effect wakes the window itself when its work finishes. Nil
	// leaves such a page's results waiting for the next paint.
	Invalidator *app.Invalidator
	// NewWindow creates another independent workbench window through Viva's
	// application lifecycle. Nil means the host did not enable multi-window.
	NewWindow func() error
	// InitialLocalTerminal asks this window to open a local shell after unlock.
	InitialLocalTerminal *LocalTerminalLaunch
	// NewLocalTerminalWindow opens a separate window for a command-line request.
	// A nil callback disables all forwarded local shells, including tab reuse.
	NewLocalTerminalWindow func(LocalTerminalLaunch) error
	// OpenContentWindow is Viva's reusable native content-window factory.
	OpenContentWindow func(app.Config, *gfx.Canvas) (*app.ContentWindow, error)
	// CloseWindow closes this window the way its close button does. Command+W
	// calls it on a page that has no tab to close. Nil leaves that key unbound.
	CloseWindow func()
	// Keystore keeps the data key of the saved-passwords vault. Nil uses the
	// system's own secret store, and a key file beside the vault where there is none.
	Keystore vault.Keystore
	// Dial starts a connection. Nil dials for real.
	Dial func(sshconn.Config) Connection
	// DialDirect opens a direct byte stream to address as this client reaches
	// the network: a remote desktop's server, the destination of a remote
	// forward, or a Telnet device. Nil dials with this computer's network
	// stack. A page, which has no stack of its own, relays through the machine
	// that serves it.
	DialDirect func(context.Context, string, string) (net.Conn, error)
	// ListenLocal opens a forward's local listener, the one a user's programs
	// connect to. Nil binds with this computer's network stack. A page cannot
	// listen for itself and supplies the listener of the machine serving it.
	ListenLocal func(network, address string) (net.Listener, error)
	// ADBDevices discovers local ADB devices, connecting the wireless selector
	// it is given first. Nil uses the installed adb.
	ADBDevices func(context.Context, string) ([]adb.Device, error)
	// ADBConn builds the device tab's connection. Nil runs the installed adb.
	ADBConn func(Host, func()) Connection
	// HDCDevices discovers local HDC devices, connecting a wireless selector
	// first. Nil uses the installed hdc.
	HDCDevices func(context.Context, string) ([]hdc.Device, error)
	// HDCConn builds an HDC device tab's connection. Nil runs the installed hdc.
	HDCConn func(Host, func()) Connection
	// LaunchADBMirror opens scrcpy for a device. Nil uses the installed scrcpy.
	LaunchADBMirror func(string) error
	// TailscalePeers lists the other devices on the local Tailscale network.
	// Nil runs the installed tailscale command.
	TailscalePeers func(context.Context) ([]tailscale.Peer, error)
	// Log holds the program's recent log lines, for the diagnostics report. Nil
	// leaves the report without any.
	Log *diag.Log
	// LogDir is where the program keeps its log and crash reports. The
	// diagnostics report names it. Empty means the program keeps none.
	LogDir string
	// PreviousCrash is the crash report the previous run left, if it ended
	// abnormally. The window says so once and the diagnostics report carries it.
	PreviousCrash string
	// SaveFile chooses a local download destination. Nil uses app.SaveFile.
	SaveFile func(app.SaveFileOptions) (string, error)
	// OpenFiles chooses local files for identity/config imports and uploads. Nil
	// uses app.OpenFiles.
	OpenFiles func(app.OpenFileOptions) ([]string, error)
	// OpenDirectory chooses one local directory for recursive transfers. Nil
	// uses app.OpenDirectory.
	OpenDirectory func(app.OpenDirectoryOptions) (string, error)
	// OpenDirectories chooses local folders for a single batch upload.
	OpenDirectories func(app.OpenDirectoryOptions) ([]string, error)
	// PickFiles chooses files through a picker that answers asynchronously, as
	// a browser's does. done runs once with the chosen files or the refusal.
	// Nil uses OpenFiles.
	PickFiles func(app.OpenFileOptions, func([]app.FileRef, error)) error
	// SaveTo chooses a download destination through a picker that answers
	// asynchronously and hands back the sink to write. done runs once with the
	// sink or the refusal. Nil uses SaveFile.
	SaveTo func(app.SaveFileOptions, func(*app.FileSink, error)) error
	// PickDirectoryFiles chooses one folder and streams every regular file in
	// it, each carrying its relative path. A browser grants only the chosen
	// files, so folder uploads use this instead of a directory path. Nil keeps
	// the desktop's OpenDirectories path.
	PickDirectoryFiles func(app.OpenDirectoryOptions, func([]app.FileRef, error)) error
	// Raise brings this window to the front, for a request from outside (a link,
	// or a second launch). Nil leaves the window where it is.
	Raise func()
	// RequestAttention asks the desktop to mark this window while it is in the
	// background: the taskbar button flashes on Windows, the Dock tile bounces
	// on macOS. Nil asks for nothing.
	RequestAttention func() error
	// StartAtLogin reads and changes starting the program at login. Nil hides
	// the setting.
	StartAtLogin *LoginStart
	// StartElevated starts a copy of the program with administrator rights,
	// given the arguments the copy is launched with (ElevatedTerminalArgs). Nil
	// hides every way to ask for one: this system has none, or the program
	// already runs with the rights.
	StartElevated func(args []string) error
	// Elevated makes this an elevated window: one of the copy that
	// StartElevated started. It shows the user's own look and nothing else of the
	// profile, and writes none of it; see elevated.go.
	Elevated bool
	// InstalledShells lists the shells this computer offers for a local terminal.
	// Nil looks at the computer.
	InstalledShells func() []localshell.Choice
	// StartShell is the shell the first terminal of an elevated window runs: a
	// program path, or "wsl:" and a distribution. A request the computer's own
	// shells do not include starts the default one. Empty is the default.
	StartShell string
	// StatusArea reports whether the application has an icon in the status
	// area, which is what makes "stay there on close" a choice. Nil, or false,
	// hides the setting.
	StatusArea func() bool
	// SetTrayIcon shows or hides the application's status-area icon, the choice
	// the General settings offer beside starting at login. Nil hides the setting.
	SetTrayIcon func(visible bool)
	// SetGlobalToggleShortcut registers, replaces or clears the system-wide
	// hotkey that brings Motty to the front or hides it. Nil hides the setting.
	SetGlobalToggleShortcut func(shortcut app.GlobalShortcut, enabled bool) error
	// GlobalShortcutPortal is present when binding may ask for desktop consent.
	GlobalShortcutPortal *GlobalShortcutPortal
	// CheckUpdate asks the release feed for the newest version using the given HTTP client (or default when nil).
	CheckUpdate func(*http.Client) (update.Release, error)
	// Updater installs a newer release over the running program, or downloads
	// its package when the installation cannot replace itself. Nil offers only
	// the release page.
	Updater Updater
	// Quit ends the application, every window of it. An update needs it to hand
	// over to the new version.
	Quit func()
	// OpenURL opens an external HTTP or HTTPS target. Nil uses app.OpenURL.
	OpenURL func(string) error
	// CLIAuthStart is a dedicated local auth terminal, never an AI-visible session.
	CLIAuthStart func(localshell.Config) (Shell, error)
	// Group lets this window's tabs move to and from the group's other windows.
	// Nil keeps tabs in their window.
	Group *Group
	// TearOff opens a new window with its top-left at origin (screen
	// coordinates) and calls adopt with its state before it first paints; it is
	// what dropping a tab outside every window does. Nil means a tab cannot be
	// torn off.
	TearOff func(origin gfx.Point, adopt func(*State)) error
	// OpenSizedWindow opens a new window whose content area is size and calls
	// adopt with its state before it first paints; it is how a link whose
	// ?size= names a window size opens that temporary window. Nil leaves the
	// link in the current window.
	OpenSizedWindow func(size gfx.Size, adopt func(*State)) error
	// SizedForLink says this window was opened at the content size its launch
	// argument's link asked for, so that link opens here instead of in another
	// window.
	SizedForLink bool
	// OpenDragPreview shows a picture of size at origin (screen coordinates),
	// drawn by paint, above every window; it is what follows a tab dragged out
	// of every window, where no window can draw it. An error, or nil, means the
	// platform cannot, and the window shows what it can at its own edge.
	OpenDragPreview func(size gfx.Size, origin gfx.Point, paint func(canvas *gfx.Canvas, size gfx.Size)) (DragPreview, error)
	// Blank starts the window empty: no tabs are restored into it.
	Blank bool
	// WindowID is which window of this run it is: the first is 1, and each window
	// keeps its own tabs, its own place and its own record under that number.
	// Zero is the first window.
	WindowID int
	// RememberWindowFrame saves where this window's content area is, and opens
	// the next first window there. Only the first window of a process sets it;
	// a torn-off or secondary window belongs to one session.
	RememberWindowFrame bool
	// OpenPath opens a local document with the system's default application. Nil
	// uses app.OpenPath.
	OpenPath func(string) error
	// LocalFolderShortcut looks up a folder without opening it. Nil uses
	// app.LocalFolderShortcut.
	LocalFolderShortcut func(string) (string, bool)
	// OpenFolder 在系统文件管理器中进入本地目录。
	OpenFolder func(string) error
	// RevealPath selects a completed local download in the system's file manager.
	// Nil uses app.RevealPath; tests may supply a recording function.
	RevealPath func(string) error
	// LaunchCustomEditor starts a user-chosen executable with one path. Nil uses
	// Viva's system launcher.
	LaunchCustomEditor func(executable, path string) error
	// OpenSchemeURL hands a link to the application registered for a custom URL
	// scheme, for the folder an editor is asked to open. Nil uses
	// app.OpenSchemeURL.
	OpenSchemeURL func(scheme, link string) error
	// SchemeHandlerAvailable reports whether an application is registered for a
	// custom URL scheme, to list only the editors that are installed. Nil uses
	// app.SchemeHandlerAvailable.
	SchemeHandlerAvailable func(scheme string) (bool, error)
	// DefaultSchemeRoute reports which application handles a custom URL scheme,
	// so the jms:// setting can say whether links open here or elsewhere. Nil
	// uses app.DefaultSchemeRoute.
	DefaultSchemeRoute func(scheme string) (app.SchemeRoute, error)
	// ClaimSchemeHandler makes Motty the handler for a custom URL scheme. Nil
	// uses app.ClaimSchemeHandler.
	ClaimSchemeHandler func(scheme string) error
	// ReleaseSchemeHandler puts back the handler a custom URL scheme had before
	// Motty claimed it. Nil uses app.ReleaseSchemeHandler.
	ReleaseSchemeHandler func(scheme, previous string) error
	// SchemeSettings reports whether the platform provides a system settings
	// screen to change custom URL scheme associations. Nil asks Viva for the
	// capability.
	SchemeSettings func() bool
	// OpenSchemeSettings opens the system settings screen where the user can
	// choose which app handles a custom URL scheme. Nil uses
	// app.OpenSchemeSettings.
	OpenSchemeSettings func(scheme string) error
	// FileIcon returns the system's icon for a local file or folder at the given
	// pixel size, as the file panel shows an application bundle with its own icon.
	// Nil uses app.FileIcon.
	FileIcon func(path string, pixels int) (gfx.Bitmap, error)
	// EditQuietPeriod is how long a file open in the system's editor must stay
	// as the editor wrote it before it is sent back. Zero means
	// defaultEditQuietPeriod.
	EditQuietPeriod time.Duration
	// PreferredLanguages is the system's language list, most preferred first. It
	// decides the language of a user who has not chosen one. Nil uses
	// app.PreferredLanguages.
	PreferredLanguages func() []string
	// SystemAppearance is the system's light or dark look. It decides the look of
	// a user who has not chosen one. Nil uses app.SystemAppearance.
	SystemAppearance func() app.Appearance
	// LockKeys reports which of this computer's lock keys are on, which a remote
	// desktop tells the system on the other side so that both keyboards type
	// the same case. Nil uses app.LockKeys. It is asked on the window thread,
	// where the platform answers.
	LockKeys func() gfx.LockKeys
	// WatchSystemAppearance calls its argument whenever the system's look changes
	// and returns what stops that. Nil uses app.WatchSystemAppearance.
	WatchSystemAppearance func(changed func()) (stop func())
	// WatchNetworkChanges calls its argument after each change of the machine's
	// network path — a different set of interface addresses, which is what a
	// Wi-Fi switch, an unplugged cable and a VPN coming up look like — and
	// returns what stops that. The report runs on a goroutine. Nil polls the
	// interfaces every two seconds; tests report changes by hand.
	WatchNetworkChanges func(report func(linkwatch.Change)) (stop func())
	// SetNativeAppearance pins the look of what the system draws for the window
	// (buttons, menus, dialogs, native text editing). Nil uses
	// app.SetNativeAppearance.
	SetNativeAppearance func(app.Appearance)
	// SetAppIcon updates this window and the application's status icon on the
	// event-loop thread when the icon color changes, including from another window.
	SetAppIcon func(app.WindowIcon)
	// Executable is the path of the running program, which the settings page
	// puts into the client configuration of the MCP server that needs no window.
	// Nil uses os.Executable.
	Executable func() (string, error)
	// SetClipboardText replaces the system clipboard after the configured OSC
	// 52 policy permits it. Nil uses app.SetClipboardText.
	SetClipboardText func(string) error
	// Async text access is used for user gestures on platforms that cannot
	// access the clipboard synchronously. A start error skips the callback.
	SetClipboardTextAsync func(string, func(error)) error
	ClipboardTextAsync    func(func(string, error)) error
	// SetSensitiveClipboardText writes a secret to the system clipboard with
	// platform privacy hints (excluding clipboard history and cloud sync where
	// supported) and returns a callback that clears the clipboard only when its
	// ownership or sequence number has not changed. Nil uses
	// app.SetSensitiveClipboardText.
	SetSensitiveClipboardText func(string) (func() (bool, error), error)
	// SensitiveClipboard reports whether SetSensitiveClipboardText can keep a
	// secret out of clipboard history and sync on this platform; without it a
	// password is never offered for copying. Nil asks Viva for the capability.
	SensitiveClipboard func() bool
	// ClipboardText reads the system clipboard for sharing and explicit paste.
	// Nil uses app.ClipboardText.
	ClipboardText func() (string, error)
	// ClipboardSequence distinguishes a fresh copy of the same text from a
	// delayed notification. Nil or zero means only content changes are known.
	ClipboardSequence func() uint32
	// SetPrimarySelection updates X11 PRIMARY as terminal text is selected. Nil
	// uses app.SetPrimarySelection; unsupported platforms ignore the error.
	SetPrimarySelection func(string) error
	// PrimarySelection reads X11 PRIMARY for a terminal middle-click. Nil uses
	// app.PrimarySelection.
	PrimarySelection func() (string, error)
	// ClipboardFiles reads the paths of the files the system clipboard holds: a
	// desktop session offers them to the remote system, and a paste in the
	// assistant's message box attaches them. Nil uses app.ClipboardFiles.
	ClipboardFiles func() ([]string, error)
	// SetClipboardFiles puts files on the system clipboard, as a file manager
	// does after a copy. Nil uses app.SetClipboardFiles.
	SetClipboardFiles func([]string) error
	// SetClipboardFilePromises puts files on the system clipboard whose content
	// is produced when the user pastes them, for a remote desktop's files that
	// stay on the server until then. Nil uses app.SetClipboardFilePromises.
	SetClipboardFilePromises func([]app.FilePromise, func()) error
	// ClipboardFilePromises reports whether the system clipboard can hold
	// promised files. Nil asks Viva for the capability.
	ClipboardFilePromises func() bool
	// ClipboardFilesImage reports whether a file copy may also offer its image.
	// Nil excludes macOS, where Finder advertises file icons as images.
	ClipboardFilesImage func() bool
	// ClipboardImagePNG reads an image from the system clipboard as PNG bytes.
	// Nil uses app.ClipboardImagePNG.
	ClipboardImagePNG func() ([]byte, error)
	// SetClipboardImage puts a picture the remote desktop copied on the system
	// clipboard as PNG bytes. Nil uses app.SetClipboardImage.
	SetClipboardImage func([]byte) error
	// HistoryPath is the command history's database. Empty means history.db
	// next to the state file; it is only opened once history is used.
	HistoryPath string
	// AIStorePath is the assistant's database. Empty means ai.db next to the
	// state file; it is only opened once the assistant is used.
	AIStorePath string
	// AISettingsChanged is called after the user changed an assistant setting.
	AISettingsChanged func()
	// AIProvider builds the client for a configured provider. Nil talks to the
	// real service; tests supply a fake.
	AIProvider func(store.Provider) llm.Provider
	// AIProviderScan detects magpie and cc-switch provider data for the AI
	// import dialog. Nil reads the standard locations. It is called only after
	// the user activates Import, never from a paint.
	AIProviderScan func() []aiproviderimport.SourceInfo
	// Notify shows a desktop notification a terminal's program asked for. Nil
	// uses app.SendNotification.
	Notify func(app.Notification) error
	// Bell sounds the terminal bell. Nil plays the system alert sound.
	Bell func() error
	// FontFamilies lists every installed font family, for the choice of the
	// interface's own. Nil uses the platform's list.
	FontFamilies func() []string
	// FontWeights lists the weights a family is installed with, ascending, for
	// the main and the bold text of the interface. Nil uses the platform's list,
	// and an empty list where the platform cannot report a family's weights.
	FontWeights func(family string) []int
	// MonoFaceWeights lists the weights the primary font of a fixed-pitch face
	// is installed with, the built-in terminal faces included. Nil uses the
	// platform's list, and an empty list where the platform cannot report them.
	MonoFaceWeights func(face gfx.MonoFace) []int
	// SetInterfaceFont names the family the window's text is drawn in, or ""
	// for the platform's own interface font, and the weights its main and bold
	// text are drawn at (0 for the platform's own); it reports whether the
	// platform can follow a family at all. Nil uses the platform's own.
	SetInterfaceFont func(family string, main, bold int) bool
	// SetTextLanguage names the language the interface's text is shaped in, as
	// a BCP 47 tag ("" follows the system's language). It decides the fonts the
	// platform falls back to for characters the interface face lacks: a
	// Traditional Chinese interface must not borrow Simplified Chinese glyphs
	// from a system set to Simplified Chinese. Nil uses app.SetTextLanguage.
	SetTextLanguage func(language string) bool
	// MonoFamilies lists the installed fixed-pitch font families. Nil uses
	// app.MonospaceFamilies.
	MonoFamilies func() []string
	// TerminalSymbolFont is the family of an icon-only font the application
	// registered at run time, or "". Every terminal face puts it last, for the
	// private-use glyphs the chosen font and the fallbacks lack.
	TerminalSymbolFont string
	// SetTerminalFontWeights names the weights the terminal's text is drawn at,
	// main for its regular text and bold for its bold runs (0 for the platform's
	// own), and reports whether the platform has the choice. Nil uses the
	// platform's own.
	SetTerminalFontWeights func(main, bold int) bool
	// WallNow is the time of day, for one-time codes. Nil uses time.Now.
	WallNow func() time.Time
	// Now is a monotonic clock, for how long a connection has taken and how long
	// a silent shell is waited for. Nil is the time since the workbench opened.
	Now func() time.Duration
	// SessionLogRunID names this process run for the connection journal. Empty
	// uses one random value for the whole process, which tests may override to
	// exercise startup recovery.
	SessionLogRunID string
}

func (options Options) withDefaults() Options {
	if options.KnownHostsPath == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = os.TempDir()
		}
		options.KnownHostsPath = filepath.Join(dir, buildinfo.DataName, "known_hosts")
	}
	if options.StatePath == "" {
		options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	}
	if options.Dial == nil {
		options.Dial = defaultDial
	}
	if options.ADBDevices == nil {
		client := adb.Client{}
		options.ADBDevices = client.Discover
	}
	if options.HDCDevices == nil {
		client := hdc.Client{}
		options.HDCDevices = client.Discover
	}
	if options.LaunchADBMirror == nil {
		client := adb.Client{}
		options.LaunchADBMirror = client.Launch
	}
	if options.TailscalePeers == nil {
		options.TailscalePeers = tailscale.Discover
	}
	if options.SaveFile == nil {
		options.SaveFile = app.SaveFile
	}
	if options.OpenFiles == nil {
		options.OpenFiles = app.OpenFiles
	}
	if options.OpenDirectory == nil {
		options.OpenDirectory = app.OpenDirectory
	}
	if options.OpenDirectories == nil {
		options.OpenDirectories = app.OpenDirectories
	}
	if options.OpenPath == nil {
		options.OpenPath = app.OpenPath
	}
	if options.LocalFolderShortcut == nil {
		options.LocalFolderShortcut = app.LocalFolderShortcut
	}
	if options.OpenFolder == nil {
		options.OpenFolder = openSystemFolder
	}
	if options.RevealPath == nil {
		options.RevealPath = app.RevealPath
	}
	if options.LaunchCustomEditor == nil {
		options.LaunchCustomEditor = app.OpenWith
	}
	if options.FileIcon == nil {
		options.FileIcon = app.FileIcon
	}
	if options.EditQuietPeriod <= 0 {
		options.EditQuietPeriod = defaultEditQuietPeriod
	}
	if options.OpenURL == nil {
		options.OpenURL = app.OpenURL
	}
	if options.OpenSchemeURL == nil {
		options.OpenSchemeURL = app.OpenSchemeURL
	}
	if options.SchemeHandlerAvailable == nil {
		options.SchemeHandlerAvailable = app.SchemeHandlerAvailable
	}
	if options.DefaultSchemeRoute == nil {
		options.DefaultSchemeRoute = app.DefaultSchemeRoute
	}
	if options.ClaimSchemeHandler == nil {
		options.ClaimSchemeHandler = app.ClaimSchemeHandler
	}
	if options.ReleaseSchemeHandler == nil {
		options.ReleaseSchemeHandler = app.ReleaseSchemeHandler
	}
	if options.SchemeSettings == nil {
		options.SchemeSettings = func() bool { return app.Supports(app.CapabilitySchemeSettings) }
	}
	if options.OpenSchemeSettings == nil {
		options.OpenSchemeSettings = app.OpenSchemeSettings
	}
	if options.PreferredLanguages == nil {
		options.PreferredLanguages = app.PreferredLanguages
	}
	if options.SystemAppearance == nil {
		options.SystemAppearance = app.SystemAppearance
	}
	if options.LockKeys == nil {
		options.LockKeys = app.LockKeys
	}
	if options.WatchSystemAppearance == nil {
		options.WatchSystemAppearance = app.WatchSystemAppearance
	}
	if options.WatchNetworkChanges == nil {
		options.WatchNetworkChanges = func(report func(linkwatch.Change)) func() {
			return linkwatch.Watch(report)
		}
	}
	if options.SetNativeAppearance == nil {
		options.SetNativeAppearance = app.SetNativeAppearance
	}
	if options.SetClipboardText == nil {
		options.SetClipboardText = app.SetClipboardText
		if !app.Supports(app.CapabilityClipboardText) && options.SetClipboardTextAsync == nil {
			options.SetClipboardTextAsync = app.SetClipboardTextAsync
		}
	}
	if options.SetSensitiveClipboardText == nil {
		options.SetSensitiveClipboardText = app.SetSensitiveClipboardText
	}
	if options.SensitiveClipboard == nil {
		options.SensitiveClipboard = func() bool { return app.Supports(app.CapabilityClipboardSensitive) }
	}
	if options.Executable == nil {
		options.Executable = executableOf
	}
	if options.ClipboardImagePNG == nil {
		options.ClipboardImagePNG = app.ClipboardImagePNG
	}
	if options.SetClipboardImage == nil {
		options.SetClipboardImage = app.SetClipboardImage
	}
	if options.ClipboardText == nil {
		options.ClipboardText = app.ClipboardText
		if !app.Supports(app.CapabilityClipboardText) && options.ClipboardTextAsync == nil {
			options.ClipboardTextAsync = app.ClipboardTextAsync
		}
		if options.ClipboardSequence == nil {
			options.ClipboardSequence = app.ClipboardSequence
		}
	}
	if options.SetPrimarySelection == nil {
		options.SetPrimarySelection = app.SetPrimarySelection
	}
	if options.PrimarySelection == nil {
		options.PrimarySelection = app.PrimarySelection
	}
	if options.ClipboardFiles == nil {
		options.ClipboardFiles = app.ClipboardFiles
	}
	if options.SetClipboardFiles == nil {
		options.SetClipboardFiles = app.SetClipboardFiles
	}
	if options.SetClipboardFilePromises == nil {
		options.SetClipboardFilePromises = app.SetClipboardFilePromises
	}
	if options.ClipboardFilePromises == nil {
		options.ClipboardFilePromises = func() bool { return app.Supports(app.CapabilityClipboardFilePromise) }
	}
	if options.Notify == nil {
		options.Notify = app.SendNotification
	}
	if options.Bell == nil {
		options.Bell = playBell
	}
	if options.MonoFamilies == nil {
		options.MonoFamilies = app.MonospaceFamilies
	}
	if options.SetTerminalFontWeights == nil {
		options.SetTerminalFontWeights = app.SetMonospaceFontWeights
	}
	if options.FontFamilies == nil {
		options.FontFamilies = app.FontFamilies
	}
	if options.FontWeights == nil {
		options.FontWeights = app.FontWeights
	}
	if options.MonoFaceWeights == nil {
		options.MonoFaceWeights = app.MonoFaceWeights
	}
	if options.SetInterfaceFont == nil {
		options.SetInterfaceFont = app.SetInterfaceFont
	}
	if options.SetTextLanguage == nil {
		options.SetTextLanguage = app.SetTextLanguage
	}
	if options.WallNow == nil {
		options.WallNow = time.Now
	}
	if options.Now == nil {
		opened := time.Now() // carries a monotonic reading
		options.Now = func() time.Duration { return time.Since(opened) }
	}
	return options
}

// modalKind says which dialog, if any, owns the window.
type modalKind uint8

const (
	modalNone modalKind = iota
	modalNewHost
	modalDeleteHost
	modalMoveHostGroup
	modalHostImportResult
	modalSessionImportPreview
	modalMobaEncoding
	modalFileZillaEncryption
	modalNewForward
	modalNewProxy
	modalProxyBatchAssociate
	modalProxyDeleteConfirm
	modalProxyBatchDeleteConfirm
	modalHostKey
	modalKeyPassphrase
	modalPassword
	modalRemoteClipboard
	modalCommandPalette
	modalShortcutCapture
	modalStateNotice
	modalDevelopmentImport
	modalVaultUnlock
	modalVaultForget
	modalHighlightRule
	modalRuleManager
	modalSettingsManage
	modalSnippetDelete
	modalSnippetGroups
	modalSnippetMoveGroup
	modalQuickSave
	modalSnippetGroupRename
	modalSnippetGroupDelete
	modalSnippetVariables
	modalImportSessions
	modalImportAgent
	modalTailscale
	modalFontPicker
	modalOutboundProxy
	modalForm
	modalRemoteTools
	modalFileTransfer
	modalXYTransfer
	modalOpenLink
	modalRenameTab
	modalLocalStartupCommand
	modalDesktopResolution
	modalAIRename
	modalCloseTabs
	modalQuitKeepWindows
	modalSessionLink
	modalConnectionTimings
	modalAutofillRule
	modalTriggerRule
	modalTriggerAlert
	modalAutofillConfirm
	modalUpdate
	modalUpdateProgress
	modalFileProperties
	modalDashboard
	modalDashboardAdd
	modalModuleWindows
	modalSFTPColumns
	modalSudoSFTP
	modalTerminalInput
	modalDeleteRule
	modalWorkspaceDraft
	modalWorkspaceSave
	modalWorkspaceTemplateDelete
	modalLocalProxy
	modalCredential
	modalProxyProfile
	modalPasteReview
	modalThemeEditor
	modalAgentHosts
	modalHostKeyDeploy
	modalAppLock
	modalRecordingPlayback
	modalCopyCredentialConfirm
	modalSSHUsername
	modalX11Access
	modalDesktopSecurity
)

// tone colors a session's headline.
type tone uint8

const (
	toneBusy tone = iota
	toneOK
	toneFail
)

// maxBannerLines bounds how much of a server banner the terminal shows.
const maxBannerLines = 8

// startConnection dials host for session and shows progress on its connection
// page. A tab that is dialed again keeps its terminal history. Dialing returns
// at once; everything after happens on the connection's goroutine. An SSH tab
// whose host names no login may wait for one first (see waitForSSHUsername).
func (state *State) startConnection(session *Session, host Host) {
	host = state.withAskedUser(session.host, host).forNewLogin()
	if state.waitForSSHUsername(session, host) {
		return
	}
	state.startResolvedConnection(session, host)
}

func (state *State) startResolvedConnection(session *Session, host Host) {
	session.usernameAsked, session.usernameQueued = false, false
	session.recordRecent = !session.autoRestore
	state.cancelReconnect(session)
	// A user dial is a new logical session; automatic retries and the
	// share-refusal re-dial go through startConnectionMode and keep the row.
	state.startSessionLog(session, host)
	state.startConnectionMode(session, host, false)
}

func (state *State) startConnectionMode(session *Session, host Host, automatic bool) {
	state.startConnectionWithSize(session, host, automatic, nil)
}

func (state *State) startConnectionWithSize(session *Session, host Host, automatic bool, resize *desktopTarget) {
	if state.appAccessBlocked() {
		return
	}
	// A terminal may outlive an edit that turned its host into a file account.
	if host.Protocol == protocolSFTP {
		state.cancelReconnect(session)
		if !automatic {
			state.openHostSFTPWindow(host)
		}
		return
	}
	if !host.isLocal() && state.connectionNeedsVaultIdentities(host) {
		if automatic {
			// A restore or retry runs without the user asking for a key, so it
			// may use only a store that is already unlocked.
			_ = state.tryLoadVaultIdentities()
		} else {
			_ = state.loadVaultIdentities()
		}
	}
	if workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
		state.clearWorkspaceBroadcast(workspaceID)
	}
	if automatic {
		session.recordRecent = false
	}
	// A multiplexer tab attaching again borrows the tab it was opened on, as it
	// did when it opened, whatever the sharing setting says about splits.
	borrow := session.muxBorrow
	session.muxBorrow = 0
	session.muxRestoreAttach, session.muxRestoring = session.muxRestoring && borrow != 0, false
	session.resetLatency()
	avoidShare := session.avoidShare || loopbackTunnel(host)
	session.freshOTP = session.avoidShare && session.tabShare != nil
	session.avoidShare = false
	session.tabShare, session.waitingFor = nil, nil
	session.shared, session.sharedFrom = false, 0
	// A new transport deserves its own attempt: the server may accept another
	// channel now, or the host may have changed.
	session.fileConnectionSeparate = false
	session.closeSSHBrowser()
	session.stopRemoteLogs()
	state.redialSessionForwards(session.ID)
	state.closeCompletionPath(session)
	state.closeSFTP(session)
	state.stopRemoteStats(session)
	session.sudoCommands, session.sudoPassword = false, ""
	if session.term != nil && session.term.shell != nil {
		releaseShell(session.term.shell)
	}
	if session.conn != nil || automatic {
		session.pendingSnippet = nil
	}
	session.term.abandonShell()
	if session.conn != nil {
		session.conn.Cancel()
	}
	if session.term != nil {
		session.term.recording.stop()
		state.stopTerminalOutputLog(session.term)
	}
	if !automatic {
		state.cancelReconnect(session)
	}
	session.established = false
	session.disconnected = false
	if session.restored && session.HostID == localHostID && state.localStart == localStartHome {
		// The folder a restored tab was left in is what the home choice
		// forgets; a tab that ends and starts again in this run keeps its own.
		session.localDirectory = ""
	}
	session.autoRestore = session.restored && session.autoRestore
	// Only a connection the user starts arms fullscreen: a restored tab and an
	// automatic retry or resize redial keep what the session already has. A
	// retry of a user's failed dial keeps it armed, so the desktop still opens
	// fullscreen once the server answers.
	if !automatic {
		session.autoFullscreen = host.Protocol == protocolRDP && host.AutoFullscreen && !session.autoRestore
	}
	session.restored, session.restoreNote = false, ""
	session.host = host
	session.dialedProtocol, session.dialedTerminal = host.Protocol, host.Terminal
	session.freezeDialedSSHPolicy(host)
	session.reusePolicy = reusePolicyFor(host)
	session.reuseOptions = host.SSHOptions.Clone()
	session.reuseRoute, session.reuseRouteValid = state.reuseRouteFor(host)
	session.foreground = localForeground{}
	session.Address = state.sessionAddress(host)
	session.endpoint = sshconn.Endpoint{Host: host.Address, Port: host.Port, User: state.login(host)}
	session.role = sshconn.EndpointTarget
	session.jumpPath = ""
	session.desktopTunnel = false
	pendingRelayTarget := session.reuseRoute.pendingRelayTarget
	if pendingRelayTarget == "" && host.tunneled() {
		if _, routed := state.proxyRouteForTarget(host.ID); !routed {
			_, _, pendingRelayTarget = state.hostCatalog.resolveProxyChain(state.gatewayFor(host), true, nil)
		}
	}
	if pendingRelayTarget != "" {
		session.conn = nil
		session.dialedTarget = session.endpoint
		state.finishStartingConnection(session, automatic)
		state.apply(session, sshconn.Status{Phase: sshconn.PhaseFailed, Endpoint: session.endpoint, Err: state.relayApprovalError(pendingRelayTarget)})
		return
	}
	if host.isLocal() {
		// A shell on this machine: nothing to dial, so it is connected at once.
		if state.preparingInitialLocal {
			conn := newLocalConn(host.localShell, state.networkProxy)
			conn.backgroundShell, conn.prepareOnWake = true, true
			session.conn = conn
			state.finishStartingConnection(session, automatic)
			return
		}
		session.conn = state.localConnection(session, host)
		state.finishStartingConnection(session, automatic)
		// There is no goroutine to report that it is connected, so say so now:
		// the shell starts here instead of on a wake nobody would send.
		if status := session.conn.Status(); status.Version != session.version {
			state.apply(session, status)
		}
		state.pump(session)
		return
	}
	if host.isDesktop() {
		// A remote desktop: dialed in the background, through SSH if the host says so.
		var target desktopTarget
		keyboardReleased := resize != nil && session.desk != nil && session.desk.released
		var previous *desktopConn
		if resize == nil {
			// Measure before dropping the desktop. Otherwise the tab briefly
			// reserves room for a terminal toolbar and the larger picture
			// triggers a second RDP login when reconnect on resize is on.
			target = state.desktopTargetFor(session, host.Chromeless)
		} else {
			target = *resize
			previous, _ = session.conn.(*desktopConn)
			session.inheritedPasswordName, session.inheritedPassword = session.typedPasswordName, session.typedPassword
		}
		session.closeDesktop()
		conn := state.newDesktopConn(session, host, target, previous)
		conn.resizeRedial, conn.keyboardReleased = resize != nil, keyboardReleased
		session.conn = conn
		state.finishStartingConnection(session, automatic)
		return
	}
	if host.mosh() {
		// An SSH host whose terminal runs over mosh: the SSH connection is the
		// bootstrap, and the session has no SSH server once it is up.
		config, _ := state.sshConfigFor(session, host)
		session.conn = state.newBootConn(session, host, config, "mosh", launchMosh)
		state.finishStartingConnection(session, automatic)
		return
	}
	if host.et() {
		// An SSH host whose terminal runs over Eternal Terminal: the SSH
		// connection starts etterminal, and the session has no SSH server once
		// the terminal is up.
		config, _ := state.sshConfigFor(session, host)
		launch := launchET(etDialer(host, state.proxyForHost(host)), session.jumpPath != "")
		session.conn = state.newBootConn(session, host, config, "et", launch)
		state.finishStartingConnection(session, automatic)
		return
	}
	if host.Protocol.isDevice() {
		// A device tab: adb or hdc answers here, the terminal runs the tool's
		// shell, and the file panel streams through the same executable.
		notify := state.notifyFor(session)
		switch {
		case host.Protocol == protocolADB && state.options.ADBConn != nil:
			session.conn = state.options.ADBConn(host, notify)
		case host.Protocol == protocolADB:
			session.conn = state.newADBConn(host, notify)
		case state.options.HDCConn != nil:
			session.conn = state.options.HDCConn(host, notify)
		default:
			session.conn = state.newHDCConn(host, notify)
		}
		state.finishStartingConnection(session, automatic)
		return
	}
	if host.Protocol == protocolFTP {
		// An FTP host has no shell to run. A tab is never opened for one (see
		// createHostSession), so this is the route a restored or linked session
		// takes: it gets the file connection and says what it is.
		session.conn = state.newFTPConn(host, state.notifyFor(session))
		state.finishStartingConnection(session, automatic)
		return
	}
	if !host.isSSH() {
		// Telnet and serial: a stream, dialed in the background.
		session.conn = state.newStreamConn(host, state.notifyFor(session))
		state.finishStartingConnection(session, automatic)
		return
	}
	state.connectSSHTransport(session, avoidShare, borrow)
	if session.duplicatePending && session.conn == nil {
		return
	}
	if session.muxRestoreAttach && session.conn == nil {
		// The restore only borrows: refused, the tab goes back to its page,
		// where Connect dials it as the user's own.
		session.muxRestoreAttach = false
		state.abandonRestoredConnect(session)
		return
	}
	state.finishStartingConnection(session, automatic)
	if session.shared {
		state.startBorrowedShell(session)
	}
}

// connectSSHTransport chooses a transport for a terminal, including tabs
// whose original dial finished while they waited. Only splits and copies
// follow the global sharing preference.
//
// borrow, if not 0, is the tab a multiplexer tab attaching again was opened
// on: its connection is borrowed first, as it was when the tab opened.
func (state *State) connectSSHTransport(s *Session, avoidShare bool, borrow uint32) {
	config, valid := state.sshConfigFor(s, s.host)
	s.dialedTarget = sshconn.Endpoint{Host: config.Host, Port: port22(config.Port), User: config.User}
	s.dialedStepApproval = s.host.loginSteps.Approval
	// Let the shell receive the login message before any probes (ADR 0025). A
	// multiplexer tab that looks for its session before it attaches runs that
	// command first, and an attach shows no login message: its commands must
	// not wait for a shell that waits for them.
	config.PrimaryShell = !s.muxCheckOnOpen
	s.conn, s.tabShare, s.waitingFor = nil, nil, nil
	switch {
	case !valid || avoidShare:
	case borrow != 0:
		if shared, lender := state.shareBorrowedConnection(s, borrow); shared != nil {
			s.conn, s.sharedFrom = shared, lender.ID
			break
		}
		if shared, lender := state.shareFrom(s, s.host, borrow); shared != nil {
			s.conn, s.sharedFrom = shared, lender.ID
			break
		}
		s.tabShare = state.tabShareFor(s, config)
		state.shareTab(s)
	case s.splitFrom == 0:
		s.tabShare = state.tabShareFor(s, config)
		state.shareTab(s)
	case state.shareConnections == shareConnectionsOn:
		if shared, lender := state.shareBorrowedConnection(s, s.splitFrom); shared != nil {
			s.conn, s.sharedFrom = shared, lender.ID
		}
	}
	s.shared = s.conn != nil
	if (s.duplicatePending || s.muxRestoreAttach) && !s.shared {
		if s.err == nil {
			s.err = sshconn.ErrNotShareable
		}
		return
	}
	if !s.shared && s.waitingFor == nil {
		s.conn = state.options.Dial(config)
	}
}

// A borrowed connection is ready immediately. No dial will wake this window.
func (state *State) startBorrowedShell(session *Session) {
	if status := session.conn.Status(); status.Version != session.version {
		state.apply(session, status)
	}
	state.pump(session)
}

// freezeDialedSSHPolicy records the host-owned SSH policy this session is about
// to dial, so shareFrom can match a standalone SFTP window or monitor source
// against a live terminal transport dialed under the same policy.
func (session *Session) freezeDialedSSHPolicy(host Host) {
	session.dialedHostAuth = host.Auth
	session.dialedHostIdentity = host.Identity
	session.dialedHostCredential = host.Credential
	session.dialedHostIdentitiesOnly = host.IdentitiesOnly
	session.dialedAlgoMode, session.dialedAlgoList = host.savedAlgo()
	session.sshOptions = host.SSHOptions.Clone()
}

// inheritDialedSSHPolicy gives a tab opened on source's transport the policy
// that transport was dialed with, as source froze it: the tab's connection is
// that dial, so it can lend it as source does (see shareFrom), even after
// source has closed.
func (session *Session) inheritDialedSSHPolicy(source *Session) {
	session.dialedHostAuth, session.dialedHostIdentity = source.dialedHostAuth, source.dialedHostIdentity
	session.dialedHostCredential, session.dialedHostIdentitiesOnly = source.dialedHostCredential, source.dialedHostIdentitiesOnly
	session.dialedAlgoMode, session.dialedAlgoList = source.dialedAlgoMode, source.dialedAlgoList
	session.sshOptions = source.sshOptions.Clone()
	session.authentication = source.authentication
	session.jumpPath, session.jumpPolicies = source.jumpPath, slices.Clone(source.jumpPolicies)
	session.proxyRoute = source.proxyRoute
	session.interactiveSFTP = source.interactiveSFTP
	session.interactiveOnly, session.deviceConsole = source.interactiveOnly, source.deviceConsole
}

// sshConfigFor is how to connect to an SSH host: its endpoint, identities and
// keep-alive, and the jump chain its route names, which it also records as the
// session's path. valid is false when the route is broken, and the config then
// has no host to dial.
func (state *State) sshConfigFor(session *Session, host Host) (config sshconn.Config, valid bool) {
	// Reading stored keys needs the vault key. A store that is already unlocked
	// answers here; a locked one waits for the user to open a key surface or
	// start a connection, never for a background dial.
	_ = state.tryLoadVaultIdentities()
	config, route, valid := state.hostCatalog.sshConfigFor(host, session.host, state.connectionEnv(state.notifyFor(session)))
	// A hardware security key signs through an agent. The window prepares one
	// lazily, only when an identity turns out to be an sk-* key, and releases
	// it with the connection.
	config.SecurityKeyAgent = newSecurityKeyAgent(state).Agent
	session.proxyRoute, session.jumpPath = route.proxyKey, route.jumpPath
	session.jumpPolicies = route.jumpPolicies
	// Freeze how this endpoint authenticates and which probes it allows, as the
	// transport will: a later host edit, or another host at the same address,
	// must not describe this dial after the fact.
	session.authentication = config.Authentication[sshconn.Endpoint{Host: config.Host, Port: config.Port, User: config.User}]
	session.interactiveSFTP = config.InteractiveSFTP
	session.interactiveOnly, session.deviceConsole = config.InteractiveOnly, config.DeviceConsole
	return config, valid
}

func (state *State) reuseRouteFor(host Host) (connectionRoute, bool) {
	if host.isLocal() || host.Protocol == protocolSerial || host.Protocol.isDevice() {
		return connectionRoute{}, true
	}
	config, route, valid := state.hostCatalog.sshConfigFor(host, host, state.connectionEnv(nil))
	return route, valid && (config.Proxy == nil || config.Proxy.Err == nil)
}

// connectionEnv is what resolving a connection needs that the catalog does not
// hold: the trusted-keys file, the vault, and how to wake this window.
func (state *State) connectionEnv(notify func()) connectEnv {
	env := connectEnv{
		KnownHostsPath:          state.options.KnownHostsPath,
		Notify:                  notify,
		ProxyLocked:             errors.New(state.messages.Tools.ProxyPasswordLocked),
		ProxyCommandUnconfirmed: errors.New(state.messages.Tools.ProxyCommandUnconfirmed),
		ProxyProfileUnconfirmed: errors.New(state.messages.ProxyProfiles.CommandUnconfirmed),
	}
	// The hook and the runtime check are installed for every connection. The
	// check reads the current switch, so a connection opened before the switch
	// was turned on can start tracing, and one opened while it was on stops
	// tracing as soon as it is turned off.
	env.SSHDebugLog = state.writeSSHDebugLog
	env.SSHDebugEnabled = state.sshDebugLogEnabled
	if state.secrets.vault != nil {
		env.Passwords = connectionSecrets{vault: state.secrets.vault}
	}
	return env
}

// connectionSecrets is the vault as a dial reads it: only a key already in
// memory answers. The caller loads the key before a user-started connection
// (see startConnectionWithSize) and tries without prompting for an automatic
// one; a dial itself never opens an unlock prompt.
type connectionSecrets struct {
	vault *vault.Vault
}

func (secrets connectionSecrets) Get(name string) (string, bool, error) {
	return secrets.vault.GetIfKeyLoaded(name)
}

// writeSSHDebugLog records one redacted connection trace line. The text comes
// only from sshconn's stage snapshots; the diagnostics report applies the
// usual host, account and credential redaction when it exports the log.
func (state *State) writeSSHDebugLog(format string, args ...any) {
	if state.options.Log == nil {
		return
	}
	fmt.Fprintf(state.options.Log, "ssh debug: "+format+"\n", args...)
}

// sshDebugLogEnabled reads the current switch, so turning detailed logging off
// also stops connections that were already open when it was turned on.
func (state *State) sshDebugLogEnabled() bool {
	if state.sshDebugLogProcess != nil {
		return state.sshDebugLogProcess.Load()
	}
	return state.sshDebugLog.Load()
}

func (session *Session) sameSSHPolicy(other *Session) bool {
	return other.jumpPath == session.jumpPath && other.proxyRoute == session.proxyRoute &&
		slices.EqualFunc(other.jumpPolicies, session.jumpPolicies, jumpPolicy.equal) &&
		other.dialedAlgoMode == session.dialedAlgoMode && other.dialedAlgoList == session.dialedAlgoList &&
		other.dialedHostAuth == session.dialedHostAuth && other.dialedHostIdentity == session.dialedHostIdentity &&
		other.dialedHostCredential == session.dialedHostCredential && other.dialedHostIdentitiesOnly == session.dialedHostIdentitiesOnly &&
		other.interactiveOnly == session.interactiveOnly && other.interactiveSFTP == session.interactiveSFTP && other.deviceConsole == session.deviceConsole &&
		other.sshOptions.Equal(session.sshOptions) && other.authentication.Equal(session.authentication)
}

// shareFrom opens a session on the connection the pane a split repeats already
// has to the same host through the same jumps, so the split needs no new
// handshake, no new host-key check and no new password. It returns nil when
// there is no such connection, or when the server will not lend it.
//
// Splits, file windows and monitors match the same saved host. A new terminal
// tab has a separate opt-in rule (see shareTab), since some bastions bind
// every channel to the first asset picked on that connection (#2164).
//
// The two sessions must also have dialed the same authentication policy. A
// transport opened with a key is not a password login: lending it to a host
// whose policy is a password would log that host in with a method it is not
// configured for, and get past a server that refuses that method. The same
// holds for the interactive-only policy: the probes are the destination's
// question, and a transport dialed without them cannot start asking (no RTT,
// no shell integration), while one dialed with them must not serve a host that
// now refuses them.
func (state *State) shareFrom(session *Session, host Host, only uint32) (Connection, *Session) {
	address := state.sessionAddress(host)
	if only == 0 {
		only = session.splitFrom
	}
	for index := range state.sessions {
		other := &state.sessions[index]
		// A split borrows only the transport of the pane it repeats, and a
		// multiplexer tab only that of the tab it was opened on.
		if only != 0 && other.ID != only {
			continue
		}
		// The saved host may have been edited since this transport was opened.
		// Compare its dialed account/address, not the next connection's settings.
		if other.ID == session.ID || other.conn == nil || other.host.CatalogID != host.CatalogID || other.Address != address ||
			other.host.linkOrigin != host.linkOrigin || !session.sameSSHPolicy(other) {
			continue
		}
		lender, ok := other.conn.(sharer)
		if !ok {
			continue
		}
		if shared, err := lender.Share(state.notifyFor(session)); err == nil {
			return shared, other
		} else if session.duplicatePending {
			session.err = err
		}
	}
	return nil, nil
}

// shareBorrowedConnection lends the transport of the session a split,
// terminal copy or multiplexer tab repeats. The new tab is that session's
// shell on its transport, as a container or multiplexer tab opened from it
// is, so it takes the transport's dialed endpoint and policy even when the
// saved host has been edited since that dial: an edit reaches the next dial,
// not the authorization the source tab still holds. The new session keeps its
// own host for a later reconnect.
func (state *State) shareBorrowedConnection(session *Session, sourceID uint32) (Connection, *Session) {
	if sourceID == 0 || sourceID == session.ID {
		return nil, nil
	}
	source, ok := state.sessionByIDPointer(sourceID)
	if !ok || source.conn == nil || source.host.CatalogID != session.host.CatalogID || source.host.linkOrigin != session.host.linkOrigin {
		return nil, nil
	}
	lender, ok := source.conn.(sharer)
	if !ok {
		return nil, nil
	}
	shared, err := lender.Share(state.notifyFor(session))
	if err != nil {
		if session.duplicatePending {
			session.err = err
		}
		return nil, nil
	}
	session.inheritDialedSSHPolicy(source)
	session.Address, session.dialedTarget = source.Address, source.dialedTarget
	return shared, source
}

// finishStartingConnection resets what the connection page shows for a
// connection that has just been created, and gives the session its screen.
func (state *State) finishStartingConnection(session *Session, automatic bool) {
	state.stopBitwardenLookup(session.ID)
	if state.bitwarden.unlockSession == session.ID {
		state.stopBitwardenUnlock()
	}
	session.version = 0
	session.phase = sshconn.PhaseConnecting
	session.answered, session.prompt, session.otpSent, session.round = 0, 0, nil, 0
	session.passwordSaveChoice = passwordSaveChoice{}
	session.exchange, session.seenExchange, session.factorAccepted = 0, 0, false
	session.busy = true
	session.tone = toneBusy
	session.stage, session.since, session.finished = stageConnect, state.now(), 0
	session.endedAt = time.Time{}
	session.showLog, session.serverVersion, session.method = false, "", ""
	session.err, session.shellFailed, session.keptAfterShell = nil, false, false
	session.agentErr = nil
	session.hostKey = sshconn.HostKeyInfo{}
	if automatic {
		state.recordConnectionEvent(session, connectionEventReconnectStarted, "")
	} else {
		state.recordConnectionEvent(session, connectionEventConnectStarted, "")
	}
	if session.term == nil {
		geometry := state.layoutForSession(session.ID)
		session.term = newTerminalWithScrollback(geometry.cols, geometry.rows, state.effectiveTerminalScrollback())
		session.term.setCommandBlocks(state.terminalCommandBlocks)
		state.configureTerminal(session)
	} else {
		// A reconnect invalidates any list built from the old prompt.
		state.closeCompletionList()
		t := session.term
		t.screen.SetAdvertiseSixel(state.hostAdvertisesSixel(session.host))
		t.shell, t.ended, t.live, t.inputSent, t.told = nil, false, false, false, toldNothing
		t.cancelTelnetLogin()
		t.telnetLoginHandled = false
		t.focusKnown, t.focusReported = false, false
		t.endedClean = false
		t.endedByInput = false
		t.noShellTold = false
		t.resetFolderSync()
		t.rx = t.rx[:0]
		t.skippedEndpoint, t.skippedRole, t.skipsTold = sshconn.Endpoint{}, sshconn.EndpointTarget, 0
		t.preedit = app.TextState{}
		t.write([]byte("\r\n"))
	}
	state.describe(session)
	session.term.find.refreshIfChanged(session.term, state.messages, 0)
	// A dial was just started; if it is the first live connection, the network
	// path it is bound to has to be watched from here, before any status wakes
	// the window.
	state.syncLinkWatch()
}

// Wake applies connection changes to the UI state and moves shell output onto
// the screens. The window calls it on its own thread before a repaint that a
// connection goroutine asked for, so Paint only ever reads state. It does
// nothing for sessions whose status is unchanged and whose shell is quiet.
func (state *State) Wake() {
	defer state.syncWindowTitle()
	// Every session this pass pumps shares one window of parse time, and the
	// pass ends with it; see pumpBudget.
	state.pumpOpen = false
	defer func() { state.pumpOpen = false }()
	defer state.syncTerminalFocus()
	state.drainAppLockResults()
	state.pumpVaultSSHAgentRequests()
	state.drainTriggerCommands()
	state.drainOutputLogs()
	state.showNextTriggerAlert()
	if state.appAccessBlocked() {
		// Keep connected programs moving while their screens are concealed. The
		// regular pump bounds its backlog and suppresses interactive effects
		// while locked; new shells and automation wait for the normal wake.
		for i := range state.sessions {
			s := &state.sessions[i]
			if s.term != nil && s.term.shell != nil {
				state.pump(s)
			}
			if s.transfer.phase == transferRunning || s.transfer.phase == transferClosing {
				state.pumpSessionTransfer(s)
			}
		}
		return
	}
	state.receiveProfileRetry()
	defer state.syncDesktopFullscreen()
	defer state.syncMenuBar()
	defer state.syncDesktopSleep()
	defer state.flushTerminalDirectories()
	defer state.syncLocalProxySessions()
	defer state.syncDetachedModules()
	state.adoptHistoryClear()
	state.adoptCompletion()
	state.pumpNoteLinks()
	state.pumpRevealResults()
	state.pumpFileWindows()
	if state.syncPending {
		state.syncPending = false
		if state.syncLeader() == state {
			state.autoSync()
		}
	}
	if state.restorePending {
		state.restorePending = false
		state.resolvePreparedLocalSessions()
		// Local shells first: they dial nothing, so they need not share the
		// bound on how many connections one restore opens.
		state.startRestoredLocalSessions()
		state.connectRestoredSessions()
		if state.options.InitialLocalTerminal == nil {
			state.openStartupSessions()
		}
	}
	if state.forwardStartPending {
		state.forwardStartPending = false
		state.startAutoStartForwards()
	}
	state.applyLinkChange()
	state.advanceReconnects()
	state.pumpHostTest()
	state.pollHostKeyDeployment()
	state.probeLatency()
	findNow := state.now()
	var endedTabs []uint32
	waiting := false
	for index := range state.sessions {
		session := &state.sessions[index]
		waiting = waiting || session.waitingFor != nil
		if session.conn != nil {
			if status := session.conn.Status(); status.Version != session.version {
				state.apply(session, status)
			}
		}
		state.pumpSFTP(session)
		state.pumpRemoteStats(session)
		state.pumpDesktop(session)
		state.pump(session)
		state.checkPendingExec(session.term)
		state.pumpCompletionPath(session)
		state.pumpCompletionChain(session)
		state.advanceInjection(session, findNow)
		state.advancePasteQueue(session, findNow)
		state.runLoginCommand(session)
		state.runPendingSFTPExecute(session)
		state.runIdleKeepAlive(session, findNow)
		// A session-local charset notice or auto-sized line-number gutter can
		// change the available character grid. Resize after parsing output,
		// never reentrantly from an OSC callback.
		state.fitTerminal(session)
		state.followTerminalDirectory(session)
		if (session.ID == state.activeSessionID && state.activeSection == sectionTerminal && state.monitorShown(state.deck.ActiveWorkspace())) ||
			state.sidePanelDetachedForSession(sidePanelMonitor, session.ID) {
			state.ensureMonitor(session)
		} else if session.stats != nil && session.stats.panel.worker != nil {
			session.stats.panel.worker.Close()
			session.stats.panel.worker = nil
		}
		if session.term != nil {
			session.term.find.refreshIfChanged(session.term, state.messages, findNow)
			state.stepSelectionScroll(session.term, findNow)
		}
		// Collected rather than closed here: closing deletes the session this
		// loop is walking.
		if session.duplicatePending && (session.shellFailed || session.phase == sshconn.PhaseClosed || session.phase == sshconn.PhaseFailed) {
			endedTabs = append(endedTabs, session.ID)
		} else if state.shouldCloseEndedSession(session) {
			endedTabs = append(endedTabs, session.ID)
		}
	}
	if waiting {
		state.advanceTabShares()
	}
	for _, id := range endedTabs {
		if session, ok := state.sessionByIDPointer(id); ok && session.duplicatePending {
			closeFailedDuplicate(state, session, true)
		} else {
			state.closeEndedSession(id)
		}
	}
	state.refreshOutputAlerts(nil)
	state.pumpForwardTunnels()
	state.pumpWebBrowsers()
	state.pumpForwards()
	state.pumpTransfer()
	defer state.syncShortcutCapture()
	state.offerClipboard()
	state.runLaunches()
	if state.updateAtStart && !state.updateStarted && !updatesManagedByServer() {
		state.updateStarted = true
		state.scheduleUpdateCheck(state.update.firstDelay)
	}
	state.pumpSFTPConnections()
	state.syncSFTPWindows()
	state.wakeEmbeddedSFTPWindows()
	state.pumpDashboard()
	state.pumpSessionLogs()
	state.showNextPrompt()
	state.drainAI()
	state.advanceTabHover()
	state.syncNoteWindows()
	state.aiPumpCLILogin()
	state.syncRemoteToolsWindows()
	state.pumpExternalEdits()
	// Sessions were created, ended, or moved into a retry above: the network
	// watcher follows the live ones, so idle windows poll nothing.
	state.syncLinkWatch()
}

// apply reads one status into a session: its dot, its busy flag, and the next
// lines of its story on the screen.
func (state *State) apply(session *Session, status sshconn.Status) {
	if session.autoRestore {
		if isPromptPhase(status.Phase) && !state.canAutofill(session, status) {
			// Restore only connects what needs no one; a question for the user
			// returns the tab to its page instead of opening a dialog.
			state.abandonRestoredConnect(session)
			return
		}
		if status.Phase == sshconn.PhaseConnected || status.Phase == sshconn.PhaseFailed || status.Phase == sshconn.PhaseClosed {
			session.autoRestore = false
		}
	}
	if status.Phase == sshconn.PhaseConnected && status.EndpointRole != sshconn.EndpointProxyJump && !session.isLocal() {
		state.rememberRecentConnection(session)
	}
	previousPhase := session.phase
	session.version = status.Version
	session.phase = status.Phase
	state.adoptAuthPrompt(session, status)
	session.securityKey = status.SecurityKey
	session.busy = false
	session.hostKey = status.HostKey
	session.questions = status.Questions
	session.identity = status.IdentityPath
	if status.Endpoint.Host != "" {
		session.endpoint = status.Endpoint
		session.role = status.EndpointRole
	}
	if status.ServerVersion != "" {
		session.serverVersion = status.ServerVersion
	}
	if status.Method != "" {
		session.method = status.Method
	}
	state.adoptSystem(session, status)
	state.adoptProbesAnswered(session, status)
	state.adoptProbeRefusal(session, status)
	switch {
	case status.EndpointRole == sshconn.EndpointProxyJump && status.Phase != sshconn.PhaseConnected:
		session.stage = stageConnect
	case status.Phase == sshconn.PhaseConnecting:
		session.stage = stageConnect
	case status.Phase == sshconn.PhaseHostKeyPrompt:
		session.stage = stageHostKey
	case status.Phase == sshconn.PhaseAuthenticating || status.Phase == sshconn.PhaseKeyPassphrasePrompt || status.Phase == sshconn.PhasePasswordPrompt:
		session.stage = stageLogin
	case status.Phase == sshconn.PhaseConnected:
		session.stage = stageShell
	case status.Phase == sshconn.PhaseFailed || status.Phase == sshconn.PhaseClosed:
		if session.finished == 0 {
			session.finished = state.now()
		}
	}

	if status.Err != nil && !session.disconnected {
		session.err, session.agentErr = status.Err, status.AgentErr
		if errors.Is(status.Err, sshconn.ErrHostKeyChanged) && status.EndpointRole != sshconn.EndpointProxyJump {
			session.stage = stageHostKey // refused while the key was being checked
		}
	}
	// A late channel error after a disconnect belongs to the old
	// transport. Let the reconnect policy coordinate the new attempt.
	if session.tabShare != nil && (status.Phase == sshconn.PhaseClosed || status.Phase == sshconn.PhaseFailed) {
		session.term.abandonShell()
	}
	state.recordConnectionStatus(session, previousPhase, status)
	state.updateReconnect(session, status)
	if status.Phase == sshconn.PhaseFailed || status.Phase == sshconn.PhaseClosed || session.reconnectPending {
		session.pendingSnippet = nil
		if session.term != nil {
			session.term.login.bound = nil
		}
		if workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
			state.clearWorkspaceBroadcast(workspaceID)
		}
	}
	// The retry policy has run: the journal can now tell a transient close that
	// will be retried from a final one.
	state.journalConnectionOutcome(session, status)

	switch status.Phase {
	case sshconn.PhaseConnecting, sshconn.PhaseHostKeyPrompt:
		session.busy, session.tone = true, toneBusy
	case sshconn.PhaseAuthenticating, sshconn.PhaseKeyPassphrasePrompt, sshconn.PhasePasswordPrompt:
		session.busy, session.tone = true, toneBusy
	case sshconn.PhaseConnected:
		session.tone = toneOK
		session.filledSecret = ""
		session.inheritedPasswordName, session.inheritedPassword = "", ""
		if session.typedPendingValue != "" {
			session.typedPasswordName, session.typedPassword = session.typedPendingName, session.typedPendingValue
			session.typedPendingName, session.typedPendingValue = "", ""
		}
		if previousPhase != sshconn.PhaseConnected {
			state.tell(session, toldBanner, status)
			state.sayStreamOpened(session)
			state.startPendingForwards(session)
			state.joinLocalProxy(session)
			if session.host.AutoRecord {
				state.startAutoRecording(session)
			}
		}
		state.status = state.messages.StatusConnectedFmt + session.Title
		if weak := status.Negotiated.Weak(); len(weak) > 0 && previousPhase != sshconn.PhaseConnected {
			// Allowed on purpose for this host, but not something to leave unsaid.
			state.status = fmt.Sprintf(state.messages.Tools.AlgoWeakFmt, strings.Join(weak, ", "))
		}
		// After the connected line: a saved or failed save is what the user needs to read.
		session.passwordSaveChoice = passwordSaveChoice{}
		state.rememberSecret(session)
		state.ensureSessionContextSFTP(session)
		if previousPhase != sshconn.PhaseConnected {
			state.autoOpenMonitor(session)
		}
		hasSSH := session.hasServer()
		reconnectedSSH := hasSSH && session.hasConnectedSSH && previousPhase != sshconn.PhaseConnected
		session.hasConnectedSSH = hasSSH
		if w := state.sftpWorkspace; w != nil && !w.closed {
			for _, tab := range w.allTabs() {
				if !tab.isLocal() && !tab.ownsConnection && tab.sourceSessionID == session.ID {
					tab.syncBorrowedConnection()
				} else if reconnectedSSH {
					tab.recoverOwnedFrom(session)
				}
			}
		}
		if previousPhase != sshconn.PhaseConnected && session.host.Protocol == protocolADB &&
			session.host.AutoMirror && !session.mirrorOpened {
			session.mirrorOpened = true
			state.launchADBMirror(session.host)
		}
	case sshconn.PhaseClosed:
		session.closeSSHBrowser()
		session.stopRemoteLogs()
		session.sudoCommands, session.sudoPassword = false, ""
		session.autoFullscreen = false
		state.endDesktop(session)
		session.pendingSecretName, session.pendingSecretValue = "", ""
		session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
		session.passwordSaveChoice = passwordSaveChoice{}
		session.forgetTypedPassword()
		state.stopBitwardenLookup(session.ID)
		if state.bitwarden.unlockSession == session.ID {
			state.stopBitwardenUnlock()
		}
		state.stopSessionForwards(session.ID, true)
		state.closeCompletionPath(session)
		state.closeSFTP(session)
		state.closeDisconnectedShell(session)
		if status.Err != nil && !session.disconnected {
			session.tone = toneFail
			state.status = state.messages.StatusConnectFailed + session.Title
		} else {
			session.tone = toneBusy
		}
		state.tell(session, toldEnded, status)
	case sshconn.PhaseFailed:
		session.closeSSHBrowser()
		session.stopRemoteLogs()
		session.sudoCommands, session.sudoPassword = false, ""
		state.endDesktop(session)
		session.pendingSecretName, session.pendingSecretValue = "", ""
		session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
		session.passwordSaveChoice = passwordSaveChoice{}
		session.forgetTypedPassword()
		state.stopBitwardenLookup(session.ID)
		if state.bitwarden.unlockSession == session.ID {
			state.stopBitwardenUnlock()
		}
		state.stopSessionForwards(session.ID, true)
		state.closeCompletionPath(session)
		state.closeSFTP(session)
		session.tone = toneFail
		state.tell(session, toldEnded, status)
		state.status = state.messages.StatusConnectFailed + session.Title
	}
	if session.term.skippedEndpoint != status.Endpoint || session.term.skippedRole != status.EndpointRole {
		session.term.skippedEndpoint = status.Endpoint
		session.term.skippedRole = status.EndpointRole
		session.term.skipsTold = 0
	}
	if session.term.skipsTold > len(status.Skipped) {
		session.term.skipsTold = 0
	}
	if session.term.skipsTold < len(status.Skipped) {
		for _, skipped := range status.Skipped[session.term.skipsTold:] {
			session.term.say(sgrWarn, fmt.Sprintf(state.messages.ConnSkippedKeyFmt, skipped))
		}
		session.term.skipsTold = len(status.Skipped)
	}
	if status.Phase == sshconn.PhaseConnected {
		if session.host.isDesktop() {
			state.openDesktop(session)
		} else {
			state.openShell(session)
		}
		if previousPhase != sshconn.PhaseConnected {
			state.muxConnected(session)
		}
	}
	state.describe(session)

	// A prompt that can no longer be answered must not stay on screen.
	if state.modalSession == session.ID &&
		(state.modal == modalHostKey || state.modal == modalKeyPassphrase || state.modal == modalPassword ||
			(state.modal == modalForm && state.bitwarden.unlockFormOpen)) &&
		status.Phase != sshconn.PhaseHostKeyPrompt && status.Phase != sshconn.PhaseKeyPassphrasePrompt && status.Phase != sshconn.PhasePasswordPrompt {
		state.closeModal()
	}
}

func (state *State) closeDisconnectedShell(session *Session) {
	terminal := session.term
	if terminal == nil || terminal.shell == nil {
		return
	}
	// The transfer goroutine owns these bytes until it stops. Waiting here keeps
	// a binary file off the screen; drawing it would ring the bell for every 0x07.
	if session.transfer.loop != nil {
		session.transfer.loop.stop()
		session.transfer.ownsRead = false
	}
	pending := terminal.shell.Drain(terminal.rx[:0])
	terminal.rx = terminal.rx[:0]
	// These bytes belong to the transfer. Drawing them rings the bell for every
	// 0x07 in a binary file, and that sound runs where the window cannot paint
	// or read the other sessions.
	if session.transfer.phase != transferNone && len(pending) > 0 {
		pending = state.feedTransfer(session, pending)
	}
	if len(pending) > 0 || terminal.decoder != nil {
		// The last read may end mid-character; decode and flush it before the
		// shell goes away, so a trailing GB18030 character is not lost.
		output := terminal.decodeRemote(pending)
		output = append(output, terminal.flushRemoteDecoder()...)
		// What a shell says while its integration is hidden is not meant for
		// the user: the activation line's echo is among that output, and no
		// ready marker can end the window now. What is still hidden is dropped,
		// and only what follows a marker that did arrive is kept.
		if terminal.injection.phase == injectionSuppressing {
			rest, applied := state.applyInjection(session, output)
			if !applied {
				output = nil
			} else {
				output = rest
			}
		}
		if len(output) > 0 {
			state.recordShellOutput(session, output)
			state.appendTerminalOutputLog(terminal, output)
			terminal.write(output)
			state.goLive(session)
		}
	}
	// The shell is gone: an injection can never finish, and a command the
	// assistant started can never report.
	terminal.injection.abandonUpload()
	terminal.injection = terminalInjection{}
	terminal.finishExec(endShell)
	releaseShell(terminal.shell)
	terminal.shell = nil
	// As in shellEnded: the program that asked for mouse reports is gone.
	terminal.screen.StopMouseReports()
	terminal.stopIdleKeepAlive()
	terminal.stopExpect()
	terminal.cancelTOTPWait()
	terminal.cancelTelnetLogin()
	terminal.telnetLoginHandled = false
	state.abortLoginOnDisconnect(session)
	terminal.login = loginCommand{}
	terminal.recording.stop()
	state.stopTerminalOutputLog(terminal)
	terminal.ended = true
	terminal.pasteQueue = terminalPasteQueue{}
	terminal.preedit = app.TextState{}
	if state.modal == modalPasteReview && state.modalSession == session.ID {
		state.closeModal()
	}
}

// adoptSystem records the system a connection reported, for this tab, the saved
// host and every other tab open on it.
func (state *State) adoptSystem(session *Session, status sshconn.Status) {
	if !shouldAdoptSystem(session.host.System, status.System, status.SystemProvisional) {
		return
	}
	state.setSessionSystem(session, status.System)
}

// shouldAdoptSystem reports whether what a connection reported replaces what the
// session already knew. A provisional report is the SSH banner's guess: it names
// the distribution whose OpenSSH the host carries, so a derivative arrives as
// its parent. Such a guess fills a blank and never replaces a system the host
// has named itself, or a derivative would badge as its parent until the probe
// answers and then flip back.
func shouldAdoptSystem(known, reported sshconn.RemoteSystem, provisional bool) bool {
	if reported == sshconn.SystemUnknown || reported == known {
		return false
	}
	return !provisional || known == sshconn.SystemUnknown
}

// adoptProbeRefusal records what a refused command probe proves about the
// host. A server that ended the connection around the probe permits only the
// interactive session, so the host is confined to it and the retry opens a
// shell without asking again. A server that refused exec on a live connection
// only proved that command sessions are unavailable: it accepted the session
// channel, so a file transport such as SFTP may still work. Such a host stops
// background commands (ProbesRefused) and keeps file transfers.
//
// A server that has run one of the client's probes permits them, so a close
// that follows a failed probe is the link's, not the server's: a poor network
// ends connections in the middle of a probe just as a gateway does. Such a host
// is never confined for it.
func (state *State) adoptProbeRefusal(session *Session, status sshconn.Status) {
	if !status.ProbeRefused || session.host.ProbesAnswered || !session.host.isSSH() || session.host.interactiveOnly() {
		return
	}
	if status.ProbeRefusalEndedConnection {
		state.setHostInteractiveOnly(session)
		return
	}
	if session.host.ProbesRefused {
		return
	}
	state.setHostProbesRefused(session)
	if t := session.term; t != nil && !t.probeRefusalTold {
		t.sayAbovePrompt(sgrWarn, state.messages.ConnProbesRefused)
		t.probeRefusalTold = true
	}
}

// setHostProbesRefused records on this tab, the saved host and every other tab
// open on it that the server refused command probes without closing.
func (state *State) setHostProbesRefused(session *Session) {
	session.host.ProbesRefused = true
	if session.HostID != 0 {
		for index := range state.hosts {
			if state.hosts[index].ID == session.HostID {
				state.hosts[index].ProbesRefused = true
				break
			}
		}
		for index := range state.sessions {
			if state.sessions[index].HostID == session.HostID {
				state.sessions[index].host.ProbesRefused = true
			}
		}
	}
	state.save()
}

// adoptProbesAnswered records on the host that its server ran a command probe,
// for this tab, the saved host and every other tab open on it.
func (state *State) adoptProbesAnswered(session *Session, status sshconn.Status) {
	if !status.ProbesAnswered || session.host.ProbesAnswered {
		return
	}
	session.host.ProbesAnswered = true
	if session.HostID != 0 {
		for index := range state.hosts {
			if state.hosts[index].ID == session.HostID {
				state.hosts[index].ProbesAnswered = true
				break
			}
		}
		for index := range state.sessions {
			if state.sessions[index].HostID == session.HostID {
				state.sessions[index].host.ProbesAnswered = true
			}
		}
	}
	state.save()
}

func (state *State) setHostInteractiveOnly(session *Session) {
	session.host.InteractiveOnly = true
	if session.HostID != 0 {
		for index := range state.hosts {
			if state.hosts[index].ID == session.HostID {
				state.hosts[index].InteractiveOnly = true
				break
			}
		}
		for index := range state.sessions {
			if state.sessions[index].HostID == session.HostID {
				state.sessions[index].host.InteractiveOnly = true
			}
		}
	}
	state.save()
}

func (state *State) setSessionSystem(session *Session, system sshconn.RemoteSystem) {
	session.host.System = system
	if session.HostID != 0 {
		for index := range state.hosts {
			if state.hosts[index].ID == session.HostID {
				state.hosts[index].System = system
				break
			}
		}
		for index := range state.sessions {
			if state.sessions[index].HostID == session.HostID {
				state.sessions[index].host.System = system
			}
		}
	}
	// Identification may arrive after the shell opens, including for other
	// tabs already connected to the same saved host.
	if state.terminalBottomRows > 0 {
		state.fitTerminals()
	}
	state.save()
}

// tell writes local terminal output that belongs beside remote output, unless
// the screen has already shown it. Connection progress stays on its page.
func (state *State) tell(session *Session, stage announcement, status sshconn.Status) {
	t := session.term
	if t.told >= stage {
		return
	}
	t.told = stage
	m := state.messages
	switch stage {
	case toldBanner:
		lines := bannerLines(status.Banner)
		for _, line := range lines {
			t.say("", line)
		}
		if len(lines) > 0 {
			t.write([]byte("\r\n"))
		}
	case toldEnded:
		if status.Phase == sshconn.PhaseClosed && status.Err == nil {
			state.sayEndSummary(session, sgrMuted, m.ConnClosed)
			return
		}
		state.tellFailure(session, status)
	}
}

// markEnded records the wall-clock moment this attempt ended. The first ending
// wins so the shell and connection notices racing for the summary share it.
func (state *State) markEnded(session *Session) time.Time {
	if session.endedAt.IsZero() {
		session.endedAt = state.wallNow()
	}
	return session.endedAt
}

func formatEndpoint(endpoint sshconn.Endpoint) string {
	return fmt.Sprintf("%s@%s:%d", endpoint.User, endpoint.Host, endpoint.Port)
}

// tellFailure writes why a connection failed, in red for the headline.
func (state *State) tellFailure(session *Session, status sshconn.Status) {
	t, m := session.term, state.messages
	switch {
	case errors.Is(status.Err, sshconn.ErrHostKeyChanged) || errors.Is(status.Err, sshconn.ErrHostKeyRejected) && (status.HostKey.Type == rdpCertificateType || status.HostKey.Type == spiceCertificateType) && len(status.HostKey.Known) > 0:
		state.sayEndSummary(session, sgrFail, m.ConnChangedTitle)
		t.say("", "")
		if status.HostKey.Type == vncServerKeyType {
			t.say("", state.vncKeyDescription(status.HostKey))
		} else if status.HostKey.Type == spiceCertificateType {
			t.say("", state.spiceCertificateDescription(status.HostKey))
		} else if status.HostKey.Type == vncCertificateType {
			t.say("", state.vncCertificateDescription(status.HostKey))
		} else {
			t.say("", fmt.Sprintf(m.ConnChangedBodyFmt, status.HostKey.Address))
		}
		t.say("", "")
		for _, known := range status.HostKey.Known {
			t.say("", fmt.Sprintf(m.ConnChangedTrustedFmt, known))
		}
		t.say("", fmt.Sprintf(m.ConnChangedPresented, status.HostKey.Fingerprint))
		t.say("", "")
		if vncIdentityKind(status.HostKey.Type) || status.HostKey.Type == rdpCertificateType || status.HostKey.Type == spiceCertificateType {
			t.say(sgrMuted, m.HostKeyForgetHint)
		} else {
			t.say(sgrMuted, fmt.Sprintf(m.ConnChangedHintFmt, status.HostKey.File))
		}
	case errors.Is(status.Err, sshconn.ErrHostKeyRejected):
		state.sayEndSummary(session, sgrFail, m.ConnRejected)
	case errors.Is(status.Err, sshconn.ErrCanceled):
		state.sayEndSummary(session, sgrFail, m.ConnCanceled)
	case errors.Is(status.Err, sshconn.ErrTooManyAuthAttempts):
		state.sayEndSummary(session, sgrFail, m.ConnTooManyAuthAttempts)
	case errors.Is(status.Err, sshconn.ErrAuthFailed):
		if status.AgentErr != nil {
			// The login offered the server nothing it could accept because
			// the agent never supplied a key: saying the server refused the
			// credentials would blame it for a key it never saw.
			state.sayEndSummary(session, sgrFail, m.ConnAgentNoKey)
			break
		}
		state.sayEndSummary(session, sgrFail, m.ConnAuthFailed)
	default:
		if summary, hint := state.algorithmFailure(status.Err, status.EndpointRole, status.Endpoint); summary != "" {
			state.sayEndSummary(session, sgrFail, summary)
			t.say("", status.Err.Error())
			if hint != "" {
				t.say(sgrMuted, hint)
			}
		} else if description := state.vncFailureDescription(status.Err); description != "" {
			state.sayEndSummary(session, sgrFail, fmt.Sprintf(m.ConnFailedFmt, description))
		} else {
			state.sayEndSummary(session, sgrFail, fmt.Sprintf(m.ConnFailedFmt, status.Err))
		}
	}
	if status.ProbeRefused && session.host.interactiveOnly() && !t.probeRefusalTold {
		t.say(sgrWarn, m.ConnProbeRefused)
		t.probeRefusalTold = true
	}
	if session.reconnectPending {
		t.say(sgrMuted, fmt.Sprintf(m.ConnReconnectWaitingFmt, session.reconnectAttempt, clockText(int64(reconnectDelay(session.reconnectAttempt)/time.Second))))
	} else {
		t.say(sgrMuted, state.endedHint(session))
	}
}

// bannerLines is the server's banner, trimmed and bounded.
func bannerLines(banner string) []string {
	banner = strings.TrimSpace(banner)
	if banner == "" {
		return nil
	}
	lines := []string{""}
	for count, line := range strings.Split(banner, "\n") {
		if count == maxBannerLines {
			break
		}
		lines = append(lines, strings.TrimRight(line, "\r\t "))
	}
	return lines
}

// adoptAuthPrompt copies the authentication prompt identity. A new endpoint
// starts that tracking over, so a jump host's accepted password is not treated
// as the target's. Prompt is the published question; exchange is the
// authentication exchange that question belongs to.
func (state *State) adoptAuthPrompt(session *Session, status sshconn.Status) {
	switch status.Phase {
	case sshconn.PhaseConnected, sshconn.PhaseClosed, sshconn.PhaseFailed:
		session.redialPassword = sshRedialPassword{}
	}
	if status.Endpoint.Host != "" && (status.Endpoint != session.endpoint || status.EndpointRole != session.role) {
		session.factorAccepted = false
		session.seenExchange = 0
		session.passwordSaveChoice = passwordSaveChoice{}
	}
	session.attempt = status.Attempt
	session.round = status.Round
	session.exchange = status.Exchange
	session.prompt = status.Prompt
}

// promptKey identifies the question a session is waiting on, so an answered one
// is not shown again and the next one is. The connection numbers its prompts:
// their contents are not enough to tell them apart, because a server may accept
// one method as a partial success and ask its second factor through another,
// whose attempt and round both start again at 1.
func promptKey(phase sshconn.Phase, prompt uint64) uint64 {
	if prompt == 0 || !isPromptPhase(phase) {
		return 0
	}
	return prompt
}

// showNextPrompt opens the dialog for the first unanswered question, unless
// another dialog is already up.
func (state *State) showNextPrompt() {
	if state.modal != modalNone {
		return
	}
	// A vault still kept by the master password of an earlier version cannot
	// answer anything until that password has been typed once.
	if vaultFile := state.secrets.vault; vaultFile != nil && vaultFile.NeedsConversion() && !state.secrets.declined {
		state.openVaultUnlock(nil, nil)
		return
	}
	// Keep authentication prompts ahead of queued logins. Dashboard
	// sources are unordered, so serve waiting logins in creation order.
	var login *Session
	for session := range state.connectionSessions() {
		if session.usernameQueued {
			if login == nil || session.ID < login.ID {
				login = session
			}
			continue
		}
		key := promptKey(session.phase, session.prompt)
		if session.conn == nil || key == 0 || key == session.answered {
			continue
		}
		if session.phase == sshconn.PhasePasswordPrompt {
			// The questions are part of the prompt, not of its key: lay out a
			// field per question before autofill can answer a single one.
			state.preparePassword(session)
		}
		switch state.autofill(session) {
		case autofillSent:
			continue
		case autofillUnlockPrompt:
			// The Bitwarden unlock form is open; the prompt waits for it.
			state.modalSession = session.ID
			return
		case autofillPending:
			// A background Bitwarden lookup is running; the prompt waits for it.
			state.modalSession = session.ID
			return
		}
		state.modalSession = session.ID
		switch session.phase {
		case sshconn.PhaseHostKeyPrompt:
			state.modal = modalHostKey
			state.hostKeyDescription = fmt.Sprintf(state.messages.HostKeyDescriptionFmt, session.hostKey.Address)
			if session.hostKey.Type == rdpCertificateType {
				state.hostKeyDescription = state.rdpCertificateDescription(session.hostKey)
			} else if session.hostKey.Type == spiceCertificateType {
				state.hostKeyDescription = state.spiceCertificateDescription(session.hostKey)
			} else if session.hostKey.Type == vncServerKeyType {
				state.hostKeyDescription = state.vncKeyDescription(session.hostKey)
			} else if session.hostKey.Type == vncCertificateType {
				state.hostKeyDescription = state.vncCertificateDescription(session.hostKey)
			} else if session.hostKey.Changed {
				state.hostKeyDescription = fmt.Sprintf(state.messages.HostKeyChangedDescriptionFmt, session.hostKey.Address)
			}
		case sshconn.PhasePasswordPrompt:
			state.modal = modalPassword
		case sshconn.PhaseKeyPassphrasePrompt:
			state.modal = modalKeyPassphrase
			state.keyPassphrase = text.Editor{}
			state.keyPassphraseError = ""
			state.offerToSave()
			if session.attempt > 1 {
				state.keyPassphraseError = state.messages.KeyPassphraseRetry
				name := passphraseSecretName(session.identity)
				if state.secrets.vault != nil && session.takeFilledSecret(name) {
					_ = state.secrets.vault.Delete(name)
					state.keyPassphraseError = state.messages.PasswordSavedRefused
				}
			}
			state.keyPassphraseDescription = fmt.Sprintf(state.messages.KeyPassphraseDescriptionFmt, state.identityLabel(session.identity))
		}
		state.raiseSFTPAuthentication(session)
		return
	}
	if login != nil {
		state.openSSHUsernamePrompt(login)
		state.raiseSFTPAuthentication(login)
		return
	}
	if state.clipboardRequest.pending {
		state.modal = modalRemoteClipboard
		state.modalSession = state.clipboardRequest.sessionID
		return
	}
	for index := range state.sessions {
		if state.sessions[index].transfer.phase != transferOffered || state.sessions[index].transfer.choosesDirectly() {
			continue
		}
		state.modal = modalFileTransfer
		state.modalSession = state.sessions[index].ID
		return
	}
	if state.update.failureOffer {
		state.update.failureOffer = false
		state.modal = modalUpdateProgress
	} else if state.update.offer {
		state.update.offer = false
		state.update.notes.scroll = 0
		state.update.notes.dragging = false
		state.modal = modalUpdate
	}
	if state.modal == modalNone && state.x11Access.current == nil {
		if ask := state.nextX11AccessAsk(); ask != nil {
			state.x11Access.current = ask
			state.x11Access.remember = true
			state.modal = modalX11Access
		}
	}
}

func (state *State) closeModal() {
	if state.modal == modalStateNotice {
		state.abandonProfileRetry()
	}
	if state.modal == modalThemeEditor {
		state.themeEditor = themeEditorState{}
	}
	if state.modal == modalAppLock {
		state.lockUI.formFields = [3]appLockFormField{}
		state.lockUI.formCount = 0
		state.lockUI.error = ""
	}
	returnToPicker := state.modal == modalSnippetVariables && state.snippetPrompt.fillSend ||
		state.commandPalette.returnToPicker &&
			(state.modal == modalSnippetDelete || state.modal == modalSnippetMoveGroup || state.modal == modalSnippetGroupRename || state.modal == modalSnippetGroupDelete)
	returnToRules := state.ruleManager.returning && (state.modal == modalHighlightRule || state.modal == modalAutofillRule || state.modal == modalTriggerRule || state.modal == modalDeleteRule)
	returnToSnippetGroups := state.snippetGroups.returning && (state.modal == modalSnippetGroupRename || state.modal == modalSnippetGroupDelete)
	// A dialog the manage list opened (a profile's, a tag's form or delete)
	// shows the list again; the list itself closing does not.
	returnToManage := state.settingsManage.returning && state.modal != modalSettingsManage &&
		(state.modal == modalProxyProfile || state.modal == modalForm || state.modal == modalDeleteRule)
	returnToHost := state.modal == modalCredential && state.credentialReturn != modalNone
	returnToHostFromVault := state.modal == modalVaultForget && state.secrets.forgetReturn != modalNone
	returnToHostFromTailscale := state.modal == modalTailscale && state.tailscale.forHost
	if state.modal == modalTailscale {
		state.cancelTailscaleScan()
	}
	if state.modal == modalRuleManager {
		state.ruleManager = ruleManagerUI{}
	}
	if state.modal == modalSnippetGroups {
		state.snippetGroups = snippetGroupsUI{}
	}
	if state.modal == modalQuickSave {
		if state.snippets.quickSaveDialog.fromDraft && state.activeSessionID == state.modalSession && state.commands.composer.open {
			state.pendingFocus = hitComposeInput.At(int(state.modalSession))
		} else {
			state.returnKeyboardToTerminal()
		}
		state.snippets.quickSaveDialog = quickSaveDialog{}
	}
	if state.modal == modalSnippetMoveGroup {
		state.snippets.moveModal = snippetMoveGroupModal{}
	}
	if state.modal == modalSnippetVariables {
		state.snippetPrompt = snippetPromptState{}
	}
	if state.modal == modalTerminalInput {
		state.inputConfirmation = terminalInputConfirmation{}
	}
	if state.modal == modalPasteReview {
		state.pasteReview = pasteReviewUI{}
	}
	if state.modal == modalAgentHosts {
		state.ai.cfg.agentHostsView = agentHostsViewUI{}
	}
	if state.modal == modalDashboardAdd {
		state.dashboard.addHosts = nil
	}
	if state.modal == modalModuleWindows {
		state.closeModuleWindowsDialog()
	}
	if state.modal == modalSFTPColumns {
		state.sftpColumnEditor = sftpColumnSettingsUI{}
	}
	if state.modal == modalSudoSFTP {
		state.sudoSFTP = sudoSFTPDialog{}
	}
	if state.modal == modalRemoteClipboard {
		state.clipboardRequest = remoteClipboardRequest{}
	}
	if state.modal == modalAutofillConfirm {
		state.autofillRules.ask = autofillAsk{}
	}
	if state.modal == modalFontPicker {
		state.closeFontPickerPage()
	}
	if state.modal == modalDeleteRule {
		state.ruleDelete = ruleDelete{}
	}
	if state.modal == modalCredential {
		state.credentialForm = credentialUI{} // the password does not stay in the form
	}
	if state.modal == modalProxyProfile {
		// The password does not stay in the form; the test generation does, so a
		// late result cannot land in the next dialog.
		state.proxyProfileForm = proxyProfileUI{testRun: state.proxyProfileForm.testRun}
	}
	if state.modal == modalWorkspaceDraft {
		state.workspaceDraft.reset()
	}
	if state.modal == modalWorkspaceSave {
		state.workspaceSave = workspaceSave{}
	}
	if state.modal == modalWorkspaceTemplateDelete {
		state.workspaceTemplateDelete = workspaceTemplateDelete{}
	}
	if state.modal == modalLocalProxy {
		state.localProxyUI = localProxyUI{}
	}
	if state.modal == modalRecordingPlayback {
		state.playback = nil
	}
	if state.modal == modalX11Access {
		state.settleX11Access(false)
	}
	if state.modal == modalUpdate {
		if state.update.checking {
			state.update.checkSerial++
			state.update.checking = false
		}
	}
	state.modal = modalNone
	if returnToPicker {
		state.commandPalette.returnToPicker = false
		state.modal = modalCommandPalette
		state.rebuildCommandPalette()
	}
	if returnToRules {
		state.modal = modalRuleManager
		state.ruleManager.returning = false
		state.ruleManager.list = nil
	}
	if returnToSnippetGroups {
		state.modal = modalSnippetGroups
		state.snippetGroups.returning = false
	}
	if returnToManage {
		state.settingsManageReturn()
	}
	if returnToHost {
		state.modal = state.credentialReturn
		state.credentialReturn = modalNone
	}
	if returnToHostFromVault {
		state.modal = state.secrets.forgetReturn
		state.secrets.forgetReturn = modalNone
	}
	if returnToHostFromTailscale {
		state.modal = modalNewHost
	}
	state.modalSession = 0
	state.reveal.reset()
	state.passwordFields = nil
	state.passwordInputs = nil
	state.passwordQuestions = nil
	state.passwordError = ""
	state.passwordCredential = ""
	state.passwordCredentialOpen = false
	state.passwordCredentialAnchor = gfx.Rect{}
	state.keyPassphrase = text.Editor{}
	state.keyPassphraseError = ""
	state.secrets.unlock = text.Editor{}
	state.secrets.dialogError = ""
	state.form = formDialog{}
	if state.bitwarden.unlockFormOpen {
		state.bitwarden.unlockFormOpen = false
		state.bitwarden.unlockError = ""
	}
	state.closeAsked = false
	state.showNextTriggerAlert()
}

// promptSession returns the session the open prompt belongs to.
func (state *State) promptSession() *Session {
	for _, source := range state.dashboard.sources {
		if source.session.ID == state.modalSession {
			return &source.session
		}
	}
	for index := range state.sessions {
		if state.sessions[index].ID == state.modalSession {
			return &state.sessions[index]
		}
	}
	if tunnel := state.forwardTunnelByID(state.modalSession); tunnel != nil && !tunnel.closed {
		return &tunnel.session
	}
	if web := state.webRouteBrowserBySession(state.modalSession); web != nil {
		return &web.session
	}
	if tab := state.ownedSFTPTab(state.modalSession); tab != nil {
		return &tab.session
	}
	if session := state.dedicatedFileSession(state.modalSession); session != nil {
		return session
	}
	return nil
}

// answered records that the open prompt was handled and moves on.
func (state *State) answered(session *Session) {
	session.answered = promptKey(session.phase, session.prompt)
	state.closeModal()
	state.showNextPrompt()
}

// clickHostKey handles the host-key dialog. Dismissing it rejects the key:
// silence must never mean trust.
func (state *State) clickHostKey(id gfx.ID) {
	session := state.promptSession()
	if session == nil || session.conn == nil {
		state.closeModal()
		return
	}
	switch id {
	case hitHostKeyTrust:
		session.conn.TrustHostKey(true)
	case hitHostKeyForget:
		if !state.forgetServerIdentity(session) {
			return
		}
		session.conn.RejectHostKey()
	case hitHostKeyOnce:
		session.conn.TrustHostKey(false)
	case hitHostKeyReject, hitHostKeyClose, hitHostKeyDismiss:
		session.conn.RejectHostKey()
	default:
		return
	}
	state.answered(session)
}

// clickPassword handles the password dialog. Cancel and the close button
// cancel the connection.
func (state *State) clickPassword(id gfx.ID) {
	if state.clickPasswordCredential(id) {
		return
	}
	switch id {
	case hitPasswordSave:
		state.secrets.save = !state.secrets.save
	case hitPasswordSubmit:
		state.submitPassword()
	case hitPasswordCancel, hitPasswordClose:
		session := state.promptSession()
		if session != nil && session.conn != nil {
			session.conn.Cancel()
			state.answered(session)
		} else {
			state.closeModal()
		}
	}
}

func (state *State) clickKeyPassphrase(id gfx.ID) {
	switch id {
	case hitKeyPassphraseSave:
		state.secrets.save = !state.secrets.save
	case hitKeyPassphraseSubmit:
		state.submitKeyPassphrase()
	case hitKeyPassphraseDismiss:
		// A click beside the dialog or Escape must not drop the key: the login
		// then fails with nothing to show for it. Skip and the close button do.
	case hitKeyPassphraseSkip, hitKeyPassphraseClose:
		session := state.promptSession()
		if session != nil && session.conn != nil {
			session.conn.SkipIdentity()
			state.answered(session)
		} else {
			state.closeModal()
		}
	}
}

func (state *State) submitKeyPassphrase() {
	session := state.promptSession()
	if session == nil || session.conn == nil {
		state.closeModal()
		return
	}
	passphrase := state.keyPassphrase.String()
	session.conn.SubmitKeyPassphrase(passphrase)
	state.stageSecret(session, passphraseSecretName(session.identity), passphrase)
	state.answered(session)
}
