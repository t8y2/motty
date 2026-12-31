package remotetools

import (
	"context"
	"strconv"
	"strings"
)

const containerUsageCommand = "docker stats --no-stream --format '{{.ID}}|{{.CPUPerc}}|{{.MemUsage}}|{{.MemPerc}}|{{.NetIO}}|{{.BlockIO}}|{{.PIDs}}' 2>&1"

// ContainerUsage is one container's docker stats reading. Docker reports it for
// running containers only, so a stopped container has no usage entry.
type ContainerUsage struct {
	ID            string
	CPUPercent    float64
	MemoryUsed    string // as docker prints it: "12.5MiB"
	MemoryLimit   string // as docker prints it: "7.6GiB"
	MemoryPercent float64
	NetIO         string // "1.2kB / 648B", receive / send
	BlockIO       string // "0B / 0B", read / write
	PIDs          string // the container's process count
}

// ContainerUsages reads one usage sample of every running container. The list
// is separate from Containers because docker stats samples twice per container
// and fails on its own; a listing must survive without it.
func ContainerUsages(ctx context.Context, runner Runner) ([]ContainerUsage, error) {
	output, err := runner.RunCommand(ctx, containerUsageCommand, maxOutput)
	if err != nil {
		text := strings.TrimSpace(string(output))
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		if text == "" {
			return nil, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return nil, &Failure{Message: line, Err: err}
	}
	return ParseContainerUsages(output)
}

// ContainerUsageOf reads one usage sample of one container. A tab that lists
// images, volumes or networks reads no sample of its own, so the details of a
// container it shows asks for that container. The sample is reported as
// present or absent: docker samples running containers only, and a stopped one
// has nothing to report rather than a failure.
func ContainerUsageOf(ctx context.Context, runner Runner, id string) (ContainerUsage, bool, error) {
	id = strings.TrimSpace(id)
	if !containerIDPattern.MatchString(id) {
		return ContainerUsage{}, false, &Failure{Message: id, Err: ErrMalformed}
	}
	output, err := runner.RunCommand(ctx, containerUsageCommandOf(id), maxOutput)
	if err != nil {
		text := strings.TrimSpace(string(output))
		if missingContainerCLI(output) {
			return ContainerUsage{}, false, ErrNoContainerRuntime
		}
		if text == "" {
			return ContainerUsage{}, false, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return ContainerUsage{}, false, &Failure{Message: line, Err: err}
	}
	usages, err := ParseContainerUsages(output)
	if err != nil {
		return ContainerUsage{}, false, err
	}
	for _, usage := range usages {
		if usage.ID == id || strings.HasPrefix(usage.ID, id) || strings.HasPrefix(id, usage.ID) {
			return usage, true, nil
		}
	}
	return ContainerUsage{}, false, nil
}

// containerUsageCommandOf samples one container: the same figures as the
// listing's command, narrowed to the one the details show.
func containerUsageCommandOf(id string) string {
	return "docker stats --no-stream --format '{{.ID}}|{{.CPUPerc}}|{{.MemUsage}}|{{.MemPerc}}|{{.NetIO}}|{{.BlockIO}}|{{.PIDs}}' " + id + " 2>&1"
}

// ParseContainerUsages reads the usage command's output.
func ParseContainerUsages(output []byte) ([]ContainerUsage, error) {
	var list []ContainerUsage
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 7)
		if len(parts) == 7 && strings.TrimSpace(parts[1]) == "--" {
			// Docker could not sample this container, for example because it was
			// removed meanwhile. The row may lack its ID; the others are good.
			continue
		}
		if len(parts) != 7 || !containerIDPattern.MatchString(parts[0]) {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		cpu, ok := parseContainerPercent(parts[1])
		if !ok {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		used, limit, found := strings.Cut(parts[2], " / ")
		used, limit = strings.TrimSpace(used), strings.TrimSpace(limit)
		if !found || used == "" {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		memory, ok := parseContainerPercent(parts[3])
		netIO, blockIO, pids := strings.TrimSpace(parts[4]), strings.TrimSpace(parts[5]), strings.TrimSpace(parts[6])
		// A CRI runtime reports memory and CPU without a limit, network/block
		// totals or the PID count; those cells stay empty when unavailable.
		if !ok || netIO != "" && !containerIORates(netIO) || blockIO != "" && !containerIORates(blockIO) {
			return nil, &Failure{Message: line, Err: ErrMalformed}
		}
		if pids != "" {
			if _, err := strconv.Atoi(pids); err != nil {
				return nil, &Failure{Message: line, Err: ErrMalformed}
			}
		}
		list = append(list, ContainerUsage{
			ID: parts[0], CPUPercent: cpu,
			MemoryUsed: used, MemoryLimit: limit, MemoryPercent: memory,
			NetIO: strings.TrimSpace(parts[4]), BlockIO: strings.TrimSpace(parts[5]),
			PIDs: strings.TrimSpace(parts[6]),
		})
		if len(list) == maxItems {
			break
		}
	}
	return list, nil
}

// containerIORates checks docker's "received / sent" and "read / written"
// pairs, whose zeros it prints as "0B / 0B".
func containerIORates(value string) bool {
	first, second, found := strings.Cut(value, " / ")
	return found && strings.TrimSpace(first) != "" && strings.TrimSpace(second) != ""
}

// parseContainerPercent reads docker's "1.25%" figures, whose % is part of the
// display rather than the number.
func parseContainerPercent(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	if !strings.HasSuffix(value, "%") {
		return 0, false
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(value, "%")), 64)
	return number, err == nil
}

// ContainerNetIOBytes sums the receive and send halves of docker stats' NET I/O
// figure ("1.2kB / 648B") into one total, so two samples of the same container
// can be differenced into a throughput rate. It reports false when either half
// is not a figure the CLI prints.
func ContainerNetIOBytes(value string) (uint64, bool) {
	received, sent, found := strings.Cut(value, " / ")
	if !found {
		return 0, false
	}
	first, ok := parseDockerByteCount(received)
	if !ok {
		return 0, false
	}
	second, ok := parseDockerByteCount(sent)
	if !ok {
		return 0, false
	}
	return first + second, true
}

// parseDockerByteCount reads one side of docker stats' NET I/O or BLOCK I/O
// figure ("648B", "1.2kB", "4.21 GB"). Docker prints both in SI units, where a
// kB is 1000 bytes; the IEC spellings (KiB) count in 1024s. A negative or
// malformed figure is rejected rather than clamped.
func parseDockerByteCount(value string) (uint64, bool) {
	value = strings.TrimSpace(value)
	end := 0
	for end < len(value) {
		c := value[end]
		if (c >= '0' && c <= '9') || c == '.' {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return 0, false
	}
	number, err := strconv.ParseFloat(value[:end], 64)
	if err != nil || number < 0 {
		return 0, false
	}
	var multiplier float64
	switch strings.ToLower(strings.TrimSpace(value[end:])) {
	case "", "b":
		multiplier = 1
	case "kb":
		multiplier = 1e3
	case "mb":
		multiplier = 1e6
	case "gb":
		multiplier = 1e9
	case "tb":
		multiplier = 1e12
	case "pb":
		multiplier = 1e15
	case "kib":
		multiplier = 1 << 10
	case "mib":
		multiplier = 1 << 20
	case "gib":
		multiplier = 1 << 30
	case "tib":
		multiplier = 1 << 40
	case "pib":
		multiplier = 1 << 50
	default:
		return 0, false
	}
	return uint64(number*multiplier + 0.5), true
}
