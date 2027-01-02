//go:build js && wasm

package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"motty/internal/sftpclient"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/termsize"
	"motty/internal/websession"
)

// DialWebDirect opens a byte stream from the relay's network, for a feature
// where the relay stands in for the browser's own client network (a remote
// forward's destination). It uses the authenticated session protocol rather
// than the retired raw TCP relay endpoint.
func DialWebDirect(url, network, address string) (net.Conn, error) {
	client, err := websession.Connect(url, 10*time.Second)
	if err != nil {
		return nil, err
	}
	raw, err := client.Call(context.Background(), "dial_direct", websession.DialArgs{Network: network, Address: address})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	var result websession.StreamOpenResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		_ = client.Close()
		return nil, err
	}
	stream := newWebNetConn(nil, client, result.Stream, "tcp", address)
	return &webDirectConn{webNetConn: stream, client: client}, nil
}

// webDirectConn closes its dedicated session client with the stream.
type webDirectConn struct {
	*webNetConn
	client *websession.Client
}

func (conn *webDirectConn) Close() error {
	err := conn.webNetConn.Close()
	_ = conn.client.Close()
	return err
}

// DialWeb opens a connection whose SSH core lives on the relay: the browser
// keeps a Connection adapter over one typed session stream (ADR 0042).
func DialWeb(config sshconn.Config, url string) Connection {
	conn := &webConn{
		notify:           config.Notify,
		interactiveSFTP:  config.InteractiveOnly && config.InteractiveSFTP && !config.DeviceConsole,
		auxiliary:        config.Auxiliary,
		url:              url,
		status:           sshconn.Status{Phase: sshconn.PhaseConnecting, Endpoint: sshconn.Endpoint{Host: config.Host, Port: config.Port, User: config.User}},
		shells:           map[uint32]*webShell{},
		pendingShellExit: map[uint32]websession.ShellExitEvent{},
		listeners:        map[uint32]*webListener{},
		pendingAccept:    map[uint32][]uint32{},
	}
	go conn.open(config, url)
	return conn
}

type webConn struct {
	interactiveSFTP bool
	auxiliary       bool
	notify          func()
	url             string

	mu               sync.Mutex
	status           sshconn.Status
	tunnelID         string
	client           *websession.Client
	closed           bool
	shells           map[uint32]*webShell
	pendingShellExit map[uint32]websession.ShellExitEvent
	listeners        map[uint32]*webListener
	pendingAccept    map[uint32][]uint32
}

func (conn *webConn) open(config sshconn.Config, url string) {
	client, err := websession.Connect(url, 10*time.Second)
	if err != nil {
		conn.fail(err)
		return
	}
	client.SetEventHandler(conn.handleEvent)
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		_ = client.Close()
		return
	}
	conn.client = client
	conn.mu.Unlock()
	raw, err := client.Call(context.Background(), "connect", websession.ConnectArgs{Config: websession.ConfigFromSSH(config)})
	if err != nil {
		_ = client.Close()
		conn.fail(err)
		return
	}
	var connected websession.ConnectResult
	if websession.DecodeResult(raw, &connected) == nil {
		conn.mu.Lock()
		conn.tunnelID = connected.ID
		conn.mu.Unlock()
	}
	go func() {
		<-client.Done()
		conn.mu.Lock()
		if conn.client == client {
			conn.client = nil
		}
		closed := conn.closed
		conn.mu.Unlock()
		if !closed {
			conn.fail(client.Err())
		}
	}()
}

func (conn *webConn) openShared(token string) {
	client, err := websession.Connect(conn.url, 10*time.Second)
	if err != nil {
		conn.fail(err)
		return
	}
	client.SetEventHandler(conn.handleEvent)
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		_ = client.Close()
		return
	}
	conn.client = client
	conn.mu.Unlock()
	raw, err := client.Call(context.Background(), "attach_share", websession.AttachShareArgs{Token: token})
	if err != nil {
		_ = client.Close()
		conn.fail(err)
		return
	}
	var attached websession.ConnectResult
	if websession.DecodeResult(raw, &attached) == nil {
		conn.mu.Lock()
		conn.tunnelID = attached.ID
		conn.mu.Unlock()
	}
	go func() {
		<-client.Done()
		conn.mu.Lock()
		if conn.client == client {
			conn.client = nil
		}
		closed := conn.closed
		conn.mu.Unlock()
		if !closed {
			conn.fail(client.Err())
		}
	}()
}

