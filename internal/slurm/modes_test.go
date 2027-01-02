package slurm

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCPUOnlyStep(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	j := jobs[1]
	j.GPUs = 0
	r := &gpuRunner{fakeRunner: fakeRunner{responses: []string{queue, strings.Replace(gpuJob, `["gpu:a100:2(IDX:4-5)"]`, "[]", 1)}}, reply: probeFrame("host", "gpu1", "self", "0::/job_83/step_0", "env", "83", "job", "83", "group", "12", "time", "21", "cpu.stat", "usage_usec 19000000", "next", "", "job", "83", "group", "12", "time", "22", "cpu.stat", "usage_usec 20000000"), commandsIn: make(chan string, 1)}
	w, err := StartStep(t.Context(), t.Context(), r, j, MonitorOptions{Python: "/opt/py/bin/python"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	s, err := w.Sample(t.Context(), j, Sample{})
	if err != nil || s.Rate(Sample{}) <= 0 {
		t.Fatal(err, s)
	}
	cmd := <-r.commandsIn
	if !strings.Contains(cmd, "--gres=none") || !strings.Contains(cmd, "/opt/py/bin/python -I") || w.GPU() {
		t.Fatal(cmd)
	}
	for _, p := range []string{"python", "/tmp/a;cmd", "/bin/sh -c", "/tmp/a\\n", "/tmp/a'"} {
		if ValidPython(p) {
			t.Fatal(p)
		}
	}
}

func TestCompleteNodeAggregate(t *testing.T) {
	part := func(group uint64, delta float64) *NodeSample {
		zero := 0.0
		mem := int64(4 << 20)
		return &NodeSample{Group: group, Time: 5, CPU: &delta, Memory: &mem, Baseline: &NodeSample{Group: group, Time: 4, CPU: &zero}}
	}
	a := aggregate(map[string]*NodeSample{"x": part(1, 1), "y": part(2, 2)})
	s := Sample{Node: a, CPUs: 4}
	if s.Rate(Sample{}) != 75 || *a.Memory != 8<<20 || a.Anon != nil {
		t.Fatal(s.Rate(Sample{}), a)
	}
	b := part(1, 3)
	b.Time = 7
	c := part(2, 3)
	c.Time = 9
	b.Baseline, c.Baseline = nil, nil
	next := Sample{Node: aggregate(map[string]*NodeSample{"x": b, "y": c}), CPUs: 4}
	if next.Rate(s) != 31.25 {
		t.Fatal(next.Rate(s))
	}
	delete(next.Node.Parts, "x")
	if next.Rate(s) != -1 {
		t.Fatal("partial CPU")
	}
}

func TestNodeResolution(t *testing.T) {
	r := &fakeRunner{responses: []string{
		"NodeName=g2 NodeAddr=2001:db8::5 NodeHostName=compute2.lab State=MIXED Reason=maintenance NodeAddr=bad\n" +
			"NodeName=g1 NodeHostName=compute1 NodeAddr=10.0.0.1\n" +
			"NodeName=g3 NodeHostName=-oProxyCommand=bad NodeAddr=a;bad\n" +
			"NodeName=other NodeHostName=extraneous",
	}}
	nodes := nodeAddresses(t.Context(), r, []string{"g2", "g1", "g3"})
	if len(r.commands) != 1 || !strings.Contains(r.commands[0], "scontrol -o show node g1,g2,g3 ") ||
		len(nodes) != 3 || nodes["g1"] != (nodeAddress{"compute1", "10.0.0.1"}) ||
		nodes["g2"] != (nodeAddress{"compute2.lab", "2001:db8::5"}) || nodes["g3"] != (nodeAddress{hostname: "g3"}) {
		t.Fatal(r.commands, nodes)
	}
	if fallback := nodeAddresses(t.Context(), r, []string{"cn01"}); fallback["cn01"].hostname != "cn01" {
		t.Fatal("lost NodeName when scontrol unavailable", fallback)
	}
	if !matchesHost("cn01.lab", "CN01") || matchesHost("cn01.lab", "cn01.other") || matchesHost("10.0.0.5", "10") {
		t.Fatal("incorrect host matching")
	}
}

// This transport accepts the script but never responds and ignores EOF.
// The local read must unblock immediately and the fallback must cancel the channel.
type stalledProbe struct {
	fakeRunner
	ready chan struct{}
}

func (r *stalledProbe) PipeCommand(ctx context.Context, _ string, in io.Reader, _ io.Writer) error {
	scan := bufio.NewScanner(in)
	scan.Scan()
	scan.Scan()
	close(r.ready)
	<-ctx.Done()
	return ctx.Err()
}

func TestProbeCancelDuringRead(t *testing.T) {
	r := &stalledProbe{ready: make(chan struct{})}
	lifetime, stop := context.WithCancel(t.Context())
	defer stop()
	a := openProcess(lifetime, r.PipeCommand, nodeTarget{}, "test", false, func() {})
	result := make(chan error, 1)
	go func() { _, err := a.exchange(t.Context(), "sample"); result <- err }()
	select {
	case <-r.ready:
	case <-time.After(time.Second):
		t.Fatal("probe never started")
	}
	stop()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("accepted missing reply")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked reading stopped probe")
	}
	select {
	case <-a.done:
	case <-time.After(6 * time.Second):
		t.Fatal("channel ignored EOF and survived cancellation")
	}
}
