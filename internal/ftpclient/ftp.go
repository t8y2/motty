// Package ftpclient is an FTP client for the file panel: the control
// conversation, passive data connections, explicit FTPS, and the handful of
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
	// TLS says how much encryption the client insists on: an FTPS site saved as
	// secure is never sent its password in the clear, while a plain one takes
	// TLS when the server offers it.
	TLS TLSMode
	// Timeout bounds one command and its reply; zero is the default. A transfer's
	// data connection is not bounded: a gigabyte over a slow link takes the time
	// it takes.
	Timeout time.Duration
	Dialer  Dialer

	// tlsRootCAs is a test seam for loopback FTPS servers; nil uses system roots.
	tlsRootCAs *x509.CertPool
}

const defaultTimeout = 30 * time.Second

// TLSMode is how much encryption an FTP client insists on. FTP grew encryption
// as an afterthought, so a server may offer TLS, refuse it, or offer it only
// after the client asks; the mode says what the client does about it.
type TLSMode uint8

const (
	// TLSOff speaks the plain protocol, as an intranet share does.
	TLSOff TLSMode = iota
	// TLSTry upgrades to explicit FTPS when the server offers AUTH TLS and
	// works in the clear when it does not. A client that says so out loud is
	// what makes this worth having: the panel warns when it ends up in the clear.
	TLSTry
	// TLSRequired refuses a server that will not take AUTH TLS, so a site saved
	// as secure never sends its password in the clear. "Will not" covers both
	// answers: no AUTH TLS in FEAT, and a refusal of the command advertised there.
	TLSRequired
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
	dialCtx context.Context // ponytail: preserve caller-cancel semantics during dial only. Upgrade path: plumb ctx per command.

	mu     sync.Mutex // one command, and one transfer, at a time
	conn   net.Conn
	br     *bufio.Reader
	closed atomic.Bool

	// data is the active transfer data connection, if any. Close() closes it so a
	// blocked transfer unblocks without waiting for the session lock.
	dataMu sync.Mutex
	data   net.Conn

	secure     bool // the control connection is inside TLS
	feat       map[string]bool
	tlsSession tls.ClientSessionCache
}

// ErrNoTime is a server's refusal to say when a name last changed.
var ErrNoTime = errors.New("ftp: no modification time")

// ErrNoTLS says the server will not carry the conversation inside TLS, either
// because it never mentioned AUTH TLS or because it refuses the command it
// advertised. A plain conversation is all that is left, which an optional
// upgrade settles for and a required one reports.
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
	dialDone := make(chan struct{})
	go func() { // ponytail: unblock reads on cancellation during dial. Upgrade path: plumb ctx through command lock.
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-life.Done():
		case <-dialDone:
		}
	}()
	if err := client.login(ctx); err != nil {
		close(dialDone)
		cancel()
		_ = conn.Close()
		return nil, err
	}
	close(dialDone)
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

