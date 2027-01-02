package slurm

import (
	"strings"
	"testing"
)

func TestMonitorStatsSameNode(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	r := &fakeRunner{responses: []string{
		"42.extern|1|213503982334-14:25:51|\n83.0|1|00:02:00|2G",
		probeFrame("host", "CN01.local", "job", "42", "group", "12", "time", "200", "cpu.stat", "usage_usec 30000000", "memory.current", "3145728", "memory.stat", "anon 1048576", "pids", "8\n7", "job", "83", "group", "44", "time", "200", "cpu.stat", "usage_usec 42000000", "pmon", "# gpu pid sm fb\n0 8 43 121\n1 7 50 300"),
		"42.extern|1|213503982334-14:25:51|",
		probeFrame("host", "cn01", "self", "0::/job_42/step_0", "job", "42", "group", "12", "time", "230", "cpuacct.usage", "90000000000", "pids", "", "allocation", "JobId=42 JobState=RUNNING NumNodes=1 GRES=gpu:1(IDX:0)", "nvml", `[{"minor":0,"used":0,"total":1048576,"util":0}]`, "pmon", "# gpu pid sm fb\n0 - - -"),
	}}
	a, err := MonitorStats(t.Context(), r, jobs[:2], MonitorOptions{GPU: true})
	if err != nil || len(r.commands) != 2 || !strings.HasSuffix(r.commands[1], " 42 83 2>&1") {
		t.Fatal(err, len(r.commands))
	}
	local := a[jobs[0].Key()]
	remote := a[jobs[1].Key()]
	if local.Node == nil || !local.ExternOnly || remote.Node != nil || remote.Peak != 2048 {
		t.Fatal(local, remote)
	}
	if sm, mem := local.Node.GPUUsage(); sm != 50 || mem != 421 {
		t.Fatal(sm, mem)
	}
	if total, anon := local.Node.MemoryMiB(); total != 3 || anon != 1 {
		t.Fatal(total, anon)
	}
	b, err := MonitorStats(t.Context(), r, jobs[:1], MonitorOptions{GPU: true})
	cur := b[jobs[0].Key()]
	if err != nil || cur.Rate(local) != 50 {
		t.Fatal(err, cur.Rate(local))
	}
	if sm, mem := cur.Node.GPUUsage(); sm != 0 || mem != 0 {
		t.Fatal("idle GPU", sm, mem)
	}
	if sm, mem := remote.Node.GPUUsage(); sm != -1 || mem != -1 {
		t.Fatal("missing GPU", sm, mem)
	}
	cur.Node.Group++
	if cur.Rate(local) != -1 {
		t.Fatal("recreated cgroup")
	}
}

func TestCardUsageIsSeparateFromJobProcesses(t *testing.T) {
	n := &NodeSample{Cards: []GPUCard{{Minor: 4, Util: 80, Used: 2048, Total: 32768}, {Minor: 7, Util: 20, Used: 1024, Total: 32768}}, GPU: []GPUProcess{{SM: 10, MiB: 120}}}
	if u, m := n.CardUsage(); u != 50 || m != 3072 {
		t.Fatal(u, m)
	}
	if u, m := n.GPUUsage(); u != 10 || m != 120 {
		t.Fatal(u, m)
	}
	n.Cards[1].Util = -1
	if u, m := n.CardUsage(); u != -1 || m != 3072 {
		t.Fatal(u, m)
	}
	n.Cards = nil
	if u, m := n.CardUsage(); u != -1 || m != -1 {
		t.Fatal(u, m)
	}
}

func TestProcessCPURate(t *testing.T) {
	prev := &NodeSample{Group: 99, Time: 20, Processes: map[string]float64{"81:2": 2, "73:3": 8}}
	now := &NodeSample{Group: 99, Time: 30, Processes: map[string]float64{"81:2": 8, "73:3": 12}}
	if rate := now.cpuRate(prev, 4); rate != 25 {
		t.Fatal(rate)
	}
	delete(now.Processes, "73:3")
	now.Processes["73:6"] = 30
	if rate := now.cpuRate(prev, 4); rate != 15 {
		t.Fatal("surviving process", rate)
	}
	delete(now.Processes, "81:2")
	if rate := now.cpuRate(prev, 4); rate != -1 {
		t.Fatal("reused PID", rate)
	}
}

func TestMonitorStatsFallback(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	for _, nodes := range []string{"cn[01-02]", "cn01,cn02", "cn01"} {
		jobs[0].Nodes = nodes
		r := &fakeRunner{responses: []string{"42.batch|1|00:00:02|2G", "invalid"}}
		got, err := MonitorStats(t.Context(), r, jobs[:1], MonitorOptions{GPU: true})
		if s := got[jobs[0].Key()]; err != nil || s.Node != nil || s.Peak != 2048 {
			t.Fatal(err, s)
		}
		if nodes != "cn01" && len(r.commands) != 1 {
			t.Fatal("multi-node probe")
		}
	}
	r := &fakeRunner{}
	jobs[0].NumericID = "42;other"
	if _, err := MonitorStats(t.Context(), r, jobs[:1], MonitorOptions{GPU: true}); err != ErrChanged || len(r.commands) != 0 {
		t.Fatal("invalid target")
	}
}

func TestMonitorFirstReadingWithoutGPU(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	r := &fakeRunner{responses: []string{"42.extern|1|00:00:00|", probeFrame("host", "cn01", "job", "42", "group", "42", "time", "19", "cpu.stat", "usage_usec 250000", "next", "", "job", "42", "group", "42", "time", "20", "cpu.stat", "usage_usec 1250000")}}
	samples, err := MonitorStats(t.Context(), r, jobs[:1], MonitorOptions{Initial: true})
	s := samples[jobs[0].Key()]
	if err != nil || s.Rate(Sample{}) != 25 || !strings.HasSuffix(r.commands[1], " --initial 42 2>&1") || s.Node.GPU != nil || s.Node.Cards != nil {
		t.Fatal(err, s)
	}
	s.Node = &NodeSample{Group: 42, Time: 23, Processes: map[string]float64{"1:2": 0.5}, Baseline: &NodeSample{Group: 42, Time: 22, Processes: map[string]float64{"1:2": 0.1}}}
	if s.Rate(Sample{}) != 10 {
		t.Fatal(s.Rate(Sample{}))
	}
	s.Node.Processes = map[string]float64{}
	s.Node.Baseline.Processes = map[string]float64{}
	if s.Rate(Sample{}) != 0 {
		t.Fatal("idle process group")
	}
}
