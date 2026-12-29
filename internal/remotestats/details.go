package remotestats

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DetailRunner runs a bounded, one-shot command.
type DetailRunner interface {
	RunCommand(context.Context, string, int) ([]byte, error)
}

type Disk struct {
	Path                   string
	Used, Total, Available uint64
	Percent                float64
	Virtual                bool
	// ReadBytesPerSecond and WriteBytesPerSecond are the mount's backing
	// device throughput over the last two detail readings. HasIO stays false
	// when the platform cannot attribute the mount to a device or cannot split
	// reads from writes (macOS), so the row shows no invented rate.
	ReadBytesPerSecond  uint64
	WriteBytesPerSecond uint64
	HasIO               bool

	// readBytes and writeBytes are the device's cumulative byte counters that
	// the rate between two readings is worked out from; ioCounters says they
	// were reported, so a device that has simply done no I/O is told apart from
	// one whose counters are missing.
	readBytes, writeBytes uint64
	ioCounters            bool
}

type Network struct {
	Name                            string
	Received, Sent                  uint64
	ReceivePerSecond, SendPerSecond uint64
	HasRate                         bool
	// Addresses are the interface's own addresses as the platform prints them,
	// without the prefix length: IPv4 first, then IPv6, at most eight.
	Addresses []string
	// MAC is the link-layer address, normalized to lowercase colon form; empty
	// when the platform did not report one (loopback, tunnels, virtual links).
	MAC string
	// Gateway is the interface's default gateway, IPv4 preferred; empty when the
	// platform did not report one.
	Gateway string
	// Netmask is the interface's primary IPv4 subnet mask in dotted form, or an
	// IPv6 prefix such as "/64" for an interface without IPv4; empty when unknown.
	Netmask string
	// Windows formatted performance counters expose rates, not byte totals.
	TotalsUnavailable bool
}

// Listen is one socket a host is listening on: what it speaks, where it binds,
// and, where the platform tells an unprivileged reader, which process owns it.
type Listen struct {
	Proto   string
	Address string
	Port    int
	Process string
	PID     int
}

// Process is one row of the host's process list: what it is called, how much of
// a CPU it is using now, and how much of the host's memory it holds.
type Process struct {
	PID           int
	Name          string
	CPUPercent    float64
	MemoryPercent float64
	// MemoryBytes is the resident set size the platform reports: the memory the
	// process holds at this moment, not what it has laid claim to.
	MemoryBytes uint64
}

// MemoryDetail is the host's memory as its kernel breaks it down, in bytes.
// A platform that has no equivalent of one of the pools leaves it zero rather
// than filling it with a guess.
type MemoryDetail struct {
	Total, Available, Free, Buffers, Cached uint64
	SwapTotal, SwapFree                     uint64
}

type Details struct {
	LoadUnavailable  bool
	PrimaryDisk      string
	CPUCount         int
	CPUPhysicalCount int
	Load             [3]float64
	Uptime           float64
	Kernel           string
	Disks            []Disk
	Networks         []Network
	Listens          []Listen
	Logins           []Login
	LoginsAvailable  bool
	LoginsTruncated  bool
	Processes        []Process
	Memory           MemoryDetail
}

type Login struct {
	User, Terminal, Since string
}

type DetailResult struct {
	Details Details
	Err     error
}

// DetailsWorker streams bounded summaries on its own command channel. A slow
// filesystem query cannot hold up CPU and memory samples or the terminal.
type DetailsWorker struct {
	results chan DetailResult
	cancel  context.CancelFunc
	done    chan struct{}
	close   sync.Once
}

func StartDetails(runner Runner, notify func()) *DetailsWorker {
	return StartDetailsWithInterval(runner, notify, 5)
}

// StartDetailsWithInterval keeps slow metadata independent of fast streaming.
// An explicit selection without disks or network needs no details worker.
func StartDetailsWithInterval(runner Runner, notify func(), seconds int, selected ...Metrics) *DetailsWorker {
	script := detailsCommand
	if len(selected) > 0 {
		if selection(selected)&(Disks|NetworkIO) == 0 {
			return nil
		}
		script = selectedDetails(script, false, selection(selected))
	}
	return startDetails(runner, notify, seconds, script, selected...)
}

const (
	detailsBegin = "motty-details-begin"
	detailsEnd   = "motty-details-end"
	detailsError = "motty-details-error"

	detailsReadingTimeout = 4 * time.Second
)

