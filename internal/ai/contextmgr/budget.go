// Package contextmgr builds a bounded view of an immutable transcript.
package contextmgr

import (
	"encoding/json"

	"errors"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
)

var ErrFull = errors.New("context limit exceeded")

func safetyMargin(window int) int { return min((window*3+99)/100, 4096) }

func Budget(window, inputCap, reserve int) (int, error) {
	if window <= 0 {
		return 0, nil
	}
	n := window - reserve
	if inputCap > 0 {
		n = min(n, inputCap)
	}
	n -= safetyMargin(window)
	if n <= 0 {
		return 0, ErrFull
	}
	return n, nil
}

type Breakdown struct{ System, Tools, Messages, Results, Summary int }

func (b Breakdown) Total() int { return b.System + b.Tools + b.Messages + b.Results + b.Summary }
func Tokens(s string) int {
	units := 0
	for _, r := range s {
		switch {
		case r > 65535:
			units += 9
		case r > 127:
			units += 5
		case r < '0' || r > 'z':
			units += 2
		default:
			units++
		}
	}
	return (units + 2) / 3
}
func MessageTokens(m llm.Message) int {
	n := 4 + Tokens(m.Text) + Tokens(m.ToolCallID) + len(m.Images)*2048
	for _, c := range m.ToolCalls {
		n += 8 + Tokens(c.Name) + Tokens(c.ID) + Tokens(c.Arguments) + Tokens(string(c.ExtraContent))
	}
	for _, t := range m.Thinking {
		n += Tokens(t.Text) + Tokens(t.Signature) + Tokens(t.Data)
	}
	return n
}
func Estimate(req llm.Request) Breakdown {
	b := Breakdown{System: Tokens(req.System) + 3}
	if len(req.Tools) > 0 {
		data, _ := json.Marshal(req.Tools)
		b.Tools = Tokens(string(data))
	}
	for _, m := range req.Messages {
		n := MessageTokens(m)
		if m.Role == llm.RoleTool {
			b.Results += n
		} else {
			b.Messages += n
		}
	}
	return b
}

// Cut pins the projection of a specific tool result without persisting its text.
type Cut struct {
	Digest [32]byte
	Limit  int
}

type Snapshot struct {
	cuts     map[int]Cut
	Measured int
	Next     *Anchor `json:",omitempty"`

	Breakdown
	Window, Budget, Used int
	Model                string
}

func Measure(req llm.Request, limits modelcatalog.Limits) (Snapshot, error) {
	b := Estimate(req)
	n, e := requestBudget(req, limits)
	return Snapshot{Breakdown: b, Window: limits.Context, Budget: n, Used: b.Total(), Model: req.Model}, e
}

func requestBudget(req llm.Request, limits modelcatalog.Limits) (int, error) {
	reserve := req.MaxTokens
	// Some catalogs report the whole shared window as the output ceiling.
	// Keep room for input and bound the actual output after projection.
	if reserve == 0 || (limits.Context > 0 && reserve >= limits.Context-safetyMargin(limits.Context)) {
		reserve = min(4096, limits.Context/4)
	}
	return Budget(limits.Context, limits.Input, reserve)
}

// OutputLimit keeps the configured maximum unless it exceeds the space
// remaining after the final input and safety margin. Zero means provider default.
func (s Snapshot) OutputLimit(maximum int) int {
	if s.Window <= 0 || maximum <= 0 {
		return maximum
	}
	return min(maximum, max(0, s.Window-s.Used-safetyMargin(s.Window)))
}

func Project(req llm.Request, limits modelcatalog.Limits, prune, emergency bool) (llm.Request, Snapshot, error) {
	return (Projection{}).Project(req, limits, prune, emergency)
}

// Project uses the same tool-result view for the composer and the wire request.
// Truncation never changes the stored transcript or the current tool protocol.
func (p Projection) Project(req llm.Request, limits modelcatalog.Limits, prune, emergency bool) (llm.Request, Snapshot, error) {
	if !prune || limits.Context <= 0 {
		s, e := p.measure(req, limits)
		return req, s, e
	}
	original := req.Messages
	req.Messages = append([]llm.Message(nil), original...)
	cuts := make(map[int]Cut)
	clip := func(i, limit int) {
		m := original[i]
		if c, ok := cuts[i]; ok && c.Limit <= limit {
			return
		}
		if Tokens(m.Text) <= limit {
			return
		}
		req.Messages[i].Text = Clip(m.Text, limit)
		cuts[i] = Cut{prefix(original[i:i+1], nil), limit}
	}
	for i, m := range original {
		if m.Role != llm.RoleTool {
			continue
		}
		limit := 4096
		if a := p.Anchor; a != nil && a.Model == req.Model && a.Provider == p.Provider && a.Window == limits.Context {
			if c, ok := a.Cuts[i]; ok && c.Limit >= 32 && c.Digest == prefix(original[i:i+1], nil) {
				limit = min(limit, c.Limit)
			}
		}
		clip(i, limit)
	}
	snap, e := p.measure(req, limits)
	if e == nil && (emergency || snap.Budget > 0 && snap.Used*100 >= 70*snap.Budget) {
		for i, m := range original[:RecentStart(original)] {
			if m.Role == llm.RoleTool && !ToolFailed(m) {
				clip(i, 512)
			}
		}
		snap, e = p.measure(req, limits)
		// A single live turn can exhaust the window. Reduce oldest completed
		// results first, retaining every call, result ID and user instruction.
		for _, limit := range []int{512, 128, 32} {
			if (!emergency || limit < 512) && (snap.Budget == 0 || snap.Used*100 < 85*snap.Budget) {
				break
			}
			remaining := snap.Used - snap.Budget*8/10
			for i, m := range req.Messages {
				if m.Role != llm.RoleTool {
					continue
				}
				before := Tokens(m.Text)
				clip(i, limit)
				remaining -= before - Tokens(req.Messages[i].Text)
				if !emergency && remaining <= 0 {
					break
				}
			}
			snap, e = p.measure(req, limits)
		}
	}
	snap.cuts = cuts
	return req, snap, e
}
