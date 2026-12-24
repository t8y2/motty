package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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

func modelHelper(t *testing.T, kind, mode string) command {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return command{program: exe, args: []string{"-test.run=^TestModelDiscoveryHelper$", "--", kind, mode}, env: []string{"MOTTY_MODEL_HELPER=1", "GORACE=atexit_sleep_ms=0"}}
}

func TestModelDiscoveryHelper(t *testing.T) {
	if os.Getenv("MOTTY_MODEL_HELPER") != "1" {
		return
	}
	defer os.Exit(0)
	args := os.Args
	i := slices.Index(args, "--")
	kind, mode, args := args[i+1], args[i+2], args[i+3:]
	wd, _ := os.Getwd()
	if !strings.HasPrefix(filepath.Base(wd), "motty-cli-models-") && !strings.HasPrefix(filepath.Base(wd), "motty-codex-models-") {
		os.Exit(5)
	}
	if path := os.Getenv("MOTTY_MODEL_DIR_RECORD"); path != "" {
		_ = os.WriteFile(path, []byte(wd), 0600)
	}
	if slices.Contains(args, "--help") {
		if mode == "help-fail" {
			os.Exit(2)
		}
		if mode == "unsupported" {
			fmt.Println("Usage: agent")
			return
		}
		if kind == store.KindQoderCLI {
			flags := adapters[store.KindQoderCLI].required
			for _, flag := range flags {
				if mode != "missing-isolation" || flag != "--strict-mcp-config" {
					fmt.Println("  " + flag)
				}
			}
		}
		fmt.Println("  --input-format <format>\n  --output-format <format>\n  --list-models\n  --mode <mode>\n  app-server  Run server\n  models  List models")
		return
	}
	if kind == store.KindKiroCLI && slices.Contains(args, "whoami") {
		if mode == "signed-out" {
			fmt.Println(`{"account":null}`)
			os.Exit(1)
		}
		if mode == "whoami-broken" {
			os.Exit(2)
		}
		fmt.Println(`{"accountType":"BuilderId","region":"us-east-1"}`)
		return
	}
	if kind == store.KindKiroCLI && slices.Contains(args, "--list-models") {
		// Headless listing is the only one that must never start a device login.
		if mode == "signed-out" || !slices.Contains(args, "chat") || !slices.Contains(args, "--no-interactive") || !slices.Contains(args, "json") {
			os.Exit(8)
		}
		if mode == "expired" {
			fmt.Fprintln(os.Stderr, "Not logged in. Set the KIRO_API_KEY environment variable or run `kiro-cli login` first.")
			os.Exit(1)
		}
		if mode == "prompting" {
			fmt.Println("Open this URL: https://example.com/start/#/device?user_code=AB-CD")
		}
		if mode == "prompting" || mode == "slow" {
			time.Sleep(time.Minute)
		}
		fmt.Println(`{"models":[{"model_name":"Chat One","model_id":"chat-one"},{"model_name":"chat-two","model_id":"chat-two"},{"model_name":"Duplicate","model_id":"chat-one"}]}`)
		return
	}
	if kind == store.KindOmpCLI && slices.Contains(args, "models") {
		if !slices.Contains(args, "--json") || !slices.Contains(args, "--no-extensions") {
			os.Exit(8)
		}
		fmt.Println(`{"models":[{"kind":"chat","selector":"chat-one","name":"Chat One"},{"kind":"chat","selector":"chat-two","name":"chat-two"},{"kind":"embedding","selector":"embed","name":"Embed"}]}`)
		return
	}
	if kind == store.KindAntigravityCLI && slices.Contains(args, "models") {
		foundGeminiDir := false
		for _, arg := range args {
			if strings.HasPrefix(arg, "--gemini_dir=") {
				foundGeminiDir = true
			}
		}
		if !foundGeminiDir {
			os.Exit(8)
		}
		if mode == "bad" {
			fmt.Println(`{"status":"ERROR","error":"PRIVATE_TOKEN"}`)
			return
		}
		fmt.Println(`{"conversation_id":"","status":"SUCCESS","response":"chat-one\tChat One\nchat-two\tChat Two\nchat-one\tDuplicate\n","command":{"name":"models","data":{"models":[{"id":"chat-one","label":"Chat One"},{"id":"chat-two","label":"Chat Two"}]}}}`)
		return
	}
	if slices.Contains(args, "--list-models") && kind == store.KindCursorCLI {
		if mode == "unsupported" {
			os.Exit(3)
		}
		fmt.Println("Available models\n\nauto - Auto (default)\ncomposer-2.5 - Composer 2.5 (current)\nchat-one - Chat One\n\nTip: use --model <id> to switch.")
		return
	}
	if slices.Contains(args, "list") && slices.Contains(args, "--json") {
		if kind == store.KindCodexCLI {
			fmt.Println(`[{"name":"foreign.server"}]`)
		} else {
			fmt.Println("[]")
		}
		return
	}
	if kind == store.KindCodexCLI && !slices.Contains(args, `mcp_servers={"foreign.server"={enabled=false}}`) {
		os.Exit(6)
	}
	if mode == "sleep" {
		time.Sleep(time.Minute)
		return
	}
	if mode == "oversized" {
		fmt.Println(strings.Repeat("x", maxLine+1))
		return
	}
	if mode == "bad" {
		fmt.Println(`{"error":{"message":"PRIVATE_TOKEN"},"id":1}`)
		return
	}
	if kind == store.KindOpenCodeCLI {
		if mode == "v2" && (!slices.Contains(args, "--standalone") || slices.Contains(args, "--pure")) {
			os.Exit(7)
		}
		if !slices.Contains(args, "models") {
			os.Exit(3)
		}
		fmt.Println("vendor/chat-one\nvendor/chat-two\nvendor/chat-one")
		return
	}
	if kind == store.KindQoderCLI {
		if !slices.Contains(args, "--list-models") {
			os.Exit(3)
		}
		fmt.Println("MODEL\nchat-one\nCustom chat (chat-two)\nchat-one")
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]json.RawMessage
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(3)
		}
		if _, ok := req["prompt"]; ok {
			os.Exit(4)
		}
		switch kind {
		case store.KindCodexCLI:
			var method string
			_ = json.Unmarshal(req["method"], &method)
			switch method {
			case "initialize":
				fmt.Printf("{\"id\":%s,\"result\":{}}\n", req["id"])
			case "initialized":
			case "model/list":
				if mode == "unsupported" || mode == "unsupported-rpc" {
					fmt.Printf("{\"id\":%s,\"error\":{\"code\":-32601,\"message\":\"Unsupported\"}}\n", req["id"])
					continue
				}
				var p struct {
					Cursor string `json:"cursor"`
				}
				_ = json.Unmarshal(req["params"], &p)
				if p.Cursor == "" {
					fmt.Printf("{\"id\":%s,\"result\":{\"data\":[{\"id\":\"ui-id\",\"model\":\"chat-one\"},{\"model\":\"hidden\",\"hidden\":true}],\"nextCursor\":\"next\"}}\n", req["id"])
				} else if mode == "cursor-loop" {
					fmt.Printf("{\"id\":%s,\"result\":{\"data\":[],\"nextCursor\":\"next\"}}\n", req["id"])
				} else {
					fmt.Printf("{\"id\":%s,\"result\":{\"data\":[{\"model\":\"chat-two\"},{\"model\":\"chat-one\"},{\"model\":\"bad id\"}],\"nextCursor\":null}}\n", req["id"])
				}
			default:
				os.Exit(4)
			}
		case store.KindClaudeCLI:
			if string(req["type"]) != `"control_request"` {
				os.Exit(4)
			}
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"motty-models","response":{"models":[{"value":"chat-one","displayName":"Chat One","description":"Chat One 5.5 · Example description · Example pricing"},{"value":"chat-two","displayName":"Chat Two"},{"value":"chat-one"}]}}}`)
		case store.KindCodeBuddyCLI:
			if string(req["type"]) != `"control_request"` {
				os.Exit(4)
			}
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"motty-models","response":{"models":[{"id":"chat-one","name":"Chat One"},{"id":"chat-two","name":"Chat Two"},{"id":"chat-one","name":"Duplicate"}],"currentModelId":"chat-one"}}}`)
		case store.KindPiCLI:
			if string(req["type"]) != `"get_available_models"` {
				os.Exit(4)
			}
			if mode == "unsupported" {
				fmt.Println(`{"type":"response","id":"motty-models","success":false,"error":"Unknown command: get_available_models"}`)
			} else {
				fmt.Println(`{"type":"response","command":"get_available_models","id":"motty-models","success":true,"data":{"models":[{"provider":"vendor","id":"chat-one"},{"provider":"vendor","id":"chat-two"}]}}`)
			}
		}
	}
}

