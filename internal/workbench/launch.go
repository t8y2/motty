package workbench

import (
	"context"
	"errors"
	"fmt"
	"motty/internal/ftpclient"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/netclient"
	"motty/internal/update"
)

// What the system and the command line can ask of a running window: connect
// somewhere. A target written on the command line is what the user typed, so it
// connects at once; a link (ssh://host) comes from another program, a web page
// perhaps, so the window asks before connecting.

// launchHits is the place of the controls this file paints.
var launchHits = tree.Feature("launch")

var (
	hitLaunchDismiss = tree.ID(launchHits, "launch-dismiss")
	hitLaunchClose   = tree.ID(launchHits, "launch-close")
	hitLaunchCancel  = tree.ID(launchHits, "launch-cancel")
	hitLaunchConnect = tree.ID(launchHits, "launch-connect")

	hitUpdateDismiss  = tree.ID(launchHits, "update-dismiss")
	hitUpdateClose    = tree.ID(launchHits, "update-close")
	hitUpdateSkip     = tree.ID(launchHits, "update-skip")
	hitUpdateLater    = tree.ID(launchHits, "update-later")
	hitUpdateDownload = tree.ID(launchHits, "update-download")
)

var (
	hitSettingsLoginToggle              = tree.ID(launchHits, "settings-login")
	hitSettingsTrayIconToggle           = tree.ID(launchHits, "settings-tray-icon")
	hitSettingsUpdateCheck              = tree.ID(launchHits, "settings-update-check")
	hitSettingsUpdateDirectRetry        = tree.ID(launchHits, "settings-update-direct-retry")
	hitSettingsUpdateDownload           = tree.ID(launchHits, "settings-update-download")
	hitUpdateNoticeAction               = tree.ID(launchHits, "update-notice-action")
	hitUpdateReadyAction                = tree.ID(launchHits, "update-ready-action")
	hitUpdateSavedAction                = tree.ID(launchHits, "update-saved-action")
	hitUpdateToolbar                    = tree.ID(launchHits, "update-toolbar")
	hitSettingsUpdateStartToggle        = tree.ID(launchHits, "settings-update-start")
	hitSettingsUpdateAutoDownloadToggle = tree.ID(launchHits, "settings-update-auto-download")
	hitSettingsDiagnostics              = tree.ID(launchHits, "settings-diagnostics")

	hitChangelogRows         = tree.Sub(launchHits, tree.Name("changelog-rows"))
	hitSettingsChangelogMore = tree.ID(launchHits, "settings-changelog-more")
	hitSettingsChangelogSite = tree.ID(launchHits, "settings-changelog-site")
)

// LoginStart reads and changes whether the program starts when the user signs in.
type LoginStart struct {
	Enabled func() (bool, error)
	Set     func(bool) error
}

// launchOptions are per-session settings a launch asks for on the connection
// itself. They are never saved with a host.
type launchOptions struct {
	interactiveOnly bool
	interactiveSFTP bool
	idleKeepAlive   time.Duration
}

// errLaunchIdleKeepAlive reports a --idle-keepalive value outside the interval
// the idle probe accepts.
var errLaunchIdleKeepAlive = errors.New("workbench: --idle-keepalive needs an interval between 1 second and 24 hours")

// takeLaunchOption consumes one launch-only option at args[index]. next is the
// last word the option used, so a separate value is not read as the target.
func takeLaunchOption(args []string, index int, options *launchOptions) (next int, handled bool, err error) {
	next = index
	arg := args[index]
	switch {
	case arg == "--interactive-only", arg == "--interactive-only=sftp":
		// A bastion's launcher asks for a session that stays on its
		// interactive shell, with no background probes to close it.
		// If two wrappers disagree, retain the stricter one-channel policy.
		options.interactiveSFTP = arg == "--interactive-only=sftp" && (!options.interactiveOnly || options.interactiveSFTP)
		options.interactiveOnly = true
		return index, true, nil
	case arg == "--idle-keepalive", strings.HasPrefix(arg, "--idle-keepalive="):
		if options.idleKeepAlive > 0 {
			return index, true, errLaunchIdleKeepAlive
		}
		value := strings.TrimPrefix(arg, "--idle-keepalive=")
		if arg == "--idle-keepalive" {
			if index+1 >= len(args) {
				return index, true, errLaunchIdleKeepAlive
			}
			index++
			next, value = index, args[index]
		}
		interval, parseErr := time.ParseDuration(value)
		if parseErr != nil || !validIdleKeepAliveInterval(interval) {
			return next, true, errLaunchIdleKeepAlive
		}
		options.idleKeepAlive = interval
		return next, true, nil
	}
	return index, false, nil
}

