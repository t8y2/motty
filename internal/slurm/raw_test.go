package slurm

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRawDeviceEquivalence(t *testing.T) {
	common := []string{"host", "cn01", "env", "42", "self", "0::/slurm/uid_1/job_42/step_extern", "job", "42", "group", "5", "time", "22.5 100",
		"memory.use_hierarchy", "1", "memory.usage_in_bytes", "3145728", "memory.stat", "total_rss 1048576\ntotal_cache 2097152",
		"pids", "11\n12", "allocation", "JobId=42 JobState=RUNNING NumNodes=1 GRES=gpu:a100:1(IDX:4)",
		"pmon", "# gpu pid type sm mem enc dec jpg ofa fb ccpm command\n0 32 C 74 5 0 0 0 0 1530 0 other\n0 11 C 20 5 0 0 0 0 100 0 train"}
	for _, fields := range [][]string{
		{"pci", "Bus Location: 0000:e1:00.0\nDevice Minor: 4", "smi", "0, 00000000:E1:00.0, [N/A], 23, 1, 32768, 30, 22.5, GPU Model"},
		{"nvml", `[{"minor":4,"used":1048576,"total":34359738368,"util":23,"temp":30,"power":22500,"model":"GPU Model"}]`},
	} {
		data := probeFrame(append(common, fields...)...)
		reply, err := parseProbe([]byte(data), "", nil)
		n := reply.Jobs["42"]
		if err != nil || n == nil || len(n.Cards) != 1 || n.Cards[0] != (GPUCard{Minor: 4, Used: 1, Total: 32768, Util: 23, Temp: 30, Power: 22500, Model: "GPU Model"}) {
			t.Fatal(err, n)
		}
		if sm, mem := n.GPUUsage(); sm != 20 || mem != 100 {
			t.Fatal(sm, mem)
		}
		if total, anon := n.MemoryMiB(); total != 3 || anon != 1 || *n.Cache != 2097152 {
			t.Fatal(total, anon, n.Cache)
		}
		if _, err := parseProbe([]byte(data), "43", []int{4}); err == nil {
			t.Fatal("accepted another job")
		}
	}
}

func TestRawGPUSharedNode(t *testing.T) {
	// The job owns minor 7. pmon identifies it as index 1, even though
	// the SMI fixture lists it first. PID 11 also appears on another card.
	const pmon = "# gpu pid sm fb\n0 11 90 800\n1 11 20 100\n1 32 70 200\n2 - - -"
	for name, fields := range map[string][]string{
		"nvml": {"nvml", `[{"minor":2,"used":1048576,"total":8388608,"util":99},{"minor":7,"used":2097152,"total":4194304,"util":25},{"minor":1,"used":0,"total":8388608}]`},
		"smi": {
			"pci", "Bus Location: 0000:ab:00.0\nDevice Minor: 7",
			"pci", "Bus Location: 0000:cd:00.0\nDevice Minor: 2",
			"smi", "1, 00000000:ab:00.0, Disabled, 25, 2, 4, 30, 22, Mock\n0, 00000000:cd:00.0, Disabled, 99, 1, 8, 30, 22, Mock",
		},
	} {
		t.Run(name, func(t *testing.T) {
			read := func(minors []int, processes string) *NodeSample {
				t.Helper()
				data := probeFrame(append([]string{"host", "mock1", "env", "42", "self", "0::/job_42/step_0",
					"job", "42", "group", "1", "time", "1", "pids", "11", "pmon", processes}, fields...)...)
				reply, err := parseProbe([]byte(data), "42", minors)
				if err != nil || reply.Jobs["42"] == nil {
					t.Fatal(err, reply)
				}
				return reply.Jobs["42"]
			}
			n := read([]int{7}, pmon)
			if u, used := n.CardUsage(); len(n.Cards) != 1 || n.Cards[0].Minor != 7 || u != 25 || used != 2 || n.CardCapacityMiB() != 4 {
				t.Fatal("wrong allocation", n.Cards)
			}
			if sm, mem := n.GPUUsage(); len(n.GPU) != 1 || n.GPU[0].GPU != 7 || sm != 20 || mem != 100 {
				t.Fatal("wrong process attribution", n.GPU)
			}
			if n = read([]int{7, 2}, pmon); len(n.Cards) != 2 || len(n.GPU) != 2 {
				t.Fatal("missing allocated card", n)
			}
			if n = read([]int{7, 5}, pmon); n.Cards != nil || n.GPU != nil {
				t.Fatal("accepted an incomplete allocation", n)
			}
			if n = read([]int{7}, "# gpu pid sm fb\n0 - - -"); len(n.Cards) != 1 || n.GPU != nil {
				t.Fatal("missing pmon data should not hide card usage or imply idle", n)
			}
			if n = read([]int{7}, "# gpu pid sm fb\n0 11 90 800\n1 - - -"); n.GPU == nil || len(n.GPU) != 0 {
				t.Fatal("idle allocated card", n)
			}
		})
	}
}

