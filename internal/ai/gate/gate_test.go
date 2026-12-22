package gate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

type fakeBackend struct {
	execs, writes, removes, reads atomic.Int32
	lastCommand                   string
	sent                          []byte
}

type hostListBackend struct{ *fakeBackend }

func (hostListBackend) Hosts(context.Context) ([]HostInfo, error) {
	return []HostInfo{{ID: "saved-id", Title: "Saved", Address: "ops@host.invalid:22"}}, nil
}

// refreshingBackend counts the permission reads the gate asks for.
type refreshingBackend struct {
	*hostListBackend
	refreshes  atomic.Int32
	refreshErr error
}

func (b *refreshingBackend) RefreshPermissions(context.Context) error {
	b.refreshes.Add(1)
	return b.refreshErr
}

func TestAHostToolIsRefusedWhenPermissionsCannotBeRead(t *testing.T) {
	backend := &refreshingBackend{hostListBackend: &hostListBackend{&fakeBackend{}}, refreshErr: errors.New("database is busy")}
	result := (Gate{Backend: backend, Mode: ModeObserve}).Run(context.Background(), tools.NameListHosts, []byte(`{}`))
	if !result.IsError || !strings.Contains(result.Text, "database is busy") {
		t.Fatalf("a stale permission set was used: %+v", result)
	}
}

func TestAHostToolRefreshesPermissionsAndANoteToolDoesNot(t *testing.T) {
	ctx := context.Background()
	backend := &refreshingBackend{hostListBackend: &hostListBackend{&fakeBackend{}}}
	gate := Gate{Backend: backend, Mode: ModeObserve}
	if result := gate.Run(ctx, tools.NameListHosts, []byte(`{}`)); result.IsError {
		t.Fatalf("list_hosts = %+v", result)
	}
	if got := backend.refreshes.Load(); got != 1 {
		t.Fatalf("a host tool refreshed %d times, want 1", got)
	}
	// A note tool never touches a host, so it must not read the state.
	gate.Run(ctx, tools.NameNoteQuery, []byte(`{}`))
	if got := backend.refreshes.Load(); got != 1 {
		t.Fatalf("a note tool refreshed %d times, want 0 more", got-1)
	}
}

func TestListHostsRequiresAnAuthorizedListerAndClosedArguments(t *testing.T) {
	ctx := context.Background()
	backend := hostListBackend{&fakeBackend{}}
	readOnly := Gate{Backend: backend, Mode: ModeObserve}
	result := readOnly.Run(ctx, tools.NameListHosts, []byte(`{}`))
	if result.IsError || result.Text != `saved-id: Saved ops@host.invalid:22 group=""` {
		t.Fatalf("list_hosts = %+v", result)
	}
	for _, args := range []string{`{"session":"1"}`, `[]`} {
		if result := readOnly.Run(ctx, tools.NameListHosts, []byte(args)); !result.IsError {
			t.Fatalf("list_hosts accepted %s: %+v", args, result)
		}
	}
	if result := (Gate{Backend: &fakeBackend{}}).Run(ctx, tools.NameListHosts, []byte(`{}`)); !result.IsError {
		t.Fatalf("backend without a host catalog listed hosts: %+v", result)
	}
	if result := (Gate{Backend: backend, Target: &SessionInfo{ID: "1"}}).Run(ctx, tools.NameListHosts, []byte(`{}`)); !result.IsError {
		t.Fatalf("session-scoped request listed unrelated hosts: %+v", result)
	}
}

type groupedHostListBackend struct {
	*fakeBackend
	hosts []HostInfo
}

func (b groupedHostListBackend) Hosts(context.Context) ([]HostInfo, error) {
	return b.hosts, nil
}

