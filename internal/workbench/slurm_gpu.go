package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"motty/internal/i18n"
	"motty/internal/slurm"
)

type slurmStepWatches map[string]*slurm.StepWatch

func (w slurmStepWatches) stop(key string) {
	if watch := w[key]; watch != nil {
		watch.Close()
		delete(w, key)
	}
}

func (w slurmStepWatches) stopAll() {
	for key := range w {
		w.stop(key)
	}
}

type slurmStepRetry struct {
	until  time.Time
	reason string
}

// A failed step must not interrupt the other jobs or restart on every tick.
func (c *slurmCycle) collect(ctx, lifetime context.Context, conn Connection, running []slurm.Job, samples map[string]slurm.Sample, m *i18n.SlurmMessages, opts slurm.MonitorOptions, mode string) string {
	w := c.steps
	if c.retry == nil {
		c.retry = make(map[string]slurmStepRetry)
	}
	maps.DeleteFunc(c.retry, func(key string, r slurmStepRetry) bool {
		return !time.Now().Before(r.until) || !slices.ContainsFunc(running, func(j slurm.Job) bool { return j.Key() == key })
	})
	var failed []string
	report := func(job slurm.Job, err error, reason string) {
		switch {
		case errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil:
			reason = m.GPUTimeout
		case errors.Is(err, slurm.ErrFormat) || errors.Is(err, slurm.ErrChanged):
			reason = m.GPUMapping
		case errors.Is(err, slurm.ErrPortsBusy):
			reason = m.PortsBusy
		case errors.Is(err, slurm.ErrListener):
			reason = m.ListenerFailed
		case errors.Is(err, slurm.ErrTCPRoute):
			reason = m.RouteFailed
		case errors.Is(err, slurm.ErrPortRange):
			reason = m.BadPorts
		case errors.Is(err, slurm.ErrGPULimit):
			reason = m.GPULimit
		case errors.Is(err, slurm.ErrSessionLimit):
			reason = m.SessionLimit
		}
		c.retry[job.Key()] = slurmStepRetry{time.Now().Add(time.Minute), reason}
		failed = append(failed, job.ID+" ("+reason+")")
	}
	for key, watch := range w {
		if !slices.ContainsFunc(running, watch.Matches) {
			w.stop(key)
		}
	}
	// Keep queue validation sequential. TCP listeners can start and sample
	// concurrently, but only this worker mutates watches and accounting.
	type reading struct {
		job    slurm.Job
		sample slurm.Sample
		err    error
	}
	commit := func(result reading) {
		key := result.job.Key()
		if result.err != nil {
			w.stop(key)
			report(result.job, result.err, m.GPUExited)
			return
		}
		samples[key] = result.sample
	}
	var pending []chan reading
	pipe, ok := conn.(slurm.PipeRunner)
	for _, job := range running {
		if !needsStep(job, samples[job.Key()], opts.GPU, mode) && w[job.Key()] == nil {
			continue
		}
		key := job.Key()
		if retry, ok := c.retry[key]; ok {
			failed = append(failed, job.ID+" ("+retry.reason+")")
			continue
		}
		base := samples[key]
		if w[key] != nil && w[key].GPU() != (opts.GPU && job.GPUs > 0) {
			w.stop(key)
		}
		if w[key] == nil {
			if !ok {
				report(job, nil, m.GPUChannel)
				continue
			}
			agent, err := slurm.StartStep(ctx, lifetime, pipe, job, opts)
			if err != nil {
				report(job, err, m.GPUQueue)
				continue
			}
			w[key] = agent
		}
		watch := w[key]
		read := func() reading {
			sample, err := watch.Sample(ctx, job, base)
			return reading{job, sample, err}
		}
		if mode == "tcp" {
			done := make(chan reading, 1)
			pending = append(pending, done)
			go func() { done <- read() }()
		} else {
			commit(read())
		}
	}
	for _, done := range pending {
		commit(<-done)
	}
	return strings.Join(failed, ", ")
}

func hasSlurmGPU(j slurm.Job) bool { return j.GPUs > 0 }

