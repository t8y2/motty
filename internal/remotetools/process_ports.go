package remotetools

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// ReadProcessPorts reads listening TCP and bound UDP ports as the session user.
// A missing socket tool or hidden PID leaves the process table usable.
func ReadProcessPorts(ctx context.Context, runner Runner) map[int]string {
	command := linuxProcessPorts
	switch runnerSystem(runner) {
	case "windows":
		command = encodePowerShell(windowsProcessPorts)
	case "darwin":
		command = darwinProcessPorts
	}
	output, err := runner.RunCommand(ctx, command, maxOutput)
	if err != nil {
		return nil
	}
	byPID := make(map[int][]int)
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		port, portErr := strconv.Atoi(fields[1])
		if pidErr == nil && pid > 0 && portErr == nil && port > 0 && port <= 65535 {
			byPID[pid] = append(byPID[pid], port)
		}
	}
	ports := make(map[int]string, len(byPID))
	for pid, numbers := range byPID {
		slices.Sort(numbers)
		var label strings.Builder
		for i, n := range slices.Compact(numbers) {
			if i != 0 {
				label.WriteString(", ")
			}
			label.WriteString(strconv.Itoa(n))
		}
		ports[pid] = label.String()
	}
	return ports
}

// ss can report several owning processes and both IPv4 and IPv6 listeners.
// netstat on older hosts prints PID/program instead; an unreadable owner is "-".
const linuxProcessPorts = `# motty-process-ports
export LC_ALL=C
if command -v ss >/dev/null 2>&1; then
  ss -H -lntup 2>/dev/null | awk '{
    port=$5; sub(/^.*:/, "", port)
    while (match($0, /",pid=[0-9]+,fd=/)) {
      print substr($0, RSTART+6, RLENGTH-10), port
      $0=substr($0, RSTART+RLENGTH)
    }
  }'
else
  netstat -lntup 2>/dev/null | awk '$1 ~ /^(tcp|udp)/ && $NF ~ /^[0-9]+\// {
    port=$4; sub(/^.*:/, "", port); split($NF, owner, "/"); print owner[1], port
  }'
fi | head -n 8192`

// lsof's field format keeps the process ID until the next "p" record.
// Connected UDP endpoints contain "->"; only unconnected bindings belong here.
const darwinProcessPorts = `# motty-process-ports
{ /usr/sbin/lsof -nP -iTCP -sTCP:LISTEN -Fpn; /usr/sbin/lsof -nP -iUDP -Fpn; } 2>/dev/null |
awk '/^p[0-9]+$/ {pid=substr($0,2)} /^n/ && !/->/ {port=$0; sub(/^.*:/,"",port); print pid, port}' | head -n 8192`

const windowsProcessPorts = `$ErrorActionPreference='SilentlyContinue'
& { Get-NetTCPConnection -State Listen; Get-NetUDPEndpoint } | Select-Object -First 8192 |
  ForEach-Object { [Console]::WriteLine(('{0} {1}' -f $_.OwningProcess,$_.LocalPort)) }`
