package store

import (
	"testing"
)

func TestDeleteMessagesFromKeepsEarlierMessagesAndBumpsUpdated(t *testing.T) {
	s, _ := openTemp(t)
	first, err := s.CreateConversation("first", "one")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateConversation("other", "two")
	if err != nil {
		t.Fatal(err)
	}
	appendOne := func(conversationID int64, role, text string) StoredMessage {
		t.Helper()
		message, err := s.AppendMessage(conversationID, StoredMessage{Role: role, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	appendOne(first.ID, "user", "first question")
	appendOne(first.ID, "assistant", "first answer")
	cut := appendOne(first.ID, "user", "second question")
	appendOne(first.ID, "assistant", "second answer")
	appendOne(first.ID, "user", "third question")
	otherMessage := appendOne(other.ID, "user", "other question")

	if _, err := s.Executor().Exec(`UPDATE conversations SET updated=1 WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteMessagesFrom(first.ID, cut.ID)
	if err != nil || deleted != 3 {
		t.Fatalf("DeleteMessagesFrom = %d, %v; want 3 messages", deleted, err)
	}
	messages, err := s.Messages(first.ID)
	if err != nil || len(messages) != 2 || messages[0].Text != "first question" || messages[1].Text != "first answer" {
		t.Fatalf("messages after truncation = %+v, %v", messages, err)
	}
	conversation, err := s.Conversation(first.ID)
	if err != nil || conversation.Updated.UnixNano() <= 1 {
		t.Fatalf("conversation after truncation = %+v, %v", conversation, err)
	}
	otherMessages, err := s.Messages(other.ID)
	if err != nil || len(otherMessages) != 1 || otherMessages[0].ID != otherMessage.ID {
		t.Fatalf("other conversation changed: %+v, %v", otherMessages, err)
	}

	// Repeating the truncation, including from a message already removed, is harmless.
	if deleted, err = s.DeleteMessagesFrom(first.ID, cut.ID); err != nil || deleted != 0 {
		t.Fatalf("repeated DeleteMessagesFrom = %d, %v; want 0, nil", deleted, err)
	}
	if deleted, err = s.DeleteMessagesFrom(first.ID, otherMessage.ID+100); err != nil || deleted != 0 {
		t.Fatalf("past-the-end DeleteMessagesFrom = %d, %v; want 0, nil", deleted, err)
	}
	if _, err = s.DeleteMessagesFrom(first.ID, 0); err != ErrInvalid {
		t.Fatalf("DeleteMessagesFrom with zero message = %v, want ErrInvalid", err)
	}

	// A conversation whose messages are all truncated remains until deleted explicitly.
	beforeFirst, err := s.Messages(first.ID)
	if err != nil || len(beforeFirst) == 0 {
		t.Fatalf("messages before clearing = %+v, %v", beforeFirst, err)
	}
	if deleted, err = s.DeleteMessagesFrom(first.ID, beforeFirst[0].ID); err != nil || deleted != int64(len(beforeFirst)) {
		t.Fatalf("DeleteMessagesFrom from first = %d, %v", deleted, err)
	}
	if messages, err = s.Messages(first.ID); err != nil || len(messages) != 0 {
		t.Fatalf("messages after clearing all = %+v, %v", messages, err)
	}
	if conversation, err = s.Conversation(first.ID); err != nil || conversation.Title != "first" {
		t.Fatalf("conversation after clearing all = %+v, %v", conversation, err)
	}
}
