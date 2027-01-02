package workbench

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/slurm"
)

func TestSlurmModeLabels(t *testing.T) {
	s := newTestState(t, freshOptions(t))
	s.language = i18n.Chinese
	for key, want := range map[string]string{"basic": "直接采集", "tcp": "TCP 转发", "slurm": "srun 管道", "hybrid": "混合模式"} {
		if got := s.slurmModeLabel(key); got != want {
			t.Errorf("label for %s = %q, want %q", key, got, want)
		}
	}
}

func TestSlurmSettings(t *testing.T) {
	opts := freshOptions(t)
	s := newTestState(t, opts)
	m := s.slurmText()
	if p := s.slurmPrefs.effective(Host{}); p.Mode != "hybrid" {
		t.Fatal(p)
	}
	found := map[string]bool{}
	s.eachSettingsEntry(func(e settingsEntry) {
		if e.category == settingsConnection {
			found[e.label] = true
		}
	})
	s.openSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	s.Paint(&canvas, gfx.Size{Width: 1280, Height: 2300})
	for _, label := range []string{m.Mode, m.Collector, m.Python} {
		if !found[label] {
			t.Fatal("not searchable", label)
		}
		visible := false
		for _, item := range canvas.Texts() {
			if item.Value == label {
				visible = true
			}
		}
		if !visible {
			t.Error("not painted", label)
		}
	}
	for _, mode := range []string{"basic", "slurm", "hybrid", "tcp"} {
		chooseSelectOption(t, s, m.Mode, s.slurmModeLabel(mode))
		var page gfx.Canvas
		s.Paint(&page, gfx.Size{Width: 1280, Height: 2300})
		var visible strings.Builder
		for _, line := range page.Texts() {
			visible.WriteString(line.Value)
		}
		compact := func(text string) string { return strings.Join(strings.Fields(text), "") }
		if mode == "tcp" && (!strings.Contains(visible.String(), m.Ports) || strings.Contains(visible.String(), m.Collector)) {
			t.Fatal("wrong TCP settings", visible.String())
		}
		desc := m.Descriptions[slices.Index(slurmModes, mode)]
		if strings.Contains(desc, "Python 3") != (mode == "tcp") || !strings.Contains(compact(visible.String()), compact(desc)) {
			t.Errorf("missing description for %s", mode)
		}
	}
	if s.slurmPrefs.Mode != "tcp" {
		t.Fatal("select", s.slurmPrefs)
	}
	s.slurmPython.SetText("/opt/python3")
	clickPageLabel(t, s, gfx.RoleButton, s.messages.SettingsLocalStartupSave)
	if s.slurmPrefs.Python != "/opt/python3" {
		t.Fatal("python path not applied")
	}
	s.slurmPorts.SetText("31000-31100")
	clickPageLabel(t, s, gfx.RoleButton, s.messages.SettingsLocalStartupSave)
	if s.slurmPrefs.PortRange != "31000-31100" {
		t.Fatal("port range not applied")
	}
	chooseSelectOption(t, s, m.Mode, s.slurmModeLabel("hybrid"))
	chooseSelectOption(t, s, m.Collector, m.Shell)
	var shellPage gfx.Canvas
	s.Paint(&shellPage, gfx.Size{Width: 1280, Height: 2300})
	for _, item := range shellPage.Texts() {
		if item.Value == m.Python {
			t.Fatal("Shell must hide the Python path")
		}
	}
	if p := s.slurmPrefs.effective(Host{}); p.Collector != "shell" || p.Python != "" {
		t.Fatal(p)
	}
	r := newTestState(t, opts)
	if r.slurmPrefs != s.slurmPrefs || r.slurmPython.Text() != s.slurmPrefs.Python || r.slurmPorts.Text() != s.slurmPrefs.PortRange {
		t.Fatal(r.slurmPrefs)
	}
	// Continue with the reloaded state, not a second writer to the same preferences.
	for _, mode := range []string{"ssh", "tcp"} {
		h := Host{SlurmMode: mode}
		opt := r.slurmPrefs.effective(h)
		if opt.Mode != "tcp" || opt.Collector != "python" || opt.Python != "/opt/python3" || opt.PortRange != "31000-31100" {
			t.Fatal(opt)
		}
	}
	if r.slurmPrefs.Collector != "shell" {
		t.Fatal("overwrote Shell preference")
	}
	r.openSettingsCategory(settingsConnection)
	chooseSelectOption(t, r, m.Collector, "Python 3")
	if r.slurmPrefs.effective(Host{}).Python != "/opt/python3" {
		t.Fatal("lost custom Python path")
	}
	var h Host
	h.applyTransport(Host{SlurmMode: "basic"}.transport())
	if h.SlurmMode != "basic" || r.slurmPrefs.effective(h).Mode != "basic" {
		t.Fatal(h.SlurmMode)
	}
	r.restoreSettingsDefaults(settingsConnection, settingsTabNone)
	if r.slurmPrefs != (slurmPreferences{}) || r.slurmPython.Text() != "" || r.slurmPorts.Text() != "" {
		t.Fatal("reset did not clear Slurm settings", r.slurmPrefs)
	}
	if p := newTestState(t, opts).slurmPrefs.effective(Host{}); p.Mode != "hybrid" || p.Collector != "python" || p.Python != "" {
		t.Fatal(p)
	}
}

