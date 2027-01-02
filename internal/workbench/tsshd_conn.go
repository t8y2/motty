package workbench

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/buildinfo"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/termoutput"
	"motty/internal/termsize"
	"motty/internal/tsshd"
)

// A tsshd host is an SSH host whose interactive shells, remote commands, SFTP
// subsystems and TCP port forwards run over a roaming tsshd QUIC connection.
// The SSH connection authenticates the user and starts tsshd on the remote
// host; once tsshd prints its port and credentials and the QUIC connection is
// up, the bootstrap SSH connection is closed.

const (
	tsshdMaxOutputBacklog = 1 << 20
	tsshdMaxInputBacklog  = 4 << 20
)

type tsshdTransport struct {
	host     Host
	proxy    *sshconn.Proxy
	viaJump  bool
	messages i18n.ToolsMessages
	timeout  time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	mu            sync.Mutex
	refs          int
	notifiers     map[uint64]func()
	nextNotifyID  uint64
	status        sshconn.Status
	inner         Connection
	client        *tsshd.Client
	bootstrapping bool
}

// tsshdConn is one tab's handle onto a tsshdTransport. Multiple tabs sharing a
// host share the same underlying multiplexed tsshd.Client until the last handle
// is cancelled.
type tsshdConn struct {
	transport *tsshdTransport
	notifyID  uint64
	released  atomic.Bool
}

func (state *State) newTsshdConn(session *Session, host Host, config sshconn.Config, viaJump bool) *tsshdConn {
	ctx, cancel := context.WithCancel(context.Background())
	timeout := state.connectionTimeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	t := &tsshdTransport{
		host:      host,
		proxy:     state.proxyForHost(host),
		viaJump:   viaJump,
		messages:  state.messages.Tools,
		timeout:   timeout,
		ctx:       ctx,
		cancel:    cancel,
		refs:      1,
		notifiers: make(map[uint64]func()),
		status:    sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting},
	}
	t.nextNotifyID++
	notifyID := t.nextNotifyID
	if fn := state.notifyFor(session); fn != nil {
		t.notifiers[notifyID] = fn
	}
	if state.options.Dial != nil {
		t.inner = state.options.Dial(config)
	}
	if t.inner == nil {
		t.status.Phase = sshconn.PhaseFailed
		t.status.Err = fmt.Errorf(state.messages.Tools.TsshdBootstrapFailedFmt, "no SSH connection")
	}
	return &tsshdConn{transport: t, notifyID: notifyID}
}

