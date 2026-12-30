package slurm

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestTCPPortRange(t *testing.T) {
	for _, s := range []string{"", "1024-65535", "32000-32000"} {
		if !ValidPortRange(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"22-1024", "3001-3000", "1", "-", "40000-65536", "*", "1;2", "3000-3050;", "3000-99999999999999999999999"} {
		if ValidPortRange(s) {
			t.Fatal(s)
		}
	}
}

// Exercise the embedded listener locally on loopback, without Slurm or SSH.
func TestTCPLocal(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil || strings.Contains(python, "WindowsApps") {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("no Python 3")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, command string, in io.Reader, out io.Writer) error {
		if strings.Contains(command, "PRIVATE KEY") || !strings.HasSuffix(command, " --tcp") {
			return ErrFormat
		}
		cmd := exec.CommandContext(ctx, python, "-I", "-B", "-u", "-c", "import sys,base64;exec(base64.b64decode(sys.stdin.readline()))", "--tcp")
		cmd.Env = append(os.Environ(), "SLURM_JOB_ID=42", "SSH_CONNECTION=127.0.0.1 1122 127.0.0.1 22")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		cmd.Stdout = out
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { io.Copy(stdin, in); stdin.Close() }()
		return cmd.Wait()
	}
	boot := func() map[string]any {
		return map[string]any{"job": "42", "gpu": false, "hosts": []string{"127.0.0.1", host}}
	}
	script := nodeProbe + "\n" + tcpProbe
	// Only replace data collection; keep the real protocol, TLS and lifecycle.
	script = strings.Replace(script, "if __name__ == \"__main__\":", "\ndef collect(args,step,binary):\n    return b'job42' if args[0]=='42' and step and binary else b'bad'\n\nif __name__ == \"__main__\":", 1)
	launch := func(ports [2]int) (*listener, error) {
		return launchListener(ctx, ctx, &gpuRunner{}, run, "python", script, boot(), ports)
	}
	l, err := launch([2]int{})
	if err != nil {
		t.Fatal(err)
	}
	r := tcpRoute{node: l}
	defer r.close()
	p := int(l.endpoint.Port())
	duplicate, err := launch([2]int{p, p})
	if duplicate != nil {
		duplicate.process.close()
	}
	if !errors.Is(err, ErrPortsBusy) {
		t.Fatalf("expected conflict, got %v", err)
	}
	other, err := launch([2]int{max(1024, p-1), min(65535, p+1)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.process.close()
	if other.endpoint == l.endpoint {
		t.Fatal("port reused")
	}
	// Credentials minted for another job cannot open this listener.
	bad := tcpRoute{node: &listener{endpoint: l.endpoint, config: other.config}}
	if bad.check(ctx, "42") == nil {
		bad.close()
		t.Fatal("accepted another job's identity")
	}
	if err := r.check(ctx, "42"); err != nil {
		t.Fatal(err)
	}
	c := r.conn
	for range 2 {
		buf, err := r.request(ctx, 'S')
		if err != nil || string(buf) != "job42" || r.conn != c {
			t.Fatal(err, string(buf))
		}
	}
	r.disconnect()
	if err := r.check(ctx, "42"); err != nil {
		t.Fatal("reconnect", err)
	}
	r.disconnect()
	r.relay, err = launchListener(ctx, ctx, &gpuRunner{}, run, "python", tcpProbe, map[string]any{"job": "42", "target": []any{"127.0.0.1", p}}, [2]int{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.check(ctx, "42"); err != nil {
		t.Fatal("relay", err)
	}
	b, err := r.request(ctx, 'P')
	if err != nil || string(b) != "pong" {
		t.Fatal(err)
	}
	if _, err := r.request(ctx, 'X'); err != nil {
		t.Fatal(err)
	}
	r.disconnect()
	r.close()
	for _, a := range []*listener{l, r.relay} {
		select {
		case <-a.process.done:
		case <-time.After(6 * time.Second):
			t.Fatal("leaked service")
		}
		conn, err := net.DialTimeout("tcp", a.endpoint.String(), time.Second)
		if err == nil {
			conn.Close()
			t.Fatal("listener still running")
		}
	}
}
