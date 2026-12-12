package remotetools

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

var cgroupContainerIDPattern = regexp.MustCompile(`[0-9a-f]{64}`)

// cgroupProbeCommand scans /proc/<pid>/cgroup on Linux hosts for container IDs
// (Docker, containerd, Podman/libpod) and emits `<pid> <line>` lines.
const cgroupProbeCommand = `LC_ALL=C grep -E '(docker|containerd|libpod|crio)' /proc/[0-9]*/cgroup 2>/dev/null | head -n 5000`

// AnnotateProcessContainers enriches a Linux host process snapshot with owning
// container IDs and names so the Processes window can filter Host vs Container
// processes. When the host has no container engine or is non-Linux, it returns
// the processes unchanged with hasEngine=false and never fails the snapshot.
func AnnotateProcessContainers(ctx context.Context, runner Runner, procs []Process) ([]Process, bool) {
	if len(procs) == 0 {
		return procs, false
	}
	hasIdentity := false
	for _, p := range procs {
		if p.StartIdentity != "" {
			hasIdentity = true
			break
		}
	}
	if !hasIdentity {
		return procs, false
	}
	sys := runnerSystem(runner)
	if sys == "windows" || sys == "darwin" {
		return procs, false
	}
	resolved, _, err := ResolveEngine(ctx, runner)
	if err != nil {
		return procs, false
	}
	out, err := resolved.RunCommand(ctx, "docker ps --no-trunc --filter status=running --format '{{.ID}}|{{.Names}}' 2>&1", maxOutput)
	if err != nil {
		return procs, false
	}
	idToName := parseRunningContainerMap(out)
	if len(idToName) == 0 {
		return procs, true
	}
	cgOut, err := runner.RunCommand(ctx, cgroupProbeCommand, maxOutput)
	if err != nil && len(cgOut) == 0 {
		return procs, true
	}
	pidToContainer := ParseProcCgroups(cgOut)
	if len(pidToContainer) == 0 {
		return procs, true
	}
	for i := range procs {
		fullID, ok := pidToContainer[procs[i].PID]
		if !ok {
			continue
		}
		if name, found := idToName[fullID]; found {
			shortID := fullID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			procs[i].ContainerID = shortID
			procs[i].ContainerName = name
		}
	}
	return procs, true
}

func parseRunningContainerMap(output []byte) map[string]string {
	result := make(map[string]string)
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, name, ok := strings.Cut(line, "|")
		if !ok || id == "" {
			continue
		}
		result[strings.TrimSpace(id)] = strings.TrimSpace(name)
	}
	return result
}

// ParseProcCgroups extracts `<pid> -> <64-hex container id>` pairs from
// `grep ... /proc/[0-9]*/cgroup` output.
func ParseProcCgroups(output []byte) map[int]string {
	mapping := make(map[int]string)
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "/proc/") {
			continue
		}
		rest := strings.TrimPrefix(line, "/proc/")
		pidText, after, ok := strings.Cut(rest, "/")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid <= 0 {
			continue
		}
		if match := cgroupContainerIDPattern.FindString(after); match != "" {
			mapping[pid] = match
		}
	}
	return mapping
}