func TestDiscoverCursorModels(t *testing.T) {
	got, err := discoverModels(t.Context(), store.KindCursorCLI, modelHelper(t, store.KindCursorCLI, "ok"))
	if err != nil || !slices.Equal(modelInfoIDs(got), []string{"default", "composer-2.5", "chat-one"}) {
		t.Fatalf("cursor models = %v, %v", got, err)
	}
}

func TestParseCursorModelsMapsAutoToDefault(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"Available models\n\nauto - Auto (default)\ncomposer-2.5 - Composer 2.5 (current)\n\nTip: use --model", []string{"default", "composer-2.5"}},
		{"Available models\n", nil},
		{"not a catalog", nil},
	} {
		got, err := parseCursorModels([]byte(tc.raw))
		if !slices.Equal(got, tc.want) || (len(tc.want) > 0 && err != nil) {
			t.Fatalf("parseCursorModels(%q) = %v, %v; want %v", tc.raw, got, err, tc.want)
		}
	}
}

func TestQoderModelListingUsesIDsRatherThanDisplayLabels(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"MODEL\nAuto\nCustom display name (vendor/chat-one)\n", []string{"Auto", "vendor/chat-one"}},
		{`[{"id":"vendor/chat-one"}]`, []string{"vendor/chat-one"}},
		{"MODEL\n", nil},
	} {
		got, err := parseQoderModels([]byte(tc.raw))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatal(tc.raw, got, err)
		}
	}
	if _, err := parseQoderModels([]byte("Failed to authenticate: PRIVATE_TOKEN")); err == nil || strings.Contains(err.Error(), "PRIVATE_TOKEN") {
		t.Fatal(err)
	}
	if _, err := parseQoderModels([]byte("MODEL\nCustom label (provider/a-long-id-that-was-shortened…)\n")); err == nil {
		t.Fatal("truncated selector was accepted")
	}
}