// Share lends the server-side SSH transport to another tab: the relay opens
// the shared sshconn.Conn on a fresh session stream without a new handshake.
func (conn *webConn) Share(notify func()) (Connection, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := conn.call(ctx, "share", nil)
	if err != nil {
		return nil, err
	}
	var result websession.ShareResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	status := conn.Status()
	child := &webConn{
		notify:           notify,
		interactiveSFTP:  conn.interactiveSFTP,
		auxiliary:        conn.auxiliary,
		url:              conn.url,
		status:           sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting, Endpoint: status.Endpoint},
		shells:           map[uint32]*webShell{},
		pendingShellExit: map[uint32]websession.ShellExitEvent{},
		listeners:        map[uint32]*webListener{},
		pendingAccept:    map[uint32][]uint32{},
	}
	go child.openShared(result.Token)
	return child, nil
}

func (conn *webConn) DebugTrace() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := conn.call(ctx, "debug_trace", nil)
	if err != nil {
		return nil
	}
	var result websession.DebugTraceResult
	if websession.DecodeResult(raw, &result) != nil {
		return nil
	}
	return result.Trace
}

func (conn *webConn) ProbeShellResult(ctx context.Context) (string, shellkind.Kind, error) {
	raw, callErr := conn.call(ctx, "probe_shell", nil)
	var result websession.ProbeShellResult
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &result)
	}
	return result.Path, result.Kind, callErr
}

func (conn *webConn) ProbeUserShell(ctx context.Context, user string) string {
	raw, err := conn.call(ctx, "probe_user_shell", websession.ProbeUserShellArgs{User: user})
	if err != nil {
		return ""
	}
	var result websession.ProbeUserShellResult
	if websession.DecodeResult(raw, &result) != nil {
		return ""
	}
	return result.Path
}

func (conn *webConn) UploadIntegration(ctx context.Context, shellPath, token, directory, script string) (string, error) {
	raw, err := conn.call(ctx, "upload_integration", websession.UploadIntegrationArgs{
		ShellPath: shellPath, Token: token, Directory: directory, Script: script,
	})
	if err != nil {
		return "", err
	}
	var result websession.IntegrationLineResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return "", err
	}
	return result.Line, nil
}

func (conn *webConn) PtyShellIntegration(token, directory string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := conn.call(ctx, "pty_integration", websession.PtyIntegrationArgs{Token: token, Directory: directory})
	if err != nil {
		return "", false
	}
	var result websession.PtyIntegrationResult
	if websession.DecodeResult(raw, &result) != nil {
		return "", false
	}
	return result.Line, result.OK
}

func (conn *webConn) fail(err error) {
	if err == nil {
		err = io.EOF
	}
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		return
	}
	conn.closed = true
	client := conn.client
	conn.client = nil
	phase := conn.status.Phase
	version := conn.status.Version
	conn.mu.Unlock()
	if client != nil {
		_ = client.Close()
	}
	if phase == sshconn.PhaseFailed || phase == sshconn.PhaseClosed {
		return
	}
	conn.applyStatus(sshconn.Status{
		Version: version + 1,
		Phase:   sshconn.PhaseFailed,
		Err:     errors.Join(sshconn.ErrDisconnected, err),
	})
}

func (conn *webConn) applyStatus(status sshconn.Status) {
	conn.mu.Lock()
	conn.status = status
	notify := conn.notify
	conn.mu.Unlock()
	if notify != nil {
		notify()
	}
}

func (conn *webConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *webConn) clientForCall() (*websession.Client, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.client == nil {
		return nil, errors.New("web session: connection is not open")
	}
	return conn.client, nil
}

func (conn *webConn) call(ctx context.Context, op string, args any) (json.RawMessage, error) {
	client, err := conn.clientForCall()
	if err != nil {
		return nil, err
	}
	return client.Call(ctx, op, args)
}

func (conn *webConn) send(op string, args any) {
	client, err := conn.clientForCall()
	if err != nil {
		return
	}
	client.Send(op, args)
}

func (conn *webConn) sendData(id uint32, data []byte) {
	client, err := conn.clientForCall()
	if err != nil {
		return
	}
	client.SendData(id, data)
}

func (conn *webConn) TrustHostKey(save bool) {
	conn.send("trust", websession.ActionArgs{Save: save})
}

func (conn *webConn) RejectHostKey() {
	conn.send("reject", nil)
}

func (conn *webConn) SubmitPassword(password string) {
	conn.send("submit_password", websession.ActionArgs{Password: password})
}

func (conn *webConn) SubmitReusablePassword(password string) {
	conn.send("submit_reusable_password", websession.ActionArgs{Password: password})
}

func (conn *webConn) SubmitAnswers(answers []string) {
	conn.send("submit_answers", websession.ActionArgs{Answers: answers})
}

func (conn *webConn) SubmitKeyPassphrase(passphrase string) {
	conn.send("submit_key_passphrase", websession.ActionArgs{Passphrase: passphrase})
}

func (conn *webConn) SkipIdentity() {
	conn.send("skip_identity", nil)
}

