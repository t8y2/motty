package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"motty/internal/buildinfo"
	"motty/internal/i18n"
	"motty/internal/mosh"
	"motty/internal/termsize"
)

// A mosh host is an SSH host whose terminal runs over mosh: the SSH connection
// authenticates the user and starts mosh-server, and the terminal is then carried
// over UDP (see bootConn).

// moshConnectLine is what mosh-server prints once it has a key and a UDP port.
// A login banner may surround it, so only the line itself is accepted.
var moshConnectLine = regexp.MustCompile(`(?m)^MOSH CONNECT (\d+) ([A-Za-z0-9/+]{22})\s*$`)

// moshLocaleName rejects anything that did not come out of locale -a, since the
// name is passed to mosh-server's command line.
var moshLocaleName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]*$`)

// moshPendingNotice is how long a mosh session may sit without a single
// datagram before the terminal says the UDP path has not answered. The session
// keeps retrying; this is information, not a failure.
const moshPendingNotice = 5 * time.Second

// moshConn is what starting mosh-server needs from the bootstrap: the commands
// it runs over the authenticated connection, and where the client starts.
type moshConn struct {
	host     Host
	messages i18n.ToolsMessages
	notify   func()
	inner    Connection
	// cols and rows are the terminal size the session starts from. Mosh governs
	// the remote terminal's size from the client, so both ends must start from
	// the same one.
	cols, rows int
}

// launchMosh starts mosh-server over the authenticated connection and opens the
// datagram socket the client speaks over.
func launchMosh(ctx context.Context, boot *bootConn) (bootSession, error) {
	conn := &moshConn{host: boot.host, messages: boot.messages, notify: boot.notify, inner: boot.muLockedInner(), cols: boot.cols, rows: boot.rows}
	client, err := conn.startClient(ctx)
	if err != nil {
		return nil, err
	}
	return moshSession{client}, nil
}

func (conn *moshConn) muLockedInner() Connection { return conn.inner }

func (conn *moshConn) startClient(ctx context.Context) (*mosh.Client, error) {
	locale, localeKnown := conn.utf8Locale(ctx)
	if locale == "" {
		locale = "C.UTF-8"
	}
	port, key, err := conn.startServer(ctx, locale)
	if err != nil && errors.Is(err, errMoshLocale) && localeKnown {
		locale = conn.fallbackLocale(ctx, locale)
		if locale != "" {
			port, key, err = conn.startServer(ctx, locale)
		}
	}
	if errors.Is(err, errMoshLocale) {
		return nil, errors.New(conn.messages.MoshLocaleMissing)
	}
	if err != nil {
		return nil, err
	}

	server, err := conn.serverAddress(ctx, port)
	if err != nil {
		return nil, err
	}
	network := "udp4"
	if server.IP.To4() == nil {
		network = "udp6"
	}
	socket, err := net.ListenPacket(network, ":0")
	if err != nil {
		return nil, err
	}
	client, err := mosh.Dial(mosh.Config{
		Conn:   socket,
		Server: server,
		Key:    key,
		Cols:   conn.cols,
		Rows:   conn.rows,
		Notify: conn.notify,
	})
	if err != nil {
		return nil, err
	}
	return client, nil
}

// startServer runs mosh-server over the authenticated connection. mosh-server
// prints its announcement and detaches; the SSH command returns at once.
func (conn *moshConn) startServer(ctx context.Context, locale string) (int, string, error) {
	if conn.muLockedInner() == nil {
		return 0, "", errors.New(conn.messages.MoshServerMissing)
	}
	// The name reaches a remote shell command line; only locale -a's own
	// alphabet is accepted.
	if !moshLocaleName.MatchString(locale) {
		return 0, "", errMoshLocale
	}
	// mosh-server carries the client's terminal environment beside the locale:
	// the remote shell is this terminal, so it draws the same 24-bit color and
	// answers to the same TERM_PROGRAM.
	command := "mosh-server new -c 256 -l LANG=" + locale + " -l LC_ALL=" + locale +
		" -l COLORTERM=truecolor -l TERM_PROGRAM=" + buildinfo.TerminalProgram +
		" -l TERM_PROGRAM_VERSION=" + buildinfo.Version + " -l FORCE_HYPERLINK=1"
	result, err := conn.inner.Exec(ctx, command, 256<<10)
	if err != nil {
		return 0, "", fmt.Errorf(conn.messages.MoshBootstrapFailedFmt, err)
	}
	if match := moshConnectLine.FindStringSubmatch(string(result.Output)); match != nil {
		port, parseErr := strconv.Atoi(match[1])
		if parseErr == nil && port > 0 && port <= 65535 {
			return port, match[2], nil
		}
		return 0, "", fmt.Errorf(conn.messages.MoshBootstrapFailedFmt, "bad MOSH CONNECT line")
	}
	output := string(result.Output)
	switch {
	case result.ExitCode == 127 || strings.Contains(output, "not found"):
		return 0, "", errors.New(conn.messages.MoshServerMissing)
	case strings.Contains(output, "UTF-8") && strings.Contains(output, "locale"):
		return 0, "", errMoshLocale
	}
	return 0, "", fmt.Errorf(conn.messages.MoshBootstrapFailedFmt, firstLine(output))
}

var errMoshLocale = errors.New("mosh-server needs a UTF-8 locale")

// utf8Locale is the server's own UTF-8 locale when it has one, so the shell
// keeps the host's language. known is false when locale could not be read at
// all, in which case the caller still tries the conventional name.
func (conn *moshConn) utf8Locale(ctx context.Context) (locale string, known bool) {
	inner := conn.muLockedInner()
	if inner == nil {
		return "", false
	}
	if result, err := inner.Exec(ctx, "locale", 64<<10); err == nil {
		for _, line := range strings.Split(string(result.Output), "\n") {
			line = strings.TrimSpace(line)
			for _, name := range []string{"LC_ALL=", "LANG="} {
				if value, ok := strings.CutPrefix(line, name); ok && isUTF8Locale(value) {
					return value, true
				}
			}
		}
	}
	result, err := inner.Exec(ctx, "locale -a", 64<<10)
	if err != nil {
		return "", false
	}
	return pickUTF8Locale(string(result.Output)), true
}

// fallbackLocale finds another UTF-8 locale when the first attempt was refused;
// it is empty when locale -a lists none.
func (conn *moshConn) fallbackLocale(ctx context.Context, tried string) string {
	inner := conn.muLockedInner()
	if inner == nil {
		return ""
	}
	result, err := inner.Exec(ctx, "locale -a", 64<<10)
	if err != nil {
		return ""
	}
	for _, candidate := range strings.Split(string(result.Output), "\n") {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && candidate != tried && isUTF8Locale(candidate) {
			return candidate
		}
	}
	return ""
}

// pickUTF8Locale prefers the C locale, then en_US, then any UTF-8 locale, so a
// host without its own UTF-8 default still gets a working mosh-server.
func pickUTF8Locale(listing string) string {
	var first string
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		if !isUTF8Locale(line) {
			continue
		}
		lower := strings.ToLower(line)
		switch lower {
		case "c.utf-8", "c.utf8", "posix.utf-8", "posix.utf8":
			return line
		}
		if lower == "en_us.utf-8" || lower == "en_us.utf8" {
			if first == "" {
				first = line
			}
			continue
		}
		if first == "" {
			first = line
		}
	}
	return first
}

func isUTF8Locale(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, ".utf-8") || strings.Contains(lower, ".utf8")
}

// serverAddress resolves the host the SSH connection reached to the datagram
// address mosh-server announced its port on. Mosh needs a direct path; a name
// that only resolves to an unreachable address leaves the client retrying and
// the terminal explains it.
func (conn *moshConn) serverAddress(ctx context.Context, port int) (*net.UDPAddr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", conn.host.Address)
	if err != nil {
		return nil, err
	}
	var chosen net.IP
	for _, ip := range ips {
		address := net.IP(ip.AsSlice())
		if address.To4() != nil {
			chosen = address
			break
		}
		if chosen == nil {
			chosen = address
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("no address for %s", conn.host.Address)
	}
	return &net.UDPAddr{IP: chosen, Port: port}, nil
}

// moshSession is the mosh client as the terminal transport of a bootConn.
type moshSession struct{ *mosh.Client }

func (session moshSession) shell(size termsize.Size, notify func(), messages i18n.ToolsMessages) Shell {
	shell := newMoshShell(session.Client, notify, messages)
	shell.Resize(size)
	return shell
}
