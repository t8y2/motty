package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/slurm"
	"motty/internal/sshconn"
)

var (
	hitSlurmOpen   = tree.ID(remoteToolsHits, "slurm-open")
	hitSlurmToggle = tree.ID(remoteToolsHits, "slurm-toggle")
)

type slurmPage int

const (
	slurmJobs slurmPage = iota
	slurmNodes
	slurmMonitor
)

type slurmView struct {
	run          *slurmRun
	filterMenu   bool
	focusJob     string
	detailGroups map[int]string
	picker       *slurmPicker
	colors       map[string]int

	config                       slurmPreferences
	queueAt                      time.Time
	retry                        map[string]slurmStepRetry
	accounting                   map[string]slurm.Sample
	failure                      string
	steps                        slurmStepWatches
	expand                       bool
	allocation                   *slurmAllocation
	job                          *slurm.Job
	node                         *slurm.Node
	finished                     []slurm.Job
	page                         slurmPage
	jobs                         []slurm.Job
	nodes                        []slurm.Node
	watched                      []slurm.Job
	history                      []slurmFrame
	latest                       map[string]slurm.Sample
	collectorCtx                 context.Context
	cancelCollectors             context.CancelFunc
	selected                     map[string]bool
	all                          bool
	filter, partition, nodeState string
	query, script                text.Editor
	searchField, scriptField     ui.Field
	list                         ui.ListState
	detail                       [][2]string
	confirm                      []slurm.Job
	submit                       bool
	metrics                      [slurmMetricCount]bool
	metricMenu                   bool
	minutes                      int
	refresh                      [4]slurmRefreshChoice
	activeRefresh                int
	backoffUntil                 time.Time
	pending                      bool
	failures                     int
	stale                        bool
	note                         string
	err                          error
	statsMissing                 bool
}

type slurmRefreshChoice struct {
	enabled  bool
	interval time.Duration
}

type slurmFrame struct {
	at     time.Time
	values map[string][slurmMetricCount]float64
}

func newSlurmView() *slurmView {
	v := &slurmView{metrics: [slurmMetricCount]bool{slurmEfficiency: true}, steps: make(slurmStepWatches), selected: map[string]bool{}, minutes: 30, activeRefresh: -1,
		refresh: [4]slurmRefreshChoice{
			slurmJobs:    {enabled: true, interval: 30 * time.Second},
			slurmNodes:   {enabled: true, interval: time.Minute},
			slurmMonitor: {enabled: true, interval: 5 * time.Second},
			3:            {enabled: true, interval: 5 * time.Minute},
		}}
	v.searchField.Bind(&v.query)
	v.scriptField.Bind(&v.script)
	return v
}

func (state *State) slurmOffered(s *Session) bool {
	return state.options.OpenContentWindow != nil && state.remoteToolsOffered(s) && s.hasServer() && !s.interactiveOnlySession() && !deviceConsoleSession(s) && (s.host.System == sshconn.SystemUnknown || s.host.System.IsLinux())
}

func (state *State) openSlurm(s *Session) {
	if state.slurmOffered(s) {
		state.openRemoteToolMode(s, remoteProcesses, false, remoteModeSlurm)
	}
}

func (v *slurmView) dialogOpen() bool {
	return v.run != nil || v.detail != nil || v.confirm != nil || v.submit || v.allocation != nil || v.picker != nil
}

func (v *slurmView) back() bool {
	open := v.dialogOpen()
	if v.run != nil {
		v.run = nil
	} else {
		v.closeDialogs()
	}
	return open
}

func (v *slurmView) closeDialogs() {
	if v.picker != nil {
		v.picker.cancel()
		v.picker = nil
	}
	v.run = nil
	v.job = nil
	v.node = nil
	v.allocation = nil
	v.detail = nil
	v.detailGroups = nil
	v.confirm = nil
	v.submit = false
}

func (v *slurmView) clearSearch() {
	v.query.MoveTo(0, false)
	v.query.MoveTo(v.query.RuneCount(), true)
	v.query.DeleteBackward()
}

func (v *slurmView) switchPage(page slurmPage) {
	v.closeDialogs()
	v.metricMenu = false
	v.filterMenu = false
	if page != slurmMonitor {
		v.stopCollectors()
	}
	v.page = page
	v.finished = nil
	v.focusJob = ""
	v.partition = ""
	v.filter = ""
	v.nodeState = ""
	v.clearSearch()
	clear(v.selected)
	v.err = nil
	v.note = ""
	v.backoffUntil = time.Time{}
	v.failures = 0
	v.statsMissing = false
	v.list = ui.ListState{}
}

