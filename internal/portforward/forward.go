// Package portforward runs explicitly requested TCP forwards over an
// authenticated SSH connection.
package portforward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DialFunc opens one stream to the configured destination.
type DialFunc func(context.Context, string, string) (net.Conn, error)

// ListenFunc opens a listener through an authenticated transport.
type ListenFunc func(string, string) (net.Listener, error)

// Mode selects how accepted local connections choose their remote destination.
type Mode uint8

const (
	ModeLocal Mode = iota
	ModeSOCKS5
	ModeHTTPConnect
	ModeRemote
	ModeRemoteSOCKS5
	// ModeADBForward and ModeADBReverse are carried out by the adb server
	// (`adb forward` / `adb reverse`), not by Start: they name the kind of a
	// saved forward that travels over an Android device link.
	ModeADBForward
	ModeADBReverse
)

// IsADB reports whether mode is carried out by adb rather than by Start.
func (mode Mode) IsADB() bool {
	return mode == ModeADBForward || mode == ModeADBReverse
}

// ListensRemotely reports whether a mode opens its listener on the SSH server
// through Listen instead of on this computer.
func ListensRemotely(mode Mode) bool {
	return mode == ModeRemote || mode == ModeRemoteSOCKS5
}

// UsesClientDestination reports whether clients choose each stream's
// destination through a proxy handshake instead of a fixed Destination.
func UsesClientDestination(mode Mode) bool {
	return mode == ModeSOCKS5 || mode == ModeHTTPConnect || mode == ModeRemoteSOCKS5
}

// Config describes one TCP listener and how it selects destinations.
type Config struct {
	ListenAddress string
	Destination   string
	Mode          Mode
	MaxStreams    int
	// AllowNonLoopback accepts a listen address that is not a loopback IP,
	// including a wildcard such as 0.0.0.0. Set it only for an address the user
	// chose on this device; never for a listener this code places by itself, and
	// never for an address that only arrived from another machine's
	// configuration.
	AllowNonLoopback bool
	Listen           ListenFunc
	// ListenLocal opens the listener of every mode that does not listen
	// remotely on this client's side. Nil binds with this machine's network
	// stack; a page, which has none, supplies the listener of the machine
	// serving it.
	ListenLocal ListenFunc
	Dial        DialFunc
	Notify      func()
}

// Status is a consistent snapshot of a running forward.
type Status struct {
	Version       uint64
	ListenAddress string
	Listening     bool
	Active        int
	Accepted      uint64
	Uploaded      uint64
	Downloaded    uint64
	LastError     error
	Closed        bool
}

// Forward owns one TCP listener and the streams accepted from it.
type Forward struct {
	listener    net.Listener
	destination string
	mode        Mode
	dial        DialFunc
	notify      func()
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	closeOnce   sync.Once
	wait        sync.WaitGroup
	streams     chan struct{}

	mu     sync.Mutex
	status Status
	peers  map[*peer]struct{}
}

type peer struct {
	local  net.Conn
	remote net.Conn
}

type closeWriter interface {
	CloseWrite() error
}

// Start binds a TCP listener and begins forwarding accepted streams.
// ListenAddress must contain a literal IP address, never a host name, so an
// accidental configuration cannot expose a service to a name that later
// resolves somewhere else. Unless AllowNonLoopback is set, the IP must be a
// loopback address and may not be a wildcard. Modes that listen remotely bind
// through Listen; every other mode binds on the local machine.
func Start(config Config) (*Forward, error) {
	if config.Dial == nil {
		return nil, errors.New("portforward: no remote dialer")
	}
	if err := validateListenAddress(config.ListenAddress, config.AllowNonLoopback); err != nil {
		return nil, fmt.Errorf("portforward: listen address: %w", err)
	}
	switch config.Mode {
	case ModeLocal, ModeRemote:
		if err := validateDestination(config.Destination); err != nil {
			return nil, fmt.Errorf("portforward: destination: %w", err)
		}
		if config.Mode == ModeRemote && config.Listen == nil {
			return nil, errors.New("portforward: no remote listener")
		}
	case ModeSOCKS5, ModeHTTPConnect, ModeRemoteSOCKS5:
		if config.Destination != "" {
			return nil, errors.New("portforward: proxy destination must be selected by the client")
		}
		if config.Mode == ModeRemoteSOCKS5 && config.Listen == nil {
			return nil, errors.New("portforward: no remote listener")
		}
	default:
		return nil, fmt.Errorf("portforward: unsupported mode %d", config.Mode)
	}
	listen := net.Listen
	if ListensRemotely(config.Mode) {
		listen = config.Listen
	} else if config.ListenLocal != nil {
		listen = config.ListenLocal
	}
	listener, err := listen("tcp", config.ListenAddress)
	if err != nil {
		return nil, fmt.Errorf("portforward: listen on %s: %w", config.ListenAddress, err)
	}
	var streams chan struct{}
	if config.MaxStreams > 0 {
		streams = make(chan struct{}, config.MaxStreams)
	}
	ctx, cancel := context.WithCancel(context.Background())
	forward := &Forward{
		listener: listener, destination: config.Destination, mode: config.Mode, dial: config.Dial, notify: config.Notify,
		ctx: ctx, cancel: cancel, done: make(chan struct{}), peers: make(map[*peer]struct{}), streams: streams,
	}
	forward.status = Status{Version: 1, ListenAddress: listener.Addr().String(), Listening: true}
	forward.wait.Add(1)
	go forward.accept()
	return forward, nil
}

