package workbench

import (
	"fmt"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/agent"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/store"
	"motty/internal/ai/usage"
	"sort"
	"strings"
)

type aiMeter struct {
	navigated bool
	cp        contextmgr.Checkpoint
	job       *compactJob
	queued    bool
	snap      contextmgr.Snapshot
	records   []usage.Record
	estimated llm.Usage // saved messages from before usage was recorded
	persisted int
	selected  int
	tab       int
	dismissed string
	open      bool
}

func usagePercent(n, window int) int {
	if window <= 0 {
		return -1
	}
	return min(100, n*100/window)
}
func (s *State) aiMeterRequest(cp contextmgr.Checkpoint) (llm.Request, modelcatalog.Limits, string, bool) {
	a := &s.ai
	p, ok := s.aiProviderByID(a.modelProvider)
	if !ok {
		return llm.Request{}, modelcatalog.Limits{}, "", false
	}
	m, err := s.modelLimits(p, a.modelName)
	if err != nil {
		return llm.Request{}, modelcatalog.Limits{}, "", false
	}
	uploads, attached := false, false
	for _, attachment := range a.attachments {
		uploads = uploads || attachment.upload
		attached = attached || !attachment.upload
	}
	target, extras, references := s.aiRequestTargets(a.input.String())
	system := s.aiSystemPrompt(target, extras, references...)
	sent := ""
	if attached {
		sent = attachedMarker
	}
	if aiHasAttachments(a.history, sent) {
		system += attachmentNote
	}
	req := agent.PreviewRequest(agent.Config{
		Model: a.modelName, System: system, Mode: a.mode,
		Tools: aiRequestTools(a.mode, a.cacheOutput, uploads), NoTools: a.answerOnly,
		MaxTokens: m.Limit.Output, ReasoningEffort: s.aiEffectiveReasoningEffort(),
	})
	req.Messages = cp.Apply(a.history)
	return req, m.Limit, p.ID, true
}

func (s *State) updateAIMeter() {
	a := &s.ai
	old := a.meter.snap
	req, limits, provider, ok := s.aiMeterRequest(a.meter.cp)
	if !ok {
		return
	}
	projection := contextmgr.Projection{Provider: provider, Anchor: old.Next, RebaseHeader: true}
	_, snap, _ := projection.Project(req, limits, !a.noPrune, false)
	if snap.Measured == 0 && a.meter.cp.Anchor != nil {
		projection.Anchor = a.meter.cp.Anchor
		_, snap, _ = projection.Project(req, limits, !a.noPrune, false)
	}
	if snap.Measured > 0 {
		snap.Next = projection.Anchor
	}
	snap.Summary = min(snap.Messages, contextmgr.Tokens(a.meter.cp.Summary))
	snap.Messages -= snap.Summary
	snap.Used = snap.Total()
	a.meter.snap = snap
}
func (s *State) flushUsage() {
	a := &s.ai
	m := &a.meter
	if !a.settings.keepHistory || a.store == nil || a.conv == 0 {
		return
	}
	for m.persisted < len(m.records) {
		if e := a.store.RecordUsage(a.conv, m.records[m.persisted]); e != nil {
			a.notice = e.Error()
			return
		}
		m.persisted++
	}
}
func (s *State) restoreUsage() {
	a := &s.ai
	a.meter = aiMeter{}
	var err error
	a.meter.cp, err = a.store.Checkpoint(a.conv)
	if err != nil {
		a.notice = err.Error()
	}
	summaries, e := a.store.HistoryUsage([]int64{a.conv})
	if e != nil {
		a.notice = e.Error()
		return
	}
	rr := summaries[a.conv].Records
	a.meter.estimated = summaries[a.conv].Estimated
	a.meter.persisted = len(rr)
	a.meter.records = rr
	for _, r := range rr {
		a.totalUsage = a.totalUsage.Add(r.Tokens)
		if r.Provider == a.modelProvider && r.Model == a.modelName && r.Kind != "compact" {
			a.meter.snap = r.Context
		}
	}
	s.updateAIMeter()
}
func (s *State) costText(records []usage.Record) string {
	return s.conversationCostText(store.ConversationUsage{Records: records}, make(map[[2]string]modelcatalog.Prices))
}

func (s *State) meterCostText() string {
	m := &s.ai.meter
	return s.conversationCostText(store.ConversationUsage{Records: m.records, Estimated: m.estimated}, make(map[[2]string]modelcatalog.Prices))
}

func (s *State) cachedUsagePrices(provider, name string, prices map[[2]string]modelcatalog.Prices) modelcatalog.Prices {
	key := [2]string{provider, name}
	if p, ok := prices[key]; ok {
		return p
	}
	p, _ := s.currentUsagePrices(provider, name)
	prices[key] = p
	return p
}

