package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"motty/internal/sshconn"
)

// localProxyLender is a desktop connection that can lend a transport whose
// remote listener is a real loopback TCP listener; its Exec answers the ss
// check the local proxy tunnel performs before exposing it.
type localProxyLender struct {
	*fakeConn
	mu      sync.Mutex
	listen  func(string, string) (net.Listener, error)
	exec    func(context.Context, string, int) (sshconn.ExecResult, error)
	dial    func(context.Context, string, string) (net.Conn, error)
	shared  []*fakeConn
	refused bool
}

func (l *localProxyLender) Share(func()) (Connection, error) {
	l.mu.Lock()
	connected := l.fakeConn.status.Phase == sshconn.PhaseConnected
	generation := l.fakeConn.status.ConnectionGeneration
	fingerprint := l.fakeConn.status.HostKey.Fingerprint
	listen, exec, dial := l.listen, l.exec, l.dial
	refused := l.refused
	l.mu.Unlock()
	if !connected || refused {
		return nil, sshconn.ErrNotShareable
	}
	child := &fakeConn{listen: listen, exec: exec, dial: dial}
	child.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ConnectionGeneration = generation
		status.HostKey.Fingerprint = fingerprint
	})
	l.mu.Lock()
	l.shared = append(l.shared, child)
	l.mu.Unlock()
	return child, nil
}

func (l *localProxyLender) sharedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.shared)
}

