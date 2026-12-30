package slurm

import (
	"context"
	_ "embed"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed node_probe.py
var nodeProbe string

//go:embed node_probe.sh
var shellProbe string

// NodeSample is a snapshot of one job's cgroup on the connected host.
// A missing counter is distinct from a measured zero.
type NodeSample struct {
	Parts     map[string]*NodeSample
	Baseline  *NodeSample
	Group     uint64
	Time      float64
	CPU       *float64
	Processes map[string]float64
	Memory    *int64
	Cache     *int64
	Anon      *int64
	Cards     []GPUCard
	GPU       []GPUProcess
}

// GPUCard measures a whole device, separate from the job's own processes.
type GPUCard struct {
	Host string

	index                    int // NVML/nvidia-smi index used by pmon, independent of Minor
	Minor, Util, Used, Total int
	Temp, Power              int
	Model                    string
}

func (n *NodeSample) CardUsage() (util, used float64) {
	if n == nil || len(n.Cards) == 0 {
		return -1, -1
	}
	for _, c := range n.Cards {
		if c.Util < 0 || c.Util > 100 {
			util = -1
		} else if util >= 0 {
			util += float64(c.Util) / float64(len(n.Cards))
		}
		used += float64(c.Used)
	}
	return util, used
}

// CardCapacityMiB mirrors CardUsage across the allocated devices.
func (n *NodeSample) CardCapacityMiB() float64 {
	var total float64
	if n != nil {
		for _, card := range n.Cards {
			if card.Total <= 0 {
				return 0
			}
			total += float64(card.Total)
		}
	}
	return total
}

type GPUProcess struct {
	Host string

	GPU int
	PID int
	SM  int
	MiB int
}

type MonitorOptions struct {
	GPU, Initial, Shell bool
	TCP                 bool
	PortRange           string
	Python              string
	Cached              map[string]Sample
}

var pythonPath = regexp.MustCompile("^/[a-zA-Z0-9_./+-]+$")

func ValidPython(path string) bool { return path == "" || pythonPath.MatchString(path) }
func pythonCommand(path string) string {
	if path == "" {
		return "python3"
	}
	return path
}

func quoteProbe(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// A persistent channel receives the script once on stdin, followed by requests.
// One-shot commands have no stdin and carry the embedded script inline.
func (o MonitorOptions) probeCommand(agent, gpu bool) string {
	if o.Shell {
		const bash = "bash --noprofile --norc -c "
		if agent {
			const boot = `IFS= read -r -t 30 src || exit 1; exec bash --noprofile --norc -c "$(printf %s "$src" | base64 -d)" motty "$@"`
			return bash + quoteProbe(boot) + " motty"
		}
		return "timeout -k 2 15 " + bash + quoteProbe(shellProbe) + " motty"
	}
	cmd := pythonCommand(o.Python) + " -I -B "
	if agent {
		return cmd + "-u -c " + quoteProbe("import sys,signal,base64; signal.alarm(30); exec(base64.b64decode(sys.stdin.readline()))")
	}
	if !gpu {
		cmd += "-S "
	}
	return cmd + "-c " + quoteProbe(nodeProbe)
}

// MonitorStats supplements Slurm accounting without starting a step or
// connecting to another machine. Only a complete single-node allocation can
// use local totals. An unavailable optional probe leaves sstat intact.
func MonitorStats(ctx context.Context, r Runner, jobs []Job, opts MonitorOptions) (map[string]Sample, error) {
	for _, j := range jobs {
		if !j.Actionable() || j.State != "RUNNING" {
			return nil, ErrChanged
		}
	}
	if len(jobs) > 64 {
		return nil, ErrChanged
	}
	if !opts.Shell && !ValidPython(opts.Python) {
		return nil, ErrPath
	}
	samples := opts.Cached
	var err error
	if samples == nil {
		samples, err = Stats(ctx, r, jobs)
	}
	var ids []string
	for _, job := range jobs {
		if job.Nodes != "" && !strings.ContainsAny(job.Nodes, ",[] ") {
			ids = append(ids, job.NumericID)
		}
	}
	if len(ids) == 0 || ctx.Err() != nil {
		return samples, err
	}
	// Only numeric IDs from the validated personal queue enter the argument list.
	if opts.Initial {
		ids = append([]string{"--initial"}, ids...)
	}
	gpu := opts.GPU && slices.ContainsFunc(jobs, func(j Job) bool { return j.GPUs > 0 })
	if gpu {
		ids = append([]string{"--gpu"}, ids...)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	output, probeErr := run(probeCtx, r, opts.probeCommand(false, gpu)+" "+strings.Join(ids, " "))
	if probeErr != nil {
		return samples, err
	}
	reply, decodeErr := parseProbe([]byte(output), "", nil)
	if decodeErr != nil {
		return samples, err
	}
	host, _, _ := strings.Cut(reply.Host, ".")
	if samples == nil {
		samples = make(map[string]Sample)
	}
	for _, job := range jobs {
		node := reply.Jobs[job.NumericID]
		if node == nil || node.Group == 0 || node.Time <= 0 ||
			!(strings.EqualFold(job.Nodes, reply.Host) || strings.EqualFold(job.Nodes, host)) {
			continue
		}
		if !opts.GPU {
			node.Cards = nil
			node.GPU = nil
		}
		if node.CPU == nil && node.Processes == nil && node.Memory == nil && node.Anon == nil && node.GPU == nil && len(node.Cards) == 0 {
			continue
		}
		s, ok := samples[job.Key()]
		if !ok {
			s = Sample{At: time.Now(), CPUs: job.CPUs, Peak: -1, Efficiency: -1}
		}
		s.Node = node
		samples[job.Key()] = s
	}
	if len(samples) == len(jobs) {
		err = nil
	}
	return samples, err
}

func (n *NodeSample) cpuRate(prev *NodeSample, cpus int) float64 {
	if n != nil && len(n.Parts) > 0 {
		if prev == nil || len(n.Parts) != len(prev.Parts) {
			return -1
		}
		var sum float64
		for host, part := range n.Parts {
			r := part.cpuRate(prev.Parts[host], cpus)
			if r < 0 {
				return -1
			}
			sum += r
		}
		return sum
	}
	if n == nil || prev == nil || cpus <= 0 || n.Group != prev.Group || n.Time <= prev.Time {
		return -1
	}
	var delta float64
	switch {
	case n.CPU != nil && prev.CPU != nil:
		delta = *n.CPU - *prev.CPU
	case n.Processes != nil && prev.Processes != nil:
		// Only surviving PID/start-time pairs contribute to this estimate.
		matched := len(n.Processes) == 0 && len(prev.Processes) == 0
		for id, now := range n.Processes {
			old, ok := prev.Processes[id]
			if !ok {
				continue
			}
			matched = true
			if now < old {
				return -1
			}
			delta += now - old
		}
		if !matched {
			return -1
		}
	default:
		return -1
	}
	if delta < 0 {
		return -1
	}
	return 100 * delta / ((n.Time - prev.Time) * float64(cpus))
}

// GPUUsage returns the busiest process's SM reading and total framebuffer
// memory across matching devices. nil means unsupported, [] means idle.
func (n *NodeSample) GPUUsage() (sm, mib float64) {
	if n == nil || n.GPU == nil {
		return -1, -1
	}
	for _, p := range n.GPU {
		if p.SM < 0 || p.SM > 100 {
			sm = -1
		} else if sm >= 0 {
			sm = max(sm, float64(p.SM))
		}
		if p.MiB < 0 {
			mib = -1
		} else if mib >= 0 {
			mib += float64(p.MiB)
		}
	}
	return sm, mib
}

func (n *NodeSample) MemoryMiB() (total, anon float64) {
	total, anon = -1, -1
	if n != nil {
		if n.Memory != nil && *n.Memory >= 0 {
			total = float64(*n.Memory) / (1 << 20)
		}
		if n.Anon != nil && *n.Anon >= 0 {
			anon = float64(*n.Anon) / (1 << 20)
		}
	}
	return total, anon
}
