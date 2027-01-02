// Package ftpclient is an FTP client for the file panel: the control
// conversation, passive data connections, explicit and implicit FTPS, and the handful of
// commands a browser needs. The tree carries no FTP library, and a client of our
// own is also what lets a transfer follow the host's proxy.
//
// One Client is one control connection, and an FTP server takes one command at a
// time on it. The client's lock therefore covers a whole command and a whole
// transfer: a transfer ends when its stream is closed, which is where the
// server's completion reply is read and the lock is given back.
package ftpclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"motty/internal/charset"
)

// Dialer opens a connection to the server. A host reached through a proxy or a
// jump supplies one, as the Telnet client does; nil dials the address directly.
// The data connections a transfer opens go through it too: an FTP server hands
// back an address the client could not reach on its own, and a passive port is
// nothing but another port on the same server.
type Dialer func(ctx context.Context, address string) (net.Conn, error)

// Config is one FTP account.
type Config struct {
	Address  string // "host:port"
	User     string
	Password string
	TLS      TLSMode
	// Encoding is the character set of the server's file names, one of
	// charset.Encodings; empty or UTF-8 is the default. A legacy encoding asks
	// a server that advertises UTF8 in FEAT to turn UTF-8 off instead of on,
	// leaving its names in the encoding the host was set to.
	Encoding string
	// Timeout bounds each command and idle data I/O. Zero uses the default.
	Timeout time.Duration
	Dialer  Dialer

	// tlsRootCAs is a test seam for loopback FTPS servers; nil uses system roots.
	tlsRootCAs *x509.CertPool
}

const defaultTimeout = 30 * time.Second

// TLSMode selects the control and data channel protection. The zero
// value requires explicit TLS. No mode silently falls back to cleartext.
type TLSMode string

const (
	TLSRequired TLSMode = ""
	TLSImplicit TLSMode = "implicit"
	TLSOff      TLSMode = "plain"
)

// Entry is one listed name. FTP reports no owner and no permission bits beyond
// what MLSD's unix.mode or a LIST line carries.
type Entry struct {
	Name    string
	Size    int64
	ModTime time.Time
	IsDir   bool
	Link    bool // MLSD's type=link: a symbolic link, not a name to open
	Target  string
	// Mode is what the server reported: a LIST line's permission column or
	// MLSD's unix.mode fact. A server that says nothing leaves the readable
	// defaults FTP implies, which is as much as it ever promises.
	Mode os.FileMode
}

// Client is an open FTP session.
type Client struct {
	config  Config
	timeout time.Duration

	ctx     context.Context
	cancel  context.CancelFunc
	dialCtx context.Context

	mu     sync.Mutex // one command, and one transfer, at a time
	conn   net.Conn
	br     *bufio.Reader
	closed atomic.Bool

	// data is the active transfer data connection, if any. Close() closes it so a
	// blocked transfer unblocks without waiting for the session lock.
	dataMu sync.Mutex
	data   net.Conn

	secure             bool // the control connection is inside TLS
	feat               map[string]bool
	noEPSV             bool // PASV connected after a refused EPSV or unusable 229
	listOffsetProbed   bool
	listOffsetValid    bool
	listDirMDTMRefused bool
	listOffset         time.Duration
	now                func() time.Time // nil uses time.Now; overridden in tests
	tlsSession         tls.ClientSessionCache
}

// ErrNoTime is a server's refusal to say when a name last changed.
var ErrNoTime = errors.New("ftp: no modification time")

// errMultilineFileStatus means the complete reply was drained, but RFC 3659
// does not allow a multiline SIZE or MDTM value.
var errMultilineFileStatus = errors.New("ftp: unexpected multiline")

// ErrDirectoryState means a directory probe left the working directory
// uncertain. The session is closed and the error is not about the target.
var ErrDirectoryState = errors.New("ftp: lost working directory during probe")

// ErrLogin identifies an account rejection without inspecting server text.
var ErrLogin = errors.New("ftp: login rejected")

var ErrNoTLS = errors.New("ftp: the server does not offer AUTH TLS")

// Dial opens the account, secures it if asked, and logs in.
func Dial(ctx context.Context, config Config) (*Client, error) {
	if config.Address == "" {
		return nil, errors.New("ftp: no address")
	}
	life, cancel := context.WithCancel(context.Background())
	client := &Client{config: config, timeout: config.Timeout, feat: map[string]bool{}, ctx: life, cancel: cancel, dialCtx: ctx}
	if client.timeout <= 0 {
		client.timeout = defaultTimeout
	}
	conn, err := dial(ctx, config, client.timeout)
	if err != nil {
		cancel()
		return nil, err
	}
	client.conn, client.br = conn, bufio.NewReader(conn)
	// Closing the raw socket interrupts both TLS and line reads. Once
	// stop succeeds, canceling the dial context cannot touch a live session.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = client.login(ctx)
	if !stop() || err != nil {
		cancel()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	client.config.Password = ""
	client.dialCtx = nil
	return client, nil
}

func dial(ctx context.Context, config Config, timeout time.Duration) (net.Conn, error) {
	if config.Dialer != nil {
		return config.Dialer(ctx, config.Address)
	}
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "tcp", config.Address)
}

// dialLocked opens a data connection: the proxy's route when the account has
// one, so a server behind a gateway is reached the same way twice.
func (client *Client) dialLocked(address string) (net.Conn, error) {
	ctx := client.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if client.config.Dialer != nil {
		return client.config.Dialer(ctx, address)
	}
	dialer := net.Dialer{Timeout: client.timeout}
	return dialer.DialContext(ctx, "tcp", address)
}

// filenameEncodingUTF8 reports whether the configured filename encoding uses
// UTF-8, which is also the default when none was chosen.
func filenameEncodingUTF8(name string) bool {
	name = strings.TrimSpace(name)
	return name == "" || name == charset.UTF8
}

func (client *Client) decodeText(raw string) string {
	return charset.DecodeFilename(raw, client.config.Encoding)
}

func (client *Client) replyError(line string, code int, text string) *ftpError {
	return &ftpError{
		code:   code,
		target: client.decodeText(commandTarget(line)),
		text:   client.decodeText(text),
	}
}

// commandTarget extracts the filesystem path argument from an FTP command line
// so echoed targets can be stripped before reply-reason classification.
// Non-path commands (PWD, TYPE, REST, PBSZ, PROT, PASV, ...) return "".
func commandTarget(line string) string {
	verb, rest, ok := strings.Cut(line, " ")
	if !ok || rest == "" {
		return ""
	}
	switch strings.ToUpper(verb) {
	case "CWD", "MKD", "DELE", "RMD", "RNFR", "RNTO",
		"RETR", "STOR", "APPE", "LIST", "MLSD", "MLST", "SIZE", "MDTM":
		return rest
	case "SITE":
		sub, afterSub, ok := strings.Cut(rest, " ")
		if !ok || !strings.EqualFold(sub, "CHMOD") {
			return ""
		}
		_, target, ok := strings.Cut(afterSub, " ")
		if !ok {
			return ""
		}
		return target
	default:
		return ""
	}
}