// Each sample runs in a subshell so a probe's exit only fails that sample.
// Framing lets the receiver ignore login banners and reject partial readings.
func detailsStreamScript(script string, seconds int) string {
	return "sample_details() (\n" + script + "\n)\n" +
		"while :; do\n" +
		"    printf '" + detailsBegin + "\\n' || exit\n" +
		"    if sample_details </dev/null; then\n" +
		"        printf '" + detailsEnd + "\\n' || exit\n" +
		"    else\n" +
		"        printf '" + detailsError + "\\n' || exit\n" +
		"    fi\n" +
		"    sleep " + strconv.Itoa(seconds) + "\n" +
		"done\n"
}

func startDetails(runner Runner, notify func(), seconds int, script string, selected ...Metrics) *DetailsWorker {
	if !validInterval(seconds) {
		seconds = 5
	}
	runner, command := posixStreamCommand(runner, detailsStreamScript(script, seconds))
	ctx, cancel := context.WithCancel(context.Background())
	w := &DetailsWorker{results: make(chan DetailResult, 1), cancel: cancel, done: make(chan struct{})}
	go w.run(ctx, runner, command, notify, time.Duration(seconds)*time.Second, selection(selected))
	return w
}

func (w *DetailsWorker) run(parent context.Context, runner Runner, command string, notify func(), interval time.Duration, metrics Metrics) {
	defer close(w.done)
	defer close(w.results)

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	watchdog := time.AfterFunc(firstReadingTimeout+detailsReadingTimeout, cancel)

	publish := func(result DetailResult) {
		select {
		case <-w.results:
		default:
		}
		w.results <- result
		if notify != nil {
			notify()
		}
	}

	var frame []byte
	var inFrame, tooLarge bool
	var previous Details
	var previousAt time.Time
	err := runner.StreamCommand(ctx, command, maxDetailsOutput, func(line []byte) bool {
		if ctx.Err() != nil {
			return false
		}
		row := bytes.TrimRight(line, "\r\n")
		switch string(row) {
		case detailsBegin:
			frame, inFrame, tooLarge = frame[:0], true, false
		case detailsEnd, detailsError:
			if !inFrame {
				break
			}
			inFrame = false
			watchdog.Reset(interval + detailsReadingTimeout)
			if tooLarge || string(row) == detailsError {
				publish(DetailResult{Err: ErrMalformed})
				break
			}
			current, err := parseDetails(frame)
			if err != nil {
				publish(DetailResult{Err: err})
				break
			}
			current = metrics.FilterDetails(current)
			at := time.Now()
			if !previousAt.IsZero() {
				elapsed := at.Sub(previousAt).Seconds()
				networkRates(&current, previous, elapsed)
				diskRates(&current, previous, elapsed)
			}
			previous, previousAt = current, at
			publish(DetailResult{Details: current})
		default:
			if inFrame && !tooLarge {
				// SSH readers may include or omit the newline. Keep exactly
				// one line terminator per row in the frame.
				if len(row) >= maxDetailsOutput-len(frame) {
					tooLarge = true
					break
				}
				frame = append(frame, row...)
				frame = append(frame, '\n')
			}
		}
		return true
	})
	watchdog.Stop()
	if parent.Err() != nil {
		return
	}
	switch {
	case ctx.Err() != nil:
		err = ErrStalled
	case err == nil:
		err = ErrEnded
	}
	publish(DetailResult{Err: err})
}

func (w *DetailsWorker) Results() <-chan DetailResult { return w.results }
func (w *DetailsWorker) Done() <-chan struct{}        { return w.done }
func (w *DetailsWorker) Close() {
	if w != nil {
		w.close.Do(w.cancel)
	}
}

