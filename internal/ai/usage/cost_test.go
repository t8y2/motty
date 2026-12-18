package usage

import (
	"encoding/json"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"testing"
)

func TestSessionCost(t *testing.T) {
	var p modelcatalog.Prices
	if e := json.Unmarshal([]byte(`{"input":1.25,"output":10,"cache_read":0.125}`), &p); e != nil {
		t.Fatal(e)
	}
	u := llm.Usage{InputTokens: 328000, OutputTokens: 12000, CacheReadTokens: 192000}
	if n, ok := Cost(u, p); !ok || n != 314000000 {
		t.Fatal(n, ok)
	}
	p.Read = nil
	if _, ok := Cost(u, p); ok {
		t.Fatal("missing price")
	}
}

func TestUsageSnapshot(t *testing.T) {
	r := New("p", "m", "chat", llm.Usage{InputTokens: 100}, modelcatalog.Prices{})
	r.Context.System = 42
	r.Context.Tools = 21
	b, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	var got Record
	if e = json.Unmarshal(b, &got); e != nil || got.Context.System != 42 || got.Context.Tools != 21 {
		t.Fatal(e)
	}
}
