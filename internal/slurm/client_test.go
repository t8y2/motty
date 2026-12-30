package slurm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	commands  []string
	responses []string
}

func (f *fakeRunner) RunCommand(ctx context.Context, cmd string, limit int) ([]byte, error) {
	f.commands = append(f.commands, cmd)
	if limit <= 0 || len(f.responses) == 0 {
		return nil, errors.New("unexpected command")
	}
	out := f.responses[0]
	f.responses = f.responses[1:]
	return []byte(out), ctx.Err()
}

const queue = "42|42|alice|RUNNING|cpu|4|00:12|1:00:00|cn01|None|2026-12-10T12:00:00|cpu=4|train|model\n" +
	"80_4|83|alice|RUNNING|gpu|8|10:00|2:00:00|gpu1|None|2026-12-10T12:01:00|gres/gpu=2,gres/gpu:a100=2|task\n" +
	"90_[1-8]|90|alice|PENDING|cpu|2|0:00|01:00||Resources|2026-12-10T12:01:00|gres/gpu:h100=1|array"

func TestCancelRevalidatesWholeSelection(t *testing.T) {
	ctx := t.Context()
	r := &fakeRunner{responses: []string{queue, queue, ""}}
	jobs, err := Jobs(ctx, r, false)
	if err != nil || len(jobs) != 3 || jobs[0].Name != "train|model" || jobs[2].Actionable() {
		t.Fatal(jobs, err)
	}
	if err := Cancel(ctx, r, jobs[:2]); err != nil {
		t.Fatal(err)
	}
	if len(r.commands) != 3 || !strings.Contains(r.commands[1], "--me") || !strings.Contains(r.commands[2], "scancel --verbose 42 80_4 ") {
		t.Fatal(r.commands)
	}
	for _, changed := range []string{"", strings.Replace(queue, "alice", "bob", 1), strings.Replace(queue, "12:01", "11:01", 1), strings.Replace(queue, "RUNNING", "PENDING", 1)} {
		r = &fakeRunner{responses: []string{changed}}
		if !errors.Is(Cancel(ctx, r, jobs[:2]), ErrChanged) || len(r.commands) != 1 {
			t.Error(r.commands)
		}
	}
	r = &fakeRunner{}
	for _, id := range []string{"-1", "90_[1-8]", "42;exit", "80_1,2", "42.batch", "42\n"} {
		j := jobs[0]
		j.ID = id
		if Cancel(ctx, r, []Job{j}) == nil || len(r.commands) != 0 {
			t.Fatal(id)
		}
	}
	all, _ := parseJobs(queue, false)
	if all[0].Actionable() {
		t.Fatal("all users should be read-only")
	}
	if _, err := parseJobs("server banner", true); !errors.Is(err, ErrFormat) {
		t.Fatal(err)
	}
}

func TestSubmitQuoting(t *testing.T) {
	r := &fakeRunner{responses: []string{"2001;cluster"}}
	id, err := Submit(t.Context(), r, "/a b/run'$(echo).sh")
	if err != nil || id != "2001" || !strings.Contains(r.commands[0], "--chdir='/a b' '/a b/run'\\''$(echo).sh'") {
		t.Fatal(id, r.commands, err)
	}
	for _, p := range []string{"../run", "/", "/a/../b", "/foo\nbar"} {
		if _, err := Submit(t.Context(), r, p); err != ErrPath {
			t.Fatal(p, err)
		}
	}
	if len(r.commands) != 1 {
		t.Fatal(r.commands)
	}
}

type submitExit int

func (e submitExit) Error() string   { return "exit status" }
func (e submitExit) ExitStatus() int { return int(e) }

type submitRunner struct {
	output string
	err    error
}

func (r submitRunner) RunCommand(context.Context, string, int) ([]byte, error) {
	return []byte(r.output), r.err
}

