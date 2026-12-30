package remotestats

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// UTF-8 interface names and metadata can exceed the Linux line budget on
// high-core-count hosts. Keep a separate bound for this single JSON record.
const maxWindowsLineBytes = 32 << 10

const (
	// windowsQueryTimeoutSeconds bounds each WMI query in the sampler script.
	// A single loop iteration can run all windowsLoopQueryCount queries
	// (sample probes plus the GPU probe) in sequence, so the Go watchdog budget
	// in worker.go is derived from these values and must stay above their sum.
	windowsQueryTimeoutSeconds = 3
	windowsLoopQueryCount      = 12
)

// windowsInputCommand is the whole SSH command for a remote Windows monitor.
// PowerShell reads its script from standard input, so a host whose OpenSSH
// default shell is cmd.exe or PowerShell runs the same command. The script
// stays off the command line: there is no cmd.exe length limit to work around,
// and nothing is compressed, base64-encoded or evaluated as a script block.
const windowsInputCommand = `powershell.exe -NoLogo -NoProfile -NonInteractive -Command -`

// inputRunner is a Runner that can also feed a command's stdin. The Windows
// monitor sends its script that way so it reaches PowerShell verbatim over the
// session channel.
type inputRunner interface {
	StreamCommandInput(ctx context.Context, command string, input []byte, maxLineBytes int, line func([]byte) bool) error
}

// windowsMonitorScript returns the PowerShell monitor script with the
// requested interval and metrics applied. PowerShell's -Command - reads
// standard input one complete line at a time and does not accumulate
// multi-line blocks, so the script is compacted onto a single line.
func windowsMonitorScript(seconds int, selected ...Metrics) string {
	if !validInterval(seconds) {
		seconds = 2
	}
	script := strings.ReplaceAll(windowsScript, "__INTERVAL__", strconv.Itoa(seconds))
	script = strings.ReplaceAll(script, "__QUERY_TIMEOUT__", strconv.Itoa(windowsQueryTimeoutSeconds))
	if len(selected) > 0 {
		script = selectedWindows(script, selection(selected))
	}
	return compactPowerShell(script)
}

// compactPowerShell removes comments and joins script lines with statement
// separators, leaving block continuations attached to their opening or closing
// brace. The monitor templates use one logical PowerShell statement per line,
// so the resulting line means the same thing to the parser.
func compactPowerShell(script string) string {
	var lines []string
	for _, raw := range strings.Split(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	var out strings.Builder
	for i, line := range lines {
		if i > 0 {
			prev := lines[i-1]
			switch {
			case strings.HasSuffix(prev, "{"), strings.HasSuffix(prev, ","), strings.HasSuffix(prev, "|"), strings.HasPrefix(line, "{"), startsPowerShellContinuation(line):
				out.WriteByte(' ')
			default:
				out.WriteString("; ")
			}
		}
		out.WriteString(line)
	}
	out.WriteByte('\n')
	return out.String()
}

func startsPowerShellContinuation(line string) bool {
	for _, keyword := range []string{"else", "elseif", "catch", "finally"} {
		if line == keyword || strings.HasPrefix(line, keyword+" ") || strings.HasPrefix(line, keyword+"{") {
			return true
		}
	}
	return false
}

type windowsInputRunner struct {
	input  inputRunner
	script []byte
}

func (runner windowsInputRunner) StreamCommand(ctx context.Context, command string, maxLineBytes int, line func([]byte) bool) error {
	return runner.input.StreamCommandInput(ctx, command, runner.script, maxLineBytes, line)
}

type windowsInputUnsupported struct{}

var errWindowsInputUnsupported = errors.New("remote stats: Windows monitor requires command stdin")

func (windowsInputUnsupported) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errWindowsInputUnsupported
}

func StartWindows(runner Runner, notify func(), seconds int, selected ...Metrics) *Worker {
	if !validInterval(seconds) {
		seconds = 2
	}
	command := ""
	if local, ok := localWindowsRunner(runner, seconds, selection(selected)); ok {
		runner = local
	} else {
		command = windowsInputCommand
		if input, ok := runner.(inputRunner); ok {
			runner = windowsInputRunner{input: input, script: []byte(windowsMonitorScript(seconds, selected...))}
		} else {
			runner = windowsInputUnsupported{}
		}
	}
	first, next := windowsWatchdog(time.Duration(seconds) * time.Second)
	return startCommand(runner, notify, first, next, command, kindWindows, selected...)
}

