package reasoning

import (
	"reflect"
	"slices"
	"testing"

	"motty/internal/ai/store"
)

func TestReasoningLevels(t *testing.T) {
	for _, l := range AllLevels {
		if !IsValidLevel(l) {
			t.Errorf("level %q should be valid", l)
		}
	}
	if IsValidLevel("non-existent") {
		t.Errorf("non-existent level should not be valid")
	}
}

func TestNearestLevel(t *testing.T) {
	supported := []string{LevelNone, LevelLow, LevelHigh}

	// Exact match
	if got := NearestLevel(LevelLow, supported); got != LevelLow {
		t.Errorf("expected low, got %s", got)
	}

	// Distance match: medium -> high (or low)
	if got := NearestLevel(LevelMedium, supported); got != LevelLow && got != LevelHigh {
		t.Errorf("expected low or high for medium, got %s", got)
	}

	// Default fallback
	if got := NearestLevel(LevelDefault, supported); got != LevelLow {
		t.Errorf("expected low for default, got %s", got)
	}

	// Empty supported
	if got := NearestLevel(LevelHigh, nil); got != "" {
		t.Errorf("expected empty string, got %s", got)
	}
}

func TestFromModel(t *testing.T) {
	m := store.Model{
		Name: "o3-mini",
		Reasoning: &store.ReasoningConfig{
			Levels:  []string{LevelLow, LevelHigh},
			Default: LevelHigh,
		},
	}
	cfg, err := FromModel(m)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg == nil || !reflect.DeepEqual(cfg.Levels, []string{LevelLow, LevelHigh}) || cfg.Default != LevelHigh {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	badModel := store.Model{
		Reasoning: &store.ReasoningConfig{
			Levels: []string{"invalid_level"},
		},
	}
	if _, err := FromModel(badModel); err == nil {
		t.Errorf("expected error for invalid level")
	}
}

func TestInferReasoning(t *testing.T) {
	cases := []struct {
		model    string
		expected bool
	}{
		{"o1-preview", true},
		{"o3-mini", true},
		{"deepseek-r1", true},
		{"deepseek-reasoner", true},
		{"qwq-32b", true},
		{"claude-3-7-sonnet", true},
		{"deepseek-flash", true},
		{"deepseek-v4-flash", true},
		{"deepseek-v4-pro", true},
		{"gemini-3.1-flash-lite", true},
		{"gemini-3.5-flash-lite", true},
		{"glm-5.3", true},
		{"glm-5.3-flash", true},
		{"glm-4.7-flash", true},
		{"glm-4.5", true},
		// 中转平台前缀与量化后缀包装
		{"accounts/fireworks/models/deepseek-v4-flash:free", true},
		{"openrouter/openai/o3-mini", true},
		{"openrouter/google/gemini-3.5-flash-lite:nitro", true},
		{"custom-channel/glm-5.3-flash-int4", true},
		{"ollama/deepseek-r1:14b-q4_k_m", true},
		{"zai.glm-5.3", true},
		{"o1-preview (free)", true},
		// 未来代际泛化支持（代码未改动即自动支持未来代际）
		{"o5-mini", true},
		{"deepseek-v5-pro", true},
		{"glm-6.0", true},
		{"gemini-4-flash", true},
		// 通用语义线索与私有微调模型
		{"my-custom-model-cot", true},
		{"qwen-max-thinking", true},
		{"internal-service-reasoner", true},
		// 否定守卫
		{"deepseek-v4-non-reasoning", false},
		{"gemini-3-no-think", false},
		// 普通模型
		{"microsoft/microsoft-decision-1", false},
		{"gpt-4o", false},
		{"claude-3-5-sonnet", false},
		{"glm-4", false},
		{"qwen2.5:7b", false},
		{"qwen3guard:4b", false},
		// Qwen3 系列（本地 Ollama 等）
		{"qwen3:9b", true},
		{"qwen3:14b", true},
		{"qwen3.5:9b", true},
		{"qwen3-code:30b", true},
		{"qwen3-coder:30b", true},
		{"ollama/qwen3:30b-a3b-q4_k_m", true},
	}

	for _, c := range cases {
		cfg := InferReasoning(c.model)
		if (cfg != nil) != c.expected {
			t.Errorf("model %q infer reasoning got %v, expected %v", c.model, cfg != nil, c.expected)
		}
	}
}

// GLM 各代际接受的思考档位不同：5.3 起思考恒开，只接受 low/high/max，传入
// none/minimal/medium 等会被智谱拒绝（HTTP 400，错误码 1210）；5.2 接受完整
// 阶梯；5.1 及更早没有 reasoning_effort。界面只能列出模型真正接受的档位。
func TestGLMReasoningLevels(t *testing.T) {
	alwaysThink := []string{
		"glm-5.3",
		"glm-5.3-flash",
		"glm-5.3-flashx",
		"glm-5.4",
		"glm-6.0",
		"zai.glm-5.3",
		"custom-channel/glm-5.3-flash-int4",
	}
	for _, model := range alwaysThink {
		cfg := InferReasoning(model)
		if cfg == nil {
			t.Fatalf("%s: no reasoning config", model)
		}
		if want := []string{LevelLow, LevelHigh, LevelMax}; !slices.Equal(cfg.Levels, want) {
			t.Errorf("%s: levels = %v, want %v", model, cfg.Levels, want)
		}
		if !slices.Contains(cfg.Levels, cfg.Default) {
			t.Errorf("%s: default %q is not one of its levels", model, cfg.Default)
		}
	}

	if cfg := InferReasoning("glm-5.2"); cfg == nil {
		t.Fatal("glm-5.2: no reasoning config")
	} else if want := []string{LevelNone, LevelMinimal, LevelLow, LevelMedium, LevelHigh, LevelXHigh, LevelMax}; !slices.Equal(cfg.Levels, want) {
		t.Errorf("glm-5.2: levels = %v, want %v", cfg.Levels, want)
	}

	// 4.5 到 5.1 没有 reasoning_effort，只有 thinking.type 开关：界面给出
	// 关闭和模型默认两档，由 llm 层翻译成 thinking.type。
	for _, model := range []string{"glm-4.5", "glm-4.6", "glm-4.7", "glm-4.7-flash", "glm-4.7-flashx", "glm-5", "glm-5.1", "glm-5-turbo", "zai.glm-4.7"} {
		cfg := InferReasoning(model)
		if cfg == nil {
			t.Fatalf("%s: no reasoning config", model)
		}
		if want := []string{LevelNone, LevelDefault}; !slices.Equal(cfg.Levels, want) {
			t.Errorf("%s: levels = %v, want %v", model, cfg.Levels, want)
		}
		if cfg.Default != LevelDefault {
			t.Errorf("%s: default = %q, want %q", model, cfg.Default, LevelDefault)
		}
	}

	// 4.5 之前不支持思考模式，界面不该给出一组会被忽略的档位。
	for _, model := range []string{"glm-4", "glm-4-plus", "glm-4-flash"} {
		if cfg := InferReasoning(model); cfg != nil {
			t.Errorf("%s: got levels %v, want none", model, cfg.Levels)
		}
	}
}

// Qwen3 系列是开关式思考模型（Ollama 默认开启）：界面只给出「关闭」与
// 「默认」两档，避免发送接口不接受的中间档位。
func TestQwen3ReasoningLevels(t *testing.T) {
	for _, model := range []string{"qwen3", "qwen3:9b", "qwen3:14b", "qwen3.5:9b", "qwen3-code:30b", "qwen3-coder:30b", "qwen3-max", "ollama/qwen3:30b-a3b-q4_k_m"} {
		cfg := InferReasoning(model)
		if cfg == nil {
			t.Fatalf("%s: no reasoning config", model)
		}
		if want := []string{LevelNone, LevelDefault}; !slices.Equal(cfg.Levels, want) {
			t.Errorf("%s: levels = %v, want %v", model, cfg.Levels, want)
		}
		if cfg.Default != LevelDefault {
			t.Errorf("%s: default = %q, want %q", model, cfg.Default, LevelDefault)
		}
	}
}