func TestListHostsDisplaysAndFiltersByGroup(t *testing.T) {
	ctx := context.Background()
	backend := groupedHostListBackend{
		fakeBackend: &fakeBackend{},
		hosts: []HostInfo{
			{ID: "h1", Title: "Root", Address: "root@r.invalid:22", Group: ""},
			{ID: "h2", Title: "ProdTop", Address: "ops@p.invalid:22", Group: "prod"},
			{ID: "h3", Title: "ProdWeb", Address: "ops@w.invalid:22", Group: "prod/web"},
			{ID: "h4", Title: "ProdEU", Address: "ops@e.invalid:22", Group: "prod-eu"},
		},
	}
	g := Gate{Backend: backend, Mode: ModeObserve}

	all := g.Run(ctx, tools.NameListHosts, []byte(`{}`))
	wantAll := strings.Join([]string{
		`h1: Root root@r.invalid:22 group=""`,
		`h2: ProdTop ops@p.invalid:22 group="prod"`,
		`h3: ProdWeb ops@w.invalid:22 group="prod/web"`,
		`h4: ProdEU ops@e.invalid:22 group="prod-eu"`,
	}, "\n")
	if all.IsError || all.Text != wantAll {
		t.Fatalf("all = %+v, want %q", all, wantAll)
	}

	ungrouped := g.Run(ctx, tools.NameListHosts, []byte(`{"group":""}`))
	if ungrouped.IsError || ungrouped.Text != `h1: Root root@r.invalid:22 group=""` {
		t.Fatalf("ungrouped = %+v", ungrouped)
	}

	prod := g.Run(ctx, tools.NameListHosts, []byte(`{"group":"prod"}`))
	wantProd := strings.Join([]string{
		`h2: ProdTop ops@p.invalid:22 group="prod"`,
		`h3: ProdWeb ops@w.invalid:22 group="prod/web"`,
	}, "\n")
	if prod.IsError || prod.Text != wantProd {
		t.Fatalf("prod = %+v, want %q", prod, wantProd)
	}

	prodWeb := g.Run(ctx, tools.NameListHosts, []byte(`{"group":" prod / web "}`))
	if prodWeb.IsError || prodWeb.Text != `h3: ProdWeb ops@w.invalid:22 group="prod/web"` {
		t.Fatalf("prod/web = %+v", prodWeb)
	}

	missing := g.Run(ctx, tools.NameListHosts, []byte(`{"group":"staging"}`))
	if missing.IsError || missing.Text != `no hosts in group "staging" are open to agents` {
		t.Fatalf("missing group = %+v", missing)
	}

	emptyUngrouped := Gate{
		Backend: groupedHostListBackend{
			fakeBackend: &fakeBackend{},
			hosts:       []HostInfo{{ID: "h2", Title: "ProdTop", Address: "ops@p.invalid:22", Group: "prod"}},
		},
		Mode: ModeObserve,
	}.Run(ctx, tools.NameListHosts, []byte(`{"group":""}`))
	if emptyUngrouped.IsError || emptyUngrouped.Text != "no ungrouped hosts are open to agents" {
		t.Fatalf("empty ungrouped = %+v", emptyUngrouped)
	}

	emptyAll := Gate{
		Backend: groupedHostListBackend{fakeBackend: &fakeBackend{}},
		Mode:    ModeObserve,
	}.Run(ctx, tools.NameListHosts, []byte(`{}`))
	if emptyAll.IsError || emptyAll.Text != "no hosts are open to agents" {
		t.Fatalf("empty all = %+v", emptyAll)
	}
}

