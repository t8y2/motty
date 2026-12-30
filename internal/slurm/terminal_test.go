package slurm

import (
	"strings"
	"testing"
)

func TestArrayTerminal(t *testing.T) {
	r := &fakeRunner{responses: []string{queue, queue, ""}}
	jobs, err := Queue(t.Context(), r, false, true)
	if err != nil || !strings.Contains(r.commands[0], "--me --array") || jobs[0].GPUs != 0 || jobs[1].GPUs != 2 || jobs[2].GPUs != 1 || gpuCount("gres/gpu:a=1,gres/gpu:b=2") != 3 || gpuCount("N/A") != -1 {
		t.Fatal(err, jobs)
	}
	command, err := Terminal(t.Context(), r, jobs[1])
	if err != nil || command != "srun --jobid=83 --overlap --immediate=5 --pty bash -l" || !strings.Contains(r.commands[1], "--me --array") {
		t.Fatal(command, err)
	}
	if _, err := Terminal(t.Context(), r, jobs[1]); err != ErrChanged {
		t.Fatal(err)
	}
	for _, j := range []Job{jobs[2], {ID: "90_[1-8]", NumericID: "90", State: "RUNNING", Mine: true}, {ID: "90", NumericID: "90", State: "RUNNING"}} {
		if _, err := Terminal(t.Context(), r, j); err != ErrChanged {
			t.Fatal(err)
		}
	}
	if len(r.commands) != 3 {
		t.Fatal(r.commands)
	}
}

func TestAllocationCommand(t *testing.T) {
	a := Allocation{Partition: "gpu", Node: "cn01", CPUs: "4", GPUs: "2", MemoryGiB: "32", Limit: "1-02:00:00"}
	cmd, err := a.Command()
	if err != nil || strings.Contains(cmd, "--pty") || strings.Contains(cmd, "srun") || !strings.Contains(cmd, "--partition=gpu --cpus-per-task=4 --time=1-02:00:00 --nodelist=cn01 --gres=gpu:2 --mem=32G") {
		t.Fatal(cmd, err)
	}
	a.Node = ""
	a.GPUs = "0"
	a.MemoryGiB = ""
	if cmd, err := a.Command(); err != nil || strings.Contains(cmd, "--gres") || strings.Contains(cmd, "--nodelist") {
		t.Fatal(cmd, err)
	}
	for _, field := range []*string{&a.Partition, &a.Node, &a.CPUs, &a.GPUs, &a.MemoryGiB, &a.Limit} {
		old := *field
		*field = "1;echo x"
		if _, err := a.Command(); err != ErrResources {
			t.Fatal(*field, err)
		}
		*field = old
	}
	for _, limit := range []string{"00:00:00", "1:60:00", "1:00"} {
		a.Limit = limit
		if _, err := a.Command(); err != ErrResources {
			t.Fatal(limit)
		}
	}
}

func TestAllocationDefaults(t *testing.T) {
	a := Allocation{Partition: "gpu"}
	cmd, err := a.Command()
	if err != nil || cmd != "salloc --partition=gpu" {
		t.Fatal(cmd, err)
	}
	a.Node = "cn01,cn02"
	cmd, err = a.Command()
	if err != nil || cmd != "salloc --partition=gpu --nodelist=cn01,cn02" {
		t.Fatal(cmd, err)
	}
	for _, node := range []string{"cn01,", "cn01,,cn02", "cn01,--help", "cn01,cn*", "cn01,$USER"} {
		a.Node = node
		if _, err := a.Command(); err != ErrResources {
			t.Fatal(node, err)
		}
	}
}

func TestJobRun(t *testing.T) {
	r := &fakeRunner{responses: []string{queue, queue, ""}}
	jobs, err := Queue(t.Context(), r, false, true)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Run(t.Context(), r, jobs[1], "printf '%s' \"$SLURM_JOB_ID\"")
	if err != nil || cmd != "srun --jobid=83 --overlap --immediate=5 --pty bash -l -c 'printf '\\''%s'\\'' \"$SLURM_JOB_ID\"'" {
		t.Fatal(cmd, err)
	}
	for _, bad := range []string{"", "  ", "echo\nother", "echo\x00", "echo\tmore", "echo\x1b[A", "echo\x7f"} {
		if _, err := Run(t.Context(), r, jobs[1], bad); err != ErrResources {
			t.Fatal(err)
		}
	}
	if _, err := Run(t.Context(), r, jobs[1], "hostname"); err != ErrChanged {
		t.Fatal(err)
	}
	if len(r.commands) != 3 {
		t.Fatal(r.commands)
	}
}

func TestAllocationJobName(t *testing.T) {
	a := Allocation{Partition: "gpu"}
	for _, name := range []string{"", "   "} {
		a.JobName = name
		if cmd, err := a.Command(); err != nil || strings.Contains(cmd, "--job-name") {
			t.Fatal(cmd, err)
		}
	}
	a.JobName = "实验 A's $HOME"
	if cmd, err := a.Command(); err != nil || !strings.Contains(cmd, "--job-name='实验 A'\\''s $HOME'") {
		t.Fatal(cmd, err)
	}
	for _, bad := range []string{"one\ntwo", "one\rtwo", "one\ttwo", "one\x1b[A", "one\x7f"} {
		a.JobName = bad
		if _, err := a.Command(); err != ErrResources {
			t.Fatalf("accepted control key in job name %q", bad)
		}
	}
}
