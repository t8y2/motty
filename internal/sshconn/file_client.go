package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/keyidentity"
)

// fileDialTimeout caps how long FileClient spends opening a dedicated auxiliary
// transport before falling back to the primary SSH connection.
const fileDialTimeout = 10 * time.Second

// fileAuthSnapshot holds the verified host key and non-interactive credentials
// captured during the target endpoint's primary handshake, so FileClient can
// open a separate auxiliary TCP/SSH transport for bulk file transfers without
// prompting the user or trusting a different host key.
type fileAuthSnapshot struct {
	method         string
	hostKey        []byte
	hostKeyType    string
	signers        []ssh.Signer
	password       string
	hasPassword    bool
	kbdQuestion    string
	kbdAnswer      string
	hasKbdAnswer   bool
	partialSuccess bool
}

func (a *fileAuthSnapshot) recordHostKey(key ssh.PublicKey) {
	if a == nil || key == nil {
		return
	}
	a.hostKey = append([]byte(nil), key.Marshal()...)
	a.hostKeyType = key.Type()
}

func (a *fileAuthSnapshot) recordSigners(signers []ssh.Signer) {
	if a == nil {
		return
	}
	var reusable []ssh.Signer
	for _, s := range signers {
		if s == nil {
			continue
		}
		if _, isPendingSK := s.(*pendingSecurityKeySigner); isPendingSK {
			continue
		}
		if keyidentity.IsSecurityKey(s.PublicKey()) {
			continue
		}
		reusable = append(reusable, s)
	}
	a.signers = reusable
}

func (a *fileAuthSnapshot) recordPassword(password string) {
	if a == nil {
		return
	}
	a.password = password
	a.hasPassword = true
}

func (a *fileAuthSnapshot) recordInteractive(round int, questions []string, echo []bool, answers []string) {
	if a == nil {
		return
	}
	if round == 1 && len(questions) == 1 && len(echo) == 1 && len(answers) == 1 && !echo[0] {
		a.kbdQuestion = questions[0]
		a.kbdAnswer = answers[0]
		a.hasKbdAnswer = true
		return
	}
	// Multi-round or multi-question interactive auth (OTP/2FA, menus, password
	// change) must never be replayed automatically.
	a.kbdQuestion = ""
	a.kbdAnswer = ""
	a.hasKbdAnswer = false
}

func (a *fileAuthSnapshot) markPartialSuccess() {
	if a == nil {
		return
	}
	a.partialSuccess = true
}

func (a fileAuthSnapshot) canReplay() bool {
	if len(a.hostKey) == 0 || a.partialSuccess {
		return false
	}
	switch a.method {
	case "publickey":
		return len(a.signers) > 0
	case "password":
		return a.hasPassword
	case "keyboard-interactive":
		return a.hasKbdAnswer
	default:
		return false
	}
}

func (a fileAuthSnapshot) authMethods() []ssh.AuthMethod {
	switch a.method {
	case "publickey":
		if len(a.signers) > 0 {
			return []ssh.AuthMethod{ssh.PublicKeys(a.signers...)}
		}
	case "keyboard-interactive":
		if a.hasKbdAnswer {
			wantQuestion := a.kbdQuestion
			answer := a.kbdAnswer
			var rounds int
			var answered bool
			return []ssh.AuthMethod{ssh.KeyboardInteractive(func(_, _ string, questions []string, echo []bool) ([]string, error) {
				rounds++
				if rounds > maxInteractiveRounds {
					return nil, errors.New("sshconn: file transport exceeded interactive rounds")
				}
				if len(questions) == 0 {
					return nil, nil
				}
				if !answered && len(questions) == 1 && len(echo) == 1 && !echo[0] && questions[0] == wantQuestion {
					answered = true
					return []string{answer}, nil
				}
				return nil, errors.New("sshconn: file transport requires interactive authentication")
			})}
		}
	case "password":
		if a.hasPassword {
			return []ssh.AuthMethod{ssh.Password(a.password)}
		}
	}
	return nil
}

