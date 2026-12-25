package workbench

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/crashlog"
	"motty/internal/diag"
	"motty/internal/sshconn"
	"motty/internal/update"
)

// The diagnostics report is what a user attaches to a bug report: the build, the
// settings, what is open and how each connection went, and the program's recent
// log. It is plain text the user can read before sending, and it names no host,
// account or address: those become host-1, user-1 and so on.

func phaseName(phase sshconn.Phase) string {
	switch phase {
	case sshconn.PhaseConnecting:
		return "connecting"
	case sshconn.PhaseHostKeyPrompt:
		return "host-key-prompt"
	case sshconn.PhaseAuthenticating:
		return "authenticating"
	case sshconn.PhaseKeyPassphrasePrompt:
		return "key-passphrase-prompt"
	case sshconn.PhasePasswordPrompt:
		return "password-prompt"
	case sshconn.PhaseConnected:
		return "connected"
	case sshconn.PhaseFailed:
		return "failed"
	case sshconn.PhaseClosed:
		return "closed"
	}
	return fmt.Sprintf("phase-%d", phase)
}

// orDefault names what an unset setting means.
func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func protocolOf(host Host) string { return strings.ToLower(protocolName(host.Protocol)) }

// diagnosticsRedactor learns every name the user's data holds.
func (state *State) diagnosticsRedactor() (*diag.Redactor, map[uint32]string) {
	var redactor diag.Redactor
	aliases := make(map[uint32]string, len(state.hosts))
	users := map[string]string{}
	hide := func(label, address, user string) {
		redactor.Hide(address, "host")
		redactor.Hide(label, "label")
		if user != "" {
			if _, ok := users[user]; !ok {
				users[user] = fmt.Sprintf("user-%d", len(users)+1)
			}
			redactor.Hide(user, users[user])
		}
	}
	hideProxy := func(proxy *outboundProxy) {
		if proxy == nil || proxy.address == "" {
			return
		}
		redactor.Hide(proxy.address, "outbound-proxy")
		// A failed lookup can leave the bare host in the wrapped error after the
		// host:port form is replaced, so hide the host on its own as well.
		if host, _, err := net.SplitHostPort(proxy.address); err == nil && host != "" {
			redactor.Hide(host, "outbound-proxy")
		}
		hide("", "", proxy.user)
	}
	for index, host := range state.hosts {
		alias := fmt.Sprintf("host-%d", index+1)
		aliases[host.ID] = alias
		redactor.Hide(host.Address, alias)
		redactor.Hide(host.Label, alias)
		hide("", "", host.User)
		hideProxy(host.Proxy)
	}
	for index := range state.sessions {
		host := state.sessions[index].host
		hide(host.Label, host.Address, host.User)
		hideProxy(host.Proxy)
		redactor.Hide(state.sessions[index].Title, "tab")
	}
	if state.proxy.address != "" {
		hideProxy(&state.proxy)
	}
	for _, profile := range state.proxyProfiles {
		proxy := profile.outboundProxy()
		hideProxy(&proxy)
	}
	if name, err := os.Hostname(); err == nil {
		redactor.Hide(name, "this-computer")
	}
	for _, key := range []string{"USER", "USERNAME", "LOGNAME"} {
		redactor.Hide(os.Getenv(key), "local-user")
	}
	return &redactor, aliases
}