// launchText turns a command line into the text a connection is parsed from, the
// name a launcher asked the session to show, whether it is a link, and the
// per-session settings it asked for. It understands what ssh, PuTTY, Xshell and
// bastion launchers type:
//
//	user@host            ssh://user@host:2222/       telnet://host
//	ssh -p 2222 host     -ssh -P 2222 -l user host
//	xshell -url ssh://user:password@host:22 -newtab name
//	sftp://user@host:22
//	--interactive-only ssh://user:password@host:22
//	--interactive-only=sftp /SSH2 host /L user
//	--idle-keepalive 1m ssh://user:password@host:22
//
// and SecureCRT's slash-switch command line (see secureCRTWords), whose /N or
// /TITLEBAR names the session. --interactive-only and --idle-keepalive apply to
// a SecureCRT line too and to the one session this launch opens.
func launchText(args []string) (text, label string, link bool, options launchOptions, err error) {
	if words, name, crtOptions, ok, crtErr := secureCRTWords(args); ok || crtErr != nil {
		if crtErr != nil {
			return "", "", false, launchOptions{}, crtErr
		}
		return strings.Join(words, " "), name, false, crtOptions, nil
	}
	words := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		if next, handled, optErr := takeLaunchOption(args, index, &options); handled {
			if optErr != nil {
				return "", "", false, launchOptions{}, optErr
			}
			index = next
			continue
		}
		arg := args[index]
		switch arg {
		case "":
			continue
		case "-ssh":
			continue // PuTTY's protocol switch; ssh is the default
		case "-url":
			continue // Xshell's switch; a bastion's external-tool template uses it
		case "-newtab":
			// Xshell names the tab with the word after the switch. It is the
			// name of the session, not another destination.
			if index+1 < len(args) {
				index++
				label = args[index]
			}
			continue
		case "-P":
			arg = "-p"
		case "--background":
			continue // what the login entry adds; it is not a target
		}
		if strings.HasPrefix(arg, "-P") && len(arg) > 2 && arg[2] >= '0' && arg[2] <= '9' {
			arg = "-p" + arg[2:]
		}
		words = append(words, arg)
	}
	text = strings.Join(words, " ")
	lower := strings.ToLower(text)
	link = strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "telnet://") ||
		strings.HasPrefix(lower, "ftp://") || strings.HasPrefix(lower, "ftps://") || strings.HasPrefix(lower, "sftp://") || strings.HasPrefix(lower, "rdp://") ||
		strings.HasPrefix(lower, "vnc://") || strings.HasPrefix(lower, "rdp+ssh://") ||
		strings.HasPrefix(lower, "vnc+ssh://") || strings.HasPrefix(lower, "xshell://") ||
		strings.HasPrefix(lower, "xftp://") || strings.HasPrefix(lower, "jms://")
	return text, label, link, options, nil
}

// secureCRTWords recognizes a SecureCRT command line and rewrites it into the
// option words parseTarget reads. SecureCRT spells its switches with a slash,
// names the protocol and takes the host after /SSH2, and may put the account
// options before or after the host:
//
//	/TITLEBAR "10.0.0.9" /N 10.0.0.9 /T /SSH2 203.0.113.5 /P 2200 /L ops /PASSWORD secret
//
// A company gateway (a 4A bastion) launches the client this way, replacing
// SecureCRT's executable with this program's. The host after /SSH2 is the
// endpoint actually dialed (the gateway); /N names the tab and /TITLEBAR the
// window title, and the one the launcher fills in is the server the user meant,
// so it becomes the session's name.
//
// It returns ok=false for a line that is not a SecureCRT SSH launch, so the
// caller keeps reading the other forms. That includes a protocol Motty cannot
// open this way (/SSH1, /TELNET, ...) and any switch whose meaning this parser
// does not know: reading it as something else would connect somewhere the user
// did not ask for. The generic --interactive-only and --idle-keepalive launch
// options may travel with the line, since a wrapper around this executable adds
// its own switches without changing the SecureCRT line.
func secureCRTWords(args []string) (words []string, label string, options launchOptions, ok bool, err error) {
	secure := false
	for _, arg := range args {
		if strings.EqualFold(arg, "/SSH2") {
			secure = true
			break
		}
	}
	if !secure {
		return nil, "", launchOptions{}, false, nil
	}
	var ssh bool
	var host, port, login, pass, tab, title string
	for index := 0; index < len(args); index++ {
		if next, handled, optErr := takeLaunchOption(args, index, &options); handled {
			if optErr != nil {
				return nil, "", launchOptions{}, false, optErr
			}
			index = next
			continue
		}
		arg := args[index]
		value := func() (string, bool) {
			index++
			if index >= len(args) {
				return "", false
			}
			return args[index], true
		}
		switch {
		case strings.EqualFold(arg, "/SSH2"):
			ssh = true
		case strings.EqualFold(arg, "/SSH1"), strings.EqualFold(arg, "/TELNET"),
			strings.EqualFold(arg, "/RLOGIN"), strings.EqualFold(arg, "/SERIAL"),
			strings.EqualFold(arg, "/RAW"), strings.EqualFold(arg, "/LOCAL"):
			return nil, "", launchOptions{}, false, nil // a protocol Motty does not open this way
		case strings.EqualFold(arg, "/N"):
			v, has := value()
			if !has {
				return nil, "", launchOptions{}, false, nil
			}
			tab = strings.TrimSpace(v)
		case strings.EqualFold(arg, "/TITLEBAR"):
			v, has := value()
			if !has {
				return nil, "", launchOptions{}, false, nil
			}
			title = strings.TrimSpace(v)
		case strings.EqualFold(arg, "/T"):
			// Open the session in a new tab; every launch here opens one anyway.
		case strings.EqualFold(arg, "/L"):
			v, has := value()
			if !has {
				return nil, "", launchOptions{}, false, nil
			}
			login = v
		case strings.EqualFold(arg, "/P"):
			v, has := value()
			if !has {
				return nil, "", launchOptions{}, false, nil
			}
			port = v
		case strings.EqualFold(arg, "/PASSWORD"):
			v, has := value()
			if !has {
				return nil, "", launchOptions{}, false, nil
			}
			pass = v
		case strings.EqualFold(arg, "--background"):
			// What a login start adds; it is not a destination.
		case strings.HasPrefix(arg, "/"):
			// A switch this parser does not know; do not guess what it means.
			return nil, "", launchOptions{}, false, nil
		default:
			if host != "" {
				return nil, "", launchOptions{}, false, nil // more than one destination
			}
			host = arg
		}
	}
	if !ssh || host == "" {
		return nil, "", launchOptions{}, false, nil
	}
	words = append(words, "ssh")
	if port != "" {
		words = append(words, "-p", port)
	}
	if login != "" {
		words = append(words, "-l", login)
	}
	if pass != "" {
		words = append(words, "-pw", pass)
	}
	words = append(words, host)
	label = tab
	if label == "" {
		label = title
	}
	return words, label, options, true, nil
}