// TestQoderModelDiscoveryRequiresIsolation verifies that catalog lookup checks CLI capabilities itself.
func TestQoderModelDiscoveryRequiresIsolation(t *testing.T) {
	_, err := discoverModels(t.Context(), store.KindQoderCLI, modelHelper(t, store.KindQoderCLI, "missing-isolation"))
	if err == nil || !strings.Contains(err.Error(), "--strict-mcp-config") {
		t.Fatalf("Qoder discovery without --strict-mcp-config: %v", err)
	}
}

func TestDiscoverOpenCodeV2UsesStandaloneProfile(t *testing.T) {
	c := modelHelper(t, store.KindOpenCodeCLI, "v2")
	c.flavor = openCodeV2
	got, err := discoverModels(t.Context(), store.KindOpenCodeCLI, c)
	if err != nil || !slices.Equal(modelInfoIDs(got), []string{"default", "vendor/chat-one", "vendor/chat-two"}) {
		t.Fatal(got, err)
	}
	if got[1].DisplayName != "vendor/chat-one" || got[2].DisplayName != "vendor/chat-two" {
		t.Fatalf("OpenCode display labels = %+v", got)
	}
}

func TestDiscoverModelsForEveryCLI(t *testing.T) {
	for _, kind := range []string{store.KindCodexCLI, store.KindClaudeCLI, store.KindCodeBuddyCLI, store.KindOpenCodeCLI, store.KindPiCLI, store.KindQoderCLI, store.KindAntigravityCLI, store.KindKiroCLI, store.KindOmpCLI} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("USERPROFILE", t.TempDir())
			got, err := discoverModels(t.Context(), kind, modelHelper(t, kind, "ok"))
			want := []string{"default", "chat-one", "chat-two"}
			if kind == store.KindPiCLI || kind == store.KindOpenCodeCLI {
				want = []string{"default", "vendor/chat-one", "vendor/chat-two"}
			}
			if err != nil || !slices.Equal(modelInfoIDs(got), want) {
				t.Fatalf("models = %v, %v; want %v", got, err, want)
			}
			if kind == store.KindClaudeCLI && (got[1].DisplayName != "Chat One 5.5" || got[2].DisplayName != "") {
				t.Fatalf("Claude display labels = %+v", got)
			}
			if kind == store.KindCodeBuddyCLI && (got[1].DisplayName != "Chat One" || got[2].DisplayName != "Chat Two") {
				t.Fatalf("CodeBuddy display labels = %+v", got)
			}
			if kind == store.KindAntigravityCLI && (got[1].DisplayName != "Chat One" || got[2].DisplayName != "Chat Two") {
				t.Fatalf("Antigravity display labels = %+v", got)
			}
			if (kind == store.KindKiroCLI || kind == store.KindOmpCLI) && (got[1].DisplayName != "Chat One" || got[2].DisplayName != "") {
				t.Fatalf("Kiro display labels = %+v", got)
			}
		})
	}
}

func TestEveryCLIHasAModelDiscoveryAdapter(t *testing.T) {
	for kind := range adapters {
		if modelDiscoveryAdapters[kind] == nil {
			t.Errorf("%s has no model discovery adapter", kind)
		}
	}
}

