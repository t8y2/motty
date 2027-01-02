package remotestats

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fakeAndroidStreamRunner struct {
	lines []string
}

func (f fakeAndroidStreamRunner) StreamCommand(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
	for _, l := range f.lines {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !line([]byte(l)) {
			return nil
		}
	}
	return nil
}

func TestParseAndroidAndSample(t *testing.T) {
	first, err := parseAndroid([]byte("gop-stats-android-v1 100 400 1000 2000 8000000 3000000 100.0 wlan0"))
	if err != nil {
		t.Fatalf("parseAndroid(first): %v", err)
	}
	second, err := parseAndroid([]byte("gop-stats-android-v1 150 500 3000 6000 8000000 2500000 102.0 wlan0"))
	if err != nil {
		t.Fatalf("parseAndroid(second): %v", err)
	}
	got := androidSample(first, second, 2*time.Second)
	if got.CPUUnavailable || got.NetworkUnavailable {
		t.Fatalf("expected CPU and network available, got %+v", got)
	}
	if math.Abs(got.CPUPercent-50) > 0.01 {
		t.Fatalf("CPUPercent = %.2f, want 50", got.CPUPercent)
	}
	if got.MemoryTotalBytes != 8000000<<10 || got.MemoryUsedBytes != 5500000<<10 {
		t.Fatalf("memory = %d / %d", got.MemoryUsedBytes, got.MemoryTotalBytes)
	}
	if got.ReceiveBytesPerSecond != 1000 || got.SendBytesPerSecond != 2000 {
		t.Fatalf("net rate = %d / %d, want 1000 / 2000", got.ReceiveBytesPerSecond, got.SendBytesPerSecond)
	}
	if got.NetworkInterface != "wlan0" {
		t.Fatalf("interface = %q, want wlan0", got.NetworkInterface)
	}
}

type fakeAndroidDetailRunner struct{}

func (fakeAndroidDetailRunner) RunCommand(context.Context, string, int) ([]byte, error) {
	return []byte(""), nil
}

func TestParseAndroidRawLines(t *testing.T) {
	busy, total, err := parseAndroidCPURaw([]byte("gop-stats-android-cpu 10 20 30 40 50 1 2 3"))
	if err != nil || busy != 66 || total != 156 {
		t.Fatalf("parseAndroidCPURaw = %d/%d, %v; want 66/156", busy, total, err)
	}
	core, err := parseAndroidCoreRaw([]byte("gop-core-raw 3 10 20 30 40 50 1 2 3"))
	if err != nil || core.id != "3" || core.busy != 66 || core.total != 156 {
		t.Fatalf("parseAndroidCoreRaw = %+v, %v", core, err)
	}
	name, rx, tx, err := parseAndroidNetRaw([]byte("gop-stats-android-net wlan0 4000000000 5000000000"))
	if err != nil || name != "wlan0" || rx != 4000000000 || tx != 5000000000 {
		t.Fatalf("parseAndroidNetRaw = %q %d/%d, %v", name, rx, tx, err)
	}
	if _, _, err := parseAndroidCPUFields([]string{"1", "2", "3"}); err == nil {
		t.Fatal("expected malformed CPU fields to fail")
	}
}

func TestStartAndroidWorkerRawCountersBeyond32Bit(t *testing.T) {
	runner := fakeAndroidStreamRunner{
		lines: []string{
			"gop-stats-android-cpu 100 0 0 0 0 0 0 0",
			"gop-core-raw 0 50 0 0 0 0 0 0 0",
			"gop-stats-android-net wlan0 4000000000 1000",
			"gop-stats-android-net rmnet0 1000 1000",
			"gop-stats-android-v1 - - - - 4096000 2048000 50.0 -",
			"gop-stats-android-cpu 3000000000 0 0 3000000000 0 0 0 0",
			"gop-core-raw 0 1500000000 0 0 1500000000 0 0 0 0",
			"gop-stats-android-net wlan0 4000004000 5000",
			"gop-stats-android-net rmnet0 2000 2000",
			"gop-stats-android-v1 - - - - 4096000 1024000 52.0 -",
		},
	}
	worker := StartAndroid(runner, nil, 2)
	defer worker.Close()
	res := <-worker.Results()
	if res.Err != nil {
		t.Fatalf("unexpected error: %v", res.Err)
	}
	if res.Sample.CPUUnavailable || math.Abs(res.Sample.CPUPercent-50) > 0.01 {
		t.Fatalf("CPU = %.2f (unavailable=%v), want 50", res.Sample.CPUPercent, res.Sample.CPUUnavailable)
	}
	if len(res.Sample.Cores) != 1 || math.Abs(res.Sample.Cores[0].Percent-50) > 0.01 {
		t.Fatalf("cores = %+v, want one core at 50%%", res.Sample.Cores)
	}
	if res.Sample.NetworkInterface != "wlan0" || res.Sample.ReceiveBytesPerSecond != 2500 || res.Sample.SendBytesPerSecond != 2500 {
		t.Fatalf("network = %q %d/%d, want wlan0 2500/2500", res.Sample.NetworkInterface, res.Sample.ReceiveBytesPerSecond, res.Sample.SendBytesPerSecond)
	}
}

