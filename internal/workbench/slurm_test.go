package workbench

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/slurm"
)

func slurmProbeFrame(fields ...string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(append(fields, "end", "", ""), "\x00")))
}

func slurmStepFrame(id string) string {
	return slurmProbeFrame("host", "cn01", "env", id, "self", "0::/job_"+id+"/step_0",
		"job", id, "group", "15", "time", "31", "cpu.stat", "usage_usec 19000000", "next", "",
		"job", id, "group", "15", "time", "32", "cpu.stat", "usage_usec 20000000", "memory.current", "2097152", "memory.stat", "anon 1048576",
		"nvml", `[{"minor":5,"used":52428800,"total":524288000,"util":70}]`)
}

func TestSlurmSessionLimitLeavesQueueAvailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// One interactive shell and nine single-node watches would consume all
	// ten sessions on a default OpenSSH server without a combined budget.
	var active atomic.Int32
	active.Store(1)
	var queue strings.Builder
	for id := 101; id <= 109; id++ {
		fmt.Fprintf(&queue, "%[1]d|%[1]d|alice|RUNNING|cpu|4|1:30|1:00:00|cn01|None|today|gres/gpu=1|job\n", id)
	}
	conn := &fakeConn{}
	conn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		defer active.Add(-1)
		if active.Add(1) > 10 {
			return nil, fmt.Errorf("server session limit")
		}
		if _, rest, ok := strings.Cut(cmd, "--jobs="); ok {
			id, _, _ := strings.Cut(rest, " ")
			return fmt.Appendf(nil, `{"jobs":[{"job_id":%s,"user_name":"alice","job_state":["RUNNING"],"nodes":"cn01","gres_detail":["gpu:1(IDX:5)"],"job_resources":{"nodes":"cn01","allocated_nodes":[{"nodename":"cn01"}]}}]}`, id), nil
		}
		return []byte(queue.String()), nil
	}
	conn.pipeCommand = func(_ context.Context, cmd string, in io.Reader, out io.Writer) error {
		active.Add(1)
		defer active.Add(-1)
		_, rest, _ := strings.Cut(cmd, "--jobid=")
		id, _, _ := strings.Cut(rest, " ")
		scan := bufio.NewScanner(in)
		scan.Scan()
		for scan.Scan() {
			if _, err := fmt.Fprintln(out, slurmStepFrame(id)); err != nil {
				return err
			}
		}
		return scan.Err()
	}
	jobs, err := slurm.Jobs(ctx, conn, false)
	if err != nil || len(jobs) != 9 {
		t.Fatal(jobs, err)
	}
	c := slurmCycle{steps: make(slurmStepWatches)}
	defer c.steps.stopAll()
	m := i18n.Slurm(i18n.English)
	samples := make(map[string]slurm.Sample)
	msg := c.collect(ctx, ctx, conn, jobs, samples, m, slurm.MonitorOptions{GPU: true}, "slurm")
	if len(c.steps) != 6 || active.Load() != 7 || len(samples) != 6 || strings.Count(msg, m.SessionLimit) != 3 {
		t.Fatalf("watches=%d active=%d samples=%d failures=%q", len(c.steps), active.Load(), len(samples), msg)
	}
	if refreshed, err := slurm.Jobs(ctx, conn, false); err != nil || len(refreshed) != 9 {
		t.Fatalf("queue refresh while monitoring: %v, %v", refreshed, err)
	}
	c.steps.stopAll()
	for {
		if release, ok := conn.TryReserveMonitorSessions(6); ok {
			for range 6 {
				release()
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("stopping watches did not return all sessions")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestSlurmGPUIndependentRetries(t *testing.T) {
	conn := &fakeConn{}
	var starts atomic.Int32
	var fail atomic.Bool
	done := make(chan struct{}, 2)
	conn.runCommand = func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		for _, id := range []string{"123", "124"} {
			if strings.Contains(cmd, "--jobs="+id+" --json") {
				return fmt.Appendf(nil, `{"jobs":[{"job_id":%s,"job_state":["RUNNING"],"nodes":"cn01","user_name":"alice","gres_detail":["gpu:1(IDX:5)"],"job_resources":{"nodes":{"allocation":[{"name":"cn01"}]}}}]}`, id), nil
			}
		}
		return []byte("123|123|alice|RUNNING|cpu|4|12:45|01:00:00|cn01|None|2026-12-10T12:00:00|gres/gpu=1|a\n124|124|alice|RUNNING|cpu|4|12:45|01:00:00|cn01|None|2026-12-10T12:00:00|gres/gpu=1|b"), nil
	}
	conn.pipeCommand = func(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
		defer func() { done <- struct{}{} }()
		starts.Add(1)
		id := "123"
		if strings.Contains(cmd, "--jobid=124") {
			id = "124"
		}
		scan := bufio.NewScanner(in)
		if !scan.Scan() {
			return slurm.ErrFormat
		}
		for scan.Scan() {
			if id == "123" && fail.Load() {
				return slurm.ErrFormat
			}
			if _, err := fmt.Fprintln(out, slurmStepFrame(id)); err != nil {
				return err
			}
		}
		return scan.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	jobs, err := slurm.Jobs(ctx, conn, false)
	if err != nil || len(jobs) != 2 {
		t.Fatal(err, jobs)
	}
	watches := make(slurmStepWatches)
	defer watches.stopAll()
	cycle := slurmCycle{steps: watches}
	samples := make(map[string]slurm.Sample)
	collect := func() string {
		for _, job := range jobs {
			samples[job.Key()] = slurm.Sample{CPUs: 4}
		}
		return cycle.collect(ctx, ctx, conn, jobs, samples, i18n.Slurm(i18n.Chinese), slurm.MonitorOptions{GPU: true}, "hybrid")
	}
	for range 2 {
		if msg := collect(); msg != "" || len(watches) != 2 || starts.Load() != 2 {
			t.Fatal(msg, len(watches), starts.Load())
		}
		for _, sample := range samples {
			if sample.Node == nil || len(sample.Node.Cards) != 1 {
				t.Fatal(sample)
			}
		}
	}
	fail.Store(true)
	for range 2 {
		if msg := collect(); !strings.Contains(msg, "123") || len(watches) != 1 || starts.Load() != 2 {
			t.Fatal(msg, len(watches), starts.Load())
		}
		good := samples[jobs[1].Key()]
		if good.Node == nil || len(good.Node.Cards) != 1 || samples[jobs[0].Key()].Node != nil {
			t.Fatal("failure affected a healthy job", samples)
		}
	}
	watches.stopAll()
	for range 2 {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("GPU collection still active")
		}
	}
}

func TestSlurmWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		s, _, conn, _ := liveSession(t)
		useTestApplication(s, application)
		src, _ := s.sessionByIDPointer(s.activeSessionID)
		var steps atomic.Int32
		ended := make(chan struct{}, 2)
		conn.pipeCommand = func(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
			defer func() { ended <- struct{}{} }()
			steps.Add(1)
			if !strings.Contains(cmd, "srun --jobid=123 --overlap --exact") {
				t.Error("unrecognized step")
				return slurm.ErrFormat
			}
			scan := bufio.NewScanner(in)
			if !scan.Scan() {
				return slurm.ErrFormat
			}
			for scan.Scan() {
				if scan.Text() != "sample" {
					return slurm.ErrFormat
				}
				if _, err := fmt.Fprintln(out, slurmStepFrame("123")); err != nil {
					return err
				}
			}
			return nil
		}
		conn.runCommand = func(ctx context.Context, cmd string, limit int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "squeue -h --me --jobs=123 --json"):
				return []byte(`{"jobs":[{"job_id":123,"job_state":["RUNNING"],"nodes":"cn01","user_name":"alice","gres_detail":["gpu:1(IDX:5)"],"job_resources":{"nodes":{"allocation":[{"name":"cn01"}]}}}]}`), nil
			case strings.Contains(cmd, "squeue -h --me"):
				return []byte("123|123|alice|RUNNING|cpu|4|12:45|01:00:00|cn01|None|2026-12-10T12:00:00|cpu=4,mem=512M,gres/gpu=1|simulation\n124|124|alice|PENDING|cpu|8|00:00|01:00:00||Priority|2026-12-10T12:01:00|cpu=8|next"), nil
			case strings.Contains(cmd, "python3 -I -B "):
				return []byte(slurmStepFrame("123")), nil
			case strings.Contains(cmd, "sstat -a"):
				return []byte("123.batch|1|00:01:30|1536M"), nil
			case strings.Contains(cmd, "sacct -X"):
				return []byte("122|122|alice|COMPLETED|cpu|1|00:15|01:00:00|cn01|0:0|2026-12-10T11:00:00|cpu=1|ended"), nil
			case strings.Contains(cmd, "show nodes"):
				return []byte("NodeName=cn01 Partitions=cpu,debug State=MIXED CPUTot=64 CPUAlloc=4 RealMemory=65536 AllocMem=1024"), nil
			}
			t.Errorf("unexpected command %q", cmd)
			return nil, slurm.ErrFormat
		}
		rail := func() barTool {
			t.Helper()
			var dst [maxBarTools]barTool
			for _, tool := range s.toolbarDockTools(s.defaultToolbarDockZone(toolbarTerminal), &dst) {
				if tool.id == hitSlurmToggle {
					return tool
				}
			}
			t.Fatal("Slurm missing from terminal side rail")
			return barTool{}
		}
		if !s.terminalToolbarOffers(src, hitSlurmToggle) || rail().disabled || s.toolbarLabel(hitSlurmToggle) != "Slurm" {
			t.Fatal("Slurm not enabled")
		}
		s.click(hitSlurmToggle, true)
		if len(s.remoteWindows) != 1 || len(host.windows) != 1 {
			t.Fatalf("missing Slurm window: %d %d", len(s.remoteWindows), len(host.windows))
		}
		w := s.remoteWindows[0]
		defer w.close()
		v := w.ui.remote.slurm
		m := w.ui.slurmText()
		settle := func() {
			host.until(t, func() bool { return !w.ui.remote.loading })
			if v.err != nil {
				t.Fatal(v.err)
			}
		}
		settle()
		if w.mode != remoteModeSlurm || v.page != slurmJobs || len(v.jobs) != 2 {
			t.Fatal(v.jobs)
		}
		size := gfx.Size{Width: 1100, Height: 780}
		paint := func() *gfx.Canvas { c := &gfx.Canvas{}; w.paint(c, size); return c }
		click := func(label string) { t.Helper(); clickPageControl(t, w, paint(), label, gfx.RoleButton, size) }
		tab := func(label string) {
			t.Helper()
			c := paint()
			hit, ok := settingsChoiceIn(c, label)
			if !ok {
				t.Fatalf("missing choice %q", label)
			}
			c.BeginEventPass(hit.ID, gfx.ClickInfo{})
			w.paint(c, size)
			c.EndEventPass()
			c.RunAfterPaint()
			settle()
		}
		size.Width = 390
		click(m.Filter)
		if !v.filterMenu {
			t.Fatal("missing compact filters")
		}
		paint()
		click(m.Filter)
		click("123 simulation")
		if v.job == nil || v.job.ID != "123" {
			t.Fatal("compact job row did not open")
		}
		click(m.Back)
		size.Width = 1100
		click("123")
		if v.detail == nil {
			t.Fatal("no detail")
		}
		click(m.Back)
		clickPageControl(t, w, paint(), "123", gfx.RoleCheckbox, size)
		click(m.Cancel)
		if len(v.confirm) != 1 {
			t.Fatal("missing confirmation")
		}
		click(m.Back)
		click(m.Watch)
		settle()
		if len(v.history) != 1 || len(v.watched) != 1 || v.latest[v.watched[0].Key()].Peak != 1536 {
			t.Fatal("monitor", v.watched, v.history)
		}
		key := v.watched[0].Key()
		first := v.latest[key]
		if first.Efficiency != 25 || first.Node == nil || len(first.Node.Cards) != 1 || steps.Load() != 1 {
			t.Fatal("missing automatic CPU or GPU readings", first)
		}
		auto := &w.ui.remote.auto
		for _, width := range []float32{380, 560, 640, 900, 1100, 1380} {
			size.Width = width
			cv := paint()
			if hit, ok := hitByLabelRole(cv, w.ui.remoteAutoAccessibleLabel(), gfx.RoleButton); !ok || hit.Bounds.X+hit.Bounds.Width > width+1 {
				t.Fatalf("missing refresh menu at width %v: %v", width, hit.Bounds)
			}
			var texts []string
			for _, x := range cv.Texts() {
				texts = append(texts, x.Value)
			}
			for _, label := range []string{"CPU", m.MainMemory, m.GPUUsage, m.VRAM, "25.0%", "2/512 MiB", "50/500 MiB"} {
				if !slices.Contains(texts, label) {
					t.Errorf("missing %q at width %v: %q", label, width, texts)
				}
			}
			for _, label := range []string{m.Cores, m.Anon, m.Total, m.Elapsed, m.State} {
				if slices.Contains(texts, label) {
					t.Errorf("extra column %q at width %v", label, width)
				}
			}
			for _, h := range cv.Hits() {
				if h.Role == gfx.RoleSwitch {
					t.Fatal("unexpected switch", h.Label)
				}
			}
		}
		if !auto.enabled || auto.period() != 5*time.Second {
			t.Fatal("initial hybrid state")
		}
		w.ui.refreshSlurm()
		settle()
		sample := v.latest[key]
		if steps.Load() != 1 || v.steps[key] == nil || !v.metrics[slurmEfficiency] || sample.Peak != 1536 || sample.Node == nil || len(sample.Node.Cards) != 1 || sample.Node.Cards[0].Util != 70 {
			t.Fatal("missing step data", v.failure, sample)
		}
		// A single watched job leaves the available height for one chart.
		if hit, ok := hitByLabelRole(paint(), m.Efficiency+" (%)", gfx.RoleGroup); !ok || hit.Bounds.Height < 350 {
			t.Errorf("single chart did not use the free height: %v", hit.Bounds)
		}
		click(m.Add)
		host.until(t, func() bool { return v.picker != nil && !v.picker.loading })
		if v.picker.err != nil || len(v.picker.jobs) != 1 || v.picker.jobs[0].ID != "124" {
			t.Fatal("picker did not exclude watched job", v.picker)
		}
		clickPageControl(t, w, paint(), "124", gfx.RoleCheckbox, size)
		click(m.Back)
		if v.picker != nil || v.page != slurmMonitor || len(v.watched) != 1 || steps.Load() != 1 || len(v.steps) != 1 {
			t.Fatal("opening the job picker affected monitoring")
		}
		curves := func(n int) string { return fmt.Sprintf("%s (%d)", m.Curves, n) }
		click(curves(1))
		for _, label := range []string{m.Total, m.CardUtil, m.CardMemory} {
			clickPageControl(t, w, paint(), label, gfx.RoleCheckbox, size)
		}
		if !v.metrics[slurmEfficiency] || !v.metrics[slurmCardUtil] || !v.metrics[slurmTotal] || !v.metrics[slurmCardMemory] {
			t.Fatal("lost chart choices", v.metrics)
		}
		click(curves(4))
		cv := paint()
		for _, label := range []string{m.Efficiency + " (%)", m.Total + " (GiB)", m.CardUtil + " (%)", m.CardMemory + " (GiB)"} {
			if hit, ok := hitByLabelRole(cv, label, gfx.RoleGroup); !ok || hit.Bounds.Height < 60 {
				t.Errorf("chart missing %s: %v", label, hit.Bounds)
			}
		}
		if steps.Load() != 1 {
			t.Fatal("chart selection started a sampler")
		}
		for _, width := range []float32{380, 750, 1100} {
			size.Width = width
			paint()
		}
		var labels []string
		for _, x := range paint().Texts() {
			labels = append(labels, x.Value)
		}
		for _, label := range []string{m.GPUUsage, m.VRAM, "70.0%", "50/500 MiB"} {
			if !slices.Contains(labels, label) {
				t.Errorf("chart selector changed device readings: %q", labels)
			}
		}
		click("123 simulation")
		for _, label := range []string{m.Nodes, m.State, m.Elapsed, m.Cores, m.MainMemory, m.Anon, m.Cache, m.GPUSM, m.VRAM} {
			if !slices.ContainsFunc(v.detail, func(f [2]string) bool { return f[0] == label }) {
				t.Errorf("missing detail %q", label)
			}
		}
		for label, want := range map[string]string{m.MainMemory: "2/512 MiB", m.VRAM: "50/500 MiB", m.Cores: "1.00/4"} {
			if !slices.Contains(v.detail, [2]string{label, want}) {
				t.Errorf("missing pair %s %s: %v", label, want, v.detail)
			}
		}
		click(m.Back)
		waitClosed := func() {
			t.Helper()
			select {
			case <-ended:
			case <-time.After(time.Second):
				t.Fatal("sampling process still alive")
			}
			if len(v.steps) != 0 || v.collectorCtx != nil {
				t.Fatal("collector was retained")
			}
		}
		w.act(hitRemoteAutoToggle)
		if auto.enabled {
			t.Fatal("auto refresh still running")
		}
		waitClosed()
		w.ui.refreshSlurm()
		settle()
		if steps.Load() != 2 || v.latest[key].Node == nil {
			t.Fatal("missing manual sample")
		}
		waitClosed()
		w.act(hitRemoteIntervals.At(1))
		w.ui.refreshSlurm()
		settle()
		if auto.period() != 10*time.Second || !auto.enabled || len(v.steps) != 1 || steps.Load() != 3 {
			t.Fatal("monitor did not resume")
		}
		tab(m.Nodes)
		if auto.period() != time.Minute {
			t.Fatal("monitor refresh leaked to nodes")
		}
		waitClosed()
		settle()
		if len(v.nodes) != 1 {
			t.Fatal("nodes", v.nodes)
		}
		for _, width := range []float32{560, 1100, 1680} {
			size.Width = width
			hit, ok := hitByLabelRole(paint(), "cn01", gfx.RoleButton)
			if !ok || hit.Bounds.Width > 112 || hit.Bounds.Width < 72 {
				t.Fatalf("node width at %v: %v", width, hit.Bounds)
			}
		}
		size.Width = 1100
		click("cn01")
		click(m.Back)
		tab(m.Monitor)
		if auto.period() != 10*time.Second || !auto.enabled || steps.Load() != 4 || len(v.steps) != 1 {
			t.Fatal("monitor interval or automatic collection not restored")
		}
		tab(m.Jobs)
		settle()
		tab(m.Finished)
		settle()
		if len(v.finished) != 1 || v.finished[0].Actionable() {
			t.Fatal(v.finished)
		}
		paint()
		click(m.Submit)
		paint()
		click(m.Back)
		s.dockRemoteToolToPanel(w, nil)
		if s.dockedRemoteToolForPanel(sidePanelSlurm) != w || s.dockedRemoteToolForPanel(sidePanelContainers) != nil {
			t.Fatal("wrong dock")
		}
		var c gfx.Canvas
		s.Paint(&c, size)
		if rail().style != iconButtonActive {
			t.Fatal("docked Slurm should highlight its button")
		}
		s.click(hitSlurmToggle, true)
		if !w.closed || rail().style != iconButtonQuiet {
			t.Fatal("second toolbar click did not close docked Slurm")
		}
	})
}

