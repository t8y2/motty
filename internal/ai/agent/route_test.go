package agent

import (
	"context"
	"errors"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"reflect"
	"testing"
)

func TestRouteCheckpoint(t *testing.T) {
	first := &fakeProvider{turns: []turn{{events: []llm.Event{call("c", tools.NameTerminalExec, lsArgs), done(5, 1)}}, {err: errors.New("quota")}}}
	next := &fakeProvider{turns: []turn{{events: []llm.Event{text("done"), done(6, 2)}}}}
	b := &fakeBackend{}
	cfg := newCfg(first, b, true)
	cfg.RetryModel = func(ctx context.Context, e error, partial bool) (llm.Provider, string, string, bool) {
		if partial || e.Error() != "quota" {
			t.Fatal(e)
		}
		return next, "new", "", true
	}
	_, emit := collect()
	m, err := Run(context.Background(), cfg, nil, "run", emit)
	if err != nil || len(b.execs) != 1 || len(m) != 4 || len(next.reqs) != 1 || next.reqs[0].Model != "new" || !reflect.DeepEqual(next.reqs[0].Messages, first.reqs[1].Messages) {
		t.Fatalf("replayed or lost checkpoint: %v %+v", err, m)
	}
}