func (b *fakeBackend) Sessions(context.Context) ([]SessionInfo, error) {
	return []SessionInfo{{ID: "1", Title: "web", Address: "web:22", Active: true, Ready: true}}, nil
}
func (b *fakeBackend) ReadTerminal(context.Context, tools.TerminalReadArgs) (string, error) {
	return "screen", nil
}
func (b *fakeBackend) Exec(_ context.Context, a tools.TerminalExecArgs) (ExecResult, error) {
	b.execs.Add(1)
	b.lastCommand = a.Command
	return ExecResult{Output: "out", ExitCode: 3}, nil
}
func (b *fakeBackend) Send(_ context.Context, a tools.TerminalSendArgs) (int, error) {
	b.sent = a.SendBytes()
	return len(b.sent), nil
}
func (b *fakeBackend) JobStart(_ context.Context, a tools.TerminalStartArgs) (JobStatus, error) {
	b.execs.Add(1)
	b.lastCommand = a.Command
	return JobStatus{ID: "w1:job", Session: a.Session, State: JobRunning, Terminal: TerminalBusy}, nil
}
func (b *fakeBackend) JobPoll(_ context.Context, a tools.TerminalPollArgs) (JobStatus, error) {
	return JobStatus{ID: a.JobID, State: JobCompleted, ExitCode: 4, Terminal: TerminalReady, Data: "a\nb", Start: 2, Next: 5, Total: 5}, nil
}
func (b *fakeBackend) JobStop(_ context.Context, a tools.TerminalStopArgs) (JobStatus, error) {
	return JobStatus{ID: a.JobID, State: JobCancelled, Terminal: TerminalUnconfirmed, Interrupted: true}, nil
}
func (b *fakeBackend) ListDir(context.Context, tools.SFTPListArgs) ([]FileEntry, error) {
	return []FileEntry{{Name: "a", Size: 1}, {Name: "d", Dir: true}}, nil
}
func (b *fakeBackend) ReadFile(context.Context, tools.SFTPReadArgs) (string, bool, error) {
	b.reads.Add(1)
	return "data", false, nil
}
func (b *fakeBackend) WriteFile(context.Context, tools.SFTPWriteArgs) error {
	b.writes.Add(1)
	return nil
}
func (b *fakeBackend) Remove(context.Context, tools.SFTPRemoveArgs) error {
	b.removes.Add(1)
	return nil
}

func yes(typed string) Approver {
	return func(_ context.Context, r Request) (bool, string, error) { return true, typed, nil }
}

func TestLowRiskRunsWithoutAskingAndOthersAsk(t *testing.T) {
	backend := &fakeBackend{}
	asked := 0
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Approver: func(_ context.Context, r Request) (bool, string, error) {
		asked++
		return true, "", nil
	}}
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"ls -la"}`)); res.IsError || !strings.Contains(res.Text, "[exit status 3]") || asked != 0 {
		t.Fatalf("ls: %+v asked %d", res, asked)
	}
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"mkdir /tmp/x"}`)); res.IsError || asked != 1 || backend.execs.Load() != 2 {
		t.Fatalf("mkdir: %+v asked %d", res, asked)
	}
}

