package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/diag"
	"motty/internal/sshconn"
)

func TestTheDiagnosticsReportNamesNoHostAccountOrAddress(t *testing.T) {
	world, options := newWorld(t)
	log := diag.NewLog(50, 1<<16)
	fmt.Fprintln(log, "motty: dial prod.example.com: connection refused (deploy@192.168.1.1)")
	options.Log = log
	state := newTestState(t, options)
	state.hosts[0].Proxy = &outboundProxy{kind: sshconn.ProxySOCKS5, address: "private.proxy.internal:1080", user: "proxy-account"}
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = fmt.Errorf("proxy private.proxy.internal:1080: lookup private.proxy.internal: no such host: dial tcp 203.0.113.9:22 for deploy on prod.example.com: %w", sshconn.ErrDisconnected)
		status.ServerVersion = "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13"
	})
	state.Wake()

	report := state.diagnosticReport()
	for _, private := range []string{"prod.example.com", "staging.example.com", "192.168.1.1", "203.0.113.9", "private.proxy.internal", "proxy-account", "deploy", "admin", "Production", "Router"} {
		if strings.Contains(report, private) {
			t.Errorf("the report names %q:\n%s", private, report)
		}
	}
	for _, want := range []string{"== Hosts ==", "host-1 protocol=ssh port=22", "phase: failed", "error kind: disconnected", "OpenSSH_9.6p1 Ubuntu", "== Recent log ==", "connection refused"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
}

func TestExportingDiagnosticsWritesAPrivateFileAndReportsWhereOrWhy(t *testing.T) {
	_, options := newWorld(t)
	path := filepath.Join(t.TempDir(), "report.txt")
	options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state := newTestState(t, options)
	state.openExportDiagnostics()
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(data), "== Motty diagnostics ==") || !strings.Contains(state.status, path) {
		t.Fatalf("err=%v status=%q data=%.60q", err, state.status, data)
	}

	cancel := filepath.Join(t.TempDir(), "never.txt")
	options.SaveFile = func(app.SaveFileOptions) (string, error) { return cancel, app.ErrCanceled }
	state = newTestState(t, options)
	state.openExportDiagnostics()
	if _, err := os.Stat(cancel); err == nil {
		t.Fatal("a canceled picker still wrote a file")
	}

	options.SaveFile = func(app.SaveFileOptions) (string, error) {
		return filepath.Join(t.TempDir(), "no", "such", "dir", "x.txt"), nil
	}
	state = newTestState(t, options)
	state.openExportDiagnostics()
	if state.status == "" || strings.Contains(state.status, "x.txt") {
		t.Fatalf("a failed save left status %q, want the failure and no success path", state.status)
	}
}

func TestSSHDebugLogIsOffByDefaultAndPersistsWhenEnabled(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.sshDebugLog.Load() {
		t.Fatal("detailed SSH logging must start off")
	}
	env := state.connectionEnv(nil)
	if env.SSHDebugLog == nil || env.SSHDebugEnabled == nil || env.SSHDebugEnabled() {
		t.Fatal("a connection must have a debug hook that follows the off switch")
	}

	state.Click(hitSettings)
	state.Click(hitSettingsSSHDebugToggle)
	if !state.sshDebugLog.Load() || !state.snapshot().ConnectionDebugLog {
		t.Fatal("the setting was not saved")
	}
	// The reload uses the same process group, so it reads the shared value even
	// before its own settings are loaded.
	reloaded := newTestState(t, Options{Group: options.Group, StatePath: options.StatePath, KnownHostsPath: options.KnownHostsPath})
	if !reloaded.sshDebugLogEnabled() || !reloaded.connectionEnv(nil).SSHDebugEnabled() {
		t.Fatal("a new window of the process did not read the shared switch")
	}
	if !env.SSHDebugEnabled() {
		t.Fatal("an enabled switch did not give connections a runtime check")
	}

	again := newTestState(t, options)
	if !again.sshDebugLog.Load() || again.connectionEnv(nil).SSHDebugEnabled == nil {
		t.Fatal("the saved switch did not survive a reload")
	}
	again.setSSHDebugLog(false)
	state.setSSHDebugLog(false)
	// The same runtime check is installed on connections opened while the
	// switch was on; it now reads the new value and stops their trace.
	enabled := env.SSHDebugEnabled
	if enabled == nil || enabled() {
		t.Fatal("turning the switch off did not stop the runtime check")
	}
}

func TestSSHDebugHookWritesARedactedLineToTheReport(t *testing.T) {
	_, options := newWorld(t)
	log := diag.NewLog(50, 1<<16)
	options.Log = log
	state := newTestState(t, options)
	state.sshDebugLog.Store(true)
	hook := state.connectionEnv(nil).SSHDebugLog
	if hook == nil {
		t.Fatal("the enabled setting must provide a debug hook")
	}
	hook("%s", "ssh status gen=1 phase=connected role=target attempt=1 round=1 exchange=1 method=password server=SSH-2.0-OpenSSH_9.9 for deploy@prod.example.com")

	report := state.diagnosticReport()
	for _, private := range []string{"deploy", "prod.example.com"} {
		if strings.Contains(report, private) {
			t.Errorf("the debug log leaked %q into the report:\n%s", private, report)
		}
	}
	if !strings.Contains(report, "ssh debug: ssh status gen=1 phase=connected") {
		t.Errorf("the report lacks the SSH debug line:\n%s", report)
	}
	if !strings.Contains(report, "ssh debug log: true") {
		t.Errorf("the report does not say that detailed SSH logging was on:\n%s", report)
	}
}

func TestSSHDebugSettingIsSharedByWindowsOfOneProcess(t *testing.T) {
	group := NewGroup()
	options := freshOptions(t)
	options.Group = group
	first := newTestState(t, options)
	second := newTestState(t, options)
	firstEnv := first.connectionEnv(nil)
	secondEnv := second.connectionEnv(nil)

	first.Click(hitSettings)
	first.Click(hitSettingsSSHDebugToggle)
	if !firstEnv.SSHDebugEnabled() || !secondEnv.SSHDebugEnabled() || !second.sshDebugLogEnabled() {
		t.Fatal("turning the switch on in one window did not reach the other")
	}

	second.setSSHDebugLog(false)
	if firstEnv.SSHDebugEnabled() || secondEnv.SSHDebugEnabled() {
		t.Fatal("turning the switch off in one window did not stop existing connections")
	}
}

func TestASecondWindowRestoresTheDetailedLogToOff(t *testing.T) {
	group := NewGroup()
	options := freshOptions(t)
	options.Group = group
	first := newTestState(t, options)
	first.Click(hitSettings)
	first.Click(hitSettingsSSHDebugToggle)
	if !first.sshDebugLogEnabled() {
		t.Fatal("the first window did not enable detailed logging")
	}

	second := newTestState(t, options)
	if !second.sshDebugLogEnabled() {
		t.Fatal("the second window did not read the shared switch")
	}
	second.Click(hitSettings)
	second.selectSettingsCategory(settingsConnection)
	second.Click(hitSettingsRestoreDefaults)
	second.Click(hitFormSubmit)
	if second.sshDebugLogEnabled() || first.sshDebugLogEnabled() {
		t.Fatal("restoring the Connection page did not turn detailed logging off")
	}
}
