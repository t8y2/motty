package workbench

import (
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func TestHistoryWriteSettlesBeforeResetAndRejectsLateResult(t *testing.T) {
	_, o := newWorld(t)
	posted := make(chan func(), 32)
	o.Post = func(fn func()) { posted <- fn }
	s := newTestState(t, o)
	db, err := s.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	s.ai.settings.keepHistory = true
	s.ai.historyStored = make([]int64, 2)
	s.aiPersist(&aiRun{}, []llm.Message{{Role: llm.RoleUser, Text: "ask"}, {Role: llm.RoleAssistant, Text: "answer"}}, 0)
	if s.ai.historyWrite == nil || s.ai.conv != 0 {
		t.Fatal("write ran inline")
	}
	s.aiResetConversation()
	list, err := db.Conversations("", 10)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	msgs, err := db.Messages(list[0].ID)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "answer" {
		t.Fatal(msgs, err)
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("no completion")
	}
	if s.ai.conv != 0 || len(s.ai.historyStored) != 0 {
		t.Fatal("old completion replaced new conversation")
	}
	s.aiOpenConversation(list[0].ID)
	s.ai.historyStored = append(s.ai.historyStored, 0)
	s.aiPersist(&aiRun{}, []llm.Message{{Role: llm.RoleAssistant, Text: "more"}}, 2)
	s.settleAIHistory()
	if s.ai.historyStored[2] <= msgs[1].ID {
		t.Fatal("lost the retry boundary")
	}
	s.aiClearHistory()
	if list, err := db.Conversations("", 10); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestHistoryWriteOnClose(t *testing.T) {
	_, o := newWorld(t)
	o.Post = func(func()) {}
	o.AIStorePath = t.TempDir() + "/ai.db"
	s := newTestState(t, o)
	if _, err := s.aiStore(); err != nil {
		t.Fatal(err)
	}
	s.ai.settings.keepHistory = true
	s.aiPersist(&aiRun{}, []llm.Message{{Role: llm.RoleUser, Text: "ask"}}, 0)
	s.Close()
	db, err := store.Open(o.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if cs, err := db.Conversations("", 10); err != nil || len(cs) != 1 {
		t.Fatal(cs, err)
	}
}
