package sshconn

import (
	"context"
	"net/http/httptrace"
	"sync"
	"time"
)

// ConnectStage is an observable boundary of the initial connection only.
// Transport is an opaque proxy, jump channel or caller-supplied dialer: its
// remote DNS and TCP work cannot be measured separately on this client.
type ConnectStage uint8

const (
	ConnectDNS ConnectStage = iota
	ConnectTCP
	ConnectTransport
	ConnectPreparation
	ConnectKeyExchange
	ConnectAuthentication
)

// ConnectTiming contains no server text, credentials or terminal output.
// Elapsed includes waits for user input within the named stage. A stage that
// is Running has not finished; Failed is set only when that stage ends in error.
type ConnectTiming struct {
	Endpoint Endpoint
	Stage    ConnectStage
	Elapsed  time.Duration
	Running  bool
	Failed   bool
}
type connectTiming struct {
	ConnectTiming
	started time.Time
}

// ConnectionTimings returns this transport's initial route, in stage order.
// Reconnecting creates a new Conn; shared tabs report their owner's attempt.
func (conn *Conn) ConnectionTimings() []ConnectTiming {
	conn = conn.Transport()
	conn.mu.Lock()
	defer conn.mu.Unlock()
	result := make([]ConnectTiming, len(conn.timings))
	now := time.Now()
	for i, value := range conn.timings {
		result[i] = value.ConnectTiming
		if value.Running {
			result[i].Elapsed = now.Sub(value.started)
		}
	}
	return result
}
func (conn *Conn) startTiming(endpoint Endpoint, stage ConnectStage) int {
	conn.mu.Lock()
	index := len(conn.timings)
	conn.timings = append(conn.timings, connectTiming{ConnectTiming: ConnectTiming{Endpoint: endpoint, Stage: stage, Running: true}, started: time.Now()})
	conn.status.Version++
	conn.mu.Unlock()
	conn.notify()
	return index
}
func (conn *Conn) finishTiming(index int, failed bool) {
	conn.mu.Lock()
	value := &conn.timings[index]
	if value.Running {
		value.Elapsed = time.Since(value.started)
		value.Running = false
		value.Failed = failed
		conn.status.Version++
	}
	conn.mu.Unlock()
	conn.notify()
}

// dialTrace observes net.Dialer through the standard library's network tracing
// hooks. It preserves the resolver, address order, Happy Eyeballs and timeout
// budget. Individual losing TCP attempts do not fail a successful overall dial.
func (conn *Conn) dialTrace(ctx context.Context, endpoint Endpoint) (context.Context, func(error)) {
	var mu sync.Mutex
	dns, tcp := -1, -1
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			mu.Lock()
			defer mu.Unlock()
			if dns < 0 {
				dns = conn.startTiming(endpoint, ConnectDNS)
			}
		},
		DNSDone: func(info httptrace.DNSDoneInfo) {
			mu.Lock()
			defer mu.Unlock()
			if dns >= 0 {
				conn.finishTiming(dns, info.Err != nil)
			}
		},
		ConnectStart: func(string, string) {
			mu.Lock()
			defer mu.Unlock()
			if tcp < 0 {
				tcp = conn.startTiming(endpoint, ConnectTCP)
			}
		},
	}
	return httptrace.WithClientTrace(ctx, trace), func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if tcp >= 0 {
			conn.finishTiming(tcp, err != nil)
		}
	}
}
