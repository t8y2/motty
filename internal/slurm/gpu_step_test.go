package slurm

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

const gpuJob = `{"jobs":[{"job_id":83,"user_name":"alice","job_state":["RUNNING"],"nodes":"gpu1","gres_detail":["gpu:a100:2(IDX:4-5)"],"job_resources":{"nodes":{"allocation":[{"name":"gpu1"}]}}}]}`

func TestStepTargetsSlurm2311(t *testing.T) {
	const raw = `{"jobs":[{
		"job_id":83,"user_name":"alice","job_state":["RUNNING"],"nodes":"gpu[1-2]",
		"gres_detail":["gpu:1(IDX:4)","gpu:1(IDX:0)"],
		"job_resources":{"nodes":"gpu[1-2]","allocated_hosts":2,
			"allocated_nodes":[{"nodename":"gpu1","sockets":{}},{"nodename":"gpu2","sockets":{}}]}
	}]}`
	jobs, _ := parseJobs(queue, true)
	j := jobs[1]
	j.Nodes = "gpu[1-2]"
	want := []nodeTarget{{"gpu1", []int{4}}, {"gpu2", []int{0}}}
	if got, err := nodeTargets(raw, j, true); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("23.11 GPU targets: %v, %v", got, err)
	}
	cpu := strings.Replace(raw, `["gpu:1(IDX:4)","gpu:1(IDX:0)"]`, "[]", 1)
	if got, err := nodeTargets(cpu, j, false); err != nil || !reflect.DeepEqual(got, []nodeTarget{{host: "gpu1"}, {host: "gpu2"}}) {
		t.Fatalf("23.11 CPU targets: %v, %v", got, err)
	}
	for _, bad := range []string{
		strings.Replace(raw, "allocated_nodes", "missing", 1),
		strings.Replace(raw, "gpu2", "gpu1", 1),
		strings.Replace(raw, "gpu2", "gpu2;exit", 1),
		strings.Replace(raw, `"nodes":"gpu[1-2]","allocated_hosts"`, `"nodes":"gpu3","allocated_hosts"`, 1),
		strings.Replace(raw, `,"gpu:1(IDX:0)"`, "", 1),
	} {
		if _, err := nodeTargets(bad, j, true); err != ErrFormat {
			t.Fatalf("bad 23.11 allocation: %v, %s", err, bad)
		}
	}
}

func probeFrame(fields ...string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(append(fields, "end", "", ""), "\x00")))
}

func gpuResponse(host, job, minor string) string {
	return probeFrame("host", host, "env", job, "self", "0::/job_"+job+"/step_0",
		"job", job, "group", "23", "time", "21", "pids", "",
		"nvml", `[{"minor":4,"used":157286400,"total":209715200,"util":60},{"minor":`+minor+` ,"used":73400320,"total":209715200,"util":25}]`,
		"pmon", "# gpu pid sm fb\n0 - - -\n1 - - -")
}

var gpuReply = gpuResponse("gpu1", "83", "5")

type gpuRunner struct {
	shell bool
	fakeRunner
	reply      string
	commandsIn chan string
}

func (*gpuRunner) TryReserveMonitorSessions(int) (func(), bool) { return func() {}, true }

