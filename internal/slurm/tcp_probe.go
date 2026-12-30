package slurm

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

//go:embed tcp_probe.py
var tcpProbe string

var (
	ErrPortRange = errors.New("invalid TCP port range")
	ErrPortsBusy = errors.New("no available listener port")
	ErrListener  = errors.New("TCP listener failed")
	ErrTCPRoute  = errors.New("no authenticated TCP route")
)

func portBounds(value string) ([2]int, bool) {
	var result [2]int
	if value == "" {
		return result, true
	}
	a, b, ok := strings.Cut(value, "-")
	if !ok || !number.MatchString(a) || !number.MatchString(b) {
		return result, false
	}
	lo, e1 := strconv.Atoi(a)
	hi, e2 := strconv.Atoi(b)
	return [2]int{lo, hi}, e1 == nil && e2 == nil && lo >= 1024 && hi >= lo && hi <= 65535
}

func ValidPortRange(value string) bool { _, ok := portBounds(value); return ok }

// The bootstrap channel carries a single script and a private credential
// bundle on stdin. Only the ready message comes back on stdout.
type listener struct {
	process  *probeAgent
	endpoint netip.AddrPort
	config   *tls.Config
}

type relayRunner interface {
	PipeRelayCommand(context.Context, string, io.Reader, io.Writer) error
}

func launchListener(ctx, lifetime context.Context, runner PipeRunner, run pipeCommand, command, script string, boot map[string]any, ports [2]int) (*listener, error) {
	config, err := listenerTLS(boot)
	if err != nil {
		return nil, err
	}
	boot["ports"] = ports
	payload, err := json.Marshal(boot)
	if err != nil {
		return nil, err
	}
	// Keep the bootstrap compatible with Python 3.6.
	command += " -I -B -u -c " + quoteProbe("import sys,base64,signal; getattr(signal,'alarm',lambda n:None)(30); exec(base64.b64decode(sys.stdin.readline()))") + " --tcp"
	if ctx.Err() != nil || lifetime.Err() != nil {
		return nil, context.Canceled
	}
	// The bootstrap pipe stays open for the listener's lifetime. Charge a
	// second slot only when a direct connection actually needs a relay.
	release, reserved := runner.TryReserveMonitorSessions(1)
	if !reserved {
		return nil, ErrSessionLimit
	}
	proc := openProcess(lifetime, run, nodeTarget{}, command, false, release)
	proc.initialized = true
	ok := false
	defer func() {
		if !ok {
			proc.close()
		}
	}()
	raw, err := proc.exchange(ctx, base64.StdEncoding.EncodeToString([]byte(script))+"\n"+string(payload))
	if err != nil {
		return nil, ErrListener
	}
	var ready struct {
		IP, Host, Job, Error string
		Port                 uint16
	}
	if json.Unmarshal(raw, &ready) != nil {
		return nil, ErrListener
	}
	switch ready.Error {
	case "ports":
		return nil, ErrPortsBusy
	case "job":
		return nil, ErrChanged
	case "":
	default:
		return nil, ErrListener
	}
	ip, err := netip.ParseAddr(ready.IP)
	if err != nil || (!ip.IsPrivate() && !ip.IsLoopback()) || ip.Zone() != "" || ready.Port < 1024 || ready.Job != boot["job"] ||
		ports[0] != 0 && (int(ready.Port) < ports[0] || int(ready.Port) > ports[1]) {
		return nil, ErrListener
	}
	if hosts, yes := boot["hosts"].([]string); yes && !matchesHost(hosts[1], ready.Host) {
		return nil, ErrChanged
	}
	ok = true
	return &listener{proc, netip.AddrPortFrom(ip, ready.Port), config}, nil
}

func (l *listener) dial(ctx context.Context, outer net.Conn) (net.Conn, error) {
	var err error
	if outer == nil {
		outer, err = (&net.Dialer{}).DialContext(ctx, "tcp", l.endpoint.String())
		if err != nil {
			return nil, err
		}
	}
	c := tls.Client(outer, l.config)
	if err = c.HandshakeContext(ctx); err != nil {
		outer.Close()
		return nil, err
	}
	return c, nil
}

type tcpRoute struct {
	node, relay *listener
	conn        net.Conn
}

func (r *tcpRoute) disconnect() {
	if r.conn != nil {
		r.conn.SetDeadline(time.Now().Add(300 * time.Millisecond))
		r.conn.Close()
		r.conn = nil
	}
}

func (r *tcpRoute) close() {
	if r.conn != nil {
		r.conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		r.conn.Write([]byte{'X'})
		r.disconnect()
	}
	if r.relay != nil {
		r.relay.process.close()
	}
	if r.node != nil {
		r.node.process.close()
	}
}

// A direct connection uses one TLS session. On a relay the outer TLS
// authenticates access to its single destination; the inner session still
// verifies the job's identity and keeps samples opaque to the relay.
func (r *tcpRoute) dial(ctx context.Context) error {
	var outer net.Conn
	var err error
	if r.relay != nil {
		outer, err = r.relay.dial(ctx, nil)
		if err != nil {
			return err
		}
	}
	r.conn, err = r.node.dial(ctx, outer)
	return err
}

