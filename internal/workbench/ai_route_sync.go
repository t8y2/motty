package workbench

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"motty/internal/ai/routing"
)

// Windows have separate UI threads and database handles. Invalidate cached
// snapshots without sharing mutable UI state or querying SQLite every frame.
var routeRevision atomic.Uint64

func (s *State) refreshRoutes() {
	r := &s.ai.routes
	// Other processes do not share the counter. Bound reads while painting.
	if r.loaded && (r.revision != routeRevision.Load() || time.Now().After(r.nextRefresh)) {
		s.loadRoutes()
	}
}

func decodeRoutes(raw string) (routeData, error) {
	d := routeData{Policy: routing.Default()}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return d, err
		}
	}
	if d.Cooling == nil {
		d.Cooling = make(map[string]time.Time)
	}
	if d.Sessions == nil {
		d.Sessions = make(map[int64]routeSession)
	}
	return d, nil
}

func (s *State) loadRoutes() {
	a := &s.ai
	r := &a.routes
	if a.store == nil {
		return
	}
	r.nextRefresh = time.Now().Add(3 * time.Second)
	clear(r.unavailable)
	revision := routeRevision.Load()
	raw, _, err := a.store.Setting(routeKey)
	if err != nil {
		a.notice = err.Error()
		return
	}
	if !r.loaded || r.raw != raw {
		d, err := decodeRoutes(raw)
		if err != nil {
			a.notice = err.Error()
			return
		}
		if !r.loaded {
			r.probing = map[routeModel]bool{}
			r.loaded = true
			r.routeData = d
		} else {
			s.adoptRoutes(d)
		}
		r.raw = raw
	}
	r.revision = revision
}

// JSON drops monotonic readings and may change the location of a timestamp.
// Compare instants before deciding whether to replace the live session.
func sameRouteSession(a, b routeSession) bool {
	if !a.Since.Equal(b.Since) || !a.Next.Equal(b.Next) || !slices.EqualFunc(a.Switches, b.Switches, time.Time.Equal) {
		return false
	}
	a.Since, a.Next, a.Switches = b.Since, b.Next, b.Switches
	return reflect.DeepEqual(a, b)
}

func normalizeRouteSession(p routing.Policy, x *routeSession) {
	if !routeCanLock(p) {
		x.Locked = false
	}
	if !p.Probe {
		x.Recovered = false
	}
}

func (s *State) adoptRoutes(d routeData) {
	a := &s.ai
	r := &a.routes
	changed := !reflect.DeepEqual(r.Policy, d.Policy)
	previous := r.Sessions[a.conv]
	r.routeData = d
	if changed {
		r.probeGeneration++
		if a.cfg.dialog == aiDialogRouteRule {
			s.aiCloseDialog()
			a.cfg.notice = s.noteText("Routing settings changed in another window", "其他窗口已修改路由设置，请重新打开规则", "Настройки маршрутизации изменились в другом окне")
		}
		r.editor = routeEditor{tab: r.editor.tab, only: r.editor.only}
		if q := r.pending; q != nil {
			if q.kind == "fail" && d.Policy.Fail != routing.Off {
				s.routePause()
			} else {
				s.routeCancel()
			}
		}
	}
	if x, ok := d.Sessions[a.conv]; ok && a.conv != 0 && !sameRouteSession(previous, x) {
		r.session = x
		if a.run == nil && s.routeAvailable(x.Current) && x.Current != s.routeCurrent() {
			s.routeCancel()
			s.routePin(x.Current)
		}
	}
	if changed {
		normalizeRouteSession(d.Policy, &r.session)
		for _, slot := range a.slots {
			normalizeRouteSession(d.Policy, &slot.routeSession)
			if q := slot.routePending; q != nil {
				if q.kind == "fail" && d.Policy.Fail != routing.Off {
					if q.remaining > 0 {
						q.manualReason = s.noteText("Countdown cancelled", "已取消倒计时，请手动确认", "Отсчёт отменён")
					}
					q.remaining = 0
				} else {
					slot.routePending = nil
					if q.reply != nil {
						q.reply <- routeReply{}
					}
				}
			}
		}
	}
}

// Apply only changes made since this window's last read. An unrelated event
// must not roll back another window's settings, cooldowns or conversation.
func mergeRouteMap[K comparable, V any](base, local, latest map[K]V) {
	for k, v := range base {
		if _, ok := local[k]; !ok && reflect.DeepEqual(latest[k], v) {
			delete(latest, k)
		}
	}
	for k, v := range local {
		old, existed := base[k]
		current, present := latest[k]
		if existed == present && reflect.DeepEqual(current, old) && (!existed || !reflect.DeepEqual(old, v)) {
			latest[k] = v
		}
	}
}