// Launch handles a request from outside to connect, with the arguments of a
// command line or one link. It is safe from any goroutine: the work happens on
// the window thread, which is woken for it.
func (state *State) Launch(args []string) {
	args = append([]string(nil), args...)
	state.aiPost(func(state *State) {
		state.launchBacklog = append(state.launchBacklog, args)
		if state.appAccessBlocked() && state.options.Raise != nil && !slices.Contains(args, "--background") {
			state.options.Raise()
		}
		state.runLaunches()
	})
}

// afterEvent starts requests that were waiting for a dialog the event closed. A
// closed dialog does not wake the window, so without this they would sit until
// something else did.
func (state *State) afterEvent(result *gfx.EventResult) {
	if state.runLaunches() {
		result.Repaint = true
	}
	state.syncShortcutCapture()
	state.syncDesktopFullscreen()
	state.syncWindowTitle()
}

// runLaunches starts the requests that came in, one at a time, while no dialog
// is in the way. It reports whether it started any.
func (state *State) runLaunches() bool {
	ran := false
	if request := state.options.InitialLocalTerminal; request != nil && !state.restorePending && state.launchReady() {
		state.options.InitialLocalTerminal = nil
		if !state.elevated {
			state.openInitialLocalTerminal(*request)
		}
		ran = true
	}
	for len(state.launchBacklog) > 0 && state.launchReady() {
		args := state.launchBacklog[0]
		state.launchBacklog = slices.Delete(state.launchBacklog, 0, 1)
		state.openLaunch(args)
		ran = true
	}
	return ran
}

func (state *State) launchReady() bool {
	return !state.appAccessBlocked() && state.modal == modalNone && state.knownHosts.action == knownHostsActionNone
}

func (state *State) openLaunch(args []string) {
	if reuseWindowOnly(args) {
		if !slices.Contains(args, "--background") && state.options.Raise != nil {
			state.options.Raise()
		}
		return
	}
	if request, ok := ParseLocalTerminalLaunch(args); ok {
		if state.elevated || state.options.NewLocalTerminalWindow == nil {
			return
		}
		if request.ReuseWindow {
			if state.options.Raise != nil {
				state.options.Raise()
			}
			state.openInitialLocalTerminal(request)
		} else if err := state.options.NewLocalTerminalWindow(request); err != nil {
			state.showActionFailure(state.messages.NewWindow, err, state.messages.ActionFeedback.NewWindowFailed)
		}
		return
	}
	if shell, ok := ParseElevatedTerminal(args); ok && state.elevated {
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.openElevatedShell(shell)
		return
	}
	if path, ok := xshellLaunchPath(args); ok {
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.openXshellFile(path)
		return
	}
	if paths, ok := markdownLaunchPaths(args); ok {
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.openMarkdownFiles(paths)
		return
	}
	if dirs, ok := directoryLaunchPaths(args); ok {
		if state.elevated {
			return
		}
		if !slices.Contains(args, "--background") && state.options.Raise != nil {
			state.options.Raise()
		}
		for _, dir := range dirs {
			state.openInitialLocalTerminal(LocalTerminalLaunch{
				Directory:   dir,
				ReuseWindow: true,
			})
		}
		return
	}
	text, label, link, options, err := launchText(args)
	if len(args) == 0 && state.relaunchAction == relaunchNewWindow && state.options.NewWindow != nil {
		state.openNewWindow()
		return
	}
	// A second start of the program brings the window forward even with nothing
	// to open; without it the user who double-clicks the icon of a program hidden
	// in the tray sees nothing happen. A start at login (--background) does not.
	raise := !slices.Contains(args, "--background") && state.options.Raise != nil
	if err != nil {
		if raise {
			state.options.Raise()
		}
		state.setActiveSection(sectionHosts)
		state.status = state.messages.Tools.ErrIdleKeepAliveInterval
		return
	}
	if text == "" {
		if raise {
			state.options.Raise()
		}
		return
	}
	parsed, err := parseConnection(text)
	if err != nil {
		if raise {
			state.options.Raise()
		}
		state.setActiveSection(sectionHosts)
		var jmsProtocol jmsProtocolError
		switch {
		case errors.As(err, &jmsProtocol):
			state.status = fmt.Sprintf(state.messages.Tools.LaunchJMSUnsupportedFmt, strings.ToUpper(jmsProtocol.protocol))
		default:
			state.status = fmt.Sprintf(state.messages.ErrBadTargetFmt, redactLaunchText(text))
		}
		return
	}
	if options.interactiveOnly {
		// A launch option must not relax a link protocol's own restriction.
		parsed.interactiveSFTP = options.interactiveSFTP && !parsed.interactiveOnly
		parsed.interactiveOnly = true
	}
	if options.idleKeepAlive > 0 {
		parsed.idleKeepAlive = options.idleKeepAlive
	}
	if label != "" {
		// A launcher named the session (SecureCRT's /N or /TITLEBAR): show that
		// name, which is the server the gateway leads to, not the gateway address
		// the connection dialed.
		parsed.label = label
	}
	if !link {
		if raise {
			state.options.Raise()
		}
		state.connectParsed(parsed)
		return
	}
	if state.sizedLinkWindow(&parsed, func(window *State, target connection) {
		window.launchTarget = target
		window.modal = modalOpenLink
	}) {
		return
	}
	if raise {
		state.options.Raise()
	}
	state.launchTarget = parsed
	state.modal = modalOpenLink
}

