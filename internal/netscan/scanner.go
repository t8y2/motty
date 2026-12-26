package netscan

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultProbePorts are the common service ports probed during host discovery
// so alive hosts are detected without raw-socket privileges and SSH / RDP / VNC
// services are surfaced immediately.
var DefaultProbePorts = []uint16{22, 3389, 5900, 80, 443, 445, 23, 21, 8080}

const (
	defaultNetworkTimeout     = 450 * time.Millisecond
	defaultPortTimeout        = 600 * time.Millisecond
	defaultBannerTimeout      = 150 * time.Millisecond
	defaultResolveTimeout     = 500 * time.Millisecond
	defaultNetworkConcurrency = 24
	defaultPortConcurrency    = 64
	defaultMaxDialSockets     = 96
)

// PortResult describes a single open TCP port found on a target host.
type PortResult struct {
	Port     uint16
	Service  string
	Protocol Protocol
	Banner   string
	RTT      time.Duration
}

// HostResult describes an alive host discovered by the network scanner.
type HostResult struct {
	IP        netip.Addr
	Hostname  string
	MAC       string
	RTT       time.Duration
	OpenPorts []PortResult
}

// PrimaryPort returns the first open port matching any of the requested
// protocols in preference order.
func (h HostResult) PrimaryPort(protocols ...Protocol) (PortResult, bool) {
	for _, want := range protocols {
		for _, p := range h.OpenPorts {
			if p.Protocol == want {
				return p, true
			}
		}
	}
	return PortResult{}, false
}

// NetworkScanOptions configures ScanNetwork. Zero fields use sensible local
// defaults.
type NetworkScanOptions struct {
	ProbePorts       []uint16
	Timeout          time.Duration
	BannerTimeout    time.Duration
	Concurrency      int
	MaxSockets       int
	ResolveHostnames bool
	LookupMAC        bool

	// Injectable hooks for deterministic tests.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	LookupAddr  func(ctx context.Context, addr string) ([]string, error)
	ReadARP     func(ctx context.Context) map[netip.Addr]string
	LocalInfo   func() (map[netip.Addr]string, []netip.Prefix)
}

// PortScanOptions configures ScanPorts. Zero fields use sensible local defaults.
type PortScanOptions struct {
	Timeout       time.Duration
	BannerTimeout time.Duration
	Concurrency   int

	// Injectable hooks for deterministic tests.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	LookupHost  func(ctx context.Context, host string) ([]string, error)
}

// ScanNetwork probes targets locally using TCP discovery (treating open ports
// and active TCP RST responses as alive), optional reverse-DNS lookup, and
// local OS ARP cache inspection for MAC addresses.
//
// onProgress and onHost are optional callbacks invoked as targets complete.
// Results are returned sorted by IP address.
func ScanNetwork(
	ctx context.Context,
	targets []netip.Addr,
	opts NetworkScanOptions,
	onProgress func(done, total int),
	onHost func(HostResult),
) ([]HostResult, error) {
	if len(targets) == 0 {
		return nil, ErrEmptyTarget
	}
	probePorts := opts.ProbePorts
	if len(probePorts) == 0 {
		probePorts = DefaultProbePorts
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultNetworkTimeout
	}
	bannerTimeout := opts.BannerTimeout
	if bannerTimeout <= 0 {
		bannerTimeout = defaultBannerTimeout
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = defaultNetworkConcurrency
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}
	maxSockets := opts.MaxSockets
	if maxSockets <= 0 {
		maxSockets = defaultMaxDialSockets
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		var dialer net.Dialer
		dialFn = dialer.DialContext
	}
	lookupAddr := opts.LookupAddr
	if lookupAddr == nil {
		lookupAddr = net.DefaultResolver.LookupAddr
	}
	readARP := opts.ReadARP
	if readARP == nil {
		readARP = readARPTable
	}
	localInfoFn := opts.LocalInfo
	if localInfoFn == nil {
		localInfoFn = localInterfaceInfo
	}

	localMACs, localPrefixes := localInfoFn()
	localHostname, _ := os.Hostname()

	sockSem := make(chan struct{}, maxSockets)
	jobs := make(chan netip.Addr, concurrency)

	var (
		mu       sync.Mutex
		found    = make(map[netip.Addr]HostResult)
		doneCnt  atomic.Int64
		total    = len(targets)
		wg       sync.WaitGroup
		cbMu     sync.Mutex
		emitHost = func(h HostResult) {
			if onHost != nil {
				cbMu.Lock()
				onHost(h)
				cbMu.Unlock()
			}
		}
		emitProgress = func(done int) {
			if onProgress != nil {
				cbMu.Lock()
				onProgress(done, total)
				cbMu.Unlock()
			}
		}
	)

	worker := func() {
		defer wg.Done()
		for ip := range jobs {
			if ctx.Err() != nil {
				return
			}
			res, alive := probeHost(ctx, ip, probePorts, timeout, bannerTimeout, sockSem, dialFn, localMACs)
			if alive && ctx.Err() == nil {
				if opts.ResolveHostnames {
					res.Hostname = resolveHostname(ctx, ip, lookupAddr)
				}
				if res.Hostname == "" {
					if _, isLocal := localMACs[ip]; isLocal || ip.IsLoopback() {
						res.Hostname = localHostname
					}
				}
				mu.Lock()
				found[ip] = res
				mu.Unlock()
				emitHost(res)
			}
			done := int(doneCnt.Add(1))
			emitProgress(done)
		}
	}

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go worker()
	}

	for _, ip := range targets {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return sortedHosts(found), ctx.Err()
		case jobs <- ip:
		}
	}
	close(jobs)
	wg.Wait()

	if ctx.Err() != nil {
		return sortedHosts(found), ctx.Err()
	}

	// Enrich alive hosts with MAC addresses from the local ARP cache, and also
	// surface LAN hosts on directly connected subnets whose ARP entry resolved
	// during our sweep even when all probed TCP ports were silently filtered.
	if opts.LookupMAC {
		if arp := readARP(ctx); len(arp) > 0 {
			targetSet := make(map[netip.Addr]struct{}, len(targets))
			for _, t := range targets {
				targetSet[t.Unmap()] = struct{}{}
			}
			for ip, mac := range arp {
				ip = ip.Unmap()
				if _, targeted := targetSet[ip]; !targeted {
					continue
				}
				if existing, ok := found[ip]; ok {
					if existing.MAC == "" {
						existing.MAC = mac
						found[ip] = existing
						emitHost(existing)
					}
					continue
				}
				if onLocalSubnet(ip, localPrefixes) && ctx.Err() == nil {
					host := HostResult{
						IP:  ip,
						MAC: mac,
					}
					if opts.ResolveHostnames {
						host.Hostname = resolveHostname(ctx, ip, lookupAddr)
					}
					found[ip] = host
					emitHost(host)
				}
			}
		}
	}

	return sortedHosts(found), ctx.Err()
}