func TestSelectedAndroidScripts(t *testing.T) {
	stream := androidStreamScript(2)
	disksOnly := selectedAndroidStreamScript(stream, Disks)
	if strings.Contains(disksOnly, "/proc/stat") || strings.Contains(disksOnly, "/proc/net/dev") || strings.Contains(disksOnly, "/proc/meminfo") {
		t.Fatalf("Disks selection still probes CPU, memory, or network:\n%s", disksOnly)
	}
	cpuOnly := selectedAndroidStreamScript(stream, CPU)
	if !strings.Contains(cpuOnly, "/proc/stat") || strings.Contains(cpuOnly, "/proc/net/dev") {
		t.Fatalf("CPU selection should probe only CPU:\n%s", cpuOnly)
	}

	details := selectedAndroidDetails(androidDetailsCommand, Disks)
	if strings.Contains(details, "__MOTTY_NET__") || strings.Contains(details, "__MOTTY_NETSTAT__") {
		t.Fatalf("Disks details selection still probes network:\n%s", details)
	}
	detailsNet := selectedAndroidDetails(androidDetailsCommand, NetworkIO)
	if strings.Contains(detailsNet, "__MOTTY_DF__") || !strings.Contains(detailsNet, "__MOTTY_NET__") {
		t.Fatalf("Network details selection should skip disks and keep network:\n%s", detailsNet)
	}
	if w := StartDetailsAndroid(fakeAndroidDetailRunner{}, nil, 5, CPU); w != nil {
		w.Close()
		t.Fatalf("CPU-only selection should not start a details worker")
	}
}

func TestParseAndroidDisksDeduplicatesFuseStorage(t *testing.T) {
	raw := "Filesystem 1K-blocks Used Available Use% Mounted on\n" +
		"/dev/block/dm-1 100000 50000 50000 50% /data\n" +
		"/dev/fuse 100000 50000 50000 50% /storage/emulated/0\n"
	disks, primary := parseAndroidDisks(raw)
	if len(disks) != 1 || disks[0].Path != "/data" || primary != "/data" {
		t.Fatalf("disks=%+v primary=%q, want only /data", disks, primary)
	}
}

func TestParseAndroidUnavailableMemory(t *testing.T) {
	reading, err := parseAndroid([]byte("gop-stats-android-v1 - - - - - - 50.0 -"))
	if err != nil {
		t.Fatalf("parseAndroid(unavailable memory): %v", err)
	}
	if reading.memAvailable {
		t.Fatalf("memory should be unavailable")
	}
	got := androidSample(reading, reading, 2*time.Second)
	if got.MemoryTotalBytes != 0 || got.MemoryUsedBytes != 0 || got.UptimeSeconds != 50 {
		t.Fatalf("unexpected sample for unavailable memory: %+v", got)
	}
}