func (t *tsshdTransport) notifyAll() {
	t.mu.Lock()
	fns := make([]func(), 0, len(t.notifiers))
	for _, fn := range t.notifiers {
		if fn != nil {
			fns = append(fns, fn)
		}
	}
	t.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (t *tsshdTransport) muLockedInner() Connection {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.inner
}

func (t *tsshdTransport) liveClient() (*tsshd.Client, error) {
	t.mu.Lock()
	client := t.client
	t.mu.Unlock()
	if client == nil {
		return nil, errors.New("tsshd: not connected")
	}
	return client, nil
}

func (t *tsshdTransport) Status() sshconn.Status {
	t.mu.Lock()
	if t.inner == nil || t.status.Phase == sshconn.PhaseConnected ||
		t.status.Phase == sshconn.PhaseFailed || t.status.Phase == sshconn.PhaseClosed {
		status := t.status
		t.mu.Unlock()
		return status
	}
	if t.bootstrapping {
		inner := t.inner
		t.mu.Unlock()
		latest := inner.Status()
		t.mu.Lock()
		if t.status.Phase == sshconn.PhaseConnecting &&
			(latest.System != t.status.System || latest.SystemProvisional != t.status.SystemProvisional) {
			t.status.System, t.status.SystemProvisional = latest.System, latest.SystemProvisional
			t.status.Version++
		}
		status := t.status
		t.mu.Unlock()
		return status
	}
	inner := t.inner
	t.mu.Unlock()

	status := inner.Status()
	switch status.Phase {
	case sshconn.PhaseConnected:
		start := false
		t.mu.Lock()
		if !t.bootstrapping {
			start = true
			t.bootstrapping = true
			t.status = status
			t.status.Version++
			t.status.Phase = sshconn.PhaseConnecting
			t.status.Err = nil
			t.status.Method = "tsshd"
			t.status.ServerVersion = ""
		}
		result := t.status
		t.mu.Unlock()
		if start {
			go t.bootstrap()
		}
		return result
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		t.mu.Lock()
		t.status = status
		t.mu.Unlock()
		return status
	default:
		return status
	}
}

func (t *tsshdTransport) bootstrap() {
	ctx, cancel := context.WithTimeout(t.ctx, t.timeout)
	defer cancel()

	client, serverVer, err := t.launch(ctx)
	if err != nil {
		t.fail(err)
		return
	}
	if t.ctx.Err() != nil {
		_ = client.Close()
		return
	}

	t.mu.Lock()
	t.client = client
	if t.inner != nil {
		latest := t.inner.Status()
		t.status.System, t.status.SystemProvisional = latest.System, latest.SystemProvisional
	}
	t.status.Version++
	t.status.Phase = sshconn.PhaseConnected
	t.status.Method = "tsshd"
	t.status.Err = nil
	if serverVer != "" {
		t.status.ServerVersion = "tsshd " + serverVer
	} else {
		t.status.ServerVersion = ""
	}
	t.mu.Unlock()
	t.notifyAll()

	if inner := t.muLockedInner(); inner != nil {
		inner.Cancel()
	}
	go t.watch(client)
}

func (t *tsshdTransport) launch(ctx context.Context) (*tsshd.Client, string, error) {
	if browserPlatform() {
		return nil, "", errors.New(t.messages.TsshdUnsupported)
	}
	if t.viaJump {
		return nil, "", errors.New(t.messages.TsshdJumpUnsupported)
	}
	inner := t.muLockedInner()
	if inner == nil {
		return nil, "", fmt.Errorf(t.messages.TsshdBootstrapFailedFmt, "no SSH connection")
	}

	// Outbound HTTP/SOCKS5 proxies carry TCP streams; ask tsshd for --tcp
	// framing whenever the host's proxy applies to this address.
	probeAddr := net.JoinHostPort(t.host.Address, strconv.Itoa(int(port22(t.host.Port))))
	useTCP := t.proxy != nil && t.proxy.Uses(probeAddr)
	isWindows := inner.Status().System == sshconn.SystemWindows

	command := tsshd.BuildCommand(tsshd.CommandOptions{
		Port:           t.host.TsshdPort,
		TCP:            useTCP,
		ConnectTimeout: t.timeout,
		Windows:        isWindows,
	})
	result, err := inner.Exec(ctx, command, 64<<10)
	if err != nil {
		return nil, "", fmt.Errorf(t.messages.TsshdBootstrapFailedFmt, err)
	}

	output := string(result.Output)
	info, parseErr := tsshd.ParseServerInfo(output)
	if parseErr != nil {
		lower := strings.ToLower(output)
		if result.ExitCode == 127 || strings.Contains(lower, "not found") || strings.Contains(lower, "not recognized") {
			return nil, "", errors.New(t.messages.TsshdServerMissing)
		}
		return nil, "", fmt.Errorf(t.messages.TsshdBootstrapFailedFmt, firstLine(output))
	}

	tsshdAddr := net.JoinHostPort(t.host.Address, strconv.Itoa(info.Port))
	var dialTCP func(context.Context, string, string) (net.Conn, error)
	if useTCP && t.proxy != nil {
		dialTCP = func(dialCtx context.Context, _ string, addr string) (net.Conn, error) {
			return t.proxy.DialAs(dialCtx, 10*time.Second, addr, t.host.User)
		}
	}

	client, err := tsshd.Dial(ctx, tsshd.Config{
		Address:        tsshdAddr,
		ServerInfo:     info,
		DialTCP:        dialTCP,
		ConnectTimeout: t.timeout,
		Notify:         t.notifyAll,
	})
	if err != nil {
		if errors.Is(err, tsshd.ErrUnsupported) {
			return nil, "", errors.New(t.messages.TsshdUnsupported)
		}
		var netErr net.Error
		if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", fmt.Errorf(t.messages.TsshdUnreachableFmt, err)
		}
		return nil, "", fmt.Errorf(t.messages.TsshdBootstrapFailedFmt, err)
	}
	return client, info.ServerVer, nil
}