// login walks the server from its greeting to a usable account.
func (client *Client) login(ctx context.Context) error {
	// The greeting's code decides. A multiline banner (Pure-FTPd's, for one) has
	// its codes stripped from the joined text, so the text alone cannot say 2xx.
	if err := client.conn.SetDeadline(time.Now().Add(client.timeout)); err != nil {
		return err
	}
	if client.config.TLS == TLSImplicit {
		if err := client.secureControl(ctx); err != nil {
			return err
		}
	}
	if greet, banner, err := client.replyLocked(""); err != nil {
		return err
	} else if greet/100 != 2 {
		return fmt.Errorf("ftp: %s", client.decodeText(banner))
	}
	switch client.config.TLS {
	case TLSRequired:
		if err := client.startTLS(ctx); err != nil {
			return err
		}
	case TLSImplicit, TLSOff:
	default:
		return errors.New("ftp: unsupported TLS mode")
	}
	if client.secure {
		for _, line := range []string{"PBSZ 0", "PROT P"} {
			if _, err := client.expectLocked([]int{200}, line); err != nil {
				return err
			}
		}
	}
	user := client.config.User
	if user == "" {
		user = "anonymous"
	}
	password := client.config.Password
	if strings.EqualFold(user, "anonymous") && password == "" {
		password = "anonymous@example.com"
	}
	code, text, err := client.commandLocked("USER " + user)
	if err != nil {
		return err
	}
	switch code {
	case 230: // an account that needs no password
	case 331:
		if code, text, err = client.commandLocked("PASS " + password); err != nil {
			return err
		}
		if code != 230 {
			return loginError(code, client.decodeText(text))
		}
	default:
		return loginError(code, client.decodeText(text))
	}
	if err := client.features(); err != nil {
		return err
	}
	if _, err := client.expectLocked([]int{200}, "TYPE I"); err != nil {
		return err
	}
	if client.feat["utf8"] {
		option := "OPTS UTF8 OFF"
		if filenameEncodingUTF8(client.config.Encoding) {
			option = "OPTS UTF8 ON"
		}
		if _, _, err := client.commandLocked(option); err != nil {
			return err
		}
	}
	_, err = client.Getwd()
	return err
}

func loginError(code int, text string) error {
	if code == 530 || code == 430 {
		return fmt.Errorf("%w: %s", ErrLogin, text)
	}
	return fmt.Errorf("ftp: login: %s", text)
}

// startTLS moves the control connection inside TLS, before any password is sent.
func (client *Client) startTLS(ctx context.Context) error {
	code, text, err := client.commandLocked("AUTH TLS")
	if err != nil {
		return err
	}
	if code != 234 {
		// A server that advertises AUTH TLS in FEAT and then answers the command
		// with a 500 of its own is one that cannot do it after all, and a
		// refusal leaves the control conversation untouched.
		return fmt.Errorf("%w: %s", ErrNoTLS, client.decodeText(text))
	}
	return client.secureControl(ctx)
}
func (client *Client) secureControl(ctx context.Context) error {
	name := client.serverName()
	client.tlsSession = tls.NewLRUClientSessionCache(1)
	secure := tls.Client(client.conn, &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12, ClientSessionCache: client.tlsSession, RootCAs: client.config.tlsRootCAs})
	if err := secure.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("ftp: %w", err)
	}
	client.conn, client.br = secure, bufio.NewReader(secure)
	client.secure = true
	return nil
}

func (client *Client) features() error {
	code, text, err := client.commandLocked("FEAT")
	if err != nil || code != 211 {
		return err
	}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "mlst":
			client.feat["mlst"] = true
			fallthrough
		case "mlsd":
			client.feat["mlsd"] = true
		case "utf8":
			client.feat["utf8"] = true
		case "epsv":
			client.feat["epsv"] = true
		case "mdtm":
			client.feat["mdtm"] = true
		}
	}
	return nil
}

// TLS reports whether the session is encrypted, which is what the panel warns
// about when it is not.
func (client *Client) TLS() bool { return client.secure }

// Done reports whether the session has been closed. A holder that keeps several
// sessions for its own transfers uses it to forget the ones that are gone.
func (client *Client) Done() bool { return client.closed.Load() }

// Close ends the session. It does not wait for an in-flight transfer; closing
// the connections unblocks it so shutdown cannot hang.
func (client *Client) Close() error {
	return client.closeLocked()
}

func (client *Client) closeLocked() error {
	if client.closed.Swap(true) {
		return nil
	}
	if client.cancel != nil {
		client.cancel()
	}
	// Best-effort QUIT when idle (lock free). Do not wait: a stuck transfer holds
	// the lock and closing the conns below unblocks it.
	if client.mu.TryLock() {
		_ = client.conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = client.conn.Write([]byte("QUIT\r\n"))
		client.mu.Unlock()
	}
	// Closing the data connection unblocks a transfer that is stuck reading; the
	// session lock may be held by that transfer, so we must not wait for it.
	client.dataMu.Lock()
	data := client.data
	client.dataMu.Unlock()
	if data != nil {
		_ = data.Close()
	}
	// Close the control connection too; this also unblocks any command/response
	// wait.
	return client.conn.Close()
}

// command sends one line and reads its reply.
func (client *Client) command(line string) (int, string, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.commandLocked(line)
}

func (client *Client) commandLocked(line string) (int, string, error) {
	if client.closed.Load() {
		return 0, "", net.ErrClosed
	}
	if strings.ContainsAny(line, "\r\n\x00") {
		return 0, "", fmt.Errorf("ftp: command contains forbidden control byte")
	}
	if err := client.conn.SetDeadline(time.Now().Add(client.timeout)); err != nil {
		return 0, "", err
	}
	if _, err := client.conn.Write([]byte(line + "\r\n")); err != nil {
		return 0, "", err
	}
	verb, _, _ := strings.Cut(line, " ")
	code, text, err := client.replyLocked(verb)
	if client.closed.Load() {
		return code, text, err
	}
	if deadlineErr := client.conn.SetDeadline(time.Now().Add(client.timeout)); deadlineErr != nil && err == nil {
		err = deadlineErr
	}
	return code, text, err
}

// replyLocked reads one reply, which a server may spread over several lines.
func (client *Client) replyLocked(verb string) (int, string, error) {
	if err := client.ctx.Err(); err != nil {
		return 0, "", err
	}
	if client.dialCtx != nil {
		if err := client.dialCtx.Err(); err != nil {
			return 0, "", err
		}
	}
	first, err := client.readLine()
	if err != nil {
		return 0, "", err
	}
	if len(first) < 3 || first[0] < '1' || first[0] > '5' || first[1] < '0' || first[1] > '9' || first[2] < '0' || first[2] > '9' {
		return 0, first, fmt.Errorf("ftp: damaged reply %q", client.decodeText(first))
	}
	code, _ := strconv.Atoi(first[:3])
	if len(first) == 3 || first[3] != '-' {
		return code, first, nil
	}
	// A multiline reply ends at the line that repeats the code and a space.
	lines := []string{strings.TrimSpace(first[4:])}
	total := len(first) + 2
	for len(lines) < 1000 {
		line, err := client.readLine()
		if err != nil {
			return code, strings.Join(lines, "\n"), err
		}
		total += len(line) + 2 // CRLF
		if total > maxReplyLine {
			return code, strings.Join(lines, "\n"), errors.New("ftp: reply too long")
		}
		if strings.HasPrefix(line, fmt.Sprintf("%d ", code)) {
			// RFC 3659 requires single-line SIZE and MDTM results. Drain the
			// entire reply before rejecting it to keep the next command aligned.
			if code == 213 && (verb == "SIZE" || verb == "MDTM") {
				return code, "", fmt.Errorf("%w %s reply", errMultilineFileStatus, verb)
			}

			return code, strings.Join(lines, "\n"), nil
		}
		lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, fmt.Sprintf("%d-", code))))
	}
	return code, strings.Join(lines, "\n"), errors.New("ftp: reply too long")
}

const maxReplyLine = 64 * 1024

func (client *Client) readLine() (string, error) {

	var line []byte
	for {
		b, err := client.br.ReadByte()
		if err != nil {
			if cerr := client.ctx.Err(); cerr != nil {
				return "", cerr
			}
			if client.dialCtx != nil {
				if cerr := client.dialCtx.Err(); cerr != nil {
					return "", cerr
				}
			}
			return "", err
		}
		line = append(line, b)
		if len(line) > maxReplyLine {
			return "", errors.New("ftp: reply line too long")
		}
		if b == '\n' {
			return strings.TrimRight(string(line), "\r\n"), nil
		}
	}
}