const detailsCommand = `# motty-monitor-details-v1
LC_ALL=C
export LC_ALL
[ -r /proc/stat ] && [ -r /proc/loadavg ] && [ -r /proc/uptime ] || exit 1
cores=$(awk '/^cpu[0-9]+ / { n++ } END { print n+0 }' /proc/stat)
physical=$(awk '/^physical id/{pid=$NF} /^core id/{seen[pid"-"$NF]=1} END{print length(seen)+0}' /proc/cpuinfo 2>/dev/null)
read -r load1 load5 load15 _ </proc/loadavg
read -r uptime _ </proc/uptime
printf 'info\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$cores" "$load1" "$load5" "$load15" "$uptime" "$(uname -r)" "${physical:-0}"
# Each mount's I/O comes from the block device that backs it: /proc/self/mountinfo
# gives every mount point its device number, which matches the major:minor a
# /proc/diskstats row carries. The match goes by the mount point, not by the df
# source name, so partitions, device-mapper volumes and bind mounts resolve to
# the right device; virtual filesystems (tmpfs) have no diskstats entry and
# overlay mounts get a virtual one, so both keep I/O unset rather than
# reporting zero.
# The listing is not restricted to local filesystems: df -l treats a network or
# FUSE mount as remote (a source such as JuiceFS:vol contains a colon) and drops
# it, which hid the NAS and object-store volumes most worth watching. timeout(1)
# bounds the scan so one stale mount cannot stall the sample; rows df already
# printed survive because awk reads them as they stream.
# One backing filesystem is listed once: bind mounts and btrfs subvolumes share
# a device number, and an overlay mount is counted under the device holding its
# upperdir (or its first lowerdir when read-only), so container roots do not
# repeat the disk they live on. An overlay whose backing path is outside this
# mount namespace, as when a container guest sees its own root and container
# bind mounts, has a virtual device and is matched to another such overlay by
# its statfs capacity instead; distinct real devices are never merged by size.
df_cmd="df -Pk"
if command -v timeout >/dev/null 2>&1; then df_cmd="timeout 2 $df_cmd"; fi
$df_cmd 2>/dev/null | awk '
function unescape(s) {
    gsub(/\\040/, " ", s); gsub(/\\011/, "\t", s); gsub(/\\012/, "\n", s); gsub(/\\134/, "\\", s)
    return s
}
function backingdev(path,    j, mp, best) {
    best = ""
    for (j = 1; j <= nmount; j++) {
        mp = mounts[j]
        if (fstype[mp] == "overlay") continue
        if (mp == "/" || path == mp || (length(path) > length(mp) && substr(path, 1, length(mp)) == mp && substr(path, length(mp) + 1, 1) == "/")) {
            if (length(mp) > length(best)) best = mp
        }
    }
    if (best != "") return devnum[best]
    return ""
}
BEGIN {
    while ((getline line < "/proc/diskstats") > 0) {
        n = split(line, df, " ")
        if (n >= 10) diskio[df[1] ":" df[2]] = df[6] "\t" df[10]
    }
    while ((getline line < "/proc/self/mountinfo") > 0) {
        n = split(line, mi, " ")
        if (n >= 5) {
            mp = unescape(mi[5])
            devnum[mp] = mi[3]
            fstype[mp] = ""; backing[mp] = ""
            sep = 0
            for (i = 6; i <= n; i++) if (mi[i] == "-") { sep = i; break }
            if (sep && sep + 3 <= n) {
                fstype[mp] = mi[sep + 1]
                opts = unescape(mi[sep + 3])
                upper = ""; lower = ""
                m = split(opts, opt, ",")
                for (i = 1; i <= m; i++) {
                    if (index(opt[i], "upperdir=") == 1) upper = substr(opt[i], 10)
                    else if (index(opt[i], "lowerdir=") == 1 && lower == "") {
                        lower = substr(opt[i], 10)
                        colon = index(lower, ":")
                        if (colon > 0) lower = substr(lower, 1, colon - 1)
                    }
                }
                backing[mp] = upper != "" ? upper : lower
            }
            mounts[++nmount] = mp
        }
    }
}
# The source may contain spaces (an SMB share such as //nas/Team Share), so the
# columns are found by their shape, not by counting fields from the left.
NR>1 && match($0, /[ \t]+[0-9]+[ \t]+[0-9]+[ \t]+[0-9]+[ \t]+[0-9]+%[ \t]+\//) {
    source = substr($0, 1, RSTART - 1); split(substr($0, RSTART, RLENGTH), size, " ")
    mount = substr($0, RSTART + RLENGTH - 1)
    virtual=(source=="tmpfs" || source=="devtmpfs" || mount ~ /^\/(dev|sys|proc|run)(\/|$)/ || mount ~ /^\/snap\// || mount ~ /^\/etc\/(hosts|hostname|resolv.conf)$/)
    overlay = (fstype[mount] == "overlay")
    key = ""
    if (overlay) {
        backing_dev = backingdev(backing[mount])
        if (backing_dev != "") key = "dev:" backing_dev
        else key = "cap:" size[1] ":" size[3]
    } else if (devnum[mount] != "") {
        key = "dev:" devnum[mount]
    }
    if (!virtual && key != "" && (key in slot)) {
        old = slot[key]
        # Prefer / as the row that stands for the filesystem, then a real mount
        # over an overlay counted under its backing device.
        if (smount[old] != "/" && (mount == "/" || (soverlay[old] && !overlay))) {
            smount[old] = mount; stotal[old] = size[1]; sused[old] = size[2]; savail[old] = size[3]; spercent[old] = size[4]; svirtual[old] = virtual; soverlay[old] = overlay
        }
        next
    }
    if (count >= 64) exit
    count++
    idx = ++rows
    smount[idx] = mount; stotal[idx] = size[1]; sused[idx] = size[2]; savail[idx] = size[3]; spercent[idx] = size[4]; svirtual[idx] = virtual; soverlay[idx] = overlay
    if (!virtual && key != "") slot[key] = idx
}
END {
    for (i = 1; i <= rows; i++) {
        key = devnum[smount[i]]
        if (key in diskio) {
            split(diskio[key], io, "\t")
            printf "disk\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\t1\n", stotal[i],sused[i],savail[i],spercent[i],svirtual[i],smount[i],io[1],io[2]
        } else {
            printf "disk\t%s\t%s\t%s\t%s\t%d\t%s\t0\t0\t0\n", stotal[i],sused[i],savail[i],spercent[i],svirtual[i],smount[i]
        }
    }
}'
awk 'NR>2 {
    split($0,parts,":"); name=parts[1]; gsub(/^[ \t]+|[ \t]+$/, "", name)
    rest=parts[2]; sub(/^[ \t]+/, "", rest); split(rest,v,/[ \t]+/)
    if (name!="lo") printf "net\t%s\t%s\t%s\n",name,v[1],v[9]
    if (++n>=64) exit
}' /proc/net/dev
# The addresses, link addresses and default routes of the interfaces /proc/net/dev
# just listed: iproute2 where it is installed, ifconfig and netstat otherwise.
if command -v ip >/dev/null 2>&1; then
ip -o addr show 2>/dev/null | awk '{
    name = $2; sub(/:$/, "", name); sub(/@.*/, "", name)
    if (name ~ /^lo/) next
    for (i = 3; i < NF; i++) if ($i == "inet" || $i == "inet6") {
        address = $(i + 1); mask = ""
        if (index(address, "/") > 0) { mask = address; sub(/.*\//, "", mask); sub(/\/.*/, "", address) }
        printf "netaddr\t%s\t%s\t%s\n", name, address, mask
    }
}'
ip -o link show 2>/dev/null | awk '{
    name = $2; sub(/:$/, "", name); sub(/@.*/, "", name)
    if (name ~ /^lo/) next
    for (i = 3; i < NF; i++) if ($i == "link/ether") printf "netlink\t%s\t%s\n", name, $(i + 1)
}'
ip route show default 2>/dev/null | awk '{
    gateway = ""; name = ""
    for (i = 1; i < NF; i++) { if ($i == "via") gateway = $(i + 1); else if ($i == "dev") name = $(i + 1) }
    if (gateway != "" && name != "") printf "netroute\t%s\t%s\n", name, gateway
}'
ip -6 route show default 2>/dev/null | awk '{
    gateway = ""; name = ""
    for (i = 1; i < NF; i++) { if ($i == "via") gateway = $(i + 1); else if ($i == "dev") name = $(i + 1) }
    if (gateway != "" && name != "") printf "netroute\t%s\t%s\n", name, gateway
}'
else
ifconfig -a 2>/dev/null | awk '
    /^[^ \t]/ { name = $1; sub(/:$/, "", name); sub(/@.*/, "", name) }
    name ~ /^lo/ { next }
    $1 == "ether" || $1 == "HWaddr" { printf "netlink\t%s\t%s\n", name, $2 }
    $1 == "inet" || $1 == "inet6" {
        address = $2; sub(/^addr:/, "", address)
        mask = ""
        if (index(address, "/") > 0) { mask = address; sub(/.*\//, "", mask); sub(/\/.*/, "", address) }
        for (i = 3; i < NF; i++) {
            if ($i == "netmask") mask = $(i + 1)
            else if ($i ~ /^Mask:/) { mask = $i; sub(/^Mask:/, "", mask) }
        }
        sub(/%.*/, "", address)
        if (address != "") printf "netaddr\t%s\t%s\t%s\n", name, address, mask
    }
'
if command -v netstat >/dev/null 2>&1; then
netstat -rn 2>/dev/null | awk '$1 == "0.0.0.0" && $2 != "0.0.0.0" && NF >= 8 { printf "netroute\t%s\t%s\n", $NF, $2 }'
netstat -rn -6 2>/dev/null | awk '$1 == "::/0" && $2 != "::" && NF >= 7 { printf "netroute\t%s\t%s\n", $NF, $2 }'
fi
fi
# The sockets this host listens on: ss where iproute2 is installed, netstat's
# -l list where it is not (that one has no process column without root).
if command -v ss >/dev/null 2>&1; then
ss -H -lntup 2>/dev/null | awk '
    {
        proto = $1; local = $5
        host = local; sub(/:[^:]*$/, "", host); gsub(/\[/, "", host); gsub(/\]/, "", host)
        port = local; sub(/.*:/, "", port)
        if (port !~ /^[0-9]+$/) next
        if (host == "" || host == "*") host = "0.0.0.0"
        users = ""; for (i = 7; i <= NF; i++) users = users " " $i
        process = "-"; pid = 0
        if ((k = index(users, "users:")) > 0) {
            inner = substr(users, k)
            if ((q = index(inner, "\"")) > 0) {
                rest = substr(inner, q + 1)
                if ((q2 = index(rest, "\"")) > 1) process = substr(rest, 1, q2 - 1)
            }
            if ((k2 = index(inner, "pid=")) > 0) {
                digits = substr(inner, k2 + 4); sub(/[^0-9].*/, "", digits)
                if (digits != "") pid = digits
            }
        }
        printf "listen\t%s\t%s\t%s\t%s\t%s\n", proto, host, port, process, pid
        if (++count >= 64) exit
    }'
else
netstat -lntu 2>/dev/null | awk '
    NR > 2 {
        proto = $1; local = $4
        host = local; sub(/:[^:]*$/, "", host); gsub(/\[/, "", host); gsub(/\]/, "", host)
        port = local; sub(/.*:/, "", port)
        if (port !~ /^[0-9]+$/) next
        if (host == "" || host == "*") host = "0.0.0.0"
        printf "listen\t%s\t%s\t%s\t-\t0\n", proto, host, port
        if (++count >= 64) exit
    }'
fi
` + loginsCommand + processesCommand

