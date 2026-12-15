package llm

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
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

// anthropicUserBlocks builds req for the Messages API and returns the blocks of
// its last message, which must be the user's.
func anthropicUserBlocks(t *testing.T, req Request) []map[string]any {
	t.Helper()
	body, err := (&anthropic{}).buildBody(req)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	last := got.Messages[len(got.Messages)-1]
	if last.Role != "user" {
		t.Fatalf("last message = %s", body)
	}
	return last.Content
}

// A picture goes after the round's tool_result blocks, in the same message,
// not inside its result: some Anthropic-compatible gateways drop every picture
// inside a tool_result, and the model is then told of a screenshot it never
// sees. Each result keeps its words, as text alone, and each picture is named
// by the call that returned it.
func TestAnthropicSendsAToolsPictureAfterTheRound(t *testing.T) {
	blocks := anthropicUserBlocks(t, toolImageRequest())
	if len(blocks) != 5 {
		t.Fatalf("tool results = %v", blocks)
	}
	for index, want := range []struct{ id, text string }{{"a", "screen 1920x1080"}, {"b", "1: desk"}} {
		if blocks[index]["type"] != "tool_result" || blocks[index]["tool_use_id"] != want.id || blocks[index]["content"] != want.text {
			t.Fatalf("result %d = %v, want %s's words alone", index, blocks[index], want.id)
		}
	}
	if blocks[2]["type"] != "text" || blocks[2]["text"] != toolImagesNote {
		t.Fatalf("before the pictures = %v", blocks[2])
	}
	if blocks[3]["type"] != "text" || blocks[3]["text"] != fmt.Sprintf(anToolPictureFmt, "a") {
		t.Fatalf("the picture's call = %v", blocks[3])
	}
	source, _ := blocks[4]["source"].(map[string]any)
	if blocks[4]["type"] != "image" || source["data"] != base64.StdEncoding.EncodeToString(pngHeader) {
		t.Fatalf("picture = %v", blocks[4])
	}
}

// A user's words that follow a round come after its pictures: the API wants the
// tool_result blocks first, and the pictures belong to the round.
func TestAnthropicPutsARoundsPicturesBeforeTheUsersNextWords(t *testing.T) {
	req := toolImageRequest()
	req.Messages = append(req.Messages, Message{Role: RoleUser, Text: "and now?"})
	blocks := anthropicUserBlocks(t, req)
	var types []string
	for _, block := range blocks {
		types = append(types, block["type"].(string))
	}
	if got := strings.Join(types, " "); got != "tool_result tool_result text text image text" || blocks[5]["text"] != "and now?" {
		t.Fatalf("blocks = %s: %v", got, blocks)
	}
}

// Each round's pictures stay with that round: the first's come before the
// assistant turn that follows, and a system message within a round does not end
// it. A result that is a picture alone still answers its call.
func TestAnthropicKeepsEachRoundsPicturesWithIt(t *testing.T) {
	picture := []Image{{MediaType: ImagePNG, Data: pngHeader}}
	body, err := (&anthropic{}).buildBody(Request{Model: "m", Messages: []Message{
		{Role: RoleUser, Text: "look"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "a", Name: "desktop_screenshot", Arguments: "{}"}}},
		{Role: RoleTool, ToolCallID: "a", Images: picture},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "b", Name: "desktop_screenshot", Arguments: "{}"}, {ID: "c", Name: "list_sessions", Arguments: "{}"}}},
		{Role: RoleTool, ToolCallID: "b", Text: "screen", Images: picture},
		{Role: RoleSystem, Text: "a note"},
		{Role: RoleTool, ToolCallID: "c", Text: "1: desk"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	var shape []string
	for _, message := range got.Messages {
		var blocks []string
		for _, block := range message.Content {
			name := block["type"].(string)
			if call, ok := block["tool_use_id"].(string); ok {
				name += ":" + call
			}
			if call, ok := block["id"].(string); ok {
				name += ":" + call
			}
			blocks = append(blocks, name)
		}
		shape = append(shape, message.Role+"["+strings.Join(blocks, " ")+"]")
	}
	want := "user[text] assistant[tool_use:a] user[tool_result:a text text image] " +
		"assistant[tool_use:b tool_use:c] user[tool_result:b tool_result:c text text image]"
	if got := strings.Join(shape, " "); got != want {
		t.Fatalf("messages =\n%s\nwant\n%s", got, want)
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
