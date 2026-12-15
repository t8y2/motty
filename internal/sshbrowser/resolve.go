package sshbrowser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/portforward"
)

// PipeFunc runs one long-lived command on the SSH host, the way a script
// would, reading stdin and writing stdout, until it exits or ctx ends.
type PipeFunc func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) error

// The browser asks the proxy for names, and sshd resolves the name of a
// forwarded channel with a blocking lookup in the loop that serves every
// channel of the connection. On a host whose first nameserver does not answer,
// each name then stops the terminal and every page for the resolver's timeout,
// one name after another.
//
// So the proxy looks names up with one helper command on the SSH host, which
// sshd runs in a process of its own, and opens channels to the addresses the
// host gives, in its order. A slow name then holds up only the pages that need
// it. A host that cannot run the helper leaves names to sshd, as before.
const (
	// helperStartTimeout is how long the helper may take to say it is ready.
	helperStartTimeout = 15 * time.Second
	// lookupTimeout is how long one name may take.
	lookupTimeout = 30 * time.Second
	// foundTTL and missingTTL are how long a lookup is remembered.
	foundTTL   = time.Minute
	missingTTL = 10 * time.Second
	// getentNotFound is getent's exit status for a name it cannot find.
	getentNotFound = 2
	// helperReady is the first line the helper prints.
	helperReady = "motty-resolve 1"
)

// helperScript reads one request a line, "id name", and answers each in the
// background: a line "id address" for each address getent gives, then
// "= id status". The id ties an answer to its request, so the late answer of a
// lookup that timed out is not taken for a newer lookup of the same name. The
// names are lookupNames, so they need no quoting, and the script has no single
// quote and no newline so that it fits in one, for any login shell. getent's
// output is taken whole before it is printed a line at a time, and a line is
// one write, so the answers of names looked up at once do not mix in a line.
const helperScript = `command -v getent >/dev/null 2>&1 || exit 127; ` +
	`echo "` + helperReady + `"; ` +
	`while read -r id name; do { ` +
	`out=$(getent ahosts "$name"); code=$?; ` +
	`printf "%s\n" "$out" | while IFS= read -r line; do [ -n "$line" ] && printf "%s %s\n" "$id" "${line%%[ 	]*}"; done; ` +
	`printf "= %s %s\n" "$id" "$code"; ` +
	`} </dev/null & done; wait`

// helperCommand runs the script with sh whatever the login shell is.
const helperCommand = "exec /bin/sh -c '" + helperScript + "'"

// errNoLookup means the host cannot look names up for the proxy, so the name
// is left to sshd.
var errNoLookup = errors.New("the SSH host cannot look up names")

// resolver opens the browser's streams, keeping name lookups out of sshd.
type resolver struct {
	dial portforward.DialFunc
	pipe PipeFunc
	now  func() time.Time

	startTimeout time.Duration
	nameTimeout  time.Duration

	startOnce sync.Once
	readyOnce sync.Once
	ready     chan struct{} // closed when the helper is ready or has failed
	ctx       context.Context
	cancel    context.CancelFunc
	input     *io.PipeWriter

	mu      sync.Mutex
	failed  bool
	nextID  uint64
	lookups map[string]*lookup // by name
	pending map[uint64]*lookup // lookups the helper has not answered, by id
}

// lookup is one name's lookup: in progress until done closes, then its result.
type lookup struct {
	id        uint64
	name      string
	found     []string // addresses read so far
	done      chan struct{}
	addresses []string
	err       error
	expires   time.Time
	timer     *time.Timer // fires when the lookup times out; stopped when answered
}

func newResolver(dial portforward.DialFunc, pipe PipeFunc) *resolver {
	ctx, cancel := context.WithCancel(context.Background())
	return &resolver{
		dial: dial,
		pipe: pipe,
		now:  time.Now,

		startTimeout: helperStartTimeout,
		nameTimeout:  lookupTimeout,

		ready:   make(chan struct{}),
		ctx:     ctx,
		cancel:  cancel,
		lookups: make(map[string]*lookup),
		pending: make(map[uint64]*lookup),
	}
}

// Close stops the helper.
func (resolver *resolver) Close() {
	resolver.cancel()
	resolver.mu.Lock()
	input := resolver.input
	resolver.mu.Unlock()
	if input != nil {
		_ = input.Close()
	}
}

// DialContext opens a stream to address.
func (resolver *resolver) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || resolver.pipe == nil || net.ParseIP(host) != nil || !lookupName(host) {
		return resolver.dial(ctx, network, address)
	}
	addresses, err := resolver.resolve(ctx, host)
	if errors.Is(err, errNoLookup) {
		return resolver.dial(ctx, network, address)
	}
	if err != nil {
		return nil, err
	}
	var last error
	prohibited := false
	for _, ip := range addresses {
		conn, err := resolver.dial(ctx, network, net.JoinHostPort(ip, port))
		if err == nil {
			return conn, nil
		}
		last = err
		var refused *ssh.OpenChannelError
		prohibited = prohibited || errors.As(err, &refused) && refused.Reason == ssh.Prohibited
		if ctx.Err() != nil {
			return nil, last
		}
	}
	if prohibited {
		// A PermitOpen rule names the host, not its address.
		return resolver.dial(ctx, network, address)
	}
	if loopbackOnly(addresses) && hostsLoopbackName(host) {
		// getent leaves out the loopback addresses of a family the host has
		// no other address of, such as ::1 on a host without IPv6, and sshd
		// would try them. These localhost names are in the hosts file, which
		// sshd reads at once; other DNS names can point at 127.0.0.1 without
		// being in it, and handing them to sshd would stall it again.
		return resolver.dial(ctx, network, address)
	}
	return nil, last
}