// sizedLinkWindow sends a link carrying ?size= to its own window of that
// size, through adopt. It reports whether the link was handled that way. A
// link with no size, or one this window was itself opened for, stays here;
// so does a link on a host that cannot open sized windows.
func (state *State) sizedLinkWindow(parsed *connection, adopt func(*State, connection)) bool {
	if parsed.windowSize == (desktopSize{}) {
		return false
	}
	if state.sizedForLink {
		state.sizedForLink = false
		parsed.windowSize = desktopSize{}
		return false
	}
	next := *parsed
	next.windowSize = desktopSize{}
	if state.options.OpenSizedWindow == nil {
		parsed.windowSize = desktopSize{}
		return false
	}
	size := parsed.windowSize
	err := state.options.OpenSizedWindow(gfx.Size{Width: float32(size.width), Height: float32(size.height)}, func(window *State) {
		adopt(window, next)
	})
	if err != nil {
		state.showActionFailure(state.messages.NewWindow, err, state.messages.ActionFeedback.NewWindowFailed)
	}
	return true
}

// LaunchWindowSize is the content size a launch asks its window to open at,
// when its arguments are an RDP link carrying ?size=WxH. Anything else has
// none and opens at the window's usual size.
func LaunchWindowSize(args []string) (gfx.Size, bool) {
	text, _, link, _, err := launchText(args)
	if err != nil || !link || text == "" {
		return gfx.Size{}, false
	}
	parsed, err := parseConnection(text)
	if err != nil || parsed.windowSize == (desktopSize{}) {
		return gfx.Size{}, false
	}
	return gfx.Size{Width: float32(parsed.windowSize.width), Height: float32(parsed.windowSize.height)}, true
}

// reuseWindowOnly reports whether a launch asks only to bring the running
// window forward, with --reuse-window and no shell or directory to open. A login
// start (--background) never brings a window forward.
func reuseWindowOnly(args []string) bool {
	reuse := false
	for _, arg := range args {
		switch arg {
		case "", "--background":
		case "--reuse-window":
			if reuse {
				return false
			}
			reuse = true
		default:
			return false
		}
	}
	return reuse
}

// launchDescription names what the link asks to open. It never includes the
// password the link carries.
func (state *State) launchDescription() string {
	target := state.launchTarget
	where := net.JoinHostPort(target.host, strconv.Itoa(int(target.port)))
	switch {
	case target.label != "":
		// A named link logs in with a token account, not a name the user
		// would recognize: name what it opens and where it connects.
		where = target.label + " (" + where + ")"
	case target.user != "":
		where = target.user + "@" + where
	}
	if target.files {
		description := fmt.Sprintf(state.messages.Tools.LaunchFilesDescriptionFmt, where)
		if target.protocol == protocolFTP && target.ftpMode == ftpclient.TLSOff {
			description += "\n" + state.messages.Tools.FTPPlaintext
		}
		return description
	}
	return fmt.Sprintf(state.messages.Tools.LaunchDescriptionFmt, protocolName(target.protocol), where)
}

func (state *State) clickLaunchDialog(id gfx.ID) {
	switch id {
	case hitLaunchDismiss, hitLaunchClose, hitLaunchCancel:
		// Drop the link, and with it the password, as soon as it is not needed.
		state.launchTarget = connection{}
		state.modal = modalNone
	case hitLaunchConnect:
		target := state.launchTarget
		state.launchTarget = connection{}
		state.modal = modalNone
		state.connectParsed(target)
	}
}