func TestSlurmModesAndCadence(t *testing.T) {
	j := slurm.Job{ID: "42", NumericID: "42", State: "RUNNING", CPUs: 4, Nodes: "node1", Submitted: "today", Mine: true}
	m := i18n.Slurm(i18n.Chinese)
	for _, mode := range slurmModes {
		calls := 0
		c := &fakeConn{}
		c.runCommand = func(ctx context.Context, cmd string, n int) ([]byte, error) {
			if strings.Contains(cmd, "sstat -a") {
				calls++
				return []byte("42.extern|1|00:00:00|"), nil
			}
			if strings.Contains(cmd, "python3 -I") {
				return []byte(slurmProbeFrame("host", "login")), nil
			}
			if strings.Contains(cmd, "--jobs=42 --json") {
				return []byte(`{"jobs":[{"job_id":42,"job_state":["RUNNING"],"nodes":"node1","job_resources":{"nodes":{"allocation":[{"name":"node1"}]}}}]}`), nil
			}
			if strings.Contains(cmd, "squeue -h --me") {
				return []byte("42|42||RUNNING|cpu|4|0:01|1:00:00|node1|None|today|cpu=4|"), nil
			}
			if strings.Contains(cmd, "scontrol -o show node node1 ") {
				return []byte("NodeName=node1 NodeHostName=cpu01 NodeAddr=cpu01"), nil
			}
			t.Fatalf("unexpected command %q", cmd)
			return nil, slurm.ErrFormat
		}
		cycle := slurmCycle{config: slurmPreferences{Mode: mode}, steps: make(slurmStepWatches)}
		for i := range 2 {
			cycle.sample(t.Context(), t.Context(), c, []slurm.Job{j}, nil, m, i == 0)
		}
		if calls != 1 || len(cycle.steps) > 0 {
			t.Fatal(mode, calls)
		}
		// Failed connections must back off instead of starting a new step on every tick.
		cmds := strings.Join(c.commandCalls, "\n")
		wantSteps, wantNodes := 0, 0
		if mode == "slurm" || mode == "hybrid" {
			wantSteps = 1
		}
		if mode == "tcp" {
			wantNodes = 1
			wantSteps = 1
		}
		if strings.Count(cmds, "srun --jobid=") != wantSteps || strings.Contains(cmds, "ssh -T ") || strings.Count(cmds, "scontrol -o show node ") != wantNodes {
			t.Fatalf("wrong collector for mode %s", mode)
		}
	}
}

func TestSlurmSwitchBreaksTrend(t *testing.T) {
	v := newSlurmView()
	v.applyConfig(slurmPreferences{Mode: "basic"})
	v.switchPage(slurmMonitor)
	var auto remoteAutoRefresh
	v.selectRefresh(&auto)
	auto.interval = 10 * time.Second
	v.appendFrame(map[string]slurm.Sample{"x": {}}, time.Now())
	v.failure = "previous mode"
	v.applyConfig(slurmPreferences{Mode: "tcp"})
	if len(v.history) != 2 || len(v.history[1].values) != 0 || v.latest != nil || v.failure != "" || auto.interval != 10*time.Second {
		t.Fatal("mode switch")
	}
}

func TestSlurmAutomaticGPU(t *testing.T) {
	for _, gpus := range []int{0, 1} {
		j := slurm.Job{ID: "42", NumericID: "42", State: "RUNNING", CPUs: 4, GPUs: gpus, Nodes: "node1", Submitted: "today", Mine: true}
		c := &fakeConn{}
		c.runCommand = func(ctx context.Context, cmd string, n int) ([]byte, error) {
			if strings.Contains(cmd, "sstat -a") {
				return nil, nil
			}
			if !strings.Contains(cmd, "python3 -I") || strings.Contains(cmd, "' --gpu ") != (gpus > 0) {
				t.Fatalf("unexpected probe for %d GPUs", gpus)
			}
			return []byte(slurmProbeFrame("host", "node1", "self", "0::/job_42/step_extern", "job", "42", "group", "2", "time", "1", "cpu.stat", "usage_usec 0", "memory.current", "1", "allocation", "JobId=42 JobState=RUNNING NumNodes=1 GRES=gpu:1(IDX:1)", "nvml", `[{"minor":1,"used":20971520,"total":209715200,"util":35}]`)), nil
		}
		cycle := slurmCycle{config: slurmPreferences{Mode: "hybrid"}}
		samples, err := cycle.sample(t.Context(), t.Context(), c, []slurm.Job{j}, nil, i18n.Slurm(i18n.Chinese), true)
		if err != nil || cycle.failure != "" || len(samples[j.Key()].Node.Cards) != gpus {
			t.Fatal(err, cycle)
		}
	}
}
