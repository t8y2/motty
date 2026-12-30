package slurm

import (
	"encoding/base64"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Both scripts send one base64 line per request. NUL-delimited fields keep
// multi-line kernel files, command output and process names unambiguous.
type probeReply struct {
	Host string
	Jobs map[string]*NodeSample
}

type rawJob struct {
	node                NodeSample
	pids                map[int]bool
	overflow, hierarchy bool
}

var cgroupJob = regexp.MustCompile("/job_([0-9]+)(?:/|$)")

func rawNumber(s string) *int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v < 0 {
		return nil
	}
	return &v
}

func rawCounter(stats, key string) *int64 {
	for line := range strings.SplitSeq(stats, "\n") {
		if k, v, ok := strings.Cut(line, " "); ok && k == key {
			return rawNumber(v)
		}
	}
	return nil
}

func (j *rawJob) process(line string, hz float64) {
	// comm can contain spaces, parentheses and newlines. Fields 14, 15 and
	// 22 are user ticks, kernel ticks and start time (guards PID reuse).
	end := strings.LastIndexByte(line, ')')
	if end < 0 || hz <= 0 || j.overflow {
		return
	}
	pid, _, _ := strings.Cut(line, " ")
	id, err := strconv.Atoi(pid)
	f := strings.Fields(line[end+1:])
	if err != nil || !j.pids[id] || len(f) < 20 {
		return
	}
	u, k, start := rawNumber(f[11]), rawNumber(f[12]), rawNumber(f[19])
	if u == nil || k == nil || start == nil {
		return
	}
	if j.node.Processes == nil {
		j.node.Processes = map[string]float64{}
	}
	j.node.Processes[pid+":"+f[19]] = (float64(*u) + float64(*k)) / hz
}

func (j *rawJob) field(key, value string, hz float64) {
	n := &j.node
	switch key {
	case "group":
		n.Group, _ = strconv.ParseUint(value, 10, 64)
	case "time":
		first, _, _ := strings.Cut(value, " ")
		if t, err := strconv.ParseFloat(first, 64); err == nil && t > 0 && !math.IsInf(t, 0) {
			n.Time = t
		}
	case "cpu.stat":
		if x := rawCounter(value, "usage_usec"); x != nil {
			cpu := float64(*x) / 1e6
			n.CPU = &cpu
		}
	case "cpuacct.usage":
		if x := rawNumber(value); x != nil {
			cpu := float64(*x) / 1e9
			n.CPU = &cpu
		}
	case "missing.cpuacct":
		// A v1 subtree without a corresponding CPU controller makes the
		// reported total incomplete. Use the raw process ticks instead.
		n.CPU = nil
	case "memory.use_hierarchy":
		j.hierarchy = value == "1"
	case "memory.usage_in_bytes":
		if j.hierarchy {
			n.Memory = rawNumber(value)
		} else {
			n.Anon, n.Cache = nil, nil
		}
	case "memory.current":
		n.Memory = rawNumber(value)
	case "memory.stat":
		n.Anon, n.Cache = rawCounter(value, "anon"), rawCounter(value, "file")
		if rss := rawCounter(value, "total_rss"); rss != nil {
			n.Anon, n.Cache = rss, rawCounter(value, "total_cache")
		}
	case "pids":
		if j.pids == nil {
			j.pids = map[int]bool{}
		}
		for _, v := range strings.Fields(value) {
			if id, err := strconv.Atoi(v); err == nil && id > 0 {
				j.pids[id] = true
			}
		}
	case "stat":
		j.process(value, hz)
	case "overflow":
		j.overflow = true
		n.Processes = nil
	}
}

func parseProbe(line []byte, stepID string, minors []int) (probeReply, error) {
	var reply probeReply
	if len(line) > 4<<20 {
		return reply, ErrFormat
	}
	data, err := base64.StdEncoding.DecodeString(string(line))
	if err != nil {
		return probeReply{}, ErrFormat
	}
	return parseRawProbe(data, stepID, minors)
}

func parseRawProbe(data []byte, stepID string, minors []int) (probeReply, error) {
	var reply probeReply
	raw := string(data)
	if len(data) > 3<<20 || !strings.HasSuffix(raw, "end\x00\x00") {
		return reply, ErrFormat
	}
	current := map[string]*rawJob{}
	var baseline map[string]*rawJob
	var job *rawJob
	var gpu rawGPU
	var env, self string
	var hz float64
	for raw != "" {
		key, rest, ok := strings.Cut(raw, "\x00")
		if !ok {
			return reply, ErrFormat
		}
		value, tail, ok := strings.Cut(rest, "\x00")
		if !ok {
			return reply, ErrFormat
		}
		raw = tail
		value = strings.TrimSpace(value)
		switch key {
		case "host":
			reply.Host = strings.Clone(value)
		case "hz":
			if h := rawNumber(value); h != nil {
				hz = float64(*h)
			}
		case "self":
			self = value
		case "env":
			env = value
		case "next":
			if baseline != nil {
				return reply, ErrFormat
			}
			baseline, current, job = current, map[string]*rawJob{}, nil
		case "job":
			if !number.MatchString(value) || current[value] != nil || len(current) >= 64 {
				return reply, ErrFormat
			}
			job = &rawJob{}
			current[strings.Clone(value)] = job
		case "pci":
			gpu.pci = append(gpu.pci, value)
		case "nvml":
			gpu.nvml = value
		case "smi":
			gpu.smi = value
		case "pmon":
			gpu.pmon = value
		case "allocation":
			gpu.allocation = value
		case "end":
			if raw != "" {
				return reply, ErrFormat
			}
		default:
			if job == nil {
				return reply, ErrFormat
			}
			job.field(key, value, hz)
		}
	}
	if !slurmHost.MatchString(reply.Host) {
		return reply, ErrFormat
	}
	own := ""
	for line := range strings.SplitSeq(self, "\n") {
		if m := cgroupJob.FindStringSubmatch(line); m != nil {
			if own != "" && own != m[1] {
				return reply, ErrChanged
			}
			own = m[1]
		}
	}
	if stepID != "" {
		if own != stepID || env != stepID || current[stepID] == nil || len(current) != 1 {
			return reply, ErrChanged
		}
	} else if own != "" && current[own] != nil {
		minors = gpu.allocated(own)
	}
	reply.Jobs = make(map[string]*NodeSample, len(current))
	for id, j := range current {
		n := &j.node
		if n.Group == 0 || n.Time <= 0 {
			continue
		}
		if prev := baseline[id]; prev != nil && prev.node.Group == n.Group {
			n.Baseline = &prev.node
		}
		if id == own && len(minors) > 0 {
			n.Cards = gpu.cards(minors)
			if len(n.Cards) == 0 {
				// A known allocation cannot fall back to unfiltered pmon data.
				reply.Jobs[id] = n
				continue
			}
		}
		if j.pids != nil && !j.overflow && gpu.pmon != "" {
			n.GPU = gpu.processes(j.pids, n.Cards)
		}
		reply.Jobs[id] = n
	}
	return reply, nil
}
