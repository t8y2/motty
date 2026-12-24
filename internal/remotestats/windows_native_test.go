package remotestats

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseGPUAdapterMemoryInstance(t *testing.T) {
	cases := []struct {
		name string
		luid string
		ok   bool
	}{
		{"luid_0x00000000_0x0000D1A0_phys_0", "luid_0x00000000_0x0000D1A0", true},
		{"luid_0x00000001_0x00abcdef_phys_12", "luid_0x00000001_0x00ABCDEF", true},
		{"luid_0x00000000_0x0000D1A0_phys_", "", false},
		{"luid_0x00000000_0x0000D1A0_phys_0_extra", "", false},
		{"luid_0x00000000_0x0000D1A0_eng_0", "", false},
		{"pid_1234_luid_0x00000000_0x0000D1A0_phys_0", "", false},
		{"luid_0xZZZZZZZZ_0x0000D1A0_phys_0", "", false},
	}
	for _, tc := range cases {
		got, ok := parseGPUAdapterMemoryInstance(tc.name)
		if ok != tc.ok || got != tc.luid {
			t.Fatalf("parseGPUAdapterMemoryInstance(%q) = %q, %v; want %q, %v", tc.name, got, ok, tc.luid, tc.ok)
		}
	}
}

func TestParseGPUEngineInstance(t *testing.T) {
	cases := []struct {
		name string
		luid string
		phys string
		eng  string
		ok   bool
	}{
		{"pid_1234_luid_0x00000000_0x0000D1A0_phys_0_eng_0_engtype_3D", "luid_0x00000000_0x0000D1A0", "0", "0", true},
		{"luid_0x00000001_0x00abcdef_phys_2_eng_11_engtype_Compute", "luid_0x00000001_0x00ABCDEF", "2", "11", true},
		{"pid_1234_luid_0x00000000_0x0000D1A0_phys_0_eng_0", "", "", "", false},
		{"pid_x_luid_0x00000000_0x0000D1A0_phys_0_eng_0_engtype_3D", "", "", "", false},
		{"luid_0x00000000_0x0000D1A0_phys_x_eng_0_engtype_3D", "", "", "", false},
	}
	for _, tc := range cases {
		luid, phys, eng, ok := parseGPUEngineInstance(tc.name)
		if ok != tc.ok || luid != tc.luid || phys != tc.phys || eng != tc.eng {
			t.Fatalf("parseGPUEngineInstance(%q) = %q, %q, %q, %v; want %q, %q, %q, %v", tc.name, luid, phys, eng, ok, tc.luid, tc.phys, tc.eng, tc.ok)
		}
	}
}

func TestFoldAdapterName(t *testing.T) {
	if got := foldAdapterName("Intel[R] Wi-Fi 6 AX201 [TM]"); got != "Intel(R) Wi-Fi 6 AX201 (TM)" {
		t.Fatalf("foldAdapterName = %q", got)
	}
}

type inputCaptureRunner struct {
	commands chan string
	input    chan []byte
}

func (runner inputCaptureRunner) StreamCommand(ctx context.Context, command string, maxLineBytes int, line func([]byte) bool) error {
	return runner.StreamCommandInput(ctx, command, nil, maxLineBytes, line)
}

func (runner inputCaptureRunner) StreamCommandInput(ctx context.Context, command string, input []byte, _ int, _ func([]byte) bool) error {
	runner.commands <- command
	runner.input <- append([]byte(nil), input...)
	<-ctx.Done()
	return ctx.Err()
}

func TestWindowsRemoteMonitorUsesStdinScript(t *testing.T) {
	remote := inputCaptureRunner{commands: make(chan string, 1), input: make(chan []byte, 1)}
	worker := StartWindows(remote, nil, 5)
	defer worker.Close()
	var command string
	select {
	case command = <-remote.commands:
	case <-time.After(time.Second):
		t.Fatal("remote Windows monitor did not start")
	}
	if command != windowsInputCommand {
		t.Fatalf("remote Windows monitor started %q", command)
	}
	var script string
	select {
	case input := <-remote.input:
		script = string(input)
	case <-time.After(time.Second):
		t.Fatal("remote Windows monitor sent no script on stdin")
	}
	if strings.Count(script, "\n") != 1 || !strings.HasSuffix(script, "\n") {
		t.Fatal("remote Windows monitor script must be one line for PowerShell -Command -")
	}
	lower := strings.ToLower(script)
	for _, forbidden := range []string{"add-type", "frombase64string", "gzipstream", "scriptblock", "-encodedcommand", "$gpuadapters"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("remote Windows monitor script still contains %q", forbidden)
		}
	}
	for _, want := range []string{"Get-GPUControllers", "Read-GPUs $gpuControllers", "Start-Sleep -Seconds 5"} {
		if !strings.Contains(script, want) {
			t.Fatalf("remote Windows monitor script lost %q", want)
		}
	}
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("remote Windows monitor did not stop")
	}
}