// A scope changed while the gate is in use decides the calls after it, both
// ways, and never lets a critical action run without the word.
func TestScopeChangeAppliesToTheNextCall(t *testing.T) {
	backend := &fakeBackend{}
	asked := 0
	scope := NewScope(risk.Low)
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Scope: scope, Approver: func(context.Context, Request) (bool, string, error) {
		asked++
		return false, "", nil
	}}
	run := func(command string) Result {
		return g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"`+command+`"}`))
	}
	if res := run("mkdir /tmp/x"); !res.Denied || asked != 1 {
		t.Fatalf("medium under a low scope: %+v asked %d", res, asked)
	}
	scope.Set(risk.Medium)
	if res := run("mkdir /tmp/x"); res.IsError || asked != 1 || backend.execs.Load() != 1 {
		t.Fatalf("medium after raising the scope: %+v asked %d", res, asked)
	}
	scope.Set(risk.Low)
	if res := run("mkdir /tmp/x"); !res.Denied || asked != 2 || backend.execs.Load() != 1 {
		t.Fatalf("medium after lowering the scope: %+v asked %d", res, asked)
	}
	scope.Set(risk.High)
	if res := run("rm -rf /"); !res.Denied || asked != 3 || backend.execs.Load() != 1 {
		t.Fatalf("critical under a high scope: %+v asked %d", res, asked)
	}
}

func TestDeclinedActionNeverReachesTheBackend(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Approver: func(context.Context, Request) (bool, string, error) { return false, "", nil }}
	for name, raw := range map[string]string{
		tools.NameTerminalExec: `{"command":"rm -rf build"}`,
		tools.NameSFTPWrite:    `{"path":"/etc/x","content":"c"}`,
		tools.NameSFTPRemove:   `{"path":"/tmp/x"}`,
	} {
		res := g.Run(context.Background(), name, []byte(raw))
		if !res.Denied || !res.IsError {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if backend.execs.Load()+backend.writes.Load()+backend.removes.Load() != 0 {
		t.Fatal("a declined action ran")
	}
}

func TestCriticalNeedsTheConfirmationWord(t *testing.T) {
	backend := &fakeBackend{}
	var seen Request
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.High}, Approver: func(_ context.Context, r Request) (bool, string, error) {
		seen = r
		return true, "nope", nil
	}}
	res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"rm -rf /"}`))
	if !seen.NeedsText || seen.Confirm != ConfirmWord || !res.Denied || backend.execs.Load() != 0 {
		t.Fatalf("wrong text accepted: %+v %+v", res, seen)
	}
	g.Approver = yes(ConfirmWord)
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"rm -rf /"}`)); res.IsError || backend.execs.Load() != 1 {
		t.Fatalf("right text refused: %+v", res)
	}
}

func TestObserverModeRefusesEverythingButReads(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Mode: ModeObserve, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.High}, Approver: yes("")}
	for _, call := range []struct{ name, raw string }{
		{tools.NameTerminalExec, `{"command":"ls"}`},
		{tools.NameSFTPWrite, `{"path":"/tmp/a","content":"x"}`},
		{tools.NameSFTPRemove, `{"path":"/tmp/a"}`},
	} {
		if res := g.Run(context.Background(), call.name, []byte(call.raw)); !res.Denied {
			t.Errorf("%s was not refused: %+v", call.name, res)
		}
	}
	if res := g.Run(context.Background(), tools.NameListSessions, nil); res.IsError || !strings.Contains(res.Text, "web") {
		t.Fatalf("list: %+v", res)
	}
	if res := g.Run(context.Background(), tools.NameTerminalRead, []byte(`{}`)); res.IsError {
		t.Fatalf("read: %+v", res)
	}
}

func TestWithoutAnApproverNothingRiskyRuns(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}}
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"touch x"}`)); !res.Denied || backend.execs.Load() != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestAllowAllRunsEveryRiskAndFileOperationWithoutApproval(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Mode: ModeAllowAll, Approver: func(context.Context, Request) (bool, string, error) {
		t.Error("allow-all asked for approval")
		return false, "", nil
	}}
	for _, call := range []struct{ name, raw string }{
		{tools.NameTerminalExec, `{"command":"ls"}`},
		{tools.NameTerminalExec, `{"command":"touch /tmp/test"}`},
		{tools.NameTerminalExec, `{"command":"rm /tmp/test"}`},
		{tools.NameTerminalExec, `{"command":"rm -rf /"}`},
		{tools.NameSFTPRead, `{"path":"/etc/shadow"}`},
		{tools.NameSFTPWrite, `{"path":"/etc/test","content":"x","overwrite":true}`},
		{tools.NameSFTPRemove, `{"path":"/etc/test"}`},
	} {
		if res := g.Run(context.Background(), call.name, []byte(call.raw)); res.IsError || res.Denied {
			t.Errorf("%s %s: %+v", call.name, call.raw, res)
		}
	}
	if backend.execs.Load() != 4 || backend.reads.Load() != 1 || backend.writes.Load() != 1 || backend.removes.Load() != 1 {
		t.Fatal("allowed operations did not reach the fake backend")
	}
	// Opting out of approval does not opt out of argument validation.
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{}`)); !res.IsError || backend.execs.Load() != 4 {
		t.Fatalf("invalid command reached the backend: %+v", res)
	}
}

func TestAllowAllPreservesHardPolicyBlocks(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Mode: ModeAllowAll, Policy: risk.Policy{BlockCritical: true}, Approver: yes(ConfirmWord)}
	res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"rm -rf /"}`))
	if !res.Denied || !strings.Contains(res.Text, "blocked by policy") || backend.execs.Load() != 0 {
		t.Fatalf("full access bypassed the hard block: %+v", res)
	}
}

