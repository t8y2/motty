package remotestats

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	androidPrefix        = "gop-stats-android-v1 "
	androidCPUPctPrefix  = "gop-stats-android-cpu-pct "
	androidCPURawPrefix  = "gop-stats-android-cpu "
	androidCoreRawPrefix = "gop-core-raw "
	androidNetRawPrefix  = "gop-stats-android-net "
)

// androidReading is one line of the Android streaming monitor.
// Unlike Linux SSH hosts, non-root Android 8+ devices may restrict /proc/stat
// or /proc/net/dev via SELinux; unavailable counters are reported as "-" so
// memory and uptime remain visible instead of failing the whole monitor.
type androidReading struct {
	cpuAvailable             bool
	cpuBusy, cpuTotal        uint64
	netAvailable             bool
	receive, send            uint64
	memAvailable             bool
	memTotalKiB, memAvailKiB uint64
	uptime                   float64
	primary                  string
}

func addUint64(a, b uint64) (uint64, bool) {
	if ^uint64(0)-a < b {
		return 0, false
	}
	return a + b, true
}

func parseAndroidCPUFields(fields []string) (busy, total uint64, err error) {
	if len(fields) != 8 {
		return 0, 0, ErrMalformed
	}
	var values [8]uint64
	for index, field := range fields {
		value, parseErr := strconv.ParseUint(field, 10, 64)
		if parseErr != nil {
			return 0, 0, ErrMalformed
		}
		values[index] = value
	}
	var ok bool
	for _, index := range []int{0, 1, 2, 5, 6, 7} {
		if busy, ok = addUint64(busy, values[index]); !ok {
			return 0, 0, ErrMalformed
		}
	}
	var totalValue uint64
	if totalValue, ok = addUint64(busy, values[3]); !ok {
		return 0, 0, ErrMalformed
	}
	if totalValue, ok = addUint64(totalValue, values[4]); !ok {
		return 0, 0, ErrMalformed
	}
	return busy, totalValue, nil
}

func parseAndroidCPURaw(line []byte) (busy, total uint64, err error) {
	fields := strings.Fields(string(line))
	if len(fields) != 9 || fields[0] != "gop-stats-android-cpu" {
		return 0, 0, ErrMalformed
	}
	return parseAndroidCPUFields(fields[1:])
}

func parseAndroidCoreRaw(line []byte) (coreCounters, error) {
	fields := strings.Fields(string(line))
	if len(fields) != 10 || fields[0] != "gop-core-raw" {
		return coreCounters{}, ErrMalformed
	}
	if index, err := strconv.ParseUint(fields[1], 10, 20); err != nil || index > 1<<19 {
		return coreCounters{}, ErrMalformed
	}
	busy, total, err := parseAndroidCPUFields(fields[2:])
	if err != nil {
		return coreCounters{}, err
	}
	return coreCounters{id: fields[1], busy: busy, total: total}, nil
}

func parseAndroidNetRaw(line []byte) (name string, receive, send uint64, err error) {
	fields := strings.Fields(string(line))
	if len(fields) != 4 || fields[0] != "gop-stats-android-net" || fields[1] == "" || len(fields[1]) > 64 {
		return "", 0, 0, ErrMalformed
	}
	receive, err1 := strconv.ParseUint(fields[2], 10, 64)
	send, err2 := strconv.ParseUint(fields[3], 10, 64)
	if err1 != nil || err2 != nil {
		return "", 0, 0, ErrMalformed
	}
	return detailText(fields[1], 64), receive, send, nil
}

