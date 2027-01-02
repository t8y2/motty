package workbench

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
	"motty/internal/slurm"
)

func TestSlurmSFTPConfirmation(t *testing.T) {
	s, src, conn, _ := openTestSFTP(t)
	v := src.files
	v.path = "/home/a b"
	v.rows = []*sftpRow{{entry: sftpclient.Entry{Name: "work's.sbatch", Mode: 0644}, selected: true}}
	actions := s.sftpMenuRows(src, v)
	found := false
	for i := 0; i < actions.count; i++ {
		if actions.entry(i).item.ID == hitSFTPMenuSlurm {
			found = true
		}
	}
	if !found || sftpWindowActionIndex(hitSFTPMenuSlurm) < 0 {
		t.Fatal("missing file menu action")
	}
	called := make(chan string, 3)
	conn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) { called <- cmd; return []byte("12345"), nil }
	s.chooseSFTPMenu(hitSFTPMenuSlurm)
	if v.dialog != sftpDialogSlurm || v.slurmPath != "/home/a b/work's.sbatch" {
		t.Fatal(v.dialog, v.slurmPath)
	}
	s.clickSFTPDialog(v, hitSFTPDialogCancel)
	s.chooseSFTPMenu(hitSFTPMenuSlurm)
	v.rows[0].entry.Name = "another.sh"
	s.clickSFTPDialog(v, hitSFTPDialogSubmit)
	if len(called) != 0 || v.slurmSending {
		t.Fatal("changed selection submitted")
	}
	s.chooseSFTPMenu(hitSFTPMenuSlurm)
	s.clickSFTPDialog(v, hitSFTPDialogSubmit)
	waitSFTP(t, s, src, func(v *sftpView) bool { return !v.slurmSending })
	if !strings.Contains(v.status.text, "12345") || len(called) != 1 {
		t.Fatal(v.errorText, v.status.text, len(called))
	}
	if cmd := <-called; !strings.Contains(cmd, "sbatch --parsable --chdir='/home/a b' '/home/a b/another.sh'") {
		t.Fatal(cmd)
	}
	const denied = "sbatch: error: Permission denied"
	conn.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte(denied), &exitStatus{code: 1}
	}
	s.chooseSFTPMenu(hitSFTPMenuSlurm)
	s.clickSFTPDialog(v, hitSFTPDialogSubmit)
	waitSFTP(t, s, src, func(v *sftpView) bool { return !v.slurmSending })
	if v.errorText != denied {
		t.Fatal("SFTP submission hid the sbatch error", v.errorText)
	}
	v.container = true
	if slurmScript(src, v) != "" {
		t.Fatal("container path")
	}
	v.container = false
	v.local = true
	if slurmScript(src, v) != "" {
		t.Fatal("local file")
	}
}

func TestSlurmSubmitFailure(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		s, _, conn, _ := liveSession(t)
		useTestApplication(s, application)
		src, _ := s.sessionByIDPointer(s.activeSessionID)
		const denied = "sbatch: error: Permission denied"
		calls := 0
		conn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			if strings.Contains(cmd, "squeue ") {
				return nil, nil
			}
			if !strings.Contains(cmd, "sbatch --parsable") {
				t.Errorf("unexpected command %s", cmd)
			}
			calls++
			switch calls {
			case 1:
				return []byte(denied), &exitStatus{code: 1}
			case 2:
				return nil, context.DeadlineExceeded
			default:
				return []byte("123"), nil
			}
		}
		s.openSlurm(src)
		w := s.remoteWindows[0]
		defer w.close()
		v, auto := w.ui.remote.slurm, &w.ui.remote.auto
		settle := func() { host.until(t, func() bool { return !w.ui.remote.loading }) }
		settle()
		auto.enabled = true
		v.submit = true
		v.script.Insert("/test.sh")
		w.ui.runSlurmAction()
		settle()
		if !v.submit || v.script.String() != "/test.sh" || !auto.enabled || v.stale || w.ui.slurmStatus() != denied {
			t.Fatal("failed submission should remain editable", v.err, v.submit, auto.enabled)
		}
		w.ui.runSlurmAction()
		settle()
		if v.submit || !auto.enabled || v.stale || w.ui.slurmStatus() != w.ui.slurmText().Unknown || calls != 2 {
			t.Fatal("unconfirmed submission must not offer an immediate retry", v.err, calls)
		}
		auto.enabled = false
		v.submit = true
		w.ui.runSlurmAction()
		settle()
		if v.submit || auto.enabled || v.err != nil || v.focusJob != "123" || calls != 3 {
			t.Fatal("successful submission did not restore the jobs view", v.err, v.focusJob)
		}
	})
}