func TestStartAndroidWorkerWithCoresAndRestrictedCPU(t *testing.T) {
	runner := fakeAndroidStreamRunner{
		lines: []string{
			"gop-core 0 10 100",
			"gop-core 1 20 100",
			"gop-stats-android-v1 30 200 1000 500 4096000 2048000 50.0 wlan0",
			"gop-core 0 60 200",
			"gop-core 1 40 200",
			"gop-stats-android-v1 100 400 3000 1500 4096000 1024000 52.0 wlan0",
		},
	}
	worker := StartAndroid(runner, nil, 2)
	defer worker.Close()

	res := <-worker.Results()
	if res.Err != nil {
		t.Fatalf("unexpected error: %v", res.Err)
	}
	if math.Abs(res.Sample.CPUPercent-35) > 0.01 {
		t.Fatalf("CPUPercent = %.2f, want 35", res.Sample.CPUPercent)
	}
	if len(res.Sample.Cores) != 2 {
		t.Fatalf("cores = %d, want 2", len(res.Sample.Cores))
	}
	if math.Abs(res.Sample.Cores[0].Percent-50) > 0.01 || math.Abs(res.Sample.Cores[1].Percent-20) > 0.01 {
		t.Fatalf("core percents = %+v", res.Sample.Cores)
	}

	// Non-root Android 8+ where /proc/stat is unreadable ("- -").
	restricted := fakeAndroidStreamRunner{
		lines: []string{
			"gop-stats-android-v1 - - - - 4096000 2048000 50.0 -",
			"gop-stats-android-v1 - - - - 4096000 1024000 52.0 -",
		},
	}
	w2 := StartAndroid(restricted, nil, 2)
	defer w2.Close()
	res2 := <-w2.Results()
	if res2.Err != nil {
		t.Fatalf("unexpected error on restricted device: %v", res2.Err)
	}
	if !res2.Sample.CPUUnavailable || !res2.Sample.NetworkUnavailable {
		t.Fatalf("expected CPUUnavailable and NetworkUnavailable, got %+v", res2.Sample)
	}
	if res2.Sample.MemoryUsedBytes != 3072000<<10 {
		t.Fatalf("MemoryUsedBytes = %d, want %d", res2.Sample.MemoryUsedBytes, 3072000<<10)
	}
}

func TestAndroidDetailsBoundsNetstatBeforeADB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	// Some Android netstat versions include non-listening TCP sockets even
	// with -l. Run the actual script tail with more than 512 KiB of rows.
	_, tail, ok := strings.Cut(androidDetailsCommand, "printf '__MOTTY_NETSTAT__\\n'\n")
	if !ok {
		t.Fatal("missing netstat section")
	}
	cmd := exec.Command("sh", "-c", `
netstat() { cat; }
ps() { echo '42 1024 1.0 system_server'; }
echo __MOTTY_NETSTAT__
`+tail)
	cmd.Stdin = strings.NewReader(strings.Repeat("tcp 0 0 127.0.0.1:8000 127.0.0.1:9000 CLOSE_WAIT\n", 12000) +
		"udp6 0 0 :::5353 :::*\n" + strings.Repeat("tcp 0 0 127.0.0.1:8080 0.0.0.0:* LISTEN\n", 12000))
	out, err := cmd.Output()
	if err != nil || len(out) > 512*1024 {
		t.Fatalf("details command returned %d bytes, err = %v", len(out), err)
	}
	d := parseAndroidDetails(string(out))
	if len(d.Listens) != maxListens || d.Listens[0].Port != 5353 || d.Listens[1].Port != 8080 || len(d.Processes) != 1 {
		t.Fatalf("got %d listeners and %d processes", len(d.Listens), len(d.Processes))
	}
}

