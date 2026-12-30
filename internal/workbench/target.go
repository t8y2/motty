package workbench

import (
	"errors"
	"motty/internal/ftpclient"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"motty/internal/desktop/rdp"
)

// errBadTarget means the typed text does not name something to connect to.
var errBadTarget = errors.New("not a connection target")

// target is a destination read from what the user typed.
type target struct {
	user         string
	host         string
	port         uint16 // defaultPort when none was given
	explicitPort bool   // true when the input named a port explicitly
}

// parseTarget reads a connection target the way people write one:
//
//	host
//	user@host
//	user@host:2222
//	user@[::1]:2222
//	ssh user@host
//	ssh -p 2222 user@host
//	ssh -l user host
//	ssh://user@host:2222/
//	sftp://user@host:2222/
//	-p 2222 -l user -pw password host   (PuTTY's options)
//
// The URL forms also read a password the userinfo carries
// (user:password@host), percent-decoded, which is what a bastion's launch
// button embeds; -pw is PuTTY's spelling of the same thing. Anything else,
// including other ssh options, is rejected rather than guessed at: connecting
// somewhere the user did not mean is worse than saying no.
//
// named reports whether the text said which protocol to speak: an SSH or SFTP
// link, or the ssh command. A bare address does not, and may then name a saved
// host of another protocol at that endpoint.
func parseTarget(input string) (parsed target, password string, named bool, err error) {
	fields := strings.Fields(input)
	urlForm := false
	switch {
	case len(fields) == 1 && hasScheme(fields[0], "ssh://"):
		fields[0] = strings.TrimSuffix(fields[0][len("ssh://"):], "/")
		urlForm, named = true, true
	case len(fields) == 1 && hasScheme(fields[0], "sftp://"):
		fields[0] = strings.TrimSuffix(fields[0][len("sftp://"):], "/")
		urlForm, named = true, true
	case len(fields) > 0 && fields[0] == "ssh":
		fields = fields[1:]
		named = true
	}
	parsed, password, err = parseTargetFields(fields, urlForm, defaultPort)
	return parsed, password, named, err
}

// hasScheme reports whether text starts with scheme and has a payload after it.
func hasScheme(text, scheme string) bool {
	return len(text) > len(scheme) && strings.EqualFold(text[:len(scheme)], scheme)
}

// parseTargetFields is the body of parseTarget: the option words already split
// off, whether URL userinfo rules apply, and the port a target without one
// defaults to.
func parseTargetFields(fields []string, urlForm bool, portDefault uint16) (target, string, error) {
	var destination, port, login, optionPassword string
	for index := 0; index < len(fields); index++ {
		field := fields[index]
		switch {
		case field == "-p":
			if index+1 >= len(fields) {
				return target{}, "", errBadTarget
			}
			index++
			port = fields[index]
		case field == "-pw":
			// PuTTY's password option, which a bastion's external-tool
			// template uses in the same way as Xshell's URL userinfo. It is
			// matched before -p, whose letters it starts with.
			if index+1 >= len(fields) {
				return target{}, "", errBadTarget
			}
			index++
			optionPassword = fields[index]
		case strings.HasPrefix(field, "-p") && len(field) > 2:
			port = field[2:]
		case field == "-l":
			if index+1 >= len(fields) {
				return target{}, "", errBadTarget
			}
			index++
			login = fields[index]
		case strings.HasPrefix(field, "-l") && len(field) > 2:
			login = field[2:]
		case strings.HasPrefix(field, "-"):
			return target{}, "", errBadTarget
		case destination != "":
			return target{}, "", errBadTarget
		default:
			destination = field
		}
	}
	if destination == "" {
		return target{}, "", errBadTarget
	}

	result := target{port: portDefault}
	password := optionPassword
	if at := strings.LastIndex(destination, "@"); at >= 0 {
		user := destination[:at]
		destination = destination[at+1:]
		if urlForm {
			var err error
			if user, password, err = splitUserinfo(user); err != nil {
				return target{}, "", err
			}
		}
		if user == "" {
			return target{}, "", errBadTarget
		}
		result.user = user
	}
	host, embedded, err := splitHostPort(destination)
	if err != nil || !validHost(host) {
		return target{}, "", errBadTarget
	}
	result.host = host
	if login != "" && result.user == "" {
		result.user = login // user@host wins over -l, as ssh does
	}
	if embedded != "" && port == "" {
		port = embedded
	}
	if port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return target{}, "", errBadTarget
		}
		result.port = uint16(value)
		result.explicitPort = true
	}
	if len(password) > 4096 {
		return target{}, "", errBadTarget
	}
	return result, password, nil
}