func TestAllowAllExplicitlyAuthorizesCrossConnectionAndBatchActions(t *testing.T) {
	backend := &fleetBackend{}
	g := Gate{Backend: backend, Mode: ModeAllowAll, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Target: &SessionInfo{ID: "w1:1"}, References: []SessionInfo{{ID: "w1:2"}}, Approver: func(context.Context, Request) (bool, string, error) {
		t.Error("full access asked for cross-connection approval")
		return false, "", nil
	}}
	for _, call := range []struct{ name, raw string }{
		{tools.NameTerminalExec, `{"session":"w1:2","command":"ls"}`},
		{tools.NameTerminalExecMany, `{"sessions":["w1:1","w1:2"],"command":"ls"}`},
	} {
		if res := g.Run(context.Background(), call.name, []byte(call.raw)); res.IsError || res.Denied {
			t.Fatalf("explicit full access rejected %s: %+v", call.name, res)
		}
	}
	if backend.ran["w1:1"] != "ls" || backend.ran["w1:2"] != "ls" {
		t.Fatal("authorized cross-connection operations did not run")
	}
	g.Policy.BlockCritical = true
	if res := g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:2"],"command":"rm -rf /"}`)); !res.Denied || backend.ran["w1:1"] != "ls" || backend.ran["w1:2"] != "ls" {
		t.Fatalf("a blocked batch reached a backend: %+v", res)
	}
}

func TestBadArgumentsAndUnknownToolsAreErrorsNotPanics(t *testing.T) {
	g := Gate{Backend: &fakeBackend{}, Policy: risk.Policy{Enabled: true}}
	for _, call := range []struct{ name, raw string }{
		{"nope", `{}`},
		{tools.NameTerminalExec, `{}`},
		{tools.NameTerminalExec, `{"command":"ls","extra":1}`},
		{tools.NameSFTPRead, `not json`},
	} {
		if res := g.Run(context.Background(), call.name, []byte(call.raw)); !res.IsError {
			t.Errorf("%s %s: %+v", call.name, call.raw, res)
		}
	}
}

func TestSensitiveReadAsksAndPlainReadDoesNot(t *testing.T) {
	backend := &fakeBackend{}
	asked := 0
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Approver: func(context.Context, Request) (bool, string, error) { asked++; return false, "", nil }}
	if res := g.Run(context.Background(), tools.NameSFTPRead, []byte(`{"path":"/var/log/syslog"}`)); res.IsError || asked != 0 {
		t.Fatalf("plain: %+v", res)
	}
	if res := g.Run(context.Background(), tools.NameSFTPRead, []byte(`{"path":"/etc/shadow"}`)); !res.Denied || asked != 1 {
		t.Fatalf("shadow: %+v asked %d", res, asked)
	}
}

func TestApproverErrorDeniesAndContextEndsApproval(t *testing.T) {
	backend := &fakeBackend{}
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Approver: func(context.Context, Request) (bool, string, error) {
		return false, "", errors.New("window closed")
	}}
	if res := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"touch x"}`)); !res.Denied || !strings.Contains(res.Text, "window closed") {
		t.Fatalf("%+v", res)
	}
}

// fleetBackend has several sessions; one of them has no shell and one fails.
type fleetBackend struct {
	fakeBackend
	mu    sync.Mutex
	ran   map[string]string
	notOK map[string]bool
}

func (b *fleetBackend) Sessions(context.Context) ([]SessionInfo, error) {
	return []SessionInfo{
		{ID: "w1:1", Title: "web", Ready: true}, {ID: "w1:2", Title: "db", Ready: true},
		{ID: "w1:3", Title: "idle", Ready: false}, {ID: "w1:4", Title: "broken", Ready: true},
	}, nil
}

func (b *fleetBackend) Exec(_ context.Context, a tools.TerminalExecArgs) (ExecResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ran == nil {
		b.ran = map[string]string{}
	}
	b.ran[a.Session] = a.Command
	if b.notOK[a.Session] {
		return ExecResult{}, errors.New("connection lost")
	}
	return ExecResult{Output: "output of " + a.Session}, nil
}

func TestABatchIsApprovedOnceWithEveryTargetNamedAndRunsOnEach(t *testing.T) {
	backend := &fleetBackend{}
	var requests []Request
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Approver: func(_ context.Context, r Request) (bool, string, error) {
		requests = append(requests, r)
		return true, "", nil
	}}
	// "uptime" alone is low risk and would run unasked on one host.
	res := g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:2"],"command":"uptime"}`))
	if res.IsError || len(requests) != 1 {
		t.Fatalf("%+v, asked %d times", res, len(requests))
	}
	if !strings.Contains(requests[0].Summary, "web") || !strings.Contains(requests[0].Summary, "db") || !strings.Contains(requests[0].Summary, "uptime") {
		t.Errorf("the question does not name the targets and the command: %q", requests[0].Summary)
	}
	if backend.ran["w1:1"] != "uptime" || backend.ran["w1:2"] != "uptime" {
		t.Errorf("ran %v", backend.ran)
	}
	for _, want := range []string{"== w1:1 (web) ==", "output of w1:1", "== w1:2 (db) ==", "output of w1:2"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("the result lacks %q:\n%s", want, res.Text)
		}
	}
	if strings.Index(res.Text, "w1:1") > strings.Index(res.Text, "w1:2") {
		t.Error("the results are not in the order the sessions were given")
	}
}