func (conn *webConn) Cancel() {
	conn.mu.Lock()
	conn.closed = true
	client := conn.client
	conn.client = nil
	conn.mu.Unlock()
	if client != nil {
		client.Send("cancel", nil)
		_ = client.Close()
	}
}

func (conn *webConn) opensShellSlowly() bool { return true }

func (conn *webConn) TunnelID() string {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.tunnelID
}

func (conn *webConn) handleEvent(event string, raw json.RawMessage) {
	switch event {
	case websession.EventStatus:
		var status websession.Status
		if json.Unmarshal(raw, &status) == nil {
			conn.applyStatus(status.SSHStatus())
		}
	case websession.EventShellExit:
		var exit websession.ShellExitEvent
		if json.Unmarshal(raw, &exit) != nil {
			return
		}
		conn.mu.Lock()
		shell := conn.shells[exit.ID]
		if shell == nil {
			conn.pendingShellExit[exit.ID] = exit
		}
		conn.mu.Unlock()
		if shell != nil {
			shell.finish(exit.Error)
		}
	case websession.EventAccept:
		var accept websession.AcceptEvent
		if json.Unmarshal(raw, &accept) != nil {
			return
		}
		conn.mu.Lock()
		listener := conn.listeners[accept.Listener]
		if listener == nil {
			conn.pendingAccept[accept.Listener] = append(conn.pendingAccept[accept.Listener], accept.Stream)
		}
		conn.mu.Unlock()
		if listener != nil {
			listener.push(accept.Stream)
		}
	case websession.EventStreamDone:
		var done websession.StreamDoneEvent
		if json.Unmarshal(raw, &done) != nil {
			return
		}
		conn.mu.Lock()
		listener := conn.listeners[done.Stream]
		conn.mu.Unlock()
		if listener != nil {
			listener.fail(websession.DecodeError(done.Error))
		}
	}
}

func (conn *webConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	raw, err := conn.call(context.Background(), "open_shell", websession.OpenShellArgs{
		Config: websession.ShellConfigFromSSH(config),
	})
	if err != nil {
		return nil, err
	}
	var result websession.OpenShellResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	shell := newWebShell(conn, result.ID, result.Kind, config.Notify)
	client, err := conn.clientForCall()
	if err != nil {
		return nil, err
	}
	conn.mu.Lock()
	conn.shells[result.ID] = shell
	pending, hasPending := conn.pendingShellExit[result.ID]
	if hasPending {
		delete(conn.pendingShellExit, result.ID)
	}
	conn.mu.Unlock()
	client.RegisterStream(result.ID, websession.StreamHandler{
		Data: shell.receive,
		Done: func(wire *websession.WireError) { shell.finish(wire) },
	})
	if hasPending {
		shell.finish(pending.Error)
	}
	return shell, nil
}

type webShell struct {
	conn   *webConn
	id     uint32
	kind   shellkind.Kind
	notify func()

	mu        sync.Mutex
	output    []byte
	watch     func()
	closed    bool
	err       error
	done      chan struct{}
	doneOnce  sync.Once
	closeOnce sync.Once
}

func newWebShell(conn *webConn, id uint32, kind shellkind.Kind, notify func()) *webShell {
	return &webShell{conn: conn, id: id, kind: kind, notify: notify, done: make(chan struct{})}
}

func (shell *webShell) Kind() shellkind.Kind { return shell.kind }

func (shell *webShell) receive(data []byte) {
	shell.mu.Lock()
	shell.output = append(shell.output, data...)
	target := shell.watch
	if target == nil {
		target = shell.notify
	}
	shell.mu.Unlock()
	if target != nil {
		target()
	}
}

func (shell *webShell) Drain(dst []byte) []byte {
	shell.mu.Lock()
	dst = append(dst, shell.output...)
	shell.output = nil
	shell.mu.Unlock()
	return dst
}

func (shell *webShell) WatchOutput(fn func()) {
	shell.mu.Lock()
	shell.watch = fn
	pending := len(shell.output) > 0
	closed := shell.closed
	notify := shell.notify
	shell.mu.Unlock()
	if fn == nil {
		if (pending || closed) && notify != nil {
			notify()
		}
		return
	}
	if pending || closed {
		fn()
	}
}

func (shell *webShell) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	shell.mu.Lock()
	closed := shell.closed
	shell.mu.Unlock()
	if closed {
		return false
	}
	select {
	case <-shell.done:
		return false
	default:
	}
	shell.conn.sendData(shell.id, p)
	return true
}

func (shell *webShell) Resize(size termsize.Size) {
	if size.Cols < 1 || size.Rows < 1 {
		return
	}
	shell.conn.send("resize", websession.ShellResizeArgs{
		ID: shell.id, Cols: size.Cols, Rows: size.Rows,
		PixelWidth: size.PixelWidth, PixelHeight: size.PixelHeight,
	})
}

