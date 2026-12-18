package store

import (
	"motty/internal/ai/contextmgr"
	"testing"
)

func TestCheckpoint(t *testing.T) {
	s, _ := openTemp(t)
	c, _ := s.CreateConversation("x", "")
	s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: "hello"})
	rev, err := s.CheckpointRevision(c.ID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	cp := contextmgr.Checkpoint{Count: 1, Summary: "hi"}
	if e := s.CommitCheckpoint(c.ID, rev, cp); e != nil {
		t.Fatal(e)
	}
	s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: "again"})
	if e := s.CommitCheckpoint(c.ID, rev, cp); e == nil {
		t.Fatal("stale")
	}
	if got, e := s.Checkpoint(c.ID); e != nil || got.Summary != "hi" {
		t.Fatal(got, e)
	}
	s.db.Exec("UPDATE messages SET text='changed' WHERE conversation_id=?", c.ID)
	if got, _ := s.Checkpoint(c.ID); got.Count != 0 {
		t.Fatal("changed prefix")
	}
}

func TestCheckpointRejectsInPlaceEdit(t *testing.T) {
	s, _ := openTemp(t)
	c, _ := s.CreateConversation("x", "")
	s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: "before"})
	rev, e := s.CheckpointRevision(c.ID, 1, 1)
	if e != nil {
		t.Fatal(e)
	}
	s.db.Exec("UPDATE messages SET text='changed'")
	if e = s.CommitCheckpoint(c.ID, rev, contextmgr.Checkpoint{Count: 1, Summary: "summary"}); e != ErrStaleCheckpoint {
		t.Fatal(e)
	}
}
