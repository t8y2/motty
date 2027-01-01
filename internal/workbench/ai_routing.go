package workbench

import (
	"context"
	"errors"
	"fmt"
	"motty/internal/ai/llm"
	"motty/internal/ai/probe"
	"motty/internal/ai/routing"
	"motty/internal/ai/store"
	"slices"
	"time"
)

type routeModel = routing.Model
type routeSession struct {
	Original, Current            routeModel
	Returned                     bool `json:",omitempty"` // A return clears Kind but still pins a routed target.
	Kind, Period, Reason         string
	Locked, Recovered, Dismissed bool
	Since, Next                  time.Time
	Attempts                     int
	Switches                     []time.Time
}
type routeLog struct {
	At           time.Time
	Conversation int64
	From, To     routeModel
	Event        string
}
type routeData struct {
	Policy   routing.Policy
	Sessions map[int64]routeSession
	Cooling  map[string]time.Time
	Log      []routeLog
}
type routeDecision func(context.Context, routing.Failure, bool) routeReply

type routeReply struct {
	keyed             store.Provider
	provider          llm.Provider
	id, model, effort string
}
type routePrompt struct {
	kind, reason, details string
	target, source        routeModel
	remaining             int
	manualReason          string
	cooldown              time.Duration
	expanded, partial     bool
	reply                 chan routeReply
	run                   *aiRun
}
type aiConversationRoutes struct {
	session    routeSession
	retry      *aiPendingRun
	retryAfter time.Time
	pending    *routePrompt
	unbound    map[int64]bool
}

type aiRouting struct {
	routeData
	*aiConversationRoutes
	loaded          bool
	raw             string
	revision        uint64
	nextRefresh     time.Time
	probing         map[routeModel]bool
	unavailable     map[routeModel]bool
	probeGeneration int
	wake            *time.Timer
	editor          routeEditor
}

const routeKey = "ai.routing.v1"

func (s *State) routeRecord(from, to routeModel, event string) {
	r := &s.ai.routes
	if r.Policy.Log {
		now := time.Now()
		if s.ai.conv == 0 {
			if r.unbound == nil {
				r.unbound = make(map[int64]bool)
			}
			r.unbound[now.UnixNano()] = true
		}
		r.Log = append(r.Log, routeLog{now, s.ai.conv, from, to, event})
	}
	s.saveRoutes()
}
func (s *State) routeCurrent() routeModel {
	return routeModel{ID: s.ai.modelProvider, Name: s.ai.modelName}
}
func (s *State) cachedRouteProvider(m routeModel) (store.Provider, bool) {
	p, ok := s.aiProviderByID(m.ID)
	return p, ok && !store.IsCLIKind(p.Kind) && s.aiModelAvailable(m.ID, m.Name)
}
func (s *State) routeAvailable(m routeModel) bool {
	_, ok := s.cachedRouteProvider(m)
	return ok
}

// The UI catalog can outlive a provider in another window. Resolve the
// connection again at each decision boundary, including after a countdown.
func (s *State) routeTarget(m routeModel) (store.Provider, bool) {
	cached, ok := s.cachedRouteProvider(m)
	if s.ai.store == nil || !ok {
		return store.Provider{}, false
	}
	p, ok, err := s.ai.store.EnabledModelProvider(cached, m.Name)
	if err != nil {
		s.ai.notice = err.Error()
		return store.Provider{}, false
	}
	return p, ok && store.ValidProviderKind(p.Kind) && !store.IsCLIKind(p.Kind)
}

// Remember only negative results until the next refresh, so an unavailable
// target does not cause a database query on every paint.
func (s *State) idleRouteTarget(m routeModel) bool {
	r := &s.ai.routes
	if r.unavailable[m] {
		return false
	}
	if _, ok := s.routeTarget(m); ok {
		return true
	}
	if r.unavailable == nil {
		r.unavailable = make(map[routeModel]bool)
	}
	r.unavailable[m] = true
	return false
}

