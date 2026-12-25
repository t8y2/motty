package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// turn scripts one model response.
type turn struct {
	events []llm.Event
	block  bool  // after events, wait for ctx cancellation
	err    error // Stream itself fails
}

func text(s string) llm.Event { return llm.Event{Kind: llm.EventText, Text: s} }
func done(in, out int) llm.Event {
	return llm.Event{Kind: llm.EventDone, Usage: llm.Usage{InputTokens: in, OutputTokens: out}}
}
func call(id, name, args string) llm.Event {
	return llm.Event{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{ID: id, Name: name, Arguments: args}}
}
func think(s string) llm.Event {
	return llm.Event{Kind: llm.EventThinking, Thinking: &llm.ThinkingBlock{Text: s}}
}

type fakeProvider struct {
	mu    sync.Mutex
	turns []turn
	reqs  []llm.Request
}

// Models returns an empty model list for this test provider.
func (p *fakeProvider) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }
func (p *fakeProvider) Stream(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
	p.mu.Lock()
	req.Messages = append([]llm.Message(nil), req.Messages...)
	p.reqs = append(p.reqs, req)
	if len(p.turns) == 0 {
		p.mu.Unlock()
		return nil, errors.New("script exhausted")
	}
	t := p.turns[0]
	p.turns = p.turns[1:]
	p.mu.Unlock()
	if t.err != nil {
		return nil, t.err
	}
	ch := make(chan llm.Event)
	go func() {
		defer close(ch)
		for _, ev := range t.events {
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
		if t.block {
			<-ctx.Done()
		}
	}()
	return ch, nil
}

type fakeBackend struct {
	mu       sync.Mutex
	execs    []string
	out      string
	blockCtx bool
}

func (b *fakeBackend) Sessions(context.Context) ([]gate.SessionInfo, error) {
	return []gate.SessionInfo{{ID: "1", Title: "web", Ready: true}}, nil
}
func (b *fakeBackend) ReadTerminal(context.Context, tools.TerminalReadArgs) (string, error) {
	return "screen", nil
}
func (b *fakeBackend) Exec(ctx context.Context, a tools.TerminalExecArgs) (gate.ExecResult, error) {
	b.mu.Lock()
	b.execs = append(b.execs, a.Command)
	b.mu.Unlock()
	if b.blockCtx {
		<-ctx.Done()
		return gate.ExecResult{}, ctx.Err()
	}
	out := b.out
	if out == "" {
		out = "out:" + a.Command
	}
	return gate.ExecResult{Output: out}, nil
}
func (b *fakeBackend) Send(context.Context, tools.TerminalSendArgs) (int, error) {
	return 0, errors.New("not used")
}
func (b *fakeBackend) JobStart(context.Context, tools.TerminalStartArgs) (gate.JobStatus, error) {
	return gate.JobStatus{}, errors.New("not used")
}
func (b *fakeBackend) JobPoll(context.Context, tools.TerminalPollArgs) (gate.JobStatus, error) {
	return gate.JobStatus{}, errors.New("not used")
}
func (b *fakeBackend) JobStop(context.Context, tools.TerminalStopArgs) (gate.JobStatus, error) {
	return gate.JobStatus{}, errors.New("not used")
}
func (b *fakeBackend) ListDir(context.Context, tools.SFTPListArgs) ([]gate.FileEntry, error) {
	return nil, nil
}
func (b *fakeBackend) ReadFile(context.Context, tools.SFTPReadArgs) (string, bool, error) {
	return "", false, nil
}
func (b *fakeBackend) WriteFile(context.Context, tools.SFTPWriteArgs) error { return nil }
func (b *fakeBackend) Remove(context.Context, tools.SFTPRemoveArgs) error   { return nil }

func newCfg(p *fakeProvider, b *fakeBackend, approve bool) Config {
	return Config{
		Provider: p, Model: "m", System: "sys", Mode: ModeAgent,
		Gate: gate.Gate{Backend: b, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low},
			Approver: func(context.Context, gate.Request) (bool, string, error) { return approve, "", nil }},
	}
}

func collect() (*[]Event, func(Event)) {
	var evs []Event
	return &evs, func(e Event) { evs = append(evs, e) }
}

func kinds(evs []Event) []EventKind {
	var k []EventKind
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return k
}

const lsArgs = `{"command":"ls"}`

