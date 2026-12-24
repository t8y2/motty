package workbench

import (
	"context"
	"fmt"
	"strings"

	"motty/internal/remotetools"
)

func (state *State) checkedCount() int {
	return len(state.remote.checkedKeys)
}

func (state *State) clearRemoteSelection() {
	clear(state.remote.checkedKeys)
}

func (state *State) ensureRemoteMaps() {
	view := &state.remote
	if view.checkedKeys == nil {
		view.checkedKeys = make(map[string]bool)
	}
	if view.composeExpanded == nil {
		view.composeExpanded = make(map[string]bool)
	}
	if view.groupExpanded == nil {
		view.groupExpanded = make(map[string]bool)
	}
	if view.resourceExpanded == nil {
		view.resourceExpanded = make(map[string]bool)
	}
}

func (state *State) containerMatchesActiveFilter(c remotetools.Container) bool {
	view := &state.remote
	if view.tab != remoteContainers {
		return true
	}
	return remoteContainerMatchesFilter(view.containerFilter, c)
}

func remoteContainerMatchesFilter(filter remoteContainerFilter, c remotetools.Container) bool {
	switch filter {
	case containerFilterRunning:
		return c.Running()
	case containerFilterStopped:
		return !c.Running()
	}
	return true
}

func (state *State) composeGroupMemberIDs(projectName string) []string {
	view := &state.remote
	query := strings.ToLower(strings.TrimSpace(view.searches[view.tab].queryEditor().String()))
	var ids []string
	if view.tab == remoteCompose {
		groups := view.composeGroups
		if len(groups) == 0 && len(view.compose) > 0 {
			groups = remotetools.BuildComposeGroups(view.compose, view.containers)
		}
		for _, g := range groups {
			if g.Project.Name != projectName {
				continue
			}
			running := 0
			for _, member := range g.Containers {
				if member.Running() {
					running++
				}
			}
			status := g.Project.Status
			if len(g.Containers) > 0 {
				badge := fmt.Sprintf(state.messages.Tools.RemoteComposeMembersFmt, running, len(g.Containers))
				if status == "" {
					status = badge
				} else {
					status = badge + " · " + status
				}
			}
			projectMatches := query == "" ||
				strings.Contains(strings.ToLower(g.Project.Name), query) ||
				strings.Contains(strings.ToLower(status), query) ||
				strings.Contains(strings.ToLower(g.Project.ConfigFiles), query)
			for _, c := range g.Containers {
				if projectMatches || containerMatchesQuery(c, query) {
					ids = append(ids, c.ID)
				}
			}
			return ids
		}
	}
	projectMatches := query == "" || strings.Contains(strings.ToLower(projectName), query)
	for _, c := range view.containers {
		if c.ComposeProject != projectName {
			continue
		}
		if !state.containerMatchesActiveFilter(c) {
			continue
		}
		if projectMatches || containerMatchesQuery(c, query) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func (state *State) rowSelectionKey(row remoteRow) string {
	if row.kind == remoteRowComposeChild && row.containerID != "" {
		return row.containerID
	}
	return row.key
}

func (state *State) isRowChecked(row remoteRow) bool {
	view := &state.remote
	if row.kind == remoteRowComposeProject || row.kind == remoteRowGroupHeader {
		projectName := row.key
		if row.kind == remoteRowGroupHeader {
			projectName = row.parentKey
		}
		members := state.composeGroupMemberIDs(projectName)
		if len(members) == 0 {
			return false
		}
		for _, id := range members {
			if !view.checkedKeys[id] {
				return false
			}
		}
		return true
	}
	return view.checkedKeys[state.rowSelectionKey(row)]
}

func (state *State) isRowPartiallyChecked(row remoteRow) bool {
	if row.kind != remoteRowComposeProject && row.kind != remoteRowGroupHeader {
		return false
	}
	projectName := row.key
	if row.kind == remoteRowGroupHeader {
		projectName = row.parentKey
	}
	members := state.composeGroupMemberIDs(projectName)
	checked := 0
	for _, id := range members {
		if state.remote.checkedKeys[id] {
			checked++
		}
	}
	return checked > 0 && checked < len(members)
}

func (state *State) toggleRemoteRowCheck(key string, kind remoteRowKind) {
	state.ensureRemoteMaps()
	view := &state.remote
	if kind == remoteRowComposeProject || kind == remoteRowGroupHeader {
		projectName := strings.TrimPrefix(key, "group:")
		members := state.composeGroupMemberIDs(projectName)
		if len(members) == 0 {
			return
		}
		allChecked := true
		for _, id := range members {
			if !view.checkedKeys[id] {
				allChecked = false
				break
			}
		}
		for _, id := range members {
			if allChecked {
				delete(view.checkedKeys, id)
			} else {
				view.checkedKeys[id] = true
			}
		}
		return
	}
	target := strings.TrimPrefix(key, composeChildRowPrefix)
	if view.checkedKeys[target] {
		delete(view.checkedKeys, target)
	} else {
		view.checkedKeys[target] = true
	}
}

func (state *State) visibleSelectableKeys() []string {
	view := &state.remote
	seen := make(map[string]bool)
	var keys []string
	for _, row := range view.rows {
		if !row.selectable {
			continue
		}
		if row.kind == remoteRowComposeProject || row.kind == remoteRowGroupHeader {
			projectName := row.key
			if row.kind == remoteRowGroupHeader {
				projectName = row.parentKey
			}
			for _, id := range state.composeGroupMemberIDs(projectName) {
				if !seen[id] {
					seen[id] = true
					keys = append(keys, id)
				}
			}
			continue
		}
		k := state.rowSelectionKey(row)
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

func (state *State) selectAllState() (allChecked, partial bool, total int) {
	view := &state.remote
	if view.tab == remoteCompose || view.containerGroupMode {
		keys := state.visibleSelectableKeys()
		total = len(keys)
		if total == 0 {
			return false, false, 0
		}
		checked := 0
		for _, k := range keys {
			if view.checkedKeys[k] {
				checked++
			}
		}
		return checked == total, checked > 0 && checked < total, total
	}
	checked := 0
	for i := range view.rows {
		row := &view.rows[i]
		if !row.selectable {
			continue
		}
		total++
		if len(view.checkedKeys) > 0 && view.checkedKeys[state.rowSelectionKey(*row)] {
			checked++
		}
	}
	if total == 0 {
		return false, false, 0
	}
	return checked == total, checked > 0 && checked < total, total
}

func (state *State) toggleRemoteSelectAll() {
	state.ensureRemoteMaps()
	keys := state.visibleSelectableKeys()
	if len(keys) == 0 {
		return
	}
	allChecked, _, _ := state.selectAllState()
	for _, k := range keys {
		if allChecked {
			delete(state.remote.checkedKeys, k)
		} else {
			state.remote.checkedKeys[k] = true
		}
	}
}

func (state *State) pruneStaleCheckedKeys() {
	view := &state.remote
	if len(view.checkedKeys) == 0 {
		return
	}
	valid := make(map[string]bool)
	switch view.tab {
	case remoteProcesses:
		for _, p := range view.procs {
			if p.PID > 1 && p.StartIdentity != "" {
				valid[remotetools.ProcessKey(p)] = true
			}
		}
	case remoteContainers, remoteCompose:
		for _, c := range view.containers {
			valid[c.ID] = true
		}
	default:
		for _, r := range view.resources {
			valid[r.Key] = true
		}
	}
	for k := range view.checkedKeys {
		if !valid[k] {
			delete(view.checkedKeys, k)
		}
	}
}

func (state *State) toggleRemoteRowExpand(key string, kind remoteRowKind) {
	state.ensureRemoteMaps()
	view := &state.remote
	if kind == remoteRowResourceGroup {
		groupKey := state.resourceGroupKey(key)
		view.resourceExpanded[groupKey] = !view.resourceExpanded[groupKey]
		state.rebuildRemoteRows()
		return
	}
	if kind == remoteRowComposeProject {
		view.composeExpanded[key] = !view.composeExpanded[key]
		state.rebuildRemoteRows()
		return
	}
	if kind == remoteRowGroupHeader {
		projectName := strings.TrimPrefix(key, "group:")
		cur := true
		if v, ok := view.groupExpanded[projectName]; ok {
			cur = v
		}
		view.groupExpanded[projectName] = !cur
		state.rebuildRemoteRows()
	}
}

func (state *State) setAllComposeExpanded(expanded bool) {
	state.ensureRemoteMaps()
	view := &state.remote
	groups := view.composeGroups
	if len(groups) == 0 && len(view.compose) > 0 {
		groups = remotetools.BuildComposeGroups(view.compose, view.containers)
	}
	for _, g := range groups {
		view.composeExpanded[g.Project.Name] = expanded
	}
	state.rebuildRemoteRows()
}

func (state *State) openRemotePeerWindow() {
	var owner *State
	var session *Session
	var ok bool
	if w := state.remoteWindow; w != nil {
		owner, session, ok = w.source()
	} else {
		owner = state
		session, ok = state.remoteSession()
	}
	if !ok || owner == nil || session == nil {
		return
	}
	if state.remote.mode == remoteModeProcesses {
		owner.openContainerToolsWindow(session)
	} else {
		owner.openProcessToolsWindow(session)
	}
}

func (state *State) danglingImageCount() int {
	count := 0
	for _, r := range state.remote.resources {
		if r.Dangling {
			count++
		}
	}
	return count
}

func (state *State) pruneHiddenCheckedKeys() {
	view := &state.remote
	if len(view.checkedKeys) == 0 {
		return
	}
	visible := make(map[string]bool)
	for _, k := range state.visibleSelectableKeys() {
		visible[k] = true
	}
	for k := range view.checkedKeys {
		if !visible[k] {
			delete(view.checkedKeys, k)
		}
	}
}

func (state *State) checkedContainers() []remotetools.Container {
	visible := make(map[string]bool)
	for _, k := range state.visibleSelectableKeys() {
		visible[k] = true
	}
	var list []remotetools.Container
	for _, c := range state.remote.containers {
		if state.remote.checkedKeys[c.ID] && visible[c.ID] {
			list = append(list, c)
		}
	}
	return list
}

func (state *State) checkedResources() []remotetools.Resource {
	visible := make(map[string]bool)
	for _, k := range state.visibleSelectableKeys() {
		visible[k] = true
	}
	var list []remotetools.Resource
	for _, r := range state.remote.resources {
		if state.remote.checkedKeys[r.Key] && visible[r.Key] {
			list = append(list, r)
		}
	}
	return list
}

func (state *State) checkedProcesses() []remotetools.Process {
	visible := make(map[string]bool)
	for _, k := range state.visibleSelectableKeys() {
		visible[k] = true
	}
	var list []remotetools.Process
	for _, p := range state.remote.procs {
		k := remotetools.ProcessKey(p)
		if p.PID > 1 && p.StartIdentity != "" && state.remote.checkedKeys[k] && visible[k] {
			list = append(list, p)
		}
	}
	return list
}

func summarizeNames(names []string, limit int) string {
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s … (+%d)", strings.Join(names[:limit], ", "), len(names)-limit)
}

func (state *State) confirmRemoteRemoveContainer(container remotetools.Container) {
	m := state.messages.Tools
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	dlg := formDialog{
		title:       m.RemoteConfirmRemoveTitle,
		description: fmt.Sprintf(m.RemoteConfirmRemoveFmt, container.Name),
		submit:      m.RemoteRemove,
		danger:      true,
		run: func(state *State, form *formDialog) string {
			action := remotetools.Remove
			if form.checked {
				action = remotetools.ForceRemove
			}
			state.restoreRemoteToolsSurface()
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteRemove+" "+container.Name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.Do(ctx, runner, action, container.ID)
			}, remoteContainerPendingKey(container.ID))
			return ""
		},
		cancel: back,
	}
	if container.Running() || container.Paused() {
		dlg.checkLabel = m.RemoteForceRemove
		dlg.checked = false
	}
	state.openForm(dlg)
}

func (state *State) runOrConfirmBatchContainers(action remotetools.Action) {
	m := state.messages.Tools
	targets := state.checkedContainers()
	if len(targets) == 0 {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	actionLabel := m.RemoteStart
	switch action {
	case remotetools.Stop:
		actionLabel = m.RemoteStop
	case remotetools.Restart:
		actionLabel = m.RemoteRestart
	case remotetools.Remove, remotetools.ForceRemove:
		actionLabel = m.RemoteRemove
	case remotetools.Pause:
		actionLabel = m.RemotePause
	case remotetools.Unpause:
		actionLabel = m.RemoteUnpause
	}
	names := make([]string, 0, len(targets))
	anyRunning := false
	for _, c := range targets {
		names = append(names, c.Name)
		if c.Running() || c.Paused() {
			anyRunning = true
		}
	}
	keys := make([]string, len(targets))
	for index, target := range targets {
		keys[index] = remoteContainerPendingKey(target.ID)
	}
	execute := func(state *State, act remotetools.Action) {
		state.runRemoteBatch(keys, func(ctx context.Context, runner remotetools.Runner) remotetools.BatchResult {
			return remotetools.BatchContainerAction(ctx, runner, act, targets)
		})
	}
	if action == remotetools.Start || action == remotetools.Unpause {
		execute(state, action)
		return
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	dlg := formDialog{
		title:       fmt.Sprintf(m.RemoteConfirmBatchTitleFmt, actionLabel, len(targets)),
		description: fmt.Sprintf(m.RemoteConfirmBatchDescFmt, summarizeNames(names, 5)),
		submit:      actionLabel,
		danger:      action == remotetools.Remove || action == remotetools.ForceRemove,
		run: func(state *State, form *formDialog) string {
			act := action
			if act == remotetools.Remove && form.checked {
				act = remotetools.ForceRemove
			}
			state.restoreRemoteToolsSurface()
			execute(state, act)
			return ""
		},
		cancel: back,
	}
	if action == remotetools.Remove && anyRunning {
		dlg.checkLabel = m.RemoteForceRemove
	}
	state.openForm(dlg)
}

func (state *State) confirmBatchRemoveResources() {
	m := state.messages.Tools
	kind, ok := state.remote.tab.kind()
	if !ok {
		return
	}
	targets := state.checkedResources()
	if len(targets) == 0 {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	if state.remote.tab == remoteImages || state.remote.tab == remoteVolumes {
		for _, resource := range targets {
			if resource.InUse {
				if state.remote.tab == remoteVolumes {
					state.remote.status, state.remote.failed = m.RemoteVolumeInUseRemove, true
				} else {
					state.remote.status, state.remote.failed = m.RemoteImageInUseRemove, true
				}
				return
			}
			if resource.VolumeUsageError != nil {
				state.remote.status, state.remote.failed = state.volumeUsageErrorText(resource.VolumeUsageError), true
				return
			}
		}
	}
	names := make([]string, 0, len(targets))
	for _, r := range targets {
		label := r.Key
		if len(r.Cells) > 0 && r.Cells[0] != "" {
			label = r.Cells[0]
		}
		names = append(names, label)
	}
	tab := state.remote.tab
	keys := make([]string, len(targets))
	for index, target := range targets {
		keys[index] = remoteResourcePendingKey(tab, target.Key)
	}
	state.confirmRemote(
		fmt.Sprintf(m.RemoteConfirmBatchTitleFmt, m.RemoteRemove, len(targets)),
		fmt.Sprintf(m.RemoteConfirmBatchDescFmt, summarizeNames(names, 5)),
		m.RemoteRemove,
		func(state *State) {
			state.runRemoteBatch(keys, func(ctx context.Context, runner remotetools.Runner) remotetools.BatchResult {
				return remotetools.BatchRemoveResources(ctx, runner, kind, targets)
			})
		},
	)
}

func (state *State) confirmBatchProcessSignal(signal remotetools.Signal) {
	m := state.messages.Tools
	targets := state.checkedProcesses()
	if len(targets) == 0 {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	label := m.RemoteTerminate
	if signal == remotetools.Kill {
		label = m.RemoteForceKill
	}
	names := make([]string, 0, len(targets))
	for _, p := range targets {
		names = append(names, fmt.Sprintf("PID %d (%s)", p.PID, shortCommand(p.Command)))
	}
	keys := make([]string, len(targets))
	for index, target := range targets {
		keys[index] = remoteProcessPendingKey(remotetools.ProcessKey(target))
	}
	state.confirmRemote(
		fmt.Sprintf(m.RemoteConfirmBatchTitleFmt, label, len(targets)),
		fmt.Sprintf(m.RemoteConfirmBatchDescFmt, summarizeNames(names, 4)),
		label,
		func(state *State) {
			state.runRemoteBatch(keys, func(ctx context.Context, runner remotetools.Runner) remotetools.BatchResult {
				return remotetools.BatchSignalProcesses(ctx, runner, targets, signal)
			})
		},
	)
}

func (state *State) runRemoteBatch(keys []string, work func(context.Context, remotetools.Runner) remotetools.BatchResult) {
	view := &state.remote
	if view.stale || view.collectedAt.IsZero() {
		view.status, view.failed = state.messages.Tools.RemoteRefreshRequired, true
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	token := state.beginRemoteAction(keys)
	if token == 0 {
		return
	}
	tab, sourceID, dockerContext := view.tab, session.ID, view.dockerContext
	view.failed, view.status = false, state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout*2)
		defer cancel()
		result := work(ctx, runner)
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			state.endRemoteAction(keys, token)
			if view.session != sourceID || view.dockerContext != dockerContext {
				return
			}
			if view.tab != tab || !state.remoteToolsVisible() {
				if state.remoteToolsVisible() && view.tab != tab {
					view.tabCache[tab] = remoteTabCache{}
				}
				return
			}
			m := state.messages.Tools
			// Clear succeeded items from checkedKeys so failed ones remain easy to spot.
			for _, o := range result.Outcomes {
				if o.Err == nil {
					delete(view.checkedKeys, o.Key)
				}
			}
			var note string
			if result.Failed == 0 {
				note = fmt.Sprintf(m.RemoteBatchSuccessFmt, result.Succeeded)
			} else {
				note = fmt.Sprintf(m.RemoteBatchDoneFmt, result.Succeeded, result.Failed)
				if firstErr := result.FirstError(); firstErr != nil {
					note += " " + state.remoteErrorText(firstErr)
				}
			}
			state.requestRemoteRefresh(false)
			state.setRemoteActionNote(note)
		})
	}()
}

func (state *State) askPruneDanglingImages() {
	m := state.messages.Tools
	dangling := state.danglingImageCount()
	if dangling == 0 {
		state.remote.status, state.remote.failed = m.RemoteNoDanglingImages, false
		return
	}
	state.confirmRemote(
		m.RemoteConfirmPruneDanglingTitle,
		fmt.Sprintf(m.RemoteConfirmPruneDanglingFmt, dangling),
		m.RemotePruneDangling,
		func(state *State) {
			state.runPruneAction(remotetools.PruneDanglingImages)
		},
	)
}

func (state *State) runPruneAction(target remotetools.PruneTarget) {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	keys := []string{remotePrunePendingKey}
	token := state.beginRemoteAction(keys)
	if token == 0 {
		return
	}
	tab, sourceID, dockerContext := view.tab, session.ID, view.dockerContext
	view.failed, view.status = false, state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout*2)
		defer cancel()
		res, err := remotetools.Prune(ctx, runner, target)
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			state.endRemoteAction(keys, token)
			if view.session != sourceID || view.dockerContext != dockerContext {
				return
			}
			if view.tab != tab || !state.remoteToolsVisible() {
				if state.remoteToolsVisible() && view.tab != tab {
					view.tabCache[tab] = remoteTabCache{}
				}
				return
			}
			if err != nil {
				view.failed, view.status = true, state.remoteErrorText(err)
				return
			}
			m := state.messages.Tools
			note := m.RemotePruneDoneNoSize
			if res.Reclaimed != "" {
				note = fmt.Sprintf(m.RemotePruneDoneFmt, res.Reclaimed)
			}
			state.requestRemoteRefresh(true)
			state.setRemoteActionNote(note)
		})
	}()
}