// FileClient returns an authenticated SSH client for file transfers (SFTP,
// SCP). When this connection carries an interactive shell, FileClient lazily
// opens a dedicated auxiliary SSH transport to the same target so bulk file
// uploads do not saturate the shell's TCP send buffer and delay keystroke echo.
//
// If a dedicated transport cannot be opened silently (for example, because the
// server requires multi-factor/OTP auth, uses a hardware security key, or
// refuses a second connection), FileClient falls back cleanly to SessionClient.
func (conn *Conn) FileClient(ctx context.Context) (*ssh.Client, error) {
	primary, err := conn.SessionClient(ctx)
	if err != nil {
		return nil, err
	}
	owner := conn.transport()
	if !owner.wantsDedicatedFileClient() {
		return primary, nil
	}
	owner.fileMu.Lock()
	defer owner.fileMu.Unlock()
	if owner.fileClosed || owner.ctx.Err() != nil {
		return nil, ErrCanceled
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if owner.fileClient != nil {
		return owner.fileClient, nil
	}
	if owner.fileFallback {
		return primary, nil
	}
	client, dialErr := owner.dialFileClient(ctx)
	if dialErr != nil {
		if owner.fileClosed || owner.ctx.Err() != nil {
			return nil, ErrCanceled
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		owner.fileFallback = true
		return primary, nil
	}
	owner.fileClient = client
	go func() {
		_ = client.Wait()
		owner.fileMu.Lock()
		if owner.fileClient == client {
			owner.fileClient = nil
		}
		owner.fileMu.Unlock()
	}()
	return client, nil
}

func (conn *Conn) wantsDedicatedFileClient() bool {
	if !conn.config.PrimaryShell && !conn.hasShell.Load() {
		return false
	}
	if conn.config.interactiveOnly() || conn.interactiveOnlySession() {
		return false
	}
	if len(conn.config.ProxyJumps) > 0 {
		return false
	}
	conn.mu.Lock()
	auth := conn.fileAuth
	conn.mu.Unlock()
	return auth.canReplay()
}

func (conn *Conn) dialFileClient(ctx context.Context) (*ssh.Client, error) {
	conn.mu.Lock()
	auth := conn.fileAuth
	conn.mu.Unlock()
	if !auth.canReplay() {
		return nil, errors.New("sshconn: no replayable credentials for file transport")
	}

	timeout := fileDialTimeout
	if conn.config.DialTimeout > 0 && conn.config.DialTimeout < timeout {
		timeout = conn.config.DialTimeout
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
		case <-conn.ctx.Done():
			cancel()
		case <-conn.fileStop:
			cancel()
		}
	}()

	target := Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}.normalized()
	address := target.address()

	var (
		socket net.Conn
		err    error
	)
	switch {
	case conn.config.TargetDialContext != nil:
		socket, err = conn.config.TargetDialContext(dialCtx, target)
		if err != nil {
			if socket != nil {
				_ = socket.Close()
			}
			return nil, err
		}
		if socket == nil {
			return nil, errors.New("sshconn: target dialer returned no connection")
		}
	case conn.config.Proxy.Uses(address):
		socket, err = conn.config.Proxy.DialAs(dialCtx, timeout, address, target.User)
		if err != nil {
			return nil, err
		}
	default:
		dialer := tcpDialer(timeout)
		socket, err = dialer.DialContext(dialCtx, "tcp", address)
		if err != nil {
			return nil, err
		}
	}

	if keepAlive := conn.keepAliveFor(target); keepAlive.Interval > 0 {
		_ = ConfigureTCPKeepAlive(socket, keepAlive)
	}

	wanted := conn.config.Algorithms[address]
	keyExchanges := wanted.KeyExchanges
	if len(keyExchanges) == 0 {
		keyExchanges = defaultKeyExchanges()
	}
	pinnedKey := auth.hostKey
	var preferredHostKeys []string
	if auth.hostKeyType == ssh.KeyAlgoRSA {
		preferredHostKeys = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	} else if auth.hostKeyType != "" {
		preferredHostKeys = []string{auth.hostKeyType}
	}
	clientConfig := &ssh.ClientConfig{
		Config: ssh.Config{
			KeyExchanges: keyExchanges,
			Ciphers:      wanted.Ciphers,
			MACs:         wanted.MACs,
		},
		User: target.User,
		Auth: auth.authMethods(),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if !bytes.Equal(key.Marshal(), pinnedKey) {
				return fmt.Errorf("%w: file transport host key mismatch", ErrHostKeyChanged)
			}
			return nil
		},
		HostKeyAlgorithms: hostKeyAlgorithms(preferredHostKeys, wanted.HostKeys),
		ClientVersion:     "SSH-2.0-Motty",
	}

	stop := context.AfterFunc(dialCtx, func() { _ = socket.Close() })
	defer stop()

	sshConn, channels, requests, err := ssh.NewClientConn(socket, address, clientConfig)
	if err != nil {
		_ = socket.Close()
		return nil, err
	}
	return ssh.NewClient(sshConn, channels, requests), nil
}

func (conn *Conn) closeFileClient() {
	conn.fileStopOnce.Do(func() {
		if conn.fileStop != nil {
			close(conn.fileStop)
		}
	})
	conn.fileMu.Lock()
	conn.fileClosed = true
	client := conn.fileClient
	conn.fileClient = nil
	conn.fileMu.Unlock()
	if client != nil {
		_ = client.Close()
	}
}