func TestADeclinedBatchRunsNowhereAndABadTargetStopsItBeforeTheQuestion(t *testing.T) {
	backend := &fleetBackend{}
	asked := 0
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Approver: func(context.Context, Request) (bool, string, error) {
		asked++
		return false, "", nil
	}}
	if res := g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:2"],"command":"uptime"}`)); !res.Denied || len(backend.ran) != 0 {
		t.Fatalf("declined: %+v, ran %v", res, backend.ran)
	}
	asked = 0
	for name, sessions := range map[string]string{"no shell": `["w1:1","w1:3"]`, "unknown": `["w1:1","w9:9"]`} {
		res := g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":`+sessions+`,"command":"uptime"}`))
		if !res.IsError || asked != 0 || len(backend.ran) != 0 || !strings.Contains(res.Text, "nothing was run") {
			t.Errorf("%s: %+v asked %d ran %v", name, res, asked, backend.ran)
		}
	}
}

func TestOneHostFailingDoesNotHideTheOthersAndACriticalBatchNeedsTheWord(t *testing.T) {
	backend := &fleetBackend{notOK: map[string]bool{"w1:4": true}}
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Approver: yes("")}
	res := g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:4"],"command":"uptime"}`))
	if res.IsError || !strings.Contains(res.Text, "output of w1:1") || !strings.Contains(res.Text, "[error: connection lost]") {
		t.Fatalf("a partial failure: %+v", res)
	}
	var request Request
	g.Approver = func(_ context.Context, r Request) (bool, string, error) { request = r; return false, "", nil }
	g.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:2"],"command":"rm -rf /"}`))
	if !request.NeedsText || request.Confirm != ConfirmWord {
		t.Errorf("a destructive command on several hosts must need the confirmation word: %+v", request)
	}
	observer := Gate{Backend: backend, Mode: ModeObserve}
	if res := observer.Run(context.Background(), tools.NameTerminalExecMany, []byte(`{"sessions":["w1:1","w1:2"],"command":"uptime"}`)); !res.Denied {
		t.Errorf("a read-only connection ran a batch: %+v", res)
	}
}

func TestJobToolsNeedAClientSessionAndAskLikeExec(t *testing.T) {
	backend := &fakeBackend{}
	asked := 0
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Approver: func(context.Context, Request) (bool, string, error) {
		asked++
		return false, "", nil
	}}
	for _, call := range []struct{ tool, args string }{
		{tools.NameTerminalStart, `{"command":"ls"}`}, {tools.NameTerminalPoll, `{"job_id":"w1:job"}`}, {tools.NameTerminalStop, `{"job_id":"w1:job"}`},
	} {
		if res := g.Run(context.Background(), call.tool, []byte(call.args)); !res.IsError {
			t.Errorf("%s ran without an MCP client session: %+v", call.tool, res)
		}
	}
	ctx := WithOutputOwner(context.Background(), "client")
	if res := g.Run(ctx, tools.NameTerminalStart, []byte(`{"command":"rm -rf /srv/app"}`)); !res.Denied || backend.execs.Load() != 0 || asked != 1 {
		t.Fatalf("a risky background command skipped approval: %+v asked %d", res, asked)
	}
	if res := g.Run(ctx, tools.NameTerminalStart, []byte(`{"command":"ls"}`)); res.IsError || !strings.Contains(string(res.Structured), `"state":"running"`) || backend.execs.Load() != 1 {
		t.Fatalf("a low-risk start: %+v", res)
	}
	g.Mode = ModeObserve
	if res := g.Run(ctx, tools.NameTerminalStart, []byte(`{"command":"ls"}`)); !res.Denied {
		t.Fatal("observe mode started a job")
	}
	if res := g.Run(ctx, tools.NameTerminalStop, []byte(`{"job_id":"w1:job"}`)); !res.Denied {
		t.Fatal("observe mode stopped a job")
	}
	poll := g.Run(ctx, tools.NameTerminalPoll, []byte(`{"job_id":"w1:job","offset":0}`))
	if poll.IsError || !strings.Contains(poll.Text, "exit status 4") || !strings.Contains(string(poll.Structured), `"skipped_bytes":2`) || !strings.Contains(string(poll.Structured), `"next_offset":5`) {
		t.Fatalf("poll: %+v", poll)
	}
}

