package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/term"
	"motty/internal/trigger"
)

func TestTriggerNotificationAlertBellTitleAndDirectory(t *testing.T) {
	for _, action := range []trigger.Action{trigger.PostNotification, trigger.ShowAlert, trigger.RingBell, trigger.SetTitle, trigger.ReportDirectory} {
		t.Run(string(action), func(t *testing.T) {
			parameter := `finished \1`
			if action == trigger.ReportDirectory {
				parameter = `/srv/logs/\1`
			}
			state, session, shell, _ := triggerTestSession(t, `ready (\w+)`, parameter, false)
			state.triggers.rules[0].Action = action
			var notes []app.Notification
			state.options.Notify = func(note app.Notification) error { notes = append(notes, note); return nil }
			bell := make(chan struct{}, 1)
			state.options.Bell = func() error { bell <- struct{}{}; return nil }
			state.applyOutput(session, []byte("ready app\r\n"))
			state.runTriggers(session)
			if shell.typed() != "" {
				t.Fatalf("action sent remote input %q", shell.typed())
			}
			switch action {
			case trigger.PostNotification:
				if len(notes) != 1 || notes[0].Body != "finished app" {
					t.Fatalf("notifications = %+v", notes)
				}
			case trigger.ShowAlert:
				if state.modal != modalTriggerAlert || state.triggers.alert.Body != "finished app" {
					t.Fatalf("alert = %+v, modal %d", state.triggers.alert, state.modal)
				}
				state.click(hitTriggerAlertClose, false)
				if state.modal != modalNone {
					t.Fatal("alert did not close")
				}
			case trigger.RingBell:
				select {
				case <-bell:
				case <-time.After(time.Second):
					t.Fatal("no bell")
				}
			case trigger.SetTitle:
				if session.term.triggerTitle != "finished app" || session.term.screen.Title() != "finished app" {
					t.Fatal("title did not change")
				}
			case trigger.ReportDirectory:
				if session.term.reportedDirectory.Path != "/srv/logs/app" {
					t.Fatalf("reported directory = %+v", session.term.reportedDirectory)
				}
			}
		})
	}
}

func TestTriggerHighlightsAndHyperlinksMatchingCells(t *testing.T) {
	for _, action := range []trigger.Action{trigger.HighlightText, trigger.HighlightLine, trigger.MakeHyperlink} {
		t.Run(string(action), func(t *testing.T) {
			parameter := "#c00"
			if action == trigger.MakeHyperlink {
				parameter = `https://example.org/\1`
			}
			state, session, shell, _ := triggerTestSession(t, `ERROR (\w+)`, parameter, false)
			state.triggers.rules[0].Action = action
			state.applyOutput(session, []byte("ok ERROR app tail\r\n"))
			state.runTriggers(session)
			row := session.term.screen.Row(0)
			switch action {
			case trigger.HighlightText:
				if row.Cells[3].FG != term.RGB(204, 0, 0) || row.Cells[0].FG != 0 {
					t.Fatal("highlighted wrong text")
				}
			case trigger.HighlightLine:
				if row.Cells[0].BG != term.RGB(204, 0, 0) || row.Cells[len(row.Cells)-1].BG != term.RGB(204, 0, 0) {
					t.Fatal("line background missing")
				}
			case trigger.MakeHyperlink:
				links, truncated := session.term.screen.Links(nil, 8)
				if truncated || len(links) != 1 || links[0].Target != "https://example.org/app" || links[0].Start.Column != 3 || links[0].End.Column != 12 {
					t.Fatalf("hyperlink = %+v", links)
				}
			}
			if shell.typed() != "" {
				t.Fatal("visual action typed remote input")
			}
		})
	}
}

func TestTriggerInjectDataDoesNotSendOrRecursivelyTrigger(t *testing.T) {
	state, session, shell, _ := triggerTestSession(t, "ready", `\e[31mINJECTED\e[0m`, false)
	state.triggers.rules[0].Action = trigger.InjectData
	second := &trigger.Rule{ID: "second", Name: "second", Pattern: "INJECTED", Enabled: true, Action: trigger.RingBell}
	if err := second.Compile(); err != nil {
		t.Fatal(err)
	}
	state.triggers.rules = append(state.triggers.rules, second)
	called := make(chan struct{}, 1)
	state.options.Bell = func() error { called <- struct{}{}; return nil }
	state.applyOutput(session, []byte("ready\r\n"))
	state.runTriggers(session)
	state.runTriggers(session)
	if !strings.Contains(session.term.screen.Text(), "INJECTED") || shell.typed() != "" {
		t.Fatalf("injection display/input = %q / %q", session.term.screen.Text(), shell.typed())
	}
	select {
	case <-called:
		t.Fatal("injected data triggered another rule")
	default:
	}
}