func TestWindowsRemoteMonitorRequiresInputRunner(t *testing.T) {
	remote := commandCaptureRunner{commands: make(chan string, 1)}
	worker := StartWindows(remote, nil, 5)
	defer worker.Close()
	select {
	case result := <-worker.Results():
		if !errors.Is(result.Err, errWindowsInputUnsupported) {
			t.Fatalf("remote Windows monitor error = %v, want %v", result.Err, errWindowsInputUnsupported)
		}
	case <-time.After(time.Second):
		t.Fatal("remote Windows monitor did not fail without stdin support")
	}
	select {
	case command := <-remote.commands:
		t.Fatalf("remote Windows monitor ran fallback command %q", command)
	default:
	}
}

func TestWindowsGPURowsJoinCountersAndControllers(t *testing.T) {
	devices := []dxgiAdapter{
		{name: "Radeon RX", luidHigh: 0, luidLow: 0xD1A0, deviceKey: `PCI\VEN_1002&DEV_73BF&SUBSYS_00011002&REV_C1`},
		{name: "Microsoft Basic Render Driver", luidHigh: 0, luidLow: 0x2222, deviceKey: `PCI\VEN_1414&DEV_008C&SUBSYS_00000000&REV_00`},
	}
	controllers := []windowsDisplayAdapter{
		{name: "Radeon RX", vendor: "Advanced Micro Devices, Inc.", hardwareID: `PCI\VEN_1002&DEV_73BF&SUBSYS_00011002&REV_C1`},
		{name: "Red Hat VirtIO GPU DOD controller", vendor: "Red Hat, Inc.", hardwareID: `PCI\VEN_1AF4&DEV_1050&SUBSYS_11001AF4&REV_01`},
	}
	dedicated := []pdhReading{
		{Name: "luid_0x00000000_0x0000D1A0_phys_0", Value: 100, Valid: true},
		{Name: "luid_0x00000000_0x0000D1A0_phys_1", Value: 50, Valid: true},
		{Name: "luid_0x00000000_0x00002222_phys_0", Value: 999, Valid: false},
	}
	shared := []pdhReading{
		{Name: "luid_0x00000000_0x0000D1A0_phys_0", Value: 10, Valid: true},
		{Name: "luid_0x00000000_0x0000D1A0_phys_1", Value: 5, Valid: true},
		{Name: "luid_0x00000000_0x00002222_phys_0", Value: 1, Valid: true},
	}
	engine := []pdhReading{
		{Name: "pid_10_luid_0x00000000_0x0000D1A0_phys_0_eng_0_engtype_3D", Value: 20, Valid: true},
		{Name: "pid_11_luid_0x00000000_0x0000D1A0_phys_0_eng_0_engtype_3D", Value: 15, Valid: true},
		{Name: "pid_12_luid_0x00000000_0x0000D1A0_phys_0_eng_1_engtype_Copy", Value: 40, Valid: true},
		{Name: "pid_13_luid_0x00000000_0x0000D1A0_phys_0_eng_2_engtype_Video", Value: 130, Valid: true},
	}
	rows := windowsGPURows(devices, controllers, dedicated, shared, engine)
	if len(rows) != 2 {
		t.Fatalf("GPU rows = %+v, want the adapter with counters plus the unmatched controller", rows)
	}
	first := rows[0]
	if first.Index != 0 || first.Name != "Radeon RX" || first.Util == nil || *first.Util != 100 || first.Memory == nil || *first.Memory != 165 {
		t.Fatalf("counted GPU row = %+v", first)
	}
	second := rows[1]
	if second.Index != 1 || second.Name != "Red Hat VirtIO GPU DOD controller" || second.Vendor != "Red Hat, Inc." || second.Util != nil || second.Memory != nil {
		t.Fatalf("controller fallback row = %+v", second)
	}
}