// ScanPorts scans TCP ports on a single host (IP or hostname) using local TCP
// connect probes. Open ports are labeled with well-known service names and
// passive banner protocol detection (SSH / VNC).
func ScanPorts(
	ctx context.Context,
	host string,
	ports []uint16,
	opts PortScanOptions,
	onProgress func(done, total int),
	onPort func(PortResult),
) (string, []PortResult, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", nil, ErrEmptyTarget
	}
	if len(ports) == 0 {
		return "", nil, ErrEmptyPorts
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultPortTimeout
	}
	bannerTimeout := opts.BannerTimeout
	if bannerTimeout <= 0 {
		bannerTimeout = defaultBannerTimeout
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = defaultPortConcurrency
	}
	if concurrency > len(ports) {
		concurrency = len(ports)
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		var dialer net.Dialer
		dialFn = dialer.DialContext
	}
	lookupHost := opts.LookupHost
	if lookupHost == nil {
		lookupHost = net.DefaultResolver.LookupHost
	}

	resolvedIP, err := resolveTargetHost(ctx, host, lookupHost)
	if err != nil {
		return "", nil, err
	}

	jobs := make(chan uint16, concurrency)
	var (
		mu      sync.Mutex
		results []PortResult
		doneCnt atomic.Int64
		total   = len(ports)
		wg      sync.WaitGroup
		cbMu    sync.Mutex
	)

	worker := func() {
		defer wg.Done()
		for port := range jobs {
			if ctx.Err() != nil {
				return
			}
			res, open := probePort(ctx, resolvedIP, port, timeout, bannerTimeout, dialFn)
			if open {
				mu.Lock()
				results = append(results, res)
				mu.Unlock()
				if onPort != nil {
					cbMu.Lock()
					onPort(res)
					cbMu.Unlock()
				}
			}
			done := int(doneCnt.Add(1))
			if onProgress != nil {
				cbMu.Lock()
				onProgress(done, total)
				cbMu.Unlock()
			}
		}
	}

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go worker()
	}

	for _, port := range ports {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			sortPortResults(results)
			return resolvedIP, results, ctx.Err()
		case jobs <- port:
		}
	}
	close(jobs)
	wg.Wait()

	sortPortResults(results)
	return resolvedIP, results, ctx.Err()
}