func (shell *webShell) Done() <-chan struct{} { return shell.done }

func (shell *webShell) Err() error {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return shell.err
}

func (shell *webShell) Close() {
	shell.closeOnce.Do(func() {
		shell.mu.Lock()
		shell.closed = true
		shell.mu.Unlock()
		shell.conn.send(websession.OpStreamClose, websession.ShellIDArgs{ID: shell.id})
	})
}

func (shell *webShell) finish(wire *websession.WireError) {
	shell.doneOnce.Do(func() {
		shell.mu.Lock()
		shell.closed = true
		shell.err = websession.DecodeError(wire)
		target := shell.watch
		if target == nil {
			target = shell.notify
		}
		shell.mu.Unlock()
		close(shell.done)
		if shell.conn != nil {
			shell.conn.mu.Lock()
			delete(shell.conn.shells, shell.id)
			client := shell.conn.client
			shell.conn.mu.Unlock()
			if client != nil {
				client.UnregisterStream(shell.id)
			}
		}
		if target != nil {
			target()
		}
	})
}

func (conn *webConn) InteractiveSFTP() bool { return conn.interactiveSFTP }

func (conn *webConn) Auxiliary() bool { return conn.auxiliary }

func (remote *webRemote) NumericOwnersOnly() bool {
	return remote.conn.InteractiveSFTP() || remote.conn.Auxiliary()
}

func (conn *webConn) OpenSFTP() (sftpclient.Remote, error) {
	return conn.openSFTP(websession.OpenSftpArgs{})
}

func (conn *webConn) OpenSudoSFTP(password string) (sftpclient.Remote, error) {
	return conn.openSFTP(websession.OpenSftpArgs{Password: password})
}

func (conn *webConn) OpenSCP() (sftpclient.Remote, error) {
	return conn.openSFTP(websession.OpenSftpArgs{SCP: true})
}

func (conn *webConn) openSFTP(args websession.OpenSftpArgs) (sftpclient.Remote, error) {
	raw, err := conn.call(context.Background(), "open_sftp", args)
	if err != nil {
		return nil, err
	}
	var result websession.OpenSftpResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	return &webRemote{conn: conn, id: result.ID}, nil
}

func (conn *webConn) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return conn.dial(ctx, network, address, false)
}

func (conn *webConn) DialShellContext(ctx context.Context, network, address string) (net.Conn, error) {
	return conn.dial(ctx, network, address, true)
}

func (conn *webConn) dial(ctx context.Context, network, address string, shell bool) (net.Conn, error) {
	raw, err := conn.call(ctx, "dial", websession.DialArgs{Network: network, Address: address, Shell: shell})
	if err != nil {
		return nil, err
	}
	var result websession.StreamOpenResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	client, err := conn.clientForCall()
	if err != nil {
		return nil, err
	}
	return newWebNetConn(conn, client, result.Stream, "tcp", address), nil
}

func (conn *webConn) Listen(network, address string) (net.Listener, error) {
	return conn.ListenContext(context.Background(), network, address, nil)
}

func (conn *webConn) ListenContext(ctx context.Context, network, address string, check func(net.Listener) error) (net.Listener, error) {
	raw, err := conn.call(ctx, "listen", websession.ListenArgs{Network: network, Address: address})
	if err != nil {
		return nil, err
	}
	var result websession.ListenResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	client, err := conn.clientForCall()
	if err != nil {
		return nil, err
	}
	listener := newWebListener(conn, client, result.Listener, result.Address)
	conn.mu.Lock()
	conn.listeners[result.Listener] = listener
	pending := conn.pendingAccept[result.Listener]
	delete(conn.pendingAccept, result.Listener)
	conn.mu.Unlock()
	for _, stream := range pending {
		listener.push(stream)
	}
	if check != nil {
		if err := check(listener); err != nil {
			_ = listener.Close()
			return nil, err
		}
	}
	return listener, nil
}

func (conn *webConn) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	return conn.runCommand(ctx, command, nil, "", false, limit)
}

func (conn *webConn) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	return conn.runCommand(ctx, command, input, "", false, limit)
}

func (conn *webConn) RunSudoCommand(ctx context.Context, command, password string, limit int) ([]byte, error) {
	return conn.runCommand(ctx, command, nil, password, true, limit)
}

func (conn *webConn) RunSudoCommandInput(ctx context.Context, command string, input []byte, password string, limit int) ([]byte, error) {
	return conn.runCommand(ctx, command, input, password, true, limit)
}