// expect runs one command and turns any other code into an error.
func (client *Client) expect(want []int, line string) (string, error) {
	code, text, err := client.command(line)
	if err != nil {
		return "", err
	}
	if !slices.Contains(want, code) {
		return text, client.replyError(line, code, text)
	}
	return text, nil
}

// Getwd is the account's current directory, which is where it starts and what a
// bare name is read against.
func (client *Client) Getwd() (string, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.getwdLocked()
}

func (client *Client) getwdLocked() (string, error) {
	text, err := client.expectLocked([]int{257}, "PWD")
	if err != nil {
		return "", err
	}
	// The name is the quoted part of: 257 "/path" Current directory is "/path".
	if _, tail, ok := strings.Cut(text, "\""); ok {
		for i := 0; i < len(tail); i++ {
			if tail[i] != '"' {
				continue
			}
			if i+1 < len(tail) && tail[i+1] == '"' {
				i++
				continue
			}
			return strings.ReplaceAll(tail[:i], "\"\"", "\""), nil
		}
	}
	return "", fmt.Errorf("ftp: damaged PWD reply %q", client.decodeText(text))
}

// probeDirLocked confirms whether name is an existing directory when LIST
// returned an empty 2xx listing, because servers such as vsftpd answer LIST on
// missing paths with 226 instead of 550. The session's previous directory is
// restored whenever CWD succeeds.
func (client *Client) probeDirLocked(name string, sizeErr error) error {
	prev, err := client.getwdLocked()
	if err != nil {
		return err
	}
	if prev == "" {
		return errors.New("ftp: cannot probe directory without a working directory")
	}
	code, text, err := client.commandLocked("CWD " + name)
	if err == nil && code != 250 {
		return emptyListError(sizeErr, client.replyError("CWD "+name, code, text))
	}
	if err == nil && prev != name {
		_, err = client.expectLocked([]int{250}, "CWD "+prev)
	}
	if err != nil {
		// A lost CWD reply may also mean the change already took effect.
		// Never run another relative command in an unknown directory.
		_ = client.closeLocked()
		return fmt.Errorf("%w: %w", ErrDirectoryState, err)
	}
	return nil
}

// An empty LIST alone proves nothing. Accept explicit missing-path replies
// and vsftpd's specific pair of generic failures, but not an arbitrary 550.
// A server without SIZE can only supply the CWD half of this evidence.
func emptyListError(sizeErr error, cwd *ftpError) error {
	if cwd.code != 550 || (!isNotFoundFTP(cwd) && !strings.EqualFold(cwd.text, "550 Failed to change directory.")) {
		return cwd
	}
	var size *ftpError
	if !errors.As(sizeErr, &size) || IsPermissionError(sizeErr) {
		return sizeErr
	}
	switch size.code {
	case 500, 502, 504: // SIZE unsupported
		return os.ErrNotExist
	}
	if isNotFoundFTP(sizeErr) || size.code == 550 && strings.EqualFold(size.text, "550 Could not get file size.") {
		return os.ErrNotExist
	}
	return sizeErr
}

// Chdir moves the session's own directory, which is how a server that dislikes
// an argument to LIST is still read.
func (client *Client) Chdir(directory string) error {
	_, err := client.expect([]int{250}, "CWD "+directory)
	return err
}

// ReadDir lists a directory. MLSD gives exact names, sizes and times; a server
// without it answers with LIST, whose format is whatever the server chose.
func (client *Client) ReadDir(directory string) ([]Entry, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.feat["mlsd"] {
		if entries, kinds, err := client.listFactsLockedRaw("MLSD " + directory); err == nil {
			out := make([]Entry, 0, len(entries))
			for i, entry := range entries {
				if kinds[i] == "cdir" || kinds[i] == "pdir" {
					continue
				}
				out = append(out, entry)
			}
			return out, nil
		} else {
			var reply *ftpError
			if errors.As(err, &reply) && isUnsupportedFTPCode(reply.code) {
				client.feat["mlsd"] = false
			}
			if !errors.Is(err, ErrNoTime) && (!errors.As(err, &reply) || reply.code/100 != 5) {
				return nil, err
			}
		}
	}
	lines, err := client.listTextLocked("LIST " + directory)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(lines))
	metas := make([]listMeta, 0, len(lines))
	now := client.nowUTC()
	for _, line := range lines {
		if entry, meta, ok := parseListLineRaw(line, now); ok {
			entries = append(entries, entry)
			metas = append(metas, meta)
		}
	}
	if err := client.resolveListOffsetLocked(directory, entries, metas); err != nil {
		return nil, err
	}
	for i := range entries {
		client.applyListOffset(&entries[i], metas[i])
	}
	return entries, nil
}

// Stat describes one name, which the panel needs for a path nothing listed.
func (client *Client) Stat(name string) (Entry, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	base := baseName(name)
	// MLST describes the named object, even for an empty directory. A failed
	// SIZE can mean a directory, insufficient permissions or a missing path.
	if client.feat["mlst"] {
		code, text, err := client.commandLocked("MLST " + name)
		if err != nil {
			return Entry{}, err
		}
		switch code {
		case 250:
			for _, line := range strings.Split(text, "\n") {
				if entry, kind, ok := parseFactLineRaw(strings.TrimSpace(line)); ok && kind != "" {
					entry.Name = base
					return entry, nil
				}
			}
		case 500, 501, 502, 504:
			client.feat["mlst"] = false
		default:
			failure := client.replyError("MLST "+name, code, text)
			if isNotFoundFTP(failure) {
				return Entry{}, os.ErrNotExist
			}
			return Entry{}, failure
		}
	}
	if client.feat["mlsd"] {
		if entries, kinds, err := client.listFactsLockedRaw("MLSD " + name); err == nil {
			// MLSD on a file returns that file's facts; MLSD on a directory returns
			// its children (and usually cdir/pdir markers). Only cdir identifies the
			// target directory itself; never match a child by name (a dir may contain
			// a same-named child).
			for i, entry := range entries {
				if kinds[i] == "cdir" {
					entry.Name = base
					return entry, nil
				}
			}
			if len(entries) > 0 {
				// No cdir: this is a directory listing (children) or an ambiguous
				// single-entry response. Don't guess from a same-named child; fall
				// through to SIZE/MDTM/LIST to disambiguate file-vs-directory.
				if !(len(entries) == 1 && (base == "" || entries[0].Name == base || entries[0].Name == name)) {
					return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
				}
				// Single self-named entry, no cdir: ambiguous (file stat or one-child
				// dir listing). Fall through.
			}
		} else {
			var reply *ftpError
			if errors.As(err, &reply) && isUnsupportedFTPCode(reply.code) {
				client.feat["mlsd"] = false
			}
		}
	}
	entry := Entry{Name: base}
	size, sizeErr := client.sizeLocked(name)
	if sizeErr == nil {
		entry.Size = size
		entry.ModTime, _ = client.modTimeLocked(name)
		return entry, nil
	}
	// A directory answers neither SIZE nor MDTM on many servers, so the last
	// reading of the name is a listing of it: a file lists itself, a directory
	// lists what it holds.
	lines, listErr := client.listTextLocked("LIST " + name)
	if listErr == nil {
		if len(lines) == 0 {
			// Servers such as vsftpd answer LIST on a missing path with an
			// empty 226 listing instead of 550, so confirm with CWD.
			if err := client.probeDirLocked(name, sizeErr); err != nil {
				return Entry{}, err
			}
			return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
		}
		if len(lines) > 1 {
			return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
		}
		if listed, meta, ok := parseListLineRaw(lines[0], client.nowUTC()); ok {
			if listed.Name == base {
				if listed.IsDir {
					listed.Name = base
					if !listed.Link && meta.hasClock {
						if err := client.resolveListOffsetForStatLocked(name, base, listed.ModTime, !meta.isDOS, true); err != nil {
							return Entry{}, err
						}
					}
					client.applyListOffset(&listed, meta)
					return listed, nil
				}
				// SIZE failed. Could be a file on a server without SIZE, or a dir
				// containing a same-named child. Prefer dir unless SIZE is clearly
				// unsupported (not a per-path failure).
				var fe *ftpError
				if errors.As(sizeErr, &fe) && (fe.code == 502 || fe.code == 500 || fe.code == 504) {
					listed.Name = base
					if !listed.Link && meta.hasClock {
						if err := client.resolveListOffsetForStatLocked(name, base, listed.ModTime, !meta.isDOS, false); err != nil {
							return Entry{}, err
						}
					}
					client.applyListOffset(&listed, meta)
					return listed, nil
				}
				return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
			}
			// A single entry whose name is not the queried name means we listed the
			// directory's contents (the entry is a child), so the target is a dir.
			return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
		}
		// Unparseable single line but LIST succeeded: target exists.
		return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
	}
	var reply *ftpError
	if isNotFoundFTP(listErr) && errors.As(sizeErr, &reply) && (isNotFoundFTP(sizeErr) || reply.code == 500 || reply.code == 502 || reply.code == 504 || reply.code == 550 && strings.Contains(strings.ToLower(reply.text), "not retrievable")) {
		return Entry{}, os.ErrNotExist
	}
	if !isNotFoundFTP(listErr) {
		return Entry{}, listErr
	}
	return Entry{}, sizeErr
}