// resolve returns the addresses of host. Callers asking for the same name at
// once share one lookup.
func (resolver *resolver) resolve(ctx context.Context, host string) ([]string, error) {
	resolver.startOnce.Do(resolver.start)
	select {
	case <-resolver.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	key := strings.ToLower(host)
	resolver.mu.Lock()
	if resolver.failed {
		resolver.mu.Unlock()
		return nil, errNoLookup
	}
	current := resolver.lookups[key]
	if current != nil {
		select {
		case <-current.done:
			if resolver.now().After(current.expires) {
				current = nil
			}
		default:
		}
	}
	if current == nil {
		now := resolver.now()
		for name, entry := range resolver.lookups {
			select {
			case <-entry.done:
				if now.After(entry.expires) {
					delete(resolver.lookups, name)
				}
			default:
			}
		}
		resolver.nextID++
		current = &lookup{id: resolver.nextID, name: key, done: make(chan struct{})}
		resolver.lookups[key] = current
		resolver.pending[current.id] = current
		expiring := current
		current.timer = time.AfterFunc(resolver.nameTimeout, func() {
			resolver.finish(expiring, nil, &net.DNSError{Err: "lookup timed out", Name: host, IsTimeout: true}, missingTTL)
		})
		input := resolver.input
		resolver.mu.Unlock()
		if _, err := fmt.Fprintf(input, "%d %s\n", current.id, key); err != nil {
			resolver.fail()
		}
	} else {
		resolver.mu.Unlock()
	}
	select {
	case <-current.done:
		return current.addresses, current.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// start runs the helper and reads its answers until it ends.
func (resolver *resolver) start() {
	input, inputWriter := io.Pipe()
	output, outputWriter := io.Pipe()
	resolver.mu.Lock()
	resolver.input = inputWriter
	resolver.mu.Unlock()
	go func() {
		err := resolver.pipe(resolver.ctx, helperCommand, input, outputWriter)
		_ = outputWriter.CloseWithError(err)
		_ = input.Close()
	}()
	timer := time.AfterFunc(resolver.startTimeout, resolver.fail)
	go func() {
		defer resolver.fail()
		scanner := bufio.NewScanner(output)
		readyNow := false
		for scanner.Scan() {
			line := scanner.Text()
			if !readyNow {
				if strings.TrimSpace(line) != helperReady {
					// A server that answers commands with its own menu.
					return
				}
				readyNow = true
				timer.Stop()
				resolver.readyOnce.Do(func() { close(resolver.ready) })
				continue
			}
			resolver.answer(line)
		}
	}()
}

// answer takes one line of the helper's output.
func (resolver *resolver) answer(line string) {
	fields := strings.Fields(line)
	if len(fields) == 3 && fields[0] == "=" {
		id, _ := strconv.ParseUint(fields[1], 10, 64)
		code, _ := strconv.Atoi(fields[2])
		resolver.mu.Lock()
		current := resolver.pending[id]
		var addresses []string
		if current != nil {
			addresses = current.found
		}
		resolver.mu.Unlock()
		if current == nil {
			return
		}
		switch {
		case code == 0 && len(addresses) > 0:
			resolver.finish(current, addresses, nil, foundTTL)
		case code == 0 || code == getentNotFound:
			resolver.finish(current, nil, &net.DNSError{Err: "no such host", Name: current.name, IsNotFound: true}, missingTTL)
		default:
			resolver.finish(current, nil, errNoLookup, 0)
		}
		return
	}
	if len(fields) != 2 || net.ParseIP(fields[1]) == nil {
		return
	}
	id, _ := strconv.ParseUint(fields[0], 10, 64)
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	current := resolver.pending[id]
	if current == nil || slices.Contains(current.found, fields[1]) {
		return
	}
	current.found = append(current.found, fields[1])
}

// finish records the result of a lookup still in progress.
func (resolver *resolver) finish(current *lookup, addresses []string, err error, ttl time.Duration) {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	select {
	case <-current.done:
		return
	default:
	}
	delete(resolver.pending, current.id)
	if current.timer != nil {
		current.timer.Stop()
	}
	current.addresses, current.err = addresses, err
	current.expires = resolver.now().Add(ttl)
	close(current.done)
}

// fail leaves every name to sshd from now on: the helper did not start or
// has ended. Lookups in progress are left to sshd too.
func (resolver *resolver) fail() {
	resolver.mu.Lock()
	if resolver.failed {
		resolver.mu.Unlock()
		return
	}
	resolver.failed = true
	pending := make([]*lookup, 0, len(resolver.pending))
	for _, current := range resolver.pending {
		pending = append(pending, current)
	}
	resolver.mu.Unlock()
	resolver.readyOnce.Do(func() { close(resolver.ready) })
	for _, current := range pending {
		resolver.finish(current, nil, errNoLookup, 0)
	}
	resolver.cancel()
}

// loopbackOnly reports whether every address is a loopback address.
func loopbackOnly(addresses []string) bool {
	for _, address := range addresses {
		if ip := net.ParseIP(address); ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return len(addresses) > 0
}

// hostsLoopbackName reports whether name is one of the standard loopback names
// that hosts files define. Only those are known to resolve without a DNS query
// in sshd; a DNS name with an A record pointing at 127.0.0.1 is not.
func hostsLoopbackName(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "localhost", "localhost.localdomain", "localhost4", "localhost6", "ip6-localhost", "ip6-loopback":
		return true
	}
	return false
}

// lookupName reports whether host is a name the helper may carry: letters,
// digits, dots, hyphens and underscores, as host names and the names in a
// hosts file use. Anything else is left to sshd.
func lookupName(host string) bool {
	if host == "" || len(host) > 253 || host[0] == '-' {
		return false
	}
	for index := 0; index < len(host); index++ {
		switch c := host[index]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}
