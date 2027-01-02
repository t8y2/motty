package workbench

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/slurm"
)

var hitSlurmDialogClose = tree.ID(remoteToolsHits, "slurm-dialog-close")

// The picker reads a separate snapshot of the user's queue. It never switches
// tabs or interrupts an existing monitor just to show candidates.
type slurmPicker struct {
	cancel  context.CancelFunc
	loading bool
	err     error
	jobs    []slurm.Job
	checked map[string]bool
	list    ui.ListState
}

func (s *State) openSlurmPicker() {
	v := s.remote.slurm
	source, ok := s.remoteSession()
	if !ok || source.interactiveOnlySession() || v.dialogOpen() {
		return
	}
	conn := source.conn
	ctx, cancel := context.WithTimeout(s.remoteToolsContext(), remoteTimeout)
	p := &slurmPicker{cancel: cancel, loading: true, checked: make(map[string]bool)}
	v.picker = p
	go func() {
		defer cancel()
		jobs, err := slurm.Queue(ctx, conn, false, true)
		s.postRemoteToolsUpdate(func(s *State) {
			if s.remote.slurm != v || v.picker != p {
				return
			}
			p.err, p.loading = err, false
			for _, j := range jobs {
				if j.Actionable() && !v.watching(j) {
					p.jobs = append(p.jobs, j)
				}
			}
		})
	}()
}

func (v *slurmView) watching(j slurm.Job) bool {
	return slices.ContainsFunc(v.watched, func(w slurm.Job) bool { return w.Key() == j.Key() })
}

func (s *State) watchSlurm(jobs []slurm.Job) {
	v := s.remote.slurm
	if s.remote.loading {
		return
	}
	watch := slices.Clone(v.watched)
	for _, j := range jobs {
		if j.Actionable() && !v.watching(j) {
			watch = append(watch, j)
		}
	}
	if len(watch) > 64 {
		v.note = s.slurmText().Max
		return
	}
	v.watched = watch
	s.slurmPage(slurmMonitor)
}

func (s *State) slurmPickerBody(p *slurmPicker) {
	m := s.slurmText()
	switch {
	case p.loading:
		ui.Text(s.messages.Tools.RemoteLoading).Color(s.pal.muted)
	case p.err != nil:
		ui.Wrap(p.err.Error()).FillWidth().Color(s.pal.danger)
	case len(p.jobs) == 0:
		ui.Text(m.Empty).Color(s.pal.muted)
	default:
		ui.List(&p.list, len(p.jobs), func(r ui.ListRow) {
			if r.Index < 0 || r.Index >= len(p.jobs) {
				return
			}
			j := p.jobs[r.Index]
			r.Element.Height(36).Children(func() {
				ui.Row().Fill().Gap(8).Items(ui.Center).Children(func() {
					checked := p.checked[j.Key()]
					if ui.Checkbox(&checked, j.ID).Width(128).Changed() {
						if checked {
							p.checked[j.Key()] = true
						} else {
							delete(p.checked, j.Key())
						}
					}
					ui.Text(j.Name).Grow(1).Basis(0).Ellipsis()
					ui.Text(s.slurmState(j.State)).Color(s.pal.muted).Ellipsis()
				})
			})
		}).Fill().Scrollbars().Label(m.Jobs)
	}
}