func TestParseAndroidDetails(t *testing.T) {
	raw := `
__MOTTY_KERNEL__
5.15.123-android14-11
__MOTTY_ANDROID_VER__
14
__MOTTY_USERS__
Users:
	UserInfo{0:Owner:c13} running
	UserInfo{10:Work profile:1030}
__MOTTY_WHOAMI__
shell
__MOTTY_UPTIME__
12345.67 89012.34
__MOTTY_LOADAVG__
1.25 0.90 0.75 2/412 9876
__MOTTY_CPU__
0-7
__MOTTY_MEMINFO__
MemTotal:        8000000 kB
MemFree:         1000000 kB
MemAvailable:    3000000 kB
Buffers:          200000 kB
Cached:          1800000 kB
SwapTotal:       2000000 kB
SwapFree:        1500000 kB
__MOTTY_DF__
Filesystem      1K-blocks     Used Available Use% Mounted on
tmpfs             4000000      128   3999872   1% /dev
/dev/block/dm-5 110000000 55000000  55000000  50% /data
/dev/block/dm-0   4000000  3200000    800000  80% /
__MOTTY_NET__
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 100 1 0 0 0 0 0 0 100 1 0 0 0 0 0 0
 wlan0: 123456 100 0 0 0 0 0 0 654321 200 0 0 0 0 0 0
__MOTTY_IP__
2: wlan0    inet 192.168.1.42/24 brd 192.168.1.255 scope global wlan0
2: wlan0    inet6 fe80::1/64 scope link
__MOTTY_PS__
  PID   RSS %CPU NAME
 1001 51200  2.5 system_server
 2002 81920 12.0 com.example.app
`
	d := parseAndroidDetails(raw)
	if d.Kernel != "5.15.123-android14-11" {
		t.Fatalf("Kernel = %q", d.Kernel)
	}
	if d.OSVersion != "14" {
		t.Fatalf("OSVersion = %q, want 14", d.OSVersion)
	}
	if !d.LoginsAvailable || len(d.Logins) != 1 || d.Logins[0].User != "Owner" || d.Logins[0].Terminal != "user 0" {
		t.Fatalf("Logins = %+v (available=%v)", d.Logins, d.LoginsAvailable)
	}
	// Fallback to whoami when pm list users returns no running users.
	fallbackLogins, ok := parseAndroidLogins("", "shell\n")
	if !ok || len(fallbackLogins) != 1 || fallbackLogins[0].User != "shell" || fallbackLogins[0].Terminal != "adb" {
		t.Fatalf("fallback logins = %+v (ok=%v)", fallbackLogins, ok)
	}
	if d.CPUCount != 8 {
		t.Fatalf("CPUCount = %d, want 8", d.CPUCount)
	}
	if d.LoadUnavailable || d.Load[0] != 1.25 {
		t.Fatalf("Load = %+v (unavailable=%v)", d.Load, d.LoadUnavailable)
	}
	if d.Memory.Total != 8000000<<10 || d.Memory.Available != 3000000<<10 {
		t.Fatalf("Memory = %+v", d.Memory)
	}
	if d.PrimaryDisk != "/data" || len(d.Disks) != 2 {
		t.Fatalf("Disks = %+v, primary = %q", d.Disks, d.PrimaryDisk)
	}
	if len(d.Networks) != 1 || d.Networks[0].Name != "wlan0" || len(d.Networks[0].Addresses) != 1 || d.Networks[0].Addresses[0] != "192.168.1.42" {
		t.Fatalf("Networks = %+v", d.Networks)
	}
	if len(d.Processes) != 2 || d.Processes[0].Name != "com.example.app" || d.Processes[0].PID != 2002 {
		t.Fatalf("Processes = %+v", d.Processes)
	}

	// Fallback loadavg from uptime, CPUCount from nproc, and listens from netstat.
	if load, ok := parseAndroidLoad("", " 23:25:05 up 3:25,  0 users,  load average: 2.10, 1.50, 1.05"); !ok || load != [3]float64{2.10, 1.50, 1.05} {
		t.Fatalf("uptime load fallback = %+v (ok=%v)", load, ok)
	}
	listens := parseAndroidListens("Proto Recv-Q Send-Q Local Address Foreign Address State\ntcp 0 0 127.0.0.1:5037 0.0.0.0:* LISTEN\ntcp6 0 0 :::5555 :::* LISTEN\n")
	if len(listens) != 2 || listens[0].Port != 5037 || listens[1].Port != 5555 {
		t.Fatalf("listens = %+v", listens)
	}
}

func TestParseAndroidDisksKeepsSystemMountAndIgnoresSysPrefix(t *testing.T) {
	raw := "Filesystem 1K-blocks Used Available Use% Mounted on\n" +
		"/dev/block/dm-1 100000 50000 50000 50% /data\n" +
		"/dev/fuse 100000 50000 50000 50% /storage/emulated\n" +
		"/dev/fuse 100000 50000 50000 50% /storage/emulated/0\n" +
		"/dev/fuse 100000 50000 50000 50% /mnt/user/0/emulated\n" +
		"/dev/block/dm-2 200000 100000 100000 50% /system\n" +
		"ext4 100 50 50 50% /sys\n" +
		"/dev/block/dm-3 300000 150000 150000 50% /vendor\n"
	disks, primary := parseAndroidDisks(raw)
	var paths []string
	for _, d := range disks {
		paths = append(paths, d.Path)
	}
	if strings.Join(paths, ",") != "/data,/system,/vendor" || primary != "/data" {
		t.Fatalf("disks=%v primary=%q, want /data,/system,/vendor with /data primary", paths, primary)
	}
}