func (s *State) conversationCostText(v store.ConversationUsage, prices map[[2]string]modelcatalog.Prices) string {
	if len(v.Records) == 0 && v.Estimated == (llm.Usage{}) {
		return s.messages.AISettings.UsageUnavailable
	}
	var total int64
	complete := true
	for _, r := range v.Records {
		cost, priced := r.NanoUSD, r.Complete
		// Older records can have a completed estimate without a price snapshot.
		// Only those records need the current catalog as a fallback.
		if legacyUnpricedRecord(r) {
			p := s.cachedUsagePrices(r.Provider, r.Model, prices)
			cost, priced = usage.Cost(r.Tokens, p)
		}
		total += cost
		complete = complete && priced
	}
	if v.Estimated != (llm.Usage{}) {
		p := s.cachedUsagePrices(s.ai.modelProvider, s.ai.modelName, prices)
		n, ok := usage.Cost(v.Estimated, p)
		total += n
		complete = complete && ok
	}
	if !complete && total == 0 {
		return s.messages.AISettings.UsagePriceMissing
	}
	label := formatUsageCost(total)
	if !complete {
		label += " · " + s.messages.AISettings.UsagePartial
	}
	if v.Estimated != (llm.Usage{}) {
		label += " · " + s.messages.AISettings.UsageHistoryEstimate
	}
	return label
}

func formatUsageCost(n int64) string {
	if n > 0 && n < 100000 {
		value := strings.TrimRight(fmt.Sprintf("%.9f", float64(n)/1e9), "0")
		return "≈ $" + value
	}
	return fmt.Sprintf("≈ $%.4f", float64(n)/1e9)
}

func (s *State) usagePrices(record usage.Record) modelcatalog.Prices {
	if legacyUnpricedRecord(record) {
		if prices, ok := s.currentUsagePrices(record.Provider, record.Model); ok {
			return prices
		}
	}
	return record.Prices
}

func legacyUnpricedRecord(r usage.Record) bool {
	return r.Complete && r.NanoUSD == 0 && !hasModelPrices(r.Prices) && r.Tokens != (llm.Usage{})
}

func (s *State) currentUsagePrices(provider, name string) (modelcatalog.Prices, bool) {
	var overrides modelcatalog.Overrides
	if s.ai.store != nil {
		if v, err := s.ai.store.Overrides(provider, name); err == nil {
			overrides = v
		}
	}
	model := modelcatalog.Resolve(s.ai.catalog.data, "", name, overrides)
	return model.Cost, hasModelPrices(model.Cost)
}

func hasModelPrices(prices modelcatalog.Prices) bool {
	return prices.Input != nil || prices.Output != nil || prices.Read != nil || prices.Write != nil || prices.Long != nil || len(prices.Tiers) > 0
}

func compactTokenCount(n int) string {
	if n < 0 {
		return "−" + compactTokenCount(-n)
	}
	if n < 1000 {
		return groupDigits(n)
	}
	if n < 1_000_000 {
		thousands := (n + 500) / 1000
		if thousands < 1000 {
			return fmt.Sprintf("%dk", thousands)
		}
	}
	scale, suffix := 1_000_000.0, "M"
	if n >= 1_000_000_000 {
		scale, suffix = 1_000_000_000, "B"
	}
	value := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/scale), "0"), ".")
	return value + suffix
}
func (s *State) meterSnapshot() contextmgr.Snapshot {
	a := &s.ai
	v := a.meter.snap
	for _, att := range a.attachments {
		switch {
		case att.upload:
			v.Messages += 64
		case len(att.file.Image.Data) > 0:
			v.Messages += 2048
		default:
			v.Messages += contextmgr.Tokens(att.file.Text) + 12
		}
	}
	if a.input.RuneCount() > 0 && len(a.commands()) == 0 {
		v.Messages += 4 + contextmgr.Tokens(a.input.String())
	}
	v.Used += v.Messages - a.meter.snap.Messages
	return v
}
func (a *aiState) compacting() bool { return a.meter.job != nil || a.run != nil && a.run.compacting }

