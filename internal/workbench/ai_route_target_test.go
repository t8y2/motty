package workbench

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/routing"
	"motty/internal/ai/store"
)

func routeEndpoint(t *testing.T, hits *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

func routeOtherWindow(t *testing.T, s *State) *store.Store {
	t.Helper()
	db, err := store.Open(s.options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestAIRouteCrossWindowFailover(t *testing.T) {
	for _, tc := range []struct {
		name              string
		before, countdown bool
		wantOld, wantNew  int32
	}{
		{"deleted before failure", true, true, 0, 0},
		{"deleted during countdown", false, true, 0, 0},
		{"disabled provider", false, false, 0, 0},
		{"disabled model", false, false, 0, 0},
		{"deleted model", false, false, 0, 0},
		{"read failure", false, false, 0, 0},
		{"changed endpoint", false, false, 0, 1},
		{"unchanged", false, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, a, _ := routeTestWindow(t)
			var oldHits, newHits atomic.Int32
			b := routeModel{ID: "b", Name: "second"}
			p := store.Provider{ID: b.ID, Name: "B", Kind: store.KindOpenAI, Enabled: true, BaseURL: routeEndpoint(t, &oldHits)}
			other := routeOtherWindow(t, s)
			if err := other.SaveProvider(p); err != nil {
				t.Fatal(err)
			}
			if err := other.SaveModels(b.ID, []store.Model{{Name: b.Name, Enabled: true, Manual: true}}); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.routePin(a)
			s.options.AIProvider = func(p store.Provider) llm.Provider {
				if p.ID == a.ID {
					return quotaModel{}
				}
				return llm.NewOpenAI(llm.Config{BaseURL: p.BaseURL})
			}
			r := &s.ai.routes
			r.Policy.Schedule = routing.Off
			r.Policy.Fail = routing.Suggest
			if tc.countdown {
				r.Policy.Fail = routing.Auto
				r.Policy.Delay = 1
			}
			r.Policy.Backup = []routeModel{b}
			if !s.saveRoutes() {
				t.Fatal(s.ai.notice)
			}
			if tc.before {
				if err := other.DeleteProvider(b.ID); err != nil {
					t.Fatal(err)
				}
			}
			s.ai.input.Insert("test")
			if !s.aiSend() {
				t.Fatal(s.ai.notice)
			}
			wait := func(done func() bool) {
				t.Helper()
				end := time.Now().Add(5 * time.Second)
				for !done() {
					s.Wake()
					if time.Now().After(end) {
						t.Fatalf("timeout: %v %+v", s.ai.notice, r.pending)
					}
					time.Sleep(time.Millisecond)
				}
			}
			wait(func() bool { return r.pending != nil || s.ai.run == nil })
			if tc.before {
				if r.pending != nil {
					t.Error("offered deleted provider")
				}
			} else {
				if r.pending == nil || r.pending.target != b || tc.countdown && r.pending.remaining != 1 {
					t.Fatalf("unexpected prompt: %+v", r.pending)
				}
				var err error
				db := s.ai.store
				switch tc.name {
				case "deleted during countdown":
					err = other.DeleteProvider(b.ID)
				case "disabled provider":
					p.Enabled = false
					err = other.SaveProvider(p)
				case "disabled model":
					err = other.SetModelEnabled(b.ID, b.Name, false)
				case "deleted model":
					err = other.DeleteManualModel(b.ID, b.Name)
				case "read failure":
					err = other.Close()
					s.ai.store = other
				case "changed endpoint":
					p.BaseURL = routeEndpoint(t, &newHits)
					err = other.SaveProvider(p)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !tc.countdown {
					s.routeAccept(r.pending, false)
				}
				s.ai.store = db
			}
			wait(func() bool { return s.ai.run == nil })
			want := a
			if tc.wantOld+tc.wantNew > 0 {
				want = b
			}
			if oldHits.Load() != tc.wantOld || newHits.Load() != tc.wantNew || s.routeCurrent() != want || r.pending != nil {
				t.Fatalf("hits old=%d new=%d model=%v pending=%v", oldHits.Load(), newHits.Load(), s.routeCurrent(), r.pending)
			}
		})
	}
}

// Idle routing can have two separate gaps: before accepting a suggestion
// and between pinning a model and the user's next message.
func TestAIRouteCrossWindowIdle(t *testing.T) {
	for _, action := range []string{"schedule", "return", "auto return", "send after schedule", "send after return", "probe", "probe in flight"} {
		t.Run(action, func(t *testing.T) {
			s, a, b := routeTestWindow(t)
			other := routeOtherWindow(t, s)
			r := &s.ai.routes
			r.Policy.Schedule = routing.Suggest
			if action != "schedule" && action != "send after schedule" {
				r.Policy.Schedule = routing.Off
				r.Policy.Fail = routing.Auto
				r.Policy.Probe = true
				r.Policy.Return = action == "auto return"
				r.session = routeSession{Kind: "fail", Current: a, Original: b, Recovered: true}
			}
			var clients int
			s.options.AIProvider = func(p store.Provider) llm.Provider { clients++; return quietModel{"ok"} }
			probe := action == "probe" || action == "probe in flight"
			if probe {
				r.session.Recovered = false
				if action == "probe in flight" {
					s.routeProbe(b)
				}
			} else {
				s.routeIdle()
				if r.pending == nil || r.pending.target != b {
					t.Fatalf("missing prompt: %+v", r.pending)
				}
			}
			send := action == "send after schedule" || action == "send after return"
			if send {
				s.routeAccept(r.pending, false)
				if s.routeCurrent() != b {
					t.Fatal("failed to switch before disabling model")
				}
			}
			if err := other.SetModelEnabled(b.ID, b.Name, false); err != nil {
				t.Fatal(err)
			}
			switch {
			case probe:
				if action == "probe" {
					s.routeProbe(b)
				}
				end := time.Now().Add(3 * time.Second)
				for r.probing[b] && time.Now().Before(end) {
					s.Wake()
					time.Sleep(time.Millisecond)
				}
				if r.probing[b] || r.session.Recovered || r.session.Attempts != 0 || (action == "probe" && clients != 0) || (action == "probe in flight" && clients != 1) {
					t.Fatalf("probe clients=%d session=%+v", clients, r.session)
				}
			case send:
				s.ai.input.Insert("test")
				if s.aiSend() || clients != 0 {
					t.Fatal("sent to disabled pinned model")
				}
			default:
				s.routeAccept(r.pending, action == "auto return")
				if r.pending != nil || s.routeCurrent() != a || len(r.session.Switches) != 0 {
					t.Fatalf("accepted stale prompt: %+v", r.session)
				}
			}
		})
	}
}

func TestAIRouteCrossWindowBeforeIdle(t *testing.T) {
	for _, kind := range []string{"time", "return"} {
		t.Run(kind, func(t *testing.T) {
			s, a, b := routeTestWindow(t)
			r := &s.ai.routes
			r.Policy.Schedule = routing.Suggest
			if kind == "return" {
				r.Policy.Schedule = routing.Off
				r.Policy.Fail = routing.Auto
				r.Policy.Probe = true
				r.session = routeSession{Kind: "fail", Current: a, Original: b, Recovered: true}
			}
			other := routeOtherWindow(t, s)
			if err := other.SetModelEnabled(b.ID, b.Name, false); err != nil {
				t.Fatal(err)
			}
			s.routeIdle()
			if r.pending != nil || r.session.Period != "" || r.session.Dismissed {
				t.Fatal("offered or consumed unavailable target")
			}
			if err := other.SetModelEnabled(b.ID, b.Name, true); err != nil {
				t.Fatal(err)
			}
			s.loadRoutes()
			s.routeIdle()
			if r.pending == nil || r.pending.target != b || r.pending.kind != kind {
				t.Fatalf("target not reconsidered: %+v", r.pending)
			}
		})
	}
}

// A v1 key stays in memory until the vault can accept it. Simulate a
// second window editing the same provider without reloading the first.
func TestAIRouteLegacyKey(t *testing.T) {
	s, a, b := routeTestWindow(t)
	const key = "test-only-v1-key"
	var authenticated atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "missing credentials", http.StatusUnauthorized)
			return
		}
		authenticated.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	s.options.AIProvider = nil
	raw, err := sql.Open("sqlite", s.options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.Exec(`UPDATE providers SET api_key=?,has_key=1,base_url=? WHERE id=?`, key, srv.URL+"/v1", b.ID); err != nil {
		t.Fatal(err)
	}
	vault := s.secrets.vault
	s.secrets.vault = nil
	defer func() { s.secrets.vault = vault }()
	s.reloadAI()
	s.routePin(a)
	cached, ok := s.aiProviderByID(b.ID)
	if !ok || cached.APIKey != key {
		t.Fatal("legacy key not adopted")
	}
	other := routeOtherWindow(t, s)
	r := &s.ai.routes
	r.Policy.Schedule = routing.Off
	wait := func(done func() bool) {
		t.Helper()
		end := time.Now().Add(4 * time.Second)
		for !done() {
			s.Wake()
			if time.Now().After(end) {
				t.Fatal("timed out")
			}
			time.Sleep(time.Millisecond)
		}
	}
	s.routeProbe(b)
	wait(func() bool { return !r.probing[b] })
	if authenticated.Load() != 1 {
		t.Fatal("probe did not use legacy key")
	}
	run := &aiRun{open: -1}
	s.ai.run = run
	q := &routePrompt{kind: "fail", source: a, target: b, run: run, reply: make(chan routeReply, 1)}
	r.pending = q
	s.routeAccept(q, false)
	s.ai.run = nil
	if len(q.reply) != 1 || (<-q.reply).keyed.APIKey != key {
		t.Fatal("retry lost legacy key")
	}
	s.ai.input.Insert("test")
	if !s.aiSend() {
		t.Fatal(s.ai.notice)
	}
	wait(func() bool { return s.ai.run == nil })
	if authenticated.Load() != 2 {
		t.Fatal("routed send lost legacy key")
	}
	for _, change := range []string{"endpoint", "proxy", "protocol", "removed key", "migration"} {
		t.Run(change, func(t *testing.T) {
			p := cached
			p.APIKey = ""
			switch change {
			case "endpoint":
				p.BaseURL = "https://changed.invalid/v1"
			case "proxy":
				p.ProxyURL = "http://proxy.invalid"
			case "protocol":
				p.Kind = store.KindAnthropic
			case "removed key":
				p.HasKey = false
			case "migration":
				if err := other.ClearLegacyKey(b.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := other.SaveProvider(p); err != nil {
				t.Fatal(err)
			}
			fresh, valid := s.routeTarget(b)
			if fresh.APIKey != "" {
				t.Fatal("reused stale legacy key")
			}
			if change != "migration" && valid {
				t.Fatal("accepted incompatible legacy credentials")
			}
			if change == "migration" && (!valid || !fresh.HasKey) {
				t.Fatal("expected normal vault lookup after migration")
			}
		})
	}
}