func parseAndroid(line []byte) (androidReading, error) {
	fields := strings.Fields(string(line))
	if len(fields) != 9 || fields[0]+" " != androidPrefix {
		return androidReading{}, ErrMalformed
	}
	var reading androidReading
	if (fields[1] == "-") != (fields[2] == "-") || (fields[3] == "-") != (fields[4] == "-") {
		return reading, ErrMalformed
	}
	if fields[1] != "-" {
		busy, err1 := strconv.ParseUint(fields[1], 10, 64)
		total, err2 := strconv.ParseUint(fields[2], 10, 64)
		if err1 != nil || err2 != nil || busy > total {
			return reading, ErrMalformed
		}
		reading.cpuAvailable = true
		reading.cpuBusy, reading.cpuTotal = busy, total
	}
	if fields[3] != "-" {
		rx, err1 := strconv.ParseUint(fields[3], 10, 64)
		tx, err2 := strconv.ParseUint(fields[4], 10, 64)
		if err1 != nil || err2 != nil {
			return reading, ErrMalformed
		}
		reading.netAvailable = true
		reading.receive, reading.send = rx, tx
	}
	if fields[5] != "-" || fields[6] != "-" {
		if fields[5] == "-" || fields[6] == "-" {
			return reading, ErrMalformed
		}
		memTotal, err := strconv.ParseUint(fields[5], 10, 64)
		if err != nil || memTotal == 0 || memTotal > math.MaxUint64>>10 {
			return reading, ErrMalformed
		}
		memAvail, err := strconv.ParseUint(fields[6], 10, 64)
		if err != nil || memAvail > memTotal {
			return reading, ErrMalformed
		}
		reading.memAvailable = true
		reading.memTotalKiB = memTotal
		reading.memAvailKiB = memAvail
	}
	uptime, err := strconv.ParseFloat(fields[7], 64)
	if err != nil || math.IsNaN(uptime) || math.IsInf(uptime, 0) || uptime < 0 {
		return reading, ErrMalformed
	}
	reading.uptime = uptime
	if fields[8] != "-" {
		if len(fields[8]) > 64 {
			return reading, ErrMalformed
		}
		reading.primary = detailText(fields[8], 64)
	}
	return reading, nil
}

func androidSample(before, after androidReading, elapsed time.Duration) Sample {
	seconds := after.uptime - before.uptime
	if seconds <= 0 {
		seconds = elapsed.Seconds()
	}
	reading := Sample{
		CPUUnavailable:     !after.cpuAvailable,
		NetworkUnavailable: !after.netAvailable,
		UptimeSeconds:      after.uptime,
		NetworkInterface:   after.primary,
	}
	if after.memAvailable {
		reading.MemoryUsedBytes = (after.memTotalKiB - after.memAvailKiB) << 10
		reading.MemoryTotalBytes = after.memTotalKiB << 10
	}
	if before.cpuAvailable && after.cpuAvailable && after.cpuTotal > before.cpuTotal && after.cpuBusy >= before.cpuBusy {
		deltaTotal := after.cpuTotal - before.cpuTotal
		deltaBusy := after.cpuBusy - before.cpuBusy
		if deltaBusy > deltaTotal {
			deltaBusy = deltaTotal
		}
		reading.CPUPercent = float64(deltaBusy) * 100 / float64(deltaTotal)
	}
	if before.netAvailable && after.netAvailable && before.primary == after.primary && seconds > 0 {
		reading.ReceiveBytesPerSecond = rate(before.receive, after.receive, seconds)
		reading.SendBytesPerSecond = rate(before.send, after.send, seconds)
	}
	return reading
}

// StartAndroid samples an Android device over adb shell using only mksh/POSIX
// shell built-ins and /proc files (no /bin/sh, awk, or GNU coreutils required).
func StartAndroid(runner Runner, notify func(), seconds int, selected ...Metrics) *Worker {
	if !validInterval(seconds) {
		seconds = 2
	}
	script := androidStreamScript(seconds)
	if metrics := selection(selected); metrics != AllMetrics {
		script = selectedAndroidStreamScript(script, metrics)
	}
	first := firstReadingTimeout + 5*time.Second
	next := time.Duration(seconds)*time.Second + readingTimeout
	return startCommand(runner, notify, first, next, script, kindAndroid, selected...)
}

func androidStreamScript(seconds int) string {
	return strings.ReplaceAll(androidStreamScriptTemplate, "@INTERVAL@", strconv.Itoa(seconds))
}

func selectedAndroidStreamScript(script string, m Metrics) string {
	if m&CPU == 0 {
		script = replaceSection(script, "# android-cpu-begin\n", "# android-cpu-end\n", "")
	}
	if m&Memory == 0 {
		script = replaceSection(script, "# android-mem-begin\n", "# android-mem-end\n", "")
	}
	if m&NetworkIO == 0 {
		script = replaceSection(script, "# android-net-begin\n", "# android-net-end\n", "")
	}
	return script
}