// diagnosticReport builds the report for this window and its connections.
func (state *State) diagnosticReport() string {
	redactor, aliases := state.diagnosticsRedactor()
	report := diag.NewReport(redactor)
	now := state.options.WallNow()

	report.Section("Motty diagnostics")
	report.Fact("created", now.UTC().Format(time.RFC3339))
	report.Fact("version", update.Current)
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision", "vcs.time", "vcs.modified":
				report.Fact(setting.Key, setting.Value)
			}
		}
	}
	report.Fact("go", runtime.Version())
	report.Fact("platform", runtime.GOOS+"/"+runtime.GOARCH)
	report.Fact("window", fmt.Sprintf("%.0fx%.0f", state.viewport.Width, state.viewport.Height))
	report.Fact("appearance", orDefault(state.appearanceMode.saved(), "system"))
	report.Fact("state file", state.stateFileOutcome)
	report.Fact("ssh agent", os.Getenv("SSH_AUTH_SOCK") != "")
	report.Fact("command catalog", state.catalogProvenance())

	saved := state.snapshot()
	report.Section("Settings")
	report.Fact("language", orDefault(saved.Language, "automatic"))
	report.Fact("theme", orDefault(saved.Theme, "system"))
	scrollback := strconv.Itoa(saved.TerminalScrollback)
	if saved.ScrollbackUnlimited {
		scrollback = "unlimited"
	}
	report.Fact("terminal", fmt.Sprintf("%s %s %dpx %q scheme=%s/%s padding=%s scrollback=%s",
		saved.TerminalOption, saved.TerminalFontFace, saved.TerminalFontSize, saved.TerminalFontFamily, saved.TerminalSchemeDark, saved.TerminalSchemeLight, saved.TerminalPadding, scrollback))
	report.Fact("clipboard", saved.TerminalClipboard)
	report.Fact("connection", fmt.Sprintf("timeout=%ds keepalive=%ds reconnect=%s restore=%s share=%s",
		saved.ConnectionTimeoutSeconds, saved.ConnectionKeepAliveSeconds, saved.ConnectionReconnect, saved.RestoreConnect, saved.ShareConnections))
	// The detailed SSH setting is device-local, so it is not in the synced
	// settings above; name it here because it changes what the report contains.
	report.Fact("ssh debug log", saved.ConnectionDebugLog)
	report.Fact("files", fmt.Sprintf("parallel=%d keep-times=%q symlinks=%q follow=%q", saved.SFTPParallel, saved.SFTPKeepTimes, saved.SFTPSymlinks, saved.SFTPFollow))
	report.Fact("automatic update check", saved.UpdateCheck != "off")
	report.Fact("automatic update download", saved.UpdateAutoDownload)
	if saved.OutboundProxy != nil {
		report.Fact("outbound proxy", saved.OutboundProxy.Kind)
	}
	report.Fact("sync", saved.Sync != nil)
	report.Fact("background image", saved.Background != nil)
	report.Fact("counts", fmt.Sprintf("hosts=%d groups=%d keys=%d forwards=%d routes=%d snippets=%d highlights=%d bookmarks=%d proxy-profiles=%d",
		len(saved.Hosts), len(saved.HostGroups), len(saved.IdentityFiles), len(saved.Forwards), len(saved.Proxies), len(saved.Snippets), len(saved.Highlights), len(saved.SFTPBookmarks), len(state.proxyProfiles)))

	report.Section("Hosts")
	for _, host := range state.hosts {
		line := fmt.Sprintf("%s protocol=%s port=%d system=%s", aliases[host.ID], protocolOf(host), host.Port, host.System)
		if host.mosh() {
			line += " terminal=mosh"
		} else if host.et() {
			line += fmt.Sprintf(" terminal=et et-port=%d", host.ETPort)
		}
		if host.Algo != nil {
			line += " custom-algorithms"
		}
		report.Fact("host", line)
	}

	report.Section("Sessions")
	for index := range state.sessions {
		session := &state.sessions[index]
		alias := aliases[session.HostID]
		if session.isLocal() {
			alias = "this-computer"
		} else if alias == "" {
			alias = "unsaved"
		}
		active := ""
		if session.ID == state.activeSessionID {
			active = " active"
		}
		report.Fact(fmt.Sprintf("tab %d", index+1), fmt.Sprintf("%s%s shared=%v system=%s", alias, active, session.shared, session.host.System))
		if session.conn == nil {
			continue
		}
		status := session.conn.Status()
		report.Fact("  phase", phaseName(status.Phase))
		for _, line := range session.transferTrace() {
			report.Fact("  zmodem", line)
		}
		if status.Method != "" {
			report.Fact("  method", status.Method)
		}
		if status.ServerVersion != "" {
			report.Field("  server", status.ServerVersion)
		}
		if negotiated := status.Negotiated.String(); status.Negotiated != (sshconn.Negotiated{}) {
			report.Fact("  negotiated", negotiated)
		}
		if status.Err != nil {
			report.Field("  error", status.Err.Error())
			report.Fact("  error kind", errorKind(status.Err))
		}
		if session.term != nil {
			screen := session.term.screen
			report.Fact("  terminal", fmt.Sprintf("scrollback=%d ended=%v", screen.Scrollback(), session.term.ended))
		}
	}

	if state.options.LogDir != "" {
		report.Section("Log files")
		report.Field("directory", state.options.LogDir)
	}
	if state.options.PreviousCrash != "" {
		report.Section("Previous crash")
		if text, err := crashlog.ReadReport(state.options.PreviousCrash); err != nil {
			report.Fact("unreadable", err)
		} else {
			for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
				report.Line(line)
			}
		}
	}

	report.Section("Recent log")
	lines := state.options.Log.Lines()
	if len(lines) == 0 {
		report.Line("(nothing logged)")
	}
	for _, line := range lines {
		report.Line(line)
	}
	return report.String()
}

// errorKind names the sshconn error a failure is, which the message alone (it
// may be wrapped or localized) does not say reliably.
func errorKind(err error) string {
	for _, known := range []struct {
		err  error
		name string
	}{
		{sshconn.ErrCanceled, "canceled"}, {sshconn.ErrHostKeyRejected, "host-key-rejected"},
		{sshconn.ErrHostKeyChanged, "host-key-changed"}, {sshconn.ErrAuthFailed, "auth-failed"},
		{sshconn.ErrDisconnected, "disconnected"}, {sshconn.ErrKeepAliveTimeout, "keepalive-timeout"},
	} {
		if errors.Is(err, known.err) {
			return known.name
		}
	}
	return "other"
}

// openExportDiagnostics asks where to save the report and writes it.
func (state *State) openExportDiagnostics() {
	m := state.messages.Tools
	data := []byte(state.diagnosticReport())
	state.saveFileContent(app.SaveFileOptions{
		Title:            m.DiagnosticsSaveTitle,
		SuggestedName:    "motty-diagnostics-" + state.options.WallNow().Format("20060102-1504") + ".txt",
		DefaultExtension: "txt",
		Filters:          []app.FileFilter{{Name: "Text", Pattern: "*.txt"}},
	}, data, func(name string, err error) {
		if err != nil {
			state.showFileSaveFailure(m.DiagnosticsSaveTitle, err)
			return
		}
		if name == "" {
			return
		}
		state.status = fmt.Sprintf(m.DiagnosticsSavedFmt, name)
	})
}