func (conn *webConn) runCommand(ctx context.Context, command string, input []byte, password string, sudo bool, limit int) ([]byte, error) {
	raw, callErr := conn.call(ctx, "run_command", websession.ExecArgs{Command: command, Input: input, Limit: limit, Password: password, Sudo: sudo})
	var result websession.RunCommandResult
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &result)
	}
	if callErr != nil {
		return result.Output, callErr
	}
	return result.Output, nil
}

func (conn *webConn) Exec(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
	raw, callErr := conn.call(ctx, "exec", websession.ExecArgs{Command: command, Limit: limit})
	var wire websession.ExecResult
	var decodeErr error
	if len(raw) > 0 {
		decodeErr = json.Unmarshal(raw, &wire)
	}
	result := sshconn.ExecResult{
		Output: wire.Output, Stdout: wire.Stdout, Stderr: wire.Stderr,
		Truncated: wire.Truncated, ExitCode: wire.ExitCode,
	}
	if callErr != nil {
		return result, callErr
	}
	return result, decodeErr
}

func (conn *webConn) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	return conn.streamCommand(ctx, websession.StreamCommandArgs{Command: command, Limit: limit}, line)
}

func (conn *webConn) StreamCommandInput(ctx context.Context, command string, input []byte, limit int, line func([]byte) bool) error {
	return conn.streamCommand(ctx, websession.StreamCommandArgs{Command: command, Input: input, Limit: limit}, line)
}

func (conn *webConn) StreamSudoCommandInput(ctx context.Context, command string, input []byte, password string, limit int, line func([]byte) bool) error {
	return conn.streamCommand(ctx, websession.StreamCommandArgs{Command: command, Input: input, Password: password, Sudo: true, Limit: limit}, line)
}

func (conn *webConn) StreamCommandSkippingLongLines(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	return conn.streamCommand(ctx, websession.StreamCommandArgs{
		Command: command, Limit: limit, SkipLongLines: true,
	}, line)
}

func (conn *webConn) streamCommand(ctx context.Context, args websession.StreamCommandArgs, line func([]byte) bool) error {
	raw, err := conn.call(ctx, "stream_command", args)
	if err != nil {
		return err
	}
	var open websession.StreamOpenResult
	if err := websession.DecodeResult(raw, &open); err != nil {
		return err
	}
	client, err := conn.clientForCall()
	if err != nil {
		return err
	}
	var (
		mu        sync.Mutex
		stopped   bool
		resultErr error
		finishOne sync.Once
		finished  = make(chan struct{})
	)
	finish := func(err error) {
		finishOne.Do(func() {
			mu.Lock()
			resultErr = err
			mu.Unlock()
			close(finished)
		})
	}
	client.RegisterStream(open.Stream, websession.StreamHandler{
		Data: func(data []byte) {
			mu.Lock()
			stop := stopped
			mu.Unlock()
			if stop {
				return
			}
			if !line(data) {
				mu.Lock()
				stopped = true
				mu.Unlock()
				client.Send(websession.OpStreamCancel, websession.ShellIDArgs{ID: open.Stream})
				finish(nil)
			}
		},
		Done: func(wire *websession.WireError) {
			finish(websession.DecodeError(wire))
		},
	})
	select {
	case <-finished:
		mu.Lock()
		defer mu.Unlock()
		return resultErr
	case <-ctx.Done():
		client.Send(websession.OpStreamCancel, websession.ShellIDArgs{ID: open.Stream})
		client.UnregisterStream(open.Stream)
		return ctx.Err()
	case <-client.Done():
		return io.EOF
	}
}

func (conn *webConn) Ping(ctx context.Context) (time.Duration, error) {
	raw, err := conn.call(ctx, "ping", nil)
	if err != nil {
		return 0, err
	}
	var result websession.PingResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return 0, err
	}
	return result.Duration, nil
}

// webRemote proxies one server-side sftpclient.Remote.
type webRemote struct {
	conn *webConn
	id   uint32

	closeOnce sync.Once
}

func (remote *webRemote) call(op string, args any) (json.RawMessage, error) {
	return remote.conn.call(context.Background(), op, args)
}

func (remote *webRemote) Getwd() (string, error) {
	raw, err := remote.call("sftp_getwd", websession.SftpPathArgs{ID: remote.id})
	if err != nil {
		return "", err
	}
	var result websession.SftpPathResult
	return result.Path, decodeInto(raw, &result)
}

func (remote *webRemote) ReadDir(path string) ([]os.FileInfo, error) {
	raw, err := remote.call("sftp_readdir", websession.SftpPathArgs{ID: remote.id, Path: path})
	if err != nil {
		return nil, err
	}
	var result websession.SftpListResult
	if err := decodeInto(raw, &result); err != nil {
		return nil, err
	}
	entries := make([]os.FileInfo, len(result.Entries))
	for index, entry := range result.Entries {
		entries[index] = webFileInfo{data: entry}
	}
	return entries, nil
}