func (state *State) launchKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalOpenLink || event.Key != gfx.KeyEnter || event.Target != hitLaunchConnect || event.Repeat {
		return gfx.EventResult{}, false
	}
	state.clickLaunchDialog(hitLaunchConnect)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// declareLaunchDialog declares the link confirmation as a dialog of the
// workbench page.
func (state *State) declareLaunchDialog() {
	m := state.messages
	viewport := dialogViewport()
	// The warnings take the lines their words wrap to at the body's width,
	// measured the way they are drawn, so the dialog has no empty band under
	// them in a language whose sentences are short.
	probe := dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, 520, state.launchDescription(), 0)
	width := max(probe.Body.Width, 1)
	var scratch [3]string
	lines := len(ui.Canvas().WrapLines(scratch[:0], m.Tools.LaunchWarning, metrics.FontSizeS, gfx.WeightRegular, width, 3))
	if state.launchTarget.password != "" {
		// The link carries a password, and that is worth saying.
		lines += len(ui.Canvas().WrapLines(scratch[:0], m.Tools.LaunchPasswordWarning, metrics.FontSizeS, gfx.WeightRegular, width, 3))
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 520, state.launchDescription(), float32(lines*18))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.Tools.LaunchTitle, Description: state.launchDescription(),
		Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitLaunchDismiss, CloseID: hitLaunchClose, InitialFocusID: hitLaunchCancel,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			ui.Paragraph(m.Tools.LaunchWarning, 3).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
			if state.launchTarget.password != "" {
				ui.Paragraph(m.Tools.LaunchPasswordWarning, 3).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitLaunchCancel, Label: m.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitLaunchConnect, Label: m.Tools.LaunchConnect},
		)
	})
}

func (state *State) clickUpdateDialog(id gfx.ID) {
	if index, ok := id.In(hitUpdateNotesLinks); ok {
		if dest := state.update.notes.view.Link(index); dest != "" {
			state.openExternal(dest)
		}
		return
	}
	switch id {
	case hitSettingsUpdateDirectRetry:
		if !state.update.available {
			state.retryUpdateDirect()
		}
		return
	case hitUpdateDismiss, hitUpdateClose, hitUpdateLater:
	case hitUpdateSkip:
		state.update.skipped = state.update.release.Version
		state.clearUpdateRun()
		state.save()
	case hitUpdateDownload:
		if state.canInstallUpdate() {
			state.startUpdateDownload(false, "", false)
			state.closeModal()
			state.showNextPrompt()
			return
		}
		if state.canDownloadUpdate() {
			state.askDownloadUpdate()
			return
		}
		state.openExternal(state.update.release.URL)
	case hitUpdateCancelDownload:
		state.cancelUpdateDownload()
		return
	case hitUpdateInstall:
		state.askInstall()
		return
	case hitUpdateReveal:
		state.revealUpdateSaved()
	default:
		return
	}
	state.closeModal()
	state.showNextPrompt()
}

// ---- updates, and the General settings about starting at login ----

// updateState is what the updates row shows.
// The automatic check: a first look shortly after a window wakes, then one every
// hour for as long as the application runs. The delays are fields so a test
// can shorten them without waiting.
const (
	updateFirstDelayDefault = 5 * time.Second
	updateIntervalDefault   = time.Hour
)

type updateState struct {
	checking    bool
	proxyFailed bool
	direct      bool
	// source is where checks and downloads go: the official mirror or the CNB
	// copy. It belongs to this computer, like the check itself.
	source update.Source
	// pkg is the package format chosen in the update dialog on Linux. When
	// pkgSet is false the installation's own format is used.
	pkg    update.Package
	pkgSet bool
	// checkSerial names the check whose answer is still wanted; a source change
	// invalidates the one in flight.
	checkSerial int
	firstDelay  time.Duration
	every       time.Duration
	timer       *time.Timer
	release     update.Release
	available   bool
	text        string // the outcome of the last check, in the language it was made in
	offer       bool   // a dialog about release is waiting for its turn
	skipped     string // the version the user asked not to be reminded of
	announced   string // the version a background check already told the user about
	// run is this process's background download and install, shared through
	// the windows' Group.
	run          *updateRun
	failureOffer bool // the failure dialog waits for the current modal to close
	notes        updateNotes
}

func (state *State) settingsLoginEnabled() bool {
	if state.options.StartAtLogin == nil {
		return false
	}
	on, err := state.options.StartAtLogin.Enabled()
	return err == nil && on
}

// paintLoginSetting is the start-at-login row, in the first group of the page.
func (state *State) paintLoginSetting(page *settingsPage) {
	m := state.messages.Tools
	page.toggleRow(m.GeneralLogin, "", state.loginOn, hitSettingsLoginToggle)
}

