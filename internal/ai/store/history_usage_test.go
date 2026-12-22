package store

import (
	"motty/internal/ai/llm"
	"motty/internal/ai/usage"
	"strings"
	"testing"
)

func TestHistoryUsageSeparatesRecordedAndEstimated(t *testing.T) {
	db, _ := openTemp(t)
	recorded, err := db.CreateConversation("recorded", "")
	if err != nil {
		t.Fatal(err)
	}
	old, err := db.CreateConversation("old", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []StoredMessage{{Role: "user", Text: strings.Repeat("a", 30)}, {Role: "assistant", Text: strings.Repeat("中", 6)}} {
		if _, err := db.AppendMessage(old.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordUsage(recorded.ID, usage.Record{ID: "request", Tokens: llm.Usage{InputTokens: 100, OutputTokens: 20}}); err != nil {
		t.Fatal(err)
	}
	summaries, err := db.HistoryUsage([]int64{recorded.ID, old.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries[recorded.ID].Records) != 1 || summaries[recorded.ID].Estimated != (llm.Usage{}) {
		t.Fatalf("recorded: %+v", summaries[recorded.ID])
	}
	estimate := summaries[old.ID].Estimated
	if estimate.InputTokens <= 0 || estimate.OutputTokens <= 0 || len(summaries[old.ID].Records) != 0 {
		t.Fatalf("old: %+v", summaries[old.ID])
	}
}

func TestHistoryUsageEstimatesOnlyMessagesBeforeRecordedRequests(t *testing.T) {
	db, _ := openTemp(t)
	c, err := db.CreateConversation("mixed", "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.AppendMessage(c.ID, StoredMessage{Role: "user", Text: strings.Repeat("a", 30)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RecordUsage(c.ID, usage.Record{ID: "r", Created: first.Created.Add(1), Tokens: llm.Usage{InputTokens: 100}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendMessage(c.ID, StoredMessage{Role: "assistant", Text: strings.Repeat("b", 300)}); err != nil {
		t.Fatal(err)
	}
	all, err := db.HistoryUsage([]int64{c.ID})
	if err != nil {
		t.Fatal(err)
	}
	v := all[c.ID]
	if len(v.Records) != 1 || v.Estimated.InputTokens <= 0 || v.Estimated.OutputTokens != 0 {
		t.Fatalf("mixed: %+v", v)
	}
}
