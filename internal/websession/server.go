//go:build !js

package websession

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/sshfiles"
	"motty/internal/termsize"
)

// Service is the relay-side session service. One HTTP upgrade makes one
// session: the browser's Connection adapter and this service own one
// sshconn.Conn, its shells, file backends and forwarded streams.
type Service struct {
	// Upgrader upgrades the HTTP request. A nil Upgrader allows any origin, as
	// the spike's relay does; a deployment can set its own.
	Upgrader *websocket.Upgrader
	// StoredKey and StoredCertificate answer the identity references the
	// browser sends. Nil skips stored identities, as sshconn does.
	StoredKey         func(ref string) ([]byte, error)
	StoredCertificate func(ref string) ([]byte, error)
	// SecurityKeyAgent prepares hardware security-key agents on the server.
	SecurityKeyAgent func(sshconn.SecurityKeyRequest) (string, func(), error)
	// KnownHostsPath overrides the path in the browser request even when it is
	// empty; it is where the relay keeps trusted host keys.
	KnownHostsPath string
	// AllowDial, when set, decides whether dial_direct may reach a target from
	// the relay host. Nil allows every address, as a loopback or trusted
	// deployment does.
	AllowDial func(network, address string) bool

	shareMu     sync.Mutex
	shareOwners map[string]*serverSession

	tunnelMu sync.Mutex
	tunnels  map[string]*serverSession
}

// registerTunnel makes one live session available to the relay's remote
// desktop service, which opens its desktop TCP stream through that SSH
// connection.
func (service *Service) registerTunnel(id string, session *serverSession) {
	service.tunnelMu.Lock()
	if service.tunnels == nil {
		service.tunnels = map[string]*serverSession{}
	}
	service.tunnels[id] = session
	service.tunnelMu.Unlock()
}

func (service *Service) unregisterTunnel(id string) {
	service.tunnelMu.Lock()
	delete(service.tunnels, id)
	service.tunnelMu.Unlock()
}

// DialTunnel opens a TCP stream through the authenticated SSH connection of a
// live session, for a remote desktop opened on the relay through that gateway.
func (service *Service) DialTunnel(ctx context.Context, id, shellRelay, network, address string) (net.Conn, error) {
	service.tunnelMu.Lock()
	session := service.tunnels[id]
	service.tunnelMu.Unlock()
	if session == nil {
		return nil, errors.New("websession: tunnel session is not available")
	}
	session.mu.Lock()
	conn := session.conn
	session.mu.Unlock()
	if conn == nil {
		return nil, errors.New("websession: tunnel session is not connected")
	}
	if shellRelay != "" {
		return conn.DialShellContext(ctx, shellRelay, address)
	}
	return conn.DialContext(ctx, network, address)
}

// addShare records a one-time token that lets another session attach to owner.
func (service *Service) addShare(token string, owner *serverSession) {
	service.shareMu.Lock()
	if service.shareOwners == nil {
		service.shareOwners = map[string]*serverSession{}
	}
	service.shareOwners[token] = owner
	service.shareMu.Unlock()
}

// takeShare consumes a token, returning the session whose transport to share.
func (service *Service) takeShare(token string) *serverSession {
	service.shareMu.Lock()
	owner := service.shareOwners[token]
	delete(service.shareOwners, token)
	service.shareMu.Unlock()
	return owner
}

// dropShares removes every outstanding token owned by session.
func (service *Service) dropShares(session *serverSession) {
	service.shareMu.Lock()
	for token, owner := range service.shareOwners {
		if owner == session {
			delete(service.shareOwners, token)
		}
	}
	service.shareMu.Unlock()
}