func usageRatio(used, window int) string {
	switch {
	case window <= 0:
		return "—"
	case used > 0 && used*100 < window:
		return "<1%"
	case used < window && used*100 > 99*window:
		return ">99%"
	default:
		return fmt.Sprintf("%d%%", min(100, (max(used, 0)*100+window/2)/window))
	}
}
func (s *State) usageHint() string {
	v := s.meterSnapshot()
	m := s.messages.AISettings
	labels := strings.Split(m.UsageLabels, "|")
	hint := m.UsageCommand + " · " + usageRatio(v.Used, v.Window)
	if v.Window > 0 {
		hint = m.UsageCommand + "\n" + fmt.Sprintf(m.UsageContextFmt, usageRatio(v.Used, v.Window), usageRatio(v.Window-v.Used, v.Window), compactTokenCount(v.Used), compactTokenCount(v.Window))
	}
	if !s.ai.hideCost && (len(s.ai.meter.records) > 0 || s.ai.meter.estimated != (llm.Usage{})) {
		hint += "\n" + labels[12] + " " + s.meterCostText()
	}
	return hint
}
func (s *State) declareUsageRing() {
	ui.Slot().Size(24, 24).Shrink(0).HitWith(hitAIUsage, "/usage", gfx.HitOptions{Role: gfx.RoleButton, Hint: s.usageHint()}).Draw(s.paintUsageRing)
}
func (s *State) paintUsageRing(d *ui.DrawContext) {
	v := s.meterSnapshot()
	pct := usagePercent(v.Used, v.Window)
	r := gfx.Rect{X: d.Rect.X + 4, Y: d.Rect.Y + 4, Width: 16, Height: 16}
	arc := func(angle float32, col gfx.Color) {
		b := d.Canvas.PathBuilder()
		start := float32(-90)
		if s.ai.compacting() && angle < 360 {
			start += float32(s.now().Seconds() * 360)
		}
		b.Arc(8, 8, 7, start, angle)
		d.Canvas.DrawPath(b.Path(16, 16), r, gfx.PathStyle{Stroke: col, StrokeWidth: 2, Cap: gfx.CapRound})
	}
	arc(360, s.pal.line)
	col := s.usageColor(pct)
	if s.ai.compacting() {
		arc(100, col)
		d.Canvas.RequestFrame()
		return
	}
	if pct < 0 {
		r.X += 5
		r.Y += 1
		d.Canvas.Label("?", r, gfx.TextStyle{Size: 10, Color: s.pal.muted})
		return
	}
	if v.Used > 0 && v.Window > 0 {
		arc(min(360, 360*float32(v.Used)/float32(v.Window)), col)
	}
}

func (s *State) usageColor(pct int) gfx.Color {
	switch {
	case pct >= 95:
		return s.pal.danger
	case pct >= 85:
		return gfx.RGB(235, 128, 30)
	case pct >= 70:
		return s.pal.warning
	default:
		return s.pal.accent
	}
}

func (m *aiMeter) show() {
	m.tab = 0
	m.open = true
}

func (s *State) declareUsagePanel() {
	a := &s.ai
	if !a.meter.open {
		return
	}
	v := s.meterSnapshot()
	m := s.messages.AISettings
	labels := strings.Split(m.UsageLabels, "|")
	tabs := strings.Split(m.UsageTabs, "|")
	dlg := ui.Dialog(ui.DialogSpec{Title: m.UsageCommand, Description: a.modelName, Width: 452, Layer: dialogLayer, Scope: dialogScope, CloseID: hitAIUsageClose})
	dlg.Body(func() {
		ui.Column().FillWidth().Gap(14).Children(func() {
			ui.Choice(&a.meter.tab, []int{0, 1, 2}, func(i int) string { return tabs[i] }).FillWidth()
			gap := float32(9)
			if a.meter.tab == 1 {
				gap = 5
			}
			ui.Column().FillWidth().MinHeight(210).Gap(gap).Children(func() {
				if a.meter.tab == 2 {
					s.declareMeterPreferences(labels[13])
					return
				}
				var u llm.Usage
				for _, r := range a.meter.records {
					u = u.Add(r.Tokens)
				}
				u = u.Add(a.meter.estimated)
				row := func(k, value string) {
					ui.Row().FillWidth().Gap(10).Items(ui.Center).Children(func() {
						ui.Text(k).Color(s.pal.muted).Ellipsis().Grow(1).MinWidth(0).LineHeight(aiSizes.smallLine + 2)
						ui.Text(value).Weight(gfx.WeightMedium).Shrink(0).LineHeight(aiSizes.smallLine + 2)
					})
				}
				divider := func() { ui.Column().FillWidth().Height(1).Background(s.pal.line) }
				if a.meter.tab == 1 {
					for i, n := range []int{v.System, v.Tools, v.Messages + v.Summary, v.Results} {
						row(labels[i+3], compactTokenCount(n))
					}
					row(labels[16], compactTokenCount(v.Used))
					ui.Text(labels[17]).Color(s.pal.muted).FontSize(aiSizes.small)
					if v.Measured > 0 {
						row(labels[14], compactTokenCount(v.Measured))
						row(labels[15], compactTokenCount(v.Used-v.Measured))
					}
					divider()
					for i, n := range []int{u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens} {
						row(labels[i+7], compactTokenCount(n))
					}
					if !a.hideCost && (len(a.meter.records) > 0 || a.meter.estimated != (llm.Usage{})) {
						divider()
						s.declareModelCosts(row)
					}
					return
				}
				ui.Column().FillWidth().Pad(14).Gap(10).Radius(radius.control).Background(s.pal.surfaceSoft).Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Gap(10).Children(func() {
						ui.Icon(lucideIcons[iconGauge]).Size(16, 16).Color(s.pal.muted)
						ui.Text(labels[0]).Grow(1)
						ui.Text(usageRatio(v.Used, v.Window)).FontSize(aiSizes.title + 4).Weight(gfx.WeightSemibold)
					})
					window, budget := "—", "—"
					if v.Window > 0 {
						window, budget = compactTokenCount(v.Window), compactTokenCount(v.Budget)
						ui.Slot().Height(6).FillWidth().Label(labels[0]).Draw(func(d *ui.DrawContext) {
							track := d.Rect
							d.Canvas.Rounded(track, 3, withAlpha(s.pal.muted, 0.24))
							if v.Used > 0 {
								track.Width = min(track.Width, max(3, track.Width*float32(v.Used)/float32(v.Window)))
								d.Canvas.Rounded(track, min(track.Width/2, 3), s.usageColor(usagePercent(v.Used, v.Window)))
							}
						})
					}
					row(labels[1], compactTokenCount(v.Used)+" / "+window)
					row(labels[2], budget)
				})
				tokens := compactTokenCount(u.InputTokens + u.OutputTokens)
				if a.meter.estimated != (llm.Usage{}) {
					tokens = "≈ " + tokens
				}
				row(labels[11], tokens)
				if !a.hideCost {
					row(labels[12], s.meterCostText())
				}
			})
		})
	})
	dlg.Footer(func() {
		if ui.Button(s.compactText(0)).Icon(lucideIcons[iconChevronsCollapse]).Secondary().Disabled(a.compacting()).Clicked() {
			a.meter.open = false
			ui.After(s.requestAICompact)
		}
		if ui.Button(m.UsageDone).Clicked() {
			a.meter.open = false
		}
	})
	if dlg.Dismissed() {
		a.meter.open = false
	}
}