// processesCommand reads what the host is running and how its kernel breaks its
// memory down. ps orders by CPU, and a name is the rest of the row after the RSS:
// `comm` may contain spaces, and the last column runs to the end of the line.
const processesCommand = `# motty-monitor-processes-v1
ps -eo pid,pcpu,pmem,rss,comm --sort=-pcpu 2>/dev/null | awk 'NR>1 && NR<=1025 {
	name = $5
	for (i = 6; i <= NF; i++) name = name " " $i
	printf "proc\t%s\t%s\t%s\t%s\t%s\n", $1, $2, $3, $4, name
}'
awk '
/MemTotal:/ { total = $2 }
/MemAvailable:/ { available = $2 }
/MemFree:/ { free = $2 }
/^Buffers:/ { buffers = $2 }
/^Cached:/ { cached = $2 }
/^SwapTotal:/ { swaptotal = $2 }
/^SwapFree:/ { swapfree = $2 }
/^SReclaimable:/ { reclaimable = $2 }
/^Shmem:/ { shmem = $2 }
END {
	# Kernels before 3.14 have no MemAvailable; estimate it as the sampler does.
	if (available == "" && total != "") {
		available = free + buffers + cached + reclaimable - shmem
		if (available < 0) available = 0
		if (available > total + 0) available = total
	}
	printf "mem\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", total, available, free, buffers, cached, swaptotal, swapfree
}
' /proc/meminfo
`