func probeHost(
	ctx context.Context,
	ip netip.Addr,
	ports []uint16,
	timeout time.Duration,
	bannerTimeout time.Duration,
	sockSem chan struct{},
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	localMACs map[netip.Addr]string,
) (HostResult, bool) {
	ip = ip.Unmap()
	localMAC, isLocal := localMACs[ip]
	alive := isLocal || ip.IsLoopback()

	var (
		mu     sync.Mutex
		open   []PortResult
		minRTT time.Duration
		hasRTT bool
		wg     sync.WaitGroup
	)

	recordRTT := func(d time.Duration) {
		if !hasRTT || d < minRTT {
			minRTT = d
			hasRTT = true
		}
	}

	ipStr := ip.String()
portsLoop:
	for _, port := range ports {
		if ctx.Err() != nil {
			break
		}
		select {
		case sockSem <- struct{}{}:
		case <-ctx.Done():
			break portsLoop
		}
		wg.Add(1)
		go func(p uint16) {
			defer wg.Done()
			defer func() { <-sockSem }()
			dialCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			start := time.Now()
			conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(ipStr, strconv.Itoa(int(p))))
			rtt := time.Since(start)
			if err == nil {
				banner := readPassiveBanner(conn, p, bannerTimeout)
				_ = conn.Close()
				pr := PortResult{
					Port:     p,
					Service:  ServiceLabel(p, banner),
					Protocol: DetectProtocol(p, banner),
					Banner:   banner,
					RTT:      rtt,
				}
				mu.Lock()
				alive = true
				recordRTT(rtt)
				open = append(open, pr)
				mu.Unlock()
				return
			}
			if isConnectionRefused(err) {
				mu.Lock()
				alive = true
				recordRTT(rtt)
				mu.Unlock()
			}
		}(port)
	}
	wg.Wait()

	if !alive {
		return HostResult{}, false
	}
	sortPortResults(open)
	return HostResult{
		IP:        ip,
		MAC:       localMAC,
		RTT:       minRTT,
		OpenPorts: open,
	}, true
}

func probePort(
	ctx context.Context,
	host string,
	port uint16,
	timeout time.Duration,
	bannerTimeout time.Duration,
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
) (PortResult, bool) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	rtt := time.Since(start)
	if err != nil {
		return PortResult{}, false
	}
	banner := readPassiveBanner(conn, port, bannerTimeout)
	_ = conn.Close()
	return PortResult{
		Port:     port,
		Service:  ServiceLabel(port, banner),
		Protocol: DetectProtocol(port, banner),
		Banner:   banner,
		RTT:      rtt,
	}, true
}

// readPassiveBanner listens briefly without sending any bytes so server-speaks-
// first services (SSH, VNC, FTP, SMTP) can be identified even on non-standard
// ports.
func readPassiveBanner(conn net.Conn, port uint16, timeout time.Duration) string {
	if conn == nil || timeout <= 0 {
		return ""
	}
	// Skip passive reads on ports where servers never speak first (HTTP/HTTPS/
	// RDP/SMB) to keep scans snappy.
	switch port {
	case 80, 443, 445, 3389, 8080, 8443:
		return ""
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	var buf [128]byte
	n, err := conn.Read(buf[:])
	if n <= 0 {
		_ = err
		return ""
	}
	return sanitizeBanner(string(buf[:n]))
}

func sanitizeBanner(raw string) string {
	if idx := strings.IndexAny(raw, "\r\n"); idx >= 0 {
		raw = raw[:idx]
	}
	var b strings.Builder
	b.Grow(min(len(raw), 64))
	for i := 0; i < len(raw) && b.Len() < 64; i++ {
		c := raw[i]
		if c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

func resolveHostname(ctx context.Context, ip netip.Addr, lookup func(context.Context, string) ([]string, error)) string {
	rctx, cancel := context.WithTimeout(ctx, defaultResolveTimeout)
	defer cancel()
	names, err := lookup(rctx, ip.String())
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(names[0]), ".")
}

func resolveTargetHost(ctx context.Context, host string, lookup func(context.Context, string) ([]string, error)) (string, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String(), nil
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := lookup(rctx, host)
	if err != nil {
		return "", err
	}
	if len(addrs) == 0 {
		return "", errors.New("host resolved to no addresses")
	}
	// Prefer IPv4 when both v4 and v6 are returned.
	for _, a := range addrs {
		if parsed, err := netip.ParseAddr(a); err == nil && parsed.Unmap().Is4() {
			return parsed.Unmap().String(), nil
		}
	}
	return addrs[0], nil
}

func onLocalSubnet(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func sortedHosts(m map[netip.Addr]HostResult) []HostResult {
	out := make([]HostResult, 0, len(m))
	for _, h := range m {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b HostResult) int {
		return a.IP.Compare(b.IP)
	})
	return out
}

func sortPortResults(ports []PortResult) {
	slices.SortFunc(ports, func(a, b PortResult) int {
		if a.Port < b.Port {
			return -1
		}
		if a.Port > b.Port {
			return 1
		}
		return 0
	})
}