// TestDesktopMCPLocalProxyLifecycle guards the desktop local proxy tools:
// Observe may inspect and test but not start or stop, Ask requires approval for
// start and stop, start reports the connected tunnel with its setup command,
// port changes while active are refused, test reports tunnel failures, and
// stop tears the tunnel down.
func TestDesktopMCPLocalProxyLifecycle(t *testing.T) {
	known, options := newWorld(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	var lender *localProxyLender
	var boundMu sync.Mutex
	var boundPort uint16
	options.Dial = func(config sshconn.Config) Connection {
		known.configs = append(known.configs, config)
		fake := &fakeConn{}
		known.conns = append(known.conns, fake)
		lender = &localProxyLender{
			fakeConn: fake,
			listen: func(network, address string) (net.Listener, error) {
				listener, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					return nil, err
				}
				boundMu.Lock()
				boundPort = localProxyPortFromAddress(listener.Addr().String())
				boundMu.Unlock()
				return listener, nil
			},
			exec: func(context.Context, string, int) (sshconn.ExecResult, error) {
				boundMu.Lock()
				port := boundPort
				boundMu.Unlock()
				output := "LISTEN 0 128 127.0.0.1:" + strconv.Itoa(int(port)) + " 0.0.0.0:*\n"
				return sshconn.ExecResult{ExitCode: 0, Output: []byte(output)}, nil
			},
			dial: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("test tunnel dial failed")
			},
		}
		return lender
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	connect(t, state, known)
	fake := known.conns[0]
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ConnectionGeneration = 1
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()
	host := state.hosts[0]
	if host.CatalogID == "" {
		t.Fatal("sample host has no catalog id")
	}
	state.agentHosts = map[string]bool{host.CatalogID: true}
	state.save()
	options.Invalidate = func() {}

	proxyListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proxyListener.Close() })
	go func() {
		for {
			conn, err := proxyListener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	localPort := localProxyPortFromAddress(proxyListener.Addr().String())

	setDesktopMCPMode(t, options.AIStorePath, "observe")
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	call := func(name, args string, answer ...bool) mcpHTTPTestResult {
		t.Helper()
		return mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, args, answer...)
	}
	view := func(result mcpHTTPTestResult) localProxyMCPView {
		t.Helper()
		var out localProxyMCPView
		if err := json.Unmarshal([]byte(result.Content[0].Text), &out); err != nil {
			t.Fatalf("local proxy reply %q: %v", result.Content[0].Text, err)
		}
		return out
	}
	sessionArgs := func(extra string) string {
		if extra == "" {
			return `{}`
		}
		return `{"session":"` + extra + `"}`
	}

	status := call("local_proxy_status", `{}`)
	if status.IsError {
		t.Fatalf("status returned %s", status.Content[0].Text)
	}
	idle := view(status)
	if !strings.Contains(idle.SessionID, ":") || idle.Status != "disconnected" || idle.TestStatus != "idle" || idle.RestoreCommand == "" || idle.RemotePort != 0 {
		t.Fatalf("idle local proxy view = %+v", idle)
	}
	if result := call("local_proxy_start", `{"port":`+strconv.Itoa(int(localPort))+`}`, true); !result.IsError || !strings.Contains(result.Content[0].Text, "read-only") {
		t.Fatalf("Observe start result = %+v", result)
	}
	if result := call("local_proxy_stop", `{}`, true); !result.IsError || !strings.Contains(result.Content[0].Text, "read-only") {
		t.Fatalf("Observe stop result = %+v", result)
	}
	if result := call("local_proxy_test", `{}`); !result.IsError || !strings.Contains(result.Content[0].Text, "not connected") {
		t.Fatalf("Observe test result = %+v", result)
	}
	if lender.sharedCount() != 0 {
		t.Fatal("Observe lent a connection")
	}

	setDesktopMCPMode(t, options.AIStorePath, "ask")
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	startArgs := `{"session":"` + idle.SessionID + `","port":` + strconv.Itoa(int(localPort)) + `}`
	if result := call("local_proxy_start", startArgs, false); !result.IsError || !strings.Contains(strings.ToLower(result.Content[0].Text), "declined") {
		t.Fatalf("Ask start decline result = %+v", result)
	}
	if result := call("local_proxy_status", sessionArgs(idle.SessionID)); result.IsError || view(result).Status != "disconnected" {
		t.Fatalf("status after declined start = %+v", result)
	}
	startedResult := call("local_proxy_start", startArgs, true)
	if startedResult.IsError {
		t.Fatalf("approved start returned %s", startedResult.Content[0].Text)
	}
	started := view(startedResult)
	if started.Status != "connected" || started.LocalPort != localPort || started.RemotePort == 0 ||
		started.ServerProxyURL != "http://127.0.0.1:"+strconv.Itoa(int(started.RemotePort)) ||
		!strings.Contains(started.SetupCommand, "export http_proxy=") || started.RestoreCommand == "" || started.TestStatus != "idle" {
		t.Fatalf("started local proxy view = %+v", started)
	}
	if result := call("local_proxy_status", sessionArgs(idle.SessionID)); result.IsError || view(result).RemotePort != started.RemotePort || view(result).Status != "connected" {
		t.Fatalf("status after start = %+v", result)
	}
	otherPort := localPort + 1
	if otherPort > 65535 {
		otherPort = localPort - 1
	}
	if result := call("local_proxy_start", `{"session":"`+idle.SessionID+`","port":`+strconv.Itoa(int(otherPort))+`}`, true); !result.IsError || !strings.Contains(result.Content[0].Text, "another port") {
		t.Fatalf("start on another port result = %+v", result)
	}
	testResult := call("local_proxy_test", sessionArgs(idle.SessionID))
	if !testResult.IsError {
		t.Fatalf("failed connection test returned %s", testResult.Content[0].Text)
	}
	tested := view(testResult)
	if tested.Status != "connected" || tested.TestStatus != "failed" || tested.TestError == "" {
		t.Fatalf("failed connection test view = %+v", tested)
	}
	if result := call("local_proxy_stop", sessionArgs(idle.SessionID), false); !result.IsError || !strings.Contains(strings.ToLower(result.Content[0].Text), "declined") {
		t.Fatalf("Ask stop decline result = %+v", result)
	}
	if result := call("local_proxy_status", sessionArgs(idle.SessionID)); result.IsError || view(result).Status != "connected" {
		t.Fatalf("a declined stop changed the tunnel: %+v", result)
	}
	stoppedResult := call("local_proxy_stop", sessionArgs(idle.SessionID), true)
	if stoppedResult.IsError {
		t.Fatalf("approved stop returned %s", stoppedResult.Content[0].Text)
	}
	if stopped := view(stoppedResult); stopped.Status != "disconnected" || stopped.RemotePort != 0 || stopped.RestoreCommand == "" {
		t.Fatalf("stopped local proxy view = %+v", stopped)
	}

	setDesktopMCPMode(t, options.AIStorePath, "allow-all")
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	if result := call("local_proxy_start", startArgs); result.IsError || view(result).Status != "connected" {
		t.Fatalf("full-access start result = %+v", result)
	}
	if result := call("local_proxy_stop", sessionArgs(idle.SessionID)); result.IsError || view(result).Status != "disconnected" {
		t.Fatalf("full-access stop result = %+v", result)
	}
	if result := call("local_proxy_start", `{"port":0}`); !result.IsError || !strings.Contains(result.Content[0].Text, "port") {
		t.Fatalf("invalid port result = %+v", result)
	}
	if result := call("local_proxy_status", `{"unexpected":true}`); !result.IsError || !strings.Contains(result.Content[0].Text, "unexpected") {
		t.Fatalf("unexpected argument result = %+v", result)
	}
	if result := call("local_proxy_status", `{"session":"99999"}`); !result.IsError {
		t.Fatalf("unknown session result = %+v", result)
	}
	state.agentHosts = nil
	if result := call("local_proxy_status", `{}`); !result.IsError || !strings.Contains(result.Content[0].Text, "authorized") {
		t.Fatalf("unauthorized host status result = %+v", result)
	}
}