// login walks the server from its greeting to a usable account.
func (client *Client) login(ctx context.Context) error {
	// The greeting's code decides. A multiline banner (Pure-FTPd's, for one) has
	// its codes stripped from the joined text, so the text alone cannot say 2xx.
	if err := client.conn.SetDeadline(time.Now().Add(client.timeout)); err != nil {
		return err
	}
	if greet, banner, err := client.replyLocked(); err != nil {
		return err
	} else if greet/100 != 2 {
		return fmt.Errorf("ftp: %s", banner)
	}
	client.features()
	if client.config.TLS != TLSOff && client.feat["tls"] {
		if err := client.startTLS(ctx); err != nil {
			// A refusal leaves the plain conversation intact, so an optional
			// upgrade settles for it. A handshake that broke midway is not a
			// refusal and has nothing sound to fall back to.
			if client.config.TLS == TLSRequired || !errors.Is(err, ErrNoTLS) {
				return err
			}
		} else {
			// FEAT is read again inside TLS: a server lists the extensions it
			// supports on the secured conversation, which is not always the same set.
			client.features()
		}
	} else if client.config.TLS == TLSRequired {
		return fmt.Errorf("%w", ErrNoTLS)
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
			return fmt.Errorf("ftp: login: %s", text)
		}
	default:
		return fmt.Errorf("ftp: login: %s", text)
	}
	// A binary stream is the only kind that survives a transfer untouched, and
	// UTF8 is what makes a name read as it was written. Both are requests: a
	// server that refuses them still serves the names it has.
	_, _, _ = client.commandLocked("TYPE I")
	if client.feat["utf8"] {
		_, _, _ = client.commandLocked("UTF8 ON")
	}
	_, err = client.Getwd()
	return err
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
		return fmt.Errorf("%w: %s", ErrNoTLS, text)
	}
	// The 234 goes out in the clear; the conversation is TLS from here on.
	name := client.serverName()
	client.tlsSession = tls.NewLRUClientSessionCache(1)
	secure := tls.Client(client.conn, &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12, ClientSessionCache: client.tlsSession, RootCAs: client.config.tlsRootCAs})
	if err := secure.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("ftp: %w", err)
	}
	client.conn, client.br = secure, bufio.NewReader(secure)
	client.secure = true
	// PBSZ means nothing to TLS and is still required by the RFC; PROT P is what
	// puts the data connections inside TLS as well. A server that refuses PROT P
	// is one whose listings would still travel in the clear, so it is refused.
	_, _, _ = client.commandLocked("PBSZ 0")
	if code, text, err := client.commandLocked("PROT P"); err != nil {
		return err
	} else if code/100 != 2 {
		return fmt.Errorf("ftp: PROT P: %s", text)
	}
	return nil
}

// features reads FEAT, once before TLS and once after, since a server advertises
// AUTH TLS only until the connection becomes TLS.
func (client *Client) features() {
	_, text, err := client.commandLocked("FEAT")
	if err != nil {
		return
	}
	for _, line := range strings.Split(text, "\n") {
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "tls", "auth tls":
			client.feat["tls"] = true
		case "utf8":
			client.feat["utf8"] = true
		case "mlsd":
			client.feat["mlsd"] = true
		case "epsv":
			client.feat["epsv"] = true
		}
	}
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
		_, _, _ = client.replyLocked()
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
	code, text, err := client.replyLocked()
	if client.closed.Load() {
		return code, text, err
	}
	if deadlineErr := client.conn.SetDeadline(time.Now().Add(client.timeout)); deadlineErr != nil && err == nil {
		err = deadlineErr
	}
	return code, text, err
}

// replyLocked reads one reply, which a server may spread over several lines.
func (client *Client) replyLocked() (int, string, error) {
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
		return 0, first, fmt.Errorf("ftp: damaged reply %q", first)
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
		total += len(line) + 2    // CRLF
		if total > maxReplyLine { // ponytail: cap total multiline reply size. Upgrade path: Config limit.
			return code, strings.Join(lines, "\n"), errors.New("ftp: reply too long")
		}
		if strings.HasPrefix(line, fmt.Sprintf("%d ", code)) {
			return code, strings.Join(lines, "\n"), nil
		}
		lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, fmt.Sprintf("%d-", code))))
	}
	return code, strings.Join(lines, "\n"), errors.New("ftp: reply too long")
}

const maxReplyLine = 64 * 1024

func (client *Client) readLine() (string, error) {
	// ponytail: one bounded line; no-deadline + no-newline = hang/allocation. Upgrade path: expose limit in Config.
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
		return text, fmt.Errorf("ftp: %s", text)
	}
	return text, nil
}