// ServeHTTP upgrades the request and runs one session until the browser closes
// the stream.
func (service *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	upgrader := service.Upgrader
	if upgrader == nil {
		upgrader = &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	service.serve(&wsStream{conn: conn})
}

// wsStream makes gorilla/websocket usable as an io.ReadWriter byte stream. The
// browser's wsconn sends each Write as a binary message and concatenates
// incoming messages, so both directions are byte streams.
type wsStream struct {
	conn *websocket.Conn
	mu   sync.Mutex
	buf  []byte
}

func (stream *wsStream) Read(p []byte) (int, error) {
	for len(stream.buf) == 0 {
		kind, data, err := stream.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		if kind != websocket.BinaryMessage && kind != websocket.TextMessage {
			continue
		}
		stream.buf = data
	}
	n := copy(p, stream.buf)
	stream.buf = stream.buf[n:]
	return n, nil
}

func (stream *wsStream) Write(p []byte) (int, error) {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if err := stream.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// serverSession owns the state of one browser connection.
type serverSession struct {
	service *Service
	framer  *Framer
	ctx     context.Context
	cancel  context.CancelFunc
	id      string

	conn *sshconn.Conn

	nextID atomic.Uint32
	wake   chan struct{}

	mu        sync.Mutex
	closed    bool
	shells    map[uint32]*serverShell
	streams   map[uint32]*serverStream
	listeners map[uint32]*serverListener
	sftp      map[uint32]sftpclient.Remote
	files     map[uint32]*serverFile
	cancels   map[uint32]context.CancelFunc
}

func (service *Service) serve(stream *wsStream) {
	ctx, cancel := context.WithCancel(context.Background())
	idBytes := make([]byte, 18)
	_, _ = rand.Read(idBytes)
	id := base64.RawURLEncoding.EncodeToString(idBytes)
	session := &serverSession{
		service:   service,
		framer:    NewFramer(stream),
		ctx:       ctx,
		cancel:    cancel,
		id:        id,
		wake:      make(chan struct{}, 1),
		shells:    map[uint32]*serverShell{},
		streams:   map[uint32]*serverStream{},
		listeners: map[uint32]*serverListener{},
		sftp:      map[uint32]sftpclient.Remote{},
		files:     map[uint32]*serverFile{},
		cancels:   map[uint32]context.CancelFunc{},
	}
	service.registerTunnel(id, session)
	defer service.unregisterTunnel(id)
	defer session.shutdown()
	for {
		envelope, err := session.framer.ReadFrame(session.onData)
		if err != nil {
			return
		}
		if envelope.Op == "" {
			continue
		}
		if envelope.ID == 0 {
			session.handleControl(envelope.Op, envelope.Args)
			continue
		}
		if envelope.Op == "connect" {
			session.handleRPC(envelope.ID, envelope.Op, envelope.Args)
			continue
		}
		go session.handleRPC(envelope.ID, envelope.Op, envelope.Args)
	}
}

func (session *serverSession) shutdown() {
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		return
	}
	session.closed = true
	shells := make([]*serverShell, 0, len(session.shells))
	for _, shell := range session.shells {
		shells = append(shells, shell)
	}
	streams := make([]*serverStream, 0, len(session.streams))
	for _, stream := range session.streams {
		streams = append(streams, stream)
	}
	listeners := make([]*serverListener, 0, len(session.listeners))
	for _, listener := range session.listeners {
		listeners = append(listeners, listener)
	}
	remotes := make([]sftpclient.Remote, 0, len(session.sftp))
	for _, remote := range session.sftp {
		remotes = append(remotes, remote)
	}
	files := make([]*serverFile, 0, len(session.files))
	for _, file := range session.files {
		files = append(files, file)
	}
	cancels := make([]context.CancelFunc, 0, len(session.cancels))
	for _, cancel := range session.cancels {
		cancels = append(cancels, cancel)
	}
	session.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	for _, file := range files {
		_ = file.Close()
	}
	for _, remote := range remotes {
		_ = remote.Close()
	}
	for _, listener := range listeners {
		listener.close()
	}
	for _, stream := range streams {
		stream.close()
	}
	for _, shell := range shells {
		shell.shell.Close()
	}
	session.service.dropShares(session)
	if session.conn != nil {
		session.conn.Cancel()
	}
	session.cancel()
}

func (session *serverSession) allocateID() uint32 {
	for {
		id := session.nextID.Add(1)
		if id != 0 {
			return id
		}
	}
}

func (session *serverSession) writeEnvelope(envelope Envelope) {
	_ = session.framer.WriteJSON(envelope)
}

func (session *serverSession) sendEvent(event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	session.writeEnvelope(Envelope{Event: event, Data: payload})
}

func (session *serverSession) respond(id uint64, result any, err error) {
	var payload json.RawMessage
	if result != nil {
		encoded, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			session.writeEnvelope(Envelope{ID: id, Error: EncodeError(marshalErr)})
			return
		}
		payload = encoded
	}
	if err != nil {
		session.writeEnvelope(Envelope{ID: id, Result: payload, Error: EncodeError(err)})
		return
	}
	session.writeEnvelope(Envelope{ID: id, Result: payload})
}

func (session *serverSession) notify() {
	select {
	case session.wake <- struct{}{}:
	default:
	}
}

func (session *serverSession) pumpStatus() {
	for {
		select {
		case <-session.ctx.Done():
			return
		case <-session.wake:
			if session.conn == nil {
				continue
			}
			session.sendEvent(EventStatus, StatusFromSSH(session.conn.Status()))
		}
	}
}