func (s *State) slurmDialog() {
	v, m := s.remote.slurm, s.slurmText()
	if !v.dialogOpen() {
		return
	}
	busy := s.remote.loading
	title := ""
	width, height := float32(530), float32(540)
	switch {
	case v.run != nil:
		title = "srun --jobid=" + v.run.job.NumericID
		height = 246
	case v.submit:
		title = m.Submit
		height = 234
		if v.err != nil {
			height += 80
		}
	case v.confirm != nil:
		title = fmt.Sprintf(m.Confirm, len(v.confirm))
		height = min(490, 224+float32(len(v.confirm))*32)
	case v.allocation != nil:
		title = m.Allocate + " (salloc)"
		height = 502
	case v.picker != nil:
		title = m.Add
		height = 410
	case v.node != nil:
		title = v.node.Name
		height = 446
	case v.job != nil:
		title = v.job.Name
		if title == "" {
			title = v.job.ID
		}
		height = 600
		if v.page == slurmJobs {
			height = 554
		}
	}
	bounds := ui.PageBounds()
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: min(width, bounds.Width-24), Height: min(height, bounds.Height-24),
		Layer: dialogLayer + 2, Scope: dialogScope, CloseID: hitSlurmDialogClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).PadX(4).EllipsisTooltip(true).Children(func() {
			switch {
			case v.run != nil:
				run := v.run
				name := run.job.Name
				if run.job.ID != run.job.NumericID {
					name = run.job.ID + "  " + name
				}
				if name != "" {
					ui.Text(name).FillWidth().Ellipsis()
				}
				ui.TextField(&run.field, m.RunCommand, "hostname").Height(32).FillWidth().Disabled(busy).AutoFocus()
				ui.Wrap(m.RunHint).FillWidth().Color(s.pal.muted).FontSize(12)
			case v.picker != nil:
				s.slurmPickerBody(v.picker)
			case v.allocation != nil:
				s.slurmAllocate()
			case v.submit:
				ui.Text(m.Script).Color(s.pal.muted)
				ui.TextField(&v.scriptField, m.Script, "/home/user/run.sbatch").Height(32).FillWidth().Disabled(busy)
				if p := v.script.String(); path.IsAbs(p) {
					ui.Row().Gap(12).FillWidth().Children(func() {
						ui.Text(m.Directory).Color(s.pal.muted)
						ui.Text(path.Dir(p)).Grow(1).Ellipsis()
					})
				}
			case v.confirm != nil:
				ui.Wrap(m.Consequence).FillWidth()
				ui.Scroll().Grow(1).FillWidth().Scrollbars().Children(func() {
					for _, j := range v.confirm {
						ui.Row().FillWidth().Height(32).Gap(8).Items(ui.Center).Children(func() {
							ui.Text(j.ID).Width(108).Ellipsis()
							ui.Text(j.Name).Grow(1).Basis(0).Ellipsis()
							ui.Text(s.slurmState(j.State)).Color(s.pal.muted)
						})
					}
				})
			default:
				s.slurmDetailFields()
				if v.job != nil && v.job.Actionable() && v.job.State == "RUNNING" {
					j := *v.job
					disabled := s.slurmStepDisabled(j)
					ui.Flow().FillWidth().Shrink(0).Gap(8).LineGap(6).Items(ui.Center).Children(func() {
						if ui.Button("srun…").Small().Outline().Icon(lucideIcons[iconPlay]).Disabled(disabled).Clicked() {
							ui.After(func() { v.askSlurmRun(j) })
						}
						if ui.Button(m.SwitchTerminal).Small().Outline().Icon(lucideIcons[iconTerminal]).Tooltip(m.TerminalHint).Disabled(disabled).Clicked() {
							ui.After(func() { s.startSlurmStep(j, slurmCurrentTerminal) })
						}
						if ui.Button(m.NewTerminal).Small().Outline().Icon(lucideIcons[iconPlus]).Disabled(disabled).Clicked() {
							ui.After(func() { s.startSlurmStep(j, slurmNewTerminal) })
						}
					})
				}
			}
			if v.err != nil {
				ui.Wrap(s.slurmStatus()).FillWidth().Color(s.pal.danger)
			}
		})
	})
	dialog.Footer(func() {
		if ui.Button(m.Back).Secondary().Small().Clicked() {
			ui.After(func() { v.back() })
		}
		switch {
		case v.run != nil:
			run := v.run
			if ui.Button(m.RunCommand).Primary().Small().Disabled(busy || v.stale || strings.TrimSpace(run.command.String()) == "").Clicked() {
				ui.After(func() { s.startSlurmStep(run.job, slurmCurrentTerminal) })
			}
		case v.picker != nil:
			p := v.picker
			over := len(p.checked)+len(v.watched) > 64
			if over {
				ui.Text(m.Max).Color(s.pal.danger)
			}
			if ui.Button(m.Watch).Primary().Small().Disabled(busy || len(p.checked) == 0 || over).Clicked() {
				var jobs []slurm.Job
				for _, j := range p.jobs {
					if p.checked[j.Key()] {
						jobs = append(jobs, j)
					}
				}
				ui.After(func() { s.watchSlurm(jobs) })
			}
		case v.submit:
			if ui.Button(m.Submit).Primary().Small().Disabled(busy || !path.IsAbs(v.script.String())).Clicked() {
				ui.After(s.runSlurmAction)
			}
		case v.confirm != nil:
			if ui.Button(m.Cancel).Small().Danger().Disabled(busy || v.stale).Clicked() {
				ui.After(s.runSlurmAction)
			}
		case v.allocation != nil:
			s.slurmAllocateButton()
		case v.node != nil:
			if ui.Button(m.Allocate).Small().Disabled(busy || v.stale).Clicked() {
				ui.After(func() { v.requestNode(*v.node) })
			}
		case v.job != nil && v.job.Actionable():
			j := *v.job
			if v.page == slurmJobs {
				label := m.Watch
				if v.watching(j) {
					label = m.Monitor
				}
				if ui.Button(label).Small().Outline().Disabled(busy || v.stale).Clicked() {
					ui.After(func() { s.watchSlurm([]slurm.Job{j}) })
				}
			}
		}
	})
	if dialog.Dismissed() {
		ui.After(func() { v.back() })
	}
}

func (s *State) slurmDetailFields() {
	v, m := s.remote.slurm, s.slurmText()
	ui.Scroll().Grow(1).Basis(0).FillWidth().Scrollbars().Clip().Children(func() {
		for index, f := range v.detail {
			label, value := f[0], f[1]
			if value == "" || value == "(null)" || label == m.Name {
				continue
			}
			if group := v.detailGroups[index]; group != "" {
				if index > 0 {
					ui.Slot().Height(10)
				}
				ui.Text(group).Height(26).Weight(gfx.WeightSemibold).FontSize(13).Color(s.pal.text)
			}
			ui.Row().Height(29).FillWidth().PadSides(0, 12, 0, 0).Gap(10).Items(ui.Center).Children(func() {
				ui.Text(label).Grow(4).Basis(0).Ellipsis().Color(s.pal.muted)
				ui.Text(value).Grow(6).Basis(0).TextEnd().Ellipsis()
			})
		}
	})
}
