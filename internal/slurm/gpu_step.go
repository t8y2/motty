package slurm

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PipeRunner uses an unprivileged SSH exec channel with stdin, never a PTY.
type PipeRunner interface {
	Runner
	TryReserveMonitorSessions(n int) (releaseOne func(), ok bool)
	PipeCommand(context.Context, string, io.Reader, io.Writer) error
}

// A StepWatch belongs to one explicitly selected allocation. Sample never
// starts or restarts steps. In particular a stalled step cannot cause an
// unbounded sequence of new steps on automatic refresh.
type StepWatch struct {
	job    Job
	gpu    bool
	agents []*probeAgent
	tcp    []*tcpSampler
}

type nodeTarget struct {
	host   string
	minors []int
}

type probeAgent struct {
	target      nodeTarget
	input       *io.PipeWriter
	output      *io.PipeReader
	scanner     *bufio.Scanner
	initialized bool
	shell       bool
	cancel      context.CancelFunc
	once        sync.Once
	done        chan struct{}
}

var ErrGPULimit = errors.New("too many sampling nodes")
var ErrSessionLimit = errors.New("SSH monitoring session limit reached")
var gresIndices = regexp.MustCompile(`(?:^|,)gpu(?::[^,(]+)?\(IDX:([0-9,-]+)\)`)
var slurmHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,252}$`)

func nodeTargets(raw string, j Job, gpu bool) ([]nodeTarget, error) {
	var response struct {
		Jobs []struct {
			ID        int64    `json:"job_id"`
			User      string   `json:"user_name"`
			State     []string `json:"job_state"`
			Nodes     string
			GRES      []string `json:"gres_detail"`
			Resources struct {
				Nodes          json.RawMessage
				AllocatedNodes []struct{ NodeName string } `json:"allocated_nodes"`
			} `json:"job_resources"`
		}
	}
	if json.Unmarshal([]byte(raw), &response) != nil || len(response.Jobs) != 1 {
		return nil, ErrFormat
	}
	record := response.Jobs[0]
	if strconv.FormatInt(record.ID, 10) != j.NumericID || record.User != j.User || !slices.Contains(record.State, "RUNNING") || record.Nodes != j.Nodes {
		return nil, ErrChanged
	}
	// Slurm 23.11 (v0.0.40) puts the hostlist string in nodes and the
	// ordered per-node records in allocated_nodes. Newer parsers nest the
	// allocation under nodes. Preserve its order to pair it with gres_detail.
	var hosts []string
	nodes := record.Resources.Nodes
	if len(nodes) > 0 && nodes[0] == '"' {
		var list string
		if json.Unmarshal(nodes, &list) != nil || list != record.Nodes {
			return nil, ErrFormat
		}
		for _, node := range record.Resources.AllocatedNodes {
			hosts = append(hosts, node.NodeName)
		}
	} else {
		var current struct{ Allocation []struct{ Name string } }
		if json.Unmarshal(nodes, &current) != nil {
			return nil, ErrFormat
		}
		for _, node := range current.Allocation {
			hosts = append(hosts, node.Name)
		}
	}
	if len(hosts) == 0 || gpu && len(hosts) != len(record.GRES) {
		return nil, ErrFormat
	}
	var targets []nodeTarget
	seen := map[string]bool{}
	count := 0
	for i, host := range hosts {
		if !slurmHost.MatchString(host) || seen[host] {
			return nil, ErrFormat
		}
		seen[host] = true
		target := nodeTarget{host: host}
		if !gpu {
			targets = append(targets, target)
			continue
		}
		minors, err := parseMinors(record.GRES[i])
		if err != nil {
			return nil, err
		}
		target.minors = minors
		targets = append(targets, target)
		count += len(target.minors)
	}
	if gpu && (count != j.GPUs || count == 0) {
		return nil, ErrFormat
	}
	return targets, nil
}

func parseMinors(spec string) ([]int, error) {
	var minors []int
	for _, match := range gresIndices.FindAllStringSubmatch(spec, -1) {
		for item := range strings.SplitSeq(match[1], ",") {
			first, last, span := strings.Cut(item, "-")
			lo, e := strconv.Atoi(first)
			if e != nil || lo < 0 || lo > 65535 {
				return nil, ErrFormat
			}
			hi := lo
			if span {
				hi, e = strconv.Atoi(last)
			}
			if e != nil || hi < lo || hi > 65535 || hi-lo >= 16 {
				return nil, ErrFormat
			}
			for k := lo; k <= hi; k++ {
				if slices.Contains(minors, k) || len(minors) >= 16 {
					return nil, ErrFormat
				}
				minors = append(minors, k)
			}
		}
	}
	return minors, nil
}

// StartStep rechecks the personal queue before launching one shared step
// per node. CPU-only sampling explicitly requests no GPU resources.
func StartStep(ctx, lifetime context.Context, r PipeRunner, j Job, opts MonitorOptions) (*StepWatch, error) {
	gpu := opts.GPU
	if opts.TCP && (opts.Shell || !ValidPortRange(opts.PortRange)) {
		return nil, ErrPortRange
	}
	if !opts.Shell && !ValidPython(opts.Python) || !j.Actionable() || j.State != "RUNNING" {
		return nil, ErrChanged
	}
	if err := verifyJobs(ctx, r, []Job{j}); err != nil {
		return nil, err
	}
	raw, err := run(ctx, r, "squeue -h --me --jobs="+j.NumericID+" --json")
	if err != nil {
		return nil, err
	}
	targets, err := nodeTargets(raw, j, gpu && j.GPUs > 0)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil || lifetime.Err() != nil {
		return nil, context.Canceled
	}
	// Cap each job independently of the transport-wide session budget.
	if len(targets) > 4 {
		return nil, ErrGPULimit
	}
	w := &StepWatch{job: j, gpu: gpu && j.GPUs > 0}
	if opts.TCP {
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = t.host
		}
		addresses := nodeAddresses(ctx, r, names)
		for _, t := range targets {
			if ctx.Err() != nil || lifetime.Err() != nil {
				w.Close()
				return nil, context.Canceled
			}
			w.tcp = append(w.tcp, startTCP(lifetime, r, j.NumericID, t, addresses[t.host], opts))
		}
		return w, nil
	}
	releaseOne, ok := r.TryReserveMonitorSessions(len(targets))
	if !ok {
		return nil, ErrSessionLimit
	}
	for _, target := range targets {
		w.agents = append(w.agents, newStepAgent(lifetime, r, j.NumericID, target, opts, releaseOne))
	}
	return w, nil
}

func stepCommand(id string, t nodeTarget) string {
	gres := "none"
	if len(t.minors) > 0 {
		gres = "gpu:" + strconv.Itoa(len(t.minors))
	}
	return fmt.Sprintf("LC_ALL=C srun --jobid=%s --overlap --exact --nodes=1 --ntasks=1 --cpus-per-task=1 --nodelist=%s --gres=%s --job-name=motty-monitor --immediate=5 ", id, t.host, gres)
}

func newStepAgent(lifetime context.Context, r PipeRunner, id string, t nodeTarget, opts MonitorOptions, release func()) *probeAgent {
	indices := make([]string, len(t.minors))
	for i, n := range t.minors {
		indices[i] = strconv.Itoa(n)
	}
	ids := strings.Join(indices, ",")
	if len(indices) == 0 {
		ids = "-"
	}
	cmd := stepCommand(id, t) + opts.probeCommand(true, len(indices) > 0) + " --gpu-step " + id + " " + ids
	return openProcess(lifetime, r.PipeCommand, t, cmd, opts.Shell, release)
}

type pipeCommand func(context.Context, string, io.Reader, io.Writer) error

func openProcess(lifetime context.Context, run pipeCommand, t nodeTarget, cmd string, shell bool, release func()) *probeAgent {
	in, send := io.Pipe()
	recv, out := io.Pipe()
	ctx, cancel := context.WithCancel(context.WithoutCancel(lifetime))
	a := &probeAgent{target: t, shell: shell, input: send, output: recv, scanner: bufio.NewScanner(recv), cancel: cancel, done: make(chan struct{})}
	a.scanner.Buffer(nil, 4<<20+1)
	stop := context.AfterFunc(lifetime, a.close)
	go func() {
		defer close(a.done)
		defer release()
		defer stop()
		defer cancel()
		defer in.Close()
		defer out.Close()
		if lifetime.Err() == nil {
			err := run(ctx, cmd, in, out)
			_ = out.CloseWithError(err)
		}
	}()
	return a
}

func (a *probeAgent) close() {
	a.once.Do(func() {
		// EOF lets srun complete normally. Only terminate our own SSH channel
		// if the sampler fails to shut down.
		a.input.Close()
		a.output.Close()
		go func() {
			select {
			case <-a.done:
			case <-time.After(4 * time.Second):
				a.cancel()
			}
		}()
	})
}

func (w *StepWatch) Count() int { return len(w.agents) + len(w.tcp) }

func (w *StepWatch) GPU() bool { return w.gpu }

func (w *StepWatch) Close() {
	for _, a := range w.tcp {
		a.stop()
	}
	for _, a := range w.agents {
		a.close()
	}
}

func (w *StepWatch) Matches(j Job) bool {
	return j.Actionable() && j.State == "RUNNING" && j.Key() == w.job.Key() && j.NumericID == w.job.NumericID && j.User == w.job.User && j.Nodes == w.job.Nodes && j.GPUs == w.job.GPUs
}

func (a *probeAgent) exchange(ctx context.Context, request string) ([]byte, error) {
	stop := context.AfterFunc(ctx, a.close)
	defer stop()
	if !a.initialized {
		script := nodeProbe
		if a.shell {
			script = shellProbe
		}
		if _, err := io.WriteString(a.input, base64.StdEncoding.EncodeToString([]byte(script))+"\n"); err != nil {
			return nil, err
		}
		a.initialized = true
	}
	if _, err := io.WriteString(a.input, request+"\n"); err != nil {
		return nil, err
	}
	if !a.scanner.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := a.scanner.Err(); err != nil {
			return nil, err
		}
		return nil, ErrUnavailable
	}
	return a.scanner.Bytes(), nil
}

func (a *probeAgent) read(ctx context.Context, id string) (*NodeSample, error) {
	raw, err := a.exchange(ctx, "sample")
	if err != nil {
		return nil, err
	}
	reply, err := parseProbe(raw, id, a.target.minors)
	if err != nil {
		return nil, err
	}
	return stepSample(reply, id, a.target, a.target.host)
}

func stepSample(reply probeReply, id string, t nodeTarget, hostname string) (*NodeSample, error) {
	n := reply.Jobs[id]
	if n == nil || !matchesHost(hostname, reply.Host) || len(n.Cards) != len(t.minors) {
		return nil, ErrChanged
	}
	for i := range n.Cards {
		n.Cards[i].Host = t.host
	}
	for i := range n.GPU {
		n.GPU[i].Host = t.host
	}
	return n, nil
}

// Sample calls are serial. Require all devices before reporting totals.
// Keep the existing accounting sample if any node fails.
func (w *StepWatch) Sample(ctx context.Context, j Job, base Sample) (Sample, error) {
	if !w.Matches(j) {
		w.Close()
		return base, ErrChanged
	}
	// TCP startup has its own deadline. Each request is limited to 12 s
	// once the listener is ready, including a possible reconnect.
	if len(w.tcp) == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
	}
	parts := map[string]*NodeSample{}
	for _, a := range w.agents {
		part, err := a.read(ctx, j.NumericID)
		if err != nil {
			w.Close()
			return base, err
		}
		parts[a.target.host] = part
	}
	if len(w.tcp) != 0 {
		if err := w.sampleTCP(ctx, parts); err != nil {
			w.Close()
			return base, err
		}
	}
	node := aggregate(parts)
	if base.At.IsZero() {
		base = emptySample(j)
	}
	if base.Node != nil && (base.Node.CPU != nil || base.Node.Processes != nil || !node.HasCPU()) {
		copy := *base.Node
		copy.GPU, copy.Cards = node.GPU, node.Cards
		if copy.Memory == nil && node.Memory != nil {
			copy.Memory, copy.Anon, copy.Cache = node.Memory, node.Anon, node.Cache
		}
		node = &copy
	}
	base.Node = node
	return base, nil
}