func TestRawProcessFallback(t *testing.T) {
	stat := func(pid, ticks int) string {
		return fmt.Sprintf("%d (my ) job\nwith spaces) R 1 2 3 4 5 6 7 8 9 10 %d 40 0 0 0 0 0 0 123 0", pid, ticks)
	}
	line := probeFrame("host", "cn01", "hz", "100", "job", "42", "group", "9", "time", "10.00 111", "cpuacct.usage", "1000000000", "missing.cpuacct", "step_extern", "pids", "9", "stat", stat(9, 100),
		"next", "", "job", "42", "group", "9", "time", "11.00 112", "cpuacct.usage", "1000000000", "missing.cpuacct", "step_extern", "pids", "9", "stat", stat(9, 300), "stat", stat(11, 300))
	r, err := parseProbe([]byte(line), "", nil)
	n := r.Jobs["42"]
	if err != nil || n == nil || len(n.Processes) != 1 || n.cpuRate(n.Baseline, 4) != 50 {
		t.Fatal(err, n)
	}
	for _, bad := range []string{"not base64", base64.StdEncoding.EncodeToString([]byte("host\x00cn01\x00")), probeFrame("job", "1;id")} {
		if _, err := parseProbe([]byte(bad), "", nil); err == nil {
			t.Fatal("accepted malformed response")
		}
	}
}

func TestShellSelection(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	opts := MonitorOptions{Shell: true, Python: "/invalid path", GPU: true}
	r := &fakeRunner{responses: []string{"", probeFrame("host", "cn01", "job", "42", "time", "42", "group", "1", "cpuacct.usage", "5000000000")}}
	got, err := MonitorStats(t.Context(), r, jobs[:1], opts)
	if err != nil || len(got) != 1 || !strings.Contains(r.commands[1], "bash --noprofile") || strings.Contains(r.commands[1], "python") {
		t.Fatal(err)
	}
	if !strings.HasPrefix((MonitorOptions{}).probeCommand(true, false), "python3 -I") {
		t.Fatal("auto python")
	}
	if !strings.HasPrefix((MonitorOptions{Python: "/opt/py"}).probeCommand(false, false), "/opt/py -I") {
		t.Fatal("custom python")
	}
	for _, step := range []bool{true, false} {
		if strings.Contains(opts.probeCommand(step, true), "python") {
			t.Fatal("shell requires Python")
		}
	}
	pipe := &gpuRunner{fakeRunner: fakeRunner{responses: []string{queue, gpuJob}}, reply: gpuReply, commandsIn: make(chan string, 1), shell: true}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	w, err := StartStep(ctx, ctx, pipe, jobs[1], opts)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err = w.Sample(ctx, jobs[1], Sample{}); err != nil {
		t.Fatal(err)
	}
	if cmd := <-pipe.commandsIn; !strings.Contains(cmd, "bash --noprofile") || strings.Contains(cmd, "python") {
		t.Fatal(cmd)
	}
}
