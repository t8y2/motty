package workbench

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/shellkind"
	"motty/internal/slurm"
)

type slurmAllocation struct {
	jobName           text.Editor
	jobNameField      ui.Field
	partition, node   string
	partitionField    ui.Field
	partitionEditor   text.Editor
	partitions, names []string
	editors           [4]text.Editor
	fields            [4]ui.Field
}

func (v *slurmView) requestNode(n slurm.Node) {
	part := v.partition
	if part == "" {
		part, _, _ = strings.Cut(n.Partitions, ",")
	}
	v.back()
	a := &slurmAllocation{partition: part, node: n.Name}
	for _, node := range v.nodes {
		for p := range strings.SplitSeq(node.Partitions, ",") {
			if p != "" && p != "(null)" && !slices.Contains(a.partitions, p) {
				a.partitions = append(a.partitions, p)
			}
		}
	}
	if len(a.partitions) == 0 {
		a.partitionEditor.Insert(part)
		a.partitionField.Bind(&a.partitionEditor)
	}
	if a.partition == "" && len(a.partitions) == 1 {
		a.partition = a.partitions[0]
	}
	a.filter(v.nodes)
	a.jobNameField.Bind(&a.jobName)
	for i := range a.fields {
		a.fields[i].Bind(&a.editors[i])
	}
	v.allocation = a
	v.err = nil
}

func (a *slurmAllocation) filter(nodes []slurm.Node) {
	a.names = a.names[:0]
	for _, n := range nodes {
		if len(a.partitions) == 0 || a.partition == "" || slices.Contains(strings.Split(n.Partitions, ","), a.partition) {
			a.names = append(a.names, n.Name)
		}
	}
	slices.Sort(a.names)
}