// RFC 3659 file status replies begin with a three-digit code and a space.
func fileStatusValue(text string) string {
	value, ok := strings.CutPrefix(text, "213 ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

func (client *Client) sizeLocked(name string) (int64, error) {
	code, text, err := client.commandLocked("SIZE " + name)
	if err != nil {
		return 0, err
	}
	if code != 213 {
		return 0, client.replyError("SIZE "+name, code, text)
	}
	return strconv.ParseInt(fileStatusValue(text), 10, 64)
}

// modTimeRawLocked returns MDTM's UTC timestamp and the reply code (0 on a
// transport error) so callers can distinguish unsupported MDTM from per-file errors.
func (client *Client) modTimeRawLocked(name string) (time.Time, int, error) {
	code, text, err := client.commandLocked("MDTM " + name)
	if err != nil {
		if code == 213 && errors.Is(err, errMultilineFileStatus) {
			return time.Time{}, code, ErrNoTime
		}
		return time.Time{}, 0, err
	}
	if code != 213 {
		return time.Time{}, code, client.replyError("MDTM "+name, code, text)
	}
	stamp := fileStatusValue(text)
	if len(stamp) < 14 {
		return time.Time{}, code, ErrNoTime
	}
	parsed, err := time.Parse("20060102150405", stamp[:14])
	if err != nil {
		return time.Time{}, code, ErrNoTime
	}
	return parsed, code, nil
}

// modTimeLocked is MDTM's timestamp, which the RFC defines as UTC.
func (client *Client) modTimeLocked(name string) (time.Time, error) {
	parsed, _, err := client.modTimeRawLocked(name)
	if err != nil {
		return time.Time{}, ErrNoTime
	}
	return parsed, nil
}

func (client *Client) nowUTC() time.Time {
	if client.now != nil {
		return client.now().UTC()
	}
	return time.Now().UTC()
}

func (client *Client) resolveListOffsetLocked(directory string, entries []Entry, metas []listMeta) error {
	if client.listOffsetProbed || !client.feat["mdtm"] {
		return nil
	}
	// Prefer regular files first since many servers refuse MDTM on directories.
	done, err := client.probeListOffsetPassLocked(directory, entries, metas, false)
	if err != nil || done {
		return err
	}
	if !client.listOffsetProbed && !client.listDirMDTMRefused {
		_, err = client.probeListOffsetPassLocked(directory, entries, metas, true)
		return err
	}
	return nil
}

func (client *Client) probeListOffsetPassLocked(directory string, entries []Entry, metas []listMeta, dirsOnly bool) (bool, error) {
	attempts := 0
	for i, entry := range entries {
		if entry.IsDir != dirsOnly || entry.Link || entry.ModTime.IsZero() || !metas[i].hasClock || strings.ContainsAny(entry.Name, "/\\\r\n\x00") {
			continue
		}
		attempts++
		mdtm, code, err := client.modTimeRawLocked(joinFTPPath(directory, entry.Name))
		if err != nil {
			if code == 0 {
				// Retire the control connection so a delayed reply cannot desync
				// the next command on this session.
				_ = client.closeLocked()
				return true, err
			}
			if isUnsupportedFTPCode(code) {
				client.feat["mdtm"] = false
				client.listOffsetProbed = true
				return true, nil
			}
			if attempts >= 3 {
				if dirsOnly {
					client.listDirMDTMRefused = true
				} else {
					client.listOffsetProbed = true
				}
				return true, nil
			}
			continue
		}
		if offset, ok := computeListOffsetForEntry(entry.ModTime, mdtm, !metas[i].isDOS); ok {
			client.listOffset = offset
			client.listOffsetValid = true
			client.listOffsetProbed = true
			return true, nil
		}
		if attempts >= 3 {
			if dirsOnly {
				client.listDirMDTMRefused = true
			} else {
				client.listOffsetProbed = true
			}
			return true, nil
		}
	}
	if dirsOnly && attempts > 0 {
		// Keep listOffsetProbed false when only directory probes were refused so a
		// later listing with regular files can still resolve the offset.
		client.listDirMDTMRefused = true
	}
	return false, nil
}

func (client *Client) resolveListOffsetForStatLocked(fullPath, base string, listTime time.Time, allowYearRollover, isDir bool) error {
	if client.listOffsetProbed || !client.feat["mdtm"] || listTime.IsZero() {
		return nil
	}
	if isDir && client.listDirMDTMRefused {
		return nil
	}
	if base == "" || base == "." || base == ".." || strings.ContainsAny(fullPath, "\r\n\x00") {
		return nil
	}
	// LIST on a directory returns its sole child when that child shares the
	// directory's basename. Confirm no same-named child exists before comparing
	// the LIST timestamp with MDTM(fullPath).
	child := joinFTPPath(fullPath, base)
	_, childCode, childErr := client.modTimeRawLocked(child)
	if childErr == nil {
		return nil
	}
	if childCode == 0 {
		_ = client.closeLocked()
		return childErr
	}
	if isUnsupportedFTPCode(childCode) {
		client.feat["mdtm"] = false
		client.listOffsetProbed = true
		return nil
	}
	if !isNotFoundFTP(childErr) {
		return nil
	}
	return client.resolveListOffsetForPathLocked(fullPath, listTime, allowYearRollover, isDir)
}

func (client *Client) resolveListOffsetForPathLocked(fullPath string, listTime time.Time, allowYearRollover, isDir bool) error {
	if client.listOffsetProbed || !client.feat["mdtm"] || listTime.IsZero() {
		return nil
	}
	if isDir && client.listDirMDTMRefused {
		return nil
	}
	mdtm, code, err := client.modTimeRawLocked(fullPath)
	if err != nil {
		if code == 0 {
			_ = client.closeLocked()
			return err
		}
		if isUnsupportedFTPCode(code) {
			client.feat["mdtm"] = false
			client.listOffsetProbed = true
		} else if isDir {
			client.listDirMDTMRefused = true
		}
		return nil
	}
	if offset, ok := computeListOffsetForEntry(listTime, mdtm, allowYearRollover); ok {
		client.listOffset = offset
		client.listOffsetValid = true
		client.listOffsetProbed = true
	} else if isDir {
		client.listDirMDTMRefused = true
	}
	return nil
}

func (client *Client) applyListOffset(entry *Entry, meta listMeta) {
	if entry.ModTime.IsZero() {
		return
	}
	if client.listOffsetValid {
		t := entry.ModTime
		if meta.hasClock && !meta.isDOS {
			serverNow := client.nowUTC().Add(client.listOffset)
			t = time.Date(serverNow.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
			if t.After(serverNow.Add(48 * time.Hour)) {
				t = t.AddDate(-1, 0, 0)
			}
		}
		entry.ModTime = t.Add(-client.listOffset)
		return
	}
	if meta.isDOS {
		t := entry.ModTime
		entry.ModTime = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local)
	}
}

// computeListOffsetForEntry checks the parsed LIST time and, for yearless Unix
// entries across New Year on servers ahead of UTC, also checks +1 year.
func computeListOffsetForEntry(listTime, mdtm time.Time, allowYearRollover bool) (time.Duration, bool) {
	if offset, ok := computeListOffset(listTime, mdtm); ok {
		return offset, true
	}
	if allowYearRollover && listTime.Month() == time.January && listTime.Day() <= 3 &&
		mdtm.Month() == time.December && mdtm.Day() >= 30 && listTime.Year() == mdtm.Year() {
		return computeListOffset(listTime.AddDate(1, 0, 0), mdtm)
	}
	return 0, false
}

// computeListOffset derives how far ahead of UTC a LIST wall-clock timestamp is
// relative to RFC 3659's UTC MDTM timestamp. Real UTC offsets are multiples of
// 15 minutes within [-12h, +14h].
func computeListOffset(listTime, mdtm time.Time) (time.Duration, bool) {
	diff := listTime.Sub(mdtm.Truncate(time.Minute))
	const quarterHour = 15 * time.Minute
	rounded := diff.Round(quarterHour)
	if rounded < -12*time.Hour || rounded > 14*time.Hour {
		return 0, false
	}
	delta := diff - rounded
	if delta < 0 {
		delta = -delta
	}
	if delta > 2*time.Minute {
		return 0, false
	}
	return rounded, true
}

func joinFTPPath(directory, name string) string {
	if directory == "" || directory == "." {
		return name
	}
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// Mkdir makes one directory; the panel creates a chain one name at a time.
func (client *Client) Mkdir(directory string) error {
	_, err := client.expect([]int{257, 250}, "MKD "+directory)
	return err
}

// Remove deletes a file.
func (client *Client) Remove(name string) error {
	_, err := client.expect([]int{250}, "DELE "+name)
	return err
}

// RemoveDirectory deletes a directory, which FTP allows only when it is empty.
func (client *Client) RemoveDirectory(name string) error {
	_, err := client.expect([]int{250}, "RMD "+name)
	return err
}

// Rename moves a name. FTP's rename replaces whatever was there.
func (client *Client) Rename(oldPath, newPath string) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if _, err := client.expectLocked([]int{350}, "RNFR "+oldPath); err != nil {
		return err
	}
	_, err := client.expectLocked([]int{250}, "RNTO "+newPath)
	return err
}

func (client *Client) expectLocked(want []int, line string) (string, error) {
	code, text, err := client.commandLocked(line)
	if err != nil {
		return "", err
	}
	if !slices.Contains(want, code) {
		return text, client.replyError(line, code, text)
	}
	return text, nil
}

// Chmod asks the server to set a mode. It is a SITE extension; a server without
// it says so, and that refusal is the answer the panel shows.
func (client *Client) Chmod(name string, mode uint32) error {
	_, err := client.expect([]int{200, 250}, fmt.Sprintf("SITE CHMOD %04o %s", mode&0o7777, name))
	return err
}

// Create makes an empty file, so a new document has a name before it holds
// anything.
func (client *Client) Create(name string) error {
	stream, err := client.OpenWrite(name, false)
	if err != nil {
		return err
	}
	return stream.Close()
}

// OpenRead streams a file, starting at offset when the transfer is a resume.
// The returned stream holds the session until it is closed.
func (client *Client) OpenRead(name string, offset int64) (io.ReadCloser, error) {
	client.mu.Lock()
	stream, err := client.beginLocked("RETR "+name, offset)
	if err != nil {
		client.mu.Unlock()
		return nil, err
	}
	return stream, nil
}

// OpenWrite streams a file, adding to it when append is set.
func (client *Client) OpenWrite(name string, appendMode bool) (io.WriteCloser, error) {
	client.mu.Lock()
	line := "STOR " + name
	if appendMode {
		line = "APPE " + name
	}
	stream, err := client.beginLocked(line, 0)
	if err != nil {
		client.mu.Unlock()
		return nil, err
	}
	return stream, nil
}

// beginLocked starts a transfer and gives back the stream that owns the session
// lock it holds.
func (client *Client) beginLocked(line string, offset int64) (*Stream, error) {
	data, err := client.startLocked(line, offset)
	if err != nil {
		return nil, err
	}
	return &Stream{client: client, conn: data, line: line}, nil
}

// startLocked opens the data connection and sends the command that starts a
// transfer. The caller holds the session lock and keeps it until the data
// connection is finished, which is where the server says it is done.
//
// An offset above 0 goes out as REST after the data connection is open: RFC 959
// 4.1.3 wants the transfer command to follow it immediately, and a connection
// that fails first then leaves no offset for the next transfer.
func (client *Client) startLocked(line string, offset int64) (net.Conn, error) {
	data, err := client.openDataLocked()
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		code, text, err := client.commandLocked(fmt.Sprintf("REST %d", offset))
		if err == nil && code != 350 {
			fe := client.replyError("", code, text)
			fe.prefix = "resume"
			err = fe
		}
		if err != nil {
			_ = data.Close()
			client.clearData(data)
			return nil, err
		}
	}
	code, text, err := client.commandLocked(line)
	if err != nil {
		_ = data.Close()
		client.clearData(data)
		return nil, err
	}
	// A transfer answers 1xx as it starts. A 2xx straight away is a server with
	// nothing to send, which an empty data connection then reads as done.
	if code/100 != 1 && code != 226 && code != 250 {
		_ = data.Close()
		client.clearData(data)
		fe := client.replyError(line, code, text)
		fe.prefix = client.decodeText(line)
		return nil, fe
	}
	// RFC 4217 12.7: for passive transfers the TLS handshake on the data
	// connection happens after the command/reply, not before sending the command,
	// otherwise servers that expect the command first deadlock.
	if client.secure && code/100 == 1 {
		secure := tls.Client(data, &tls.Config{ServerName: client.serverName(), MinVersion: tls.VersionTLS12, ClientSessionCache: client.tlsSession, RootCAs: client.config.tlsRootCAs})

		_ = data.SetDeadline(time.Now().Add(client.timeout))
		if err := secure.Handshake(); err != nil {
			_ = data.Close()
			client.clearData(data)

			_, _, _ = client.replyLockedAfterTransfer()
			return nil, fmt.Errorf("ftp: data connection: %w", err)
		}
		client.dataMu.Lock()
		client.data = secure
		closed := client.closed.Load()
		client.dataMu.Unlock()
		if closed {
			_ = secure.Close()
			client.clearData(secure)
			_, _, _ = client.replyLockedAfterTransfer()
			return nil, net.ErrClosed
		}
		data = secure
		_ = data.SetDeadline(time.Time{})
	}
	// An immediate 2xx means the transfer is already complete; no completion
	// reply will follow, so Close must not wait for one.
	if code == 226 || code == 250 {
		_ = data.Close()
		return &immediateConn{Conn: data}, nil
	}
	return data, nil
}

// immediateConn marks a data connection whose transfer command already returned
// a final 2xx reply, so Close must not wait for another completion reply.
type immediateConn struct{ net.Conn }

func (*immediateConn) Read([]byte) (int, error)  { return 0, io.EOF }
func (*immediateConn) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (*immediateConn) Close() error              { return nil }

func (client *Client) clearData(data net.Conn) {
	client.dataMu.Lock()
	if client.data == data {
		client.data = nil
	}
	client.dataMu.Unlock()
}

// finishLocked ends a transfer: the data connection goes, and the server's
// completion reply is read before the caller lets go of the session.
func (client *Client) finishLocked(data net.Conn, line string) (int, string, error) {
	_, immediate := data.(*immediateConn)
	err := data.Close()
	if err != nil && isBenignTLSClose(err) {
		err = nil
	}
	client.dataMu.Lock()
	if client.data == data {
		client.data = nil
	} else if ic, ok := data.(*immediateConn); ok && client.data == ic.Conn {
		client.data = nil
	}
	client.dataMu.Unlock()
	if immediate {
		return 226, "", err
	}
	code, text, replyErr := client.replyLockedAfterTransfer()
	if err == nil {
		err = replyErr
	}
	if err == nil && code != 0 && code/100 != 2 {
		err = client.replyError(line, code, text)
	}
	return code, text, err
}

// isBenignTLSClose reports a TLS close_notify write that failed because the peer
// already closed the connection after the transfer payload was fully exchanged.
func isBenignTLSClose(err error) bool {
	return err != nil && strings.Contains(err.Error(), "closeNotify alert (but connection was closed anyway)")
}

// openDataLocked asks for a passive port and dials it, through the same route
// the control connection took.
func (client *Client) openDataLocked() (net.Conn, error) {
	dialHost := client.dataHost()
	address := ""
	rememberPASV := client.noEPSV
	if !rememberPASV && (client.feat["epsv"] || strings.Contains(client.serverName(), ":") || strings.Contains(dialHost, ":")) {
		if code, text, err := client.commandLocked("EPSV"); err == nil {
			if code == 229 {
				if value, ok := extendedPort(text); ok {
					address = net.JoinHostPort(dialHost, strconv.Itoa(value))
				} else {
					rememberPASV = true
				}
			} else if code/100 == 5 {
				rememberPASV = true
			}
		}
	}
	if address == "" {
		// A refusal, malformed reply or unreachable PASV port must leave
		// EPSV available on the next transfer, even after a cached fallback.
		client.noEPSV = false
		code, text, err := client.commandLocked("PASV")
		if err != nil {
			return nil, err
		}
		if code != 227 {
			return nil, fmt.Errorf("ftp: PASV: %s", client.decodeText(text))
		}
		_, port, ok := passiveAddress(text)
		if !ok {
			return nil, fmt.Errorf("ftp: damaged PASV reply %q", client.decodeText(text))
		}
		// Use the control connection's host and take only the port from PASV: a
		// server-supplied IP can steer the client to an internal address.
		address = net.JoinHostPort(dialHost, strconv.Itoa(port))
	}
	conn, err := client.dialLocked(address)
	if err != nil {
		return nil, err
	}
	client.dataMu.Lock()
	client.data = conn
	closed := client.closed.Load()
	client.dataMu.Unlock()
	if closed {
		_ = conn.Close()
		client.clearData(conn)
		return nil, net.ErrClosed
	}
	client.noEPSV = rememberPASV
	return conn, nil
}

// dataHost returns the host used to dial passive data ports. Direct connections
// reuse the control socket's resolved peer IP to avoid per-listing DNS lookups
// and dual-stack fallback delays; custom/proxied dialers keep the configured
// hostname.
func (client *Client) dataHost() string {
	if client.config.Dialer == nil && client.conn != nil {
		if addr, ok := client.conn.RemoteAddr().(*net.TCPAddr); ok && addr.IP != nil {
			if addr.Zone != "" {
				return addr.IP.String() + "%" + addr.Zone
			}
			return addr.IP.String()
		}
	}
	return client.serverName()
}

func isUnsupportedFTPCode(code int) bool {
	return code == 500 || code == 501 || code == 502 || code == 504
}

// serverName is the configured host name, used for TLS certificate validation
// and as the fallback host for passive data connections.
func (client *Client) serverName() string {
	host, _, err := net.SplitHostPort(client.config.Address)
	if err != nil {
		return client.config.Address
	}
	return strings.Trim(host, "[]")
}

// listTextLocked runs a command whose data is text and returns its lines.
func (client *Client) listTextLocked(line string) ([]string, error) {
	data, err := client.startLocked(line, 0)
	if err != nil {
		return nil, err
	}
	_ = data.SetReadDeadline(time.Now().Add(client.timeout))
	const maxListing = 32 << 20
	text, readErr := io.ReadAll(io.LimitReader(data, maxListing+1))
	_, _, finishErr := client.finishLocked(data, line)
	if readErr != nil {
		return nil, readErr
	}
	if finishErr != nil {
		return nil, finishErr
	}
	if len(text) > maxListing {
		return nil, fmt.Errorf("ftp: listing exceeds %d bytes", maxListing)
	}
	if len(text) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimRight(string(text), "\r\n"), "\n"), nil
}