func TestPlainAnswer(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("he"), text("llo"), done(3, 2)}}}}
	evs, emit := collect()
	hist := []llm.Message{{Role: llm.RoleUser, Text: "old"}, {Role: llm.RoleAssistant, Text: "older"}}
	got, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), hist, "hi", emit)
	if err != nil {
		t.Fatal(err)
	}
	want := []llm.Message{{Role: llm.RoleUser, Text: "hi"}, {Role: llm.RoleAssistant, Text: "hello"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if len(hist) != 2 {
		t.Fatal("history mutated")
	}
	last := (*evs)[len(*evs)-1]
	if last.Kind != EventDone || last.Usage != (llm.Usage{InputTokens: 3, OutputTokens: 2}) {
		t.Fatalf("last %+v", last)
	}
	if !reflect.DeepEqual(kinds(*evs), []EventKind{EventText, EventText, EventDone}) {
		t.Fatalf("kinds %v", kinds(*evs))
	}
	if len(p.reqs[0].Messages) != 3 || len(p.reqs[0].Tools) == 0 {
		t.Fatalf("req %+v", p.reqs[0])
	}
}

func TestToolEventsCarryReportedUsageBeforeTheNextModelTurn(t *testing.T) {
	provider := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("tool", tools.NameTerminalExec, lsArgs), done(40, 6)}},
		{events: []llm.Event{text("finished"), done(20, 4)}},
	}}
	events, emit := collect()
	_, err := Run(context.Background(), newCfg(provider, &fakeBackend{}, true), nil, "inspect", emit)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range *events {
		if event.Kind != EventToolStart && event.Kind != EventToolDone {
			continue
		}
		count++
		if event.Usage != (llm.Usage{InputTokens: 40, OutputTokens: 6}) {
			t.Fatalf("tool event %v lost reported usage: %+v", event.Kind, event.Usage)
		}
	}
	if count != 2 {
		t.Fatalf("tool events = %d, want 2", count)
	}
}

func TestToolThenAnswerShape(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{{Kind: llm.EventReasoning, Text: "think"}, text("checking"), call("c1", tools.NameTerminalExec, lsArgs), done(10, 1)}},
		{events: []llm.Event{text("all good"), done(20, 4)}},
	}}
	evs, emit := collect()
	got, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "go", emit)
	if err != nil {
		t.Fatal(err)
	}
	calls := []llm.ToolCall{{ID: "c1", Name: tools.NameTerminalExec, Arguments: lsArgs}}
	if len(got) != 4 || got[0].Role != llm.RoleUser || got[1].Role != llm.RoleAssistant ||
		!reflect.DeepEqual(got[1].ToolCalls, calls) || got[1].Text != "checking" ||
		got[2].Role != llm.RoleTool || got[2].ToolCallID != "c1" || !strings.Contains(got[2].Text, "out:ls") ||
		got[3].Role != llm.RoleAssistant || got[3].Text != "all good" || len(got[3].ToolCalls) != 0 {
		t.Fatalf("shape %+v", got)
	}
	for _, m := range got {
		if strings.Contains(m.Text, "think") {
			t.Fatal("reasoning leaked into history")
		}
	}
	if !reflect.DeepEqual(kinds(*evs), []EventKind{EventReasoning, EventText, EventToolStart, EventToolDone, EventText, EventDone}) {
		t.Fatalf("kinds %v", kinds(*evs))
	}
	if (*evs)[2].Step != 1 || (*evs)[4].Step != 2 {
		t.Fatalf("steps %+v", *evs)
	}
	if u := (*evs)[5].Usage; u.InputTokens != 30 || u.OutputTokens != 5 {
		t.Fatalf("usage %+v", u)
	}
	// The second request carries the tool exchange.
	if n := len(p.reqs[1].Messages); n != 3 {
		t.Fatalf("second request has %d messages", n)
	}
}

func TestParallelCallsRunInOrder(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("a", tools.NameTerminalExec, `{"command":"ls one"}`), call("b", tools.NameTerminalExec, `{"command":"ls two"}`), call("c", tools.NameTerminalExec, `{"command":"ls three"}`), done(0, 0)}},
		{events: []llm.Event{text("ok"), done(0, 0)}},
	}}
	b := &fakeBackend{}
	got, err := Run(context.Background(), newCfg(p, b, true), nil, "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.execs, []string{"ls one", "ls two", "ls three"}) {
		t.Fatalf("execs %v", b.execs)
	}
	if got[2].ToolCallID != "a" || got[3].ToolCallID != "b" || got[4].ToolCallID != "c" {
		t.Fatalf("result order %+v", got)
	}
}

func TestDeniedThenAdapts(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c1", tools.NameTerminalExec, `{"command":"rm -rf /tmp/x"}`), done(0, 0)}},
		{events: []llm.Event{text("understood"), done(0, 0)}},
	}}
	b := &fakeBackend{}
	evs, emit := collect()
	got, err := Run(context.Background(), newCfg(p, b, false), nil, "x", emit)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.execs) != 0 {
		t.Fatal("denied command ran")
	}
	var d Event
	for _, e := range *evs {
		if e.Kind == EventToolDone {
			d = e
		}
	}
	if !d.Result.Denied || !d.Result.IsError {
		t.Fatalf("done %+v", d)
	}
	if got[2].Role != llm.RoleTool || !strings.HasPrefix(got[2].Text, "Error: ") || got[3].Text != "understood" {
		t.Fatalf("msgs %+v", got)
	}
}

func TestUnknownTool(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("", "nope", ""), call("", "", "{}"), done(0, 0)}},
		{events: []llm.Event{text("sorry"), done(0, 0)}},
	}}
	evs, emit := collect()
	got, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "x", emit)
	if err != nil {
		t.Fatal(err)
	}
	if got[1].ToolCalls[0].ID != "call_1" || got[1].ToolCalls[1].ID != "call_2" || got[1].ToolCalls[1].Name == "" || got[1].ToolCalls[0].Arguments != "{}" {
		t.Fatalf("calls %+v", got[1].ToolCalls)
	}
	if got[2].ToolCallID != "call_1" || !strings.Contains(got[2].Text, "unknown tool nope") || got[3].ToolCallID != "call_2" {
		t.Fatalf("results %+v", got)
	}
	starts := 0
	for _, e := range *evs {
		if e.Kind == EventToolStart {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("starts %d", starts)
	}
}