func (session *serverSession) handleControl(op string, raw json.RawMessage) {
	switch op {
	case "trust":
		var args ActionArgs
		_ = json.Unmarshal(raw, &args)
		if session.conn != nil {
			session.conn.TrustHostKey(args.Save)
		}
	case "reject":
		if session.conn != nil {
			session.conn.RejectHostKey()
		}
	case "submit_password":
		var args ActionArgs
		_ = json.Unmarshal(raw, &args)
		if session.conn != nil {
			session.conn.SubmitPassword(args.Password)
		}
	case "submit_reusable_password":
		var args ActionArgs
		_ = json.Unmarshal(raw, &args)
		if session.conn != nil {
			session.conn.SubmitReusablePassword(args.Password)
		}
	case "submit_answers":
		var args ActionArgs
		_ = json.Unmarshal(raw, &args)
		if session.conn != nil {
			session.conn.SubmitAnswers(args.Answers)
		}
	case "submit_key_passphrase":
		var args ActionArgs
		_ = json.Unmarshal(raw, &args)
		if session.conn != nil {
			session.conn.SubmitKeyPassphrase(args.Passphrase)
		}
	case "skip_identity":
		if session.conn != nil {
			session.conn.SkipIdentity()
		}
	case "cancel":
		if session.conn != nil {
			session.conn.Cancel()
		}
	case "resize":
		var args ShellResizeArgs
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		session.mu.Lock()
		shell := session.shells[args.ID]
		session.mu.Unlock()
		if shell != nil {
			shell.shell.Resize(termsize.Size{
				Cols: args.Cols, Rows: args.Rows,
				PixelWidth: args.PixelWidth, PixelHeight: args.PixelHeight,
			})
		}
	case OpStreamClose:
		var args ShellIDArgs
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		session.closeStream(args.ID)
	case OpStreamCancel:
		var args ShellIDArgs
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		session.cancelStream(args.ID)
	}
}