func (remote *webRemote) Open(path string) (io.ReadCloser, error) {
	handle, err := remote.openFile("sftp_open", path, 0)
	if err != nil {
		return nil, err
	}
	return handle, nil
}

func (remote *webRemote) openFile(op, path string, flags int) (*webFile, error) {
	raw, err := remote.call(op, websession.SftpOpenFileArgs{ID: remote.id, Path: path, Flags: flags})
	if err != nil {
		return nil, err
	}
	var result websession.OpenSftpResult
	if err := decodeInto(raw, &result); err != nil {
		return nil, err
	}
	return &webFile{conn: remote.conn, handle: result.ID}, nil
}

func (remote *webRemote) OpenTransferFile(path string, flags int) (sftpclient.TransferFile, error) {
	return remote.openFile("sftp_open_transfer", path, flags)
}

func (remote *webRemote) Create(path string) (io.WriteCloser, error) {
	raw, err := remote.call("sftp_create", websession.SftpPathArgs{ID: remote.id, Path: path})
	if err != nil {
		return nil, err
	}
	var result websession.OpenSftpResult
	if err := decodeInto(raw, &result); err != nil {
		return nil, err
	}
	return &webFile{conn: remote.conn, handle: result.ID}, nil
}

func (remote *webRemote) CreateFile(path string) error {
	_, err := remote.call("sftp_create_file", websession.SftpPathArgs{ID: remote.id, Path: path})
	return err
}

func (remote *webRemote) Lstat(path string) (os.FileInfo, error) {
	return remote.info("sftp_lstat", path)
}

func (remote *webRemote) Stat(path string) (os.FileInfo, error) {
	return remote.info("sftp_stat", path)
}

func (remote *webRemote) info(op, path string) (os.FileInfo, error) {
	raw, err := remote.call(op, websession.SftpPathArgs{ID: remote.id, Path: path})
	if err != nil {
		return nil, err
	}
	var result websession.SftpInfoResult
	if err := decodeInto(raw, &result); err != nil {
		return nil, err
	}
	if result.Info == nil {
		return nil, errors.New("websession: no file info")
	}
	return webFileInfo{data: *result.Info}, nil
}

func (remote *webRemote) Mkdir(path string) error {
	_, err := remote.call("sftp_mkdir", websession.SftpPathArgs{ID: remote.id, Path: path})
	return err
}

func (remote *webRemote) Rename(oldPath, newPath string) error {
	_, err := remote.call("sftp_rename", websession.SftpTwoPathArgs{ID: remote.id, Path: oldPath, Path2: newPath})
	return err
}

func (remote *webRemote) PosixRename(oldPath, newPath string) error {
	_, err := remote.call("sftp_posix_rename", websession.SftpTwoPathArgs{ID: remote.id, Path: oldPath, Path2: newPath})
	return err
}

func (remote *webRemote) Remove(path string) error {
	_, err := remote.call("sftp_remove", websession.SftpPathArgs{ID: remote.id, Path: path})
	return err
}

func (remote *webRemote) RemoveDirectory(path string) error {
	_, err := remote.call("sftp_remove_directory", websession.SftpPathArgs{ID: remote.id, Path: path})
	return err
}

func (remote *webRemote) Chmod(path string, mode os.FileMode) error {
	_, err := remote.call("sftp_chmod", websession.SftpModeArgs{ID: remote.id, Path: path, Mode: uint32(mode)})
	return err
}

func (remote *webRemote) Chown(path string, uid, gid uint32) error {
	_, err := remote.call("sftp_chown", websession.SftpChownArgs{ID: remote.id, Path: path, UID: uid, GID: gid})
	return err
}

func (remote *webRemote) Chtimes(path string, atime, mtime time.Time) error {
	_, err := remote.call("sftp_chtimes", websession.SftpTimesArgs{ID: remote.id, Path: path, Atime: atime, Mtime: mtime})
	return err
}

func (remote *webRemote) ReadLink(path string) (string, error) {
	raw, err := remote.call("sftp_readlink", websession.SftpPathArgs{ID: remote.id, Path: path})
	if err != nil {
		return "", err
	}
	var result websession.SftpPathResult
	if err := decodeInto(raw, &result); err != nil {
		return "", err
	}
	return result.Path, nil
}

func (remote *webRemote) Symlink(target, link string) error {
	_, err := remote.call("sftp_symlink", websession.SftpTwoPathArgs{ID: remote.id, Path: target, Path2: link})
	return err
}

func (remote *webRemote) Close() error {
	var err error
	remote.closeOnce.Do(func() {
		_, err = remote.call("sftp_close", websession.SftpPathArgs{ID: remote.id})
	})
	return err
}

// webFile proxies one open server-side file.
type webFile struct {
	conn   *webConn
	handle uint32

	closeOnce sync.Once
}