func TestToolNotOfferedIsUnknown(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}},
		{events: []llm.Event{text("k"), done(0, 0)}},
	}}
	b := &fakeBackend{}
	cfg := newCfg(p, b, true)
	cfg.Tools = []tools.Spec{mustSpec(t, tools.NameListSessions)}
	got, err := Run(context.Background(), cfg, nil, "x", nil)
	if err != nil || len(b.execs) != 0 || !strings.Contains(got[2].Text, "unknown tool") {
		t.Fatalf("%v %v %+v", err, b.execs, got)
	}
	if len(p.reqs[0].Tools) != 1 {
		t.Fatalf("offered %d", len(p.reqs[0].Tools))
	}
}

func mustSpec(t *testing.T, n string) tools.Spec {
	s, ok := tools.Lookup(n)
	if !ok {
		t.Fatal(n)
	}
	return s
}

func TestStepLimitSummarises(t *testing.T) {
	var turns []turn
	for i := 0; i < 2; i++ {
		turns = append(turns, turn{events: []llm.Event{call("", tools.NameTerminalExec, `{"command":"ls `+string(rune('a'+i))+`"}`), done(1, 1)}})
	}
	turns = append(turns, turn{events: []llm.Event{text("summary"), call("zz", tools.NameTerminalExec, lsArgs), done(1, 1)}})
	p := &fakeProvider{turns: turns}
	b := &fakeBackend{}
	cfg := newCfg(p, b, true)
	cfg.MaxSteps = 2
	evs, emit := collect()
	got, err := Run(context.Background(), cfg, nil, "x", emit)
	if err != nil {
		t.Fatal(err)
	}
	last := got[len(got)-1]
	if last.Role != llm.RoleAssistant || last.Text != "summary" || len(last.ToolCalls) != 0 {
		t.Fatalf("last %+v", last)
	}
	if len(p.reqs) != 3 || len(p.reqs[2].Tools) != 0 || !strings.Contains(p.reqs[2].System, "step limit") || strings.Contains(p.reqs[0].System, "step limit") {
		t.Fatalf("reqs %+v", p.reqs)
	}
	if len(b.execs) != 2 {
		t.Fatalf("execs %v", b.execs)
	}
	if e := (*evs)[len(*evs)-1]; e.Kind != EventDone || e.Usage.InputTokens != 3 {
		t.Fatalf("last event %+v", e)
	}
}

func TestStepLimitBoundsToolOnlySummaries(t *testing.T) {
	// An empty turn before the tool must not spend the summary's retries.
	p := &fakeProvider{turns: []turn{{events: []llm.Event{done(1, 0)}}}}
	for range 4 {
		p.turns = append(p.turns, turn{events: []llm.Event{call("", tools.NameTerminalExec, lsArgs), done(1, 1)}})
	}
	b := &fakeBackend{}
	cfg := newCfg(p, b, true)
	cfg.MaxSteps = 1
	var last Event
	_, err := Run(context.Background(), cfg, nil, "x", func(e Event) { last = e })
	if err == nil || !strings.Contains(err.Error(), "empty answer") || last.Kind != EventError {
		t.Fatalf("expected an empty summary error, got %v, event %+v", err, last)
	}
	if len(b.execs) != 1 || len(p.reqs) != 5 || last.Usage.InputTokens != 5 {
		t.Fatalf("execs %v, requests %d, usage %+v", b.execs, len(p.reqs), last.Usage)
	}
}

func TestStuckRepeatStops(t *testing.T) {
	var turns []turn
	for i := 0; i < 6; i++ {
		turns = append(turns, turn{events: []llm.Event{call("", tools.NameTerminalExec, `{"command":"rm -rf /tmp/x"}`), done(0, 0)}})
	}
	p := &fakeProvider{turns: turns}
	evs, emit := collect()
	got, err := Run(context.Background(), newCfg(p, &fakeBackend{}, false), nil, "x", emit)
	if err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("err %v", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests %d", len(p.reqs))
	}
	if e := (*evs)[len(*evs)-1]; e.Kind != EventError {
		t.Fatalf("last %+v", e)
	}
	// History stays valid: every assistant call has its result.
	if len(got) != 1+3*2 || got[len(got)-1].Role != llm.RoleTool {
		t.Fatalf("got %d msgs", len(got))
	}
}

func TestDifferentFailuresDoNotTrip(t *testing.T) {
	var turns []turn
	for i := 0; i < 4; i++ {
		turns = append(turns, turn{events: []llm.Event{call("", tools.NameTerminalExec, `{"command":"rm -rf /tmp/`+string(rune('a'+i))+`"}`), done(0, 0)}})
	}
	turns = append(turns, turn{events: []llm.Event{text("end"), done(0, 0)}})
	p := &fakeProvider{turns: turns}
	if _, err := Run(context.Background(), newCfg(p, &fakeBackend{}, false), nil, "x", nil); err != nil {
		t.Fatal(err)
	}
}

func settle(t *testing.T, before int) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: %d > %d", runtime.NumGoroutine(), before)
}

