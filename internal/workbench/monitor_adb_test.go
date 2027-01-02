package workbench

import (
	"context"
	"errors"
	"testing"

	"motty/internal/adb"
	"motty/internal/remotestats"
)

func TestMonitorHostInfoADBUsesDeviceUser(t *testing.T) {
	state, session, _ := dockPanelsFixture(t, 1700, 950)
	session.host.Protocol = protocolADB
	session.stats.panel.data.Logins = nil
	if got := state.monitorHostInfo(session)[2]; got != "shell" {
		t.Fatalf("ADB host user = %q, want shell", got)
	}
	session.stats.panel.data.Logins = []remotestats.Login{{User: "Owner"}}
	if got := state.monitorHostInfo(session)[2]; got != "Owner" {
		t.Fatalf("ADB host user = %q, want Owner", got)
	}
}

func TestADBMonitorClosedConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := &deviceConn{ctx: ctx, tool: adbDeviceTool{client: adb.Client{ADB: "missing-adb-test-binary"}}}
	if _, err := conn.RunCommand(context.Background(), "id", 512); !errors.Is(err, context.Canceled) {
		t.Fatalf("details after disconnect: %v", err)
	}
	if err := conn.StreamCommand(context.Background(), "id", 512, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("stream after disconnect: %v", err)
	}
}