func (file *webFile) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	length := len(p)
	if length > 32<<10 {
		length = 32 << 10
	}
	raw, err := file.conn.call(context.Background(), "sftp_read", websession.SftpReadArgs{Handle: file.handle, Length: length})
	if err != nil {
		return 0, err
	}
	var result websession.SftpReadResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return 0, err
	}
	n := copy(p, result.Data)
	if n == 0 && len(result.Data) == 0 {
		return 0, nil
	}
	return n, nil
}

func (file *webFile) Write(p []byte) (int, error) {
	raw, err := file.conn.call(context.Background(), "sftp_write", websession.SftpWriteArgs{Handle: file.handle, Data: p})
	if err != nil {
		return 0, err
	}
	var result websession.SftpCountResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return 0, err
	}
	return result.Count, nil
}

func (file *webFile) Seek(offset int64, whence int) (int64, error) {
	raw, err := file.conn.call(context.Background(), "sftp_seek", websession.SftpSeekArgs{Handle: file.handle, Offset: offset, Whence: whence})
	if err != nil {
		return 0, err
	}
	var result websession.SftpSeekResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return 0, err
	}
	return result.Offset, nil
}

func (file *webFile) Stat() (os.FileInfo, error) {
	raw, err := file.conn.call(context.Background(), "sftp_stat_handle", websession.SftpFileArgs{Handle: file.handle})
	if err != nil {
		return nil, err
	}
	var result websession.SftpInfoResult
	if err := websession.DecodeResult(raw, &result); err != nil {
		return nil, err
	}
	if result.Info == nil {
		return nil, errors.New("websession: no file info")
	}
	return webFileInfo{data: *result.Info}, nil
}

func (file *webFile) Sync() error {
	_, err := file.conn.call(context.Background(), "sftp_sync", websession.SftpFileArgs{Handle: file.handle})
	return err
}

func (file *webFile) Truncate(size int64) error {
	_, err := file.conn.call(context.Background(), "sftp_truncate", websession.SftpTruncateArgs{Handle: file.handle, Size: size})
	return err
}

func (file *webFile) Close() error {
	var err error
	file.closeOnce.Do(func() {
		_, err = file.conn.call(context.Background(), "sftp_close_file", websession.SftpFileArgs{Handle: file.handle})
	})
	return err
}

