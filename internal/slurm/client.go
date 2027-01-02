// Package slurm queries a login node over the existing SSH exec channel.
package slurm

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type Runner interface {
	RunCommand(context.Context, string, int) ([]byte, error)
}

var (
	ErrUnavailable = errors.New("Slurm CLI unavailable")
	ErrFormat      = errors.New("unexpected Slurm output")
	ErrChanged     = errors.New("job changed")
	ErrPath        = errors.New("invalid script path")
	ErrUnknown     = errors.New("operation result unknown")
	number         = regexp.MustCompile(`^[1-9][0-9]*$`)
	jobID          = regexp.MustCompile(`^[1-9][0-9]*(_[0-9]+)?$`)
)

func runCommand(ctx context.Context, r Runner, command string) (string, error) {
	b, err := r.RunCommand(ctx, "LC_ALL=C SLURM_TIME_FORMAT=standard "+command+" 2>&1", 4<<20)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return strings.TrimSpace(string(b)), err
}

func run(ctx context.Context, r Runner, command string) (string, error) {
	msg, err := runCommand(ctx, r, command)
	if err != nil {
		if strings.Contains(msg, "not found") || strings.Contains(msg, "No such file or directory") {
			return "", ErrUnavailable
		}
		if msg != "" {
			return "", fmt.Errorf("%.240s", msg)
		}
		return "", err
	}
	return msg, nil
}

type Job struct {
	ID, NumericID, User, State, Partition, Elapsed, Limit, Nodes, Reason, Submitted, Name string
	MemoryMiB                                                                             float64
	CPUs, GPUs                                                                            int
	Mine                                                                                  bool
}

func (j Job) Actionable() bool {
	return j.Mine && jobID.MatchString(j.ID) && number.MatchString(j.NumericID) &&
		(strings.Contains(j.ID, "_") || j.ID == j.NumericID) && j.Submitted != "" && j.Submitted != "N/A" &&
		(j.State == "PENDING" || j.State == "RUNNING" || j.State == "SUSPENDED")
}

func (j Job) Key() string { return j.ID + "@" + j.Submitted }

func Jobs(ctx context.Context, r Runner, all bool) ([]Job, error) {
	return Queue(ctx, r, all, false)
}

// Queue asks Slurm to expand arrays instead of inferring tasks from a
// potentially truncated bitmap. JobArrayID and JobID correspond to %i and %A.
func Queue(ctx context.Context, r Runner, all, expand bool) ([]Job, error) {
	scope := " --me"
	if all {
		scope = ""
	}
	if expand {
		scope += " --array"
	}
	// Keep the free-form job name last. Never interpolate it into a command.
	out, err := run(ctx, r, "squeue -h"+scope+" -O 'JobArrayID:0|,JobID:0|,UserName:0|,State:0|,Partition:0|,NumCPUs:0|,TimeUsed:0|,TimeLimit:0|,NodeList:0|,Reason:0|,SubmitTime:0|,tres-alloc:0|,Name:0'")
	if err != nil {
		return nil, err
	}
	return parseJobs(out, !all)
}

func parseJobs(out string, mine bool) ([]Job, error) {
	var jobs []Job
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "|", 13)
		if len(f) != 13 {
			return nil, ErrFormat
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		cpus, err := strconv.Atoi(f[5])
		if err != nil || cpus < 0 || f[0] == "" || f[3] == "" {
			return nil, ErrFormat
		}
		jobs = append(jobs, Job{ID: f[0], NumericID: f[1], User: f[2], State: f[3], Partition: f[4], CPUs: cpus, Elapsed: f[6], Limit: f[7], Nodes: f[8], Reason: f[9], Submitted: f[10], GPUs: gpuCount(f[11]), MemoryMiB: allocatedMemory(f[11]), Name: f[12], Mine: mine})
	}
	return jobs, nil
}

// Cancel re-reads the user's own queue and checks the whole batch before
// issuing a single mutation. A compressed array range is never a target.
func Cancel(ctx context.Context, r Runner, targets []Job) error {
	if len(targets) == 0 || len(targets) > 256 {
		return ErrChanged
	}
	if err := verifyJobs(ctx, r, targets); err != nil {
		return err
	}
	ids := make([]string, 0, len(targets))
	for _, j := range targets {
		ids = append(ids, j.ID)
	}
	_, err := run(ctx, r, "scancel --verbose "+strings.Join(ids, " "))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnknown, err)
	}
	return nil
}

func verifyJobs(ctx context.Context, r Runner, targets []Job) error {
	expand := false
	for _, j := range targets {
		if !j.Actionable() {
			return ErrChanged
		}
		expand = expand || strings.Contains(j.ID, "_")
	}
	current, err := Queue(ctx, r, false, expand)
	if err != nil {
		return err
	}
	found := make(map[string]Job, len(current))
	for _, j := range current {
		found[j.ID] = j
	}
	for _, j := range targets {
		c := found[j.ID]
		if c.Key() != j.Key() || c.User != j.User || c.NumericID != j.NumericID || c.Name != j.Name || c.State != j.State || !c.Actionable() {
			return ErrChanged
		}
	}
	return nil
}

