package workbench

import (
	"context"
	"errors"
	"fmt"
	"motty/internal/ai/agent"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/store"
	"motty/internal/ai/usage"
	"strings"
	"time"
)

type compactJob struct{ cancel context.CancelFunc }

func (s *State) cancelCompact() {
	if j := s.ai.meter.job; j != nil {
		j.cancel()
	}
}
func (s *State) compactText(i int) string {
	return strings.Split(s.messages.AISettings.CompactLabels, "|")[i]
}
func (s *State) requestAICompact() {
	a := &s.ai
	if a.meter.job != nil {
		return
	}
	if a.run != nil || len(a.approvals) > 0 {
		a.meter.queued = true
		a.notice = s.compactText(1)
		return
	}
	a.meter.queued = false
	if contextmgr.CompactEnd(a.history, a.meter.cp.Count, 0) <= a.meter.cp.Count {
		a.notice = s.compactText(2)
		return
	}
	p, model, e := s.aiModel()
	if e != nil || store.IsCLIKind(p.Kind) {
		a.notice = s.compactText(3)
		return
	}
	p, ready := s.aiKeyedProvider(p, s.requestAICompact)
	if !ready {
		return
	}
	info, e := s.modelLimits(p, model)
	if e != nil {
		a.notice = s.messages.AISettings.ContextInvalid
		return
	}
	cfg := agent.Config{Provider: s.aiProvider(p), Model: model, Limits: info.Limit, MaxTokens: info.Limit.Output, AutoPrune: !a.noPrune, Projection: contextmgr.Projection{Provider: p.ID, Anchor: a.meter.snap.Next, Preview: true}}
	old := a.meter.cp
	h := append([]llm.Message(nil), a.history...)
	id, db := a.conv, a.store
	persist := id != 0 && db != nil && a.settings.keepHistory
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	job := &compactJob{cancel}
	a.meter.job = job
	a.notice = ""
	var records []usage.Record
	cfg.OnCompactUsage = func(u llm.Usage) { records = append(records, usage.New(p.ID, model, "compact", u, info.Cost)) }
	go func() {
		var rev store.Revision
		if persist {
			cfg.BeforeCompact = func(count int) error { var e error; rev, e = db.CheckpointRevision(id, len(h), count); return e }
		}
		cp, err := agent.Compact(ctx, cfg, h, old)
		s.aiPost(func(st *State) {
			defer cancel()
			a := &st.ai
			if a.meter.job != job || a.conv != id {
				if persist {
					for _, r := range records {
						_ = db.RecordUsage(id, r)
					}
				}
				return
			}
			a.meter.job = nil
			a.meter.records = append(a.meter.records, records...)
			st.flushUsage()
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			if len(a.history) != len(h) {
				err = store.ErrStaleCheckpoint
			}
			if err == nil {
				cp = st.measureCheckpoint(cp)
				cp = cp.WithCompactionEvent(a.meter.cp, len(a.history), false)
			}
			if err == nil && persist {
				err = db.CommitCheckpoint(id, rev, cp)
			}
			a.notice = ""
			switch {
			case errors.Is(err, context.Canceled):
				return
			case errors.Is(err, agent.ErrNothingToCompact):
				a.notice = st.compactText(2)
			case err != nil:
				a.notice = st.compactText(5)
			default:
				st.showCheckpoint(cp, st.compactText(6))
			}
		})
	}()
}