func TestSlurmInteractiveTabs(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, opts := newSharingWorld(t)
		s := newTestState(t, opts)
		useTestApplication(s, application)
		conn := world.connectFirst(t, s)
		conn.shell(t).say("\x1b[0m")
		s.Wake()
		src, _ := s.sessionByIDPointer(s.activeSessionID)
		sourceID := src.ID
		shell := conn.shell(t)
		input := func() string {
			shell.mu.Lock()
			defer shell.mu.Unlock()
			return string(shell.input)
		}
		seedIdlePrompt(t, s, src, shell)
		conn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			if strings.Contains(cmd, "scontrol -o show nodes") {
				return []byte("NodeName=cn01 Partitions=gpu State=MIXED CPUTot=64 CPUAlloc=4 RealMemory=65536 AllocMem=1024"), nil
			}
			if !strings.Contains(cmd, "squeue -h --me") {
				t.Errorf("unexpected control command %s", cmd)
				return nil, nil
			}
			line := "81_2|87|alice|RUNNING|gpu|4|1:30|1:00:00|cn01|None|2026-12-10T12:00:00|gres/gpu=1|run"
			if !strings.Contains(cmd, "--array") {
				line = "81_[1-2]|81|alice|PENDING|gpu|4|0:00|1:00:00||Priority|2026-12-10T12:00:00|gres/gpu=1|run"
			}
			return []byte(line), nil
		}
		s.openSlurm(src)
		if len(s.remoteWindows) != 1 {
			t.Fatal("no Slurm panel")
		}
		w := s.remoteWindows[0]
		defer w.close()
		v, m := w.ui.remote.slurm, w.ui.slurmText()
		settle := func() {
			t.Helper()
			host.until(t, func() bool { return !w.ui.remote.loading })
			if v.err != nil {
				t.Fatal(v.err)
			}
		}
		size := gfx.Size{Width: 1050, Height: 700}
		click := func(label string) {
			t.Helper()
			c := &gfx.Canvas{}
			w.paint(c, size)
			clickPageControl(t, w, c, label, gfx.RoleButton, size)
			settle()
		}
		settle()
		click(m.Expand)
		if len(v.jobs) != 1 || v.jobs[0].ID != "81_2" || w.ui.slurmGPU(v.jobs[0]) != "1" {
			t.Fatal(v.jobs)
		}
		click(m.Collapse)
		click(m.Expand)
		click("81_2")
		click("srun…")
		if v.run == nil || v.run.job.ID != "81_2" {
			t.Fatal("job detail did not open srun")
		}
		click(m.Back)
		if v.run != nil || v.job == nil {
			t.Fatal("expected Back to return to the job")
		}
		click(m.NewTerminal)
		if len(world.shared) != 1 || s.activeSessionID == sourceID {
			t.Fatal("no terminal")
		}
		tab, _ := s.sessionByIDPointer(s.activeSessionID)
		const interactive = "srun --jobid=87 --overlap --immediate=5 --pty bash -l"
		if tab.containerCommand != interactive || tab.containerSudo {
			t.Fatal(tab.containerCommand)
		}
		first := tab.ID
		world.shared[0].shell(t).say("\x1b[0m")
		s.Wake()
		before := input()
		want := interactive + "\r"
		click("81_2")
		click(m.SwitchTerminal)
		if s.activeSessionID != sourceID || len(world.shared) != 1 || input() != before+want {
			t.Fatalf("expected interactive srun in source, got %q", strings.TrimPrefix(input(), before))
		}
		src, _ = s.sessionByIDPointer(sourceID)
		shell.say(folderSyncMarker(src, "C") + "running...\r\n")
		s.Wake()
		before = input()
		w.ui.startSlurmStep(v.jobs[0], slurmCurrentTerminal)
		if v.err == nil || input() != before || w.ui.remote.loading {
			t.Fatal("accepted a busy source terminal")
		}
		v.err = nil
		w.ui.slurmPage(slurmNodes)
		settle()
		click("cn01")
		click(m.Allocate)
		if v.allocation == nil || v.allocation.request().Node != "cn01" || len(world.shared) != 1 {
			t.Fatal("allocation form")
		}
		cv := &gfx.Canvas{}
		w.paint(cv, size)
		if v.allocation.request().JobName != "" {
			t.Fatal("job name should be blank")
		}
		if _, ok := hitByLabelRole(cv, m.Node, gfx.RoleCombobox); !ok {
			t.Fatal("node picker missing")
		}
		// The source is still running the previous srun. Keep the form open
		// and never send into that program or silently open another tab.
		form := v.allocation
		clickPageControl(t, w, cv, m.Allocate, gfx.RoleButton, size)
		if v.err == nil || v.allocation != form || input() != before || len(world.shared) != 1 {
			t.Fatal("allocation did not respect a busy source terminal")
		}
		seedIdlePrompt(t, s, src, shell)
		before = input()
		click(m.Allocate)
		const allocation = "salloc --partition=gpu --nodelist=cn01\r"
		if v.dialogOpen() || s.activeSessionID != sourceID || len(world.shared) != 1 || input() != before+allocation {
			t.Fatalf("expected salloc in the source terminal, got %q", strings.TrimPrefix(input(), before))
		}
		// The outer shell reports command start, then salloc's child shell
		// draws an ordinary prompt without Motty's OSC integration.
		now := src.term.recordingNow()
		src.term.clock = func() time.Duration { return now }
		before = input()
		shell.say(folderSyncMarker(src, "C") + "\r\nsalloc: Pending job allocation 87\r\n")
		s.Wake()
		now += aiPromptQuiet
		w.ui.slurmPage(slurmJobs)
		settle()
		w.ui.startSlurmStep(v.jobs[0], slurmCurrentTerminal)
		if v.err == nil || input() != before || w.ui.remote.loading {
			t.Fatal("sent srun while salloc was waiting")
		}
		v.err = nil
		shell.say("salloc: Granted job allocation 87\r\n(base) [alice@host ~]$ ")
		s.Wake()
		if _, err := w.ui.slurmSourcePrompt(true); err == nil {
			t.Fatal("accepted a prompt before output settled")
		}
		now += aiPromptQuiet
		if _, err := w.ui.slurmSourcePrompt(false); err == nil || s.terminalExecuteReady(src) {
			t.Fatal("the allocation prompt must only authorize a job step")
		}
		click("81_2")
		click(m.SwitchTerminal)
		if input() != before+want || s.activeSessionID != sourceID || len(world.shared) != 1 {
			t.Fatal("switch did not enter the job from the salloc shell")
		}
		now += aiPromptQuiet
		if _, err := w.ui.slurmSourcePrompt(true); err == nil {
			t.Fatal("reused the previous prompt before srun echoed")
		}
		shell.say("\r\n[alice@cn01 ~]$ ")
		s.Wake()
		now += aiPromptQuiet
		if !src.term.send([]byte("ls")) {
			t.Fatal("could not type into the job shell")
		}
		now += aiPromptQuiet
		if _, err := w.ui.slurmSourcePrompt(true); err == nil {
			t.Fatal("accepted pending user input in the job shell")
		}
		src.term.send([]byte("\x03"))
		seedIdlePrompt(t, s, src, shell)
		if src.term.slurmAllocating {
			t.Fatal("allocation state survived the parent prompt")
		}
		before = input()
		prompt, err := w.ui.slurmSourcePrompt(true)
		if err != nil {
			t.Fatal(err)
		}
		seedIdlePrompt(t, s, src, shell)
		if err := w.ui.sendSlurmCommand("srun --jobid=87", &prompt); err == nil || input() != before {
			t.Fatal("sent srun to a different prompt")
		}

		w.ui.slurmPage(slurmJobs)
		settle()
		cfg := w.config()
		cfg.OnClosed = nil
		view, err := headless.Open(cfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(view.Frame())
		must(view.ClickLabel("81_2 run"))
		must(view.Frame())
		must(view.ClickLabel("srun…"))
		must(view.Frame())
		must(view.ClickLabel("Close dialog"))
		must(view.Frame())
		if v.run != nil || v.job == nil || w.closed {
			t.Fatal("closing srun should return to the job detail")
		}
		must(view.ClickLabel("Close dialog"))
		must(view.Frame())
		if v.dialogOpen() || w.closed || input() != before || len(world.shared) != 1 {
			t.Fatal("closing job detail should return to the list without launching a step")
		}
		must(view.RightClickLabel("81_2"))
		must(view.Frame())
		must(view.Keys("Escape"))
		must(view.Frame())
		if w.closed || v.dialogOpen() {
			t.Fatal("dismissing the job menu closed the window or opened a dialog")
		}
		must(view.RightClickLabel("81_2"))
		must(view.Frame())
		must(view.ClickLabel(m.SwitchTerminal))
		settle()
		if s.activeSessionID != sourceID || len(world.shared) != 1 || input() != before+want {
			t.Fatal("menu should run srun in the original SSH terminal")
		}
		must(view.Frame())
		must(view.RightClickLabel("81_2 run"))
		must(view.Frame())
		must(view.ClickLabel(m.NewTerminal))
		settle()
		if s.activeSessionID == first || len(world.shared) != 2 {
			t.Fatal("new terminal reused an existing tab")
		}
		newTab, _ := s.sessionByIDPointer(s.activeSessionID)
		if newTab.containerCommand != interactive {
			t.Fatal(newTab.containerCommand)
		}
		must(view.Frame())
		must(view.RightClickLabel("81_2"))
		must(view.Frame())
		must(view.ClickLabel("srun…"))
		must(view.Frame())
		if v.run == nil || v.run.job.ID != "81_2" || len(world.shared) != 2 {
			t.Fatal("srun should wait for user command")
		}
		src, _ = s.sessionByIDPointer(sourceID)
		shell.say(folderSyncMarker(src, "C") + "running...\r\n")
		s.Wake()
		must(view.Type("hostname"))
		must(view.Frame())
		before = input()
		must(view.ClickLabel(m.RunCommand))
		if v.err == nil || v.run == nil || input() != before || len(world.shared) != 2 {
			t.Fatal("srun must not type into a busy shell or open another tab")
		}
		src, _ = s.sessionByIDPointer(sourceID)
		seedIdlePrompt(t, s, src, shell)
		before = input()
		must(view.Frame())
		must(view.ClickLabel(m.RunCommand))
		settle()
		if v.run != nil || len(world.shared) != 2 || s.activeSessionID != sourceID || input() != before+interactive+" -c 'hostname'\r" {
			t.Fatal("expected srun command in the source terminal", strings.TrimPrefix(input(), before))
		}
	})
}

