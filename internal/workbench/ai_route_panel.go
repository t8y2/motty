package workbench

import (
	"motty/internal/ai/routing"
	"motty/internal/ai/store"
)

func (r *aiRouting) canLock() bool {
	return r.Policy.Fail == routing.Auto || r.Policy.Schedule == routing.Auto || r.Policy.Return && r.Policy.Fail != routing.Off
}
func (s *State) routeModels(groups bool) []routeModel {
	var out []routeModel
	for _, p := range s.aiMenuProviders() {
		provider, _ := s.aiProviderByID(p.id)
		if store.IsCLIKind(provider.Kind) {
			continue
		}
		if groups {
			out = append(out, routeModel{ID: p.id})
		}
		for _, m := range p.models {
			out = append(out, routeModel{ID: p.id, Name: m.name})
		}
	}
	return out
}
