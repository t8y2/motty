package remotetools

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ContainerProcess is one running process inside a container as reported by
// `docker top`.
type ContainerProcess struct {
	PID     int
	User    string
	CPU     string
	Memory  string
	Elapsed string
	Command string
}

// ContainerProcesses reads the processes running inside one container via
// `docker top`. It requests explicit ps columns first and falls back to the
// engine's default `docker top` output when the host's ps rejects `-eo`.
func ContainerProcesses(ctx context.Context, runner Runner, id string) ([]ContainerProcess, error) {
	if !validName(id) {
		return nil, fmt.Errorf("remotetools: %q is not a container id", id)
	}
	output, err := runner.RunCommand(ctx, "docker top "+id+" -eo pid,user,pcpu,pmem,etime,args 2>&1", maxOutput)
	if err != nil {
		lower := strings.ToLower(string(output))
		if strings.Contains(lower, "unrecognized option") || strings.Contains(lower, "invalid option") ||
			strings.Contains(lower, "unknown option") || strings.Contains(lower, "illegal option") ||
			strings.Contains(lower, "bad syntax") || strings.Contains(lower, "usage:") {
			output, err = runner.RunCommand(ctx, "docker top "+id+" 2>&1", maxOutput)
		}
	}
	if err != nil {
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		text := strings.TrimSpace(string(output))
		if text != "" {
			line, _, _ := strings.Cut(text, "\n")
			return nil, &Failure{Message: line, Err: err}
		}
		return nil, err
	}
	return ParseContainerTop(output)
}

// ParseContainerTop parses either the explicit `-eo pid,user,pcpu,pmem,etime,args`
// output or the default `docker top` table (UID PID PPID C STIME TTY TIME CMD).
func ParseContainerTop(output []byte) ([]ContainerProcess, error) {
	lines := strings.Split(string(output), "\n")
	var header []string
	start := 0
	for i, raw := range lines {
		trimmed := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if trimmed == "" {
			continue
		}
		header = strings.Fields(strings.ToUpper(trimmed))
		start = i + 1
		break
	}
	if len(header) < 2 {
		return nil, nil
	}
	colPID, colUser, colCPU, colMem, colTime, colCmd := -1, -1, -1, -1, -1, -1
	for i, name := range header {
		switch name {
		case "PID":
			colPID = i
		case "USER", "UID":
			colUser = i
		case "%CPU", "CPU", "C":
			if colCPU < 0 {
				colCPU = i
			}
		case "%MEM", "MEM":
			colMem = i
		case "ELAPSED", "TIME", "STIME":
			if colTime < 0 || name == "ELAPSED" || name == "TIME" {
				colTime = i
			}
		case "COMMAND", "CMD", "ARGS":
			colCmd = i
		}
	}
	if colCmd < 0 {
		colCmd = len(header) - 1
	}
	var procs []ContainerProcess
	for _, raw := range lines[start:] {
		trimmed := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if trimmed == "" {
			continue
		}
		parts := splitLeadingFields(trimmed, colCmd)
		if len(parts) <= colCmd {
			continue
		}
		p := ContainerProcess{
			User:    fieldAt(parts, colUser),
			CPU:     fieldAt(parts, colCPU),
			Memory:  fieldAt(parts, colMem),
			Elapsed: fieldAt(parts, colTime),
			Command: strings.TrimSpace(parts[colCmd]),
		}
		if colPID >= 0 {
			p.PID, _ = strconv.Atoi(fieldAt(parts, colPID))
		}
		procs = append(procs, p)
		if len(procs) == maxItems {
			break
		}
	}
	return procs, nil
}

func splitLeadingFields(line string, trailingIndex int) []string {
	if trailingIndex <= 0 {
		return []string{line}
	}
	fields := make([]string, 0, trailingIndex+1)
	rest := line
	for i := 0; i < trailingIndex; i++ {
		rest = strings.TrimLeft(rest, " \t")
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			if rest != "" {
				fields = append(fields, rest)
			}
			return fields
		}
		fields = append(fields, rest[:end])
		rest = rest[end:]
	}
	fields = append(fields, strings.TrimSpace(rest))
	return fields
}

func fieldAt(fields []string, index int) string {
	if index < 0 || index >= len(fields) {
		return ""
	}
	return fields[index]
}