// paintTrayIconSetting is the status-area icon row, under start at login.
func (state *State) paintTrayIconSetting(page *settingsPage) {
	m := state.messages.Tools
	hint := ""
	if state.trayIconOff {
		hint = m.GeneralTrayIconDescription
	}
	page.toggleRow(m.GeneralTrayIcon, hint, !state.trayIconOff, hitSettingsTrayIconToggle)
}

// paintUpdatesSettings paints the Updates category: the rows that choose where
// checks go, whether they run at startup, and run one now, then the changelog.
func (state *State) paintUpdatesSettings(page *settingsPage) {
	page.groups(func() {
		if !updatesManagedByServer() {
			page.group("", func() {
				state.paintUpdateRows(page)
			})
		}
		state.paintChangelog(page)
	})
}

// paintUpdateRows declares the update controls as rows of a settings card. They
// are the Updates page's.
func (state *State) paintUpdateRows(page *settingsPage) {
	if updatesManagedByServer() {
		// The deployment that serves this page carries its version; the desktop
		// application's release feed is not something it can install from.
		return
	}
	m := state.messages.Tools
	settingsChoiceRow(page, m.GeneralUpdateSource, "", &state.update.source, settingsUpdateSourceChoices[:], state.settingsUpdateSourceLabel, state.changeUpdateSource, nil)
	page.toggleRow(m.GeneralUpdateStartup, m.GeneralUpdateStartupDescription, state.updateAtStart, hitSettingsUpdateStartToggle)
	if state.supportsInPlaceUpdate() {
		page.toggleRow(m.GeneralUpdateAutoDownload, m.GeneralUpdateAutoDownloadDescription, state.updateAutoDownload, hitSettingsUpdateAutoDownloadToggle)
	}
	description := ""
	if status := state.updateStatusDescription(); status != "" {
		description = status
	} else if state.update.text != "" {
		description = state.update.text
	}
	actions := []components.ButtonAction{{ID: hitSettingsUpdateCheck, Label: m.GeneralUpdateCheck, Variant: components.ButtonDefault, Disabled: state.update.checking}}
	if state.update.proxyFailed && !state.update.checking {
		actions = append(actions, components.ButtonAction{ID: hitSettingsUpdateDirectRetry, Label: m.GeneralUpdateDirectRetry, Variant: components.ButtonDefault})
	}
	if state.update.available {
		label := m.GeneralUpdateDownload
		if state.canInstallUpdate() || state.canDownloadUpdate() {
			label = m.GeneralUpdateInstall
		}
		actions = append(actions, components.ButtonAction{ID: hitSettingsUpdateDownload, Label: label})
	}
	page.actionRow(m.GeneralUpdate, description, false, actions...)
}

// paintDiagnosticsSetting is the exported report of what this copy is doing,
// among the other General page rows about how the application runs.
func (state *State) paintDiagnosticsSetting(page *settingsPage) {
	m := state.messages.Tools
	page.group("", func() {
		page.actionRow(m.DiagnosticsRow, "", false, components.ButtonAction{ID: hitSettingsDiagnostics, Label: m.DiagnosticsExport, Variant: components.ButtonDefault})
	})
}

// clickLaunchSettings handles the presses of those settings.
func (state *State) clickLaunchSettings(id gfx.ID) bool {
	if state.clickChangelog(id) {
		return true
	}
	switch id {
	case hitSettingsLoginToggle:
		if state.options.StartAtLogin == nil {
			return true
		}
		want := !state.loginOn
		if err := state.options.StartAtLogin.Set(want); err != nil {
			state.status = fmt.Sprintf(state.messages.Tools.LoginFailedFmt, err)
		} else {
			state.loginOn = want
		}
	case hitSettingsTrayIconToggle:
		state.trayIconOff = !state.trayIconOff
		if state.options.SetTrayIcon != nil {
			state.options.SetTrayIcon(!state.trayIconOff)
		}
		state.save()
	case hitSettingsUpdateStartToggle:
		state.updateAtStart = !state.updateAtStart
		if state.updateAtStart {
			state.scheduleUpdateCheck(state.update.firstDelay)
		} else {
			state.stopUpdateCheck()
		}
		state.save()
	case hitSettingsUpdateAutoDownloadToggle:
		state.updateAutoDownload = !state.updateAutoDownload
		state.save()
		if state.updateAutoDownload {
			state.currentUpdateRun().autoTried = ""
			state.maybeAutoDownloadUpdate()
		}
	case hitSettingsUpdateCheck:
		state.checkForUpdates(true)
	case hitSettingsUpdateDirectRetry:
		state.retryUpdateDirect()
	case hitSettingsDiagnostics:
		state.openExportDiagnostics()
	case hitUpdateNoticeAction, hitUpdateToolbar:
		// The dialog is the destination in every case: it carries the release
		// notes and says whether Motty can install this version itself.
		state.fileNotices.dismissAction(hitUpdateNoticeAction)
		state.update.offer = true
		state.showNextPrompt()
	case hitUpdateReadyAction:
		state.fileNotices.dismissAction(hitUpdateReadyAction)
		state.askInstall()
	case hitUpdateSavedAction:
		state.fileNotices.dismissAction(hitUpdateSavedAction)
		state.revealUpdateSaved()
	case hitSettingsUpdateDownload:
		state.openUpdateOffer()
	default:
		return false
	}
	return true
}