// Getwd is the account's current directory, which is where it starts and what a
// bare name is read against.
func (client *Client) Getwd() (string, error) {
	_, text, err := client.command("PWD")
	if err != nil {
		return "", err
	}
	// The name is the quoted part of: 257 "/path" Current directory is "/path".
	if start := strings.IndexByte(text, '"'); start >= 0 {
		if end := strings.IndexByte(text[start+1:], '"'); end >= 0 {
			return strings.ReplaceAll(text[start+1:start+1+end], "\"\"", "\""), nil
		}
	}
	return "", fmt.Errorf("ftp: damaged PWD reply %q", text)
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
		}
	}
	lines, err := client.listTextLocked("LIST " + directory)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, line := range lines {
		if entry, ok := parseListLine(line); ok {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// Stat describes one name, which the panel needs for a path nothing listed.
func (client *Client) Stat(name string) (Entry, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	base := baseName(name)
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
			// Empty successful LIST means an existing empty directory.
			return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
		}
		if len(lines) > 1 {
			return Entry{Name: base, IsDir: true, Mode: 0o755}, nil
		}
		if listed, ok := parseListLine(lines[0]); ok {
			if listed.Name == base {
				if listed.IsDir {
					listed.Name = base
					return listed, nil
				}
				// SIZE failed. Could be a file on a server without SIZE, or a dir
				// containing a same-named child. Prefer dir unless SIZE is clearly
				// unsupported (not a per-path failure).
				var fe *ftpError
				if errors.As(sizeErr, &fe) && (fe.code == 502 || fe.code == 500 || fe.code == 504) {
					listed.Name = base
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
	if isNotFoundFTP(sizeErr) && isNotFoundFTP(listErr) {
		return Entry{}, os.ErrNotExist
	}
	if !isNotFoundFTP(listErr) {
		return Entry{}, listErr
	}
	return Entry{}, sizeErr
}

func (client *Client) sizeLocked(name string) (int64, error) {
	code, text, err := client.commandLocked("SIZE " + name)
	if err != nil {
		return 0, err
	}
	if code != 213 {
		return 0, &ftpError{code: code, text: text}
	}
	return strconv.ParseInt(strings.TrimSpace(text[3:]), 10, 64)
}

// modTimeLocked is MDTM's timestamp, which the RFC defines as UTC.
func (client *Client) modTimeLocked(name string) (time.Time, error) {
	code, text, err := client.commandLocked("MDTM " + name)
	if err != nil || code != 213 {
		return time.Time{}, ErrNoTime
	}
	stamp := strings.TrimSpace(text[3:])
	if len(stamp) < 14 {
		return time.Time{}, ErrNoTime
	}
	parsed, err := time.Parse("20060102150405", stamp[:14])
	if err != nil {
		return time.Time{}, ErrNoTime
	}
	return parsed, nil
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
		return text, fmt.Errorf("ftp: %s", text)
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
	if offset > 0 {
		code, text, err := client.commandLocked(fmt.Sprintf("REST %d", offset))
		if err != nil {
			client.mu.Unlock()
			return nil, err
		}
		if code != 350 {
			client.mu.Unlock()
			return nil, fmt.Errorf("ftp: resume: %s", text)
		}
	}
	stream, err := client.beginLocked("RETR " + name)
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
	stream, err := client.beginLocked(line)
	if err != nil {
		client.mu.Unlock()
		return nil, err
	}
	return stream, nil
}

// beginLocked starts a transfer and gives back the stream that owns the session
// lock it holds.
func (client *Client) beginLocked(line string) (*Stream, error) {
	data, err := client.startLocked(line)
	if err != nil {
		return nil, err
	}
	return &Stream{client: client, conn: data}, nil
}

// startLocked opens the data connection and sends the command that starts a
// transfer. The caller holds the session lock and keeps it until the data
// connection is finished, which is where the server says it is done.
func (client *Client) startLocked(line string) (net.Conn, error) {
	data, err := client.openDataLocked()
	if err != nil {
		return nil, err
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
		return nil, &ftpError{code: code, text: line + ": " + text}
	}
	// RFC 4217 12.7: for passive transfers the TLS handshake on the data
	// connection happens after the command/reply, not before sending the command,
	// otherwise servers that expect the command first deadlock.
	if client.secure && code/100 == 1 {
		secure := tls.Client(data, &tls.Config{ServerName: client.serverName(), MinVersion: tls.VersionTLS12, ClientSessionCache: client.tlsSession, RootCAs: client.config.tlsRootCAs})
		// ponytail: bound a stalled data handshake like a command reply. Upgrade path: expose a transfer handshake timeout in Config.
		_ = data.SetDeadline(time.Now().Add(client.timeout))
		if err := secure.Handshake(); err != nil {
			_ = data.Close()
			client.clearData(data)
			// ponytail: server already sent 150; drain its abort reply so control stays in sync.
			// Upgrade path: make the drain bounded if a server stalls here.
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
		return &immediateConn{Conn: data}, nil
	}
	return data, nil
}

// immediateConn marks a data connection whose transfer command already returned
// a final 2xx reply, so Close must not wait for another completion reply.
type immediateConn struct{ net.Conn }

func (client *Client) clearData(data net.Conn) {
	client.dataMu.Lock()
	if client.data == data {
		client.data = nil
	}
	client.dataMu.Unlock()
}

// finishLocked ends a transfer: the data connection goes, and the server's
// completion reply is read before the caller lets go of the session.
func (client *Client) finishLocked(data net.Conn) (int, string, error) {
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
		err = fmt.Errorf("ftp: %s", text)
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
	host := client.serverName()
	address := ""
	if client.feat["epsv"] {
		if code, text, err := client.commandLocked("EPSV"); err == nil && code == 229 {
			if value, ok := extendedPort(text); ok {
				address = net.JoinHostPort(host, strconv.Itoa(value))
			}
		}
	}
	if address == "" {
		code, text, err := client.commandLocked("PASV")
		if err != nil {
			return nil, err
		}
		if code != 227 {
			return nil, fmt.Errorf("ftp: PASV: %s", text)
		}
		_, port, ok := passiveAddress(text)
		if !ok {
			return nil, fmt.Errorf("ftp: damaged PASV reply %q", text)
		}
		// Use the control connection's host and take only the port from PASV: a
		// server-supplied IP can steer the client to an internal address.
		address = net.JoinHostPort(host, strconv.Itoa(port))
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
	return conn, nil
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
	data, err := client.startLocked(line)
	if err != nil {
		return nil, err
	}
	const maxListing = 32 << 20
	text, readErr := io.ReadAll(io.LimitReader(data, maxListing+1))
	_, _, finishErr := client.finishLocked(data)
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
	for _, text := range lines {
		if entry, kind, ok := parseFactLineRaw(text); ok {
			entries = append(entries, entry)
			kinds = append(kinds, kind)
		}
	}
	if len(entries) == 0 {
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
	mu     sync.Mutex
	done   bool
	moved  int64
}

func (stream *Stream) Read(buffer []byte) (int, error) {
	count, err := stream.conn.Read(buffer)
	stream.mu.Lock()
	stream.moved += int64(count)
	stream.mu.Unlock()
	return count, err
}

func (stream *Stream) Write(buffer []byte) (int, error) {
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
	_, _, err := stream.client.finishLocked(stream.conn)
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
	return client.replyLocked()
}

// ftpError is a server reply that refused a command.
type ftpError struct {
	code int
	text string
}

func (e *ftpError) Error() string { return "ftp: " + e.text }

func isNotFoundFTP(err error) bool {
	var fe *ftpError
	if !errors.As(err, &fe) {
		return false
	}
	// ponytail: 550 is ambiguous (missing vs permission); only treat explicit not-found as missing.
	// Upgrade path: map server-specific codes/messages if a real server needs it.
	switch fe.code {
	case 450, 550, 551:
	default:
		return false
	}
	t := strings.ToLower(fe.text)
	for _, p := range []string{"no such", "not found", "doesn't exist", "does not exist", "cannot find", "can't find", "no file", "not exist"} {
		if strings.Contains(t, p) {
			return true
		}
	}
	return false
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
	return host, numbers[4]<<8 | numbers[5], true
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
	// ponytail: keep cdir for Stat("/")/empty-dir identity; drop pdir and plain dot entries.
	if entry.Name == "" {
		return Entry{}, "", false
	}
	if kind == "pdir" || (kind != "cdir" && (entry.Name == "." || entry.Name == "..")) {
		return Entry{}, "", false
	}
	return entry, kind, true
}

// parseListLine reads one line of a LIST listing: the Unix ls form most servers
// give, and the DOS form a Windows server gives.
func parseListLine(line string) (Entry, bool) {
	line = strings.TrimRight(line, "\r")
	if entry, ok := parseUnixLine(line); ok {
		return entry, true
	}
	return parseDOSLine(line)
}

var listMonths = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// parseUnixLine reads "drwxr-xr-x 3 user group 4096 Jan 02 15:04 name".
func parseUnixLine(line string) (Entry, bool) {
	fields := strings.Fields(line)
	if len(fields) < 9 || len(fields[0]) != 10 {
		return Entry{}, false
	}
	switch fields[0][0] {
	case 'd', 'l', '-', 'f':
	default:
		return Entry{}, false
	}
	size, err := strconv.ParseInt(fields[4], 10, 64)
	if err != nil {
		return Entry{}, false
	}
	entry := Entry{Name: strings.Join(fields[8:], " "), Size: size, Mode: 0o644}
	if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
		return Entry{}, false
	}
	switch fields[0][0] {
	case 'd':
		entry.IsDir = true
	case 'l':
		entry.Link = true
	}
	if mode, ok := parseListMode(fields[0]); ok {
		entry.Mode = mode.Perm()
	} else if entry.IsDir {
		entry.Mode = 0o755
	}
	if at := strings.Index(entry.Name, " -> "); at >= 0 {
		entry.Target = entry.Name[at+4:]
		entry.Name = entry.Name[:at]
		entry.Link = true
	}
	month, known := listMonths[strings.ToLower(fields[5])]
	day, dayErr := strconv.Atoi(fields[6])
	if !known || dayErr != nil || day < 1 || day > 31 {
		return entry, true // a name whose time the server would not say is still a name
	}
	now := time.Now().UTC()
	year := now.Year()
	if clock := strings.IndexByte(fields[7], ':'); clock > 0 {
		hour, minute := 0, 0
		_, _ = fmt.Sscanf(fields[7], "%d:%d", &hour, &minute)
		entry.ModTime = time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
		if entry.ModTime.After(now.Add(48 * time.Hour)) {
			entry.ModTime = entry.ModTime.AddDate(-1, 0, 0)
		}
		return entry, true
	}
	if len(fields[7]) == 4 {
		year, _ = strconv.Atoi(fields[7])
	}
	entry.ModTime = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return entry, true
}

// parseDOSLine reads "11-02-24  04:13PM  140000 name" or its "<DIR>" form.
func parseDOSLine(line string) (Entry, bool) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return Entry{}, false
	}
	date, err := time.Parse("01-02-06", fields[0])
	if err != nil {
		return Entry{}, false
	}
	clock, err := time.Parse("3:04PM", strings.ToUpper(fields[1]))
	if err != nil {
		return Entry{}, false
	}
	entry := Entry{Name: strings.Join(fields[3:], " "), ModTime: date.Add(clock.Sub(epochZero)), Mode: 0o644}
	if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
		return Entry{}, false
	}
	if strings.EqualFold(fields[2], "<DIR>") {
		entry.IsDir, entry.Mode = true, 0o755
		return entry, true
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return Entry{}, false
	}
	entry.Size = size
	return entry, true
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