func TestCancelMidStream(t *testing.T) {
	before := runtime.NumGoroutine()
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("par")}, block: true}}}
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var evs []Event
	emit := func(e Event) {
		mu.Lock()
		evs = append(evs, e)
		mu.Unlock()
		cancel()
	}
	start := time.Now()
	got, err := Run(ctx, newCfg(p, &fakeBackend{}, true), nil, "x", emit)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v", err)
	}
	if len(evs) != 1 || evs[0].Kind != EventText {
		t.Fatalf("events %+v", evs)
	}
	if len(got) != 1 || got[0].Role != llm.RoleUser {
		t.Fatalf("got %+v", got)
	}
	settle(t, before)
}

func TestCancelMidTool(t *testing.T) {
	before := runtime.NumGoroutine()
	p := &fakeProvider{turns: []turn{{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}}}}
	b := &fakeBackend{blockCtx: true}
	ctx, cancel := context.WithCancel(context.Background())
	var evs []Event
	emit := func(e Event) {
		evs = append(evs, e)
		if e.Kind == EventToolStart {
			go func() { time.Sleep(20 * time.Millisecond); cancel() }()
		}
	}
	got, err := Run(ctx, newCfg(p, b, true), nil, "x", emit)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if k := kinds(evs); !reflect.DeepEqual(k, []EventKind{EventToolStart}) {
		t.Fatalf("events %v", k)
	}
	if len(got) != 1 {
		t.Fatalf("incomplete round returned: %+v", got)
	}
	settle(t, before)
}

func TestToolTimeout(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}},
		{events: []llm.Event{text("ok"), done(0, 0)}},
	}}
	cfg := newCfg(p, &fakeBackend{blockCtx: true}, true)
	cfg.StepTimeout = 30 * time.Millisecond
	evs, emit := collect()
	got, err := Run(context.Background(), cfg, nil, "x", emit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got[2].Text, "timed out") || !(*evs)[1].Result.IsError {
		t.Fatalf("%+v", got[2])
	}
}

func TestProviderErrors(t *testing.T) {
	boom := errors.New("boom")
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("a"), {Kind: llm.EventError, Err: boom}}}}}
	evs, emit := collect()
	got, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "x", emit)
	if !errors.Is(err, boom) || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	if e := (*evs)[len(*evs)-1]; e.Kind != EventError || e.Text != "boom" {
		t.Fatalf("%+v", e)
	}
	p = &fakeProvider{turns: []turn{{err: boom}}}
	if _, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "x", nil); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	// Channel closed without a terminal event.
	p = &fakeProvider{turns: []turn{{events: []llm.Event{text("a")}}}}
	if _, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "x", nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestAskModeOffersOnlyTheEscalationTool(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("try ls"), call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}}}}
	b := &fakeBackend{}
	cfg := newCfg(p, b, true)
	cfg.Mode = ModeAsk
	var escalations []Event
	got, err := Run(context.Background(), cfg, nil, "x", func(event Event) {
		if event.Kind == EventAgentModeRequest {
			escalations = append(escalations, event)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.reqs[0].Tools) != 1 || p.reqs[0].Tools[0].Name != tools.NameRequestAgentMode {
		t.Fatalf("Ask tools = %+v", p.reqs[0].Tools)
	}
	if len(b.execs) != 0 {
		t.Fatalf("execs %v, want the withheld call not to run", b.execs)
	}
	if len(escalations) != 1 || escalations[0].Call.Name != tools.NameRequestAgentMode {
		t.Fatalf("escalations = %+v", escalations)
	}
	args, err := tools.DecodeRequestAgentMode([]byte(escalations[0].Call.Arguments))
	if err != nil || args.Command != "ls" {
		t.Fatalf("escalation args = %+v, err = %v", args, err)
	}
	if len(got) != 1 || got[0].Role != llm.RoleUser {
		t.Fatalf("new messages = %+v, want only the user turn", got)
	}
	if !strings.HasSuffix(p.reqs[0].System, askNote) {
		t.Fatal("the Ask request must describe its one tool")
	}
}

func TestAskModeEscalatesWithoutRunningAnything(t *testing.T) {
	args := `{"reason":"listing files needs a terminal","command":"ls"}`
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("I can do that."), call("c", tools.NameRequestAgentMode, args), done(0, 0)}}}}
	b := &fakeBackend{}
	cfg := newCfg(p, b, true)
	cfg.Mode = ModeAsk
	var events []Event
	got, err := Run(context.Background(), cfg, nil, "list the files", func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	if len(b.execs) != 0 || len(got) != 1 || got[0].Role != llm.RoleUser {
		t.Fatalf("execs %v messages %+v", b.execs, got)
	}
	var requested *Event
	for index := range events {
		if events[index].Kind == EventAgentModeRequest {
			requested = &events[index]
		}
		if events[index].Kind == EventToolStart || events[index].Kind == EventToolDone {
			t.Fatalf("escalation ran a tool: %+v", events)
		}
	}
	if requested == nil || requested.Call.Name != tools.NameRequestAgentMode || requested.Call.Arguments != args {
		t.Fatalf("events = %+v", events)
	}
}