// splitUserinfo reads URL userinfo as a link writes it: user[:password],
// percent-decoded. The first colon separates the login from the password, as
// RFC 3986 does; a link with no login is not a target.
func splitUserinfo(userinfo string) (user, password string, err error) {
	user, password = userinfo, ""
	if colon := strings.IndexByte(userinfo, ':'); colon >= 0 {
		user, password = userinfo[:colon], userinfo[colon+1:]
	}
	if user, err = url.PathUnescape(user); err != nil {
		return "", "", errBadTarget
	}
	if password, err = url.PathUnescape(password); err != nil {
		return "", "", errBadTarget
	}
	if user == "" || len(password) > 4096 {
		return "", "", errBadTarget
	}
	return user, password, nil
}

// splitHostPort separates "host", "host:port", "[v6]" and "[v6]:port"; a bare
// IPv6 address (several colons, no brackets) is all host.
func splitHostPort(destination string) (host, port string, err error) {
	if strings.HasPrefix(destination, "[") {
		if !strings.Contains(destination, "]:") {
			if !strings.HasSuffix(destination, "]") {
				return "", "", errBadTarget
			}
			return destination[1 : len(destination)-1], "", nil
		}
		return net.SplitHostPort(destination)
	}
	switch strings.Count(destination, ":") {
	case 0:
		return destination, "", nil
	case 1:
		return net.SplitHostPort(destination)
	default:
		return destination, "", nil
	}
}