const loginsCommand = `if command -v who >/dev/null 2>&1 && logins=$(who 2>/dev/null); then
	printf 'logins-ready\n'
	printf '%s\n' "$logins" | awk 'NF>=3 {
		if (++count>32) { print "logins-truncated"; exit }
		printf "login\t%s\t%s\t", $1, $2
		for (i=3; i<=NF; i++) printf "%s%s", (i==3 ? "" : " "), $i
		printf "\n"
	}'
else
	printf 'logins-unavailable\n'
fi
`

// maxNetworkAddresses bounds the addresses one interface may report: an
// interface may carry several aliases of each family, and the network table
// shows the first of each while the rest stay reachable in its hint.
const maxNetworkAddresses = 8

// maxListens bounds the listening sockets one host reports: a desktop with a
// full container stack settles well below it.
const maxListens = 64

// maxProcesses bounds the process rows one host reports. It is a bound on one
// reading, not a screenful: a busy container host runs a few hundred, and the
// panel scrolls and searches them like any other list.
const maxProcesses = 1024

// maxDetailsOutput bounds one details reading. The payload carries every
// process of a large host along with the disks, interfaces, sockets and
// logins, so the limit follows maxProcesses rather than a screenful.
const maxDetailsOutput = 512 << 10

func parseDetails(data []byte) (Details, error) {
	var d Details
	if len(data) > maxDetailsOutput {
		return d, ErrMalformed
	}
	// The interface rows and their metadata arrive in either order, so the
	// addresses and link data wait for the rows they name.
	addresses := make(map[string][]string, 8)
	masks4 := make(map[string]string, 8)
	masks6 := make(map[string]string, 8)
	macs := make(map[string]string, 8)
	gateways := make(map[string]string, 8)
	for _, line := range strings.Split(string(data), "\n") {
		p := strings.SplitN(strings.TrimSuffix(line, "\r"), "\t", 10)
		switch p[0] {
		case "logins-ready":
			d.LoginsAvailable = true
		case "logins-unavailable":
			d.LoginsAvailable = false
		case "logins-truncated":
			d.LoginsTruncated = true
		case "login":
			if len(p) != 4 || len(d.Logins) >= 32 || !d.LoginsAvailable {
				continue
			}
			user, terminal, since := detailText(p[1], 64), detailText(p[2], 64), detailText(p[3], 160)
			if user != "" && terminal != "" && since != "" {
				d.Logins = append(d.Logins, Login{User: user, Terminal: terminal, Since: since})
			}
		case "info":
			if len(p) != 7 && len(p) != 8 {
				return Details{}, ErrMalformed
			}
			n, err := strconv.Atoi(p[1])
			if err != nil || n < 1 || n > 1<<20 {
				return Details{}, ErrMalformed
			}
			d.CPUCount = n
			for i := range d.Load {
				v, ok := detailFloat(p[i+2])
				if !ok {
					return Details{}, ErrMalformed
				}
				d.Load[i] = v
			}
			v, ok := detailFloat(p[5])
			if !ok {
				return Details{}, ErrMalformed
			}
			d.Uptime = v
			d.Kernel = detailText(p[6], 120)
			if len(p) == 8 {
				if phys, err := strconv.Atoi(p[7]); err == nil && phys > 0 && phys <= 1<<20 {
					d.CPUPhysicalCount = phys
				}
			}
		case "disk":
			// disk\t<total>\t<used>\t<available>\t<percent>%\t<virtual>\t<mount>[\t<sectors read>\t<sectors written>\t<has io>]
			if len(p) < 7 || len(d.Disks) >= 64 || !strings.HasPrefix(p[6], "/") {
				continue
			}
			total, ok1 := detailBytes(p[1])
			used, ok2 := detailBytes(p[2])
			available, ok3 := detailBytes(p[3])
			percent, ok4 := detailFloat(strings.TrimSuffix(p[4], "%"))
			if !ok1 || !ok2 || !ok3 || !ok4 || total == 0 {
				continue
			}
			disk := Disk{Path: detailText(p[6], 2048), Total: total, Used: used, Available: available, Percent: min(percent, 100), Virtual: p[5] == "1"}
			if len(p) == 10 && p[9] == "1" {
				read, okr := detailSectors(p[7])
				write, okw := detailSectors(p[8])
				if okr && okw {
					disk.readBytes, disk.writeBytes, disk.ioCounters = read, write, true
				}
			}
			d.Disks = append(d.Disks, disk)
		case "net":
			if len(p) != 4 || len(d.Networks) >= 64 {
				continue
			}
			rx, e1 := strconv.ParseUint(p[2], 10, 64)
			tx, e2 := strconv.ParseUint(p[3], 10, 64)
			if e1 == nil && e2 == nil {
				d.Networks = append(d.Networks, Network{Name: detailText(p[1], 64), Received: rx, Sent: tx})
			}
		case "netaddr":
			// netaddr\t<name>\t<address>[\t<mask or prefix>]
			if len(p) < 3 || len(p) > 4 {
				continue
			}
			name, address := detailText(p[1], 64), detailText(p[2], 64)
			if name == "" || address == "" {
				continue
			}
			if list := addresses[name]; len(list) < maxNetworkAddresses && !hasAddress(list, address) {
				addresses[name] = append(list, address)
			}
			rawMask := ""
			if len(p) == 4 {
				rawMask = detailText(p[3], 64)
			}
			if strings.Contains(address, ":") {
				if masks6[name] == "" {
					masks6[name] = normalizeNetworkMask(rawMask, true)
				}
			} else if masks4[name] == "" {
				masks4[name] = normalizeNetworkMask(rawMask, false)
			}
		case "netlink":
			if len(p) != 3 {
				continue
			}
			name := detailText(p[1], 64)
			if name == "" || macs[name] != "" {
				continue
			}
			macs[name] = normalizeNetworkMAC(p[2])
		case "netroute":
			if len(p) != 3 {
				continue
			}
			name := detailText(p[1], 64)
			if name == "" || gateways[name] != "" {
				continue
			}
			gateways[name] = normalizeNetworkGateway(p[2])
		case "listen":
			// listen\t<proto>\t<address>\t<port>\t<process>\t<pid>
			if len(p) != 6 || len(d.Listens) >= maxListens {
				continue
			}
			port, err := strconv.Atoi(p[3])
			if err != nil || port < 1 || port > 65535 {
				continue
			}
			pid, err := strconv.Atoi(p[5])
			if err != nil || pid < 0 {
				pid = 0
			}
			d.Listens = append(d.Listens, Listen{
				Proto: detailText(p[1], 8), Address: detailText(p[2], 64),
				Port: port, Process: detailText(p[4], 64), PID: pid,
			})
		case "proc":
			// proc\t<pid>\t<cpu>\t<mem%>\t<rss KB>\t<name>
			if len(p) != 6 || len(d.Processes) >= maxProcesses {
				continue
			}
			pid, err := strconv.Atoi(p[1])
			if err != nil || pid < 1 {
				continue
			}
			cpu, ok1 := detailFloat(p[2])
			percent, ok2 := detailFloat(p[3])
			rss, ok3 := detailBytes(p[4])
			name := detailText(p[5], 64)
			if !ok1 || !ok2 || !ok3 || name == "" {
				continue
			}
			d.Processes = append(d.Processes, Process{
				PID: pid, Name: name, CPUPercent: cpu,
				MemoryPercent: min(percent, 100), MemoryBytes: rss,
			})
		case "mem":
			// mem\t<total>\t<available>\t<free>\t<buffers>\t<cached>\t<swap total>\t<swap free> in KB
			if len(p) != 8 {
				continue
			}
			total, ok1 := detailBytes(p[1])
			available, ok2 := detailBytes(p[2])
			free, ok3 := detailBytes(p[3])
			buffers, ok4 := detailBytes(p[4])
			cached, ok5 := detailBytes(p[5])
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || total == 0 {
				continue
			}
			swapTotal, ok6 := detailBytes(p[6])
			swapFree, ok7 := detailBytes(p[7])
			if !ok6 || !ok7 {
				continue
			}
			d.Memory = MemoryDetail{Total: total, Available: min(available, total), Free: min(free, total),
				Buffers: min(buffers, total), Cached: min(cached, total),
				SwapTotal: swapTotal, SwapFree: min(swapFree, swapTotal)}

		}
	}
	for i := range d.Networks {
		name := d.Networks[i].Name
		d.Networks[i].Addresses = networkAddresses(addresses[name])
		d.Networks[i].MAC = macs[name]
		d.Networks[i].Gateway = gateways[name]
		d.Networks[i].Netmask = masks4[name]
		if d.Networks[i].Netmask == "" {
			d.Networks[i].Netmask = masks6[name]
		}
	}
	sort.SliceStable(d.Listens, func(i, j int) bool {
		if d.Listens[i].Port != d.Listens[j].Port {
			return d.Listens[i].Port < d.Listens[j].Port
		}
		return d.Listens[i].Proto < d.Listens[j].Proto
	})
	// The rows are kept in CPU order whichever sort the panel shows: a later
	// re-order is the panel's, over the reading the host has already given.
	sort.SliceStable(d.Processes, func(i, j int) bool {
		if d.Processes[i].CPUPercent != d.Processes[j].CPUPercent {
			return d.Processes[i].CPUPercent > d.Processes[j].CPUPercent
		}
		return d.Processes[i].PID < d.Processes[j].PID
	})
	if d.CPUCount == 0 {
		return Details{}, fmt.Errorf("%w: no system details", ErrMalformed)
	}
	sort.SliceStable(d.Disks, func(i, j int) bool {
		a, b := d.Disks[i], d.Disks[j]
		if (a.Path == "/") != (b.Path == "/") {
			return a.Path == "/"
		}
		if a.Virtual != b.Virtual {
			return !a.Virtual
		}
		return a.Percent > b.Percent
	})
	return d, nil
}

