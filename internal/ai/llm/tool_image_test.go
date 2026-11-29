package llm

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

// toolImageRequest is a round of two tool calls, the first of which returned a
// picture, followed by nothing: the model is asked to go on from them.
func toolImageRequest() Request {
	return Request{Model: "m", Messages: []Message{
		{Role: RoleUser, Text: "look at the desktop"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "a", Name: "desktop_screenshot", Arguments: "{}"},
			{ID: "b", Name: "list_sessions", Arguments: "{}"},
		}},
		{Role: RoleTool, ToolCallID: "a", Text: "screen 1920x1080", Images: []Image{{MediaType: ImagePNG, Data: pngHeader}}},
		{Role: RoleTool, ToolCallID: "b", Text: "1: desk"},
	}}
}

func TestAnthropicPutsAToolsPictureInItsResult(t *testing.T) {
	body, err := (&anthropic{}).buildBody(toolImageRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct {
			Role    string            `json:"role"`
			Content []json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	results := got.Messages[len(got.Messages)-1]
	if results.Role != "user" || len(results.Content) != 2 {
		t.Fatalf("tool results = %s", body)
	}
	var first struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
		Content   []struct {
			Type   string `json:"type"`
			Text   string `json:"text"`
			Source struct {
				MediaType string `json:"media_type"`
				Data      string `json:"data"`
			} `json:"source"`
		} `json:"content"`
	}
	if err := json.Unmarshal(results.Content[0], &first); err != nil {
		t.Fatalf("a result with a picture: %v in %s", err, results.Content[0])
	}
	if first.Type != "tool_result" || first.ToolUseID != "a" || len(first.Content) != 2 ||
		first.Content[0].Text != "screen 1920x1080" || first.Content[1].Type != "image" ||
		first.Content[1].Source.Data != base64.StdEncoding.EncodeToString(pngHeader) {
		t.Fatalf("result with a picture = %s", results.Content[0])
	}
	var second struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(results.Content[1], &second); err != nil || second.Content != "1: desk" {
		t.Fatalf("a result of text alone is no longer a string: %s", results.Content[1])
	}
}

func TestResponsesPutsAToolsPictureInItsOutput(t *testing.T) {
	body, err := (&openAIResponses{}).buildBody(toolImageRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Input []struct {
			Type   string          `json:"type"`
			CallID string          `json:"call_id"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	outputs := map[string]json.RawMessage{}
	for _, item := range got.Input {
		if item.Type == "function_call_output" {
			outputs[item.CallID] = item.Output
		}
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if err := json.Unmarshal(outputs["a"], &parts); err != nil || len(parts) != 2 || parts[0].Type != "input_text" ||
		parts[1].Type != "input_image" || parts[1].ImageURL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngHeader) {
		t.Fatalf("output with a picture = %s", outputs["a"])
	}
	var text string
	if err := json.Unmarshal(outputs["b"], &text); err != nil || text != "1: desk" {
		t.Fatalf("output of text alone = %s", outputs["b"])
	}
}

// Chat Completions takes only text in a tool message: the pictures follow the
// round's tool messages, so every call is still answered by the message right
// after it.
func TestChatCompletionsSendsAToolsPictureAfterTheRound(t *testing.T) {
	body, err := (&openAI{}).buildBody(toolImageRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct {
			Role       string          `json:"role"`
			ToolCallID string          `json:"tool_call_id"`
			Content    json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	n := len(got.Messages)
	if n < 3 || got.Messages[n-3].ToolCallID != "a" || got.Messages[n-2].ToolCallID != "b" || got.Messages[n-1].Role != "user" {
		t.Fatalf("messages = %s", body)
	}
	var text string
	if json.Unmarshal(got.Messages[n-3].Content, &text) != nil || text != "screen 1920x1080" {
		t.Fatalf("tool message = %s", got.Messages[n-3].Content)
	}
	var parts []struct {
		Type     string `json:"type"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(got.Messages[n-1].Content, &parts); err != nil || len(parts) != 2 || parts[1].Type != "image_url" ||
		parts[1].ImageURL.URL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngHeader) {
		t.Fatalf("pictures after the round = %s", got.Messages[n-1].Content)
	}
}

func TestOnlyUserAndToolMessagesCarryPictures(t *testing.T) {
	request := toolImageRequest()
	request.Messages[1].Images = []Image{{MediaType: ImagePNG, Data: pngHeader}}
	if _, err := (&anthropic{}).buildBody(request); err == nil {
		t.Fatal("an assistant message with a picture was accepted")
	}
}