func (s *State) declareModelCosts(row func(string, string)) {
	byModel := map[[2]string][]usage.Record{}
	modelCounts := map[string]int{}
	var keys [][2]string
	for _, r := range s.ai.meter.records {
		k := [2]string{r.Provider, r.Model}
		if _, ok := byModel[k]; !ok {
			keys = append(keys, k)
			modelCounts[r.Model]++
		}
		byModel[k] = append(byModel[k], r)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][1] == keys[j][1] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		records := byModel[k]
		label := k[1]
		if modelCounts[k[1]] > 1 {
			if p, ok := s.aiProviderByID(k[0]); ok && p.Name != "" && p.Name != p.ID {
				label = p.Name + " / " + label
			}
		}
		row(label, s.costText(records))
		if len(keys) == 1 {
			p := s.usagePrices(records[len(records)-1])
			source := s.messages.AISettings.UsagePriceMissing
			switch {
			case p.FromCatalog && p.Manual:
				source = "models.dev + " + s.compactText(12)
			case p.FromCatalog:
				source = "models.dev"
			case p.Manual:
				source = s.compactText(12)
			}
			row(s.compactText(11), source)
		}
	}
	if s.ai.meter.estimated != (llm.Usage{}) {
		row(s.ai.modelName, s.conversationCostText(store.ConversationUsage{Estimated: s.ai.meter.estimated}, make(map[[2]string]modelcatalog.Prices)))
	}
}

func (s *State) declareMeterPreferences(costLabel string) {
	a := &s.ai
	toggle := func(label, key string, setting *bool, invert bool) {
		ui.Row().FillWidth().Height(50).Items(ui.Center).Gap(10).Children(func() {
			ui.Text(label).Grow(1).Ellipsis()
			on := s.pageFlag(*setting != invert)
			if ui.Switch(on, "").Label(label).Small().Shrink(0).Changed() {
				value := *on != invert
				ui.After(func() {
					*setting = value
					if setting == &a.cacheOutput && !value && a.outputs != nil {
						a.outputs.Clear()
						a.outputs = nil
					}
					if a.store != nil {
						_ = a.store.SetSetting(key, fmt.Sprint(value))
					}
					if setting == &a.noPrune || setting == &a.cacheOutput {
						s.updateAIMeter()
					}
				})
			}
		})
	}
	toggle(s.compactText(8), "ai.no_compact", &a.noCompact, true)
	toggle(s.compactText(7), "ai.no_prune", &a.noPrune, true)
	toggle(s.compactText(13), "ai.cache_output", &a.cacheOutput, false)
	toggle(costLabel, "ai.hide_cost", &a.hideCost, true)
}