func TestParseAndroidIPAddrsStripsParentAndZone(t *testing.T) {
	raw := "5: rmnet_data0@rmnet_ipa0    inet 10.0.0.5/30 brd 10.0.0.7 scope global rmnet_data0\n" +
		"2: wlan0    inet6 FE80::1/64 scope link\n" +
		"2: wlan0    inet6 2001:db8::1%wlan0/64 scope global\n" +
		"2: wlan0    inet 192.168.1.42/24 brd 192.168.1.255 scope global wlan0\n"
	addrs := parseAndroidIPAddrs(raw)
	if got := addrs["rmnet_data0"]; len(got) != 1 || got[0] != "10.0.0.5" {
		t.Fatalf("rmnet_data0 addrs = %v, want [10.0.0.5]", got)
	}
	if got := addrs["wlan0"]; len(got) != 2 || got[0] != "2001:db8::1" || got[1] != "192.168.1.42" {
		t.Fatalf("wlan0 addrs = %v, want [2001:db8::1 192.168.1.42]", got)
	}
}

func TestParseAndroidRejectsMalformedOverflowValues(t *testing.T) {
	if _, ok := parseAndroidLoad("NaN 1 2 3/4 5", ""); ok {
		t.Fatal("NaN load average was accepted")
	}
	if d := parseAndroidDetails("__MOTTY_UPTIME__\nNaN\n"); d.Uptime != 0 {
		t.Fatalf("uptime = %v, want 0 for NaN", d.Uptime)
	}
	mem := parseAndroidMeminfo("MemTotal: 18446744073709551615 kB\nMemAvailable: 1 kB\n")
	if mem.Total != 0 {
		t.Fatalf("overflowing MemTotal = %d, want 0", mem.Total)
	}
	procs := parseAndroidProcesses("PID RSS %CPU NAME\n1 18446744073709551615 1.0 init\n2 1024 0.5 app\n", 4096)
	if len(procs) != 1 || procs[0].PID != 2 {
		t.Fatalf("processes = %+v, want only pid 2", procs)
	}
}

func TestAndroidSampleBounds(t *testing.T) {
	for _, line := range []string{
		"gop-stats-android-v1 - - - - 18014398509481984 1 1 -",
		"gop-stats-android-v1 1 - - - - - 1 -",
		"gop-stats-android-v1 - - - 1 - - 1 -",
	} {
		if _, err := parseAndroid([]byte(line)); err == nil {
			t.Errorf("accepted %q", line)
		}
	}
}

func TestAndroidStreamDoesNotUseUnmeasurableTopCPU(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "meminfo"), []byte("MemTotal: 4096000 kB\nMemAvailable: 1024000 kB\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "uptime"), []byte("60.00 30.00\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer("/proc/stat", "unreadable-stat", "/proc/meminfo", "meminfo", "/proc/uptime", "uptime").
		Replace(selectedAndroidStreamScript(androidStreamScript(2), CPU|Memory))
	// toybox top emits an idle-only header when it cannot read CPU counters.
	// Let the real sampler reach a second frame without waiting indefinitely.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "top() { echo '800%cpu 0%user 0%nice 0%sys 800%idle'; }\n"+
		"sleep() { if [ \"$1\" = 2 ]; then exit 0; fi; }\n"+script)
	cmd.Dir = dir
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "gop-stats-android-v1 - - - - 4096000 1024000 60.00 -\n"
	if string(data) != want+want {
		t.Fatalf("sampler returned %q, want two samples with memory and unavailable CPU", data)
	}
}

func TestParseAndroidProcessesKeepsSampleBound(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("PID RSS %CPU NAME\n")
	for i := range maxProcesses + 1 {
		fmt.Fprintf(&raw, "%d %d 1.0 worker-%d\n", i+1000, maxProcesses+1-i, i)
	}
	procs := parseAndroidProcesses(raw.String(), 4096000<<10)
	if len(procs) != maxProcesses {
		t.Fatalf("got %d processes, want %d", len(procs), maxProcesses)
	}
	if p := procs[30]; p.PID != 1030 || p.Name != "worker-30" {
		t.Fatalf("31st process = %+v, want worker-30 (PID 1030)", p)
	}
}
