package slurm

import (
	"encoding/csv"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
)

type rawGPU struct {
	allocation, nvml, smi, pmon string
	pci                         []string
}

func (r rawGPU) allocated(job string) []int {
	fields := make(map[string]string)
	for word := range strings.FieldsSeq(r.allocation) {
		k, v, _ := strings.Cut(word, "=")
		switch k {
		case "JobId", "JobState", "NumNodes", "GRES":
			fields[k] = v
		}
	}
	if fields["JobId"] != job || fields["JobState"] != "RUNNING" || fields["NumNodes"] != "1" {
		return nil
	}
	minors, _ := parseMinors(fields["GRES"])
	return minors
}

func gpuInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// Resolve the PCI bus ID against the kernel device minor. Keep the reported
// index for pmon even when other visible cards are skipped.
func (r rawGPU) smiCards() []GPUCard {
	byBus := map[string]int{}
	for _, info := range r.pci {
		bus, minor := "", -1
		for line := range strings.SplitSeq(info, "\n") {
			k, v, _ := strings.Cut(line, ":")
			switch strings.TrimSpace(k) {
			case "Bus Location":
				bus = strings.ToLower(strings.TrimSpace(v))
			case "Device Minor":
				minor = gpuInt(v)
			}
		}
		if len(bus) == 12 && minor >= 0 {
			byBus[bus] = minor
		}
	}
	reader := csv.NewReader(strings.NewReader(r.smi))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = 9
	rows, err := reader.ReadAll()
	if err != nil {
		return nil
	}
	var cards []GPUCard
	for _, f := range rows {
		index := gpuInt(f[0])
		if index < 0 || len(f[1]) < 12 || (f[2] != "Disabled" && f[2] != "[N/A]" && f[2] != "N/A") {
			continue
		}
		minor, ok := byBus[strings.ToLower(f[1][len(f[1])-12:])]
		if !ok {
			continue
		}
		card := GPUCard{index: index, Minor: minor, Util: gpuInt(f[3]), Used: gpuInt(f[4]), Total: gpuInt(f[5]), Temp: gpuInt(f[6]), Power: -1, Model: f[8]}
		if w, err := strconv.ParseFloat(f[7], 64); err == nil && w >= 0 && w < 1e6 {
			card.Power = int(math.Round(w * 1000))
		}
		cards = append(cards, card)
	}
	return cards
}

func (r rawGPU) cards(minors []int) []GPUCard {
	var cards []GPUCard
	if r.nvml != "" {
		if json.Unmarshal([]byte(r.nvml), &cards) != nil {
			return nil
		}
		for i := range cards {
			// The Python probe enumerates handles in NVML index order.
			cards[i].index = i
			cards[i].Used >>= 20
			cards[i].Total >>= 20
		}
	} else {
		cards = r.smiCards()
	}
	// Some clusters expose every card on the node. Require each allocated
	// device exactly once, without counting any other job's devices.
	selected := cards[:0]
	seen := map[int]bool{}
	indices := map[int]bool{}
	for _, c := range cards {
		if indices[c.index] {
			return nil
		}
		indices[c.index] = true
		if !slices.Contains(minors, c.Minor) {
			continue
		}
		if seen[c.Minor] || c.Used < 0 || c.Total <= 0 || c.Used > c.Total || c.Util < -1 || c.Util > 100 {
			return nil
		}
		seen[c.Minor] = true
		selected = append(selected, c)
	}
	if len(selected) != len(minors) {
		return nil
	}
	return selected
}

// pmon columns vary by driver. Match by heading and by membership of the
// job's cgroup, not by a command name or an unverified process index.
func (r rawGPU) processes(pids map[int]bool, cards []GPUCard) []GPUProcess {
	allocated := make(map[int]int, len(cards))
	for _, card := range cards {
		allocated[card.index] = card.Minor
	}
	var header []string
	seen := map[int]bool{}
	var result []GPUProcess
	for line := range strings.SplitSeq(r.pmon, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "#" {
			if slices.Contains(f, "pid") {
				header = f[1:]
			}
			continue
		}
		column := func(name string) string {
			if i := slices.Index(header, name); i >= 0 && i < len(f) {
				return f[i]
			}
			return ""
		}
		index := gpuInt(column("gpu"))
		if index < 0 {
			return nil
		}
		device := index
		if len(allocated) > 0 {
			minor, ok := allocated[index]
			if !ok {
				continue
			}
			device = minor
		}
		seen[index] = true
		if column("pid") == "-" {
			continue
		}
		pid := gpuInt(column("pid"))
		if pid <= 0 {
			return nil
		}
		if !pids[pid] {
			continue
		}
		sm := gpuInt(column("sm"))
		if sm > 100 {
			sm = -1
		}
		result = append(result, GPUProcess{GPU: device, PID: pid, SM: sm, MiB: gpuInt(column("fb"))})
	}
	if len(seen) == 0 || len(cards) > 0 && len(seen) != len(cards) {
		return nil
	}
	if result == nil && len(cards) > 0 {
		return []GPUProcess{}
	}
	return result
}