// networkAddresses keeps what one row shows of an interface's addresses: the
// platform's own text, at most maxNetworkAddresses, IPv4 before IPv6, no
// duplicates.
func networkAddresses(values []string) []string {
	out := make([]string, 0, maxNetworkAddresses)
	for _, value := range values {
		address := detailText(value, 64)
		if address == "" || hasAddress(out, address) {
			continue
		}
		out = append(out, address)
		if len(out) == maxNetworkAddresses {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return !strings.Contains(out[i], ":") && strings.Contains(out[j], ":")
	})
	return out
}

// normalizeNetworkMask turns the mask spellings platforms print into the one
// the table shows: dotted IPv4 masks, or an IPv6 prefix such as "/64". A value
// that is not a valid mask is dropped rather than shown as if it were one.
func normalizeNetworkMask(raw string, ipv6 bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		raw = strings.TrimPrefix(raw, "/")
		if raw == "" {
			return ""
		}
	}
	if len(raw) > 2 && (strings.HasPrefix(raw, "0x") || strings.HasPrefix(raw, "0X")) {
		value, err := strconv.ParseUint(raw[2:], 16, 32)
		if err != nil {
			return ""
		}
		return formatIPv4Mask(uint32(value))
	}
	if dotted, ok := normalizeIPv4MaskDotted(raw); ok {
		return dotted
	}
	prefix, err := strconv.Atoi(raw)
	if err != nil || prefix < 0 {
		return ""
	}
	if ipv6 {
		if prefix > 128 {
			return ""
		}
		return "/" + strconv.Itoa(prefix)
	}
	if prefix > 32 {
		return ""
	}
	return formatIPv4Mask(^uint32(0) << uint(32-prefix))
}