const androidStreamScriptTemplate = `
warm=1
while :; do
	cpu_seen=0
# android-cpu-begin
	if [ -r /proc/stat ]; then
		while read -r k u n s i io irq sirq st _; do
			case "$k" in
			cpu)
				u=${u:-0}; n=${n:-0}; s=${s:-0}; i=${i:-0}
				io=${io:-0}; irq=${irq:-0}; sirq=${sirq:-0}; st=${st:-0}
				printf 'gop-stats-android-cpu %s %s %s %s %s %s %s %s\n' "$u" "$n" "$s" "$i" "$io" "$irq" "$sirq" "$st"
				cpu_seen=1
				;;
			cpu[0-9]*)
				u=${u:-0}; n=${n:-0}; s=${s:-0}; i=${i:-0}
				io=${io:-0}; irq=${irq:-0}; sirq=${sirq:-0}; st=${st:-0}
				printf 'gop-core-raw %s %s %s %s %s %s %s %s %s\n' "${k#cpu}" "$u" "$n" "$s" "$i" "$io" "$irq" "$sirq" "$st"
				;;
			*)
				break
				;;
			esac
		done < /proc/stat 2>/dev/null
	fi

	if [ "$cpu_seen" != "1" ] && command -v top >/dev/null 2>&1; then
		top_line=$(top -b -n 1 2>/dev/null | while IFS= read -r l; do
			case "$l" in
			*%cpu*%idle*) printf '%s\n' "$l"; break ;;
			esac
		done)
		if [ -n "$top_line" ]; then
			printf 'gop-stats-android-cpu-pct %s\n' "$top_line"
		fi
	fi
# android-cpu-end

	mt=-; ma=-
# android-mem-begin
	mt=0; ma=; mf=0; mb=0; mc=0
	if [ -r /proc/meminfo ]; then
		while read -r k v _; do
			case "$k" in
			MemTotal:) mt=$v ;;
			MemAvailable:) ma=$v ;;
			MemFree:) mf=$v ;;
			Buffers:) mb=$v ;;
			Cached:) mc=$v ;;
			esac
		done < /proc/meminfo 2>/dev/null
	fi
	if [ "$mt" -gt 0 ] 2>/dev/null; then
		if [ -z "$ma" ]; then
			ma=$((mf + mb + mc))
		fi
		if [ "$ma" -gt "$mt" ] 2>/dev/null; then
			ma=$mt
		fi
	else
		mt=-; ma=-
	fi
# android-mem-end

# android-net-begin
	if [ -r /proc/net/dev ]; then
		while read -r line; do
			case "$line" in
			*:*)
				name=${line%%:*}
				name=${name##* }
				case "$name" in
				""|lo|dummy*|sit*|tunl*|ip6tnl*) continue ;;
				esac
				rest=${line#*:}
				set -- $rest
				r=${1:-0}; t=${9:-0}
				printf 'gop-stats-android-net %s %s %s\n' "$name" "$r" "$t"
				;;
			esac
		done < /proc/net/dev 2>/dev/null
	fi
# android-net-end

	up=0
	if [ -r /proc/uptime ]; then
		read -r up _ < /proc/uptime 2>/dev/null
	fi

	printf 'gop-stats-android-v1 - - - - %s %s %s -\n' "$mt" "$ma" "${up:-0}" || exit 0
	if [ "$warm" = "1" ]; then
		warm=0
		sleep 0.25 2>/dev/null || sleep 1
	else
		sleep @INTERVAL@
	fi
done
`

func selectedAndroidDetails(script string, m Metrics) string {
	if m&CPU == 0 {
		script = replaceSection(script, "printf '__MOTTY_LOADAVG__\\n'\n", "printf '__MOTTY_MEMINFO__\\n'\n", "")
	}
	if m&Disks == 0 {
		script = replaceSection(script, "printf '__MOTTY_DF__\\n'\n", "printf '__MOTTY_NET__\\n'\n", "")
	}
	if m&NetworkIO == 0 {
		if start := strings.Index(script, "printf '__MOTTY_NET__\\n'"); start >= 0 {
			script = script[:start] + "true\n"
		}
	}
	return script
}