func TestTruncateAndRedactResults(t *testing.T) {
	out := strings.Repeat("é", 4000) + "\npassword=hunter2\n" + strings.Repeat("ü", 4000)
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}},
		{events: []llm.Event{text("k"), done(0, 0)}},
	}}
	cfg := newCfg(p, &fakeBackend{out: out}, true)
	cfg.MaxToolResultBytes = 1001
	cfg.RedactToolResults = true
	got, err := Run(context.Background(), cfg, nil, "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	r := got[2].Text
	if !strings.Contains(r, "bytes omitted") || len(r) > 1001+60 {
		t.Fatalf("len %d: %q", len(r), r)
	}
	if !isValidUTF8(r) {
		t.Fatal("invalid utf-8")
	}

	// Redaction without truncation, and off by default.
	for _, redact := range []bool{true, false} {
		p := &fakeProvider{turns: []turn{
			{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(0, 0)}},
			{events: []llm.Event{text("k"), done(0, 0)}},
		}}
		cfg := newCfg(p, &fakeBackend{out: "db password=hunter2"}, true)
		cfg.RedactToolResults = redact
		got, _ := Run(context.Background(), cfg, nil, "x", nil)
		if has := strings.Contains(got[2].Text, "hunter2"); has == redact {
			t.Fatalf("redact=%v text %q", redact, got[2].Text)
		}
	}
}

func isValidUTF8(s string) bool { return strings.ToValidUTF8(s, "") == s }

func TestTruncateBoundaries(t *testing.T) {
	for _, max := range []int{3, 4, 5, 7, 10} {
		s := strings.Repeat("日本語", 20)
		r := truncate(s, max)
		if !isValidUTF8(r) {
			t.Fatalf("max %d: %q", max, r)
		}
	}
	if truncate("short", 10) != "short" {
		t.Fatal("changed")
	}
}

func TestRunCanContinueAHistoryThatAlreadyEndsWithTheUser(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("done"), done(0, 0)}}}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.UserInHistory = true
	history := []llm.Message{{Role: llm.RoleUser, Text: "run ls"}}
	got, err := Run(context.Background(), cfg, history, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.reqs[0].Messages) != 1 || p.reqs[0].Messages[0].Text != "run ls" {
		t.Fatalf("request history = %+v", p.reqs[0].Messages)
	}
	if len(got) != 1 || got[0].Role != llm.RoleAssistant || got[0].Text != "done" {
		t.Fatalf("new messages = %+v", got)
	}
}

func TestAskModeAfterADeclineAnswersWithNoTools(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("The screen does not show an answer."), done(0, 0)}}}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.Mode = ModeAsk
	cfg.NoTools = true
	cfg.UserInHistory = true
	got, err := Run(context.Background(), cfg, []llm.Message{{Role: llm.RoleUser, Text: "run pwd"}}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.reqs[0].Tools) != 0 {
		t.Fatalf("declined Ask run offered tools: %+v", p.reqs[0].Tools)
	}
	if !strings.HasSuffix(p.reqs[0].System, noToolsAnswerNote) {
		t.Fatal("the declined run did not say why it has no tools")
	}
	if len(got) != 1 || got[0].Role != llm.RoleAssistant || got[0].Text != "The screen does not show an answer." {
		t.Fatalf("messages = %+v", got)
	}
}

func TestRunSumsCacheUsageAcrossTurns(t *testing.T) {
	lsArgs := `{"command":"ls"}`
	cached := func(in, read, write int) llm.Event {
		return llm.Event{Kind: llm.EventDone, Usage: llm.Usage{InputTokens: in, OutputTokens: 1, CacheReadTokens: read, CacheWriteTokens: write}}
	}
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c1", tools.NameTerminalExec, lsArgs), cached(3000, 0, 2900)}},
		{events: []llm.Event{text("done"), cached(3100, 2900, 100)}},
	}}
	evs, emit := collect()
	if _, err := Run(context.Background(), newCfg(p, &fakeBackend{}, true), nil, "go", emit); err != nil {
		t.Fatal(err)
	}
	want := llm.Usage{InputTokens: 6100, OutputTokens: 2, CacheReadTokens: 2900, CacheWriteTokens: 3000}
	if u := (*evs)[len(*evs)-1].Usage; u != want {
		t.Fatalf("usage = %+v, want %+v", u, want)
	}
}

// A turn with no prose and no tool calls used to end as if the model had
// answered; the panel showed an empty bubble and nothing else. It is asked
// again first, and only an answer that stays empty ends the run with an error.
func TestEmptyAnswerIsAnError(t *testing.T) {
	turns := make([]turn, 3) // the first answer and two retries
	for index := range turns {
		turns[index] = turn{events: []llm.Event{done(3, 0)}}
	}
	p := &fakeProvider{turns: turns}
	var last Event
	_, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAgent,
		Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "hi", func(ev Event) { last = ev })
	if err == nil {
		t.Fatal("an empty answer passed as a finished turn")
	}
	if last.Kind != EventError {
		t.Fatalf("the caller was not told: %+v", last)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want 3", len(p.reqs))
	}
}