func mergeRoutes(base, local, latest routeData) routeData {
	// Preserve independent setting edits. Lists remain ordered units, so
	// concurrent edits cannot splice two different rule orders together.
	b, l, d := reflect.ValueOf(base.Policy), reflect.ValueOf(local.Policy), reflect.ValueOf(&latest.Policy).Elem()
	for i := 0; i < b.NumField(); i++ {
		if !reflect.DeepEqual(b.Field(i).Interface(), l.Field(i).Interface()) && reflect.DeepEqual(b.Field(i).Interface(), d.Field(i).Interface()) {
			d.Field(i).Set(l.Field(i))
		}
	}
	if !latest.Policy.Probe {
		latest.Policy.Return = false
	}
	mergeRouteMap(base.Sessions, local.Sessions, latest.Sessions)
	for id, x := range latest.Sessions {
		normalizeRouteSession(latest.Policy, &x)
		latest.Sessions[id] = x
	}
	mergeRouteMap(base.Cooling, local.Cooling, latest.Cooling)
	if !latest.Policy.Cool {
		clear(latest.Cooling)
	}
	// A clear removes only entries seen by that window, never a concurrent append.
	logs := func(items []routeLog) map[int64]routeLog {
		m := make(map[int64]routeLog, len(items))
		for _, l := range items {
			m[l.At.UnixNano()] = l
		}
		return m
	}
	merged := logs(latest.Log)
	mergeRouteMap(logs(base.Log), logs(local.Log), merged)
	latest.Log = nil
	for _, l := range merged {
		latest.Log = append(latest.Log, l)
	}
	slices.SortFunc(latest.Log, func(a, b routeLog) int { return a.At.Compare(b.At) })
	return latest
}

func (s *State) saveRoutes() bool { return s.persistRoutes(false) }

// A schedule decision depends on the whole snapshot. On conflict discard
// that decision instead of merging an obsolete period into the new policy.
func (s *State) persistRoutes(schedule bool) bool {
	r := &s.ai.routes
	return s.writeRoutes(r.routeData, r.session, schedule)
}
func (s *State) writeRoutes(d routeData, session routeSession, schedule bool) bool {
	a := &s.ai
	r := &a.routes
	if !r.loaded || a.store == nil {
		return false
	}
	// Pruning also mutates maps and slice backing arrays.
	d.Cooling = maps.Clone(d.Cooling)
	d.Log = slices.Clone(d.Log)
	requested := d.Policy
	if a.conv != 0 && a.settings.keepHistory {
		d.Sessions = maps.Clone(d.Sessions)
		d.Sessions[a.conv] = session
	}
	old := r.raw
	var base, local routeData
	for attempt := 0; attempt < 4; attempt++ {
		now := time.Now()
		for k, v := range d.Cooling {
			if !v.After(now) {
				delete(d.Cooling, k)
			}
		}
		d.Log = slices.DeleteFunc(d.Log, func(l routeLog) bool { return l.At.Before(now.AddDate(0, 0, -max(1, d.Policy.Days))) })
		if len(d.Log) > 500 {
			d.Log = slices.Clone(d.Log[len(d.Log)-500:])
		}
		b, err := json.Marshal(d)
		if err != nil {
			a.notice = err.Error()
			return false
		}
		ok, err := a.store.CompareAndSwapSetting(routeKey, old, string(b))
		if err != nil {
			a.notice = err.Error()
			return false
		}
		if ok {
			if attempt == 0 {
				r.routeData = d
			} else {
				// Only changes relative to the submitted policy came from another window.
				r.Policy = requested
				s.adoptRoutes(d)
			}
			r.raw = string(b)
			// Do not skip a concurrent write between the database update
			// and invalidation. Refresh at the next UI boundary in that case.
			if rev := routeRevision.Add(1); rev == r.revision+1 {
				r.revision = rev
			}
			return true
		}
		if schedule {
			return false
		}
		old, _, err = a.store.Setting(routeKey)
		if err != nil {
			a.notice = err.Error()
			return false
		}
		latest, err := decodeRoutes(old)
		if err != nil {
			a.notice = err.Error()
			return false
		}
		// Retry with the original delta, not changes adopted from a previous
		// competing writer.
		if attempt == 0 {
			base, _ = decodeRoutes(r.raw)
			local, _ = decodeRoutes(string(b))
		}
		d = mergeRoutes(base, local, latest)
	}
	a.notice = s.noteText("Routing changed in another window. Please retry.", "其他窗口正在修改路由，请重试。", "Маршрутизация изменилась в другом окне. Повторите попытку.")
	return false
}
