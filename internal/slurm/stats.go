package slurm

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"
)

type Step struct {
	Tasks int
	CPU   float64 // aggregate CPU seconds
	Peak  float64 // largest task RSS in MiB
}

type Sample struct {
	Node *NodeSample
	// An allocation can remain active after all compute steps have exited.
	// Slurm's containment step is not a measurement of the workload.
	ExternOnly       bool
	At               time.Time
	CPUs             int
	Steps            map[string]Step
	Efficiency, Peak float64 // negative values are unavailable
}

func Stats(ctx context.Context, r Runner, jobs []Job) (map[string]Sample, error) {
	ids := make([]string, 0, len(jobs))
	for _, j := range jobs {
		if !j.Actionable() || j.State != "RUNNING" {
			return nil, ErrChanged
		}
		ids = append(ids, j.NumericID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 64 {
		return nil, ErrChanged
	}
	out, err := run(ctx, r, "sstat -a -n -P -j "+strings.Join(ids, ",")+" -o JobID%64,NTasks,AveCPU,MaxRSS")
	if err != nil {
		return nil, err
	}
	return parseStats(out, jobs, time.Now())
}

func parseStats(out string, jobs []Job, at time.Time) (map[string]Sample, error) {
	result := make(map[string]Sample)
	byID := make(map[string]Job)
	for _, j := range jobs {
		byID[j.NumericID] = j
		byID[j.ID] = j
	}
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 4 {
			return nil, ErrFormat
		}
		id, name, ok := strings.Cut(strings.TrimSpace(f[0]), ".")
		if !ok {
			return nil, ErrFormat
		}
		j, found := byID[id]
		if !found {
			continue
		}
		s := result[j.Key()]
		if s.Steps == nil {
			s = Sample{At: at, CPUs: j.CPUs, Steps: map[string]Step{}, Peak: -1, Efficiency: -1}
		}
		if name == "extern" {
			if len(s.Steps) == 0 {
				s.ExternOnly = true
				result[j.Key()] = s
			}
			continue
		}
		s.ExternOnly = false
		n, _ := strconv.Atoi(strings.TrimSpace(f[1]))
		cpu := seconds(strings.TrimSpace(f[2]))
		peak := mib(strings.TrimSpace(f[3]))
		if n <= 0 || cpu < 0 {
			cpu = -1
		} else {
			cpu *= float64(n)
		}
		s.Steps[name] = Step{Tasks: n, CPU: cpu, Peak: peak}
		s.Peak = max(s.Peak, peak)
		result[j.Key()] = s
	}
	return result, nil
}

// Rates are only comparable across two complete readings of the same steps.
func (s Sample) Rate(prev Sample) float64 {
	if s.CPUs == prev.CPUs {
		if rate := s.Node.cpuRate(prev.Node, s.CPUs); rate >= 0 {
			return rate
		}
	}
	if s.Node != nil && s.Node.Baseline != nil {
		if rate := s.Node.cpuRate(s.Node.Baseline, s.CPUs); rate >= 0 {
			return rate
		}
	}
	if !s.At.IsZero() && s.At.Equal(prev.At) && len(s.Steps) > 0 && s.CPUs == prev.CPUs {
		return prev.Efficiency
	}
	elapsed := s.At.Sub(prev.At).Seconds()
	if elapsed <= 0 || s.CPUs <= 0 || s.CPUs != prev.CPUs || len(s.Steps) == 0 || len(s.Steps) != len(prev.Steps) {
		return -1
	}
	var delta float64
	for name, cur := range s.Steps {
		old, ok := prev.Steps[name]
		if !ok || cur.Tasks != old.Tasks || old.CPU < 0 || cur.CPU < old.CPU {
			return -1
		}
		delta += cur.CPU - old.CPU
	}
	return 100 * delta / (elapsed * float64(s.CPUs))
}

func seconds(v string) float64 {
	var total float64
	if days, rest, ok := strings.Cut(v, "-"); ok {
		d, e := strconv.Atoi(days)
		if e != nil || d < 0 {
			return -1
		}
		total = float64(d) * 86400
		v = rest
	}
	parts := strings.Split(v, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return -1
	}
	factor := 1.0
	for i := len(parts) - 1; i >= 0; i-- {
		n, e := strconv.ParseFloat(parts[i], 64)
		if e != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return -1
		}
		total += n * factor
		factor *= 60
	}
	return total
}

func mib(s string) float64 {
	if s == "" {
		return -1
	}
	mult := 1.0 / (1024 * 1024)
	if i := strings.IndexByte("KMGTP", s[len(s)-1]); i >= 0 {
		mult = math.Pow(1024, float64(i-1))
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return -1
	}
	return v * mult
}