func TestSlurmReusedID(t *testing.T) {
	old := slurm.Job{ID: "1", NumericID: "1", User: "me", Submitted: "old", Mine: true, State: "RUNNING"}
	newer := old
	newer.Submitted = "new"
	watch := []slurm.Job{old}
	if len(updateWatched(watch, []slurm.Job{newer})) != 0 || watch[0].State != "" {
		t.Fatal("followed reused job ID")
	}
}

func TestSlurmResourceReadings(t *testing.T) {
	for _, tc := range []struct {
		used, cap float64
		want      string
	}{
		{2560, 193344, "2.5/188.8 GiB"}, {1, 49152, "<0.1/48 GiB"}, {0, 2048, "0/2 GiB"},
		{-1, 0, "—"}, {-1, 1024, "—/1 GiB"}, {256, 0, "256/— MiB"},
	} {
		if got := slurmMemoryPair(tc.used, tc.cap); got != tc.want {
			t.Errorf("%v got %s", tc, got)
		}
	}
	node := &slurm.NodeSample{Cards: []slurm.GPUCard{{Used: 512, Total: 4096}, {Used: 1024, Total: 8192}}}
	_, used := node.CardUsage()
	if got := slurmResourceReading(slurmCardMemory, used, slurm.Job{}, node); got != "1.5/12 GiB" {
		t.Fatal(got)
	}
}