// Raw input skips the prompt check terminal_exec relies on, so the gate never
// runs it below medium risk and shows the bytes with control characters
// escaped, where an invisible Enter or Ctrl-C would otherwise be approved.
func TestTerminalSendAsksWithTheRawInputEscaped(t *testing.T) {
	backend := &fakeBackend{}
	var seen Request
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Approver: func(_ context.Context, r Request) (bool, string, error) {
		seen = r
		return true, "", nil
	}}
	res := g.Run(context.Background(), tools.NameTerminalSend, []byte(`{"data":"\u0003"}`))
	if res.IsError || string(backend.sent) != "\x03" || !strings.Contains(res.Text, "sent 1 bytes") {
		t.Fatalf("send = %+v, sent %q", res, backend.sent)
	}
	if seen.Summary != `"\x03"` || seen.Kind != tools.Exec || !strings.Contains(joinReasons(seen.Assessment), "raw input") {
		t.Fatalf("approval = %+v", seen)
	}
	if res := (Gate{Backend: backend, Mode: ModeObserve}).Run(context.Background(), tools.NameTerminalSend, []byte(`{"enter":true}`)); !res.Denied {
		t.Fatalf("read-only mode sent raw input: %+v", res)
	}
}

func TestTerminalSendPreservesCommandBoundariesAndEditingRisk(t *testing.T) {
	attacks := []struct {
		name string
		raw  string
	}{
		{"newline", `{"data":"echo ok\nrm -rf /\n"}`},
		{"carriage return", `{"data":"echo ok\rrm -rf /\r"}`},
		{"comment with CR", `{"data":"# ok\rrm -rf /\r"}`},
		{"ctrl-u kill line", `{"data":"echo \u0015rm -rf /\r"}`},
		{"ctrl-w kill word", `{"data":"echo \u0017rm -rf /\r"}`},
		{"ctrl-c cancel", `{"data":"echo \u0003rm -rf /\r"}`},
		{"backspace erase", `{"data":"echo \u0008\u0008\u0008\u0008\u0008rm -rf /\r"}`},
		{"del intra-token", `{"data":"rmx\u007f -rf /\r"}`},
		{"bel intra-token", `{"data":"r\u0007m -rf /\r"}`},
		{"bracketed paste", `{"data":"\u001b[200~rm -rf /\u001b[201~\r"}`},
		{"csi clear line", `{"data":"echo \u001b[2Krm -rf /\r"}`},
		{"ctrl-a insert at start", `{"data":"m -rf /\u0001r\r"}`},
		{"ctrl-b move back and insert", `{"data":"m -rf /\u0002\u0002\u0002\u0002\u0002\u0002\u0002r\r"}`},
		{"ctrl-a ctrl-f ctrl-t transpose", `{"data":"mr -rf /\u0001\u0006\u0014\r"}`},
		{"ctrl-t transpose at eol", `{"data":"mr\u0014 -rf /\r"}`},
		{"ctrl-k kill and ctrl-y yank", `{"data":"rm -rf /\u0001\u000b\u0019\r"}`},
		{"ctrl-a ctrl-e append", `{"data":"rm -rf \u0001\u0005/\r"}`},
		{"ansi home insert", `{"data":"m -rf /\u001b[Hr\r"}`},
		{"ansi csi repeat left insert", `{"data":"m -rf /\u001b[7Dr\r"}`},
		{"ansi delete char", `{"data":"rxm -rf /\u0001\u0006\u001b[3~\r"}`},
	}
	for _, tc := range attacks {
		t.Run(tc.name, func(t *testing.T) {
			backend := &fakeBackend{}
			var seen Request
			g := Gate{
				Backend: backend,
				Policy:  risk.Policy{Enabled: true, AutoUpTo: risk.High},
				Approver: func(_ context.Context, r Request) (bool, string, error) {
					seen = r
					return true, "", nil // missing CONFIRM word must deny critical
				},
			}
			res := g.Run(context.Background(), tools.NameTerminalSend, []byte(tc.raw))
			if !res.Denied || !seen.NeedsText || seen.Assessment.Level != risk.Critical || backend.sent != nil {
				t.Fatalf("%s: res=%+v seen=%+v sent=%q", tc.name, res, seen, backend.sent)
			}
		})
	}

	// Unmodelled control bytes or Meta editing chords combined with printable
	// text must not downgrade below High.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"ctrl-r with text", `{"data":"echo ok\u0012\r"}`},
		{"alt-b backward word", `{"data":"m -rf /\u001bbr\r"}`},
	} {
		t.Run("unmodelled_"+tc.name, func(t *testing.T) {
			backend := &fakeBackend{}
			var seen Request
			g := Gate{
				Backend: backend,
				Policy:  risk.Policy{Enabled: true, AutoUpTo: risk.Medium},
				Approver: func(_ context.Context, r Request) (bool, string, error) {
					seen = r
					return false, "", nil
				},
			}
			res := g.Run(context.Background(), tools.NameTerminalSend, []byte(tc.raw))
			if !res.Denied || seen.Assessment.Level < risk.High || backend.sent != nil {
				t.Fatalf("%s: res=%+v seen=%+v", tc.name, res, seen)
			}
		})
	}

	// Legitimate interactive control keys and short prompt answers must remain
	// Medium (run automatically under AutoUpTo: Medium, never escalated to High).
	benign := []struct {
		name string
		raw  string
	}{
		{"ctrl-c", `{"data":"\u0003"}`},
		{"ctrl-z", `{"data":"\u001a"}`},
		{"ctrl-l", `{"data":"\u000c"}`},
		{"enter", `{"enter":true}`},
		{"up arrow csi", `{"data":"\u001b[A"}`},
		{"up arrow ss3", `{"data":"\u001bOA"}`},
		{"confirm y", `{"data":"y","enter":true}`},
		{"vim quit", `{"data":"\u001b:q!\r"}`},
	}
	for _, tc := range benign {
		t.Run("benign_"+tc.name, func(t *testing.T) {
			backend := &fakeBackend{}
			asked := 0
			g := Gate{
				Backend: backend,
				Policy:  risk.Policy{Enabled: true, AutoUpTo: risk.Medium},
				Approver: func(context.Context, Request) (bool, string, error) {
					asked++
					return true, "", nil
				},
			}
			res := g.Run(context.Background(), tools.NameTerminalSend, []byte(tc.raw))
			if res.IsError || res.Denied || asked != 0 {
				t.Fatalf("%s: res=%+v asked=%d", tc.name, res, asked)
			}
		})
	}
}

func TestTerminalExecBlocksCRAndControlObfuscation(t *testing.T) {
	for _, raw := range []string{
		`{"command":"echo ok\rrm -rf /"}`,
		`{"command":"# ok\rrm -rf /"}`,
		`{"command":"r\u0007m -rf /"}`,
	} {
		backend := &fakeBackend{}
		var seen Request
		g := Gate{
			Backend: backend,
			Policy:  risk.Policy{Enabled: true, AutoUpTo: risk.Low},
			Approver: func(_ context.Context, r Request) (bool, string, error) {
				seen = r
				return false, "", nil
			},
		}
		res := g.Run(context.Background(), tools.NameTerminalExec, []byte(raw))
		if !res.Denied || !seen.NeedsText || seen.Assessment.Level != risk.Critical || backend.execs.Load() != 0 {
			t.Fatalf("%s: res=%+v seen=%+v execs=%d", raw, res, seen, backend.execs.Load())
		}
	}
}