// A reasoning model can end a turn with only its thinking: the run asks the
// same request again instead of stopping on the empty answer.
func TestEmptyAnswerIsRetried(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{{Kind: llm.EventReasoning, Text: "thinking"}, done(3, 10)}},
		{events: []llm.Event{text("recovered"), done(4, 2)}},
	}}
	var last Event
	got, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAgent,
		Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "hi", func(ev Event) { last = ev })
	if err != nil {
		t.Fatalf("err = %v, want the retried answer", err)
	}
	if last.Kind != EventDone {
		t.Fatalf("last event = %+v, want done", last)
	}
	if len(got) != 2 || got[0].Role != llm.RoleUser || got[1].Role != llm.RoleAssistant || got[1].Text != "recovered" {
		t.Fatalf("new messages = %+v, want the user message and the retried answer", got)
	}
	if len(p.reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(p.reqs))
	}
	if len(p.reqs[1].Messages) != len(p.reqs[0].Messages) {
		t.Fatalf("retry sent %d messages, want the same %d as the empty turn", len(p.reqs[1].Messages), len(p.reqs[0].Messages))
	}
}

// A reasoning model that stops after its thinking with no prose and no tool
// call is retried with that thinking carried back as the assistant turn the
// provider reads reasoning_content from. The empty turn stays out of the
// conversation once the retry answers.
func TestEmptyAnswerReplaysReasoningOnRetry(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{think("checked df; next read the mount table"), done(3, 10)}},
		{events: []llm.Event{text("recovered"), done(4, 2)}},
	}}
	var last Event
	got, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAgent,
		Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "hi", func(ev Event) { last = ev })
	if err != nil {
		t.Fatalf("err = %v, want the retried answer", err)
	}
	if last.Kind != EventDone {
		t.Fatalf("last event = %+v, want done", last)
	}
	if len(p.reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(p.reqs))
	}
	retry := p.reqs[1].Messages
	if len(retry) != 3 || retry[0].Role != llm.RoleUser || retry[1].Role != llm.RoleAssistant ||
		retry[1].Text != "" || len(retry[1].ToolCalls) != 0 ||
		len(retry[1].Thinking) != 1 || retry[1].Thinking[0].Text != "checked df; next read the mount table" ||
		retry[2].Role != llm.RoleUser || retry[2].Text != reasoningContinueNote {
		t.Fatalf("retry messages = %+v, want the user message, the empty turn's reasoning and the continuation", retry)
	}
	if len(got) != 2 || got[0].Role != llm.RoleUser || got[1].Role != llm.RoleAssistant || got[1].Text != "recovered" {
		t.Fatalf("new messages = %+v, want only the user message and the answer", got)
	}
}

// The way a reasoning-only turn recovers in an agent run: the model continues
// from its thought with a tool call. The earlier empty turn is only carried on
// the retry, never again after the call runs or in the saved history.
func TestReasoningOnlyRetryContinuesWithToolCall(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{think("need the uptime first"), done(3, 10)}},
		{events: []llm.Event{think("calling uptime now"), call("c1", tools.NameTerminalExec, `{"command":"uptime"}`), done(4, 2)}},
		{events: []llm.Event{text("load is low"), done(5, 2)}},
	}}
	backend := &fakeBackend{}
	got, err := Run(context.Background(), newCfg(p, backend, true), nil, "check load", func(Event) {})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want 3", len(p.reqs))
	}
	if len(backend.execs) != 1 || backend.execs[0] != "uptime" {
		t.Fatalf("execs = %v, want the recovered call to have run", backend.execs)
	}
	if msgs := p.reqs[1].Messages; len(msgs) != 3 || msgs[1].Thinking[0].Text != "need the uptime first" ||
		msgs[2].Role != llm.RoleUser || msgs[2].Text != reasoningContinueNote {
		t.Fatalf("retry messages = %+v, want the empty turn's reasoning and the continuation", msgs)
	}
	for _, m := range p.reqs[2].Messages {
		if m.Role == llm.RoleAssistant && m.Text == "" && len(m.ToolCalls) == 0 {
			t.Fatalf("request after the tool round still carried the empty turn: %+v", p.reqs[2].Messages)
		}
	}
	if len(got) != 4 || got[1].Role != llm.RoleAssistant || len(got[1].ToolCalls) != 1 ||
		got[2].Role != llm.RoleTool || got[3].Text != "load is low" {
		t.Fatalf("new messages = %+v, want the call, its result and the answer", got)
	}
}

// An answer the provider cut off at its output limit before any prose arrived
// is a truncation, not the model answering nothing: the panel turns the stop
// reason into its notice, and the returned history is the unanswered round.
func TestEmptyTruncatedAnswerFinishesWithoutError(t *testing.T) {
	for _, reason := range []string{"length", "max_tokens", "max_output_tokens"} {
		t.Run(reason, func(t *testing.T) {
			p := &fakeProvider{turns: []turn{{events: []llm.Event{{Kind: llm.EventDone, StopReason: reason}}}}}
			var last Event
			got, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAgent,
				Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "hi", func(ev Event) { last = ev })
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if last.Kind != EventDone || last.StopReason != reason {
				t.Fatalf("last event = %+v", last)
			}
			if len(got) != 1 || got[0].Role != llm.RoleUser || got[0].Text != "hi" {
				t.Fatalf("new messages = %+v, want the unanswered user message", got)
			}
		})
	}
}