func (t *tsshdTransport) watch(client *tsshd.Client) {
	select {
	case <-client.Done():
	case <-t.ctx.Done():
		return
	}
	t.mu.Lock()
	if t.status.Phase != sshconn.PhaseClosed {
		t.status.Version++
		t.status.Phase = sshconn.PhaseClosed
		t.status.Err = client.Err()
	}
	t.mu.Unlock()
	t.notifyAll()
}

func (t *tsshdTransport) fail(err error) {
	if t.ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	t.status.Version++
	t.status.Phase = sshconn.PhaseFailed
	t.status.Err = err
	t.status.ServerVersion = ""
	t.mu.Unlock()
	if inner := t.muLockedInner(); inner != nil {
		inner.Cancel()
	}
	t.notifyAll()
}

func (c *tsshdConn) Status() sshconn.Status { return c.transport.Status() }

func (c *tsshdConn) TrustHostKey(save bool) {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.TrustHostKey(save)
	}
}
func (c *tsshdConn) RejectHostKey() {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.RejectHostKey()
	}
}
func (c *tsshdConn) SubmitPassword(password string) {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.SubmitPassword(password)
	}
}
func (c *tsshdConn) SubmitAnswers(answers []string) {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.SubmitAnswers(answers)
	}
}
func (c *tsshdConn) SubmitKeyPassphrase(passphrase string) {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.SubmitKeyPassphrase(passphrase)
	}
}
func (c *tsshdConn) SkipIdentity() {
	if inner := c.transport.muLockedInner(); inner != nil {
		inner.SkipIdentity()
	}
}

func (c *tsshdConn) Cancel() {
	if !c.released.CompareAndSwap(false, true) {
		return
	}
	t := c.transport
	t.mu.Lock()
	delete(t.notifiers, c.notifyID)
	t.refs--
	last := t.refs <= 0
	var client *tsshd.Client
	var inner Connection
	if last {
		client, inner = t.client, t.inner
		t.client = nil
		if t.status.Phase != sshconn.PhaseClosed {
			t.status.Version++
			t.status.Phase = sshconn.PhaseClosed
		}
	}
	t.mu.Unlock()
	if !last {
		return
	}
	t.cancel()
	if client != nil {
		_ = client.Close()
	}
	if inner != nil {
		inner.Cancel()
	}
}

func (c *tsshdConn) Share(notify func()) (Connection, error) {
	t := c.transport
	t.mu.Lock()
	if t.refs <= 0 || t.client == nil || t.status.Phase != sshconn.PhaseConnected {
		t.mu.Unlock()
		return nil, sshconn.ErrNotShareable
	}
	t.refs++
	t.nextNotifyID++
	id := t.nextNotifyID
	if notify != nil {
		t.notifiers[id] = notify
	}
	t.mu.Unlock()
	return &tsshdConn{transport: t, notifyID: id}, nil
}

func (c *tsshdConn) ContainerTransport() any { return c.transport }
func (c *tsshdConn) opensShellSlowly() bool  { return true }

func (c *tsshdConn) Ping(context.Context) (time.Duration, error) {
	client, err := c.transport.liveClient()
	if err != nil {
		return 0, err
	}
	if client.Lost() {
		return 0, errors.New("tsshd: connection lost")
	}
	return client.RTT(), nil
}