func (v *slurmView) hasGPU() bool {
	return slices.ContainsFunc(v.watched, hasSlurmGPU)
}

func slurmGPUMetric(metric int) bool {
	return metric == slurmSM || metric == slurmVRAM || metric == slurmCardMemory || metric == slurmCardUtil
}

func needsStep(j slurm.Job, s slurm.Sample, gpu bool, mode string) bool {
	if mode == "slurm" || mode == "tcp" {
		return true
	}
	if mode != "hybrid" {
		return false
	}
	n := s.Node
	return gpu && j.GPUs > 0 && (n == nil || len(n.Cards) != j.GPUs) || !n.HasCPU() || n.Memory == nil
}

type slurmCycle struct {
	config     slurmPreferences
	steps      slurmStepWatches
	retry      map[string]slurmStepRetry
	failure    string
	accounting map[string]slurm.Sample
}

func (c *slurmCycle) sample(ctx, lifetime context.Context, conn Connection, running []slurm.Job, prev map[string]slurm.Sample, m *i18n.SlurmMessages, refresh bool) (map[string]slurm.Sample, error) {
	opt := slurm.MonitorOptions{Shell: c.config.Collector == "shell", GPU: slices.ContainsFunc(running, hasSlurmGPU), Python: c.config.Python}
	mode := c.config.Mode
	if mode == "tcp" {
		opt.TCP = true
		opt.Shell = false
		opt.PortRange = c.config.PortRange
	}
	if !opt.Shell && !slurm.ValidPython(opt.Python) {
		c.failure = m.BadPython
		return nil, slurm.ErrPath
	}
	if refresh {
		c.accounting, _ = slurm.Stats(ctx, conn, running)
	}
	samples := make(map[string]slurm.Sample)
	var direct []slurm.Job
	for _, j := range running {
		k := j.Key()
		if a, ok := c.accounting[k]; ok {
			samples[k] = a
		}
		if last := prev[k]; last.CPUs != j.CPUs || !last.Node.HasCPU() {
			opt.Initial = true
		}
		if mode != "tcp" && c.steps[k] == nil && (mode != "slurm" || time.Now().Before(c.retry[k].until)) {
			direct = append(direct, j)
		}
	}
	if len(direct) > 0 {
		opt.Cached = samples
		samples, _ = slurm.MonitorStats(ctx, conn, direct, opt)
		if samples == nil {
			samples = map[string]slurm.Sample{}
		}
	}
	c.failure = ""
	if mode == "tcp" || mode == "slurm" || mode == "hybrid" {
		if msg := c.collect(ctx, lifetime, conn, running, samples, m, opt, mode); msg != "" {
			c.failure = fmt.Sprintf(m.Failure, msg)
		}
	}
	// A device sum is meaningful only for a complete allocation. Keep other
	// jobs' readings, and keep CPU and memory even when a GPU is not visible.
	var missing []string
	for _, j := range running {
		n := samples[j.Key()].Node
		if j.GPUs > 0 && (n == nil || len(n.Cards) != j.GPUs) {
			missing = append(missing, j.ID)
			if n != nil {
				n.Cards = nil
				n.GPU = nil
			}
		}
	}
	if len(missing) > 0 && c.failure == "" {
		c.failure = fmt.Sprintf(m.Failure, strings.Join(missing, ", "))
	}
	if len(samples) < len(running) {
		return samples, slurm.ErrUnavailable
	}
	return samples, nil
}

func (v *slurmView) releaseCollectors() {
	if v.cancelCollectors != nil {
		v.cancelCollectors()
		v.collectorCtx, v.cancelCollectors = nil, nil
	}
	v.steps.stopAll()
}

func (v *slurmView) stopCollectors() {
	v.releaseCollectors()
	v.retry, v.queueAt = nil, time.Time{}
	v.accounting = nil
	v.failure = ""
}

func (v *slurmView) applyConfig(cfg slurmPreferences) {
	if v.config == cfg {
		return
	}
	v.stopCollectors()
	if len(v.history) > 0 {
		v.appendFrame(nil, time.Now())
	}
	v.config = cfg
}