const androidDetailsCommand = `
printf '__MOTTY_KERNEL__\n'
uname -r 2>/dev/null
printf '__MOTTY_ANDROID_VER__\n'
getprop ro.build.version.release 2>/dev/null
printf '__MOTTY_USERS__\n'
pm list users 2>/dev/null
printf '__MOTTY_WHOAMI__\n'
id -un 2>/dev/null || whoami 2>/dev/null
printf '__MOTTY_UPTIME__\n'
cat /proc/uptime 2>/dev/null
printf '__MOTTY_LOADAVG__\n'
cat /proc/loadavg 2>/dev/null
printf '__MOTTY_UPTIME_CMD__\n'
uptime 2>/dev/null
printf '__MOTTY_CPU__\n'
cat /sys/devices/system/cpu/possible 2>/dev/null
printf '__MOTTY_NPROC__\n'
nproc 2>/dev/null
printf '__MOTTY_MEMINFO__\n'
cat /proc/meminfo 2>/dev/null
printf '__MOTTY_DF__\n'
df -k 2>/dev/null
printf '__MOTTY_NET__\n'
cat /proc/net/dev 2>/dev/null
printf '__MOTTY_IP__\n'
ip -o addr show 2>/dev/null
printf '__MOTTY_NETSTAT__\n'
# Some Android builds ignore -l. Bound listeners before they cross adb
# so other sockets cannot exhaust the shared details output limit.
netstat -tuln 2>/dev/null | grep -E -m 64 '^(udp|tcp.*[[:space:]]LISTEN)'
printf '__MOTTY_PS__\n'
ps -A -o PID,RSS,%CPU,NAME 2>/dev/null || ps -A -o PID,RSS,NAME 2>/dev/null || ps -o PID,RSS,NAME 2>/dev/null
true
`

// StartDetailsAndroid polls Android device details (memory breakdown, storage,
// network interfaces, load, and top processes) over adb shell.
func StartDetailsAndroid(runner DetailRunner, notify func(), seconds int, selected ...Metrics) *DetailsWorker {
	if !validInterval(seconds) {
		seconds = 2
	}
	period := time.Duration(seconds) * time.Second
	if period < 5*time.Second {
		period = 5 * time.Second
	}
	metrics := selection(selected)
	if len(selected) > 0 && metrics&(Disks|NetworkIO) == 0 {
		return nil
	}
	script := androidDetailsCommand
	if metrics != AllMetrics {
		script = selectedAndroidDetails(script, metrics)
	}
	ctx, cancel := context.WithCancel(context.Background())
	worker := &DetailsWorker{
		results: make(chan DetailResult, 1),
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	publish := func(res DetailResult) {
		select {
		case <-worker.results:
		default:
		}
		worker.results <- res
		if notify != nil {
			notify()
		}
	}
	go func() {
		defer close(worker.done)
		defer close(worker.results)
		var prevNets map[string]Network
		var prevAt time.Time
		for {
			callCtx, callCancel := context.WithTimeout(ctx, 10*time.Second)
			raw, err := runner.RunCommand(callCtx, script, 512*1024)
			callCancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				publish(DetailResult{Err: err})
			} else {
				now := time.Now()
				details := parseAndroidDetails(string(raw))
				if len(prevNets) > 0 && now.After(prevAt) {
					elapsed := now.Sub(prevAt).Seconds()
					for i := range details.Networks {
						if prev, ok := prevNets[details.Networks[i].Name]; ok && elapsed > 0 {
							details.Networks[i].ReceivePerSecond = rate(prev.Received, details.Networks[i].Received, elapsed)
							details.Networks[i].SendPerSecond = rate(prev.Sent, details.Networks[i].Sent, elapsed)
							details.Networks[i].HasRate = true
						}
					}
				}
				prevNets = make(map[string]Network, len(details.Networks))
				for _, n := range details.Networks {
					prevNets[n.Name] = n
				}
				prevAt = now
				details = metrics.FilterDetails(details)
				publish(DetailResult{Details: details})
			}
			timer := time.NewTimer(period)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return worker
}

func parseAndroidDetails(raw string) Details {
	sections := splitAndroidSections(raw)
	var details Details
	details.Kernel = detailText(sections["KERNEL"], 120)
	details.OSVersion = detailText(sections["ANDROID_VER"], 64)
	details.Logins, details.LoginsAvailable = parseAndroidLogins(sections["USERS"], sections["WHOAMI"])

	if fields := strings.Fields(sections["UPTIME"]); len(fields) > 0 {
		if v, err := strconv.ParseFloat(fields[0], 64); err == nil && v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			details.Uptime = v
		}
	}

	if load, ok := parseAndroidLoad(sections["LOADAVG"], sections["UPTIME_CMD"]); ok {
		details.Load = load
	} else {
		details.LoadUnavailable = true
	}

	details.CPUCount = parseAndroidCPUCount(sections["CPU"])
	if details.CPUCount == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(sections["NPROC"])); err == nil && n > 0 {
			details.CPUCount = n
		}
	}
	details.Memory = parseAndroidMeminfo(sections["MEMINFO"])
	details.Disks, details.PrimaryDisk = parseAndroidDisks(sections["DF"])
	details.Networks = parseAndroidNetworks(sections["NET"], sections["IP"])
	details.Listens = parseAndroidListens(sections["NETSTAT"])
	details.Processes = parseAndroidProcesses(sections["PS"], details.Memory.Total)
	return details
}