func (state *State) refreshSlurm() { state.readSlurm(true) }

func (state *State) readSlurm(force bool) {
	view := state.remote.slurm
	if view == nil || state.remote.loading || view.confirm != nil || view.submit || view.allocation != nil {
		return
	}
	source, ok := state.remoteSession()
	if !ok || source.interactiveOnlySession() {
		return
	}
	// Always use the authenticated account, even if another tool uses sudo.
	conn := source.conn
	lifetime := state.remoteToolsContext()
	view.selectRefresh(&state.remote.auto)
	view.applyConfig(state.slurmConfig())
	cycle := slurmCycle{config: view.config, steps: maps.Clone(view.steps), retry: maps.Clone(view.retry), accounting: view.accounting}
	refresh := force || time.Since(view.queueAt) >= 30*time.Second

	if view.page == slurmMonitor {
		if view.collectorCtx == nil {
			view.collectorCtx, view.cancelCollectors = context.WithCancel(lifetime)
		}
		lifetime = view.collectorCtx
	}
	prev := view.latest
	messages := state.slurmText()
	page, all, watch := view.page, view.all, slices.Clone(view.watched)
	expand := page == slurmJobs && view.expand || page == slurmMonitor && slices.ContainsFunc(watch, func(j slurm.Job) bool { return strings.Contains(j.ID, "_") })
	finished := page == slurmJobs && view.filter == "finished"
	state.remote.loading = true
	ctx, cancel := context.WithTimeout(lifetime, remoteTimeout)
	go func() {
		defer cancel()
		var jobs []slurm.Job
		var nodes []slurm.Node
		var samples map[string]slurm.Sample
		var err, statsErr error

		if page == slurmNodes {
			nodes, err = slurm.Nodes(ctx, conn)
		} else if finished {
			jobs, err = slurm.Finished(ctx, conn, all)
		} else if page == slurmJobs || len(watch) > 0 {
			if page == slurmMonitor && !refresh {
				jobs = slices.Clone(watch)
			} else {
				jobs, err = slurm.Queue(ctx, conn, page == slurmJobs && all, expand)
			}
			if err == nil && page == slurmMonitor {
				running := updateWatched(watch, jobs)
				samples, statsErr = cycle.sample(ctx, lifetime, conn, running, prev, messages, refresh)
			}
		}
		state.postRemoteToolsUpdate(func(s *State) {
			if s.remote.slurm != view {
				return
			}
			s.remote.loading = false
			// Pausing can race with a successful reply already queued for the UI.
			if lifetime.Err() != nil {
				return
			}
			view.err = err
			view.stale = err != nil
			view.statsMissing = statsErr != nil
			if err != nil || statsErr != nil {
				view.failures = min(3, view.failures+1)
			} else {
				view.failures = 0
			}
			view.backoffUntil = time.Time{}
			if view.failures > 0 {
				view.backoffUntil = time.Now().Add(s.remote.auto.period() << view.failures)
			}
			if err != nil {
				view.stopCollectors()
				return
			}
			s.remote.collectedAt = time.Now()
			switch page {
			case slurmNodes:
				view.nodes = nodes
			case slurmJobs:
				if finished {
					view.finished = jobs
					return
				}
				view.jobs = jobs
				if len(view.selected) > 0 {
					valid := map[string]bool{}
					for _, j := range jobs {
						if j.Actionable() && view.selected[j.Key()] {
							valid[j.Key()] = true
						}
					}
					view.selected = valid
				}
			case slurmMonitor:
				view.steps = cycle.steps
				if !s.remote.auto.enabled {
					// A manual refresh is a single sample, not a persistent session.
					view.releaseCollectors()
				}
				if refresh {
					view.queueAt = s.remote.collectedAt
				}
				view.accounting = cycle.accounting
				view.retry, view.failure = cycle.retry, cycle.failure
				view.watched = watch
				view.checkMetrics()
				view.appendFrame(samples, s.remote.collectedAt)
				if view.job != nil && view.detail != nil {
					for _, j := range watch {
						if j.Key() == view.job.Key() {
							s.showSlurmSample(j, samples)
							break
						}
					}
				}
			}
		})
	}()
}

