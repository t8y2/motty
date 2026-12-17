package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/trigger"
	"motty/internal/vault"
)

func triggerTestSession(t *testing.T, pattern, send string, instant bool) (*State, *Session, *fakeShell, *time.Duration) {
	t.Helper()
	now := new(time.Duration)
	options := freshOptions(t)
	options.Now = func() time.Duration { return *now }
	state := newTestState(t, options)
	rule := &trigger.Rule{ID: "login", Name: "Login", Pattern: pattern, Enabled: true, Instant: instant, Enter: true}
	if err := rule.Compile(); err != nil {
		t.Fatal(err)
	}
	if err := state.commitTriggerRules([]*trigger.Rule{rule}, []vault.Change{{Name: triggerSecretName(rule), Value: send}}); err != nil {
		t.Fatal(err)
	}
	shell := &fakeShell{done: make(chan struct{})}
	terminal := newTerminal(80, 4)
	terminal.shell = shell
	state.sessions = []Session{{ID: 1, host: Host{Label: "app", Group: "production"}, term: terminal}}
	return state, &state.sessions[0], shell, now
}

func TestTriggerSendsIssue2591LoginCommandsFromCompletedOutput(t *testing.T) {
	command := "cd /data/logs/recsys/$(ls /data/logs/recsys | grep -E 202[0-9]{5}$ | tail -1)\nll -tr"
	state, session, shell, _ := triggerTestSession(t, `^Last login:`, command, false)
	state.applyOutput(session, []byte("\x1b[32mLast log"), false)
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatal("sent before completed match")
	}
	state.applyOutput(session, []byte("in: today\x1b[0m\r\nWelcome\r\n[xxx@10 ~]$ "), false)
	state.runTriggers(session)
	if got, want := shell.typed(), strings.ReplaceAll(command, "\n", "\r")+"\r"; got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	state.runTriggers(session)
	if strings.Count(shell.typed(), "ll -tr") != 1 {
		t.Fatal("same output sent twice")
	}
}

func TestTriggerInstantPromptCapturesAndLocalOutput(t *testing.T) {
	state, session, shell, _ := triggerTestSession(t, `^Connect (\w+): ?$`, `ssh \1\r`, true)
	session.term.screen.Write([]byte("Connect local:\r\n"))
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatal("local message fired trigger")
	}
	state.applyOutput(session, []byte("Connect ap"), false)
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatal("incomplete pattern fired")
	}
	state.triggers.rules[0].Enter = false
	state.applyOutput(session, []byte("p: "), false)
	state.runTriggers(session)
	state.applyOutput(session, []byte("\x1b[0m"), false)
	state.runTriggers(session)
	if got := shell.typed(); got != "ssh app\r" {
		t.Fatalf("sent %q", got)
	}
}

func TestTriggerDelayRunsOnIdlePumpAndCancellation(t *testing.T) {
	for _, cancel := range []string{"none", "disable", "delete", "alt", "ended", "transfer"} {
		t.Run(cancel, func(t *testing.T) {
			state, session, shell, now := triggerTestSession(t, "ready", "echo done", false)
			state.triggers.rules[0].DelayMS = 1000
			state.applyOutput(session, []byte("ready\r\n"), false)
			state.runTriggers(session)
			if shell.typed() != "" {
				t.Fatal("delay ignored")
			}
			switch cancel {
			case "disable":
				state.triggers.rules[0].Enabled = false
			case "delete":
				state.triggers.rules = nil
			case "alt":
				session.term.screen.Write([]byte("\x1b[?1049h"))
			case "ended":
				session.term.ended = true
			case "transfer":
				session.transfer.ownsRead = true
			}
			*now = time.Second
			state.pump(session)
			want := ""
			if cancel == "none" {
				want = "echo done\r"
			}
			if got := shell.typed(); got != want {
				t.Fatalf("sent %q, want %q", got, want)
			}
		})
	}
}