// updateIndicatorVisible reports whether the bar shows the update button: a
// version is available and the user has not asked to skip it.
func (state *State) updateIndicatorVisible() bool {
	return state.update.available && state.update.release.Version != state.update.skipped
}

// announceUpdate tells the user a version is available without a dialog.
func (state *State) announceUpdate(version string) {
	m := state.messages.Tools
	state.fileNotices.showAction(fileNotice{title: fmt.Sprintf(m.UpdateAvailableFmt, version), detail: m.UpdateNoticeDetail,
		kind: components.ToastInfo, action: hitUpdateNoticeAction, actionLabel: m.UpdateNoticeAction})
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// openUpdateOffer shows what the update would do, or the release page when this
// program can neither install nor download the update itself.
func (state *State) openUpdateOffer() {
	switch {
	case state.canInstallUpdate(), state.canDownloadUpdate():
		state.update.offer = true
		state.showNextPrompt()
	case state.update.available:
		state.openExternal(state.update.release.URL)
	}
}

// checkForUpdates asks the release feed on a goroutine and shows the answer when
// it comes. A check the user did not ask for stays quiet unless there is news.
// scheduleUpdateCheck asks the feed after delay and, once that check has run,
// arranges the next one. It is the only thing that starts a check without the
// user; every path stops the timer before arming another.
func (state *State) scheduleUpdateCheck(delay time.Duration) {
	state.stopUpdateCheck()
	state.update.timer = time.AfterFunc(delay, func() {
		state.aiPost(func(state *State) {
			if state.closed || !state.updateAtStart {
				return
			}
			state.checkForUpdates(false)
			state.scheduleUpdateCheck(state.update.every)
		})
	})
}

// stopUpdateCheck cancels the next automatic check.
func (state *State) stopUpdateCheck() {
	if state.update.timer != nil {
		state.update.timer.Stop()
		state.update.timer = nil
	}
}

func (state *State) checkForUpdates(asked bool) {
	state.checkForUpdatesWithClient(asked, false)
}

func (state *State) retryUpdateDirect() {
	// A stale click after a source change must never bypass the new policy.
	if state.update.proxyFailed && !state.update.checking {
		state.update.proxyFailed = false
		state.checkForUpdatesWithClient(true, true)
	}
}

func (state *State) checkForUpdatesWithClient(asked bool, direct bool) {
	if state.update.checking {
		return
	}
	state.update.checking = true
	state.update.checkSerial++
	serial := state.update.checkSerial
	if asked {
		state.update.text = state.messages.Tools.UpdateChecking
	}
	var client *http.Client
	if direct {
		client = netclient.DirectClient(30 * time.Second)
	}
	check := state.options.CheckUpdate
	if check == nil {
		// The check reads the settings the user is looking at; snapshot them
		// here, on the window's thread, so the query cannot read a package
		// format or a source that changes while it runs.
		pkg, source := state.selectedUpdatePackage(), state.update.source
		check = func(client *http.Client) (update.Release, error) {
			ctx, cancel := context.WithTimeout(context.Background(), update.CheckBudget)
			defer cancel()
			return update.CheckPackageFrom(ctx, client, runtime.GOOS, updateArch(), pkg, source)
		}
	}
	go func() {
		release, err := check(client)
		state.aiPost(func(state *State) {
			if state.closed || serial != state.update.checkSerial {
				return // the window is gone, or the source changed under it
			}
			state.update.checking = false
			m := state.messages.Tools
			switch {
			case errors.Is(err, update.ErrNoRelease):
				state.update.proxyFailed = false
				state.update.direct = false
				if asked {
					state.update.text = m.UpdateNoReleaseText
				} else {
					state.update.text = ""
				}
			case err != nil:
				// The retry bypasses the proxy, so it is offered only beside a
				// failure the user asked about and can read, never after a
				// silent startup check.
				state.update.direct = false
				state.update.proxyFailed = asked && !direct && netclient.IsProxyFailure(err)
				if asked {
					state.update.text = fmt.Sprintf(m.UpdateFailedFmt, err)
					if state.update.proxyFailed {
						state.update.text += " " + m.GeneralUpdateDirectRetryNote
					}
				} else {
					state.update.text = ""
				}
			case update.Newer(update.Current, release.Version):
				state.update.proxyFailed = false
				state.update.direct = direct
				if run := state.currentUpdateRun(); run.version != "" && run.version != release.Version {
					state.clearUpdateRun()
				}
				state.update.release, state.update.available = release, true
				state.update.notes = updateNotes{text: release.Notes}
				state.update.text = fmt.Sprintf(m.UpdateAvailableFmt, release.Version)
				state.status = state.update.text
				handled := state.maybeAutoDownloadUpdate()
				if state.currentUpdateRun().covers(release) {
					handled = true
				}
				// A check the user asked for always answers; one made at startup
				// leaves alone a version that was skipped or already downloading
				// or downloaded in the background.
				switch {
				case asked:
					if state.modal != modalUpdate {
						state.update.offer = true
						state.showNextPrompt()
					}
				case release.Version != state.update.skipped && release.Version != state.update.announced && !handled:
					// A check nobody asked for must not take the screen: a
					// dialog would land on whatever the user is typing. Say it
					// once per version and let them open it.
					state.update.announced = release.Version
					state.announceUpdate(release.Version)
				}
			default:
				state.update.proxyFailed = false
				state.update.direct = false
				state.update.available = false
				// An answer about no newer release is about the package this
				// window asked for, so a download another window started for a
				// different package of that same release keeps running.
				if run := state.currentUpdateRun(); run.version != "" && run.matches(state.update.release) {
					state.clearUpdateRun()
				}
				if asked {
					state.update.text = fmt.Sprintf(m.UpdateLatestFmt, update.Current)
				} else {
					state.update.text = ""
				}
			}
			if state.options.Invalidate != nil {
				state.options.Invalidate()
			}
		})
	}()
}

// changeUpdateSource saves the choice and asks the new source at once. A
// release the other source found names the other host, so it is dropped rather
// than downloaded from the host the user just left; a check still running is
// told to forget its answer. If the update dialog is open, it remains open and
// checks the new source with a progress indicator.
func (state *State) changeUpdateSource() {
	state.save()
	state.refreshUpdateSource()
}

// refreshUpdateSource clears cached results and checks the selected feed.
func (state *State) refreshUpdateSource() {
	state.refreshUpdate(true)
}

// refreshUpdate clears the cached release and asks the feed again. A changed
// source drops the download in flight, whose package names the host the user
// just left; a changed package format keeps it, because the download belongs to
// the package it fetches rather than to the window that asked for it.
func (state *State) refreshUpdate(dropDownload bool) {
	inDialog := state.modal == modalUpdate
	if dropDownload {
		state.clearUpdateRun()
		state.currentUpdateRun().autoTried = ""
	} else if run := state.currentUpdateRun(); run.version == "" || run.phase == updateFailed {
		// With no run to keep, or a failed one replaced by the new format's
		// attempt, automatic download gets a fresh try. A run kept for another
		// package also keeps the version automatic download already tried, so
		// it is not replaced while it is downloading or ready.
		run.autoTried = ""
	}
	state.update.checkSerial++
	state.update.checking = false
	state.update.proxyFailed = false
	state.update.direct = false
	state.update.available = false
	state.update.release = update.Release{}
	state.update.offer = false
	state.update.notes = updateNotes{}
	if inDialog {
		state.checkForUpdates(true)
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	} else {
		state.checkForUpdates(false)
	}
}

// updatePackageChoices are the Linux package formats the update dialog offers.
var updatePackageChoices = [...]update.Package{update.PackageArchive, update.PackageDeb, update.PackageRPM}

// updatePackageSelectable reports whether choosing a Linux package format is
// offered: the release publishes deb, rpm and tar.gz for this architecture.
func updatePackageSelectable() bool {
	return runtime.GOOS == "linux" && update.StableNamePackage("linux", updateArch(), update.PackageDeb) != "" &&
		update.StableNamePackage("linux", updateArch(), update.PackageRPM) != ""
}

// selectedUpdatePackage is the package format chosen for the next check and
// download, defaulting to the one matching this installation.
func (state *State) selectedUpdatePackage() update.Package {
	if state.update.pkgSet {
		return state.update.pkg
	}
	if state.options.Updater != nil {
		return state.options.Updater.Package()
	}
	return update.PackageArchive
}

// updatePackageLabel names a package format in the update dialog.
func (state *State) updatePackageLabel(pkg update.Package) string {
	m := state.messages.Tools
	switch pkg {
	case update.PackageDeb:
		return m.GeneralUpdatePackageDeb
	case update.PackageRPM:
		return m.GeneralUpdatePackageRPM
	}
	return m.GeneralUpdatePackageTarGz
}

// changeUpdatePackage remembers the chosen format and checks the feed again so
// the release carries the matching package and checksums. The format is this
// window's choice of what to download next, so a download already running for
// another package is left alone.
func (state *State) changeUpdatePackage(pkg update.Package) {
	if pkg == state.selectedUpdatePackage() {
		return
	}
	state.update.pkg, state.update.pkgSet = pkg, true
	state.refreshUpdate(false)
}

// openExternal opens a web address in the browser.
func (state *State) openExternal(url string) {
	if err := state.options.OpenURL(url); err != nil {
		state.status = fmt.Sprintf(state.messages.StatusOpenURLFailedFmt, err)
	}
}

func protocolName(protocol hostProtocol) string {
	switch protocol {
	case protocolFTP:
		return "FTP"
	case protocolTelnet:
		return "Telnet"
	case protocolSerial:
		return "serial"
	case protocolVNC:
		return "VNC"
	case protocolRDP:
		return "RDP"
	case protocolSPICE:
		return "SPICE"
	case protocolWSL:
		return "WSL"
	case protocolLocal:
		return "local"
	case protocolADB:
		return "ADB"
	case protocolWeb:
		return "web"
	}
	return "SSH"
}

func updateCheckString(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
