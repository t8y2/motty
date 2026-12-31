package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/routing"
	"motty/internal/ai/store"
)

func routeTestWindow(t *testing.T) (*State, routeModel, routeModel) {
	t.Helper()
	s, _ := panelState(t, quietModel{"ok"})
	withModel(t, s)
	a, b := routeModel{ID: "p", Name: "gpt-x"}, routeModel{ID: "p", Name: "backup"}
	if err := s.ai.store.SaveModels(a.ID, []store.Model{{Name: a.Name, Enabled: true}, {Name: b.Name, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.setAIPanelOpen(true)
	s.routePin(a)
	now := time.Now()
	s.ai.routes.Policy.Schedule = routing.Auto
	s.ai.routes.Policy.Slots = []routing.Slot{{Start: now.Add(-time.Hour).Format("15:04"), End: now.Add(time.Hour).Format("15:04"), Days: [7]bool{true, true, true, true, true, true, true}, Target: b}}
	return s, a, b
}

func TestAIRouteScheduleWaitsForEligibility(t *testing.T) {
	s, a, b := routeTestWindow(t)
	r := &s.ai.routes
	r.Cooling[b.ID] = time.Now().Add(time.Hour)
	s.routeIdle()
	if r.session.Period != "" || r.pending != nil || s.routeCurrent() != a {
		t.Fatal("cooldown consumed window")
	}
	delete(r.Cooling, b.ID)
	r.session = routeSession{Kind: "fail", Current: a, Since: time.Now()}
	s.routeIdle()
	if r.session.Period != "" || r.pending != nil || s.routeCurrent() != a {
		t.Fatal("grace period consumed window")
	}
	r.session.Since = time.Now().Add(-2 * time.Minute)
	s.routeIdle()
	if r.session.Period == "" || s.routeCurrent() != b || len(r.Log) != 1 {
		t.Fatalf("eligible slot skipped: %+v", r.session)
	}
	s.routeIdle()
	if len(r.Log) != 1 {
		t.Fatal("repeated switch")
	}
}

func TestAIRouteScheduleExplainsManualConfirmation(t *testing.T) {
	s, _, _ := routeTestWindow(t)
	r := &s.ai.routes
	r.session.Locked = true
	s.routeIdle()
	if r.pending == nil || r.pending.manualReason != s.noteText("Model locked", "当前模型已锁定", "Модель закреплена") {
		t.Fatalf("lock: %+v", r.pending)
	}
	s.routeCancel()
	s.routeIdle()
	if r.pending != nil {
		t.Fatal("declined prompt repeated")
	}
	r.session = routeSession{Switches: []time.Time{time.Now()}}
	r.Policy.Hourly = 1
	s.routeIdle()
	if r.pending == nil || r.pending.manualReason != s.noteText("Hourly limit reached", "本会话已达每小时自动切换上限", "Достигнут часовой лимит") {
		t.Fatalf("limit: %+v", r.pending)
	}
}

func TestAIRouteRetryKeepsCompletedToolsAndQueuedInput(t *testing.T) {
	s, a, b := routeTestWindow(t)
	run := &aiRun{open: -1}
	s.ai.run = run
	defer func() { s.ai.run = nil }()
	s.ai.replaceItems(nil)
	s.aiEvent(run, agent.Event{Kind: agent.EventText, Text: "kept"})
	call := llm.ToolCall{ID: "tool1", Name: "list_sessions"}
	s.aiEvent(run, agent.Event{Kind: agent.EventToolStart, Call: call})
	s.aiEvent(run, agent.Event{Kind: agent.EventToolDone, Call: call})
	s.aiEvent(run, agent.Event{Kind: agent.EventReasoning, Text: "thinking"})
	s.aiEvent(run, agent.Event{Kind: agent.EventText, Text: "partial"})
	s.ai.appendItem(aiItem{kind: aiUser, text: "queued", pending: aiQueuePending})
	run.open = -1
	s.aiEvent(run, agent.Event{Kind: agent.EventText, Text: "tail"})
	q := &routePrompt{kind: "fail", source: a, target: b, run: run, partial: true, reply: make(chan routeReply, 1)}
	s.ai.routes.pending = q
	s.routeAccept(q, false)
	if len(q.reply) != 1 || run.open != -1 || run.text != nil {
		t.Fatal("retry did not reset streaming state")
	}
	s.aiEvent(run, agent.Event{Kind: agent.EventText, Text: "replacement"})
	rows := s.ai.items
	if len(rows) != 4 || rows[0].text != "kept" || rows[1].status != aiToolDone || rows[2].pending != aiQueuePending || rows[3].text != "replacement" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestAIRouteRangeKeepsDraftUntilValid(t *testing.T) {
	slot := routing.Slot{Start: "08:00", End: "18:00"}
	var ed routeEditor
	if ed.setRange(0, &slot, routeRange{"18:00", "18:00"}) || slot.Start != "08:00" {
		t.Fatal("invalid pair committed")
	}
	pair := ed.ranges[0]
	pair.end = "23:00"
	if !ed.setRange(0, &slot, pair) || slot.Start != "18:00" || slot.End != "23:00" || len(ed.ranges) != 0 {
		t.Fatal("lost first edit", slot)
	}
}

func TestAIRouteSharedWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai.db")
	open := func(id int64) *State {
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		s := &State{}
		s.initAI()
		s.ai.store = db
		s.ai.conv = id
		s.ai.settings.keepHistory = true
		s.loadRoutes()
		return s
	}
	a, b := open(1), open(2)
	x, y := &a.ai.routes, &b.ai.routes
	x.Policy.Fail = routing.Auto // Locking is available only with automatic routing.
	x.Policy.Delay = 17
	x.Cooling["a"] = time.Now().Add(time.Hour)
	x.session.Period = "A"
	a.routeRecord(routeModel{}, routeModel{}, "A")
	// B still has the empty snapshot and races A's first insert.
	y.Policy.Minutes = 55
	y.Cooling["b"] = time.Now().Add(time.Hour)
	y.session.Period = "B"
	b.routeRecord(routeModel{}, routeModel{}, "B")
	a.refreshRoutes()
	for _, r := range []*aiRouting{x, y} {
		if r.Policy.Delay != 17 || r.Policy.Minutes != 55 || len(r.Cooling) != 2 || len(r.Log) != 2 || r.Sessions[1].Period != "A" || r.Sessions[2].Period != "B" {
			t.Fatalf("lost update %+v", r.routeData)
		}
	}
	x.Policy.Delay = 28
	a.routeRecord(routeModel{}, routeModel{}, "new")
	y.Log = nil
	b.saveRoutes()
	c := open(3)
	z := &c.ai.routes
	if z.Policy.Delay != 28 || len(z.Log) != 1 || z.Log[0].Event != "new" {
		t.Fatalf("stale clear: %+v", z.routeData)
	}
	x.session.Locked = true
	a.saveRoutes()
	b.ai.conv = 1
	b.refreshRoutes()
	if !y.session.Locked || len(y.Log) != 1 {
		t.Fatal("stale conversation or log")
	}
}

type routeInterruptedModel struct{ quietModel }

func (routeInterruptedModel) Stream(_ context.Context, req llm.Request) (<-chan llm.Event, error) {
	if req.Model == "backup" {
		return quietModel{"complete"}.Stream(context.Background(), req)
	}
	out := make(chan llm.Event, 2)
	out <- llm.Event{Kind: llm.EventText, Text: "interrupted"}
	out <- llm.Event{Kind: llm.EventError, Err: &llm.HTTPError{StatusCode: 503}}
	close(out)
	return out, nil
}

func TestAIRoutePartialStreamAndReload(t *testing.T) {
	for _, mode := range []string{"switch", "decline", "no backup"} {
		t.Run(mode, func(t *testing.T) { testRoutePartialStream(t, mode) })
	}
}
func testRoutePartialStream(t *testing.T, mode string) {
	s, _, b := routeTestWindow(t)
	s.options.AIProvider = func(store.Provider) llm.Provider { return routeInterruptedModel{} }
	r := &s.ai.routes
	r.Policy.Schedule = routing.Off
	r.Policy.Fail = routing.Auto
	if mode != "no backup" {
		r.Policy.Backup = []routeModel{b}
	}
	s.ai.settings.keepHistory = true
	s.ai.input.Insert("question")
	if !s.aiSend() {
		t.Fatal(s.ai.notice)
	}
	wait := func(done func() bool) {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for !done() {
			s.Wake()
			if time.Now().After(end) {
				t.Fatalf("timed out: %s %+v", s.ai.notice, r.pending)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if mode != "no backup" {
		wait(func() bool { return r.pending != nil })
		if !r.pending.partial || r.pending.remaining != 0 || s.ai.items[len(s.ai.items)-1].text != "interrupted" {
			t.Fatal("expected manual confirmation before removing partial reply")
		}
		if mode == "switch" {
			s.routeAccept(r.pending, false)
		} else {
			s.routeCancel()
		}
	}
	if mode != "switch" {
		wait(func() bool { return s.ai.run == nil })
		retry := r.retry
		if retry == nil || retry.routeStep == 0 {
			t.Fatal("missing failed step")
		}
		s.options.AIProvider = func(store.Provider) llm.Provider { return quietModel{"complete"} }
		s.ai.pendingRun = retry
		if !s.aiSendRequest(false, retry, false) {
			t.Fatal(s.ai.notice)
		}
	}
	wait(func() bool { return s.ai.run == nil })
	check := func() {
		t.Helper()
		rows := s.ai.items
		// The connected terminal may add a heading before the user question.
		if len(rows) > 0 && rows[0].kind == aiTargetChange {
			rows = rows[1:]
		}
		if len(rows) != 2 || rows[0].kind != aiUser || rows[0].text != "question" || rows[1].kind != aiAssistant || rows[1].text != "complete" || len(s.ai.history) != 2 || s.ai.history[1].Text != "complete" {
			t.Fatalf("unexpected transcript: %+v", s.ai.items)
		}
	}
	check()
	id := s.ai.conv
	if id == 0 {
		t.Fatal("missing conversation")
	}
	s.aiNewConversation()
	s.aiOpenConversation(id)
	check()
}

// The scheduled target is the failed original. A cooling timer, an outstanding
// probe and a failed probe must all leave the same window eligible for recovery.
func TestAIRouteScheduledOriginalNeedsRecovery(t *testing.T) {
	s, a, b := routeTestWindow(t)
	r := &s.ai.routes
	r.Policy.Fail = routing.Auto
	r.session = routeSession{Kind: "fail", Current: a, Original: b, Since: time.Now().Add(-10 * time.Minute), Next: time.Now().Add(-time.Minute)}
	unchanged := func() {
		t.Helper()
		if s.routeCurrent() != a || r.pending != nil || r.session.Period != "" {
			t.Fatalf("premature return: %+v %+v", r.session, r.pending)
		}
	}
	waitProbe := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for r.probing[b] {
			s.Wake()
			if time.Now().After(deadline) {
				t.Fatal("probe timed out")
			}
			time.Sleep(time.Millisecond)
		}
	}
	r.Cooling[b.ID] = time.Now().Add(-time.Second)
	s.routeIdle()
	unchanged()
	if r.probing[b] {
		t.Fatal("probe while disabled")
	}
	r.Policy.Probe = true
	s.options.AIProvider = func(store.Provider) llm.Provider { return quotaModel{} }
	s.routeIdle()
	unchanged()
	if !r.probing[b] {
		t.Fatal("missing first probe")
	}
	waitProbe()
	s.routeIdle()
	unchanged()
	if r.session.Attempts != 1 || r.session.Recovered || r.probing[b] {
		t.Fatal("failure did not back off")
	}
	s.options.AIProvider = func(store.Provider) llm.Provider { return quietModel{"ok"} }
	r.session.Next = time.Now().Add(-time.Second)
	s.routeIdle()
	unchanged()
	waitProbe()
	s.routeIdle()
	if r.pending == nil || r.pending.kind != "return" || r.pending.remaining != 0 || r.session.Period == "" || s.routeCurrent() != a {
		t.Fatalf("expected one manual recovery prompt: %+v", r.pending)
	}
	s.routeCancel()
	s.routeIdle()
	if r.pending != nil || s.routeCurrent() != a {
		t.Fatal("schedule overrode declined return")
	}
}

func TestAIRouteScheduledOriginalManualCheck(t *testing.T) {
	s, a, b := routeTestWindow(t)
	r := &s.ai.routes
	r.Policy.Schedule = routing.Suggest
	r.Policy.Fail = routing.Auto
	r.session = routeSession{Kind: "fail", Current: a, Original: b, Since: time.Now().Add(-10 * time.Minute), Attempts: 5}
	s.routeIdle()
	if r.pending != nil || r.session.Period != "" {
		t.Fatal("suggested an unverified model")
	}
	r.session.Recovered = true
	s.routeIdle()
	if r.pending == nil || r.pending.kind != "return" {
		t.Fatal("manual check did not offer recovery")
	}
	s.routeAccept(r.pending, false)
	s.routeIdle()
	if s.routeCurrent() != b || r.pending != nil || len(r.Log) != 1 {
		t.Fatal("expected exactly one switch")
	}
}

// Simulate a writer in a separate process (no shared revision counter)
// between reading the settings and the conditional write.
func competingRouteWrite(t *testing.T, s *State, edit func(*routeData)) {
	t.Helper()
	r := &s.ai.routes
	d, err := decodeRoutes(r.raw)
	if err != nil {
		t.Fatal(err)
	}
	edit(&d)
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := s.ai.store.CompareAndSwapSetting(routeKey, r.raw, string(b))
	if err != nil || !ok {
		t.Fatalf("competing write: %v %v", ok, err)
	}
	r.nextRefresh = time.Now().Add(time.Hour)
	r.revision = routeRevision.Load()
}

func TestAIRouteRefreshPreservesLiveSession(t *testing.T) {
	s, a, _ := routeTestWindow(t)
	s.ai.conv = 42
	s.ai.settings.keepHistory = true
	r := &s.ai.routes
	now := time.Now()
	r.session = routeSession{Current: a, Since: now, Next: now.Add(time.Minute), Switches: []time.Time{now}}
	if !s.saveRoutes() {
		t.Fatal(s.ai.notice)
	}
	r.session.Dismissed = true
	r.session.Period = "declined"
	next := now.Add(time.Hour)
	r.session.Next = next
	competingRouteWrite(t, s, func(d *routeData) { d.Policy.Delay++ })
	s.loadRoutes()
	if !r.session.Dismissed || r.session.Period != "declined" || !r.session.Next.Equal(next) {
		t.Fatalf("lost live state: %+v", r.session)
	}
	competingRouteWrite(t, s, func(d *routeData) { x := d.Sessions[42]; x.Period = "remote"; d.Sessions[42] = x })
	s.loadRoutes()
	if r.session.Period != "remote" {
		t.Fatal("ignored real session update")
	}
}

func TestAIRouteMergedPolicyResetsSession(t *testing.T) {
	s, _, _ := routeTestWindow(t)
	s.ai.conv = 42
	s.ai.settings.keepHistory = true
	r := &s.ai.routes
	r.Policy.Probe = true
	if !s.saveRoutes() {
		t.Fatal(s.ai.notice)
	}
	competingRouteWrite(t, s, func(d *routeData) { d.Policy.Schedule = routing.Off; d.Policy.Probe = false })
	r.session.Locked = true
	r.session.Recovered = true
	if !s.saveRoutes() {
		t.Fatal(s.ai.notice)
	}
	if r.session.Locked || r.session.Recovered || r.Sessions[42].Locked || r.Sessions[42].Recovered {
		t.Fatal("stale session flags after merge")
	}
}

func TestAIRouteScheduleConflict(t *testing.T) {
	for _, mode := range []routing.Mode{routing.Auto, routing.Suggest} {
		s, a, _ := routeTestWindow(t)
		r := &s.ai.routes
		r.Policy.Schedule = mode
		if !s.saveRoutes() {
			t.Fatal(s.ai.notice)
		}
		competingRouteWrite(t, s, func(d *routeData) { d.Policy.Slots[0].Target = a })
		s.routeIdle()
		if r.pending != nil || s.routeCurrent() != a || r.session.Period != "" || len(r.Log) != 0 {
			t.Fatal("acted on superseded slot")
		}
		s.routeIdle()
		if r.pending != nil || s.routeCurrent() != a || r.session.Period != r.Policy.Slots[0].Period(time.Now()) {
			t.Fatal("did not reevaluate updated slot")
		}
	}
}

func TestAIRouteRuleConflictNotice(t *testing.T) {
	s, _, _ := routeTestWindow(t)
	r := &s.ai.routes
	if !s.saveRoutes() {
		t.Fatal(s.ai.notice)
	}
	draft := r.Policy
	r.editor.draft = &draft
	s.openRouteRule(-1)
	r.editor.rule.value.Name = "local"
	competingRouteWrite(t, s, func(d *routeData) { d.Policy.Rules = []routing.Rule{{Name: "other"}} })
	s.saveRouteRule()
	if s.ai.cfg.dialog != aiDialogNone || s.ai.cfg.notice == "" || len(r.Policy.Rules) != 1 || r.Policy.Rules[0].Name != "other" {
		t.Fatalf("missing conflict notice or stale rules: %q %+v", s.ai.cfg.notice, r.Policy.Rules)
	}
}

func TestAIRouteRelayStopDuringRetry(t *testing.T) {
	closed := errors.New("the relay connection is closed")
	for _, tc := range []struct {
		name                   string
		stopDecision, stopSend bool
		wantErr                error
	}{
		{"stop waiting", true, false, nil},
		{"stop during send", false, true, nil},
		{"decline with genuine connection error", false, false, closed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			run := &aiRun{decideRoute: func(context.Context, routing.Failure, bool) routeReply {
				if tc.stopDecision {
					cancel()
				}
				return routeReply{}
			}}
			sent := false
			err := run.replyToRelayRetry(ctx, agent.RemoteServerMessage{ID: 7, Failure: &routing.Failure{HTTP: 429}}, func(reply agent.RemoteClientMessage) error {
				sent = true
				if reply.ID != 7 || reply.Type != "retry_result" || reply.Retry != nil {
					t.Fatalf("bad decline: %+v", reply)
				}
				if tc.stopSend {
					cancel()
				}
				return closed
			})
			if sent == tc.stopDecision || err != tc.wantErr {
				t.Fatalf("sent=%t err=%v", sent, err)
			}
		})
	}
}

func TestAIRouteFailedPolicySaveKeepsLiveState(t *testing.T) {
	for _, disable := range []bool{true, false} {
		name := "pause"
		if disable {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			s, _, _ := routeTestWindow(t)
			r := &s.ai.routes
			s.ai.conv = 17
			s.ai.settings.keepHistory = true
			r.Policy.Fail = routing.Auto
			r.Policy.Probe = true
			r.Policy.Return = true
			r.Policy.Cool = true
			r.session = routeSession{Locked: true, Recovered: true}
			r.Sessions[18] = r.session
			until := time.Now().Add(time.Hour)
			r.Cooling["p"] = until
			if !s.saveRoutes() {
				t.Fatal(s.ai.notice)
			}
			old, session, raw, generation := r.Policy, r.session, r.raw, r.probeGeneration
			prompt := &routePrompt{kind: "fail", remaining: 4, reply: make(chan routeReply, 1)}
			r.pending = prompt
			draft := old
			draft.Probe = false
			draft.Cool = false
			draft.Schedule = routing.Off
			if disable {
				draft.Fail = routing.Off
			}
			r.editor.draft = &draft
			// Exercise a real database write error, then retry with the live store.
			db, err := store.Open(filepath.Join(t.TempDir(), "closed.db"))
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			live := s.ai.store
			s.ai.store = db
			ok := s.applyRouteChanges()
			s.ai.store = live
			if ok || s.ai.notice == "" || !reflect.DeepEqual(old, r.Policy) || r.raw != raw || r.probeGeneration != generation || r.Cooling["p"] != until || !reflect.DeepEqual(r.session, session) || !reflect.DeepEqual(r.Sessions[17], session) || !reflect.DeepEqual(r.Sessions[18], session) || r.pending != prompt || prompt.remaining != 4 || len(prompt.reply) != 0 {
				t.Fatal("failed write changed live routing state")
			}
			if !s.applyRouteChanges() || r.Policy.Probe || r.Policy.Return || r.Policy.Cool || len(r.Cooling) != 0 || r.session.Recovered || r.Sessions[18].Recovered || r.probeGeneration != generation+1 {
				t.Fatal("successful retry did not apply policy")
			}
			if disable {
				if r.pending != nil || len(prompt.reply) != 1 || r.session.Locked || r.Sessions[18].Locked {
					t.Fatal("expected cancellation and unlock")
				}
			} else if r.pending != prompt || prompt.remaining != 0 || len(prompt.reply) != 0 || !r.session.Locked {
				t.Fatal("expected pause without cancellation")
			}
		})
	}
}

// An earlier rule's remaining targets must not override a later stop.
func TestAIRouteChainRechecksRules(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stop, match bool
		want        string
	}{
		{"stop on unmatched 503", true, false, ""},
		{"continue when allowed", false, false, "c"},
		{"new rule overrides previous chain", true, true, "d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, a, b := routeTestWindow(t)
			c, d := routeModel{ID: a.ID, Name: "c"}, routeModel{ID: a.ID, Name: "d"}
			if err := s.ai.store.SaveModels(a.ID, []store.Model{{Name: a.Name, Enabled: true}, {Name: b.Name, Enabled: true}, {Name: c.Name, Enabled: true}, {Name: d.Name, Enabled: true}}); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.routePin(a)
			r := &s.ai.routes
			r.Policy.Schedule = routing.Off
			r.Policy.Fail = routing.Suggest
			r.Policy.Advanced = true
			r.Policy.Stop = tc.stop
			r.Policy.Rules = []routing.Rule{{Status: "429", Targets: []routeModel{b, c}}}
			if tc.match {
				r.Policy.Rules = append(r.Policy.Rules, routing.Rule{Status: "503", Targets: []routeModel{d}})
			}
			run := &aiRun{open: -1}
			s.ai.run = run
			defer func() { s.routeCancel(); s.ai.run = nil }()
			retry := s.routeRetry(run, a)
			attempt := func(status int) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				result := make(chan string, 1)
				go func() {
					_, model, _, _ := retry(ctx, &llm.HTTPError{StatusCode: status}, false)
					result <- model
				}()
				for {
					s.Wake()
					if r.pending != nil {
						s.routeAccept(r.pending, false)
					}
					select {
					case m := <-result:
						if ctx.Err() != nil {
							t.Fatal(ctx.Err())
						}
						return m
					case <-ctx.Done():
						t.Fatal("retry timed out")
					case <-time.After(time.Millisecond):
					}
				}
			}
			if got := attempt(429); got != b.Name {
				t.Fatalf("429 selected %q, want B", got)
			}
			if got := attempt(503); got != tc.want {
				t.Fatalf("503 selected %q, want %q", got, tc.want)
			}
		})
	}
}