const windowsScript = `# motty-monitor-windows-v1
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
$WarningPreference='SilentlyContinue'
[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding($false)
[Threading.Thread]::CurrentThread.CurrentCulture=[Globalization.CultureInfo]::InvariantCulture
function Query($name) { @(Get-CimInstance -ClassName $name -OperationTimeoutSec __QUERY_TIMEOUT__ -ErrorAction Stop) }
function Percent($value) {
    if ($null -eq $value) { return $null }
    $parsed=0.0
    if (![double]::TryParse([string]$value,[Globalization.NumberStyles]::Float,[Globalization.CultureInfo]::InvariantCulture,[ref]$parsed)) { return $null }
    if ([double]::IsNaN($parsed) -or [double]::IsInfinity($parsed) -or $parsed -lt 0 -or $parsed -gt 100) { return $null }
    return $parsed
}
` + windowsGPUProbe + `
$meta=$null
$gpuControllers=@()
$lastMeta=[DateTime]::MinValue
$lastGPU=[DateTime]::MinValue
while ($true) {
    try { $os=(Query 'Win32_OperatingSystem')[0]; if (!$os -or !$os.TotalVisibleMemorySize -or $null -eq $os.FreePhysicalMemory) { throw 'unavailable' } }
    catch { [Console]::WriteLine('gop-stats-unsupported Windows'); exit 0 }
    $cpu=$null; $coreRows=@(); $count=0
    try { $cpus=Query 'Win32_PerfFormattedData_Counters_ProcessorInformation' }
    catch { $cpus=@() }
    if (@($cpus | Where-Object { $_.Name -eq '_Total' -and $null -ne (Percent $_.PercentProcessorTime) }).Count -eq 0) {
        try { $cpus=Query 'Win32_PerfFormattedData_PerfOS_Processor' } catch { $cpus=@() }
    }
    foreach ($c in $cpus) {
        if ($c.Name -eq '_Total') {
            $value=Percent $c.PercentProcessorTime
            if ($null -ne $value) { $cpu=$value }
        }
        elseif ($c.Name -match '^[0-9]+(,[0-9]+)?$') {
            $count++
            if ($coreRows.Count -lt 256) {
                $value=Percent $c.PercentProcessorTime
                if ($null -ne $value) { $coreRows+=@{id=[string]$c.Name;percent=$value} }
            }
        }
    }
    $net=@(); $netOK=$true
    try {
        # The addresses of each adapter, keyed by description: a performance
        # counter's instance name spells the trademark 'Intel[R]' where an
        # adapter description spells it 'Intel(R)', so the name is folded to the
        # description's spelling before the two are matched.
        $adapters=@{}
        try {
            foreach ($a in (Query 'Win32_NetworkAdapterConfiguration' | Where-Object { $_.IPEnabled -eq $true } | Select-Object -First 16)) {
                $desc=([string]$a.Description) -replace '\[R\]','(R)' -replace '\[TM\]','(TM)'
                $ips=@($a.IPAddress | Where-Object { $_ -and ([string]$_).Length -le 64 })
                $subnets=@($a.IPSubnet | Where-Object { $_ -and ([string]$_).Length -le 64 })
                $addresses=@($ips | Select-Object -First 8)
                if ($desc -and $addresses.Count -gt 0) {
                    $masks=@()
                    for ($i=0; $i -lt $addresses.Count; $i++) { if ($i -lt $subnets.Count) { $masks+=[string]$subnets[$i] } }
                    $gateway=''
                    $gateways=@($a.DefaultIPGateway | Where-Object { $_ -and ([string]$_).Length -le 64 })
                    if ($gateways.Count -gt 0) { $gateway=[string]$gateways[0] }
                    $mac=''
                    if ($a.MACAddress) { $mac=[string]$a.MACAddress }
                    $adapters[$desc]=@{addr=$addresses;mask=$masks;mac=$mac;gw=$gateway}
                }
            }
        } catch { }
        foreach ($n in (Query 'Win32_PerfFormattedData_Tcpip_NetworkInterface' | Select-Object -First 16)) {
            if ($n.Name -match '(?i)loopback') { continue }
            if ($null -eq $n.BytesReceivedPersec -or $null -eq $n.BytesSentPersec) { $netOK=$false; continue }
            $name=[string]$n.Name; if ($name.Length -gt 64) { $name=$name.Substring(0,64) }
            $entry=@{name=$name;rx=[uint64]$n.BytesReceivedPersec;tx=[uint64]$n.BytesSentPersec}
            $key=([string]$n.Name) -replace '\[R\]','(R)' -replace '\[TM\]','(TM)'
            if ($adapters.ContainsKey($key)) {
                $adapter=$adapters[$key]
                $entry['addr']=$adapter['addr']
                $entry['mask']=$adapter['mask']
                $entry['mac']=$adapter['mac']
                $entry['gw']=$adapter['gw']
            }
            $net+=$entry
        }
    } catch { $netOK=$false }
    if ($net.Count -eq 0) { $netOK=$false }
    if (!$meta -or (([DateTime]::UtcNow-$lastMeta).TotalSeconds -ge 5)) {
        $disks=@()
        # Read/write throughput per logical disk, keyed by its drive name ("C:"),
        # so each capacity row carries the I/O of the volume it shows.
        $diskIO=@{}
        try {
            foreach ($p in (Query 'Win32_PerfFormattedData_PerfDisk_LogicalDisk' | Select-Object -First 64)) {
                if ($p.Name -eq '_Total' -or $null -eq $p.DiskReadBytesPersec -or $null -eq $p.DiskWriteBytesPersec) { continue }
                $diskIO[[string]$p.Name]=@{r=[uint64]$p.DiskReadBytesPersec;w=[uint64]$p.DiskWriteBytesPersec}
            }
        } catch { }
        try {
            foreach ($d in (Query 'Win32_LogicalDisk' | Where-Object { $_.DriveType -eq 3 -and $_.Size -gt 0 -and $null -ne $_.FreeSpace } | Select-Object -First 32)) {
                $id=[string]$d.DeviceID
                $entry=@{path=($id+'\');total=[uint64]$d.Size;free=[uint64]$d.FreeSpace}
                if ($diskIO.ContainsKey($id)) { $entry['read']=[uint64]$diskIO[$id].r; $entry['write']=[uint64]$diskIO[$id].w; $entry['io']=$true }
                $disks+=$entry
            }
        } catch { }
        if ($count -eq 0) { try { $count=[int](Query 'Win32_ComputerSystem')[0].NumberOfLogicalProcessors } catch { } }
        $physical=0
        try {
            foreach ($processor in (Query 'Win32_Processor')) {
                if ($null -eq $processor.NumberOfCores -or $processor.NumberOfCores -le 0) { throw 'unavailable' }
                $physical += [int]$processor.NumberOfCores
                if ($physical -gt 1048576) { throw 'unavailable' }
            }
        } catch { $physical=0 }
        $meta=@{count=$count;physical=$physical;kernel=('Windows '+[string]$os.Version);disks=$disks;primaryDisk=([string]$os.SystemDrive+'\')}
        $lastMeta=[DateTime]::UtcNow
    }
    $payload=@{cpu=$cpu;total=([uint64]$os.TotalVisibleMemorySize*1024);free=([uint64]$os.FreePhysicalMemory*1024);uptime=[math]::Max(0,([DateTime]::Now-$os.LastBootUpTime).TotalSeconds);cores=@($coreRows);net=@($net);networkAvailable=$netOK;meta=$meta;gpus=@(Read-GPUs $gpuControllers)}
    $json=ConvertTo-Json -InputObject $payload -Depth 6 -Compress
    [Console]::WriteLine('gop-stats-win-v1 '+$json)
    # Probe after the first reading is out: adapter enumeration and property
    # queries must not delay the first sample past its timeout.
    if (([DateTime]::UtcNow-$lastGPU).TotalSeconds -ge 5) {
        $gpuControllers=@(Get-GPUControllers)
        $lastGPU=[DateTime]::UtcNow
    }
    Start-Sleep -Seconds __INTERVAL__
}`