func (r *gpuRunner) PipeCommand(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
	r.commandsIn <- cmd
	scanner := bufio.NewScanner(in)
	script := nodeProbe
	if r.shell {
		script = shellProbe
	}
	if !scanner.Scan() || scanner.Text() != base64.StdEncoding.EncodeToString([]byte(script)) {
		return ErrFormat
	}
	for scanner.Scan() {
		if scanner.Text() != "sample" {
			return ErrFormat
		}
		if _, err := fmt.Fprintln(out, r.reply); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func TestGPUStepLifetime(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	j := jobs[1]
	for _, reply := range []string{gpuReply, gpuResponse("gpu2", "83", "5"), gpuResponse("gpu1", "82", "5"), gpuResponse("gpu1", "83", "4")} {
		r := &gpuRunner{fakeRunner: fakeRunner{responses: []string{queue, gpuJob}}, reply: reply, commandsIn: make(chan string, 2)}
		w, err := StartStep(t.Context(), t.Context(), r, j, MonitorOptions{GPU: true})
		if err != nil {
			t.Fatal(err)
		}
		base := Sample{At: time.Now(), Node: &NodeSample{Group: 99}}
		for range 2 {
			s, err := w.Sample(t.Context(), j, base)
			if reply != gpuReply {
				if err == nil || s.Node != base.Node {
					t.Fatal("accepted inconsistent sample")
				}
				break
			}
			if err != nil || s.Node.Group != 99 || len(base.Node.Cards) != 0 || s.Node.Cards[0].Host != "gpu1" {
				t.Fatal(s, err)
			}
			if u, m := s.Node.CardUsage(); u != 42.5 || m != 220 {
				t.Fatal(u, m)
			}
			if u, m := s.Node.GPUUsage(); u != 0 || m != 0 {
				t.Fatal(u, m)
			}
		}
		w.Close()
		select {
		case <-w.agents[0].done:
		case <-time.After(2 * time.Second):
			t.Fatal("agent leaked")
		}
		if len(r.commandsIn) != 1 {
			t.Fatal("step recreated")
		}
		cmd := <-r.commandsIn
		if !strings.Contains(cmd, "srun --jobid=83 --overlap --exact") || !strings.Contains(cmd, "--nodelist=gpu1 --gres=gpu:2") || !strings.HasSuffix(cmd, "--gpu-step 83 4,5") {
			t.Fatal(cmd)
		}
	}
}

func TestGPUStepGuards(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	j := jobs[1]
	for _, raw := range []string{strings.Replace(gpuJob, "alice", "bob", 1), strings.Replace(gpuJob, "gpu1\"}", "gpu1;exit\"}", 1), strings.Replace(gpuJob, "4-5", "4", 1), strings.Replace(gpuJob, "4-5", "5,5", 1), strings.Replace(gpuJob, "4-5", "4-9999999", 1)} {
		r := &gpuRunner{fakeRunner: fakeRunner{responses: []string{queue, raw}}, commandsIn: make(chan string, 2)}
		if w, err := StartStep(t.Context(), t.Context(), r, j, MonitorOptions{GPU: true}); err == nil || w != nil {
			t.Fatal("accepted invalid job", raw)
		}
	}
	j.Mine = false
	r := &gpuRunner{}
	if _, err := StartStep(t.Context(), t.Context(), r, j, MonitorOptions{GPU: true}); err != ErrChanged || len(r.commands) != 0 {
		t.Fatal(err)
	}
	j.Mine = true
	j.Nodes = "gpu[1-2]"
	raw := strings.NewReplacer(`"nodes":"gpu1"`, `"nodes":"gpu[1-2]"`, `"gpu:a100:2(IDX:4-5)"`, `"gpu:1(IDX:4)","gpu:1(IDX:0)"`, `{"name":"gpu1"}`, `{"name":"gpu1"},{"name":"gpu2"}`).Replace(gpuJob)
	if targets, err := nodeTargets(raw, j, true); err != nil || len(targets) != 2 || targets[1].minors[0] != 0 {
		t.Fatal(targets, err)
	}
}

func TestStepWatchStopsOnWindowClose(t *testing.T) {
	jobs, _ := parseJobs(queue, true)
	j := jobs[1]
	lifetime, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &gpuRunner{fakeRunner: fakeRunner{responses: []string{queue, gpuJob}}, reply: gpuReply, commandsIn: make(chan string, 2)}
	w, err := StartStep(t.Context(), lifetime, r, j, MonitorOptions{GPU: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Sample(t.Context(), j, Sample{}); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-w.agents[0].done:
	case <-time.After(2 * time.Second):
		t.Fatal("window close did not end the sampler")
	}
	if _, err := w.Sample(t.Context(), j, Sample{}); err == nil || len(r.commandsIn) != 1 {
		t.Fatal("unexpected relaunch")
	}
}