// Ask mode offers only the escalation tool; a call to anything else cannot
// run, and asks for the Agent switch instead of leaving the prose before it
// as a finished answer.
func TestAskModeWithheldCallEscalates(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("检查一下："), call("c1", "terminal_exec", `{"command":"uptime"}`), done(3, 0)}}}}
	var requested *Event
	got, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAsk,
		Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "run uptime", func(ev Event) {
		if ev.Kind == EventAgentModeRequest {
			e := ev
			requested = &e
		}
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if requested == nil || requested.Call.Name != tools.NameRequestAgentMode {
		t.Fatalf("escalation = %+v", requested)
	}
	args, err := tools.DecodeRequestAgentMode([]byte(requested.Call.Arguments))
	if err != nil || args.Command != "uptime" {
		t.Fatalf("escalation args = %+v, err = %v", args, err)
	}
	if len(got) != 1 || got[0].Role != llm.RoleUser {
		t.Fatalf("new messages = %+v, want only the user turn", got)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want the withheld call to end the Ask turn", len(p.reqs))
	}
}

// The panel tells a cut-off answer apart from a finished one by this reason.
func TestDoneCarriesTheStopReason(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("half an answer"), {Kind: llm.EventDone, StopReason: "length"}}}}}
	var done Event
	_, err := Run(context.Background(), Config{Provider: p, Model: "m", Mode: ModeAgent,
		Gate: gate.Gate{Policy: risk.Policy{Enabled: false}}}, nil, "hi", func(ev Event) {
		if ev.Kind == EventDone {
			done = ev
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.StopReason != "length" {
		t.Fatalf("stop reason = %q", done.StopReason)
	}
}

func TestAskNoteQueryExecutesAndCannotEdit(t *testing.T) {
	for _, editing := range []bool{false, true} {
		t.Run(fmt.Sprint("editing=", editing), func(t *testing.T) {
			name := tools.NameNoteQuery
			args := `{"action":"search","references":[{"kind":"tag","title":"Docker","token":"note:tag:Docker"}]}`
			if editing {
				name = tools.NameNoteEdit
				args = `{"action":"create","title":"n","body":"b"}`
			}
			p := &fakeProvider{turns: []turn{{events: []llm.Event{call("q", name, args), done(1, 1)}}, {events: []llm.Event{text("answer"), done(1, 1)}}}}
			b := &nativeNoteBackend{}
			cfg := newCfg(p, &b.fakeBackend, true)
			cfg.Mode = ModeAsk
			cfg.Tools = tools.InApp()
			cfg.Gate.Backend = b
			cfg.Gate.NotesEnabled = true
			escalated := false
			messages, err := Run(context.Background(), cfg, nil, "read notes", func(e Event) {
				if e.Kind == EventAgentModeRequest {
					escalated = true
				}
			})
			for _, s := range p.reqs[0].Tools {
				if s.Name != tools.NameNoteQuery && s.Name != tools.NameSettingsSearch && s.Name != tools.NameRequestAgentMode {
					t.Fatalf("unexpected Ask tool: %s", s.Name)
				}
			}
			if b.edits != 0 {
				t.Fatal("Ask edited")
			}
			if editing {
				if err != nil || !escalated {
					t.Fatalf("withheld edit: err=%v escalated=%v, want the Agent switch request", err, escalated)
				}
				return
			}
			if err != nil || escalated || len(b.query.References) != 1 || len(messages) != 4 || messages[2].Role != llm.RoleTool {
				t.Fatalf("Ask query failed: %+v %v", messages, err)
			}
		})
	}
}

// Gemini's OpenAI-compatible endpoint puts the thought signature its next
// request requires in tool_calls[].extra_content. The streamed delta carries
// it; the request built after the tool ran must return it unchanged.
func TestGeminiThoughtSignatureReachesTheNextTurn(t *testing.T) {
	const signature = "c2lnbmF0dXJl"
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"terminal_exec","arguments":"{\"command\":\"ls\"}"},"extra_content":{"google":{"thought_signature":"`+signature+`"}}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		var req struct {
			Messages []struct {
				Role      string `json:"role"`
				ToolCalls []struct {
					ExtraContent struct {
						Google struct {
							ThoughtSignature string `json:"thought_signature"`
						} `json:"google"`
					} `json:"extra_content"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		signed := false
		if json.Unmarshal(body, &req) == nil {
			for _, m := range req.Messages {
				for _, c := range m.ToolCalls {
					signed = signed || c.ExtraContent.Google.ThoughtSignature == signature
				}
			}
		}
		if !signed {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"Function call is missing a thought_signature in functionCall parts."}}`)
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := Config{
		Provider: llm.NewOpenAI(llm.Config{BaseURL: srv.URL}), Model: "gemini-3-pro", System: "sys", Mode: ModeAgent,
		Gate: gate.Gate{Backend: &fakeBackend{}, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low},
			Approver: func(context.Context, gate.Request) (bool, string, error) { return true, "", nil }},
	}
	msgs, err := Run(context.Background(), cfg, nil, "list files", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := requests.Load(); n != 2 {
		t.Fatalf("server saw %d requests, want 2", n)
	}
	// The signature stays on the assistant turn, so it survives into saved
	// conversations as well as the next request of the loop.
	if len(msgs) != 4 || len(msgs[1].ToolCalls) != 1 ||
		string(msgs[1].ToolCalls[0].ExtraContent) != `{"google":{"thought_signature":"`+signature+`"}}` {
		t.Fatalf("history lost the signature: %+v", msgs)
	}
}

// In a multi-step task, a serving lane can intermittently leak an XML tool
// call as plain text instead of structured tool calls. The agent must recover
// and execute the tool, keep the XML out of both the UI stream and the next
// request's history, and continue to completion rather than stopping mid-task.
func TestRunContinuesWhenProviderLeaksXMLToolCallMidTask(t *testing.T) {
	t.Run("openai-chat-qwen3-coder-xml", func(t *testing.T) {
		var (
			requests atomic.Int32
			bodies   []string
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			w.Header().Set("Content-Type", "text/event-stream")
			switch requests.Add(1) {
			case 1:
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"terminal_exec","arguments":"{\"command\":\"uname -a\"}"}}]}}]}`+"\n\n")
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			case 2:
				leak := "Checking disk usage.\n<tool_call>\n<function=terminal_exec>\n<parameter=command>\ndf -h\n</parameter>\n</function>\n</tool_call>"
				q, _ := json.Marshal(leak)
				fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%s}}]}`+"\n\n", q)
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			default:
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"All checks complete."}}]}`+"\n\n")
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}
		}))
		defer srv.Close()

		var streamed strings.Builder
		var ran []string
		cfg := Config{
			Provider: llm.NewOpenAI(llm.Config{BaseURL: srv.URL}), Model: "qwen3-coder", System: "sys", Mode: ModeAgent,
			Gate: gate.Gate{Backend: &fakeBackend{}, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low},
				Approver: func(context.Context, gate.Request) (bool, string, error) { return true, "", nil }},
		}
		msgs, err := Run(context.Background(), cfg, nil, "check host", func(ev Event) {
			if ev.Kind == EventText {
				streamed.WriteString(ev.Text)
			}
			if ev.Kind == EventToolStart {
				ran = append(ran, ev.Call.Name+":"+ev.Call.Arguments)
			}
		})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if requests.Load() != 3 {
			t.Fatalf("requests = %d, want 3 (run stopped early on leaked XML)", requests.Load())
		}
		if len(ran) != 2 || !strings.Contains(ran[1], "df -h") {
			t.Fatalf("ran = %#v, want second tool call recovered", ran)
		}
		if strings.Contains(streamed.String(), "<tool_call>") || strings.Contains(streamed.String(), "<function=") {
			t.Fatalf("XML markup leaked to UI stream: %q", streamed.String())
		}
		if !strings.Contains(streamed.String(), "All checks complete.") {
			t.Fatalf("missing final answer: %q", streamed.String())
		}
		if strings.Contains(bodies[2], "<tool_call>") || strings.Contains(bodies[2], "<function=") {
			t.Fatalf("XML markup leaked into subsequent request history: %s", bodies[2])
		}
		if len(msgs) != 6 {
			t.Fatalf("len(msgs) = %d, want 6", len(msgs))
		}
	})

	t.Run("anthropic-minimax-xml", func(t *testing.T) {
		var (
			requests atomic.Int32
			bodies   []string
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			w.Header().Set("Content-Type", "text/event-stream")
			switch requests.Add(1) {
			case 1:
				leak := "Checking uptime.\n<minimax:tool_call>\n<invoke name=\"terminal_exec\">\n<parameter name=\"command\">uptime</parameter>\n</invoke>\n</minimax:tool_call>"
				q, _ := json.Marshal(leak)
				fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n")
				fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
				fmt.Fprintf(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%s}}\n\n", q)
				fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
				fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
				fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			default:
				fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n")
				fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
				fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Host is healthy.\"}}\n\n")
				fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
				fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
				fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}
		}))
		defer srv.Close()

		var streamed strings.Builder
		var ran []string
		cfg := Config{
			Provider: llm.NewAnthropic(llm.Config{BaseURL: srv.URL, APIKey: "test"}), Model: "minimax-m2", System: "sys", Mode: ModeAgent,
			Gate: gate.Gate{Backend: &fakeBackend{}, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low},
				Approver: func(context.Context, gate.Request) (bool, string, error) { return true, "", nil }},
		}
		_, err := Run(context.Background(), cfg, nil, "check uptime", func(ev Event) {
			if ev.Kind == EventText {
				streamed.WriteString(ev.Text)
			}
			if ev.Kind == EventToolStart {
				ran = append(ran, ev.Call.Name+":"+ev.Call.Arguments)
			}
		})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if requests.Load() != 2 {
			t.Fatalf("requests = %d, want 2", requests.Load())
		}
		if len(ran) != 1 || !strings.Contains(ran[0], "uptime") {
			t.Fatalf("ran = %#v, want uptime recovered", ran)
		}
		if strings.Contains(streamed.String(), "minimax:tool_call") || strings.Contains(streamed.String(), "<invoke") {
			t.Fatalf("XML markup leaked to UI stream: %q", streamed.String())
		}
		if !strings.Contains(streamed.String(), "Host is healthy.") {
			t.Fatalf("missing final answer: %q", streamed.String())
		}
		if strings.Contains(bodies[1], "minimax:tool_call") {
			t.Fatalf("XML markup leaked into next Anthropic request: %s", bodies[1])
		}
	})
}
