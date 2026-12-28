package store

import (
	"errors"
	"strings"
	"testing"
)

func TestAppendTurnAtomicAndOrdered(t *testing.T) {
	s, _ := openTemp(t)
	input := []StoredMessage{{Role: "user", Text: "first"}, {Role: "assistant", Text: "second", ToolJSON: []byte("{}")}}
	session := ConversationSession{ProviderKind: "cli", SessionID: "a"}
	c, rows, err := s.AppendTurn(Conversation{Title: "turn"}, input, []ConversationSession{session})
	if err != nil || c.ID == 0 || len(rows) != 2 || rows[0].ID <= 0 || rows[1].ID <= rows[0].ID || input[0].ID != 0 {
		t.Fatalf("saved %+v %v", rows, err)
	}
	if sessions, err := s.ConversationSessions(c.ID); err != nil || len(sessions) != 1 || sessions[0].SessionID != "a" {
		t.Fatal(sessions, err)
	}
	input[1].Text = strings.Repeat("x", MaxTextBytes+1)
	if _, _, err = s.AppendTurn(c, input, nil); err == nil {
		t.Fatal("accepted oversize message")
	}
	if _, _, err = s.AppendTurn(Conversation{Title: "rolled back"}, input[:1], []ConversationSession{session, {}}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if list, err := s.Conversations("", 10); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	got, err := s.Messages(c.ID)
	if err != nil || len(got) != 2 || got[1].Text != "second" || got[1].ID != rows[1].ID || got[0].ToolJSON != nil {
		t.Fatal(got, err)
	}
}

func BenchmarkAppendTurn(b *testing.B) {
	for _, n := range []int{2, 8} {
		b.Run(string(rune('0'+n)), func(b *testing.B) {
			s, _ := openTemp(b)
			c, err := s.CreateConversation("turn", "")
			if err != nil {
				b.Fatal(err)
			}
			ms := make([]StoredMessage, n)
			for i := range ms {
				ms[i] = StoredMessage{Role: "assistant", Text: strings.Repeat("a", 512)}
			}
			for b.Loop() {
				if _, _, err := s.AppendTurn(c, ms, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
