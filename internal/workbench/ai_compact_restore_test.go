//go:build !windows

package workbench

import (
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/store"
	"testing"
)

func TestLegacyCheckpointRestoresGenericMarker(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	db := s.ai.store
	c, err := db.CreateConversation("legacy", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []store.StoredMessage{
		{Role: "user", Text: "first"}, {Role: "assistant", Text: "answer"},
		{Role: "user", Text: "second"}, {Role: "assistant", Text: "reply"},
	} {
		if _, err := db.AppendMessage(c.ID, message); err != nil {
			t.Fatal(err)
		}
	}
	rev, err := db.CheckpointRevision(c.ID, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CommitCheckpoint(c.ID, rev, contextmgr.Checkpoint{Count: 2, Summary: "old summary", Times: 2}); err != nil {
		t.Fatal(err)
	}
	s.aiOpenConversation(c.ID)
	var markers []int
	for i, item := range s.ai.items {
		if item.kind == aiCompacted {
			markers = append(markers, i)
			if item.text != s.compactText(6) || item.compactHint != "" {
				t.Fatalf("legacy marker: %+v", item)
			}
		}
	}
	if len(markers) != 1 || markers[0] == 0 || markers[0]+1 >= len(s.ai.items) ||
		s.ai.items[markers[0]-1].text != "answer" || s.ai.items[markers[0]+1].text != "second" || len(s.ai.history) != 4 {
		t.Fatalf("legacy items: %+v", s.ai.items)
	}
}