func (client *Client) listFactsLocked(line string) ([]Entry, error) {
	entries, _, err := client.listFactsLockedRaw(line)
	return entries, err
}

func (client *Client) listFactsLockedRaw(line string) ([]Entry, []string, error) {
	lines, err := client.listTextLocked(line)
	if err != nil {
		return nil, nil, err
	}
	var entries []Entry
	var kinds []string
	sawPdir, malformed := false, false
	for _, text := range lines {
		if entry, kind, ok := parseFactLineRaw(text); ok {
			entries = append(entries, entry)
			kinds = append(kinds, kind)
		} else if kind == "pdir" {
			sawPdir = true
		} else if strings.TrimRight(text, "\r") != "" {
			malformed = true
		}
	}
	// A parent marker alone describes an empty directory. If there were
	// unrecognized rows too, let LIST recover any children we missed.
	if len(entries) == 0 && len(lines) > 0 && (!sawPdir || malformed) {
		return nil, nil, ErrNoTime
	}
	return entries, kinds, nil
}

// Stream is one FTP transfer. Reading or writing moves the file's bytes; closing
// waits for the server to say the transfer is done and frees the session, whose
// lock it holds from the moment the transfer started.
type Stream struct {
	client *Client
	conn   net.Conn
	line   string
	mu     sync.Mutex
	done   bool
	moved  int64
}

