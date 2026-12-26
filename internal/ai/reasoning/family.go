package reasoning

import (
	"regexp"
	"strconv"

	"motty/internal/ai/store"
)

var (
	// 否定守卫：明确标记为不思考、关闭思考或非推理版
	negativeGuardRegex = regexp.MustCompile(`(?i)(?:-non-reasoning|-no-think|-nothinking)\b`)

	// 显式通用语义线索：只要包含推理/思考相关词根，均判定为思考模型
	semanticClueRegex = regexp.MustCompile(`(?i)\b(?:reasoning|reasoner|thinking|thought|cot)\b|-(?:thinking|think)$`)

	// 1. OpenAI o-系列代际泛化：o1, o3, o4, o5... 及其 -mini, -preview 变体
	openAIORegex = regexp.MustCompile(`(?i)(?:^|[-_/])o[1-9](?:-mini|-preview)?(?:$|[-_/])`)

	// 2. DeepSeek 系列代际泛化：-r1, -r2, -r3... 或 deepseek-v4, deepseek-v5... 或 deepseek-flash
	deepSeekGenRegex = regexp.MustCompile(`(?i)(?:-(?:r\d+|reasoner)\b|^deepseek-(?:v[4-9]|flash))`)

	// 3. GLM 智谱代际：glm-<主版本>[.<次版本>]，及其 flash/flashx/turbo 变体。
	// 档位随代际变化，见 glmReasoning。
	glmGenRegex = regexp.MustCompile(`(?i)^glm-(\d+)(?:\.(\d+))?`)

	// 4. Google Gemini 代际泛化：gemini-3, gemini-4... 及其 flash, pro 变体
	geminiGenRegex = regexp.MustCompile(`(?i)^gemini-(?:[3-9]|\d{2,})`)

	// 5. Claude 代际泛化：claude-3.7, claude-3-7, claude-4... 思考代际
	claudeGenRegex = regexp.MustCompile(`(?i)^claude-(?:3[.-][7-9]|[4-9][.-])`)

	// 6. Qwen 阿里系列：qwq, qvq 等思考型号
	qwenGenRegex = regexp.MustCompile(`(?i)^(?:qwq|qvq)\b`)

	// 7. Qwen3 代际（含 qwen3.5、qwen3-coder、qwen3-vl 等变体）：混合思考，默认开启
	qwen3GenRegex = regexp.MustCompile(`(?i)^qwen3(?:[.\-_]|$)`)

	// 预分配各厂商标准阶梯配置，避免重复堆分配
	cfgOpenAIO = &store.ReasoningConfig{
		Levels:  []string{LevelLow, LevelMedium, LevelHigh},
		Default: LevelMedium,
	}
	cfgDeepSeek = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelDefault, LevelHigh},
		Default: LevelDefault,
	}
	cfgGLM52 = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelMinimal, LevelLow, LevelMedium, LevelHigh, LevelXHigh, LevelMax},
		Default: LevelMedium,
	}
	// GLM-4.5 到 5.1 没有 reasoning_effort，只有 thinking.type 开关：enabled
	// 让模型思考（4.7 起强制思考，更早代际自行判断），disabled 关闭。
	cfgGLMThinking = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelDefault},
		Default: LevelDefault,
	}
	// GLM-5.3 起思考恒开：API 只收 low/high/max，none/minimal/medium 等一律 400
	//（错误码 1210）。默认取 high——官方把 medium 映射到 high，与旧的默认深度一致。
	cfgGLMAlwaysThink = &store.ReasoningConfig{
		Levels:  []string{LevelLow, LevelHigh, LevelMax},
		Default: LevelHigh,
	}
	cfgGemini = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelMinimal, LevelLow, LevelMedium, LevelHigh},
		Default: LevelMedium,
	}
	// Claude thinking costs output tokens, so it is opt-in: the default is off.
	cfgClaude = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelLow, LevelMedium, LevelHigh, LevelXHigh, LevelMax},
		Default: LevelNone,
	}
	cfgQwen = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelDefault, LevelHigh},
		Default: LevelDefault,
	}
	// Qwen3 系列只有思考开关（关闭 / 模型默认）：接口不接受档位阶梯，
	// Ollama 等 OpenAI 兼容端点用 reasoning_effort "none" 关闭思考，
	// 默认留给模型自身设定（通常开启）。
	cfgQwen3 = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelDefault},
		Default: LevelDefault,
	}
	cfgSemantic = &store.ReasoningConfig{
		Levels:  []string{LevelNone, LevelLow, LevelMedium, LevelHigh},
		Default: LevelMedium,
	}
)

// InferReasoning 根据模型名称（支持各种复杂中转路径、tag 与修饰）
// 深度归一化并结合通用形态学与代际启发式规则推断其思考能力与推荐档位。
// 若判定不是推理模型，返回 nil。
func InferReasoning(rawName string) *store.ReasoningConfig {
	base := CanonicalBaseName(rawName)
	if base == "" {
		return nil
	}

	// 第一步：否定守卫 (Negative Guard)
	if negativeGuardRegex.MatchString(base) || negativeGuardRegex.MatchString(rawName) {
		return nil
	}

	// 第二步：各大主流厂商代际模式泛化匹配（提供专属精准档位）
	if openAIORegex.MatchString(base) {
		return cfgOpenAIO
	}

	if deepSeekGenRegex.MatchString(base) {
		return cfgDeepSeek
	}

	if glmGenRegex.MatchString(base) {
		return glmReasoning(base)
	}

	if geminiGenRegex.MatchString(base) {
		return cfgGemini
	}

	if claudeGenRegex.MatchString(base) {
		return cfgClaude
	}

	if qwenGenRegex.MatchString(base) {
		return cfgQwen
	}

	if qwen3GenRegex.MatchString(base) {
		return cfgQwen3
	}

	// 第三步：通用语义线索兜底（支持各类开源自建、私有微调或新厂商未知模型）
	if semanticClueRegex.MatchString(base) {
		return cfgSemantic
	}

	return nil
}

// glmReasoning 返回一个 GLM 模型实际接受的思考档位。
//
// reasoning_effort 在 GLM-5.2 及以后才存在，而且各代际接受的取值不同：
//   - 5.3 起（含 5.4、6 及 flash/flashx 变体）思考恒开，只接受 low/high/max；
//   - 5.2 接受完整阶梯，none/minimal 表示放弃思考；
//   - 4.5 到 5.1 没有档位，只有 thinking.type 开关，由 llm 层翻译成请求参数；
//   - 4.5 之前不支持思考模式。
//
// 返回 nil 表示这个代际没有思考可调，界面也就不显示思考水平。
func glmReasoning(base string) *store.ReasoningConfig {
	match := glmGenRegex.FindStringSubmatch(base)
	if match == nil {
		return nil
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return nil
	}
	minor := 0
	if match[2] != "" {
		if minor, err = strconv.Atoi(match[2]); err != nil {
			return nil
		}
	}
	switch {
	case major > 5 || (major == 5 && minor >= 3):
		return cfgGLMAlwaysThink
	case major == 5 && minor == 2:
		return cfgGLM52
	case major == 4 && minor >= 5, major == 5:
		return cfgGLMThinking
	default:
		return nil
	}
}