func (c *tsshdConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c.transport.ctx, c.transport.timeout)
	defer cancel()

	sess, err := client.OpenSession(ctx)
	if err != nil {
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}

	termName := config.Term
	if termName == "" {
		termName = "xterm-256color"
	}
	cols, rows := config.Cols, config.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	sess.Setenv("COLORTERM", "truecolor")
	sess.Setenv("TERM_PROGRAM", buildinfo.TerminalProgram)
	sess.Setenv("TERM_PROGRAM_VERSION", buildinfo.Version)
	sess.Setenv("FORCE_HYPERLINK", "1")
	for k, v := range config.SetEnv {
		sess.Setenv(k, v)
	}
	sess.RequestPty(termName, rows, cols)

	if config.Command != "" {
		err = sess.Start(config.Command)
	} else {
		err = sess.Shell()
	}
	if err != nil {
		_ = sess.Close()
		return nil, err
	}

	notify := config.Notify
	if notify == nil {
		notify = c.transport.notifyAll
	}
	return newTsshdShell(client, sess, stdin, stdout, notify), nil
}

func (c *tsshdConn) OpenSFTP() (sftpclient.Remote, error) {
	return c.OpenSFTPContext(context.Background())
}

func (c *tsshdConn) OpenSFTPContext(ctx context.Context) (sftpclient.Remote, error) {
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, cancel := context.WithTimeout(ctx, c.transport.timeout)
	defer cancel()

	sess, err := client.OpenSession(openCtx)
	if err != nil {
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	remote, err := sftpclient.OpenPipe(openCtx, stdout, stdin, func() {
		_ = sess.Close()
	})
	if err != nil {
		return nil, err
	}
	return sftpclient.WithLiveness(remote, func() bool {
		select {
		case <-client.Done():
			return false
		default:
			return true
		}
	}), nil
}

func (c *tsshdConn) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	return client.DialContext(ctx, network, addr)
}

func (c *tsshdConn) DialShellContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return c.DialContext(ctx, network, addr)
}

func (c *tsshdConn) Listen(network, addr string) (net.Listener, error) {
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	return client.Listen(network, addr)
}

