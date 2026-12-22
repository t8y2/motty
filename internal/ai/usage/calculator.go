// Package usage accounts for individual provider calls, including failed requests.
package usage

import (
	"encoding/json"
	"math/big"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"time"
)

type Record struct {
	Context                   contextmgr.Snapshot
	ID, Provider, Model, Kind string
	Created                   time.Time
	Tokens                    llm.Usage
	Prices                    modelcatalog.Prices
	NanoUSD                   int64
	Complete                  bool
}

func New(provider, model, kind string, u llm.Usage, p modelcatalog.Prices) Record {
	n, ok := Cost(u, p)
	return Record{ID: llm.NewSessionID(), Provider: provider, Model: model, Kind: kind, Created: time.Now(), Tokens: u, Prices: p, NanoUSD: n, Complete: ok}
}
func Cost(u llm.Usage, p modelcatalog.Prices) (int64, bool) {
	if u == (llm.Usage{}) {
		return 0, false
	}
	p = p.At(u.InputTokens)
	counts := []int{u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens}
	sum := new(big.Rat)
	complete := true
	for i, price := range []*json.Number{p.Input, p.Output, p.Read, p.Write} {
		if counts[i] == 0 {
			continue
		}
		if price == nil || counts[i] < 0 {
			complete = false
			continue
		}
		r, ok := new(big.Rat).SetString(price.String())
		if !ok || r.Sign() < 0 {
			complete = false
			continue
		}
		sum.Add(sum, r.Mul(r, big.NewRat(int64(counts[i])*1000, 1)))
	}
	sum.Add(sum, big.NewRat(1, 2))
	n := new(big.Int).Quo(sum.Num(), sum.Denom())
	if !n.IsInt64() {
		return 0, false
	}
	return n.Int64(), complete
}