func TestTriggerScopeOnceAndAlternateScreen(t *testing.T) {
	state, session, shell, _ := triggerTestSession(t, "ready", "go", false)
	rule := state.triggers.rules[0]
	rule.Once, rule.Scope = true, []string{"other"}
	state.applyOutput(session, []byte("ready\r\n"), false)
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatal("out of scope fired")
	}
	rule.Scope = []string{"PRODUCTION"}
	state.applyOutput(session, []byte("\x1b[?1049hready\r\n\x1b[?1049l"), false)
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatal("alternate screen fired")
	}
	state.applyOutput(session, []byte("ready\r\nready\r\n"), false)
	state.runTriggers(session)
	if got := shell.typed(); got != "go\r" {
		t.Fatalf("once rule sent %q", got)
	}
}

func TestTriggerSettingsReloadPreservesDelayAndOnceState(t *testing.T) {
	state, session, shell, now := triggerTestSession(t, "ready", "go", false)
	rule := state.triggers.rules[0]
	rule.Once, rule.DelayMS = true, 1000
	state.applyOutput(session, []byte("ready\r\n"), false)
	state.restoreTriggers(state.snapshot())
	*now = time.Second
	state.runTriggers(session)
	if shell.typed() != "go\r" {
		t.Fatalf("reload lost pending send: %q", shell.typed())
	}
	state.restoreTriggers(state.snapshot())
	state.applyOutput(session, []byte("ready\r\n"), false)
	*now = 2 * time.Second
	state.runTriggers(session)
	if shell.typed() != "go\r" {
		t.Fatalf("reload reset once-only state: %q", shell.typed())
	}
}

func TestTriggerBufferSwitchWithinOneChunkDiscardsEarlierMatches(t *testing.T) {
	state, session, shell, now := triggerTestSession(t, "ready", "go", false)
	state.triggers.rules[0].DelayMS = 1000
	state.applyOutput(session, []byte("ready\r\n\x1b[?1049hfull screen\r\n\x1b[?1049l"), false)
	*now = 2 * time.Second
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatalf("old main-screen match survived buffer switch: %q", shell.typed())
	}
	state.applyOutput(session, []byte("ready\r\n"), false)
	*now = 3 * time.Second
	state.runTriggers(session)
	if shell.typed() != "go\r" {
		t.Fatalf("new main-screen output did not match: %q", shell.typed())
	}
}

func TestTriggerApplicationLockDiscardsDelayedAndHiddenMatches(t *testing.T) {
	state, session, shell, now := triggerTestSession(t, "ready", "go", false)
	state.triggers.rules[0].DelayMS = 1000
	state.applyOutput(session, []byte("ready\r\n"), false)
	state.appProtection.record.Version = 1
	state.sealProfile()
	state.applyOutput(session, []byte("ready\r\n"), false)
	state.appProtection.locked.Store(false)
	*now = 2 * time.Second
	state.runTriggers(session)
	if shell.typed() != "" {
		t.Fatalf("locked output was replayed: %q", shell.typed())
	}
}

func TestTriggerEditorSavesEncryptedTextAndRestoresConfiguration(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.openRuleManager(ruleDeleteTrigger)
	state.clickRuleManager(hitRuleManagerAdd)
	state.triggers.name.Insert("Login")
	state.triggers.pattern.Insert(`^Last login:`)
	state.triggers.send.Insert("cd /private/project\nls")
	state.triggers.delay.DeleteBackward()
	state.triggers.delay.Insert("300")
	state.clickTriggerDialog(hitTriggerEnabled)
	state.clickTriggerDialog(hitTriggerSave)
	if state.modal != modalRuleManager || len(state.triggers.rules) != 1 {
		t.Fatalf("save failed, modal %v, error %q", state.modal, state.triggers.err)
	}
	rule := state.triggers.rules[0]
	if !rule.Enabled || !rule.Once || rule.DelayMS != 300 {
		t.Fatalf("saved rule = %+v", rule)
	}
	data, err := json.Marshal(state.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/private/project") {
		t.Fatal("payload leaked into settings")
	}
	restored := newTestState(t, options)
	if len(restored.triggers.rules) != 1 || restored.triggers.rules[0].Pattern != rule.Pattern {
		t.Fatal("rule not restored")
	}
	if value, result := restored.vaultSecret(triggerSecretName(restored.triggers.rules[0])); result != vaultFound || value != "cd /private/project\nls" {
		t.Fatalf("restored text = %q, %v", value, result)
	}
	state.ruleManager.selected[0] = true
	state.clickRuleManager(hitRuleManagerDelete)
	state.clickDeleteRuleDialog(hitRuleDeleteConfirm)
	if len(state.triggers.rules) != 0 {
		t.Fatal("delete did not remove rule")
	}
	if _, result := state.vaultSecret(triggerSecretName(rule)); result != vaultMissing {
		t.Fatal("delete left text in vault")
	}
}