func (state *State) askRenameContainer() {
	m := state.messages.Tools
	container, ok := state.selectedContainer()
	if !ok {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	form := state.openForm(formDialog{
		title: m.RemoteRenameTitle, description: m.RemoteRenameDescription, submit: m.RemoteRename,
		run: func(state *State, form *formDialog) string {
			name := strings.TrimSpace(form.value(0))
			if !remotetools.ValidName(name) {
				return m.RemoteBadName
			}
			state.restoreRemoteToolsSurface()
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteRename+" "+name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.RenameContainer(ctx, runner, container.ID, name)
			}, remoteContainerPendingKey(container.ID))
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteNameField})
	form.set(0, container.Name)
}

func (state *State) askTagImage() {
	m := state.messages.Tools
	image, ok := state.selectedResource()
	if !ok {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	form := state.openForm(formDialog{
		title: m.RemoteImageTagTitle, description: m.RemoteImageTagDescription, submit: m.RemoteImageTag,
		run: func(state *State, form *formDialog) string {
			target := strings.TrimSpace(form.value(0))
			if !remotetools.ValidReference(target) {
				return m.RemoteBadImage
			}
			state.restoreRemoteToolsSurface()
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteImageTag+" "+target), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.TagImage(ctx, runner, image.Key, target)
			}, remoteResourcePendingKey(remoteImages, image.Key))
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteImageField, placeholder: m.RemoteImagePlaceholder})
	if !image.Dangling && len(image.Cells) > 0 {
		form.set(0, image.Cells[0])
	}
}