func normalizeIPv4MaskDotted(raw string) (string, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 4 {
		return "", false
	}
	var mask uint32
	for _, part := range parts {
		octet, err := strconv.Atoi(part)
		if err != nil || octet < 0 || octet > 255 {
			return "", false
		}
		mask = mask<<8 | uint32(octet)
	}
	return formatIPv4Mask(mask), true
}

func formatIPv4Mask(mask uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", mask>>24, mask>>16&0xff, mask>>8&0xff, mask&0xff)
}

func normalizeNetworkMAC(raw string) string {
	raw = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "-", ":")
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 6 {
		return ""
	}
	for _, part := range parts {
		if len(part) != 2 {
			return ""
		}
		for i := 0; i < len(part); i++ {
			if b := part[i]; b < '0' || b > '9' && b < 'a' || b > 'f' {
				return ""
			}
		}
	}
	return raw
}

func normalizeNetworkGateway(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// IPv6 link-local gateways may carry an interface zone (fe80::1%en0).
	if zone := strings.IndexByte(raw, '%'); zone >= 0 {
		raw = raw[:zone]
	}
	if ip := net.ParseIP(raw); ip != nil {
		return ip.String()
	}
	return ""
}

func hasAddress(list []string, address string) bool {
	for _, existing := range list {
		if existing == address {
			return true
		}
	}
	return false
}