func TestModelHelpExecutionFailureIsNotUnsupported(t *testing.T) {
	c := modelHelper(t, store.KindCodexCLI, "help-fail")
	if _, err := modelHelp(t.Context(), c, "app-server", "--help"); err == nil || errors.Is(err, ErrModelsUnsupported) {
		t.Fatal("execution failure swallowed as unsupported", err)
	}
}

func TestDiscoverModelsUnsupportedKeepsDefault(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	for _, kind := range []string{store.KindCodexCLI, store.KindClaudeCLI, store.KindCodeBuddyCLI, store.KindOpenCodeCLI, store.KindPiCLI, store.KindQoderCLI, store.KindAntigravityCLI} {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("USERPROFILE", t.TempDir())
		got, err := discoverModels(t.Context(), kind, modelHelper(t, kind, "unsupported"))
		if !errors.Is(err, ErrModelsUnsupported) || !slices.Equal(modelInfoIDs(got), []string{"default"}) {
			t.Fatal(kind, got, err)
		}
	}
}

func TestCodexUnsupportedModelListKeepsDefault(t *testing.T) {
	got, err := discoverModels(t.Context(), store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, "unsupported-rpc"))
	if !errors.Is(err, ErrModelsUnsupported) || !slices.Equal(modelInfoIDs(got), []string{"default"}) {
		t.Fatalf("unsupported model/list lost the default: %v, %v", got, err)
	}
}

func TestCodexFailedCatalogReturnsDefaultAndError(t *testing.T) {
	got, err := discoverModels(t.Context(), store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, "bad"))
	if !errors.Is(err, ErrModelDiscovery) || !slices.Equal(modelInfoIDs(got), []string{"default"}) {
		t.Fatalf("failed catalog lost the default or error: %v, %v", got, err)
	}
}

func TestCodexDiscoveryTimeoutKeepsDefault(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	got, err := discoverModels(ctx, store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, "sleep"))
	if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(modelInfoIDs(got), []string{"default"}) {
		t.Fatalf("timed out catalog lost the default or error: %v, %v", got, err)
	}
}

func TestCodexDiscoveryDirectoryFailureKeepsDefault(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, missing)
	}
	got, err := discoverModels(t.Context(), store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, "ok"))
	if err == nil || !slices.Equal(modelInfoIDs(got), []string{"default"}) {
		t.Fatalf("directory failure lost the default or error: %v, %v", got, err)
	}
}

func TestDiscoverModelsCleansUpAndRejectsCursorLoops(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "working-directory")
	t.Setenv("MOTTY_MODEL_DIR_RECORD", marker)
	_, err := discoverModels(t.Context(), store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, "cursor-loop"))
	if err == nil {
		t.Fatal("repeated cursor accepted")
	}
	dir, readErr := os.ReadFile(marker)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if _, err := os.Stat(string(dir)); !os.IsNotExist(err) {
		t.Fatal("discovery directory was not removed", err)
	}
}

// Explicit opt-in: read the installed CLI's current metadata only. This sends
// no model prompt and does not install, log in, or change a provider selection.
func TestInstalledCLIModelDiscovery(t *testing.T) {
	if os.Getenv("MOTTY_TEST_CLI_MODELS") != "1" {
		t.Skip("opt-in installed CLI model metadata check")
	}
	for _, kind := range []string{store.KindCodexCLI, store.KindClaudeCLI, store.KindCodeBuddyCLI, store.KindOpenCodeCLI, store.KindPiCLI, store.KindQoderCLI} {
		t.Run(kind, func(t *testing.T) {
			if _, err := ExecutablePath(kind, ""); err != nil {
				t.Skip("CLI not installed")
			}
			models, err := New(kind, "").Models(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(models) == 0 || models[0].ID != "default" {
				t.Fatal("default choice lost", models)
			}
			t.Logf("%d discovered model IDs; sample: %v", len(models)-1, models[:min(len(models), 6)])
		})
	}
}

func TestDiscoverModelsFailureIsBoundedAndSanitized(t *testing.T) {
	for _, mode := range []string{"sleep", "oversized", "bad"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err := discoverModels(ctx, store.KindCodexCLI, modelHelper(t, store.KindCodexCLI, mode))
			if err == nil || strings.Contains(err.Error(), "PRIVATE_TOKEN") || time.Since(start) > 4*time.Second {
				t.Fatal(err, time.Since(start))
			}
			if mode == "sleep" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		})
	}
}

func modelInfoIDs(models []llm.ModelInfo) []string {
	var ids []string
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids
}