func (stream *Stream) Read(buffer []byte) (int, error) {
	_ = stream.conn.SetReadDeadline(time.Now().Add(stream.client.timeout))
	count, err := stream.conn.Read(buffer)
	stream.mu.Lock()
	stream.moved += int64(count)
	stream.mu.Unlock()
	return count, err
}

func (stream *Stream) Write(buffer []byte) (int, error) {
	_ = stream.conn.SetWriteDeadline(time.Now().Add(stream.client.timeout))
	count, err := stream.conn.Write(buffer)
	stream.mu.Lock()
	stream.moved += int64(count)
	stream.mu.Unlock()
	return count, err
}

// Moved is how many bytes have passed, which is what a stalled transfer has.
func (stream *Stream) Moved() int64 {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	return stream.moved
}

func (stream *Stream) Close() error {
	stream.mu.Lock()
	if stream.done {
		stream.mu.Unlock()
		return nil
	}
	stream.done = true
	stream.mu.Unlock()

	// The completion reply belongs to the transfer, so it is read before the
	// session is handed back. A missing/failed completion reply means the server
	// did not confirm the transfer.
	_, _, err := stream.client.finishLocked(stream.conn, stream.line)
	stream.client.mu.Unlock()
	return err
}

// replyLockedAfterTransfer reads the reply that ended a transfer. A missing or
// broken completion reply means the server did not confirm the transfer, so the
// caller must not treat it as success.
func (client *Client) replyLockedAfterTransfer() (int, string, error) {
	if client.closed.Load() {
		return 0, "", net.ErrClosed
	}
	_ = client.conn.SetDeadline(time.Now().Add(client.timeout))
	return client.replyLocked("")
}

