package slurm

import "time"

func emptySample(j Job) Sample { return Sample{At: time.Now(), CPUs: j.CPUs, Peak: -1, Efficiency: -1} }

// Sum only complete measurements. Keep individual clocks for rate calculations.
func aggregate(parts map[string]*NodeSample) *NodeSample {
	if len(parts) == 1 {
		for _, p := range parts {
			return p
		}
	}
	n := &NodeSample{Parts: parts, Memory: new(int64), Anon: new(int64), Cache: new(int64), GPU: []GPUProcess{}}
	prev := map[string]*NodeSample{}
	add := func(total **int64, value *int64) {
		if value == nil || *total == nil {
			*total = nil
			return
		}
		**total += *value
	}
	for host, p := range parts {
		add(&n.Memory, p.Memory)
		add(&n.Anon, p.Anon)
		add(&n.Cache, p.Cache)
		if p.Baseline != nil {
			prev[host] = p.Baseline
			p.Baseline = nil
		}
		n.Cards = append(n.Cards, p.Cards...)
		if p.GPU == nil && len(p.Cards) > 0 {
			n.GPU = nil
		} else if n.GPU != nil {
			n.GPU = append(n.GPU, p.GPU...)
		}
	}
	if len(prev) == len(parts) && len(prev) > 0 {
		n.Baseline = &NodeSample{Parts: prev}
	}
	if len(n.Cards) == 0 {
		n.GPU = nil
	}
	return n
}

func (n *NodeSample) HasCPU() bool {
	if n == nil {
		return false
	}
	if len(n.Parts) == 0 {
		return n.CPU != nil || n.Processes != nil
	}
	for _, p := range n.Parts {
		if !p.HasCPU() {
			return false
		}
	}
	return true
}

func (n *NodeSample) Estimated() bool {
	if n == nil {
		return false
	}
	for _, p := range n.Parts {
		if p.Estimated() {
			return true
		}
	}
	return n.Processes != nil
}