func TestSlurmTrendRetainsOnlyReadings(t *testing.T) {
	v := newSlurmView()
	now := time.Now()
	n := &slurm.NodeSample{GPU: []slurm.GPUProcess{{PID: 7, MiB: 128, SM: 16}}, Cards: []slurm.GPUCard{{Used: 256, Total: 2048}}}
	v.appendFrame(map[string]slurm.Sample{"a": {Node: n}}, now)
	v.appendFrame(map[string]slurm.Sample{"b": {}}, now.Add(time.Second))
	n.GPU[0].MiB = 0
	values := v.history[0].values["a"]
	if _, ok := v.latest["a"]; ok || values[slurmVRAM] != 128 || values[slurmCardMemory] != 256 {
		t.Fatal("old frame retained a live sample or lost its readings")
	}
	v.appendFrame(nil, now.Add(2*time.Hour))
	if len(v.history) != 1 || v.latest != nil {
		t.Fatal("expired frames retained")
	}
}

func TestSlurmTCPPerJob(t *testing.T) {
	conn := &fakeConn{}
	var launches atomic.Int32
	conn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		switch {
		case strings.Contains(cmd, "squeue -h --me -O"):
			return []byte("81|81|alice|RUNNING|cpu|4|1:30|1:00:00|cn01|None|today|gres/gpu=1|job\n82|82|alice|RUNNING|cpu|4|1:30|1:00:00|cn01|None|today|gres/gpu=1|job"), nil
		case strings.Contains(cmd, "scontrol -o show node cn01"):
			return []byte("NodeName=cn01 NodeHostName=cn01"), nil
		}
		for _, id := range []string{"81", "82"} {
			if strings.Contains(cmd, "--jobs="+id+" --json") {
				return []byte(fmt.Sprintf(`{"jobs":[{"job_id":%s,"user_name":"alice","job_state":["RUNNING"],"nodes":"cn01","gres_detail":["gpu:1(IDX:0)"],"job_resources":{"nodes":{"allocation":[{"name":"cn01"}]}}}]}`, id)), nil
			}
		}
		return nil, slurm.ErrFormat
	}
	conn.pipeCommand = func(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
		if !strings.Contains(cmd, "srun --jobid=") || !strings.Contains(cmd, "python3 -I") || !strings.HasSuffix(cmd, " --tcp") {
			t.Errorf("unexpected launch %q", cmd)
		}
		launches.Add(1)
		scan := bufio.NewScanner(in)
		scan.Scan()
		scan.Scan()
		_, err := fmt.Fprintln(out, `{"error":"ports"}`)
		return err
	}
	var jobs []slurm.Job
	for _, id := range []string{"81", "82"} {
		jobs = append(jobs, slurm.Job{ID: id, NumericID: id, Name: "job", State: "RUNNING", User: "alice", GPUs: 1, Nodes: "cn01", Submitted: "today", Mine: true})
	}
	c := slurmCycle{config: slurmPreferences{Mode: "tcp", Collector: "shell"}, steps: make(slurmStepWatches)}
	defer c.steps.stopAll()
	m := i18n.Slurm(i18n.Chinese)
	release, ok := conn.TryReserveMonitorSessions(6)
	if !ok {
		t.Fatal("could not fill monitor budget")
	}
	c.sample(t.Context(), t.Context(), conn, jobs, nil, m, false)
	if launches.Load() != 0 || strings.Count(c.failure, m.SessionLimit) != 2 || len(c.steps) != 0 {
		t.Fatal("TCP bootstrap bypassed session budget", launches.Load(), c.failure)
	}
	for range 6 {
		release()
	}
	clear(c.retry)
	for range 2 {
		c.sample(t.Context(), t.Context(), conn, jobs, nil, m, false)
		if launches.Load() != 2 || !strings.Contains(c.failure, m.PortsBusy) || len(c.retry) != 2 || len(c.steps) != 0 {
			t.Fatal(launches.Load(), c.failure)
		}
	}
}

func TestSlurmWatchColors(t *testing.T) {
	v := newSlurmView()
	v.watched = []slurm.Job{{ID: "1"}, {ID: "2"}, {ID: "3"}}
	palette := []gfx.Color{gfx.RGB(0, 0, 1), gfx.RGB(0, 0, 2), gfx.RGB(0, 0, 3)}
	first := v.watchColors(palette)
	delete(v.colors, v.watched[0].Key())
	v.watched = append(v.watched[1:], slurm.Job{ID: "4"})
	next := v.watchColors(palette)
	if next[0] != first[1] || next[1] != first[2] || next[2] != first[0] {
		t.Fatal("changed a remaining job's color", next)
	}
}

func TestSlurmGPUModels(t *testing.T) {
	for gres, want := range map[string]string{"gpu:A100:8(S:0-1)": "A100", "gpu:2": "", "(null)": "", "gpu:h100:2,gpu:a100:2,shard:32,gpu:h100:2": "h100, a100"} {
		if got := slurmGPUModels(gres); got != want {
			t.Errorf("models %s: got %q, want %q", gres, got, want)
		}
	}
}