func updateWatched(watch, jobs []slurm.Job) []slurm.Job {
	live := map[string]slurm.Job{}
	for _, j := range jobs {
		live[j.Key()] = j
	}
	var running []slurm.Job
	for i, old := range watch {
		if j, ok := live[old.Key()]; ok && j.User == old.User {
			watch[i] = j
			if j.Actionable() && j.State == "RUNNING" {
				running = append(running, j)
			}
		} else {
			watch[i].State = ""
			watch[i].Nodes = ""
		}
	}
	return running
}

func (v *slurmView) appendFrame(samples map[string]slurm.Sample, now time.Time) {
	// Only the current frame needs per-process counters and device details.
	values := make(map[string][slurmMetricCount]float64, len(samples))
	for k, s := range samples {
		s.Efficiency = s.Rate(v.latest[k])
		if s.Node != nil {
			s.Node.Baseline = nil
		}
		samples[k] = s
		values[k] = slurmValues(s, true)
	}
	v.latest = samples
	v.history = append(v.history, slurmFrame{at: now, values: values})
	for len(v.history) > 1201 || now.Sub(v.history[0].at) > time.Hour {
		v.history[0] = slurmFrame{}
		v.history = v.history[1:]
	}
}

func (state *State) runSlurmAction() {
	v := state.remote.slurm
	session, ok := state.remoteSession()
	if !ok || session.interactiveOnlySession() || state.remote.loading || (!v.submit && v.confirm == nil) {
		return
	}
	targets, script, submit := v.confirm, v.script.String(), v.submit
	conn := session.conn
	v.err = nil
	state.remote.loading = true
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	go func() {
		defer cancel()
		var id string
		var err error
		if submit {
			id, err = slurm.Submit(ctx, conn, script)
		} else {
			err = slurm.Cancel(ctx, conn, targets)
		}
		state.postRemoteToolsUpdate(func(s *State) {
			if s.remote.slurm != v {
				return
			}
			s.remote.loading = false
			v.note = ""
			v.err = err
			if submit && err != nil {
				// Keep the editable path on rejection. If a job may already
				// exist, close the form and let the queue keep refreshing.
				if errors.Is(err, slurm.ErrUnknown) {
					v.submit = false
				}
				return
			}
			v.back()
			clear(v.selected)
			if err != nil {
				v.stale = true
				s.remote.auto.enabled = false
				return
			}
			if submit {
				v.switchPage(slurmJobs)
				v.all = false
				v.jobs = nil
				v.note = fmt.Sprintf(s.slurmText().Submitted, id)
				v.focusJob = id
			} else {
				v.note = s.slurmText().Cancelled
			}
			s.refreshSlurm()
		})
	}()
}

func (state *State) slurmStatus() string {
	v, m := state.remote.slurm, state.slurmText()
	switch {
	case state.remote.loading:
		return state.messages.Tools.RemoteLoading
	case v.err != nil:
		return state.slurmErrorText(v.err)
	case v.failure != "":
		return v.failure
	case v.statsMissing:
		return m.NoStats
	}
	return v.note
}

func (state *State) slurmErrorText(err error) string {
	m := state.slurmText()
	switch {
	case errors.Is(err, slurm.ErrResources):
		return m.InvalidResources
	case errors.Is(err, slurm.ErrChanged):
		return m.Changed
	case errors.Is(err, slurm.ErrPath):
		return m.InvalidPath
	case errors.Is(err, slurm.ErrUnknown):
		return m.Unknown
	case errors.Is(err, slurm.ErrUnavailable):
		return m.Missing
	}
	return strings.TrimSpace(err.Error())
}

// Each tab remembers its own local refresh choice, including the history
// filter. Only the current page owns the common remote-tools clock.
func (v *slurmView) selectRefresh(auto *remoteAutoRefresh) {
	index := int(v.page)
	if v.page == slurmJobs && v.filter == "finished" {
		index = 3
	}
	if index == v.activeRefresh {
		return
	}
	if v.activeRefresh >= 0 {
		old := &v.refresh[v.activeRefresh]
		old.interval, old.enabled = auto.interval, auto.enabled
	}
	v.activeRefresh = index
	next := v.refresh[index]
	auto.interval, auto.enabled = next.interval, next.enabled
	auto.restart()
	v.backoffUntil = time.Time{}
	v.failures = 0
}

func (s *State) tickSlurmRefresh() {
	v := s.remote.slurm
	if v.submit || v.confirm != nil || v.allocation != nil || v.detail != nil && v.page != slurmMonitor ||
		v.page == slurmMonitor && len(v.watched) == 0 || time.Now().Before(v.backoffUntil) {
		return
	}
	s.readSlurm(false)
}