func splitAndroidSections(raw string) map[string]string {
	sections := make(map[string]string)
	var current string
	var buf strings.Builder
	flush := func() {
		if current != "" {
			sections[current] = buf.String()
			buf.Reset()
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "__MOTTY_") && strings.HasSuffix(trimmed, "__") {
			flush()
			current = strings.TrimSuffix(strings.TrimPrefix(trimmed, "__MOTTY_"), "__")
			continue
		}
		if current != "" {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	flush()
	return sections
}

func parseAndroidCPUCount(raw string) int {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0
	}
	total := 0
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if loStr, hiStr, ok := strings.Cut(part, "-"); ok {
			lo, err1 := strconv.Atoi(loStr)
			hi, err2 := strconv.Atoi(hiStr)
			if err1 == nil && err2 == nil && hi >= lo && hi-lo < 1<<20 && total <= 1<<20 {
				total += hi - lo + 1
			}
		} else if n, err := strconv.Atoi(part); err == nil && n >= 0 && total <= 1<<20 {
			total++
		}
	}
	return total
}

func parseAndroidMeminfo(raw string) MemoryDetail {
	var mem MemoryDetail
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || val > math.MaxUint64>>10 {
			continue
		}
		bytes := val << 10
		switch fields[0] {
		case "MemTotal:":
			mem.Total = bytes
		case "MemAvailable:":
			mem.Available = bytes
		case "MemFree:":
			mem.Free = bytes
		case "Buffers:":
			mem.Buffers = bytes
		case "Cached:":
			mem.Cached = bytes
		case "SwapTotal:":
			mem.SwapTotal = bytes
		case "SwapFree:":
			mem.SwapFree = bytes
		}
	}
	if mem.Available == 0 && mem.Total > 0 {
		available := mem.Free
		for _, part := range []uint64{mem.Buffers, mem.Cached} {
			if next, ok := addUint64(available, part); ok {
				available = next
			} else {
				available = mem.Total
				break
			}
		}
		mem.Available = min(mem.Total, available)
	}
	mem.Available = min(mem.Available, mem.Total)
	mem.Free = min(mem.Free, mem.Total)
	mem.Buffers = min(mem.Buffers, mem.Total)
	mem.Cached = min(mem.Cached, mem.Total)
	mem.SwapFree = min(mem.SwapFree, mem.SwapTotal)
	return mem
}

func parseAndroidDisks(raw string) ([]Disk, string) {
	var disks []Disk
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] == "Filesystem" {
			continue
		}
		fs := fields[0]
		mount := detailText(fields[len(fields)-1], 2048)
		if mount == "" || !strings.HasPrefix(mount, "/") || seen[mount] {
			continue
		}
		if isIgnoredAndroidMount(fs, mount) {
			continue
		}
		totalKiB, err1 := strconv.ParseUint(fields[1], 10, 64)
		usedKiB, err2 := strconv.ParseUint(fields[2], 10, 64)
		availKiB, err3 := strconv.ParseUint(fields[3], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || totalKiB == 0 ||
			totalKiB > math.MaxUint64>>10 || usedKiB > math.MaxUint64>>10 || availKiB > math.MaxUint64>>10 {
			continue
		}
		// FUSE emulated storage mirrors userdata; keep the partition row only.
		if mount == "/storage/emulated" || strings.HasPrefix(mount, "/storage/emulated/") {
			duplicate := false
			for _, existing := range disks {
				if existing.Total == totalKiB<<10 && existing.Used == usedKiB<<10 && existing.Available == availKiB<<10 {
					duplicate = true
					break
				}
			}
			if duplicate {
				seen[mount] = true
				continue
			}
		}
		seen[mount] = true
		pct := float64(usedKiB) * 100 / float64(totalKiB)
		if pct > 100 {
			pct = 100
		}
		disks = append(disks, Disk{
			Path:      mount,
			Total:     totalKiB << 10,
			Used:      usedKiB << 10,
			Available: availKiB << 10,
			Percent:   pct,
		})
	}
	primary := ""
	for _, preferred := range []string{"/data", "/storage/emulated", "/"} {
		for _, d := range disks {
			if d.Path == preferred || (preferred == "/storage/emulated" && strings.HasPrefix(d.Path, preferred+"/")) {
				primary = d.Path
				break
			}
		}
		if primary != "" {
			break
		}
	}
	if primary == "" && len(disks) > 0 {
		primary = disks[0].Path
	}
	return disks, primary
}

