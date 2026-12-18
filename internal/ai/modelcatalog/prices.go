package modelcatalog

import (
	"encoding/json"
	"strings"
)

type pricedModel struct {
	provider, key, canonical string
	price                    Prices
}

// ModelPrices resolves a reference price using only the entered model name.
// Prefer a nonzero author price when available. Otherwise use the most common
// nonzero price schedule among exact matches, counting each provider once.
func (c Catalog) ModelPrices(name string) (Prices, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Prices{}, false
	}
	var matches []pricedModel
	for provider, p := range c {
		if m, ok := p.Models[name]; ok {
			matches = append(matches, pricedModel{provider, name, m.CanonicalModelID, m.Cost})
		}
	}
	if len(matches) == 0 {
		// Also accept the canonical ID or display name from the catalog.
		for provider, p := range c {
			for key, m := range p.Models {
				_, short, _ := strings.Cut(m.CanonicalModelID, "/")
				if strings.EqualFold(key, name) || strings.EqualFold(m.CanonicalModelID, name) ||
					(short != "" && strings.EqualFold(short, name)) || strings.EqualFold(m.Name, name) {
					matches = append(matches, pricedModel{provider, key, m.CanonicalModelID, m.Cost})
				}
			}
		}
	}
	if len(matches) == 0 {
		return Prices{}, false
	}

	// An identical alias can refer to different models. Avoid combining them.
	canonical := ""
	for _, m := range matches {
		if m.canonical == "" {
			continue
		}
		if canonical != "" && !strings.EqualFold(canonical, m.canonical) {
			return Prices{}, false
		}
		canonical = m.canonical
	}
	var freeAuthorPrice *Prices
	if author, _, ok := strings.Cut(canonical, "/"); ok {
		var official []pricedModel
		for key, m := range c[author].Models {
			if strings.EqualFold(m.CanonicalModelID, canonical) {
				if validPrice, nonzero := priceQuality(m.Cost); validPrice {
					if nonzero {
						official = append(official, pricedModel{author, key, canonical, m.Cost})
					} else {
						p := m.Cost
						freeAuthorPrice = &p
					}
				}
			}
		}
		if len(official) > 0 {
			best := official[0]
			for _, m := range official[1:] {
				if preferredModelKey(m.key, best.key, name, canonical) {
					best = m
				}
			}
			best.price.FromCatalog = true
			return best.price, true
		}
	}

	// Multiple aliases from one provider must not give it extra weight.
	byProvider := make(map[string]pricedModel)
	for _, m := range matches {
		if prev, ok := byProvider[m.provider]; !ok || preferredModelKey(m.key, prev.key, name, canonical) {
			byProvider[m.provider] = m
		}
	}
	type group struct {
		price             Prices
		count             int
		nonzero, complete bool
	}
	groups := make(map[string]group)
	for _, m := range byProvider {
		valid, nonzero := priceQuality(m.price)
		if !valid {
			continue
		}
		b, err := json.Marshal(m.price)
		if err != nil {
			continue
		}
		key := string(b)
		g := groups[key]
		g.price, g.nonzero = m.price, nonzero
		g.complete = m.price.Input != nil && m.price.Output != nil
		g.count++
		groups[key] = g
	}
	var best group
	bestKey := ""
	for key, g := range groups {
		if bestKey == "" || (g.nonzero && !best.nonzero) ||
			(g.nonzero == best.nonzero && g.complete && !best.complete) ||
			(g.nonzero == best.nonzero && g.complete == best.complete && (g.count > best.count || g.count == best.count && key < bestKey)) {
			best, bestKey = g, key
		}
	}
	if !best.nonzero && freeAuthorPrice != nil {
		p := *freeAuthorPrice
		p.FromCatalog = true
		return p, true
	}
	if bestKey == "" {
		return Prices{}, false
	}
	best.price.FromCatalog = true
	return best.price, true
}

func preferredModelKey(key, previous, requested, canonical string) bool {
	_, short, _ := strings.Cut(canonical, "/")
	rank := func(k string) int {
		switch {
		case strings.EqualFold(k, requested):
			return 0
		case canonical != "" && strings.EqualFold(k, canonical):
			return 1
		case short != "" && strings.EqualFold(k, short):
			return 2
		default:
			return 3
		}
	}
	a, b := rank(key), rank(previous)
	return a < b || a == b && key < previous
}

func priceQuality(p Prices) (valid, nonzero bool) {
	if p.Input == nil && p.Output == nil {
		return false, false
	}
	for _, n := range []*json.Number{p.Input, p.Output} {
		if n == nil {
			continue
		}
		v, err := n.Float64()
		if err != nil || v < 0 {
			return false, false
		}
		nonzero = nonzero || v > 0
	}
	return true, nonzero
}
