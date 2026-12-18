package contextmgr

import (
	"crypto/sha256"
	"encoding/json"
	"hash"

	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
)

// Anchor describes the last measured input and its assistant reply. Only
// fingerprints and counts travel through the usage ledger, never prompt text.
type Anchor struct {
	Provider, Model         string
	Window, Count, Measured int
	EstimatedReply          int
	EstimatedAdjustment     int `json:",omitempty"`
	Header, Prefix          [32]byte
	Parts                   Breakdown
	Cuts                    map[int]Cut
}

// Total includes locally estimated changes since the last provider measurement.
func (a *Anchor) Total() int { return a.Measured + a.EstimatedReply + a.EstimatedAdjustment }

func header(r llm.Request) [32]byte {
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode(r.System)
	enc.Encode(r.ReasoningEffort)
	for _, tool := range r.Tools {
		enc.Encode(tool.Name)
		enc.Encode(tool.Description)
		enc.Encode([]byte(tool.Schema))
	}
	return sum(h)
}
func sum(h hash.Hash) (out [32]byte) { copy(out[:], h.Sum(nil)); return }
func prefix(messages []llm.Message, reply *llm.Message) [32]byte {
	h := sha256.New()
	enc := json.NewEncoder(h)
	write := func(m llm.Message) {
		enc.Encode(m.Role)
		enc.Encode(m.Text)
		enc.Encode(m.ToolCallID)
		enc.Encode(len(m.ToolCalls))
		for _, c := range m.ToolCalls {
			enc.Encode(c.ID)
			enc.Encode(c.Name)
			enc.Encode(c.Arguments)
			enc.Encode([]byte(c.ExtraContent))
		}
		enc.Encode(len(m.Thinking))
		for _, t := range m.Thinking {
			enc.Encode(t)
		}
		enc.Encode(len(m.Images))
		for _, i := range m.Images {
			enc.Encode(i.MediaType)
			enc.Encode(sha256.Sum256(i.Data))
		}
	}
	for _, m := range messages {
		write(m)
	}
	if reply != nil {
		write(*reply)
	}
	return sum(h)
}

// InputTokens already includes cache reads and writes in Motty's normalized
// usage. OutputTokens includes provider-reported reasoning where available.
func NewAnchor(provider string, r llm.Request, reply llm.Message, u llm.Usage, s Snapshot) *Anchor {
	if u.InputTokens <= 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 || u.CacheReadTokens > u.InputTokens-u.CacheWriteTokens {
		return nil
	}
	if reply.Text == "" && len(reply.ToolCalls) == 0 {
		return nil
	}
	parts := reconcileBreakdown(s.Breakdown, u.InputTokens)
	estimatedReply := 0
	if u.OutputTokens == 0 {
		estimatedReply = MessageTokens(reply)
		parts.Messages += estimatedReply
	} else {
		parts.Messages += u.OutputTokens
	}
	return &Anchor{
		Provider: provider, Model: r.Model, Window: s.Window, Count: len(r.Messages) + 1,
		Measured: u.InputTokens + u.OutputTokens, EstimatedReply: estimatedReply,
		Cuts: s.cuts, Header: header(r), Prefix: prefix(r.Messages, &reply), Parts: parts,
	}
}

// RebaseAfterCompaction carries a measured context through a local summary.
// The unchanged prompt and tools retain their counts. Message counts are
// estimated in proportion to their before/after sizes until the next request
// supplies fresh provider usage.
func RebaseAfterCompaction(source *Anchor, before, after llm.Request, measured, projected Snapshot) *Anchor {
	if source == nil || measured.Measured <= 0 || len(after.Messages) == 0 ||
		before.Model != after.Model || source.Model != after.Model ||
		source.Window != measured.Window || header(before) != header(after) {
		return nil
	}
	oldParts, newParts := Estimate(before), Estimate(after)
	oldContent := oldParts.Messages + oldParts.Results
	newContent := newParts.Messages + newParts.Results
	headerSize := measured.System + measured.Tools
	if oldContent <= 0 || measured.Used < headerSize {
		return nil
	}
	content := int((int64(measured.Used-headerSize)*int64(newContent) + int64(oldContent)/2) / int64(oldContent))
	total := headerSize + content
	newParts.System, newParts.Tools = measured.System, measured.Tools
	return &Anchor{
		Provider: source.Provider, Model: after.Model, Window: measured.Window,
		Count: len(after.Messages), Measured: measured.Measured,
		EstimatedAdjustment: total - measured.Measured,
		Header:              header(after), Prefix: prefix(after.Messages, nil),
		Parts: reconcileBreakdown(newParts, total), Cuts: projected.cuts,
	}
}

// Projection validates the exact request header at dispatch. The composer can
// preview the previous header before the next request's tools are assembled.
type Projection struct {
	Anchor       *Anchor
	Provider     string
	Preview      bool
	RebaseHeader bool // Estimate changed prompt and tools for the composer.
}

func (p Projection) measure(r llm.Request, l modelcatalog.Limits) (Snapshot, error) {
	a := p.Anchor
	if a == nil || a.Provider != p.Provider || a.Model != r.Model || a.Window != l.Context || a.Count <= 0 || a.Count > len(r.Messages) || (!p.Preview && !p.RebaseHeader && a.Header != header(r)) || a.Prefix != prefix(r.Messages[:a.Count], nil) {
		return Measure(r, l)
	}
	extra := Estimate(llm.Request{Messages: r.Messages[a.Count:]})
	// Older anchors stored local estimates alongside a provider measurement.
	// Reconcile them before displaying or using the breakdown.
	b := reconcileBreakdown(a.Parts, a.Total())
	if p.RebaseHeader && a.Header != header(r) {
		current := Estimate(llm.Request{System: r.System, Tools: r.Tools})
		b.System, b.Tools = current.System, current.Tools
	}
	b.Messages += extra.Messages
	b.Results += extra.Results
	n, e := requestBudget(r, l)
	return Snapshot{Breakdown: b, Window: l.Context, Budget: n, Model: r.Model, Measured: a.Measured, Used: b.Total()}, e
}

// reconcileBreakdown allocates a measured total across locally estimated parts.
// System and tool definitions are retained when possible, and the remaining
// tokens are shared among messages, tool results and the summary.
func reconcileBreakdown(b Breakdown, total int) Breakdown {
	if total <= 0 {
		return Breakdown{}
	}
	if b.Total() == total {
		return b
	}
	share := func(n, denominator int) int {
		return int(int64(total) * int64(n) / int64(denominator))
	}
	header := b.System + b.Tools
	if header > total {
		system := share(b.System, header)
		return Breakdown{System: system, Tools: total - system}
	}
	left := total - header
	out := Breakdown{System: b.System, Tools: b.Tools}
	weight := b.Messages + b.Results + b.Summary
	if weight == 0 {
		out.Messages = left
		return out
	}
	part := func(n int) int { return int(int64(left) * int64(n) / int64(weight)) }
	out.Results, out.Summary = part(b.Results), part(b.Summary)
	out.Messages = left - out.Results - out.Summary
	if b.Messages == 0 {
		if b.Results > 0 {
			out.Results += out.Messages
		} else {
			out.Summary += out.Messages
		}
		out.Messages = 0
	}
	return out
}