func detailText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(value, ""))
	r := []rune(strings.TrimSpace(value))
	if len(r) > limit {
		r = r[:limit]
	}
	return string(r)
}
func detailFloat(value string) (float64, bool) {
	v, e := strconv.ParseFloat(value, 64)
	return v, e == nil && !math.IsInf(v, 0) && !math.IsNaN(v) && v >= 0
}
func detailBytes(value string) (uint64, bool) {
	v, e := strconv.ParseUint(value, 10, 64)
	return v << 10, e == nil && v <= math.MaxUint64>>10
}

// detailSectors converts a /proc/diskstats sector count, which the kernel always
// reports in 512-byte units, to bytes.
func detailSectors(value string) (uint64, bool) {
	v, e := strconv.ParseUint(value, 10, 64)
	return v << 9, e == nil && v <= math.MaxUint64>>9
}
func networkRates(current *Details, previous Details, seconds float64) {
	if seconds <= 0 {
		return
	}
	for i := range current.Networks {
		for _, before := range previous.Networks {
			after := &current.Networks[i]
			if before.Name == after.Name {
				after.ReceivePerSecond = rate(before.Received, after.Received, seconds)
				after.SendPerSecond = rate(before.Sent, after.Sent, seconds)
				after.HasRate = true
				break
			}
		}
	}
}

// diskRates turns each mount's cumulative device counters into throughput
// between the two readings. A disk whose counters were not reported keeps
// HasIO false; a counter that moved backwards (a reset device) reports zero
// rather than a wrapped rate.
func diskRates(current *Details, previous Details, seconds float64) {
	if seconds <= 0 {
		return
	}
	for i := range current.Disks {
		after := &current.Disks[i]
		if !after.ioCounters {
			continue
		}
		for j := range previous.Disks {
			before := &previous.Disks[j]
			if before.Path != after.Path || !before.ioCounters {
				continue
			}
			after.ReadBytesPerSecond = rate(before.readBytes, after.readBytes, seconds)
			after.WriteBytesPerSecond = rate(before.writeBytes, after.writeBytes, seconds)
			after.HasIO = true
			break
		}
	}
}