// A section page and each terminal workspace have independent panel visibility.
// A countdown must not switch models after the user leaves the visible panel.
func TestAIRouteWorkspaceVisibility(t *testing.T) {
	s, a, b := routeTestWindow(t)
	active := s.deck.ActiveWorkspace()
	hidden, _, err := s.deck.Create("Hidden assistant")
	if err != nil {
		t.Fatal(err)
	}
	s.deck.ActivateWorkspace(active)
	r := &s.ai.routes
	r.Policy.Delay = 1
	q := &routePrompt{kind: "time", source: a, target: b}
	r.pending = q
	s.routeStartCountdown(q)
	if q.remaining != 1 {
		t.Fatal("countdown did not start in visible workspace")
	}
	s.deck.ActivateWorkspace(hidden)
	if s.aiPanelVisible() {
		t.Fatal("assistant unexpectedly visible in second workspace")
	}
	deadline := time.Now().Add(5 * time.Second)
	for q.remaining > 0 && time.Now().Before(deadline) {
		s.Wake()
		time.Sleep(time.Millisecond)
	}
	if q.remaining != 0 || r.pending != q || s.routeCurrent() != a {
		t.Fatal("countdown switched in hidden workspace")
	}
	s.routeCancel()
	s.routeIdle()
	if r.session.Period != "" || s.routeCurrent() != a {
		t.Fatal("hidden workspace consumed the schedule")
	}
	s.deck.ActivateWorkspace(active)
	s.routeIdle()
	if s.routeCurrent() != b {
		t.Fatal("schedule not applied on returning to visible workspace")
	}
}