func decodeInto(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

type webFileInfo struct {
	data websession.FileInfo
}

func (info webFileInfo) Name() string       { return info.data.Name }
func (info webFileInfo) Size() int64        { return info.data.Size }
func (info webFileInfo) Mode() os.FileMode  { return os.FileMode(info.data.Mode) }
func (info webFileInfo) ModTime() time.Time { return info.data.ModTime }
func (info webFileInfo) IsDir() bool        { return info.data.IsDir }

func (info webFileInfo) Sys() any {
	if info.data.Stat == nil {
		return nil
	}
	return &sftp.FileStat{
		Size: info.data.Stat.Size, Mode: info.data.Stat.Mode,
		Mtime: info.data.Stat.Mtime, Atime: info.data.Stat.Atime,
		UID: info.data.Stat.UID, GID: info.data.Stat.GID,
	}
}

// webNetConn is one net.Conn backed by a server-side stream.
type webNetConn struct {
	conn   *webConn
	client *websession.Client
	id     uint32
	local  string
	remote string

	mu            sync.Mutex
	buf           []byte
	closed        bool
	err           error
	readDeadline  time.Time
	writeDeadline time.Time

	signal    chan struct{}
	closeOnce sync.Once
}

func newWebNetConn(conn *webConn, client *websession.Client, id uint32, network, remote string) *webNetConn {
	stream := &webNetConn{
		conn: conn, client: client, id: id,
		local: "motty-session", remote: remote,
		signal: make(chan struct{}, 1),
	}
	client.RegisterStream(id, websession.StreamHandler{
		Data: stream.receive,
		Done: func(wire *websession.WireError) {
			if wire == nil {
				stream.finish(io.EOF)
				return
			}
			stream.finish(websession.DecodeError(wire))
		},
	})
	return stream
}

func (stream *webNetConn) wake() {
	select {
	case stream.signal <- struct{}{}:
	default:
	}
}

func (stream *webNetConn) receive(data []byte) {
	stream.mu.Lock()
	stream.buf = append(stream.buf, data...)
	stream.mu.Unlock()
	stream.wake()
}

func (stream *webNetConn) finish(err error) {
	stream.mu.Lock()
	if !stream.closed {
		stream.closed = true
		stream.err = err
	}
	stream.mu.Unlock()
	stream.wake()
}

func (stream *webNetConn) Read(p []byte) (int, error) {
	for {
		stream.mu.Lock()
		if len(stream.buf) > 0 {
			n := copy(p, stream.buf)
			stream.buf = stream.buf[n:]
			stream.mu.Unlock()
			return n, nil
		}
		if stream.closed {
			err := stream.err
			if err == nil {
				err = io.EOF
			}
			stream.mu.Unlock()
			return 0, err
		}
		deadline := stream.readDeadline
		stream.mu.Unlock()
		if deadline.IsZero() {
			select {
			case <-stream.signal:
			}
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, webTimeoutError{}
		}
		timer := time.NewTimer(remaining)
		select {
		case <-stream.signal:
			timer.Stop()
		case <-timer.C:
			return 0, webTimeoutError{}
		}
	}
}

func (stream *webNetConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	stream.mu.Lock()
	closed, err, deadline := stream.closed, stream.err, stream.writeDeadline
	stream.mu.Unlock()
	if closed {
		if err == nil {
			err = net.ErrClosed
		}
		return 0, err
	}
	if !deadline.IsZero() && time.Now().After(deadline) {
		return 0, webTimeoutError{}
	}
	stream.client.SendData(stream.id, p)
	return len(p), nil
}

func (stream *webNetConn) Close() error {
	stream.closeOnce.Do(func() {
		stream.client.Send(websession.OpStreamClose, websession.ShellIDArgs{ID: stream.id})
		stream.client.UnregisterStream(stream.id)
		stream.finish(net.ErrClosed)
	})
	return nil
}

func (stream *webNetConn) LocalAddr() net.Addr  { return webStringAddr(stream.local) }
func (stream *webNetConn) RemoteAddr() net.Addr { return webStringAddr(stream.remote) }

func (stream *webNetConn) SetDeadline(deadline time.Time) error {
	return errors.Join(stream.SetReadDeadline(deadline), stream.SetWriteDeadline(deadline))
}

func (stream *webNetConn) SetReadDeadline(deadline time.Time) error {
	stream.mu.Lock()
	stream.readDeadline = deadline
	stream.mu.Unlock()
	stream.wake()
	return nil
}

func (stream *webNetConn) SetWriteDeadline(deadline time.Time) error {
	stream.mu.Lock()
	stream.writeDeadline = deadline
	stream.mu.Unlock()
	return nil
}

type webStringAddr string

func (address webStringAddr) Network() string { return "tcp" }
func (address webStringAddr) String() string  { return string(address) }

type webTimeoutError struct{}

func (webTimeoutError) Error() string   { return "websession: i/o timeout" }
func (webTimeoutError) Timeout() bool   { return true }
func (webTimeoutError) Temporary() bool { return true }

// webListener exposes one server-side remote listener.
type webListener struct {
	conn    *webConn
	client  *websession.Client
	id      uint32
	address string

	mu        sync.Mutex
	queue     []net.Conn
	closed    bool
	err       error
	signal    chan struct{}
	closeOnce sync.Once
}

func newWebListener(conn *webConn, client *websession.Client, id uint32, address string) *webListener {
	return &webListener{
		conn: conn, client: client, id: id, address: address,
		signal: make(chan struct{}, 1),
	}
}

func (listener *webListener) push(stream uint32) {
	conn := newWebNetConn(listener.conn, listener.client, stream, "tcp", listener.address)
	listener.mu.Lock()
	if listener.closed {
		listener.mu.Unlock()
		_ = conn.Close()
		return
	}
	listener.queue = append(listener.queue, conn)
	listener.mu.Unlock()
	listener.wake()
}

func (listener *webListener) fail(err error) {
	if err == nil {
		err = io.EOF
	}
	listener.mu.Lock()
	if !listener.closed {
		listener.closed = true
		listener.err = err
	}
	listener.mu.Unlock()
	listener.wake()
}

func (listener *webListener) wake() {
	select {
	case listener.signal <- struct{}{}:
	default:
	}
}

func (listener *webListener) Accept() (net.Conn, error) {
	for {
		listener.mu.Lock()
		if len(listener.queue) > 0 {
			conn := listener.queue[0]
			listener.queue = listener.queue[1:]
			listener.mu.Unlock()
			return conn, nil
		}
		if listener.closed {
			err := listener.err
			if err == nil {
				err = net.ErrClosed
			}
			listener.mu.Unlock()
			return nil, err
		}
		listener.mu.Unlock()
		<-listener.signal
	}
}

func (listener *webListener) Close() error {
	listener.closeOnce.Do(func() {
		listener.client.Send(websession.OpStreamClose, websession.ShellIDArgs{ID: listener.id})
		listener.fail(net.ErrClosed)
		listener.conn.mu.Lock()
		delete(listener.conn.listeners, listener.id)
		listener.conn.mu.Unlock()
	})
	return nil
}

func (listener *webListener) Addr() net.Addr { return webStringAddr(listener.address) }