func isIgnoredAndroidMount(fs, mount string) bool {
	switch fs {
	case "tmpfs", "devtmpfs", "proc", "sysfs", "cgroup", "cgroup2", "pstore", "bpf", "tracefs", "debugfs", "none":
		return true
	}
	for _, root := range []string{"/apex", "/dev", "/proc", "/sys", "/mnt/runtime", "/mnt/user"} {
		if mount == root || strings.HasPrefix(mount, root+"/") {
			return true
		}
	}
	return false
}

func parseAndroidNetworks(netRaw, ipRaw string) []Network {
	addrs := parseAndroidIPAddrs(ipRaw)
	var nets []Network
	for _, line := range strings.Split(netRaw, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = detailText(name, 64)
		if name == "" || name == "lo" || strings.HasPrefix(name, "dummy") || strings.HasPrefix(name, "sit") ||
			strings.HasPrefix(name, "tunl") || strings.HasPrefix(name, "ip6tnl") {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 10 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		nets = append(nets, Network{
			Name:      name,
			Received:  rx,
			Sent:      tx,
			Addresses: addrs[name],
		})
	}
	return nets
}

func parseAndroidIPAddrs(raw string) map[string][]string {
	addrs := make(map[string][]string)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		iface := fields[1]
		if at := strings.IndexByte(iface, '@'); at > 0 {
			iface = iface[:at]
		}
		family := fields[2]
		if family != "inet" && family != "inet6" {
			continue
		}
		addr := fields[3]
		if ip, _, ok := strings.Cut(addr, "/"); ok {
			addr = ip
		}
		if zone := strings.IndexByte(addr, '%'); zone > 0 {
			addr = addr[:zone]
		}
		if addr == "" || strings.HasPrefix(strings.ToLower(addr), "fe80:") || addr == "::1" || strings.HasPrefix(addr, "127.") {
			continue
		}
		addr = detailText(addr, 64)
		if iface = detailText(iface, 64); iface == "" || addr == "" {
			continue
		}
		if len(addrs[iface]) < 4 {
			addrs[iface] = append(addrs[iface], addr)
		}
	}
	return addrs
}

func parseAndroidProcesses(raw string, totalMemBytes uint64) []Process {
	var procs []Process
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if strings.EqualFold(fields[0], "PID") {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		rssKiB, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || rssKiB > math.MaxUint64>>10 {
			continue
		}
		var cpu float64
		var name string
		if len(fields) >= 4 {
			if parsedCPU, err := strconv.ParseFloat(fields[2], 64); err == nil && !math.IsNaN(parsedCPU) && !math.IsInf(parsedCPU, 0) {
				cpu = parsedCPU
				name = strings.Join(fields[3:], " ")
			} else {
				name = strings.Join(fields[2:], " ")
			}
		} else {
			name = fields[2]
		}
		name = detailText(name, 64)
		if name == "" {
			continue
		}
		memBytes := rssKiB << 10
		var memPct float64
		if totalMemBytes > 0 {
			memPct = min(100, float64(memBytes)*100/float64(totalMemBytes))
		}
		procs = append(procs, Process{
			PID:           pid,
			Name:          name,
			CPUPercent:    cpu,
			MemoryPercent: memPct,
			MemoryBytes:   memBytes,
		})
	}
	sort.Slice(procs, func(i, j int) bool {
		if procs[i].CPUPercent != procs[j].CPUPercent {
			return procs[i].CPUPercent > procs[j].CPUPercent
		}
		return procs[i].MemoryBytes > procs[j].MemoryBytes
	})
	if len(procs) > 30 {
		procs = procs[:30]
	}
	return procs
}