func (r *tcpRoute) request(ctx context.Context, op byte) ([]byte, error) {
	if r.conn == nil {
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := r.dial(dialCtx)
		cancel()
		if err != nil {
			return nil, ErrTCPRoute
		}
	}
	c := r.conn
	end, _ := ctx.Deadline()
	c.SetDeadline(end)
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer stop()
	if _, err := c.Write([]byte{op}); err != nil {
		return nil, err
	}
	var size [4]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > 3<<20 {
		return nil, ErrFormat
	}
	data := make([]byte, n)
	_, err := io.ReadFull(c, data)
	return data, err
}

func (r *tcpRoute) check(ctx context.Context, job string) error {
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := r.request(call, 'I')
	if err != nil || string(data) != job {
		r.disconnect()
		return ErrTCPRoute
	}
	return nil
}

func (r *tcpRoute) start(ctx, lifetime context.Context, runner PipeRunner, job string, t nodeTarget, addr nodeAddress, opts MonitorOptions) error {
	ports, _ := portBounds(opts.PortRange)
	boot := map[string]any{"job": job, "hosts": []string{addr.address, addr.hostname}, "gpu": len(t.minors) > 0}
	var err error
	r.node, err = launchListener(ctx, lifetime, runner, runner.PipeCommand, stepCommand(job, t)+pythonCommand(opts.Python), nodeProbe+"\n"+tcpProbe, boot, ports)
	if err != nil {
		return err
	}
	// Never let a remote announcement redirect a connection to this computer.
	if !r.node.endpoint.Addr().IsPrivate() {
		return ErrListener
	}
	if r.check(ctx, job) == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	run := runner.PipeCommand
	if hop, ok := runner.(relayRunner); ok {
		run = hop.PipeRelayCommand
	}
	dest := r.node.endpoint
	relayBoot := map[string]any{"job": job, "target": []any{dest.Addr().String(), dest.Port()}}
	r.relay, err = launchListener(ctx, lifetime, runner, run, pythonCommand(opts.Python), tcpProbe, relayBoot, ports)
	if err != nil {
		return err
	}
	if !r.relay.endpoint.Addr().IsPrivate() {
		return ErrListener
	}
	return r.check(ctx, job)
}

type tcpResult struct {
	sample *NodeSample
	err    error
}
type tcpRequest struct {
	ctx    context.Context
	result chan tcpResult
}
type tcpSampler struct {
	target   nodeTarget
	stop     context.CancelFunc
	requests chan tcpRequest
	done     chan struct{}
	err      error // published by closing done
}

// Bound simultaneous Python launches, including multi-node allocations.
var tcpStarts = make(chan struct{}, 4)

// A single goroutine owns the route, including reconnects and heartbeats.
// Refreshes cannot start a second listener for the same watch.
func startTCP(lifetime context.Context, r PipeRunner, id string, t nodeTarget, addr nodeAddress, opts MonitorOptions) *tcpSampler {
	ctx, stop := context.WithCancel(lifetime)
	s := &tcpSampler{target: t, stop: stop, requests: make(chan tcpRequest), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer stop()
		var route tcpRoute
		defer route.close()
		select {
		case tcpStarts <- struct{}{}:
		case <-ctx.Done():
			s.err = ctx.Err()
			return
		}
		boot, cancel := context.WithTimeout(ctx, 18*time.Second)
		s.err = route.start(boot, ctx, r, id, t, addr, opts)
		cancel()
		<-tcpStarts
		if s.err != nil {
			return
		}
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				s.err = ctx.Err()
				return
			case <-route.node.process.done:
				s.err = ErrListener
				return
			case <-ticker.C:
				ping, end := context.WithTimeout(ctx, 5*time.Second)
				b, err := route.request(ping, 'P')
				end()
				if err != nil || string(b) != "pong" {
					route.disconnect()
				}
			case req := <-s.requests:
				call, end := context.WithTimeout(req.ctx, 12*time.Second)
				cancelOnClose := context.AfterFunc(ctx, end)
				raw, err := route.request(call, 'S')
				if err != nil && call.Err() == nil {
					route.disconnect()
					raw, err = route.request(call, 'S')
				}
				cancelOnClose()
				end()
				var part *NodeSample
				if err == nil {
					var reply probeReply
					reply, err = parseRawProbe(raw, id, t.minors)
					if err == nil {
						part, err = stepSample(reply, id, t, addr.hostname)
					}
				}
				req.result <- tcpResult{part, err}
			}
		}
	}()
	return s
}

func (s *tcpSampler) sample(ctx context.Context) (*NodeSample, error) {
	req := tcpRequest{ctx, make(chan tcpResult, 1)}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, s.err
	case s.requests <- req:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-req.result:
		return result.sample, result.err
	}
}

func (w *StepWatch) sampleTCP(ctx context.Context, parts map[string]*NodeSample) error {
	type part struct {
		host string
		node *NodeSample
		err  error
	}
	results := make(chan part, len(w.tcp))
	for _, a := range w.tcp {
		go func() {
			n, err := a.sample(ctx)
			results <- part{a.target.host, n, err}
		}()
	}
	for range w.tcp {
		p := <-results
		if p.err != nil {
			return p.err
		}
		parts[p.host] = p.node
	}
	return nil
}