// measureCheckpoint uses the same request and projection as the context meter.
// Keep a calibrated estimate until the provider measures the next request.
func (s *State) measureCheckpoint(cp contextmgr.Checkpoint) contextmgr.Checkpoint {
	a := &s.ai
	req, limits, provider, ok := s.aiMeterRequest(a.meter.cp)
	if !ok {
		cp.Before, cp.After, cp.Anchor = 0, 0, nil
		cp.Released = a.meter.cp.Released
		return cp
	}
	projection := contextmgr.Projection{Provider: provider, Anchor: a.meter.snap.Next, RebaseHeader: true}
	beforeReq, before, _ := projection.Project(req, limits, !a.noPrune, false)
	req.Messages = cp.Apply(a.history)
	afterReq, after, _ := projection.Project(req, limits, !a.noPrune, false)
	cp.Anchor = contextmgr.RebaseAfterCompaction(projection.Anchor, beforeReq, afterReq, before, after)
	cp.Before, cp.After = before.Used, after.Used
	if cp.Anchor != nil {
		cp.After = cp.Anchor.Total()
	}
	cp.Released = a.meter.cp.Released + max(0, cp.Before-cp.After)
	return cp
}

func (s *State) showCheckpoint(cp contextmgr.Checkpoint, label string) {
	a := &s.ai
	a.meter.cp = cp
	s.updateAIMeter()
	a.appendItem(aiItem{kind: aiCompacted, text: label, compactHint: compactionHint(cp.Before, cp.After)})
	s.aiMessagesToEnd()
}

func compactionHint(before, after int) string {
	if before <= 0 {
		return ""
	}
	return fmt.Sprintf("≈ %s → %s tokens", groupDigits(before), groupDigits(after))
}

// Restore markers at their original message boundaries. They remain UI-only
// and never become messages sent to the model.
func (s *State) restoreCompactionMarkers(boundaries []int) {
	a := &s.ai
	events := a.meter.cp.CompactionEvents()
	if len(events) == 0 || len(boundaries) == 0 {
		return
	}
	byPosition := make(map[int][]contextmgr.CompactionEvent)
	for _, event := range events {
		at := min(max(event.At, 0), len(boundaries)-1)
		byPosition[at] = append(byPosition[at], event)
	}
	items := make([]aiItem, 0, len(a.items)+len(events))
	for position, start := range boundaries {
		for _, event := range byPosition[position] {
			label := s.compactText(6)
			if event.Automatic {
				label = s.messages.AISettings.AutoCompacted
			}
			items = append(items, aiItem{kind: aiCompacted, text: label, compactHint: compactionHint(event.Before, event.After)})
		}
		if position+1 < len(boundaries) {
			items = append(items, a.items[start:boundaries[position+1]]...)
		}
	}
	a.replaceItems(items)
}

// configureCompaction captures only the durable history. Agent tool messages
// produced by this Run are appended by aiFinished, after the last request.
func (s *State) configureCompaction(cfg *agent.Config, run *aiRun, p store.Provider, prices modelcatalog.Prices) {
	a := &s.ai
	if store.IsCLIKind(p.Kind) {
		return
	}
	cfg.OnCompacting = func(active bool) {
		s.aiPost(func(st *State) {
			if st.ai.run == run {
				run.compacting = active
			}
		})
	}
	cfg.AutoPrune = !a.noPrune
	cfg.AutoCompact = !a.noCompact
	cfg.Checkpoint = a.meter.cp
	id, db, n := a.conv, a.store, len(a.history)
	persist := id != 0 && db != nil && a.settings.keepHistory
	cfg.OnCompactUsage = func(u llm.Usage) {
		r := usage.New(p.ID, cfg.Model, "compact", u, prices)
		s.aiPost(func(st *State) {
			if st.ai.run != run {
				return
			}
			st.ai.meter.records = append(st.ai.meter.records, r)
			st.flushUsage()
		})
	}
	var rev store.Revision
	if persist {
		cfg.BeforeCompact = func(count int) error { var e error; rev, e = db.CheckpointRevision(id, n, count); return e }
	}
	cfg.OnCheckpoint = func(cp contextmgr.Checkpoint) error {
		if persist {
			if e := db.CommitCheckpoint(id, rev, cp); e != nil {
				return e
			}
		}
		s.aiPost(func(st *State) {
			if st.ai.run == run && st.ai.conv == id {
				st.showCheckpoint(cp, st.messages.AISettings.AutoCompacted)
			}
		})
		return nil
	}
}
