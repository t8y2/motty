package workbench

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"motty/internal/buildinfo"
	"motty/internal/et"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/termsize"
)

// An Eternal Terminal host is an SSH host whose terminal runs over Eternal
// Terminal: the SSH connection authenticates the user and starts etterminal,
// which prints a client id and key, and the terminal is then carried over a
// TCP connection to etserver that survives address changes and sleep (see
// bootConn).

// etCredentialLine is what etterminal prints once it has registered the
// session. A login banner may surround it, so only the marker itself is read.
var etCredentialLine = regexp.MustCompile(`IDPASSKEY:([A-Za-z0-9]{16})/([A-Za-z0-9]{32})(?:\s|$)`)

const etAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// etRandom is n characters of etAlphabet, uniformly: bytes that would bias the
// choice are discarded.
func etRandom(n int) (string, error) {
	out := make([]byte, 0, n)
	buf := make([]byte, 2*n)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b < 248 && len(out) < n { // 248 = 4 * 62
				out = append(out, etAlphabet[int(b)%len(etAlphabet)])
			}
		}
	}
	return string(out), nil
}

// etTerm is the TERM etterminal is told. It splits its input line on '_', so the
// value cannot contain one; xterm-256color is the terminal Motty emulates.
const etTerm = "xterm-256color"

// etBootstrapCommand is the command that starts etterminal. The id begins with
// "XXX", which tells a current etterminal to discard what is sent and generate
// its own, so the key the client later uses never appears on a command line;
// an older one keeps these, which is no worse than the reference client.
func etBootstrapCommand() (string, error) {
	id, err := etRandom(13)
	if err != nil {
		return "", err
	}
	key, err := etRandom(32)
	if err != nil {
		return "", err
	}
	// Both well-known install prefixes are added: a non-interactive SSH command
	// does not read the profile that puts them on PATH.
	return `PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:/usr/local/sbin"; export PATH; echo 'XXX` +
		id + "/" + key + "_" + etTerm + `' | etterminal`, nil
}

// launchET starts etterminal over the authenticated connection and connects the
// client to etserver. dial reaches the host's etserver port.
func launchET(dial func(context.Context) (net.Conn, error), viaJump bool) bootLauncher {
	return func(ctx context.Context, boot *bootConn) (bootSession, error) {
		if viaJump {
			return nil, errors.New(boot.messages.ETJumpUnsupported)
		}
		inner := boot.muLockedInner()
		if inner == nil {
			return nil, fmt.Errorf(boot.messages.ETBootstrapFailedFmt, "no SSH connection")
		}
		command, err := etBootstrapCommand()
		if err != nil {
			return nil, err
		}
		result, err := inner.Exec(ctx, command, 64<<10)
		if err != nil {
			return nil, fmt.Errorf(boot.messages.ETBootstrapFailedFmt, err)
		}
		match := etCredentialLine.FindStringSubmatch(string(result.Output))
		if match == nil {
			output := string(result.Output)
			if result.ExitCode == 127 || strings.Contains(output, "not found") {
				return nil, errors.New(boot.messages.ETServerMissing)
			}
			return nil, fmt.Errorf(boot.messages.ETBootstrapFailedFmt, firstLine(output))
		}
		client, err := et.Dial(ctx, et.Config{
			Dial:    dial,
			ID:      match[1],
			Passkey: match[2],
			Size:    et.Size{Cols: boot.cols, Rows: boot.rows},
			Env: []et.Environment{
				{Name: "COLORTERM", Value: "truecolor"},
				{Name: "TERM_PROGRAM", Value: buildinfo.TerminalProgram},
				{Name: "TERM_PROGRAM_VERSION", Value: buildinfo.Version},
				{Name: "FORCE_HYPERLINK", Value: "1"},
			},
			Notify: boot.notify,
		})
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf(boot.messages.ETUnreachableFmt, err)
			}
			return nil, fmt.Errorf(boot.messages.ETBootstrapFailedFmt, err)
		}
		return etSession{client}, nil
	}
}

// etDialer opens the TCP connection to etserver, through the host's outbound
// proxy when it has one.
func etDialer(host Host, proxy *sshconn.Proxy) func(context.Context) (net.Conn, error) {
	port := host.ETPort
	if port == 0 {
		port = defaultETPort
	}
	address := net.JoinHostPort(host.Address, strconv.Itoa(int(port)))
	return func(ctx context.Context) (net.Conn, error) {
		if proxy.Uses(address) {
			return proxy.DialAs(ctx, 10*time.Second, address, host.User)
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", address)
	}
}

// etSession is the Eternal Terminal client as the terminal transport of a
// bootConn.
type etSession struct{ *et.Client }

func (session etSession) shell(size termsize.Size, _ func(), _ i18n.ToolsMessages) Shell {
	shell := &etShell{client: session.Client}
	shell.Resize(size)
	return shell
}

// etShell is the workbench's Shell over an Eternal Terminal client. The
// protocol carries the pixel size beside the grid, and keeps the session across
// address changes by itself, so this is only the byte stream.
type etShell struct{ client *et.Client }

func (shell *etShell) Drain(dst []byte) []byte { return shell.client.Drain(dst) }

func (shell *etShell) WatchOutput(fn func()) { shell.client.WatchOutput(fn) }

func (shell *etShell) Write(p []byte) bool { return shell.client.Write(p) }

func (shell *etShell) Resize(size termsize.Size) {
	shell.client.Resize(et.Size{Cols: size.Cols, Rows: size.Rows, Width: size.PixelWidth, Height: size.PixelHeight})
}

func (shell *etShell) Done() <-chan struct{} { return shell.client.Done() }

func (shell *etShell) Err() error { return shell.client.Err() }

func (shell *etShell) Close() { shell.client.Close() }