// ftpError is a server reply that refused a command.
// prefix is display-only (such as the FTP command line or "resume") and is
// never inspected by error classifiers. target is the decoded filesystem path
// argument supplied by the client so echoed paths are excluded from matching.
type ftpError struct {
	code   int
	prefix string
	target string
	text   string
}

func (e *ftpError) Error() string {
	if e.prefix != "" {
		return "ftp: " + e.prefix + ": " + e.text
	}
	return "ftp: " + e.text
}

// ftpErrorReason extracts the lowercase server reply reason from err,
// excluding display prefixes, leading 3-digit reply codes, quoted filenames,
// and unquoted echoed target prefixes such as ProFTPD's "<target>: <reason>".
func ftpErrorReason(err error) (string, bool) {
	var fe *ftpError
	if errors.As(err, &fe) {
		return replyReason(fe.text, fe.target)
	}
	return replyReason(strings.TrimPrefix(err.Error(), "ftp: "), "")
}

func replyReason(text, target string) (string, bool) {
	reason := strings.TrimSpace(text)
	if len(reason) >= 3 && reason[0] >= '1' && reason[0] <= '5' && reason[1] >= '0' && reason[1] <= '9' && reason[2] >= '0' && reason[2] <= '9' {
		if len(reason) == 3 {
			return "", true
		}
		if reason[3] == ' ' || reason[3] == '-' {
			reason = strings.TrimSpace(reason[4:])
		}
	}
	if target != "" {
		reason = stripEchoedTargetPrefix(reason, target)
	}
	reason, complete := stripQuotedReplyText(reason)
	return strings.ToLower(reason), complete
}

func stripEchoedTargetPrefix(reason, target string) string {
	if strings.HasPrefix(reason, target+": ") {
		return strings.TrimSpace(reason[len(target)+2:])
	}
	if base := baseName(target); base != "" && strings.HasPrefix(reason, base+": ") {
		return strings.TrimSpace(reason[len(base)+2:])
	}
	// Handle chroot-prefixed replies such as "/chroot/dir/file: No such file"
	// without stripping across an earlier real reason delimiter (": ").
	if strings.HasPrefix(reason, "/") && strings.HasPrefix(target, "/") {
		needle := target + ": "
		if idx := strings.Index(reason, needle); idx > 0 && !strings.Contains(reason[:idx], ": ") {
			return strings.TrimSpace(reason[idx+len(needle):])
		}
	}
	return reason
}

// stripQuotedReplyText removes quoted segments, replacing each with a space
// so adjacent characters cannot form a keyword. Repeated quotes inside a span
// escape the quote. An unterminated span leaves only the reason before it.
func stripQuotedReplyText(text string) (string, bool) {
	if !strings.ContainsAny(text, "\"'") {
		return text, true
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		quote := text[i]
		// An apostrophe inside an English word belongs to the reason.
		singleQuote := quote == '\'' && (i == 0 || !asciiLetter(text[i-1]))
		if quote != '"' && !singleQuote {
			b.WriteByte(text[i])
			i++
			continue
		}
		end := i + 1
		for end < len(text) {
			if text[end] != quote {
				end++
				continue
			}
			if end+1 == len(text) || text[end+1] != quote {
				break
			}
			end += 2
		}
		if end == len(text) {
			return b.String(), false
		}
		b.WriteByte(' ')
		i = end + 1
	}
	return b.String(), true
}