func TestTriggerDialogUsesRealMultilineFieldAndReturnsToManager(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openRuleManager(ruleDeleteTrigger)
	driver := modalEventDriverSize(t, state, 1100, 1000)
	clickPaintedHit(t, driver, hitRuleManagerAdd)
	clickPaintedHit(t, driver, hitTriggerName)
	if err := driver.Type("Login"); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitTriggerPattern)
	if err := driver.Type("Last login:"); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitTriggerText)
	if err := driver.Type("cd /tmp"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalTriggerRule {
		t.Fatal("Enter submitted multiline editor")
	}
	if err := driver.Type("ls"); err != nil {
		t.Fatal(err)
	}
	if state.triggers.send.String() != "cd /tmp\nls" {
		t.Fatalf("multiline text = %q", state.triggers.send.String())
	}
	clickPaintedHit(t, driver, hitTriggerSave)
	if len(state.triggers.rules) != 1 || state.modal != modalRuleManager {
		t.Fatalf("UI save failed: %q", state.triggers.err)
	}
	clickPaintedHit(t, driver, hitRuleManagerToggle.At(0))
	if !state.triggers.rules[0].Enabled {
		t.Fatal("rule toggle did not enable")
	}
}

func TestTriggerImportExportSelectedRulesAndText(t *testing.T) {
	state, _, _, _ := triggerTestSession(t, `host=(\w+)`, "cd /tmp\nssh \\1", true)
	rule := *state.triggers.rules[0]
	rule.ID, rule.Name, rule.Pattern = "other", "Other", "other"
	if err := rule.Compile(); err != nil {
		t.Fatal(err)
	}
	if err := state.commitTriggerRules(append(state.savedTriggers(), &rule), []vault.Change{{Name: triggerSecretName(&rule), Value: "must not export"}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "selected.it2triggers")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.openRuleManager(ruleDeleteTrigger)
	state.ruleManager.selected[0] = true
	state.clickRuleManager(hitRuleManagerExport)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, skipped, err := trigger.ParseFile(data)
	if err != nil || skipped != 0 || len(entries) != 1 || strings.Contains(string(data), "must not export") {
		t.Fatalf("selected export = %s, %d, %v", data, skipped, err)
	}
	other := newTestState(t, freshOptions(t))
	other.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	other.openRuleManager(ruleDeleteTrigger)
	other.clickRuleManager(hitRuleManagerImport)
	if len(other.triggers.rules) != 1 {
		t.Fatalf("import created %d rules", len(other.triggers.rules))
	}
	imported := other.triggers.rules[0]
	if imported.ID == state.triggers.rules[0].ID || imported.Pattern != state.triggers.rules[0].Pattern || !imported.Instant {
		t.Fatalf("imported configuration = %+v", imported)
	}
	value, result := other.vaultSecret(triggerSecretName(imported))
	if result != vaultFound || value != "cd /tmp\nssh \\1" {
		t.Fatalf("imported text = %q, %v", value, result)
	}
}

func TestTriggerSmallDialogScrollsToEnable(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openTriggerDialog(nil)
	driver := modalEventDriverSize(t, state, 1000, 650)
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	before := state.triggers.fields[0].box.Rect().Y
	if err := driver.Scroll(gfx.ScrollEvent{X: 500, Y: 450, DeltaY: 500, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if state.triggers.fields[0].box.Rect().Y >= before {
		t.Fatal("trigger form did not scroll")
	}
	clickPaintedHit(t, driver, hitTriggerEnabled)
	if !state.triggers.enabled {
		t.Fatal("enable control could not be reached in small window")
	}
	clickPaintedHit(t, driver, hitTriggerCancel)
	if state.modal != modalNone {
		t.Fatal("cancel did not close the editor")
	}
}