func TestSlurmNodeMatches(t *testing.T) {
	v := slurmView{partition: "gpu", nodes: []slurm.Node{
		{Name: "mock10", Partitions: "gpu,cpu"}, {Name: "mock1", Partitions: "gpu"}, {Name: "mock2", Partitions: "cpu"},
	}}
	v.requestNode(slurm.Node{})
	a := v.allocation
	for expr, want := range map[string]string{"mock1": "mock1", "mock": "mock1,mock10", "mock*": "mock1,mock10", "mock?": "mock1", "mock10, mock1,mock1": "mock1,mock10", "mock1,missing": "", "mock2": "", "mock1,": "", "*;echo bad": ""} {
		a.node = expr
		if got := strings.Join(a.matches(), ","); got != want {
			t.Errorf("%q matched %q, want %q", expr, got, want)
		}
	}
}

func TestSlurmDockedClose(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		s, _, conn, _ := liveSession(t)
		useTestApplication(s, application)
		src, _ := s.sessionByIDPointer(s.activeSessionID)
		conn.runCommand = func(context.Context, string, int) ([]byte, error) {
			return nil, nil
		}
		s.openSlurm(src)
		w := s.remoteWindows[0]
		defer w.close()
		host.until(t, func() bool { return !w.ui.remote.loading })
		s.dockRemoteToolToPanel(w, nil)
		view, err := headless.Open(s.WindowConfig(app.Config{
			Title: "Motty", Width: 1440, Height: 900, Tree: Tree(),
			Paint: s.Paint, OnPointer: s.Pointer, OnKey: s.Key, OnScroll: s.Scroll, OnResize: s.Resize,
		}), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		v := w.ui.remote.slurm
		v.submit = true
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel("Close dialog"); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if v.dialogOpen() || w.closed {
			t.Fatal("closing the submission dialog should keep the Slurm panel open")
		}
		clickHitID(t, view, hitSlurmClose)
		if !w.closed || s.activeSessionID != src.ID {
			t.Fatal("closing the Slurm panel should leave the source terminal open")
		}
	})
}
