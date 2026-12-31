package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func TestCursorTextKeepsPrintMode(t *testing.T) {
	dir := t.TempDir()
	c, err := buildCommand(store.KindCursorCLI, command{}, llm.Request{Model: "default"}, dir, "http://127.0.0.1:1/mcp", "token", nil, "motty_test")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(c.args, "-p") || !slices.Contains(c.args, "--stream-partial-output") || slices.Contains(c.args, "acp") || slices.Contains(c.args, "--model") {
		t.Fatal(c.args)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".cursor", "mcp.json"))
	if err != nil || !strings.Contains(string(raw), "motty_test") || !strings.Contains(string(raw), "Bearer token") {
		t.Fatal("missing print-mode MCP configuration", err)
	}
}

func TestCursorPictures(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, want string }{
		{"ok", ""}, {"old", "cli: images_unsupported"}, {"text-only", "cli: images_unsupported"},
		{"signed-out", "cli: login_required"}, {"no-tools", "cli: mcp_start_failed"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			req := imageConversation()
			req.Model = "chat-one"
			req.Tools = []llm.ToolSpec{{Name: "list_sessions"}}
			req.Messages[2].Images[0] = llm.Image{MediaType: llm.ImageGIF, Data: []byte("GIF89a-second")}
			dir := t.TempDir()
			base := command{program: exe, args: []string{"-test.run=^TestCursorACPHelper$", "--"}, env: []string{"MOTTY_CURSOR_HELPER=" + tc.mode, "GORACE=atexit_sleep_ms=0"}}
			endpoint, token, listed := newACPMCP(t)
			c, err := buildCommand(store.KindCursorCLI, base, req, dir, endpoint, token, nil, "motty_test")
			if err != nil {
				t.Fatal(err)
			}
			if c.input, err = sessionInput(req); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"image-1.png", "image-2.gif", filepath.Join(".cursor", "mcp.json")} {
				if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
					t.Fatal("unexpected file", path)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var events []llm.Event
			err = runCursorACP(ctx, c, "motty_test", endpoint, token, listed, conversationImages(req.Messages), func(e llm.Event) { events = append(events, e) })
			if tc.want != "" {
				if err == nil || err.Error() != tc.want || len(events) != 0 {
					t.Fatalf("got %v, events %v", err, events)
				}
				return
			}
			if err != nil || len(events) != 2 || events[0].Text != "seen" || events[1].Kind != llm.EventDone {
				t.Fatalf("got %v, events %v", err, events)
			}
		})
	}
}

// TestCursorACPHelper mirrors Cursor's lazy tools/list, after session/prompt.
func TestCursorACPHelper(t *testing.T) {
	mode := os.Getenv("MOTTY_CURSOR_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if slices.Contains(args, "--help") {
		var b [1]byte
		if n, _ := os.Stdin.Read(b[:]); n != 0 {
			os.Exit(1) // Capability checks must not receive the conversation.
		}
		if mode != "old" {
			fmt.Println("Start the Cursor Agent as an ACP (Agent Client Protocol) server")
		}
		return
	}
	if args[len(args)-1] != "acp" || slices.Contains(args, "-p") || !slices.Contains(args, "chat-one") || !slices.Contains(args, "--trust") {
		os.Exit(2)
	}
	for env, name := range map[string]string{"CURSOR_CONFIG_DIR": "config", "CURSOR_DATA_DIR": "data"} {
		got, err := os.Stat(os.Getenv(env))
		want, e := os.Stat(name)
		if err != nil || e != nil || !os.SameFile(got, want) {
			os.Exit(3)
		}
	}
	raw, err := os.ReadFile(filepath.Join(".cursor", "cli.json"))
	if err != nil {
		os.Exit(4)
	}
	for _, rule := range []string{"Mcp(motty_test:list_sessions)", "Shell(*)", "Read(*)", "Write(*)", "WebFetch(*)"} {
		if !strings.Contains(string(raw), rule) {
			os.Exit(4)
		}
	}
	in := json.NewDecoder(os.Stdin)
	var endpoint, token string
	for {
		var msg struct {
			ID     int
			Method string
			Params struct {
				Servers []struct {
					Name, URL string
					Headers   []struct{ Name, Value string }
				} `json:"mcpServers"`
				Prompt []struct{ Type, Text, MimeType, Data string }
			}
		}
		if in.Decode(&msg) != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":1,"agentCapabilities":{"mcpCapabilities":{"http":true},"promptCapabilities":{"image":%t}}}}`+"\n", msg.ID, mode != "text-only")
		case "session/new":
			if mode == "signed-out" {
				fmt.Printf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32000,"message":"Authentication required"}}`+"\n", msg.ID)
				continue
			}
			s := msg.Params.Servers
			if len(s) != 1 || s[0].Name != "motty_test" || len(s[0].Headers) != 1 || s[0].Headers[0].Name != "Authorization" {
				os.Exit(5)
			}
			endpoint, token = s[0].URL, strings.TrimPrefix(s[0].Headers[0].Value, "Bearer ")
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"sessionId":"s1"}}`+"\n", msg.ID)
		case "session/prompt":
			p := msg.Params.Prompt
			if len(p) != 3 || p[0].Type != "text" || !strings.Contains(p[0].Text, "again") ||
				p[1].Type != "image" || p[1].MimeType != llm.ImagePNG || p[1].Data != base64.StdEncoding.EncodeToString(testPNG) ||
				p[2].Type != "image" || p[2].MimeType != llm.ImageGIF || p[2].Data != base64.StdEncoding.EncodeToString([]byte("GIF89a-second")) {
				os.Exit(6)
			}
			if mode != "no-tools" && acpListTools(endpoint, token) != nil {
				os.Exit(7)
			}
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"seen"}}}}`)
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"stopReason":"end_turn"}}`+"\n", msg.ID)
		}
	}
}