func TestSubmitFailure(t *testing.T) {
	for _, msg := range []string{"sbatch: error: Permission denied", "sbatch: error: No such file or directory"} {
		_, err := Submit(t.Context(), submitRunner{msg + "\n", submitExit(1)}, "/test.sh")
		if err == nil || err.Error() != msg || errors.Is(err, ErrUnknown) {
			t.Fatalf("expected rejection %q, got %v", msg, err)
		}
	}
	if _, err := Submit(t.Context(), submitRunner{"sbatch: not found", submitExit(127)}, "/test.sh"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	for _, r := range []submitRunner{{"incomplete", nil}, {"", context.DeadlineExceeded}, {"partial", errors.New("disconnected")}, {"", submitExit(143)}} {
		if _, err := Submit(t.Context(), r, "/test.sh"); !errors.Is(err, ErrUnknown) {
			t.Fatalf("expected unconfirmed submission for %v, got %v", r, err)
		}
	}
}

func TestNodes(t *testing.T) {
	line := "NodeName=cn1 CPUAlloc=4 CPUTot=16 CPULoad=4.0 Partitions=cpu,debug RealMemory=65536 AllocMem=4096 State=MIXED Gres=gpu:a100:2 CfgTRES=cpu=16,gres/gpu=2,gres/gpu:a100=2 AllocTRES=cpu=4,gres/gpu=1 Reason=maintenance window"
	nodes, err := parseNodes(line + "\n" + line)
	if err != nil || len(nodes) != 1 || nodes[0].GPUs != 2 || nodes[0].AllocGPUs != 1 || nodes[0].Reason != "maintenance window" {
		t.Fatal(nodes, err)
	}
	if _, err := parseNodes("not a node"); err == nil {
		t.Fatal("bad output accepted")
	}
}

func TestStatsBatchAndRate(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	r := &fakeRunner{responses: []string{"42.batch|1|00:00:10|1024K\n42.0|4|00:00:05|2G\n42.extern|1|00:01:20|3G\n83.batch|1|00:01:03|"}}
	snap, err := Stats(t.Context(), r, jobs[:2])
	if err != nil || len(snap) != 2 || len(r.commands) != 1 || !strings.Contains(r.commands[0], "-j 42,83") {
		t.Fatal(snap, r.commands, err)
	}
	key := jobs[0].Key()
	prev := snap[key]
	if len(prev.Steps) != 2 || prev.Peak != 2048 || snap[jobs[1].Key()].Peak != -1 {
		t.Fatal(snap)
	}
	next, _ := parseStats("42.batch|1|00:00:10|1024K\n42.0|4|00:00:20|2048M", jobs, prev.At.Add(time.Second*30))
	if got := next[key].Rate(prev); got != 50 {
		t.Fatal(got)
	}
	delete(prev.Steps, "batch")
	if got := next[key].Rate(prev); got != -1 {
		t.Fatal("rate across step change", got)
	}
	if seconds("1-02:03:04") != 93784 || seconds("N/A") != -1 || mib("1024K") != 1 {
		t.Fatal("units")
	}
}

func TestStatsExternOnly(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	samples, err := parseStats("42.extern|1|213503982334-14:25:51|\n83.extern|1|4385-20:09:56|188016320K", jobs, time.Now())
	if err != nil || len(samples) != 2 {
		t.Fatal(samples, err)
	}
	for _, s := range samples {
		if !s.ExternOnly || s.Peak != -1 || s.Efficiency != -1 || len(s.Steps) != 0 {
			t.Fatal("extern leaked into workload metrics", s)
		}
	}
	mixed, err := parseStats("42.extern|1|00:30:00|1G\n42.batch|1|00:15:00|128M", jobs, time.Now())
	if err != nil || mixed[jobs[0].Key()].ExternOnly || mixed[jobs[0].Key()].Peak != 128 {
		t.Fatal(mixed, err)
	}
}

func TestJobAllocatedMemory(t *testing.T) {
	for input, want := range map[string]float64{"193344M": 193344, "12G": 12288, "1024": 1024, "1.5G": 1536, "0": 0, "N/A": 0, "NaN": 0, "": 0} {
		jobs, err := parseJobs(strings.Replace(queue, "cpu=4|", "cpu=4,mem="+input+",node=1|", 1), true)
		if err != nil || jobs[0].MemoryMiB != want {
			t.Errorf("%q: %v %v", input, jobs, err)
		}
	}
}