// Status returns the current listener and transfer counters.
func (forward *Forward) Status() Status {
	forward.mu.Lock()
	defer forward.mu.Unlock()
	return forward.status
}

// Done is closed after Close has stopped the listener and every active stream.
func (forward *Forward) Done() <-chan struct{} { return forward.done }

// Close stops accepting and closes every active local and remote stream. It is
// safe to call more than once.
func (forward *Forward) Close() {
	forward.closeOnce.Do(func() {
		forward.cancel()
		forward.stopListening()
		forward.mu.Lock()
		forward.status.Closed = true
		forward.status.Version++
		peers := make([]peer, 0, len(forward.peers))
		for connection := range forward.peers {
			peers = append(peers, *connection)
		}
		forward.mu.Unlock()
		listenerClosed := make(chan struct{})
		go func() {
			_ = forward.listener.Close()
			close(listenerClosed)
		}()
		// Close every local socket before waiting for any SSH close reply.
		for _, connection := range peers {
			local := connection.local
			if ListensRemotely(forward.mode) {
				local = connection.remote
			}
			if local != nil {
				_ = local.Close()
			}
		}
		for _, connection := range peers {
			remote := connection.remote
			if ListensRemotely(forward.mode) {
				remote = connection.local
			}
			if remote != nil {
				_ = remote.Close()
			}
		}
		<-listenerClosed
		forward.wait.Wait()
		close(forward.done)
		forward.wake()
	})
}

// CloseAsync frees local listeners immediately. Remote listener cancellation
// also runs in the background because SSH may wait for the server's reply.
func (forward *Forward) CloseAsync() {
	forward.cancel()
	forward.stopListening()
	if !ListensRemotely(forward.mode) {
		_ = forward.listener.Close()
	}
	go forward.Close()
}

func (forward *Forward) accept() {
	defer forward.wait.Done()
	defer forward.stopListening()
	for {
		local, err := forward.listener.Accept()
		if err != nil {
			forward.acceptError(err)
			return
		}
		connection := &peer{local: local}
		forward.mu.Lock()
		if forward.status.Closed {
			forward.mu.Unlock()
			_ = local.Close()
			return
		}
		if forward.streams != nil {
			select {
			case forward.streams <- struct{}{}:
			default:
				forward.mu.Unlock()
				_ = local.Close()
				continue
			}
		}
		forward.peers[connection] = struct{}{}
		forward.status.Active++
		forward.status.Accepted++
		forward.status.Version++
		forward.wait.Add(1)
		forward.mu.Unlock()
		forward.wake()
		go forward.serve(connection)
	}
}

func (forward *Forward) stopListening() {
	forward.mu.Lock()
	changed := forward.status.Listening
	if changed {
		forward.status.Listening = false
		forward.status.Version++
	}
	forward.mu.Unlock()
	if changed {
		forward.wake()
	}
}

func (forward *Forward) serve(connection *peer) {
	defer forward.wait.Done()
	if forward.streams != nil {
		defer func() { <-forward.streams }()
	}
	destination := forward.destination
	localReader := io.Reader(connection.local)
	switch forward.mode {
	case ModeSOCKS5, ModeRemoteSOCKS5:
		var err error
		destination, err = readSOCKS5Request(connection.local, connection.local)
		if err != nil {
			_ = connection.local.Close()
			forward.finish(connection, 0, 0, err)
			return
		}
	case ModeHTTPConnect:
		reader := bufio.NewReaderSize(connection.local, httpConnectBufferSize)
		var err error
		destination, err = readHTTPConnectRequest(reader, connection.local)
		if err != nil {
			_ = connection.local.Close()
			forward.finish(connection, 0, 0, err)
			return
		}
		localReader = reader
	}
	remote, err := forward.dial(forward.ctx, "tcp", destination)
	if err != nil {
		if forward.ctx.Err() == nil {
			switch forward.mode {
			case ModeSOCKS5, ModeRemoteSOCKS5:
				_ = writeSOCKS5Reply(connection.local, socks5ReplyForError(err))
			case ModeHTTPConnect:
				_ = writeHTTPConnectReply(connection.local, httpConnectReplyForError(err))
			}
		}
		_ = connection.local.Close()
		forward.finish(connection, 0, 0, err)
		return
	}
	forward.mu.Lock()
	if forward.status.Closed {
		forward.mu.Unlock()
		_ = connection.local.Close()
		_ = remote.Close()
		forward.finish(connection, 0, 0, nil)
		return
	}
	connection.remote = remote
	forward.mu.Unlock()
	var replyErr error
	switch forward.mode {
	case ModeSOCKS5, ModeRemoteSOCKS5:
		replyErr = writeSOCKS5Reply(connection.local, socks5ReplySucceeded)
	case ModeHTTPConnect:
		replyErr = writeHTTPConnectReply(connection.local, httpConnectReplySuccess)
	}
	if replyErr != nil {
		_ = connection.local.Close()
		_ = remote.Close()
		forward.finish(connection, 0, 0, replyErr)
		return
	}
	forward.mu.Lock()
	clearedError := forward.status.LastError != nil
	if clearedError {
		forward.status.LastError = nil
		forward.status.Version++
	}
	forward.mu.Unlock()
	if clearedError {
		forward.wake()
	}

	uploadedBytes, downloadedBytes := forward.relay(connection, localReader, remote)
	if ListensRemotely(forward.mode) {
		uploadedBytes, downloadedBytes = downloadedBytes, uploadedBytes
	}
	// Once the stream is connected, how its endpoints end it—a close, a reset,
	// or a broken pipe after one side has gone—belongs to that connection and
	// leaves the forward itself healthy.
	forward.finish(connection, uploadedBytes, downloadedBytes, nil)
}