func (s *State) routeLabel(m routeModel) string {
	if m.ID == "" {
		return "—"
	}
	p, ok := s.aiProviderByID(m.ID)
	if !ok {
		return m.Name + " (" + s.noteText("unavailable", "不可用", "недоступна") + ")"
	}
	if m.Name == "" {
		return p.Name + " / *"
	}
	return p.Name + " / " + m.Name
}
func (s *State) routePin(m routeModel) {
	a := &s.ai
	a.modelProvider, a.modelName, a.modelPinned = m.ID, m.Name, true
}
func (s *State) routeManual() {
	r := &s.ai.routes
	s.routeCancel()
	r.session = routeSession{Period: r.session.Period, Locked: r.session.Locked, Switches: r.session.Switches, Current: s.routeCurrent()}
	s.saveRoutes()
}
func (s *State) routeCancel() {
	r := &s.ai.routes
	q := r.pending
	r.pending = nil
	if q != nil && q.reply != nil {
		q.reply <- routeReply{}
	}
}
func (s *State) routePause() {
	if q := s.ai.routes.pending; q != nil {
		if q.remaining > 0 {
			q.manualReason = s.noteText("Countdown cancelled", "已取消倒计时，请手动确认", "Отсчёт отменён")
		}
		q.remaining = 0
	}
}
func (r *aiRouting) cooling(m routeModel) time.Time {
	a, b := r.Cooling[m.ID], r.Cooling[m.ID+"/"+m.Name]
	if a.After(b) {
		return a
	}
	return b
}
func (s *State) routeAutoBlock() string {
	r := &s.ai.routes
	if r.session.Locked {
		return s.noteText("Model locked", "当前模型已锁定", "Модель закреплена")
	}
	now := time.Now()
	r.session.Switches = slices.DeleteFunc(r.session.Switches, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(r.session.Switches) >= r.Policy.Hourly {
		return s.noteText("Hourly limit reached", "本会话已达每小时自动切换上限", "Достигнут часовой лимит")
	}
	return ""
}
func (s *State) routeAccept(q *routePrompt, auto bool) {
	a := &s.ai
	r := &a.routes
	if q != r.pending || q.source != s.routeCurrent() || q.run != a.run {
		return
	}
	p, valid := s.routeTarget(q.target)
	if !valid {
		s.routeCancel()
		a.notice = s.noteText("Routing target unavailable", "路由目标不可用，请检查服务商和模型设置", "Целевая модель недоступна. Проверьте настройки модели и провайдера.")
		return
	}
	if auto {
		q.manualReason = s.routeAutoBlock()
		if q.manualReason == "" && r.cooling(q.target).After(time.Now()) {
			q.manualReason = s.noteText("Target model cooling down", "目标模型冷却中", "Для целевой модели действует пауза")
		}
		if q.manualReason != "" {
			q.remaining = 0
			return
		}
	}
	var client llm.Provider
	var keyed store.Provider
	if q.reply != nil {
		var ok bool
		keyed, ok = s.aiKeyedProvider(p, nil)
		if !ok {
			q.remaining = 0
			a.notice = s.noteText("Unlock credentials first", "请先解锁凭据", "Сначала разблокируйте учётные данные")
			return
		}
		client = s.aiProvider(keyed)
	}
	r.pending = nil
	x := &r.session
	now := time.Now()
	if auto {
		x.Switches = append(x.Switches, now)
		if q.run != nil {
			q.run.routeCount++
		}
	}
	if q.target != q.source {
		if q.kind == "return" || q.target == x.Original {
			*x = routeSession{Returned: true, Period: x.Period, Locked: x.Locked, Switches: x.Switches}
		} else {
			if x.Kind != "fail" || q.kind != "fail" {
				x.Original = q.source
				x.Attempts = 0
				x.Dismissed = false
				x.Recovered = false
				x.Next = now.Add(time.Duration(max(1, r.Policy.Interval)) * time.Minute)
				if r.Policy.Cool && q.cooldown > 0 {
					x.Next = now.Add(q.cooldown)
				}
			}
			x.Returned = false
			x.Kind = q.kind
			x.Reason = q.reason
			x.Since = now
		}
		x.Current = q.target
		s.routePin(q.target)
	}
	event := q.kind + " " + q.reason
	if auto {
		event = "auto " + event
	} else {
		event = "manual " + event
	}
	s.routeRecord(q.source, q.target, event)
	if q.reply != nil {
		a.clearRouteStep(q.run.routeStep, 0)
		q.run.routeStep = 0
		q.run.text = nil
		q.run.open = -1
		q.run.stats.phase = aiRunWaitingModel
		q.reply <- routeReply{keyed: keyed, provider: client, id: q.target.ID, model: q.target.Name, effort: s.aiEffectiveReasoningEffort()}
	}
}

// Only remove the interrupted inference and its error. Completed tools,
// earlier answers and interleaved user input belong to the conversation.
func (a *aiState) clearRouteStep(step, failure int) {
	rows := a.items
	if i := failure - 1; i >= 0 && i < len(rows) && rows[i].kind == aiNotice {
		rows = slices.Delete(rows, i, i+1)
	}
	if first := step - 1; first >= 0 && first < len(rows) {
		tail := slices.DeleteFunc(rows[first:], func(item aiItem) bool { return item.kind == aiAssistant || item.kind == aiReasoning })
		rows = rows[:first+len(tail)]
	}
	if len(rows) != len(a.items) {
		a.replaceItems(rows)
		a.panel.clearAITextSelection()
	}
}

// The worker waits only at an inference boundary. All session decisions happen on the UI thread.
func (s *State) routeRetry(run *aiRun, initial routeModel) func(context.Context, error, bool) (llm.Provider, string, string, bool) {
	tried := map[routeModel]bool{}
	// Preserve remaining advanced targets across consecutive failed attempts.
	var chain []routeModel
	current := initial
	run.decideRoute = func(ctx context.Context, f routing.Failure, partial bool) routeReply {
		if ctx.Err() != nil {
			return routeReply{}
		}
		src := current

		result := make(chan routeReply, 1)
		if !s.aiPostRun(run, func(st *State) {
			st.loadRoutes()
			a := &st.ai
			r := &a.routes
			p := r.Policy
			if ctx.Err() != nil || a.run != run || src != st.routeCurrent() || p.Fail == routing.Off || !p.Sources.Allows(src) {
				result <- routeReply{}
				return
			}
			tried[src] = true
			list, whole, minutes, rule := p.Plan(src, f)
			if rule != "" {
				chain = slices.Clone(list)
			} else if p.Advanced && !p.Stop && chain != nil {
				// Only resume a prior chain when this failure allows fallback.
				list = chain
				minutes = p.Minutes
			}
			if f.Code == "content_filter" || f.Code == "content_policy_violation" || f.Code == "safety" {
				result <- routeReply{}
				return
			}
			reason := f.Network
			if f.HTTP != 0 {
				reason = fmt.Sprintf("HTTP %d", f.HTTP)
			}
			if rule != "" {
				reason += " (" + rule + ")"
			}
			var cooldown time.Duration
			if p.Cool && minutes > 0 {
				cooldown = time.Duration(minutes) * time.Minute
				key := src.ID
				if !whole {
					key += "/" + src.Name
				}
				r.Cooling[key] = time.Now().Add(cooldown)
			}
			st.routeRecord(src, routeModel{}, reason)
			q := &routePrompt{kind: "fail", reason: reason, details: f.Message, source: src, run: run, reply: result, partial: partial, cooldown: cooldown}
			for _, m := range list {
				if tried[m] || r.cooling(m).After(time.Now()) {
					continue
				}
				if _, ok := st.routeTarget(m); ok {
					q.target = m
					break
				}
			}
			if q.target.ID == "" {
				result <- routeReply{}
				return
			}
			r.pending = q
			if p.Fail == routing.Auto && !partial {
				switch {
				case run.routeCount >= max(1, p.Max):
					q.manualReason = st.noteText("Task limit reached", "本次任务已达自动转移上限", "Достигнут лимит переключений для задачи")
				case rule == "" && (f.HTTP == 400 || f.HTTP == 403 || f.HTTP == 422):
					q.manualReason = st.noteText("Confirm this request error", "此请求错误需手动确认或配置高级规则", "При этой ошибке запроса подтвердите переключение вручную или настройте правило")
				default:
					st.routeStartCountdown(q)
				}
			}
		}) {
			return routeReply{}
		}
		select {
		case <-ctx.Done():
			return routeReply{}
		case v := <-result:
			if v.provider != nil {
				current = routeModel{ID: v.id, Name: v.model}
			}
			return v
		}
	}
	return func(ctx context.Context, err error, partial bool) (llm.Provider, string, string, bool) {
		if errors.Is(err, context.Canceled) {
			return nil, "", "", false
		}
		v := run.decideRoute(ctx, routing.Classify(err), partial)
		return v.provider, v.model, v.effort, v.provider != nil
	}
}
func (s *State) routeStartCountdown(q *routePrompt) {
	a := &s.ai
	if a.aiConversation != a.selected || !s.aiPanelVisible() || a.panel.history {
		q.manualReason = s.noteText("Panel not active", "对话面板未显示，请手动确认", "Панель чата неактивна")
	} else if q.manualReason = s.routeAutoBlock(); q.manualReason == "" {
		q.remaining = max(1, a.routes.Policy.Delay)
		s.routeCountdown(q)
	}
}

func (s *State) routeCountdown(q *routePrompt) {
	time.AfterFunc(time.Second, func() {
		s.aiPost(func(st *State) {
			if q.remaining == 1 {
				st.loadRoutes()
			}
			if st.ai.routes.pending != q || q.remaining <= 0 {
				return
			}
			q.remaining--
			if q.remaining == 0 {
				if !st.aiPanelVisible() || st.ai.panel.history {
					return
				}
				st.routeAccept(q, true)
			} else {
				st.routeCountdown(q)
			}
		})
	})
}
func (s *State) routeProbe(m routeModel) {
	r := &s.ai.routes
	if r.probing[m] {
		return
	}
	p, valid := s.routeTarget(m)
	if !valid {
		r.session.Next = time.Now().Add(time.Minute)
		return
	}
	provider, ok := s.aiKeyedProvider(p, nil)
	if !ok {
		r.session.Next = time.Now().Add(time.Minute)
		return
	}
	generation := r.probeGeneration
	r.probing[m] = true
	client := s.aiProvider(provider)
	timeout := s.aiProbeTimeout()
	go func() {
		res := probe.ProbeModel(context.Background(), provider, m.Name, client, timeout)
		s.aiPost(func(st *State) {
			r := &st.ai.routes
			st.loadRoutes()
			delete(r.probing, m)
			if r.probeGeneration != generation {
				return
			}
			if current, ok := st.routeTarget(m); !ok || !sameProvider(current, p) {
				return
			}
			success := res.Status == probe.StatusSuccess
			if success {
				delete(r.Cooling, m.ID)
				delete(r.Cooling, m.ID+"/"+m.Name)
			}
			update := func(x *routeSession) {
				if x.Original != m || x.Kind != "fail" {
					return
				}
				x.Attempts++
				x.Recovered = success
				x.Next = time.Now().Add(time.Duration(max(1, r.Policy.Interval)*(1<<min(x.Attempts-1, 4))) * time.Minute)
			}
			for k, v := range r.Sessions {
				update(&v)
				r.Sessions[k] = v
			}
			update(&r.session)
			st.routeRecord(m, m, fmt.Sprintf("probe %t %dms", success, res.Latency.Milliseconds()))
		})
	}()
}

// nextProbe is shared by the idle scheduler and the model tooltip.
func (r *aiRouting) nextProbe() time.Time {
	x := &r.session
	if !r.Policy.Probe || r.Policy.Fail == routing.Off || x.Kind != "fail" || x.Dismissed || x.Recovered || x.Attempts >= 5 || r.probing[x.Original] {
		return time.Time{}
	}
	if end := r.cooling(x.Original); end.After(x.Next) {
		return end
	}
	return x.Next
}

// Use the same highest-priority window for recovery and scheduled routing.
func (s *State) activeRouteSlot(src routeModel, now time.Time) (routing.Slot, string) {
	p := &s.ai.routes.Policy
	if p.Schedule != routing.Off && p.Timed.Allows(src) {
		for _, slot := range p.Slots {
			if period := slot.Period(now); period != "" && !s.ai.routes.unavailable[slot.Target] && s.routeAvailable(slot.Target) {
				return slot, period
			}
		}
	}
	return routing.Slot{}, ""
}

func (s *State) routeIdle() {
	s.refreshRoutes()
	a := &s.ai
	r := &a.routes
	p := r.Policy
	x := &r.session
	if !s.aiPanelVisible() || !r.loaded || r.retry != nil || a.run != nil || a.pendingRun != nil || len(a.approvals) > 0 || r.pending != nil || a.panel.history {
		return
	}
	src := s.routeCurrent()
	if !s.routeAvailable(src) {
		return
	}
	now := time.Now()
	if x.Kind != "" && x.Current != src {
		s.routeManual()
		return
	}
	slot, period := s.activeRouteSlot(src, now)
	if x.Kind == "fail" && !x.Dismissed && p.Fail != routing.Off && s.routeAvailable(x.Original) {
		if x.Recovered && !r.cooling(x.Original).After(now) && s.idleRouteTarget(x.Original) {
			q := &routePrompt{kind: "return", source: src, target: x.Original, reason: s.noteText("Original model check passed", "原模型可用性检测已通过", "Original model check passed")}
			r.pending = q
			x.Dismissed = true
			// One prompt covers both decisions. Declining recovery must not
			// immediately trigger a second prompt or an automatic switch.
			if period != "" && slot.Target == x.Original {
				x.Period = period
			}
			if p.Probe && p.Return {
				s.routeStartCountdown(q)
			}
			return
		}
		if p.Probe && x.Next.IsZero() {
			x.Next = now.Add(time.Duration(max(1, p.Interval)) * time.Minute)
		}
		if next := r.nextProbe(); !next.IsZero() && !now.Before(next) {
			s.routeProbe(x.Original)
		}
	}
	if period == "" || period == x.Period {
		return
	}
	// Cooldown expiry only permits a probe. Never route back to the
	// failed original while its recovery is unconfirmed, even in Auto.
	if x.Kind == "fail" && slot.Target == x.Original && (!x.Recovered || r.probing[x.Original]) {
		return
	}
	// A temporary block must not consume the entire window. Once offered,
	// remember the period even if the user declines the suggestion.
	if r.cooling(slot.Target).After(now) || x.Kind == "fail" && now.Sub(x.Since) < time.Minute {
		return
	}
	if !s.idleRouteTarget(slot.Target) {
		return
	}
	oldPeriod := x.Period
	x.Period = period
	if !s.persistRoutes(true) {
		x.Period = oldPeriod
		s.loadRoutes()
		return
	}
	if src == slot.Target || r.Policy.Schedule != p.Schedule || src != s.routeCurrent() {
		return
	}
	q := &routePrompt{kind: "time", source: src, target: slot.Target, reason: slot.Start + " – " + slot.End}
	r.pending = q
	if p.Schedule == routing.Auto {
		s.routeAccept(q, true)
	}
	return
}

// sameProvider reports whether two provider records describe the same
// connection. The Headers slice cannot compare with ==.
func sameProvider(a, b store.Provider) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Kind == b.Kind && a.BaseURL == b.BaseURL &&
		a.ModelsURL == b.ModelsURL && a.ProxyURL == b.ProxyURL && a.CLIPath == b.CLIPath &&
		a.AuthStyle == b.AuthStyle && a.APIFormat == b.APIFormat &&
		a.HasKey == b.HasKey && a.HasProxyPassword == b.HasProxyPassword && a.HasHeaderValues == b.HasHeaderValues && a.Enabled == b.Enabled &&
		slices.Equal(a.Headers, b.Headers)
}