// validZone accepts an interface name or numeric scope of an IPv6 zone, which
// is what a link-local address is scoped with.
func validZone(zone string) bool {
	if zone == "" || len(zone) > 16 {
		return false
	}
	for _, r := range zone {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validHost accepts DNS-style names, IP literals and zone-scoped IPv6
// literals such as fe80::1%en0.
func validHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if base, zone, found := strings.Cut(host, "%"); found && zone != "" {
		return strings.Contains(base, ":") && net.ParseIP(base) != nil && validZone(zone)
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if strings.Contains(host, ":") {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return !strings.HasPrefix(host, "-")
}

// connection is a destination read from what the user typed or a link asked
// for, with how to reach it: ssh by default, or what the text named.
type connection struct {
	target
	protocol hostProtocol
	// terminal carries an SSH target over mosh or Eternal Terminal when the
	// host page's connection type selected one.
	terminal hostTerminal
	// password is a link's userinfo password. It answers that link's
	// connection once and is never written to a saved host or a record.
	password string
	// files opens the file window instead of a terminal: an Xftp or sftp://
	// link.
	files bool
	// label names the session when the link carries a name of its own, as a
	// JumpServer link names the asset; empty uses the address.
	label string
	// viaSSH is set by the rdp+ssh:// and vnc+ssh:// forms: the desktop is
	// reached through an SSH connection, as the host form's switch does.
	viaSSH  bool
	ftpMode ftpclient.TLSMode
	// alternateShell is the program an RDP link asks the server to start
	// instead of its default desktop shell (the shell query parameter). It is
	// one-time like the link's password and never written to a saved host.
	alternateShell string
	// desktopSize is the RDP resolution an rdp:// link asks for (width and
	// height, or resolution). Like alternateShell it applies to that connection
	// only and is never written to a saved host; the zero value follows the
	// pane as before.
	desktopSize desktopSize
	// windowSize is the content size an rdp:// link asks its temporary window
	// to open at (size). The desktop still follows the pane; it is zero for a
	// window of the usual size and is never written to a saved host.
	windowSize desktopSize
	// explicitProtocol says the text named the protocol (ssh://, sftp://, the
	// ssh command, telnet, or a desktop scheme). A target typed without one
	// may name a saved host of another protocol at the same endpoint.
	explicitProtocol bool
	// interactiveOnly confines a one-time bastion token session (such as a
	// JumpServer jms:// terminal link) to its interactive shell without sending
	// background exec channels.
	interactiveOnly bool
	interactiveSFTP bool
	// idleKeepAlive is an interval a launch option asked the session's shell
	// probe to use in place of the host's saved setting. Zero keeps the host's.
	// It is never written back to a host.
	idleKeepAlive time.Duration
	// quickConnect marks a target started from the host search box or the
	// new-tab picker. When it names no account, a temporary session uses the
	// saved quick-connect account or the protocol's default login (see
	// State.quickConnectAccount).
	quickConnect bool
}

// A file link can name an existing SSH account. Prefer a separately saved
// SFTP account at the same endpoint without changing older SSH-only catalogs.
func (state *State) resolveFileTarget(parsed connection) connection {
	if parsed.files && parsed.protocol == protocolSSH {
		for _, host := range state.hosts {
			if host.Protocol == protocolSFTP && targetNamesEndpoint(host, parsed) {
				parsed.protocol = protocolSFTP
				break
			}
		}
	}
	return parsed
}

// targetNamesHost reports whether a typed target names this saved host: the same
// protocol at the same endpoint under the same login. Text that named no
// protocol may also name a saved host of another protocol at the endpoint, which
// is what targetNamesEndpoint answers.
func targetNamesHost(host Host, parsed connection) bool {
	return host.Protocol == parsed.protocol && targetNamesEndpoint(host, parsed)
}

// targetNamesEndpoint is targetNamesHost without the protocol: what text that
// named none may name.
func targetNamesEndpoint(host Host, parsed connection) bool {
	return strings.EqualFold(host.Address, parsed.host) && host.Port == parsed.port &&
		(parsed.user == "" || parsed.user == host.User)
}

// parseConnection is parseTarget that also understands Telnet, remote desktops
// and the links a bastion's "open with Xshell / Xftp" buttons emit:
//
//	telnet host
//	telnet alice@host
//	telnet host 2323
//	telnet://alice:password@host:2323/
//	rdp://user@host:3389/      vnc://host:5900/
//	rdp+ssh://user@host/       vnc+ssh://host/
//	xshell://ssh://user:password@host:22
//	xftp://sftp://user:password@host:22
//	jms://<base64 JSON>                    (see parseJMSLink)
func parseConnection(input string) (connection, error) {
	fields := strings.Fields(input)
	if len(fields) == 1 && hasScheme(fields[0], "jms://") {
		return parseJMSLink(fields[0])
	}
	files := false
	if len(fields) == 1 {
		link, handled, err := normalizeLaunchLink(fields[0])
		if err != nil {
			return connection{}, err
		}
		if handled {
			fields[0] = link.text
			files = link.files
		}
	}
	switch {
	case len(fields) == 1 && (hasScheme(fields[0], "ftp://") || hasScheme(fields[0], "ftps://")):
		scheme, payload, _ := strings.Cut(fields[0], "://")
		parsed, password, err := parseTargetFields([]string{strings.TrimSuffix(payload, "/")}, true, defaultFTPPort)
		if err != nil {
			return connection{}, err
		}
		mode := ftpclient.TLSOff
		if strings.EqualFold(scheme, "ftps") {
			mode = ftpclient.TLSRequired
			if parsed.port == defaultImplicitFTPPort {
				mode = ftpclient.TLSImplicit
			}
		}
		return connection{target: parsed, protocol: protocolFTP, password: password, files: true, ftpMode: mode, explicitProtocol: true}, nil
	case len(fields) == 1 && hasScheme(fields[0], "telnet://"):
		parsed, password, err := parseTargetFields([]string{strings.TrimSuffix(fields[0][len("telnet://"):], "/")}, true, defaultTelnetPort)
		if err != nil {
			return connection{}, err
		}
		return connection{target: parsed, protocol: protocolTelnet, password: password, explicitProtocol: true}, nil
	case len(fields) > 0 && fields[0] == "telnet":
		args := fields[1:]
		parsed, password, err := parseTargetFields(args, false, defaultTelnetPort)
		if err != nil && len(args) == 2 && !strings.HasPrefix(args[0], "-") {
			// The console habit "telnet host 2323" gives the port as a
			// second word rather than host:port.
			if _, portErr := strconv.ParseUint(args[1], 10, 16); portErr == nil {
				parsed, password, err = parseTargetFields([]string{args[0], "-p", args[1]}, false, defaultTelnetPort)
			}
		}
		if err != nil {
			return connection{}, err
		}
		return connection{target: parsed, protocol: protocolTelnet, password: password, explicitProtocol: true}, nil
	case len(fields) == 1 && hasScheme(fields[0], "spice+ssh://"):
		return parseDesktopTarget(fields[0][len("spice+ssh://"):], protocolSPICE, true)
	case len(fields) == 1 && hasScheme(fields[0], "spice://"):
		return parseDesktopTarget(fields[0][len("spice://"):], protocolSPICE, false)
	case len(fields) == 1 && hasScheme(fields[0], "rdp+ssh://"):
		return parseDesktopTarget(fields[0][len("rdp+ssh://"):], protocolRDP, true)
	case len(fields) == 1 && hasScheme(fields[0], "vnc+ssh://"):
		return parseDesktopTarget(fields[0][len("vnc+ssh://"):], protocolVNC, true)
	case len(fields) == 1 && hasScheme(fields[0], "rdp://"):
		return parseDesktopTarget(fields[0][len("rdp://"):], protocolRDP, false)
	case len(fields) == 1 && hasScheme(fields[0], "vnc://"):
		return parseDesktopTarget(fields[0][len("vnc://"):], protocolVNC, false)
	default:
		parsed, password, named, err := parseTarget(strings.Join(fields, " "))
		return connection{target: parsed, password: password, files: files, explicitProtocol: named}, err
	}
}

// looksLikeConnectionTarget reports whether rawQuery resembles a network
// endpoint (an explicit protocol, dot, colon, or @), so plain search words
// like "bash" do not append quick-connect rows while existing matches show.
func looksLikeConnectionTarget(rawQuery string, parsed connection) bool {
	return parsed.explicitProtocol || strings.ContainsAny(rawQuery, ".:@")
}

// parseDesktopTarget reads the payload of a remote desktop link, whose scheme
// named the protocol and whose port defaults to that protocol's own. An RDP
// link may carry ?shell=... (URL-encoded): the program the server starts
// instead of its default desktop shell, which bastion hosts use to pass
// one-time single sign-on credentials. It may also carry a resolution as
// ?width=1920&height=1080 or ?resolution=1920x1080, so the first connection
// opens at that size instead of following the pane. Both resolution forms need
// both sides and must pass rdp.ValidSize; width/height and resolution cannot be
// combined with each other or with size. ?size=1920x1080 instead names the
// content size of the temporary window, whose desktop keeps following the
// pane. Any other query parameter is refused, and non-RDP links refuse every
// query parameter.
func parseDesktopTarget(payload string, protocol hostProtocol, viaSSH bool) (connection, error) {
	address, query, hasQuery := strings.Cut(payload, "?")
	parsed, password, err := parseTargetFields([]string{strings.TrimSuffix(address, "/")}, true, Host{Protocol: protocol}.defaultPort())
	if err != nil {
		return connection{}, err
	}
	result := connection{
		target: parsed, protocol: protocol, password: password,
		viaSSH: viaSSH, explicitProtocol: true,
	}
	if !hasQuery {
		return result, nil
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return connection{}, errBadTarget
	}
	if protocol != protocolRDP && len(values) > 0 {
		return connection{}, errBadTarget
	}
	var size desktopSize
	widthValue, hasWidth := values["width"]
	heightValue, hasHeight := values["height"]
	resolutionValue, hasResolution := values["resolution"]
	if hasWidth || hasHeight {
		if !hasWidth || !hasHeight || len(widthValue) != 1 || len(heightValue) != 1 || hasResolution {
			return connection{}, errBadTarget
		}
		width, errWidth := strconv.Atoi(widthValue[0])
		height, errHeight := strconv.Atoi(heightValue[0])
		if errWidth != nil || errHeight != nil || !rdp.ValidSize(width, height) {
			return connection{}, errBadTarget
		}
		size.width, size.height = savedDesktopSize(width, height)
	}
	if hasResolution {
		if len(resolutionValue) != 1 {
			return connection{}, errBadTarget
		}
		resolution, ok := parseDesktopSize(resolutionValue[0])
		if !ok {
			return connection{}, errBadTarget
		}
		size = resolution
	}
	var windowSize desktopSize
	if sizeValue, hasSize := values["size"]; hasSize {
		if len(sizeValue) != 1 || hasWidth || hasHeight || hasResolution {
			return connection{}, errBadTarget
		}
		var ok bool
		windowSize, ok = parseWindowSize(sizeValue[0])
		if !ok {
			return connection{}, errBadTarget
		}
	}
	for key, value := range values {
		switch key {
		case "shell":
			if len(value) != 1 || value[0] == "" || !rdp.ValidAlternateShell(value[0]) {
				return connection{}, errBadTarget
			}
			result.alternateShell = value[0]
		case "width", "height", "resolution", "size":
		default:
			return connection{}, errBadTarget
		}
	}
	result.desktopSize = size
	result.windowSize = windowSize
	return result, nil
}