// relay copies both directions until each one ends and closes both
// connections. A direction that ends cleanly half-closes the connection it
// writes to, so the opposite direction can still deliver its bytes; a failed
// direction, or a listener side that cannot half-close, ends both at once. The
// returned counts are bytes sent from the listener side to the destination and
// bytes received back.
func (forward *Forward) relay(connection *peer, localReader io.Reader, remote net.Conn) (uploaded, downloaded uint64) {
	type directionResult struct {
		bytes  int64
		upload bool
	}
	results := make(chan directionResult, 2)
	closeBoth := func() {
		_ = connection.local.Close()
		_ = remote.Close()
	}
	relayDirection := func(destination net.Conn, source io.Reader, upload bool) {
		count, err := io.Copy(destination, source)
		switch {
		case err != nil:
			closeBoth()
		case halfClose(destination):
			// The opposite direction may still deliver bytes.
		case !upload:
			// The listener side cannot half-close, so the stream is over
			// even if the destination could still take upload bytes.
			closeBoth()
		}
		results <- directionResult{bytes: count, upload: upload}
	}
	go relayDirection(remote, localReader, true)
	go relayDirection(connection.local, remote, false)
	for range 2 {
		result := <-results
		if result.upload {
			uploaded = uint64(result.bytes)
		} else {
			downloaded = uint64(result.bytes)
		}
	}
	closeBoth()
	return uploaded, downloaded
}

// halfClose reports the end of a connection's write side when it can carry
// that signal. It reports whether the opposite direction can keep going.
func halfClose(connection net.Conn) bool {
	writer, ok := connection.(closeWriter)
	return ok && writer.CloseWrite() == nil
}

func (forward *Forward) finish(connection *peer, uploaded, downloaded uint64, err error) {
	forward.mu.Lock()
	if _, ok := forward.peers[connection]; ok {
		delete(forward.peers, connection)
		forward.status.Active--
	}
	forward.status.Uploaded += uploaded
	forward.status.Downloaded += downloaded
	if err != nil && !forward.status.Closed {
		forward.status.LastError = err
	}
	forward.status.Version++
	forward.mu.Unlock()
	forward.wake()
}

func (forward *Forward) acceptError(err error) {
	forward.mu.Lock()
	if !forward.status.Closed && !errors.Is(err, net.ErrClosed) {
		forward.status.LastError = err
		forward.status.Version++
		forward.mu.Unlock()
		forward.wake()
		return
	}
	forward.mu.Unlock()
}

func (forward *Forward) wake() {
	if forward.notify != nil {
		forward.notify()
	}
}

func validateListenAddress(address string, allowNonLoopback bool) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return errors.New("expected host:port")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return errors.New("port must be 0-65535")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return errors.New("listener must use a literal IP address")
	}
	if !allowNonLoopback && (ip.IsUnspecified() || !ip.IsLoopback()) {
		return errors.New("listener must use a literal loopback address unless non-loopback listening is allowed")
	}
	return nil
}

// MaxDestinationHostBytes bounds a forward destination host as entered.
const MaxDestinationHostBytes = 1024

// ValidDestinationHost reports whether host can name a forward destination:
// non-empty, within MaxDestinationHostBytes, valid UTF-8, and free of
// whitespace and control characters. IPv4, IPv6 and host names are accepted
// as written.
func ValidDestinationHost(host string) bool {
	if host == "" || len(host) > MaxDestinationHostBytes || !utf8.ValidString(host) {
		return false
	}
	return !strings.ContainsFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func validateDestination(address string) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return errors.New("expected host:port")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("port must be 1-65535")
	}
	return nil
}
