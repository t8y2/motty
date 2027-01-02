package slurm

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

var resourceName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
var resourceAmount = regexp.MustCompile(`^[1-9][0-9]{0,7}$`)
var duration = regexp.MustCompile(`^([0-9]{1,4}-)?[0-9]{1,3}:[0-5][0-9]:[0-5][0-9]$`)
var ErrResources = errors.New("invalid allocation parameters")

func hasTerminalControl(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool { return r < 32 || r == 127 }) >= 0
}

// Allocation requests interactive resources. The terminal owns the allocation.
type Allocation struct{ Partition, Node, CPUs, GPUs, MemoryGiB, Limit, JobName string }

func (a Allocation) Command() (string, error) {
	if !resourceName.MatchString(a.Partition) || hasTerminalControl(a.JobName) ||
		(a.CPUs != "" && !resourceAmount.MatchString(a.CPUs)) ||
		(a.GPUs != "" && a.GPUs != "0" && !resourceAmount.MatchString(a.GPUs)) ||
		(a.MemoryGiB != "" && !resourceAmount.MatchString(a.MemoryGiB)) ||
		(a.Limit != "" && (!duration.MatchString(a.Limit) || strings.Trim(a.Limit, "0-:") == "")) {
		return "", ErrResources
	}
	args := []string{"salloc", "--partition=" + a.Partition}
	if name := strings.TrimSpace(a.JobName); name != "" {
		args = append(args, "--job-name="+quoteProbe(name))
	}
	if a.CPUs != "" {
		args = append(args, "--cpus-per-task="+a.CPUs)
	}
	if a.Limit != "" {
		args = append(args, "--time="+a.Limit)
	}
	if a.Node != "" {
		// Only resolved node names can reach the shell, never a user pattern.
		for node := range strings.SplitSeq(a.Node, ",") {
			if !resourceName.MatchString(node) {
				return "", ErrResources
			}
		}
		args = append(args, "--nodelist="+a.Node)
	}
	if a.GPUs != "" && a.GPUs != "0" {
		args = append(args, "--gres=gpu:"+a.GPUs)
	}
	if a.MemoryGiB != "" {
		args = append(args, "--mem="+a.MemoryGiB+"G")
	}
	return strings.Join(args, " "), nil
}

// Terminal verifies the individual task before creating the command for an
// interactive SSH terminal. It never runs the command on the control channel.
func Terminal(ctx context.Context, r Runner, j Job) (string, error) {
	return jobStep(ctx, r, j, "")
}

// Run builds a line for the existing interactive terminal. Reject terminal
// control keys and quote the command for bash on the allocated node.
func Run(ctx context.Context, r Runner, j Job, command string) (string, error) {
	if strings.TrimSpace(command) == "" || hasTerminalControl(command) {
		return "", ErrResources
	}
	return jobStep(ctx, r, j, command)
}

func jobStep(ctx context.Context, r Runner, j Job, command string) (string, error) {
	if j.State != "RUNNING" {
		return "", ErrChanged
	}
	if err := verifyJobs(ctx, r, []Job{j}); err != nil {
		return "", err
	}
	step := "srun --jobid=" + j.NumericID + " --overlap --immediate=5 --pty bash -l"
	if command != "" {
		step += " -c " + quoteProbe(command)
	}
	return step, nil
}
