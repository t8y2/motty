package workbench

import (
	"encoding/json"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/usage"
	"strings"
	"testing"
)

func TestAIContextControls(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	if e := s.ai.store.SaveModels("p", []store.Model{{ProviderID: "p", Name: "gpt-x", Enabled: true}}); e != nil {
		t.Fatal(e)
	}
	s.reloadAI()
	s.ai.open = true
	s.ai.input.Insert("/")
	canvas, labels := paintAt(s, panelWide)
	if _, ok := canvas.HitBounds(hitAIUsage); ok {
		t.Fatal("empty welcome page shows a usage ring")
	}
	s.ai.items = []aiItem{{kind: aiUser, text: "hello"}}
	canvas, _ = paintAt(s, panelWide)
	if _, ok := canvas.HitBounds(hitAIUsage); !ok {
		t.Fatal("active conversation is missing its usage ring")
	}
	if !hasText(labels, "/compact") || !hasText(labels, "/usage") {
		t.Fatalf("menu missing %q", labels)
	}
	s.aiPanelKeyGesture(gfx.KeyEvent{Target: hitAIInput, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	if s.ai.input.String() != "/\n" {
		t.Fatalf("shift enter %q", s.ai.input.String())
	}
	s.ai.meter.cp.Count = 2
	s.ai.meter.cp.Times = 1
	s.ai.meter.cp.Released = 12345
	s.ai.meter.cp.Summary = "hidden-checkpoint"
	s.runCommand("/usage")
	_, labels = paintAt(s, panelWide)
	if !hasText(labels, s.messages.AISettings.UsageCommand) {
		t.Fatalf("missing usage panel: %q", labels)
	}
	for tab, label := range []string{strings.Split(s.messages.AISettings.UsageLabels, "|")[11], strings.Split(s.messages.AISettings.UsageLabels, "|")[7], s.compactText(8)} {
		s.ai.meter.tab = tab
		_, texts := paintAt(s, panelWide)
		for _, text := range texts {
			if strings.Contains(text, "12,345 tokens") || strings.Contains(text, "hidden-checkpoint") || text == "Summary" || text == "摘要" {
				t.Fatalf("tab %d exposed compaction details: %q", tab, text)
			}
		}
		if !hasText(texts, label) {
			t.Fatalf("tab %d missing %q: %v", tab, label, texts)
		}
	}
	s.ai.meter.open = false
	s.ai.open = false
	s.ai.cfg.selected = "p"
	s.activeSection = sectionSettings
	s.selectSettingsCategory(settingsAssistant)
	s.Click(hitAISetModelReasoning.At(0))
	clickSettingsChoice(t, s, strings.Split(s.messages.AISettings.ContextTabs, "|")[1])
	if s.ai.cfg.limits.tab != 1 {
		t.Fatal("context tab did not open")
	}
	canvas, labels = paintAt(s, gfx.Size{Width: 1400, Height: 3200})
	if _, ok := canvas.HitBounds(hitAIModelLimit.At(7)); ok || strings.Contains(strings.Join(labels, " "), "models.dev") {
		t.Fatalf("unexpected catalog controls: %q", labels)
	}
	if _, ok := canvas.HitBounds(hitAIModelLimit.At(0)); !ok {
		t.Fatal("missing context field")
	}
}

func TestUsageHintUsesCompactTokenCounts(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	s.ai.meter.snap.Used = 105872
	s.ai.meter.snap.Window = 258000
	hint := s.usageHint()
	if !strings.Contains(hint, "106k") || !strings.Contains(hint, "258k") {
		t.Fatalf("usage hint is not compact: %q", hint)
	}
	if strings.Contains(hint, "105,872") || strings.Contains(hint, "258,000") {
		t.Fatalf("usage hint contains raw token counts: %q", hint)
	}
}

func TestCostUsesModelNameInsteadOfConnection(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	provider := s.ai.providers[0]
	provider.BaseURL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	s.ai.providers[0] = provider
	if err := json.Unmarshal([]byte(`{"deepseek":{"models":{"deepseek-flash":{"canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0.15,"output":0.60,"cache_read":0.003}}}},"alibaba-token-plan-cn":{"models":{"deepseek-v4.1-flash-1017":{"canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0,"output":0}}}}}`), &s.ai.catalog.data); err != nil {
		t.Fatal(err)
	}

	info, err := s.modelLimits(provider, "deepseek-v4.1-flash-1017")
	if err != nil || !info.Cost.FromCatalog || info.Cost.Input == nil || info.Cost.Output == nil {
		t.Fatalf("model prices not resolved: %+v, error %v", info.Cost, err)
	}
	newRecord := usage.New("p", "deepseek-v4.1-flash-1017", "chat", llm.Usage{InputTokens: 1000000, OutputTokens: 1000000}, info.Cost)
	if !newRecord.Complete || s.costText([]usage.Record{newRecord}) != "≈ $0.7500" {
		t.Fatalf("catalog price was not applied: %+v, %q", newRecord, s.costText([]usage.Record{newRecord}))
	}
	oldRecord := usage.Record{Provider: "p", Model: "deepseek-v4.1-flash-1017", Tokens: llm.Usage{InputTokens: 1000000, OutputTokens: 1000000}, Complete: true}
	if got := s.costText([]usage.Record{oldRecord}); got != "≈ $0.7500" {
		t.Fatalf("legacy usage did not use current catalog price: %q", got)
	}
}
