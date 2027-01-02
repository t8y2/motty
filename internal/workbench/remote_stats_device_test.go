package workbench

import (
	"context"
	"io"
	"testing"
	"testing/synctest"

	"golang.org/x/crypto/ssh"

	"motty/internal/i18n"
	"motty/internal/remotestats"
)

type refusedMonitorConsole struct{}

func (refusedMonitorConsole) OpenConsole(context.Context) (io.ReadWriteCloser, error) {
	return nil, &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "private device message"}
}

func TestDeviceMonitorExplainsConsoleFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := &State{}
		view := &remoteStatsView{worker: remotestats.StartDeviceConsole(refusedMonitorConsole{}, nil, remotestats.DeviceComware, 1)}
		view.panel.device = true
		<-view.worker.Done()
		state.pumpRemoteStats(&Session{stats: view})
		if view.state != remoteStatsFailed || view.retryAt != statsRetryFirst {
			t.Fatalf("state %v, retry at %v", view.state, view.retryAt)
		}
		for lang, want := range map[i18n.Language]string{
			i18n.English:            "Monitor console (Session refused)",
			i18n.Chinese:            "监控控制台 (设备拒绝会话)",
			i18n.TraditionalChinese: "監控控制檯 (裝置拒絕工作階段)",
		} {
			state.messages = i18n.For(lang)
			if got := state.remoteStatsText(view); got != want {
				t.Errorf("%s: got %q, want %q", lang, got, want)
			}
		}
	})
}

func TestDeviceMonitorExplainsMissingReadings(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	view := &remoteStatsView{state: remoteStatsUnsupported, diagnostics: remotestats.DeviceDiagnostics{
		CPU: remotestats.DeviceEmpty, Memory: remotestats.DeviceUnrecognized, Interfaces: remotestats.DeviceTimeout,
	}}
	want := "CPU (No data returned)\nMemory (Unrecognized output)\nNetwork interfaces (Timed out)"
	if got := state.remoteStatsText(view); got != want {
		t.Errorf("missing readings: got %q, want %q", got, want)
	}
	view.diagnostics = remotestats.DeviceDiagnostics{}
	if got := state.remoteStatsText(view); got != state.messages.StatsUnsupported {
		t.Errorf("unsupported host: %q", got)
	}
}

func TestDeviceMonitorOverviewEndsAfterNetworkTile(t *testing.T) {
	// Remote sessions start with the hardware section open, but a device
	// paints only the CPU/memory row and the network tile.
	p := &monitorView{device: true, hardwareOpen: true, loginsUnsupported: true}
	want := 8 + monitorTileHeight + monitorGap + 142 + monitorBottomPadding
	if got := monitorContentHeight(p, "", false); got != want {
		t.Fatalf("device overview height = %v, want %v", got, want)
	}
}

func TestMonitorKeepsKernelThreadNames(t *testing.T) {
	_, options := newWorld(t)
	state := New(options)
	t.Cleanup(state.Close)
	view := &remoteStatsView{panel: monitorView{data: remotestats.Details{Processes: []remotestats.Process{
		{PID: 16, Name: "ksoftirqd/0"},
		{PID: 42, Name: "kworker/u16:2-events_unbound"},
	}}}}
	state.formatMonitor(view)
	for i, want := range []string{"ksoftirqd/0", "kworker/u16:2-events_unbound"} {
		if got := view.panel.procs[i].name; got != want {
			t.Errorf("process %d is called %q, want %q", i, got, want)
		}
	}
}