func TestTriggerImportedCommandRequiresEnable(t *testing.T) {
	state, session, _, _ := triggerTestSession(t, "unrelated", "go", false)
	state.importTriggerContent([]byte(`{"action":"ScriptTrigger","regex":"ready","parameter":"echo ready"}`))
	if len(state.triggers.rules) != 2 || !state.triggers.rules[0].Enabled || state.triggers.rules[1].Enabled {
		t.Fatal("only the imported command should be disabled")
	}
	if !strings.Contains(state.status, state.messages.Triggers.ImportReview) {
		t.Fatal("import did not explain how to review disabled commands")
	}
	started := make(chan string, 1)
	state.triggers.commands.run = func(_ context.Context, command string) error {
		started <- command
		return nil
	}
	match := func() {
		state.applyOutput(session, []byte("ready\r\n"))
		state.runTriggers(session)
	}
	match()
	if len(state.triggers.commands.running) != 0 {
		t.Fatal("matching output launched the disabled command")
	}
	state.openTriggerDialog(state.triggers.rules[1])
	if state.triggers.send.String() != "echo ready" {
		t.Fatal("imported command unavailable for review")
	}
	state.clickTriggerDialog(hitTriggerEnabled)
	state.clickTriggerDialog(hitTriggerSave)
	match()
	select {
	case command := <-started:
		if command != "echo ready" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(time.Second):
		t.Fatal("enabled command did not run")
	}
}

func TestTriggerImportDoesNotWriteToShellOrScreen(t *testing.T) {
	state, session, shell, _ := triggerTestSession(t, "unrelated", "go", false)
	state.importTriggerContent([]byte(`[
		{"action":"SendTextTrigger","regex":"ready","parameter":"go\\r","disabled":false},
		{"action":"iTermInjectTrigger","regex":"ready","parameter":"INJECTED"},
		{"action":"iTermSetTitleTrigger","regex":"ready","parameter":"Ready"}
	]`))
	if !strings.Contains(state.status, state.messages.Triggers.ImportReview) {
		t.Fatal("missing review notice for imported terminal input")
	}
	state.applyOutput(session, []byte("ready\r\n"))
	state.runTriggers(session)
	if shell.typed() != "" || strings.Contains(session.term.screen.Text(), "INJECTED") {
		t.Fatal("matching output wrote to the terminal without approval")
	}
	if session.term.screen.Title() != "Ready" {
		t.Fatal("unrelated imported title action did not run")
	}
}

func TestTriggerCommandRunsInBackgroundAndStopsWithWindow(t *testing.T) {
	state, session, shell, _ := triggerTestSession(t, "ready", "printf first\nprintf next", false)
	state.triggers.rules[0].Action = trigger.RunCommand
	started := make(chan string, 1)
	stopped := make(chan struct{})
	state.triggers.commands.run = func(ctx context.Context, command string) error {
		started <- command
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	state.applyOutput(session, []byte("ready\r\n"))
	state.runTriggers(session)
	select {
	case command := <-started:
		if command != "printf first\nprintf next" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(time.Second):
		t.Fatal("command did not start")
	}
	if shell.typed() != "" {
		t.Fatal("local command went to remote shell")
	}
	state.Close()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("command was not canceled")
	}
}

func TestTriggerLocalCommandRunnerExecutesARealCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	file := filepath.Join(t.TempDir(), "result")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runTriggerLocalCommand(ctx, "printf done > '"+strings.ReplaceAll(file, "'", "'\\''")+"'"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "done" {
		t.Fatalf("command result = %q, %v", data, err)
	}
}

func TestTriggerReorderAndParameterlessSavePersist(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	for _, name := range []string{"before", "stop", "after"} {
		state.openTriggerDialog(nil)
		state.triggers.name.Insert(name)
		state.triggers.pattern.Insert("ready")
		state.triggers.action = trigger.RingBell
		if name == "stop" {
			state.triggers.action = trigger.StopProcessing
		}
		state.submitTriggerRule()
		if state.triggers.err != "" {
			t.Fatal(state.triggers.err)
		}
	}
	state.openRuleManager(ruleDeleteTrigger)
	state.ruleManager.selected[2] = true
	state.moveTriggerRules([]int{2}, 0)
	if state.triggers.rules[0].Name != "after" || !state.ruleManager.selected[0] {
		t.Fatal("order/selection did not move")
	}
	restored := newTestState(t, options)
	if len(restored.triggers.rules) != 3 || restored.triggers.rules[0].Name != "after" || restored.triggers.rules[2].Kind() != trigger.StopProcessing {
		t.Fatalf("restored order = %+v", restored.triggers.rules)
	}
}

func TestTriggerActionSelectorChangesAndSavesViaUI(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openTriggerDialog(nil)
	state.triggers.name.Insert("Bell")
	state.triggers.pattern.Insert("ready")
	driver := modalEventDriverSize(t, state, 1100, 1100)
	clickPaintedHit(t, driver, hitTriggerAction)
	found := false
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == state.messages.Triggers.Bell && !hit.IsLabel && hit.Bounds.Width > 0 {
			if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			found = true
			break
		}
	}
	if !found || state.triggers.action != trigger.RingBell {
		t.Fatalf("action selector did not choose Bell, got %q", state.triggers.action)
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == hitTriggerText || hit.ID == hitTriggerEnter {
			t.Fatal("parameterless action still shows text/Enter controls")
		}
	}
	clickPaintedHit(t, driver, hitTriggerSave)
	if len(state.triggers.rules) != 1 || state.triggers.rules[0].Kind() != trigger.RingBell {
		t.Fatalf("UI save failed %q", state.triggers.err)
	}
}