// A selected name is always exact, even if other names share its prefix.
// Resolve typed filters against this partition before constructing the command.
func (a *slurmAllocation) matches() []string {
	if a.node == "" {
		return nil
	}
	var names []string
	for expr := range strings.SplitSeq(a.node, ",") {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return nil
		}
		if _, exact := slices.BinarySearch(a.names, expr); exact {
			names = append(names, expr)
			continue
		}
		start := len(names)
		glob := strings.ContainsAny(expr, "*?")
		for _, name := range a.names {
			match := strings.Contains(name, expr)
			if glob {
				match, _ = path.Match(expr, name)
			}
			if match {
				names = append(names, name)
			}
		}
		if len(names) == start {
			return nil
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (a *slurmAllocation) request() slurm.Allocation {
	field := func(i int) string { return strings.TrimSpace(a.editors[i].String()) }
	return slurm.Allocation{JobName: a.jobName.String(), Partition: a.partition, Node: a.node, CPUs: field(0), GPUs: field(1), MemoryGiB: field(2), Limit: field(3)}
}

func (s *State) slurmAllocate() {
	v, m := s.remote.slurm, s.slurmText()
	a := v.allocation

	var matches []string
	row := func(label string, field func()) {
		ui.Row().Height(42).FillWidth().Gap(8).Items(ui.Center).Children(func() {
			ui.Text(label).Width(96).Color(s.pal.muted).Ellipsis()
			field()
		})
	}
	ui.Scroll().Grow(1).FillWidth().Scrollbars().Children(func() {
		row(m.JobName, func() {
			ui.TextField(&a.jobNameField, m.JobName, "").Grow(1).MinWidth(0)
		})
		row(m.Partition, func() {
			if len(a.partitions) == 0 {
				ui.TextField(&a.partitionField, m.Partition, m.Partition).Grow(1).MinWidth(0)
				a.partition = strings.TrimSpace(a.partitionEditor.String())
			} else if ui.Combobox(&a.partition, a.partitions, nil, m.Partition).Placeholder(m.Partition).Clearable().Grow(1).MinWidth(0).Changed() {
				_, selected := slices.BinarySearch(a.names, a.node)
				a.filter(v.nodes)
				if _, ok := slices.BinarySearch(a.names, a.node); selected && !ok {
					a.node = ""
				}
			}
		})
		row(m.Node, func() {
			options := a.names
			if a.node != "" && !slices.Contains(options, a.node) {
				options = append(options, a.node)
			}
			combo := ui.Combobox(&a.node, options, nil, m.Node).Placeholder(m.Auto).Clearable().Creatable(m.MatchNodes).Grow(1).MinWidth(0)
			if expr, ok := combo.Created(); ok {
				a.node = strings.TrimSpace(expr)
			}
		})
		matches = a.matches()
		if a.node != "" && len(matches) == 0 {
			ui.Wrap(m.NoNodes).FillWidth().Color(s.remoteColors().red)
		} else if len(matches) > 1 || len(matches) == 1 && matches[0] != a.node {
			ui.Text(fmt.Sprintf(m.NodeMatches, len(matches)) + "  " + strings.Join(matches, ", ")).FillWidth().Ellipsis().Color(s.pal.muted)
		}
		for i, label := range []string{"CPU", "GPU", m.MemGiB, m.Limit} {
			row(label, func() {
				hint := m.Auto
				if i == 3 {
					hint += " (HH:MM:SS)"
				}
				ui.TextField(&a.fields[i], label, hint).Grow(1).MinWidth(0)
			})
		}
	})
	ui.Wrap(m.AllocationHint).FillWidth().Color(s.pal.muted)
}

func (s *State) slurmAllocateButton() {
	v, m := s.remote.slurm, s.slurmText()
	a := v.allocation
	matches := a.matches()
	if ui.Button(m.Allocate).Primary().Small().Disabled(s.remote.loading || a.partition == "" || a.node != "" && len(matches) == 0).Clicked() {
		ui.After(func() {
			req := a.request()
			req.Node = strings.Join(matches, ",")
			cmd, err := req.Command()
			if err == nil {
				err = s.sendSlurmCommand(cmd, nil)
			}
			v.err = err
			if err == nil {
				v.back()
			}
		})
	}
}

func (owner *State) raiseSlurmTerminal() {
	if owner.options.Raise != nil {
		owner.options.Raise()
	}
	if owner.options.Invalidate != nil {
		owner.options.Invalidate()
	}
}

// Never use the active tab as the source. A new terminal always gets a fresh PTY.
func (s *State) openSlurmTab(label, cmd string) error {
	w := s.remoteWindow
	if w == nil || w.closed {
		return slurm.ErrChanged
	}
	owner, src, ok := w.source()
	if !ok || !owner.slurmOffered(src) {
		return errors.New(s.messages.History.StatusNotConnected)
	}
	if err := owner.openCommandTab(src, label, cmd); err != nil {
		return err
	}
	owner.raiseSlurmTerminal()
	return nil
}

type slurmRun struct {
	job     slurm.Job
	command text.Editor
	field   ui.Field
}

func (v *slurmView) askSlurmRun(j slurm.Job) {
	run := &slurmRun{job: j}
	run.field.Bind(&run.command)
	v.run = run
}

func (s *State) slurmStepDisabled(j slurm.Job) bool {
	return s.remote.loading || s.remote.slurm.stale || !j.Actionable() || j.State != "RUNNING"
}

func (s *State) slurmJobMenu(target ui.Box, j slurm.Job) {
	ui.ContextMenu(target, func(menu *ui.MenuItems) {
		v, m := s.remote.slurm, s.slurmText()
		disabled := s.slurmStepDisabled(j)
		if menu.Item("srun…").Icon(lucideIcons[iconPlay]).Disabled(disabled).Clicked() {
			ui.After(func() { v.askSlurmRun(j) })
		}
		menu.Separator()
		if menu.Item(m.SwitchTerminal).Icon(lucideIcons[iconTerminal]).Disabled(disabled).Clicked() {
			ui.After(func() { s.startSlurmStep(j, slurmCurrentTerminal) })
		}
		if menu.Item(m.NewTerminal).Icon(lucideIcons[iconPlus]).Disabled(disabled).Clicked() {
			ui.After(func() { s.startSlurmStep(j, slurmNewTerminal) })
		}
	})
}

type slurmStepTarget int

const (
	slurmNewTerminal slurmStepTarget = iota
	slurmCurrentTerminal
)

// Pin the original idle prompt across the asynchronous job check. A user
// edit, a shell restart or a change of prompt must cancel the write.
type slurmPrompt struct {
	owner          *State
	sessionID      uint32
	term           *terminal
	prompt, screen uint64
}

// salloc keeps the integrated parent busy while its unintegrated shell
// accepts commands. Only srun may use this fallback, and only after the
// live cursor row has changed since our last input and settled at a prompt.
func slurmAllocationPrompt(src *Session) bool {
	if !isHostExecuteShell(src) || src.transferBusy() {
		return false
	}
	t := src.term
	if !t.slurmAllocating || !t.commandActive || t.exec != nil || t.pasteQueue.active ||
		t.transferHoldsInput || t.injection.subshell.pending || t.preedit.Composing ||
		len(t.rx) != 0 || t.scrolledBack() || t.screen.Modes().Win32Input ||
		t.promptDirty || t.execPendingText || !t.execQuiet(false) {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
		return false
	}
	id, version := t.screen.LiveCursorStamp()
	return (id != t.inputLineID || version != t.inputLineVersion) && t.atCleanNestedPrompt()
}

func (s *State) slurmSourcePrompt(forStep bool) (slurmPrompt, error) {
	w := s.remoteWindow
	if w == nil || w.closed {
		return slurmPrompt{}, slurm.ErrChanged
	}
	owner, src, ok := w.source()
	if !ok || !owner.slurmOffered(src) {
		return slurmPrompt{}, slurm.ErrChanged
	}
	t := src.term
	if t != nil && t.takeOutput != nil {
		t.takeOutput()
	}
	if !owner.terminalExecuteReady(src) && !(forStep && slurmAllocationPrompt(src)) {
		return slurmPrompt{}, errors.New(s.messages.SFTPExecuteTerminalBusy)
	}
	return slurmPrompt{
		owner: owner, sessionID: src.ID, term: t,
		prompt: t.promptVersion, screen: t.screen.Version(),
	}, nil
}

// salloc can use the idle prompt immediately. srun must still be at the
// same prompt that was active before the asynchronous job check.
func (s *State) sendSlurmCommand(cmd string, expected *slurmPrompt) error {
	prompt, err := s.slurmSourcePrompt(expected != nil)
	if err != nil {
		return err
	}
	if expected != nil && prompt != *expected {
		return errors.New(s.messages.SFTPExecuteTerminalBusy)
	}
	if !prompt.owner.ActivatePane(prompt.sessionID) {
		return slurm.ErrChanged
	}
	line := []byte(cmd + "\r")
	if !prompt.term.deliverLogicalInput(injectionInput{bytes: line, logical: line, typing: true}, false) {
		return errors.New(s.messages.SFTPExecuteTerminalBusy)
	}
	if expected == nil {
		prompt.term.slurmAllocating = true
	}
	prompt.owner.raiseSlurmTerminal()
	return nil
}

func (s *State) startSlurmStep(j slurm.Job, target slurmStepTarget) {
	v := s.remote.slurm
	session, ok := s.remoteSession()
	if !ok || session.interactiveOnlySession() || s.slurmStepDisabled(j) {
		return
	}
	conn, srcID, detail, run := session.conn, session.ID, v.job, v.run
	var command string
	var prompt slurmPrompt
	if run != nil {
		command = run.command.String()
	}
	if target == slurmCurrentTerminal {
		var err error
		prompt, err = s.slurmSourcePrompt(true)
		if err != nil {
			v.err = err
			return
		}
	}
	s.remote.loading = true
	ctx, cancel := context.WithTimeout(s.remoteToolsContext(), remoteTimeout)
	go func() {
		defer cancel()
		var cmd string
		var err error
		if run == nil {
			cmd, err = slurm.Terminal(ctx, conn, j)
		} else {
			cmd, err = slurm.Run(ctx, conn, j, command)
		}
		s.postRemoteToolsUpdate(func(state *State) {
			if state.remote.slurm != v {
				return
			}
			state.remote.loading = false
			if run != v.run || v.job != detail {
				return
			}
			current, ok := state.remoteSession()
			if !ok || current.ID != srcID || current.conn != conn {
				err = slurm.ErrChanged
			}
			if err == nil {
				if target == slurmCurrentTerminal {
					err = state.sendSlurmCommand(cmd, &prompt)
				} else {
					err = state.openSlurmTab("srun "+j.ID, cmd)
				}
			}
			v.err = err
			if err == nil {
				v.closeDialogs()
			}
		})
	}()
}

func (s *State) slurmGPU(j slurm.Job) string {
	if j.GPUs < 0 {
		return "—"
	}
	if j.State == "PENDING" && j.GPUs > 0 {
		return fmt.Sprintf(s.slurmText().RequestGPU, j.GPUs)
	}
	return fmt.Sprint(j.GPUs)
}