// Submit uses a remote absolute path. Run in the script's parent by default.
func Submit(ctx context.Context, r Runner, script string) (string, error) {
	if !path.IsAbs(script) || strings.ContainsAny(script, "\r\n\x00") || len(script) > 4096 || path.Clean(script) != script || script == "/" {
		return "", ErrPath
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	out, err := runCommand(ctx, r, "sbatch --parsable --chdir="+quote(path.Dir(script))+" "+quote(script))
	if err != nil {
		// Only a normal nonzero exit confirms rejection. A lost channel or
		// interrupted sbatch could leave a queued job even without an ID.
		var exit interface{ ExitStatus() int }
		if !errors.As(err, &exit) || exit.ExitStatus() <= 0 || exit.ExitStatus() >= 128 {
			return "", fmt.Errorf("%w: %v", ErrUnknown, err)
		}
		if exit.ExitStatus() == 127 {
			return "", ErrUnavailable
		}
		if out != "" {
			return "", fmt.Errorf("%.240s", strings.Join(strings.Fields(out), " "))
		}
		return "", err
	}
	id, _, _ := strings.Cut(out, ";")
	if !number.MatchString(id) {
		return "", ErrUnknown
	}
	return id, nil
}

type Node struct {
	Name, Partitions, State, Load, GRES, Reason           string
	CPUs, AllocCPUs, Memory, AllocMemory, GPUs, AllocGPUs int
}

func Nodes(ctx context.Context, r Runner) ([]Node, error) {
	out, err := run(ctx, r, "scontrol -o show nodes")
	if err != nil {
		return nil, err
	}
	return parseNodes(out)
}

// Parse the structured part of one scontrol -o record only. Reason is free text.
func nodeFields(line string) (map[string]string, string) {
	record, reason, _ := strings.Cut(line, " Reason=")
	fields := map[string]string{}
	for _, word := range strings.Fields(record) {
		if key, value, ok := strings.Cut(word, "="); ok {
			fields[key] = value
		}
	}
	return fields, reason
}

func parseNodes(out string) ([]Node, error) {
	var nodes []Node
	seen := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		fields, reason := nodeFields(line)
		name := fields["NodeName"]
		if name == "" || fields["State"] == "" {
			return nil, ErrFormat
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		val := func(key string) int {
			v, e := strconv.Atoi(fields[key])
			if e != nil {
				return -1
			}
			return v
		}
		allocated := gpuCount(fields["AllocTRES"])
		if text, ok := fields["AllocTRES"]; ok && text == "" {
			allocated = 0
		}
		nodes = append(nodes, Node{Name: name, Partitions: fields["Partitions"], State: fields["State"], Load: fields["CPULoad"], GRES: fields["Gres"], Reason: reason,
			CPUs: val("CPUTot"), AllocCPUs: val("CPUAlloc"), Memory: val("RealMemory"), AllocMemory: val("AllocMem"), GPUs: gpuCount(fields["CfgTRES"]), AllocGPUs: allocated})
	}
	return nodes, nil
}

// The allocation is job-wide. memory.current is usage, not the limit.
func allocatedMemory(tres string) float64 {
	for item := range strings.SplitSeq(tres, ",") {
		value, ok := strings.CutPrefix(strings.TrimSpace(item), "mem=")
		if !ok || value == "" {
			continue
		}
		value = strings.ToUpper(value)
		// Bare TRES memory counts are in MiB. Bare RSS counts are bytes.
		if last := value[len(value)-1]; last >= '0' && last <= '9' {
			value += "M"
		}
		if amount := mib(value); amount > 0 {
			return amount
		}
	}
	return 0
}

func gpuCount(tres string) int {
	if tres == "" || tres == "N/A" || tres == "(null)" {
		return -1
	}
	// The untyped total already includes all model-specific counts.
	typed := 0
	for item := range strings.SplitSeq(tres, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(item), "=")
		if key != "gres/gpu" && !strings.HasPrefix(key, "gres/gpu:") {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return -1
		}
		if key == "gres/gpu" {
			return n
		}
		typed += n
	}
	return typed
}

// Finished fetches only the last day, on demand. History is read-only.
func Finished(ctx context.Context, r Runner, all bool) ([]Job, error) {
	scope := " -u \"$(id -un)\""
	if all {
		scope = " --allusers"
	}
	out, err := run(ctx, r, "sacct -X -n -P -S now-24hours"+scope+" -s CD,CA,F,TO,NF,OOM,PR,BF,DL -o JobID,JobIDRaw,User,State,Partition,AllocCPUS,Elapsed,Timelimit,NodeList,ExitCode,Submit,AllocTRES,JobName")
	if err != nil {
		return nil, err
	}
	return parseJobs(out, false)
}