func asciiLetter(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// isFTPReplyError reports whether err carries an FTP server reply rather than
// a transport, DNS, TLS, or local error.
func isFTPReplyError(err error) bool {
	if err == nil {
		return false
	}
	var fe *ftpError
	return errors.As(err, &fe) || strings.HasPrefix(err.Error(), "ftp: ")
}

// IsPermissionError recognizes access refusals before either the protocol
// or file backend interprets other words in the reply as a missing path.
func IsPermissionError(err error) bool {
	if !isFTPReplyError(err) {
		return false
	}
	reason, _ := ftpErrorReason(err)
	return isPermissionReason(reason)
}

func isPermissionReason(text string) bool {
	return strings.Contains(text, "permission") || strings.Contains(text, "denied") ||
		strings.Contains(text, "not allowed") || strings.Contains(text, "read-only") ||
		strings.Contains(text, "read only") || strings.Contains(text, "forbidden") ||
		strings.Contains(text, "拒绝访问") || strings.Contains(text, "没有权限") ||
		strings.Contains(text, "无权限") || strings.Contains(text, "权限不足") ||
		strings.Contains(text, "禁止访问") || strings.Contains(text, "只读")
}

// IsNotFoundError reports whether err is a server reply explicitly indicating
// a missing file or directory (never a permission refusal or transport error).
func IsNotFoundError(err error) bool {
	if !isFTPReplyError(err) {
		return false
	}
	var fe *ftpError
	if errors.As(err, &fe) {
		switch fe.code {
		case 450, 550, 551, 553:
		default:
			return false
		}
	}
	reason, complete := ftpErrorReason(err)
	return complete && !isPermissionReason(reason) && isNotFoundReason(reason)
}

func isNotFoundReason(reason string) bool {
	for _, p := range []string{
		"no such file", "no such directory", "no such path", "not found", "doesn't exist", "does not exist",
		"cannot find", "can't find", "nothing to",
		"can't check for file existence", "cannot check for file existence",
		"no file", "not exist",
		"找不到文件", "找不到指定的文件", "找不到路径", "找不到目录",
		"文件不存在", "目录不存在", "路径不存在", "没有那个文件", "没有此文件",
		"未找到文件", "未找到目录", "未找到路径", "文件未找到", "目录未找到", "路径未找到",
	} {
		if strings.Contains(reason, p) {
			return true
		}
	}
	return false
}

// IsExistError reports whether err is a server reply explicitly indicating
// that the target already exists (never a permission refusal, quota error, or
// transport error).
func IsExistError(err error) bool {
	if !isFTPReplyError(err) {
		return false
	}
	var fe *ftpError
	if errors.As(err, &fe) {
		switch fe.code {
		case 521, 550, 553:
		default:
			return false
		}
	}
	reason, complete := ftpErrorReason(err)
	return complete && !isPermissionReason(reason) && (strings.Contains(reason, "exists") || strings.Contains(reason, "already"))
}

func isNotFoundFTP(err error) bool {
	var fe *ftpError
	if !errors.As(err, &fe) {
		return false
	}
	return IsNotFoundError(err)
}

// passiveAddress reads the address and port out of a PASV reply. An empty
// address means the server named none the client can use.
func passiveAddress(text string) (string, int, bool) {
	open := strings.IndexByte(text, '(')
	closing := strings.LastIndexByte(text, ')')
	if open < 0 || closing < open {
		return "", 0, false
	}
	parts := strings.Split(text[open+1:closing], ",")
	if len(parts) != 6 {
		return "", 0, false
	}
	numbers := make([]int, 6)
	for index, part := range parts {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value < 0 || value > 255 {
			return "", 0, false
		}
		numbers[index] = value
	}
	host := net.IPv4(byte(numbers[0]), byte(numbers[1]), byte(numbers[2]), byte(numbers[3])).String()
	port := numbers[4]<<8 | numbers[5]
	return host, port, port != 0
}

// extendedPort reads the port out of an EPSV reply, which arrives as "(|||port|)".
func extendedPort(text string) (int, bool) {
	open := strings.IndexByte(text, '(')
	closing := strings.LastIndexByte(text, ')')
	if open < 0 || closing < open {
		return 0, false
	}
	fields := strings.Split(text[open+1:closing], "|")
	if len(fields) != 5 {
		return 0, false
	}
	port, err := strconv.Atoi(fields[3])
	return port, err == nil && port > 0 && port <= 65535
}

func baseName(name string) string {
	name = strings.TrimRight(name, "/")
	if at := strings.LastIndexByte(name, '/'); at >= 0 {
		return name[at+1:]
	}
	return name
}

// parseFactLine reads one MLSD entry: its facts, a space, then its name.
func parseFactLine(line string) (Entry, bool) {
	entry, _, ok := parseFactLineRaw(line)
	return entry, ok
}

func parseFactLineRaw(line string) (Entry, string, bool) {
	line = strings.TrimRight(line, "\r")
	sep := strings.Index(line, " ")
	if sep < 0 {
		return Entry{}, "", false
	}
	entry := Entry{Name: line[sep+1:], Mode: 0o644}
	kind := ""
	for _, fact := range strings.Split(line[:sep], ";") {
		key, value, found := strings.Cut(fact, "=")
		if !found {
			continue
		}
		switch strings.ToLower(key) {
		case "type":
			kind = strings.ToLower(value)
			switch kind {
			case "dir", "cdir", "pdir":
				entry.IsDir, entry.Mode = true, 0o755
			case "link", "slink":
				entry.Link = true
			}
		case "size":
			entry.Size, _ = strconv.ParseInt(value, 10, 64)
		case "modify":
			if len(value) >= 14 {
				if stamp, err := time.Parse("20060102150405", value[:14]); err == nil {
					entry.ModTime = stamp
				}
			}
		case "unix.link":
			entry.Target = value
		case "unix.mode":
			if mode, err := strconv.ParseUint(value, 8, 32); err == nil {
				entry.Mode = os.FileMode(mode).Perm()
			}
		}
	}

	if entry.Name == "" {
		return Entry{}, "", false
	}
	if kind == "pdir" {
		// Preserve the marker for listing validation without exposing a child.
		return Entry{}, kind, false
	}
	if kind != "cdir" && (entry.Name == "." || entry.Name == "..") {
		return Entry{}, "", false
	}
	return entry, kind, true
}

type listMeta struct {
	hasClock bool
	isDOS    bool
}

// parseListLine reads one line of a LIST listing: the Unix ls form most servers
// give, and the DOS form a Windows server gives.
func parseListLine(line string) (Entry, bool) {
	entry, _, ok := parseListLineRaw(line, time.Now().UTC())
	return entry, ok
}

func parseListLineRaw(line string, now time.Time) (Entry, listMeta, bool) {
	line = strings.TrimRight(line, "\r")
	if entry, meta, ok := parseUnixLine(line, now); ok {
		return entry, meta, true
	}
	return parseDOSLine(line)
}

var listMonths = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// parseUnixLine reads "drwxr-xr-x 3 user group 4096 Jan 02 15:04 name".
func parseUnixLine(line string, now time.Time) (Entry, listMeta, bool) {
	fields := strings.Fields(line)
	if len(fields) < 9 {
		return Entry{}, listMeta{}, false
	}
	// ls adds an eleventh character to a file with an ACL (+), an SELinux
	// context (.) or extended attributes (@).
	mode := fields[0]
	if len(mode) == 11 && strings.IndexByte("+.@", mode[10]) >= 0 {
		mode = mode[:10]
	}
	if len(mode) != 10 {
		return Entry{}, listMeta{}, false
	}
	switch fields[0][0] {
	case 'd', 'l', '-', 'f':
	default:
		return Entry{}, listMeta{}, false
	}
	size, err := strconv.ParseInt(fields[4], 10, 64)
	if err != nil {
		return Entry{}, listMeta{}, false
	}
	entry := Entry{Name: textAfterFields(line, 8), Size: size, Mode: 0o644}
	if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
		return Entry{}, listMeta{}, false
	}
	switch fields[0][0] {
	case 'd':
		entry.IsDir = true
	case 'l':
		entry.Link = true
	}
	if perm, ok := parseListMode(mode); ok {
		entry.Mode = perm.Perm()
	} else if entry.IsDir {
		entry.Mode = 0o755
	}
	// Only a link's line names a target; a file's own name may hold an arrow.
	if at := strings.Index(entry.Name, " -> "); at >= 0 && entry.Link {
		entry.Target = entry.Name[at+4:]
		entry.Name = entry.Name[:at]
	}
	month, known := listMonths[strings.ToLower(fields[5])]
	day, dayErr := strconv.Atoi(fields[6])
	if !known || dayErr != nil || day < 1 || day > 31 {
		return entry, listMeta{}, true // a name whose time the server would not say is still a name
	}
	now = now.UTC()
	year := now.Year()
	if clock := strings.IndexByte(fields[7], ':'); clock > 0 {
		hour, minute := 0, 0
		_, _ = fmt.Sscanf(fields[7], "%d:%d", &hour, &minute)
		entry.ModTime = time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
		if entry.ModTime.After(now.Add(48 * time.Hour)) {
			entry.ModTime = entry.ModTime.AddDate(-1, 0, 0)
		}
		return entry, listMeta{hasClock: true}, true
	}
	if len(fields[7]) == 4 {
		year, _ = strconv.Atoi(fields[7])
	}
	entry.ModTime = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return entry, listMeta{}, true
}

// textAfterFields is what follows the first count columns of a LIST line: the
// name, with the spaces in it as the server sent them. A server knows a file by
// its exact name, so a run of spaces, or a wide one (U+3000), must stay.
func textAfterFields(line string, count int) string {
	for range count {
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		end := strings.IndexFunc(line, unicode.IsSpace)
		if end < 0 {
			return ""
		}
		line = line[end:]
	}
	return strings.TrimLeft(line, " \t")
}

// parseDOSLine reads "11-02-24  04:13PM  140000 name" or its "<DIR>" form.
func parseDOSLine(line string) (Entry, listMeta, bool) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return Entry{}, listMeta{}, false
	}
	date, err := time.Parse("01-02-06", fields[0])
	if err != nil { // IIS has a setting for four-digit years
		date, err = time.Parse("01-02-2006", fields[0])
	}
	if err != nil {
		return Entry{}, listMeta{}, false
	}
	clock, err := time.Parse("3:04PM", strings.ToUpper(fields[1]))
	if err != nil {
		return Entry{}, listMeta{}, false
	}
	entry := Entry{Name: textAfterFields(line, 3), ModTime: date.Add(clock.Sub(epochZero)), Mode: 0o644}
	if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
		return Entry{}, listMeta{}, false
	}
	if strings.EqualFold(fields[2], "<DIR>") {
		entry.IsDir, entry.Mode = true, 0o755
		return entry, listMeta{hasClock: true, isDOS: true}, true
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return Entry{}, listMeta{}, false
	}
	entry.Size = size
	return entry, listMeta{hasClock: true, isDOS: true}, true
}

// epochZero is the moment a time parsed with no date fields stands at.
var epochZero = time.Date(0, time.January, 1, 0, 0, 0, 0, time.UTC)

// parseListMode reads the ten-character type and permission column of an ls
// listing, which is the closest an FTP server comes to reporting a mode.
func parseListMode(text string) (os.FileMode, bool) {
	if len(text) != 10 {
		return 0, false
	}
	var mode os.FileMode
	switch text[0] {
	case '-', 'f':
	case 'd':
		mode |= os.ModeDir
	case 'l':
		mode |= os.ModeSymlink
	default:
		return 0, false
	}
	for index, char := range text[1:10] {
		bit := os.FileMode(0o400 >> index)
		switch char {
		case 'r', 'w', 'x':
			mode |= bit
		case 's':
			mode |= bit | os.ModeSetuid
		case 't':
			mode |= bit | os.ModeSticky
		case '-', 'S', 'T':
		default:
			return 0, false
		}
	}
	return mode, true
}