// parseAndroidLogins extracts running Android multi-user accounts from
// `pm list users` (e.g. "UserInfo{0:Owner:c13} running"). When unavailable,
// it falls back to the active adb shell account from `id -un`/`whoami`.
func parseAndroidLogins(usersRaw, whoamiRaw string) ([]Login, bool) {
	var logins []Login
	for _, line := range strings.Split(usersRaw, "\n") {
		trimmed := strings.TrimSpace(line)
		start := strings.Index(trimmed, "UserInfo{")
		if start < 0 {
			continue
		}
		rest := trimmed[start+len("UserInfo{"):]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			continue
		}
		trailer := strings.TrimSpace(rest[end+1:])
		if !strings.Contains(trailer, "running") {
			continue
		}
		parts := strings.Split(rest[:end], ":")
		if len(parts) < 2 {
			continue
		}
		uid := strings.TrimSpace(parts[0])
		name := strings.TrimSpace(parts[1])
		if name == "" {
			name = "user " + uid
		}
		logins = append(logins, Login{
			User:     detailText(name, 64),
			Terminal: detailText("user "+uid, 160),
		})
	}
	if len(logins) > 0 {
		return logins, true
	}
	if who := detailText(whoamiRaw, 64); who != "" {
		return []Login{{User: who, Terminal: "adb"}}, true
	}
	return nil, false
}

// parseAndroidTopCPU parses toybox top's CPU summary line, e.g.:
// "800%cpu  42%user   0%nice  10%sys 748%idle   0%iow   0%irq   0%sirq   0%host"
func parseAndroidTopCPU(line string) (float64, bool) {
	var total, idle float64
	var hasTotal, hasIdle bool
	for _, field := range strings.Fields(line) {
		if numStr, ok := strings.CutSuffix(field, "%cpu"); ok {
			if v, err := strconv.ParseFloat(numStr, 64); err == nil && v > 0 {
				total = v
				hasTotal = true
			}
		} else if numStr, ok := strings.CutSuffix(field, "%idle"); ok {
			if v, err := strconv.ParseFloat(numStr, 64); err == nil && v >= 0 {
				idle = v
				hasIdle = true
			}
		}
	}
	if !hasTotal || !hasIdle || !finiteLoad(total, idle) {
		return 0, false
	}
	pct := (total - idle) / total * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func finiteLoad(values ...float64) bool {
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return false
		}
	}
	return true
}

func parseAndroidLoad(loadavgRaw, uptimeRaw string) ([3]float64, bool) {
	if fields := strings.Fields(loadavgRaw); len(fields) >= 3 {
		l1, err1 := strconv.ParseFloat(fields[0], 64)
		l5, err2 := strconv.ParseFloat(fields[1], 64)
		l15, err3 := strconv.ParseFloat(fields[2], 64)
		if err1 == nil && err2 == nil && err3 == nil && finiteLoad(l1, l5, l15) {
			return [3]float64{l1, l5, l15}, true
		}
	}
	if _, after, ok := strings.Cut(uptimeRaw, "load average:"); ok {
		parts := strings.Split(after, ",")
		if len(parts) >= 3 {
			l1, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
			l5, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			l15, err3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
			if err1 == nil && err2 == nil && err3 == nil && finiteLoad(l1, l5, l15) {
				return [3]float64{l1, l5, l15}, true
			}
		}
	}
	return [3]float64{}, false
}

func parseAndroidListens(raw string) []Listen {
	var listens []Listen
	for _, line := range strings.Split(raw, "\n") {
		if len(listens) >= maxListens {
			break
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		proto := strings.ToLower(fields[0])
		if !strings.HasPrefix(proto, "tcp") && !strings.HasPrefix(proto, "udp") {
			continue
		}
		if strings.HasPrefix(proto, "tcp") && (len(fields) < 6 || fields[5] != "LISTEN") {
			continue
		}
		local := fields[3]
		colon := strings.LastIndexByte(local, ':')
		if colon < 0 || colon+1 >= len(local) {
			continue
		}
		port, err := strconv.Atoi(local[colon+1:])
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		addr := strings.Trim(local[:colon], "[]")
		listens = append(listens, Listen{
			Proto:   detailText(proto, 8),
			Address: detailText(addr, 64),
			Port:    port,
		})
	}
	return listens
}
