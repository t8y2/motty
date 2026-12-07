package remotetools

import (
	"context"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Execute the same command the SSH session would receive on this host. The
// listening sockets belong to this test, so no additional privileges are needed.
type localPortRunner struct{}

func (localPortRunner) RunCommand(ctx context.Context, command string, _ int) ([]byte, error) {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd.exe", "/d", "/c", command).Output()
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command).Output()
}

func TestProcessPortsOnLocalHost(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		if testing.Short() {
			t.Skip("real Windows network provider query")
		}
	case "linux":
		_, ssErr := exec.LookPath("ss")
		_, netstatErr := exec.LookPath("netstat")
		if ssErr != nil && netstatErr != nil {
			t.Skip("neither ss nor netstat is installed")
		}
	case "darwin":
	default:
		t.Skip("no port collector for this system")
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ports := ReadProcessPorts(ctx, ForSystem(localPortRunner{}, runtime.GOOS))
	got := strings.Split(ports[os.Getpid()], ", ")
	for _, addr := range []net.Addr{tcp.Addr(), udp.LocalAddr()} {
		_, port, err := net.SplitHostPort(addr.String())
		if err != nil || !slices.Contains(got, port) {
			t.Errorf("PID %d ports %v do not include %v", os.Getpid(), got, addr)
		}
	}
}
