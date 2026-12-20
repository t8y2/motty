package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"motty/internal/ai/llm"
	"motty/internal/ai/probe"
	"motty/internal/ai/routing"
	"motty/internal/ai/store"
	"net"
	"slices"
	"strings"
	"time"
)

type routeModel = routing.Model
type routeSession struct {
	Original, Current            routeModel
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
type routeReply struct {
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
type aiRouting struct {
	routeData
	session         routeSession
	retry           *aiPendingRun
	retryAfter      time.Time
	pending         *routePrompt
	loaded          bool
	probing         map[routeModel]bool
	probeGeneration int
	wake            *time.Timer
	editor          routeEditor
}

const routeKey = "ai.routing.v1"

func (s *State) loadRoutes() {
	a := &s.ai
	r := &a.routes
	if r.loaded || a.store == nil {
		return
	}
	r.Policy = routing.Default()
	if raw, ok, _ := a.store.Setting(routeKey); ok {
		var d routeData
		if json.Unmarshal([]byte(raw), &d) == nil {
			r.routeData = d
		}
	}
	if r.Cooling == nil {
		r.Cooling = map[string]time.Time{}
	}
	if r.Sessions == nil {
		r.Sessions = map[int64]routeSession{}
	}
	r.probing = map[routeModel]bool{}
	r.loaded = true
}
func (s *State) saveRoutes() {
	a := &s.ai
	r := &a.routes
	if !r.loaded || a.store == nil {
		return
	}
	if a.conv != 0 && a.settings.keepHistory {
		r.Sessions[a.conv] = r.session
	}
	now := time.Now()
	for k, v := range r.Cooling {
		if !v.After(now) {
			delete(r.Cooling, k)
		}
	}
	r.Log = slices.DeleteFunc(r.Log, func(l routeLog) bool { return l.At.Before(now.AddDate(0, 0, -max(1, r.Policy.Days))) })
	if len(r.Log) > 500 {
		r.Log = slices.Clone(r.Log[len(r.Log)-500:])
	}
	b, err := json.Marshal(r.routeData)
	if err == nil {
		err = a.store.SetSetting(routeKey, string(b))
	}
	if err != nil {
		a.notice = err.Error()
	}
}
func (s *State) routeRecord(from, to routeModel, event string) {
	r := &s.ai.routes
	if r.Policy.Log {
		r.Log = append(r.Log, routeLog{time.Now(), s.ai.conv, from, to, event})
	}
	s.saveRoutes()
}
func (s *State) routeCurrent() routeModel {
	return routeModel{ID: s.ai.modelProvider, Name: s.ai.modelName}
}
func (s *State) routeAvailable(m routeModel) bool {
	p, ok := s.aiProviderByID(m.ID)
	return ok && !store.IsCLIKind(p.Kind) && s.aiModelAvailable(m.ID, m.Name)
}
func (s *State) routeLabel(m routeModel) string {
	if m.ID == "" {
		return "—"
	}
	p, ok := s.aiProviderByID(m.ID)
	if !ok {
		return m.Name + " (" + s.noteText("unavailable", "不可用") + ")"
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
			q.manualReason = s.noteText("Countdown cancelled", "已取消倒计时，请手动确认")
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
func (r *aiRouting) automatic() bool {
	p := r.Policy
	now := time.Now()
	r.session.Switches = slices.DeleteFunc(r.session.Switches, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	return !r.session.Locked && len(r.session.Switches) < p.Hourly
}
func (s *State) routeAccept(q *routePrompt, auto bool) {
	a := &s.ai
	r := &a.routes
	if q != r.pending || q.source != s.routeCurrent() || !s.routeAvailable(q.target) || q.run != a.run {
		return
	}
	if auto && (!r.automatic() || r.cooling(q.target).After(time.Now())) {
		q.remaining = 0
		return
	}
	var client llm.Provider
	if q.reply != nil {
		p, _ := s.aiProviderByID(q.target.ID)
		keyed, ok := s.aiKeyedProvider(p, nil)
		if !ok {
			q.remaining = 0
			a.notice = s.noteText("Unlock credentials first", "请先解锁凭据")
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
			*x = routeSession{Period: x.Period, Locked: x.Locked, Switches: x.Switches}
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
		q.run.open = -1
		q.run.stats.phase = aiRunWaitingModel
		q.reply <- routeReply{client, q.target.ID, q.target.Name, s.aiEffectiveReasoningEffort()}
	}
}
func routeFailure(err error) routing.Failure {
	f := routing.Failure{Message: err.Error()}
	var h *llm.HTTPError
	var n net.Error
	if errors.As(err, &h) {
		f.HTTP = h.StatusCode
		f.Message = h.Body
		var v struct {
			Error struct {
				Code any
				Type string
			}
		}
		if json.Unmarshal([]byte(h.Body), &v) == nil {
			f.Code = v.Error.Type
			if v.Error.Code != nil {
				f.Code = fmt.Sprint(v.Error.Code)
			}
		}
	} else if errors.As(err, &n) && n.Timeout() {
		f.Network = "timeout"
	} else if strings.Contains(err.Error(), "reset") {
		f.Network = "reset"
	} else if errors.As(err, &n) {
		f.Network = "connect"
	} else {
		f.Network = "stream"
	}
	return f
}

// The worker waits only at an inference boundary. All session decisions happen on the UI thread.
func (s *State) routeRetry(run *aiRun, initial routeModel) func(context.Context, error, bool) (llm.Provider, string, string, bool) {
	tried := map[routeModel]bool{}
	// Preserve remaining advanced targets across consecutive failed attempts.
	var chain []routeModel
	current := initial
	return func(ctx context.Context, err error, partial bool) (llm.Provider, string, string, bool) {
		if errors.Is(err, context.Canceled) {
			return nil, "", "", false
		}
		src := current
		f := routeFailure(err)
		result := make(chan routeReply, 1)
		if !s.aiPost(func(st *State) {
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
			} else if chain != nil {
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
				reason += " · " + rule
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
				if !tried[m] && st.routeAvailable(m) && !r.cooling(m).After(time.Now()) {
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
					q.manualReason = st.noteText("Task limit reached", "本次任务已达自动转移上限")
				case rule == "" && (f.HTTP == 400 || f.HTTP == 403 || f.HTTP == 422):
					q.manualReason = st.noteText("Confirm this request error", "此请求错误需手动确认或配置高级规则")
				default:
					st.routeStartCountdown(q)
				}
			}
		}) {
			return nil, "", "", false
		}
		select {
		case <-ctx.Done():
			return nil, "", "", false
		case v := <-result:
			if v.provider != nil {
				current = routeModel{ID: v.id, Name: v.model}
			}
			return v.provider, v.model, v.effort, v.provider != nil
		}
	}
}
func (s *State) routeStartCountdown(q *routePrompt) {
	a := &s.ai
	r := &a.routes
	switch {
	case !a.open || a.panel.history:
		q.manualReason = s.noteText("Panel not active", "对话面板未显示，请手动确认")
	case r.session.Locked:
		q.manualReason = s.noteText("Model locked", "当前模型已锁定")
	case !r.automatic():
		q.manualReason = s.noteText("Hourly limit reached", "本会话已达每小时自动切换上限")
	default:
		q.remaining = max(1, r.Policy.Delay)
		s.routeCountdown(q)
	}
}

func (s *State) routeCountdown(q *routePrompt) {
	time.AfterFunc(time.Second, func() {
		s.aiPost(func(st *State) {
			if st.ai.routes.pending != q || q.remaining <= 0 {
				return
			}
			q.remaining--
			if q.remaining == 0 {
				if !st.ai.open || st.ai.panel.history {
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
	if !s.routeAvailable(m) || r.probing[m] {
		return
	}
	p, _ := s.aiProviderByID(m.ID)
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
			delete(r.probing, m)
			if r.probeGeneration != generation || !st.routeAvailable(m) {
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
func (s *State) routeIdle() {
	a := &s.ai
	r := &a.routes
	p := r.Policy
	x := &r.session
	if !a.open || !r.loaded || r.retry != nil || a.run != nil || a.pendingRun != nil || len(a.approvals) > 0 || r.pending != nil || a.panel.history {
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
	if x.Kind == "fail" && !x.Dismissed && p.Fail != routing.Off && s.routeAvailable(x.Original) {
		if x.Recovered && !r.cooling(x.Original).After(now) {
			q := &routePrompt{kind: "return", source: src, target: x.Original, reason: s.noteText("Original model check passed", "原模型可用性检测已通过")}
			r.pending = q
			x.Dismissed = true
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
	if p.Schedule == routing.Off || !p.Timed.Allows(src) {
		return
	}
	for _, slot := range p.Slots {
		period := slot.Period(now)
		if period == "" || !s.routeAvailable(slot.Target) {
			continue
		}
		if period == x.Period {
			return
		}
		x.Period = period
		s.saveRoutes()
		if src == slot.Target || r.cooling(slot.Target).After(now) || x.Kind == "fail" && now.Sub(x.Since) < time.Minute {
			return
		}
		q := &routePrompt{kind: "time", source: src, target: slot.Target, reason: slot.Start + " – " + slot.End}
		r.pending = q
		if p.Schedule == routing.Auto && r.automatic() {
			s.routeAccept(q, true)
		}
		return
	}
}
