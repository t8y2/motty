package store

import (
	"motty/internal/ai/usage"
	"testing"
)

func TestUsageLedger(t *testing.T) {
	s, _ := openTemp(t)
	c, _ := s.CreateConversation("x", "")
	for range 2 {
		if e := s.RecordUsage(c.ID, usage.Record{ID: "a", NanoUSD: 123}); e != nil {
			t.Fatal(e)
		}
	}
	rr, e := s.Usage(c.ID)
	if e != nil || len(rr) != 1 || rr[0].NanoUSD != 123 {
		t.Fatal(rr, e)
	}
}