func parseWindows(line []byte) (Result, error) {
	var r struct {
		CPU         *float64 `json:"cpu"`
		Total, Free uint64
		Uptime      float64
		Cores       []struct {
			ID      string
			Percent float64
		}
		Net []struct {
			Name   string
			RX, TX uint64
			Addr   []string `json:"addr"`
			Mask   []string `json:"mask"`
			MAC    string   `json:"mac"`
			GW     string   `json:"gw"`
		}
		NetworkAvailable bool
		GPUs             []windowsGPUReading
		Meta             struct {
			PrimaryDisk string
			Count       int
			Physical    int
			Kernel      string
			Disks       []struct {
				Path        string
				Total, Free uint64
				Read, Write uint64
				IO          bool
			}
		}
	}
	if len(line) > maxWindowsLineBytes || json.Unmarshal([]byte(strings.TrimPrefix(string(line), "gop-stats-win-v1 ")), &r) != nil || r.Total == 0 || r.Free > r.Total || math.IsNaN(r.Uptime) || math.IsInf(r.Uptime, 0) || r.Uptime < 0 || len(r.Cores) > 256 || len(r.Net) > 16 || len(r.GPUs) > MaxGPUs || len(r.Meta.Disks) > 32 || r.Meta.Count < 0 || r.Meta.Count > 1<<20 {
		return Result{}, ErrMalformed
	}
	s := Sample{MemoryTotalBytes: r.Total, MemoryUsedBytes: r.Total - r.Free, UptimeSeconds: r.Uptime, CPUUnavailable: r.CPU == nil, NetworkUnavailable: !r.NetworkAvailable}
	if r.CPU != nil {
		if !validPercent(*r.CPU) {
			return Result{}, ErrMalformed
		}
		s.CPUPercent = *r.CPU
	}
	seen := make(map[string]bool, len(r.Cores))
	for _, c := range r.Cores {
		if !validCoreID(c.ID) || seen[c.ID] || !validPercent(c.Percent) {
			return Result{}, ErrMalformed
		}
		seen[c.ID] = true
		s.Cores = append(s.Cores, Core{ID: c.ID, Percent: c.Percent})
	}
	d := Details{LoadUnavailable: true, PrimaryDisk: detailText(r.Meta.PrimaryDisk, 32), CPUCount: r.Meta.Count, CPUPhysicalCount: r.Meta.Physical, Uptime: r.Uptime, Kernel: detailText(r.Meta.Kernel, 120)}
	s.GPUs = windowsGPUs(r.GPUs)
	for _, n := range r.Net {
		if math.MaxUint64-s.ReceiveBytesPerSecond < n.RX || math.MaxUint64-s.SendBytesPerSecond < n.TX {
			return Result{}, ErrMalformed
		}
		s.ReceiveBytesPerSecond += n.RX
		s.SendBytesPerSecond += n.TX
		netmask := ""
		for i, address := range n.Addr {
			if strings.Contains(address, ":") || i >= len(n.Mask) {
				continue
			}
			if mask := normalizeNetworkMask(n.Mask[i], false); mask != "" {
				netmask = mask
				break
			}
		}
		if netmask == "" {
			for i, address := range n.Addr {
				if !strings.Contains(address, ":") || i >= len(n.Mask) {
					continue
				}
				if mask := normalizeNetworkMask(n.Mask[i], true); mask != "" {
					netmask = mask
					break
				}
			}
		}
		d.Networks = append(d.Networks, Network{
			Name: detailText(n.Name, 64), ReceivePerSecond: n.RX, SendPerSecond: n.TX, HasRate: true, TotalsUnavailable: true,
			Addresses: networkAddresses(n.Addr), MAC: normalizeNetworkMAC(n.MAC),
			Gateway: normalizeNetworkGateway(n.GW), Netmask: netmask,
		})
	}
	for _, disk := range r.Meta.Disks {
		if disk.Total == 0 || disk.Free > disk.Total {
			continue
		}
		d.Disks = append(d.Disks, Disk{Path: detailText(disk.Path, 2048), Used: disk.Total - disk.Free, Total: disk.Total, Available: disk.Free, Percent: 100 * float64(disk.Total-disk.Free) / float64(disk.Total), ReadBytesPerSecond: disk.Read, WriteBytesPerSecond: disk.Write, HasIO: disk.IO})
	}
	sort.Slice(s.Cores, func(i, j int) bool {
		a, b := coreOrder(s.Cores[i].ID)
		x, y := coreOrder(s.Cores[j].ID)
		if a != x {
			return a < x
		}
		return b < y
	})
	return Result{Sample: s, Details: &d}, nil
}

func coreOrder(id string) (int, int) {
	a, b, ok := strings.Cut(id, ",")
	if !ok {
		n, _ := strconv.Atoi(a)
		return 0, n
	}
	x, _ := strconv.Atoi(a)
	y, _ := strconv.Atoi(b)
	return x, y
}

func validCoreID(id string) bool {
	if id == "" || len(id) > 16 {
		return false
	}
	a, b, group := strings.Cut(id, ",")
	if _, err := strconv.ParseUint(a, 10, 20); err != nil {
		return false
	}
	if group {
		if _, err := strconv.ParseUint(b, 10, 20); err != nil {
			return false
		}
	}
	return true
}

func validPercent(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 100 }