func (c *tsshdConn) ListenContext(ctx context.Context, network, addr string, check func(net.Listener) error) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	type result struct {
		ln  net.Listener
		err error
	}
	ch := make(chan result, 1)
	go func() {
		ln, err := client.Listen(network, addr)
		if err == nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			} else if check != nil {
				err = check(ln)
			}
		}
		if err != nil && ln != nil {
			_ = ln.Close()
			ln = nil
		}
		ch <- result{ln, err}
	}()
	select {
	case res := <-ch:
		return res.ln, res.err
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.ln != nil {
				_ = res.ln.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

func (c *tsshdConn) RunCommand(ctx context.Context, command string, maxOutputBytes int) ([]byte, error) {
	if maxOutputBytes <= 0 {
		return nil, errors.New("tsshd: command output limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := c.transport.liveClient()
	if err != nil {
		return nil, err
	}
	sess, err := client.OpenSession(ctx)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := sess.Start(command); err != nil {
		return nil, err
	}
	data, exceeded, readErr := readBounded(stdout, maxOutputBytes)
	waitErr := sess.Wait()
	if exceeded {
		return data, fmt.Errorf("%w: limit %d bytes", sshconn.ErrCommandOutputTooLarge, maxOutputBytes)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if readErr != nil {
		return data, readErr
	}
	if waitErr != nil {
		return data, waitErr
	}
	if code := sess.ExitCode(); code != 0 {
		return data, fmt.Errorf("tsshd: command exited with status %d", code)
	}
	return data, nil
}

func (c *tsshdConn) Exec(ctx context.Context, command string, maxOutputBytes int) (sshconn.ExecResult, error) {
	if maxOutputBytes <= 0 {
		return sshconn.ExecResult{}, errors.New("tsshd: command output limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return sshconn.ExecResult{}, err
	}
	client, err := c.transport.liveClient()
	if err != nil {
		return sshconn.ExecResult{}, err
	}
	sess, err := client.OpenSession(ctx)
	if err != nil {
		return sshconn.ExecResult{}, err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return sshconn.ExecResult{}, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return sshconn.ExecResult{}, err
	}
	if err := sess.Start(command); err != nil {
		return sshconn.ExecResult{}, err
	}

	var (
		mu        sync.Mutex
		combined  bytes.Buffer
		stdoutBuf bytes.Buffer
		stderrBuf bytes.Buffer
		truncated bool
	)
	capture := func(r io.Reader, target *bytes.Buffer) {
		buf := make([]byte, 16*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				mu.Lock()
				rem := maxOutputBytes - combined.Len()
				if rem > 0 {
					take := min(n, rem)
					combined.Write(buf[:take])
					target.Write(buf[:take])
					if take < n {
						truncated = true
					}
				} else {
					truncated = true
				}
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); capture(stdout, &stdoutBuf) }()
	go func() { defer wg.Done(); capture(stderr, &stderrBuf) }()
	waitErr := sess.Wait()
	wg.Wait()

	result := sshconn.ExecResult{
		Output:    combined.Bytes(),
		Stdout:    stdoutBuf.Bytes(),
		Stderr:    stderrBuf.Bytes(),
		Truncated: truncated,
		ExitCode:  sess.ExitCode(),
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if waitErr != nil {
		return result, waitErr
	}
	return result, nil
}

func (c *tsshdConn) StreamCommand(ctx context.Context, command string, maxLineBytes int, line func([]byte) bool) error {
	if maxLineBytes <= 0 {
		return errors.New("tsshd: stream line limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	client, err := c.transport.liveClient()
	if err != nil {
		return err
	}
	sess, err := client.OpenSession(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(command); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, min(maxLineBytes, 64<<10)), maxLineBytes)
	for scanner.Scan() {
		if !line(bytes.Clone(scanner.Bytes())) {
			_ = sess.Close()
			return nil
		}
	}
	scanErr := scanner.Err()
	waitErr := sess.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanErr != nil {
		return scanErr
	}
	return waitErr
}

func readBounded(r io.Reader, limit int) ([]byte, bool, error) {
	var out bytes.Buffer
	exceeded := false
	buf := make([]byte, 16*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			rem := limit - out.Len()
			if rem > 0 {
				take := min(n, rem)
				out.Write(buf[:take])
				if take < n {
					exceeded = true
				}
			} else {
				exceeded = true
			}
		}
		if err == io.EOF {
			return out.Bytes(), exceeded, nil
		}
		if err != nil {
			return out.Bytes(), exceeded, err
		}
	}
}

// tsshdShell adapts a *tsshd.Session to the workbench Shell interface so
// Write, Resize and Drain never block the window thread.
type tsshdShell struct {
	client *tsshd.Client
	sess   *tsshd.Session
	stdin  io.WriteCloser
	stdout io.Reader
	notify func()
	watch  atomic.Pointer[func()]

	outMu   sync.Mutex
	outCond *sync.Cond
	output  []byte
	closed  bool

	inMu     sync.Mutex
	inCond   *sync.Cond
	input    [][]byte
	inBytes  int
	inClosed bool

	resizeCh chan termsize.Size

	done   chan struct{}
	errMu  sync.Mutex
	endErr error
}

func newTsshdShell(client *tsshd.Client, sess *tsshd.Session, stdin io.WriteCloser, stdout io.Reader, notify func()) *tsshdShell {
	sh := &tsshdShell{
		client:   client,
		sess:     sess,
		stdin:    stdin,
		stdout:   stdout,
		notify:   notify,
		resizeCh: make(chan termsize.Size, 1),
		done:     make(chan struct{}),
	}
	sh.outCond = sync.NewCond(&sh.outMu)
	sh.inCond = sync.NewCond(&sh.inMu)

	go sh.pumpInput()
	go sh.pumpResize()
	go sh.pumpOutput()
	return sh
}

func (sh *tsshdShell) notifyOwner() {
	if watch := sh.watch.Load(); watch != nil && *watch != nil {
		(*watch)()
		return
	}
	if sh.notify != nil {
		sh.notify()
	}
}

func (sh *tsshdShell) pumpOutput() {
	defer func() {
		waitErr := sh.sess.Wait()
		if errors.Is(waitErr, tsshd.ErrClosed) {
			waitErr = nil
		}
		sh.errMu.Lock()
		sh.endErr = waitErr
		sh.errMu.Unlock()

		sh.outMu.Lock()
		sh.closed = true
		sh.outCond.Broadcast()
		sh.outMu.Unlock()

		sh.inMu.Lock()
		sh.inClosed = true
		sh.inCond.Broadcast()
		sh.inMu.Unlock()

		close(sh.done)
		sh.notifyOwner()
	}()

	buf := make([]byte, 32*1024)
	for {
		n, err := sh.stdout.Read(buf)
		if n > 0 {
			sh.outMu.Lock()
			for len(sh.output) >= tsshdMaxOutputBacklog && !sh.closed {
				sh.outCond.Wait()
			}
			if sh.closed {
				sh.outMu.Unlock()
				return
			}
			sh.output = append(sh.output, buf[:n]...)
			sh.outMu.Unlock()
			sh.notifyOwner()
		}
		if err != nil {
			return
		}
	}
}

func (sh *tsshdShell) pumpInput() {
	defer func() { _ = sh.stdin.Close() }()
	for {
		sh.inMu.Lock()
		for len(sh.input) == 0 && !sh.inClosed {
			sh.inCond.Wait()
		}
		if len(sh.input) == 0 && sh.inClosed {
			sh.inMu.Unlock()
			return
		}
		chunk := sh.input[0]
		sh.input[0] = nil
		sh.input = sh.input[1:]
		sh.inBytes -= len(chunk)
		sh.inMu.Unlock()

		if _, err := sh.stdin.Write(chunk); err != nil {
			return
		}
	}
}

func (sh *tsshdShell) pumpResize() {
	for {
		select {
		case <-sh.done:
			return
		case size := <-sh.resizeCh:
			if size.Cols > 0 && size.Rows > 0 {
				_ = sh.sess.WindowChange(size.Rows, size.Cols)
			}
		}
	}
}

func (sh *tsshdShell) WatchOutput(fn func()) {
	if fn == nil {
		sh.watch.Store(nil)
		sh.outMu.Lock()
		pending := len(sh.output) > 0
		sh.outMu.Unlock()
		if pending && sh.notify != nil {
			sh.notify()
		}
		return
	}
	sh.watch.Store(&fn)
	sh.outMu.Lock()
	pending := len(sh.output) > 0
	sh.outMu.Unlock()
	if pending {
		fn()
		return
	}
	select {
	case <-sh.done:
		fn()
	default:
	}
}

func (sh *tsshdShell) Drain(dst []byte) []byte {
	sh.outMu.Lock()
	defer sh.outMu.Unlock()
	empty := len(sh.output) == 0
	dst = append(dst, sh.output...)
	sh.output = termoutput.AfterDrain(sh.output)
	if !empty {
		sh.outCond.Broadcast()
	}
	return dst
}

func (sh *tsshdShell) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	sh.inMu.Lock()
	defer sh.inMu.Unlock()
	if sh.inClosed || sh.inBytes+len(p) > tsshdMaxInputBacklog {
		return false
	}
	sh.input = append(sh.input, bytes.Clone(p))
	sh.inBytes += len(p)
	sh.inCond.Signal()
	return true
}

func (sh *tsshdShell) Resize(size termsize.Size) {
	select {
	case sh.resizeCh <- size:
	default:
		select {
		case <-sh.resizeCh:
		default:
		}
		select {
		case sh.resizeCh <- size:
		default:
		}
	}
}

func (sh *tsshdShell) Done() <-chan struct{} { return sh.done }

func (sh *tsshdShell) Err() error {
	sh.errMu.Lock()
	defer sh.errMu.Unlock()
	return sh.endErr
}

func (sh *tsshdShell) Close() {
	sh.outMu.Lock()
	sh.closed = true
	sh.outCond.Broadcast()
	sh.outMu.Unlock()

	sh.inMu.Lock()
	sh.inClosed = true
	sh.inCond.Broadcast()
	sh.inMu.Unlock()

	_ = sh.sess.Close()
}

func (sh *tsshdShell) LinkAlive() bool {
	return sh.client != nil && !sh.client.Lost()
}

func (sh *tsshdShell) LastReceived() time.Time {
	if sh.client == nil {
		return time.Time{}
	}
	return sh.client.LastActive()
}
