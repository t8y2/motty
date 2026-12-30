package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func TestAIHistoryExportSavedTranscript(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	const command = "printf 'ready\\n'"
	call := llm.ToolCall{
		ID: "exec", Name: tools.NameTerminalExec,
		Arguments:    `{"command":"printf 'ready\\n'","session":"private-session-id"}`,
		ExtraContent: json.RawMessage(`{"provider":"opaque-content"}`),
	}
	output := "terminal-result\n~~~\n"
	messages := []store.StoredMessage{
		{Role: "user", Text: "Check the service.\n\n[Terminal of test]\nprivate-context"},
		toStored(llm.Message{Role: llm.RoleAssistant, Text: "I will check.", ToolCalls: []llm.ToolCall{
			call, {ID: "read", Name: tools.NameToolOutputRead},
		}}),
		toStored(llm.Message{Role: llm.RoleTool, ToolCallID: "exec", Text: output}),
		toStored(llm.Message{Role: llm.RoleTool, ToolCallID: "read", Text: "retained-terminal-result"}),
		{Role: "tool", Text: "unidentified-output"},
		{Role: "assistant", Text: "**Service ready.**", Reasoning: "private-reasoning"},
	}
	c, saved, err := db.AppendTurn(store.Conversation{Title: "Staging [web]"}, messages, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range store.MaxListLimit {
		if _, err := db.CreateConversation("Another saved conversation", ""); err != nil {
			t.Fatal(err)
		}
	}

	var jsonFile bytes.Buffer
	if err := writeAIHistoryExport(&jsonFile, db, 0, aiExportJSON, false); err != nil {
		t.Fatal(err)
	}
	var archive struct {
		Version       int                    `json:"version"`
		Conversations []aiExportConversation `json:"conversations"`
	}
	if err := json.Unmarshal(jsonFile.Bytes(), &archive); err != nil {
		t.Fatal(err)
	}
	if archive.Version != 1 || len(archive.Conversations) != store.MaxListLimit+1 {
		t.Fatalf("version %d, exported %d conversations", archive.Version, len(archive.Conversations))
	}
	got := archive.Conversations[len(archive.Conversations)-1]
	if got.Title != c.Title || len(got.Messages) != 8 {
		t.Fatalf("saved conversation missing from archive: %+v", got)
	}
	for i, role := range []string{"user", "assistant", "tool_call", "tool_call", "tool_result", "tool_result", "tool_result", "assistant"} {
		if i >= len(got.Messages) || got.Messages[i].Role != role || !got.Messages[i].SavedAt.Equal(saved[0].Created) {
			t.Fatalf("message %d: %+v", i, got.Messages)
		}
	}
	if got.Messages[2].Command != command || got.Messages[4].CallID != call.ID || !got.Messages[4].OutputOmitted {
		t.Fatalf("command and result: %+v, %+v", got.Messages[2], got.Messages[4])
	}
	for _, hidden := range []string{"terminal-result", "unidentified-output", "private-context", "private-session-id", "opaque-content", "private-reasoning"} {
		if strings.Contains(jsonFile.String(), hidden) {
			t.Errorf("default JSON included %q", hidden)
		}
	}

	var markdown bytes.Buffer
	if err := writeAIHistoryExport(&markdown, db, c.ID, aiExportMarkdown, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Staging \\[web\\]", "Check the service.", "**Service ready.**", command, "~~~~\n" + output + "~~~~", "retained-terminal-result"} {
		if !strings.Contains(markdown.String(), want) {
			t.Errorf("Markdown missing %q", want)
		}
	}
	for _, hidden := range []string{"Another saved conversation", "private-context", "private-session-id", "opaque-content", "private-reasoning"} {
		if strings.Contains(markdown.String(), hidden) {
			t.Errorf("single conversation Markdown included %q", hidden)
		}
	}
	if err := writeAIHistoryExport(&markdown, db, store.MaxListLimit+2, aiExportMarkdown, false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("exporting a missing conversation: %v", err)
	}
}