func (session *serverSession) cancelStream(id uint32) {
	session.mu.Lock()
	cancel := session.cancels[id]
	session.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (session *serverSession) closeStream(id uint32) {
	session.mu.Lock()
	shell := session.shells[id]
	delete(session.shells, id)
	stream := session.streams[id]
	delete(session.streams, id)
	listener := session.listeners[id]
	delete(session.listeners, id)
	file := session.files[id]
	delete(session.files, id)
	cancel := session.cancels[id]
	delete(session.cancels, id)
	session.mu.Unlock()
	if shell != nil {
		shell.shell.Close()
	}
	if stream != nil {
		stream.close()
	}
	if listener != nil {
		listener.close()
	}
	if file != nil {
		_ = file.Close()
	}
	if cancel != nil {
		cancel()
	}
}

func (session *serverSession) onData(id uint32, data []byte) {
	session.mu.Lock()
	shell := session.shells[id]
	stream := session.streams[id]
	session.mu.Unlock()
	if shell != nil {
		shell.shell.Write(data)
		return
	}
	if stream != nil {
		stream.write(data)
	}
}

func (session *serverSession) handleRPC(id uint64, op string, raw json.RawMessage) {
	result, after, err := session.dispatch(op, raw)
	session.respond(id, result, err)
	if after != nil {
		after()
	}
}

func (session *serverSession) dispatch(op string, raw json.RawMessage) (any, func(), error) {
	if op == "connect" {
		return session.connect(raw)
	}
	if op == "attach_share" {
		return session.attachShare(raw)
	}
	if op == "dial_direct" {
		return session.dialDirect(raw)
	}
	if session.conn == nil {
		return nil, nil, errors.New("websession: not connected")
	}
	switch op {
	case "open_shell":
		return session.openShell(raw)
	case "open_sftp":
		return session.openSFTP(raw)
	case "run_command":
		var args ExecArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		var (
			output []byte
			err    error
		)
		useSudo := args.Sudo || args.Password != ""
		switch {
		case useSudo && len(args.Input) > 0:
			output, err = session.conn.RunSudoCommandInput(session.ctx, args.Command, args.Input, args.Password, args.Limit)
		case useSudo:
			output, err = session.conn.RunSudoCommand(session.ctx, args.Command, args.Password, args.Limit)
		case len(args.Input) > 0:
			output, err = session.conn.RunCommandInput(session.ctx, args.Command, args.Input, args.Limit)
		default:
			output, err = session.conn.RunCommand(session.ctx, args.Command, args.Limit)
		}
		return RunCommandResult{Output: output}, nil, err
	case "exec":
		var args ExecArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		result, err := session.conn.Exec(session.ctx, args.Command, args.Limit)
		if err != nil && len(result.Output) == 0 && len(result.Stdout) == 0 && len(result.Stderr) == 0 {
			return nil, nil, err
		}
		return ExecResult{
			Output: result.Output, Stdout: result.Stdout, Stderr: result.Stderr,
			Truncated: result.Truncated, ExitCode: result.ExitCode,
		}, nil, err
	case "stream_command":
		return session.streamCommand(raw)
	case "dial":
		return session.dial(raw)
	case "listen":
		return session.listen(raw)
	case "ping":
		duration, err := session.conn.Ping(session.ctx)
		if err != nil {
			return nil, nil, err
		}
		return PingResult{Duration: duration}, nil, nil
	case "share":
		return session.createShare()
	case "probe_shell":
		path, kind, err := session.conn.ProbeShellResult(session.ctx)
		return ProbeShellResult{Path: path, Kind: kind}, nil, err
	case "upload_integration":
		var args UploadIntegrationArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		line, err := session.conn.UploadIntegration(session.ctx, args.ShellPath, args.Token, args.Directory)
		return IntegrationLineResult{Line: line}, nil, err
	case "pty_integration":
		var args PtyIntegrationArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		line, ok := session.conn.PtyShellIntegration(args.Token, args.Directory)
		return PtyIntegrationResult{Line: line, OK: ok}, nil, nil
	case "probe_user_shell":
		var args ProbeUserShellArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		return ProbeUserShellResult{Path: session.conn.ProbeUserShell(session.ctx, args.User)}, nil, nil
	case "debug_trace":
		return DebugTraceResult{Trace: session.conn.DebugTrace()}, nil, nil
	}
	if len(op) > 5 && op[:5] == "sftp_" {
		return session.sftpOp(op, raw)
	}
	return nil, nil, fmt.Errorf("websession: unknown operation %q", op)
}

func (session *serverSession) connect(raw json.RawMessage) (any, func(), error) {
	if session.conn != nil {
		return nil, nil, errors.New("websession: already connected")
	}
	var args ConnectArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	config := args.Config.SSHConfig()
	if session.service.KnownHostsPath != "" {
		config.KnownHostsPath = session.service.KnownHostsPath
	}
	// The page cannot name files here: accept-new consults this computer's
	// OpenSSH known_hosts, as a native connection does.
	config.OpenSSHKnownHosts = sshconn.OpenSSHKnownHostsFiles()
	config.StoredKey = session.service.StoredKey
	config.StoredCertificate = session.service.StoredCertificate
	config.SecurityKeyAgent = session.service.SecurityKeyAgent
	config.Notify = session.notify
	session.conn = sshconn.Dial(config)
	go session.pumpStatus()
	return ConnectResult{ID: session.id}, nil, nil
}

func (session *serverSession) createShare() (any, func(), error) {
	if session.conn == nil {
		return nil, nil, errors.New("websession: not connected")
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return nil, nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	session.service.addShare(token, session)
	return ShareResult{Token: token}, nil, nil
}

func (session *serverSession) attachShare(raw json.RawMessage) (any, func(), error) {
	if session.conn != nil {
		return nil, nil, errors.New("websession: already connected")
	}
	var args AttachShareArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	owner := session.service.takeShare(args.Token)
	if owner == nil {
		return nil, nil, errors.New("websession: share is not available")
	}
	owner.mu.Lock()
	if owner.closed || owner.conn == nil {
		owner.mu.Unlock()
		return nil, nil, sshconn.ErrNotShareable
	}
	shared, err := owner.conn.Share(session.notify)
	owner.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	session.mu.Lock()
	session.conn = shared
	session.mu.Unlock()
	after := func() {
		go session.pumpStatus()
		session.notify()
	}
	return ConnectResult{ID: session.id}, after, nil
}

func (session *serverSession) openShell(raw json.RawMessage) (any, func(), error) {
	var args OpenShellArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	config := args.Config.SSHShellConfig()
	config.Notify = nil
	shell, err := session.conn.OpenShell(config)
	if err != nil {
		return nil, nil, err
	}
	id := session.allocateID()
	entry := &serverShell{id: id, shell: shell}
	session.mu.Lock()
	session.shells[id] = entry
	session.mu.Unlock()
	after := func() {
		go session.pumpShell(entry)
	}
	return OpenShellResult{ID: id, Kind: shell.Kind()}, after, nil
}

type serverShell struct {
	id    uint32
	shell *sshconn.Shell
}

func (session *serverSession) pumpShell(entry *serverShell) {
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	entry.shell.WatchOutput(signal)
	var buffer []byte
	drain := func() {
		for {
			buffer = entry.shell.Drain(buffer[:0])
			if len(buffer) == 0 {
				return
			}
			if err := session.framer.WriteData(entry.id, buffer); err != nil {
				return
			}
		}
	}
	for {
		select {
		case <-wake:
			drain()
		case <-entry.shell.Done():
			drain()
			session.sendEvent(EventShellExit, ShellExitEvent{ID: entry.id, Error: EncodeError(entry.shell.Err())})
			return
		case <-session.ctx.Done():
			return
		}
	}
}

func (session *serverSession) openSFTP(raw json.RawMessage) (any, func(), error) {
	var args OpenSftpArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	var (
		remote sftpclient.Remote
		err    error
	)
	switch {
	case args.SCP:
		remote, err = sshfiles.OpenSCP(session.conn)
	case args.Password != "":
		remote, err = sshfiles.OpenSudoSFTP(session.conn, args.Password)
	default:
		remote, err = sshfiles.OpenSFTP(session.conn)
	}
	if err != nil {
		return nil, nil, err
	}
	id := session.allocateID()
	session.mu.Lock()
	session.sftp[id] = remote
	session.mu.Unlock()
	return OpenSftpResult{ID: id}, nil, nil
}

func (session *serverSession) sftpOp(op string, raw json.RawMessage) (any, func(), error) {
	switch op {
	case "sftp_getwd":
		remote, err := session.remoteFor(raw)
		if err != nil {
			return nil, nil, err
		}
		path, err := remote.Getwd()
		return SftpPathResult{Path: path}, nil, err
	case "sftp_readdir":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		entries, err := remote.ReadDir(args.Path)
		if err != nil {
			return nil, nil, err
		}
		result := SftpListResult{Entries: make([]FileInfo, 0, len(entries))}
		for _, entry := range entries {
			result.Entries = append(result.Entries, FileInfoFromOS(entry))
		}
		return result, nil, nil
	case "sftp_open":
		var args SftpOpenFileArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		reader, err := remote.Open(args.Path)
		if err != nil {
			return nil, nil, err
		}
		file := &serverFile{reader: reader}
		if statter, ok := reader.(interface {
			Stat() (os.FileInfo, error)
		}); ok {
			file.statter = statter
		}
		handle := session.addFile(file)
		return OpenSftpResult{ID: handle}, nil, nil
	case "sftp_open_transfer":
		var args SftpOpenFileArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		opener, ok := remote.(interface {
			OpenTransferFile(string, int) (sftpclient.TransferFile, error)
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		file, err := opener.OpenTransferFile(args.Path, args.Flags)
		if err != nil {
			return nil, nil, err
		}
		handle := session.addFile(&serverFile{transfer: file})
		return OpenSftpResult{ID: handle}, nil, nil
	case "sftp_create":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		creator, ok := remote.(interface {
			Create(string) (io.WriteCloser, error)
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		writer, err := creator.Create(args.Path)
		if err != nil {
			return nil, nil, err
		}
		handle := session.addFile(&serverFile{writer: writer})
		return OpenSftpResult{ID: handle}, nil, nil
	case "sftp_create_file":
		if err := session.createEmptyFile(raw); err != nil {
			return nil, nil, err
		}
		return struct{}{}, nil, nil
	case "sftp_lstat", "sftp_stat":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		var info os.FileInfo
		var err error
		if op == "sftp_lstat" {
			statter, ok := remote.(interface {
				Lstat(string) (os.FileInfo, error)
			})
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			info, err = statter.Lstat(args.Path)
		} else {
			statter, ok := remote.(interface {
				Stat(string) (os.FileInfo, error)
			})
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			info, err = statter.Stat(args.Path)
		}
		if err != nil {
			return nil, nil, err
		}
		wire := FileInfoFromOS(info)
		return SftpInfoResult{Info: &wire}, nil, nil
	case "sftp_readlink":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		reader, ok := remote.(interface {
			ReadLink(string) (string, error)
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		target, err := reader.ReadLink(args.Path)
		return SftpPathResult{Path: target}, nil, err
	case "sftp_symlink":
		var args SftpTwoPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		linker, ok := remote.(interface {
			Symlink(string, string) error
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		return struct{}{}, nil, linker.Symlink(args.Path, args.Path2)
	case "sftp_mkdir", "sftp_remove", "sftp_remove_directory":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		var err error
		switch op {
		case "sftp_mkdir":
			creator, ok := remote.(interface{ Mkdir(string) error })
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			err = creator.Mkdir(args.Path)
		case "sftp_remove":
			remover, ok := remote.(interface{ Remove(string) error })
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			err = remover.Remove(args.Path)
		default:
			remover, ok := remote.(interface{ RemoveDirectory(string) error })
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			err = remover.RemoveDirectory(args.Path)
		}
		return struct{}{}, nil, err
	case "sftp_rename", "sftp_posix_rename":
		var args SftpTwoPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		if op == "sftp_rename" {
			renamer, ok := remote.(interface {
				Rename(string, string) error
			})
			if !ok {
				return nil, nil, sftpclient.ErrUnsupported
			}
			return struct{}{}, nil, renamer.Rename(args.Path, args.Path2)
		}
		renamer, ok := remote.(interface {
			PosixRename(string, string) error
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		return struct{}{}, nil, renamer.PosixRename(args.Path, args.Path2)
	case "sftp_chmod":
		var args SftpModeArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		changer, ok := remote.(interface {
			Chmod(string, os.FileMode) error
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		return struct{}{}, nil, changer.Chmod(args.Path, os.FileMode(args.Mode))
	case "sftp_chown":
		var args SftpChownArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		changer, ok := remote.(interface {
			Chown(string, uint32, uint32) error
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		return struct{}{}, nil, changer.Chown(args.Path, args.UID, args.GID)
	case "sftp_chtimes":
		var args SftpTimesArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		remote, ok := session.getRemote(args.ID)
		if !ok {
			return nil, nil, errNoSftp
		}
		setter, ok := remote.(interface {
			Chtimes(string, time.Time, time.Time) error
		})
		if !ok {
			return nil, nil, sftpclient.ErrUnsupported
		}
		return struct{}{}, nil, setter.Chtimes(args.Path, args.Atime, args.Mtime)
	case "sftp_close":
		var args SftpPathArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		session.mu.Lock()
		remote := session.sftp[args.ID]
		delete(session.sftp, args.ID)
		session.mu.Unlock()
		if remote != nil {
			return struct{}{}, nil, remote.Close()
		}
		return struct{}{}, nil, nil
	case "sftp_read":
		var args SftpReadArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		data, err := file.Read(args.Length)
		if err != nil {
			return nil, nil, err
		}
		return SftpReadResult{Data: data}, nil, nil
	case "sftp_write":
		var args SftpWriteArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		n, err := file.Write(args.Data)
		return SftpCountResult{Count: n}, nil, err
	case "sftp_seek":
		var args SftpSeekArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		offset, err := file.Seek(args.Offset, args.Whence)
		return SftpSeekResult{Offset: offset}, nil, err
	case "sftp_stat_handle":
		var args SftpFileArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		info, err := file.Stat()
		if err != nil {
			return nil, nil, err
		}
		wire := FileInfoFromOS(info)
		return SftpInfoResult{Info: &wire}, nil, nil
	case "sftp_sync":
		var args SftpFileArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		return struct{}{}, nil, file.Sync()
	case "sftp_truncate":
		var args SftpTruncateArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		file := session.getFile(args.Handle)
		if file == nil {
			return nil, nil, errNoFile
		}
		return struct{}{}, nil, file.Truncate(args.Size)
	case "sftp_close_file":
		var args SftpFileArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, err
		}
		session.mu.Lock()
		file := session.files[args.Handle]
		delete(session.files, args.Handle)
		session.mu.Unlock()
		if file != nil {
			return struct{}{}, nil, file.Close()
		}
		return struct{}{}, nil, nil
	}
	return nil, nil, fmt.Errorf("websession: unknown operation %q", op)
}

var (
	errNoSftp = errors.New("websession: no such file backend")
	errNoFile = errors.New("websession: no such file handle")
)

func (session *serverSession) remoteFor(raw json.RawMessage) (sftpclient.Remote, error) {
	var args SftpPathArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	remote, ok := session.getRemote(args.ID)
	if !ok {
		return nil, errNoSftp
	}
	return remote, nil
}

func (session *serverSession) getRemote(id uint32) (sftpclient.Remote, bool) {
	session.mu.Lock()
	remote, ok := session.sftp[id]
	session.mu.Unlock()
	return remote, ok
}

func (session *serverSession) addFile(file *serverFile) uint32 {
	id := session.allocateID()
	session.mu.Lock()
	session.files[id] = file
	session.mu.Unlock()
	return id
}

func (session *serverSession) getFile(id uint32) *serverFile {
	session.mu.Lock()
	file := session.files[id]
	session.mu.Unlock()
	return file
}

func (session *serverSession) createEmptyFile(raw json.RawMessage) error {
	var args SftpPathArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	remote, ok := session.getRemote(args.ID)
	if !ok {
		return errNoSftp
	}
	if creator, ok := remote.(interface{ CreateFile(string) error }); ok {
		return creator.CreateFile(args.Path)
	}
	opener, ok := remote.(interface {
		OpenTransferFile(string, int) (sftpclient.TransferFile, error)
	})
	if !ok {
		return sftpclient.ErrUnsupported
	}
	file, err := opener.OpenTransferFile(args.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	return file.Close()
}

// serverFile is one open remote file, either a read stream or a seekable
// transfer handle.
type serverFile struct {
	reader   io.ReadCloser
	writer   io.WriteCloser
	transfer sftpclient.TransferFile
	statter  interface{ Stat() (os.FileInfo, error) }
}

func (file *serverFile) Read(length int) ([]byte, error) {
	if length <= 0 {
		length = 32 << 10
	}
	if file.transfer != nil {
		buffer := make([]byte, length)
		n, err := file.transfer.Read(buffer)
		if n > 0 {
			return buffer[:n], nil
		}
		return nil, err
	}
	if file.reader != nil {
		buffer := make([]byte, length)
		n, err := file.reader.Read(buffer)
		if n > 0 {
			return buffer[:n], nil
		}
		return nil, err
	}
	return nil, sftpclient.ErrUnsupported
}

func (file *serverFile) Write(data []byte) (int, error) {
	if file.transfer != nil {
		return file.transfer.Write(data)
	}
	if file.writer != nil {
		return file.writer.Write(data)
	}
	return 0, sftpclient.ErrUnsupported
}

func (file *serverFile) Seek(offset int64, whence int) (int64, error) {
	if file.transfer != nil {
		return file.transfer.Seek(offset, whence)
	}
	return 0, sftpclient.ErrUnsupported
}

func (file *serverFile) Stat() (os.FileInfo, error) {
	if file.transfer != nil {
		return file.transfer.Stat()
	}
	if file.statter != nil {
		return file.statter.Stat()
	}
	return nil, sftpclient.ErrUnsupported
}

func (file *serverFile) Sync() error {
	if file.transfer != nil {
		return file.transfer.Sync()
	}
	return nil
}

func (file *serverFile) Truncate(size int64) error {
	if file.transfer != nil {
		return file.transfer.Truncate(size)
	}
	return sftpclient.ErrUnsupported
}

func (file *serverFile) Close() error {
	switch {
	case file.transfer != nil:
		return file.transfer.Close()
	case file.writer != nil:
		return file.writer.Close()
	case file.reader != nil:
		return file.reader.Close()
	}
	return nil
}

func (session *serverSession) streamCommand(raw json.RawMessage) (any, func(), error) {
	var args StreamCommandArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(session.ctx)
	id := session.allocateID()
	session.mu.Lock()
	session.cancels[id] = cancel
	session.mu.Unlock()
	after := func() {
		go func() {
			line := func(line []byte) bool {
				if ctx.Err() != nil {
					return false
				}
				if writeErr := session.framer.WriteData(id, line); writeErr != nil {
					return false
				}
				return true
			}
			var err error
			useSudo := args.Sudo || args.Password != ""
			switch {
			case useSudo && len(args.Input) > 0 && args.SkipLongLines:
				err = errors.New("websession: sudo stdin streaming cannot skip long lines")
			case useSudo && len(args.Input) > 0:
				err = session.conn.StreamSudoCommandInput(ctx, args.Command, args.Input, args.Password, args.Limit, line)
			case useSudo && args.SkipLongLines:
				err = session.conn.StreamSudoCommandSkippingLongLines(ctx, args.Command, args.Password, args.Limit, line)
			case useSudo:
				err = session.conn.StreamSudoCommand(ctx, args.Command, args.Password, args.Limit, line)
			case len(args.Input) > 0:
				err = session.conn.StreamCommandInput(ctx, args.Command, args.Input, args.Limit, line)
			case args.SkipLongLines:
				err = session.conn.StreamCommandSkippingLongLines(ctx, args.Command, args.Limit, line)
			default:
				err = session.conn.StreamCommand(ctx, args.Command, args.Limit, line)
			}
			session.mu.Lock()
			delete(session.cancels, id)
			session.mu.Unlock()
			cancel()
			if err != nil && errors.Is(err, context.Canceled) {
				err = nil
			}
			session.sendEvent(EventStreamDone, StreamDoneEvent{Stream: id, Error: EncodeError(err)})
		}()
	}
	return StreamOpenResult{Stream: id}, after, nil
}

func (session *serverSession) dial(raw json.RawMessage) (any, func(), error) {
	var args DialArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(session.ctx)
	var (
		conn net.Conn
		err  error
	)
	if args.Shell {
		conn, err = session.conn.DialShellContext(ctx, args.Network, args.Address)
	} else {
		conn, err = session.conn.DialContext(ctx, args.Network, args.Address)
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	id := session.allocateID()
	stream := newServerStream(session, id, conn, cancel)
	session.mu.Lock()
	session.streams[id] = stream
	session.mu.Unlock()
	after := func() { stream.start() }
	return StreamOpenResult{Stream: id}, after, nil
}

// dialDirect opens a TCP stream directly from the relay host, not through the
// SSH connection. It stands in for the browser's own network when a remote
// forward's destination must be dialed from the client side.
func (session *serverSession) dialDirect(raw json.RawMessage) (any, func(), error) {
	var args DialArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	if args.Network == "" {
		args.Network = "tcp"
	}
	ctx, cancel := context.WithCancel(session.ctx)
	if session.service.AllowDial != nil && !session.service.AllowDial(args.Network, args.Address) {
		cancel()
		return nil, nil, errors.New("websession: target not allowed")
	}
	dialer := net.Dialer{Timeout: 10 * time.Second, KeepAlive: -1}
	conn, err := dialer.DialContext(ctx, args.Network, args.Address)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	id := session.allocateID()
	stream := newServerStream(session, id, conn, cancel)
	session.mu.Lock()
	session.streams[id] = stream
	session.mu.Unlock()
	after := func() { stream.start() }
	return StreamOpenResult{Stream: id}, after, nil
}

func (session *serverSession) listen(raw json.RawMessage) (any, func(), error) {
	var args ListenArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, err
	}
	listener, err := session.conn.Listen(args.Network, args.Address)
	if err != nil {
		return nil, nil, err
	}
	id := session.allocateID()
	entry := &serverListener{id: id, listener: listener, session: session}
	session.mu.Lock()
	session.listeners[id] = entry
	session.mu.Unlock()
	after := func() { go entry.acceptLoop() }
	return ListenResult{Listener: id, Address: listener.Addr().String()}, after, nil
}

// serverStream carries one net.Conn over the session mux. Data frames for its
// id travel in both directions; the reader sends EventStreamDone when the
// remote side ends.
type serverStream struct {
	session *serverSession
	id      uint32
	conn    net.Conn
	cancel  context.CancelFunc
	once    sync.Once
	done    chan struct{}
	writeIn chan []byte
}

func newServerStream(session *serverSession, id uint32, conn net.Conn, cancel context.CancelFunc) *serverStream {
	return &serverStream{
		session: session,
		id:      id,
		conn:    conn,
		cancel:  cancel,
		done:    make(chan struct{}),
		writeIn: make(chan []byte, 64),
	}
}

func (stream *serverStream) start() {
	go stream.readLoop()
	go stream.writeLoop()
}

func (stream *serverStream) write(data []byte) {
	if len(data) == 0 {
		return
	}
	copyOf := append([]byte(nil), data...)
	select {
	case stream.writeIn <- copyOf:
	case <-stream.done:
	}
}

func (stream *serverStream) writeLoop() {
	for {
		select {
		case data := <-stream.writeIn:
			if _, err := stream.conn.Write(data); err != nil {
				stream.fail(err)
				return
			}
		case <-stream.done:
			return
		}
	}
}

func (stream *serverStream) readLoop() {
	buffer := make([]byte, 32<<10)
	for {
		n, err := stream.conn.Read(buffer)
		if n > 0 {
			if writeErr := stream.session.framer.WriteData(stream.id, buffer[:n]); writeErr != nil {
				stream.fail(writeErr)
				return
			}
		}
		if err != nil {
			stream.finish(err)
			return
		}
	}
}

func (stream *serverStream) fail(err error) {
	stream.session.mu.Lock()
	delete(stream.session.streams, stream.id)
	stream.session.mu.Unlock()
	stream.session.sendEvent(EventStreamDone, StreamDoneEvent{Stream: stream.id, Error: EncodeError(err)})
	stream.close()
}

func (stream *serverStream) finish(err error) {
	stream.session.mu.Lock()
	_, stillOpen := stream.session.streams[stream.id]
	delete(stream.session.streams, stream.id)
	stream.session.mu.Unlock()
	if stillOpen {
		var wire *WireError
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			wire = EncodeError(err)
		}
		stream.session.sendEvent(EventStreamDone, StreamDoneEvent{Stream: stream.id, Error: wire})
	}
	stream.close()
}

func (stream *serverStream) close() {
	stream.once.Do(func() {
		close(stream.done)
		_ = stream.conn.Close()
		if stream.cancel != nil {
			stream.cancel()
		}
	})
}

// serverListener accepts remote connections and turns each one into a stream.
type serverListener struct {
	id       uint32
	listener net.Listener
	session  *serverSession
	once     sync.Once
}

func (listener *serverListener) close() {
	listener.once.Do(func() {
		_ = listener.listener.Close()
	})
}

func (listener *serverListener) acceptLoop() {
	for {
		conn, err := listener.listener.Accept()
		if err != nil {
			listener.session.mu.Lock()
			_, stillOpen := listener.session.listeners[listener.id]
			delete(listener.session.listeners, listener.id)
			listener.session.mu.Unlock()
			if stillOpen {
				listener.session.sendEvent(EventStreamDone, StreamDoneEvent{
					Stream: listener.id,
					Error:  EncodeError(err),
				})
			}
			return
		}
		id := listener.session.allocateID()
		stream := newServerStream(listener.session, id, conn, nil)
		listener.session.mu.Lock()
		listener.session.streams[id] = stream
		listener.session.mu.Unlock()
		listener.session.sendEvent(EventAccept, AcceptEvent{Listener: listener.id, Stream: id})
		stream.start()
	}
}
