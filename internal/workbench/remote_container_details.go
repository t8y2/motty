package workbench

import (
	"context"
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

var (
	hitRemoteContainerDetails            = tree.ID(remoteToolsHits, "remote-container-details")
	hitRemoteContainerDetailsDismiss     = tree.ID(remoteToolsHits, "remote-container-details-dismiss")
	hitRemoteContainerDetailsClose       = tree.ID(remoteToolsHits, "remote-container-details-close")
	hitRemoteContainerDetailsOverview    = tree.ID(remoteToolsHits, "remote-container-details-overview")
	hitRemoteContainerDetailsProcesses   = tree.ID(remoteToolsHits, "remote-container-details-processes")
	hitRemoteContainerDetailsEnvironment = tree.ID(remoteToolsHits, "remote-container-details-environment")
	hitRemoteContainerDetailsText        = tree.ID(remoteToolsHits, "remote-container-details-text")
	hitRemoteContainerDetailsScroll      = tree.ID(remoteToolsHits, "remote-container-details-scroll")
)

type remoteContainerDetails struct {
	open               bool
	container          remotetools.Container
	tab                gfx.ID
	serial             uint64
	loading            bool
	failed             bool
	status             string
	environmentLoaded  bool
	environmentRequest uint64
	environmentCancel  func()
	environment        []remotetools.ProcessEnvironmentVariable
	// usage is the docker stats sample the listing held when the dialog
	// opened, so the overview and the table show the same figures.
	usage      remotetools.ContainerUsage
	usageKnown bool
	// The inspect read fills the overview's configuration rows. It has its own
	// request, because switching to another tab cancels it.
	inspectLoaded  bool
	inspectLoading bool
	inspectFailed  bool
	inspectStatus  string
	inspectRequest uint64
	inspectCancel  func()
	inspect        remotetools.ContainerDetails
	// Processes running inside this container (`docker top`).
	processesLoaded  bool
	processesLoading bool
	processesFailed  bool
	processesStatus  string
	processesRequest uint64
	processesCancel  func()
	processes        []remotetools.ContainerProcess
	overviewList     ui.ListState
	processesList    ui.ListState
	text             remoteDetailText
}

func (state *State) cancelRemoteContainerProcesses() {
	details := &state.remote.containerDetails
	details.processesRequest++
	details.processesLoading = false
	if details.processesCancel != nil {
		details.processesCancel()
		details.processesCancel = nil
	}
}

func (state *State) cancelRemoteContainerInspect() {
	details := &state.remote.containerDetails
	details.inspectRequest++
	details.inspectLoading = false
	if details.inspectCancel != nil {
		details.inspectCancel()
		details.inspectCancel = nil
	}
}

func (state *State) cancelRemoteContainerEnvironment() {
	details := &state.remote.containerDetails
	details.environmentRequest++
	details.loading = false
	if details.environmentCancel != nil {
		details.environmentCancel()
		details.environmentCancel = nil
	}
}

func (state *State) openRemoteContainerDetails(container remotetools.Container) {
	state.openRemoteContainerDetailsOnTab(container, hitRemoteContainerDetailsOverview)
}

func (state *State) openRemoteContainerDetailsOnTab(container remotetools.Container, tab gfx.ID) {
	state.closeRemoteProcessDetails()
	state.cancelRemoteContainerEnvironment()
	state.cancelRemoteContainerInspect()
	state.cancelRemoteContainerProcesses()
	state.remote.containerDetailsSerial++
	if tab != hitRemoteContainerDetailsProcesses && tab != hitRemoteContainerDetailsEnvironment {
		tab = hitRemoteContainerDetailsOverview
	}
	state.remote.containerDetails = remoteContainerDetails{
		open: true, container: container, tab: tab,
		serial: state.remote.containerDetailsSerial,
	}
	if usage, ok := state.remote.containerUsage[container.ID]; ok {
		state.remote.containerDetails.usage = usage
		state.remote.containerDetails.usageKnown = true
	}
	switch tab {
	case hitRemoteContainerDetailsProcesses:
		state.loadRemoteContainerProcesses()
	case hitRemoteContainerDetailsEnvironment:
		state.loadRemoteContainerEnvironment()
	default:
		state.loadRemoteContainerInspect()
	}
}

func (state *State) closeRemoteContainerDetails() {
	state.cancelRemoteContainerEnvironment()
	state.cancelRemoteContainerInspect()
	state.cancelRemoteContainerProcesses()
	state.remote.shellMenuOpen = false
	state.remote.containerDetails = remoteContainerDetails{}
}

func remoteContainerActionIcon(id gfx.ID) (gfx.Icon, bool) {
	switch id {
	case hitRemoteContainerDetails:
		return lucideIcons[iconInfo], true
	case hitRemoteComposeViewConfig:
		return lucideIcons[iconCodeXml], true
	case hitRemoteStart, hitRemoteUnpause:
		return lucideIcons[iconPlay], true
	case hitRemoteStop:
		return lucideIcons[iconStop], true
	case hitRemotePause:
		return lucideIcons[iconPause], true
	case hitRemoteRestart:
		return lucideIcons[iconRefresh], true
	case hitRemoteRename:
		return lucideIcons[iconPencil], true
	case hitRemoteLogs:
		return lucideIcons[iconFile], true
	case hitRemoteShell:
		return lucideIcons[iconTerminal], true
	case hitRemotePull:
		return lucideIcons[iconDownload], true
	case hitRemoteImageHistory:
		return lucideIcons[iconHistory], true
	case hitRemoteImageTag:
		return lucideIcons[iconTags], true
	case hitRemoteExport:
		return lucideIcons[iconFileDown], true
	case hitRemotePruneDangling:
		return lucideIcons[iconEraser], true
	case hitRemoteCreate:
		return lucideIcons[iconPlus], true
	case hitRemoteRemove, hitRemoteDown:
		return lucideIcons[iconTrash], true
	case hitRemoteClearSelection:
		return lucideIcons[iconClose], true
	}
	return gfx.Icon{}, false
}

func (state *State) declareRemoteContainerMenuItems(menu *ui.MenuItems, after func(func()), act func(gfx.ID)) {
	actions, count := state.remoteRowToolActions()
	run := func(fn func()) {
		if after != nil {
			after(fn)
			return
		}
		fn()
	}
	emitted := 0
	for index := 0; index < count; index++ {
		action := actions[index]
		if action.ID == hitRemoteClose {
			continue
		}
		if action.Variant == components.ButtonDestructive && emitted > 0 {
			// The removal is the one action that destroys what the row names.
			menu.Separator()
		}
		if action.ID == hitRemoteShell && !action.Disabled {
			sub := menu.Sub(action.Label, func(items *ui.MenuItems) {
				state.declareContainerShellMenuItems(items, after, "", false)
			})
			if glyph, ok := remoteContainerActionIcon(action.ID); ok {
				sub = sub.Icon(glyph)
			}
			emitted++
			continue
		}
		item := menu.Item(action.Label).Disabled(action.Disabled)
		if glyph, ok := remoteContainerActionIcon(action.ID); ok {
			item = item.Icon(glyph)
		}
		if action.Variant == components.ButtonDestructive {
			item = item.Destructive()
		}
		emitted++
		if item.Clicked() {
			id := action.ID
			run(func() { act(id) })
		}
	}
}

func (state *State) selectRemoteContainerDetailTab(tab gfx.ID) {
	details := &state.remote.containerDetails
	if !details.open || (tab != hitRemoteContainerDetailsOverview && tab != hitRemoteContainerDetailsProcesses && tab != hitRemoteContainerDetailsEnvironment) {
		return
	}
	if details.tab == tab {
		switch tab {
		case hitRemoteContainerDetailsEnvironment:
			state.loadRemoteContainerEnvironment()
		case hitRemoteContainerDetailsProcesses:
			details.processesLoaded = false
			state.loadRemoteContainerProcesses()
		default:
			state.loadRemoteContainerInspect()
		}
		return
	}
	switch details.tab {
	case hitRemoteContainerDetailsEnvironment:
		state.cancelRemoteContainerEnvironment()
	case hitRemoteContainerDetailsProcesses:
		state.cancelRemoteContainerProcesses()
	default:
		state.cancelRemoteContainerInspect()
	}
	details.tab = tab
	details.text.reset()
	switch tab {
	case hitRemoteContainerDetailsEnvironment:
		state.loadRemoteContainerEnvironment()
	case hitRemoteContainerDetailsProcesses:
		state.loadRemoteContainerProcesses()
	default:
		state.loadRemoteContainerInspect()
	}
}

func (state *State) loadRemoteContainerProcesses() {
	details := &state.remote.containerDetails
	if !details.open || details.tab != hitRemoteContainerDetailsProcesses ||
		details.processesLoading || details.processesLoaded && !details.processesFailed {
		return
	}
	if !details.container.Running() {
		details.processesLoading = false
		details.processesFailed = false
		details.processesLoaded = true
		details.processes = nil
		details.processesStatus = state.messages.Tools.RemoteContainerProcessesNotRun
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		details.processesLoading = false
		details.processesFailed = true
		details.processesLoaded = true
		details.processesStatus = state.messages.History.StatusNotConnected
		return
	}
	sourceID := state.remote.session
	container := details.container
	serial := details.serial
	details.processesRequest++
	request := details.processesRequest
	details.processesLoading, details.processesFailed = true, false
	details.processesStatus = state.messages.Tools.RemoteContainerProcessesLoading
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	details.processesCancel = cancel
	go func() {
		defer cancel()
		procs, err := remotetools.ContainerProcesses(ctx, runner, container.ID)
		state.postRemoteToolsUpdate(func(state *State) {
			details := &state.remote.containerDetails
			if !details.open || details.serial != serial || state.remote.session != sourceID ||
				details.processesRequest != request || details.container.ID != container.ID {
				return
			}
			details.processesCancel = nil
			details.processesLoading = false
			details.processesLoaded = true
			if err != nil {
				details.processesFailed = true
				details.processesStatus = state.remoteErrorText(err)
				return
			}
			details.processesFailed, details.processesStatus = false, ""
			details.processes = procs
			details.text.clearSelection()
		})
	}()
}

func (state *State) loadRemoteContainerEnvironment() {
	details := &state.remote.containerDetails
	if !details.open || details.tab != hitRemoteContainerDetailsEnvironment ||
		details.loading || details.environmentLoaded && !details.failed {
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		details.loading = false
		details.failed = true
		details.environmentLoaded = true
		details.status = state.messages.History.StatusNotConnected
		return
	}
	if state.remote.stale {
		details.loading = false
		details.failed = true
		details.environmentLoaded = true
		details.status = state.messages.Tools.RemoteRefreshRequired
		return
	}
	sourceID := state.remote.session
	container := details.container
	serial := details.serial
	details.environmentRequest++
	request := details.environmentRequest
	details.loading, details.failed, details.status = true, false, ""
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	details.environmentCancel = cancel
	go func() {
		defer cancel()
		environment, err := remotetools.ReadContainerEnvironment(ctx, runner, container.ID)
		state.postRemoteToolsUpdate(func(state *State) {
			state.applyRemoteContainerEnvironment(serial, request, sourceID, container, environment, err)
		})
	}()
}

func (state *State) applyRemoteContainerEnvironment(
	serial, request uint64,
	sourceID uint32,
	container remotetools.Container,
	environment []remotetools.ProcessEnvironmentVariable,
	err error,
) {
	details := &state.remote.containerDetails
	if !details.open || details.serial != serial || state.remote.session != sourceID ||
		details.environmentRequest != request || details.container.ID != container.ID {
		return
	}
	details.environmentCancel = nil
	details.loading = false
	details.environmentLoaded = true
	if err != nil {
		details.failed = true
		details.status = state.remoteErrorText(err)
		return
	}
	details.failed, details.status = false, ""
	details.environment = environment
	details.text.clearSelection()
}

// loadRemoteContainerInspect reads the configuration the overview shows. It
// runs when the dialog opens and again when the overview tab is clicked after
// a failure, as the environment tab re-reads its own list.
func (state *State) loadRemoteContainerInspect() {
	details := &state.remote.containerDetails
	if !details.open || state.remoteContainerDetailTab() != hitRemoteContainerDetailsOverview ||
		details.inspectLoading || details.inspectLoaded && !details.inspectFailed {
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		details.inspectLoading = false
		details.inspectFailed = true
		details.inspectLoaded = true
		details.inspectStatus = state.messages.History.StatusNotConnected
		return
	}
	if state.remote.stale {
		details.inspectLoading = false
		details.inspectFailed = true
		details.inspectLoaded = true
		details.inspectStatus = state.messages.Tools.RemoteRefreshRequired
		return
	}
	sourceID := state.remote.session
	container := details.container
	serial := details.serial
	details.inspectRequest++
	request := details.inspectRequest
	details.inspectLoading, details.inspectFailed = true, false
	details.inspectStatus = ""
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	details.inspectCancel = cancel
	go func() {
		defer cancel()
		inspect, err := remotetools.ReadContainerDetails(ctx, runner, container.ID)
		state.postRemoteToolsUpdate(func(state *State) {
			state.applyRemoteContainerInspect(serial, request, sourceID, container, inspect, err)
		})
	}()
}

func (state *State) applyRemoteContainerInspect(
	serial, request uint64,
	sourceID uint32,
	container remotetools.Container,
	inspect remotetools.ContainerDetails,
	err error,
) {
	details := &state.remote.containerDetails
	if !details.open || details.serial != serial || state.remote.session != sourceID ||
		details.inspectRequest != request || details.container.ID != container.ID {
		return
	}
	details.inspectCancel = nil
	details.inspectLoading = false
	details.inspectLoaded = true
	if err != nil {
		details.inspectFailed = true
		details.inspectStatus = state.remoteErrorText(err)
		return
	}
	details.inspectFailed, details.inspectStatus = false, ""
	details.inspect = inspect
	details.text.clearSelection()
}

func (state *State) clickRemoteContainerDetails(id gfx.ID) bool {
	details := &state.remote.containerDetails
	if !details.open {
		return false
	}
	switch id {
	case hitRemoteContainerDetailsDismiss, hitRemoteContainerDetailsClose:
		state.closeRemoteContainerDetails()
	}
	// The detail dialog is modal. Swallow stale hits from the obscured list so
	// a click cannot act on a different container underneath it.
	return true
}

// remoteContainerDetailTabIDs are the dialog's tabs, in order.
var remoteContainerDetailTabIDs = [3]gfx.ID{
	hitRemoteContainerDetailsOverview,
	hitRemoteContainerDetailsProcesses,
	hitRemoteContainerDetailsEnvironment,
}

func (state *State) remoteContainerDetailTabLabel(tab gfx.ID) string {
	m := state.messages.Tools
	switch tab {
	case hitRemoteContainerDetailsProcesses:
		return m.RemoteContainerProcesses
	case hitRemoteContainerDetailsEnvironment:
		return m.RemoteProcessEnvironment
	}
	return m.RemoteContainerOverview
}

func (state *State) remoteContainerDetailTab() gfx.ID {
	switch state.remote.containerDetails.tab {
	case hitRemoteContainerDetailsProcesses:
		return hitRemoteContainerDetailsProcesses
	case hitRemoteContainerDetailsEnvironment:
		return hitRemoteContainerDetailsEnvironment
	}
	return hitRemoteContainerDetailsOverview
}

func (state *State) remoteContainerOverviewBody(container remotetools.Container) string {
	m, details := state.messages.Tools, &state.remote.containerDetails
	facts := [][2]string{
		{m.RemoteColName, processText(container.Name)},
		{m.RemoteColID, processText(container.ID)},
		{m.RemoteColImage, processText(container.Image)},
		{m.RemoteColState, processText(remoteContainerStateText(container.State, m))},
		{m.RemoteColStatus, processText(remoteContainerStatusText(container.Status, m))},
	}
	if details.usageKnown {
		facts = append(facts,
			[2]string{m.RemoteProcessCPU, containerPercent(details.usage.CPUPercent)},
			[2]string{m.RemoteProcessMemory, fmt.Sprintf("%s / %s (%s)",
				details.usage.MemoryUsed, details.usage.MemoryLimit, containerPercent(details.usage.MemoryPercent))},
			[2]string{m.RemoteContainerNetworkIO, details.usage.NetIO},
			[2]string{m.RemoteContainerBlockIO, details.usage.BlockIO},
			[2]string{m.RemoteContainerPIDs, details.usage.PIDs},
		)
	}
	var configuration [][2]string
	switch {
	case details.inspectLoading && !details.inspectLoaded:
		configuration = append(configuration, [2]string{m.RemoteContainerConfiguration, m.RemoteContainerConfigurationLoading})
	case details.inspectFailed:
		configuration = append(configuration, [2]string{m.RemoteContainerConfiguration, details.inspectStatus})
	case details.inspectLoaded:
		configuration = containerInspectRows(details.inspect, m)
	}
	return remoteDetailSections(facts, configuration)
}

// remoteDetailSections turns label/value rows into the detail body's source.
// Every label is padded to the widest one's cells, so values share a column on
// the fenced block's fixed-pitch grid; sections are separated by a blank line.
func remoteDetailSections(sections ...[][2]string) string {
	width := 0
	for _, rows := range sections {
		for _, row := range rows {
			width = max(width, remoteTextCells(row[0]))
		}
	}
	var source strings.Builder
	for _, rows := range sections {
		if len(rows) == 0 {
			continue
		}
		if source.Len() > 0 {
			source.WriteString("\n\n")
		}
		for rowIndex, row := range rows {
			if rowIndex > 0 {
				source.WriteByte('\n')
			}
			source.WriteString(row[0])
			source.WriteString(strings.Repeat(" ", width-remoteTextCells(row[0])+2))
			source.WriteString(row[1])
		}
	}
	return source.String()
}

// remoteTextCells is how many cells value covers on the fixed-pitch grid the
// detail body is laid out on.
func remoteTextCells(value string) int {
	cells := 0
	for _, r := range value {
		cells += text.CellWidth(r)
	}
	return cells
}

// containerInspectRows lists the configuration docker inspect holds: the
// command that started the container, its ports, networks and mounts. Values
// with several entries keep one row each, so a long list stays readable.
func containerInspectRows(inspect remotetools.ContainerDetails, m i18n.ToolsMessages) [][2]string {
	rows := [][2]string{
		{m.RemoteContainerCreated, inspect.Created.Format("2006-01-02 15:04:05 MST")},
		{m.RemoteContainerCommand, processText(inspect.Command)},
		{m.RemoteContainerImageID, processText(shortContainerImageID(inspect.ImageID))},
		{m.RemoteContainerRestartPolicy, processText(inspect.RestartPolicy)},
	}
	for _, port := range inspect.Ports {
		rows = append(rows, [2]string{m.RemoteContainerPorts, port})
	}
	for _, network := range inspect.Networks {
		rows = append(rows, [2]string{m.RemoteContainerNetworks, strings.TrimSpace(network.Name + " " + network.Address)})
	}
	for _, mount := range inspect.Mounts {
		rows = append(rows, [2]string{m.RemoteContainerMounts, containerMountText(mount)})
	}
	return rows
}

func shortContainerImageID(image string) string {
	image = strings.TrimPrefix(image, "sha256:")
	if len(image) > 12 {
		return image[:12]
	}
	return image
}

func containerMountText(mount remotetools.ContainerMount) string {
	mode := "rw"
	if mount.ReadOnly {
		mode = "ro"
	}
	source := processText(mount.Source)
	if mount.Type == "volume" && mount.Name != "" {
		source = mount.Name
	}
	return mount.Type + " " + source + " → " + processText(mount.Destination) + " (" + mode + ")"
}

// declareRemoteContainerDetailsDialog declares the open container details as a
// dialog of the page. Its body stays a painted slot: the environment table's
// text selection is the application's.
type containerOverviewItem struct {
	label string
	value string
	kind  string // "", "state", "mono", "port", "network", "mount"
	extra string // mount mode or badge
}

func (state *State) containerOverviewItems(container remotetools.Container) []containerOverviewItem {
	m, details := state.messages.Tools, &state.remote.containerDetails
	items := []containerOverviewItem{
		{label: m.RemoteColName, value: processText(container.Name)},
		{label: m.RemoteColID, value: processText(container.ID), kind: "mono"},
		{label: m.RemoteColImage, value: processText(container.Image), kind: "mono"},
		{label: m.RemoteColState, value: processText(container.State), kind: "state"},
		{label: m.RemoteColStatus, value: processText(container.Status)},
	}
	if details.usageKnown && details.usage.BlockIO != "" {
		items = append(items, containerOverviewItem{label: m.RemoteContainerBlockIO, value: details.usage.BlockIO, kind: "mono"})
	}
	switch {
	case details.inspectLoading && !details.inspectLoaded:
		items = append(items, containerOverviewItem{label: m.RemoteContainerConfiguration, value: m.RemoteContainerConfigurationLoading})
	case details.inspectFailed:
		items = append(items, containerOverviewItem{label: m.RemoteContainerConfiguration, value: details.inspectStatus})
	case details.inspectLoaded:
		ins := details.inspect
		if !ins.Created.IsZero() {
			items = append(items, containerOverviewItem{label: m.RemoteContainerCreated, value: ins.Created.Format("2006-01-02 15:04:05 MST"), kind: "mono"})
		}
		if ins.Command != "" {
			items = append(items, containerOverviewItem{label: m.RemoteContainerCommand, value: processText(ins.Command), kind: "mono"})
		}
		if ins.ImageID != "" {
			items = append(items, containerOverviewItem{label: m.RemoteContainerImageID, value: processText(shortContainerImageID(ins.ImageID)), kind: "mono"})
		}
		if ins.RestartPolicy != "" {
			items = append(items, containerOverviewItem{label: m.RemoteContainerRestartPolicy, value: processText(ins.RestartPolicy)})
		}
		for _, port := range ins.Ports {
			items = append(items, containerOverviewItem{label: m.RemoteContainerPorts, value: port, kind: "port"})
		}
		for _, network := range ins.Networks {
			items = append(items, containerOverviewItem{label: m.RemoteContainerNetworks, value: strings.TrimSpace(network.Name + " " + network.Address), kind: "network"})
		}
		for _, mount := range ins.Mounts {
			mode := "rw"
			if mount.ReadOnly {
				mode = "ro"
			}
			src := processText(mount.Source)
			if mount.Type == "volume" && mount.Name != "" {
				src = mount.Name
			}
			items = append(items, containerOverviewItem{
				label: m.RemoteContainerMounts,
				value: src + " → " + processText(mount.Destination),
				kind:  "mount",
				extra: mount.Type + " · " + mode,
			})
		}
	}
	return items
}

func (state *State) declareRemoteContainerDetailsDialog(c ui.C) {
	details := &state.remote.containerDetails
	if !details.open {
		return
	}
	m := state.messages.Tools
	rp := state.remoteColors()
	ct := details.container
	viewport := c.Bounds()
	// Compact, well-proportioned dialog so the main window stays visible around it.
	contentWidth := min(float32(760), max(viewport.Width-48, 380))
	bodyHeight := min(float32(490), max(viewport.Height-150, 280))
	shortID := ct.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	subtitle := ct.Name + " · " + ct.Image + " · " + shortID
	height := dialogContentHeight(c.Canvas(), *c.Theme(), dialogViewport(c), contentWidth, subtitle, bodyHeight) - smallDialogFooterAdjust(*c.Theme())
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.RemoteContainerDetailsTitle, Description: subtitle, Width: contentWidth,
		Height: height, Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitRemoteContainerDetailsDismiss, CloseID: hitRemoteContainerDetailsClose,
	})
	dialog.Body(func() {
		ui.Column(c).Fill().PadSides(4, 6, 4, 6).Gap(10).Children(func() {
			// Row 1: Status pill + Compose badge + Quick lifecycle actions
			ui.Row(c).Height(28).FillWidth().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
				statusLbl := state.remoteStatusLabel(ct.State, ct.State)
				var fill, border, fg, dot gfx.Color
				switch ct.State {
				case "running":
					fill, fg, dot = rp.greenSoft, rp.green, rp.green
				case "paused":
					fill, fg, dot = rp.amberSoft, rp.amber, rp.amber
				default:
					fill, border, fg, dot = rp.recessed, rp.border, rp.muted, rp.muted
				}
				ui.Slot(c).Width(84).Height(22).Shrink(0).Draw(func(d *ui.DrawContext) {
					paintRemotePill(d.Canvas, d.Rect.X, d.Rect.Y, d.Rect.Height, statusLbl,
						gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg},
						fill, border, dot, true, d.Rect.Width)
				})
				if ct.ComposeProject != "" {
					projText := "Compose: " + ct.ComposeProject
					ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.blueSoft).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, projText).FontSize(11).Weight(gfx.WeightMedium).Color(rp.blue).Shrink(0)
					})
				}
				ui.Spacer(c)
				if ct.Running() {
					if ui.Button(c, m.RemoteRestart).Outline().Small().Shrink(0).Clicked() {
						c.After(func() {
							state.remote.selected = remoteContainerRowKey(state.remote.tab, ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteRestart)
						})
					}
					if ui.Button(c, m.RemoteStop).Outline().Small().Shrink(0).Clicked() {
						c.After(func() {
							state.remote.selected = remoteContainerRowKey(state.remote.tab, ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteStop)
						})
					}
					rowKey := remoteContainerRowKey(state.remote.tab, ct.ID)
					shellDis := !state.remoteShellSupported()
					shellBtn := ui.Button(c, m.RemoteEnterShell).Small().Shrink(0).Disabled(shellDis)
					if shellBtn.Clicked() {
						c.After(func() { state.toggleContainerShellMenu(shellMenuDetailsKey, rowKey) })
					}
					if !shellDis && state.remote.shellMenuOpen && state.remote.shellMenuKey == shellMenuDetailsKey {
						ui.Menu(c, shellBtn, &state.remote.shellMenuOpen, func(menu *ui.MenuItems) {
							state.declareContainerShellMenuItems(menu, c.After, rowKey, true)
						})
					}
				} else {
					if ui.Button(c, m.RemoteStart).Small().Shrink(0).Clicked() {
						c.After(func() {
							state.remote.selected = remoteContainerRowKey(state.remote.tab, ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteStart)
						})
					}
				}
			})

			// Row 2: Main-window-matched recessed pill tab bar with counts
			activeTab := state.remoteContainerDetailTab()
			ui.Row(c).Height(32).PadSides(2, 3, 2, 3).Radius(8).Items(ui.Center).Gap(2).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, rp.shell)
				}).Children(func() {
				for _, tabID := range remoteContainerDetailTabIDs {
					active := activeTab == tabID
					lbl := state.remoteContainerDetailTabLabel(tabID)
					countText := ""
					if tabID == hitRemoteContainerDetailsProcesses && details.processesLoaded {
						countText = fmt.Sprintf("%d", len(details.processes))
					} else if tabID == hitRemoteContainerDetailsEnvironment && details.environmentLoaded {
						countText = fmt.Sprintf("%d", len(details.environment))
					}
					btn := ui.ButtonBase(c, lbl).Height(26).PadX(10).Gap(5).Radius(6).Ghost().Shrink(0).
						HitWith(tabID, lbl, gfx.HitOptions{Role: gfx.RoleTab, Selected: active})
					if active {
						btn = btn.Draw(func(d *ui.DrawContext) {
							d.Canvas.RoundedBorder(d.Rect, 6, 1, rp.border, rp.card)
						})
					}
					btn.Children(func() {
						fg, weight := rp.muted, gfx.WeightRegular
						if active {
							fg, weight = rp.text, gfx.WeightSemibold
						}
						ui.Text(c, lbl).FontSize(12).Weight(weight).Color(fg).Shrink(0)
						if countText != "" {
							ui.Text(c, countText).FontSize(11).Color(rp.faint).Shrink(0)
						}
					})
					if btn.Clicked() || c.Canvas().Clicked(tabID) {
						state.selectRemoteContainerDetailTab(tabID)
					}
				}
			})

			// Row 3: Tab content
			switch activeTab {
			case hitRemoteContainerDetailsOverview:
				state.declareContainerOverviewTab(c, rp, details, ct)
			case hitRemoteContainerDetailsProcesses:
				state.declareContainerProcessesTab(c, rp, details, ct, shortID)
			default:
				state.declareContainerEnvironmentTab(c, rp, details, contentWidth-28)
			}
		})
	})
	dialog.Footer(func() {
		if dialogButton(c, m.RemoteClose, components.ButtonSecondary, false).Small().Shrink(0).AutoFocus().Clicked() {
			c.After(func() { state.closeRemoteContainerDetails() })
		}
	})
	if dialog.Dismissed() {
		c.After(func() { state.closeRemoteContainerDetails() })
	}
}

func (state *State) declareContainerOverviewTab(c ui.C, rp remoteVisualColors, details *remoteContainerDetails, ct remotetools.Container) {
	m := state.messages.Tools
	cpuVal, memVal, netVal, pidsVal := "—", "—", "—", "—"
	if details.usageKnown {
		cpuVal = containerPercent(details.usage.CPUPercent)
		memVal = details.usage.MemoryUsed + " / " + details.usage.MemoryLimit
		netVal = details.usage.NetIO
		pidsVal = details.usage.PIDs
	}
	// 4 compact Monitor-style metric cards
	ui.Row(c).Height(60).FillWidth().Shrink(0).Gap(8).Children(func() {
		ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessCPU, cpuVal, "", gfx.Color{})
		})
		ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessMemory, memVal, "", gfx.Color{})
		})
		ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteContainerNetworkIO, netVal, "", gfx.Color{})
		})
		ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteContainerPIDs, pidsVal, "", gfx.Color{})
		})
	})

	// Structured rounded key-value details card
	items := state.containerOverviewItems(ct)
	ui.Column(c).Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
		ui.List(c, &details.overviewList, len(items), func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(items) {
				return
			}
			it := items[row.Index]
			el := row.Element.Height(26).Shrink(0).FillWidth().Items(ui.Center).PadSides(0, 10, 0, 12).Gap(10)
			if row.Selected() {
				el = el.Background(rp.rowHover)
			} else {
				el = el.Hover(ui.Look{}.Background(rp.rowHover))
			}
			el.Children(func() {
				ui.Text(row.C, it.label).Width(92).FontSize(11.5).Color(rp.muted).Ellipsis().Shrink(0)
				ui.Slot(row.C).Grow(1).FillHeight().Draw(func(d *ui.DrawContext) {
					canvas, rect := d.Canvas, d.Rect
					canvas.Clip(rect)
					switch it.kind {
					case "port":
						paintRemotePill(canvas, rect.X, rect.Y+(rect.Height-20)/2, 20, it.value,
							gfx.TextStyle{Size: 11, Color: rp.blue, Mono: true},
							rp.card, rp.border, gfx.Color{}, false, rect.Width)
					case "network":
						paintRemotePill(canvas, rect.X, rect.Y+(rect.Height-20)/2, 20, it.value,
							gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true},
							rp.card, rp.border, rp.blue, true, rect.Width)
					case "mount":
						x := rect.X
						if it.extra != "" {
							pw := paintRemotePill(canvas, x, rect.Y+(rect.Height-20)/2, 20, it.extra,
								gfx.TextStyle{Size: 10.5, Weight: gfx.WeightMedium, Color: rp.blue, Mono: true},
								rp.blueSoft, gfx.Color{}, gfx.Color{}, false, 110)
							x += pw + 8
						}
						avail := max(rect.X+rect.Width-x, 0)
						style := gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}
						canvas.Label(canvas.FitLine(it.value, style.Size, style.Weight, avail),
							gfx.Rect{X: x, Y: rect.Y, Width: avail, Height: rect.Height}, style)
					case "state":
						fg := rp.muted
						if it.value == "running" {
							fg = rp.green
						} else if it.value == "paused" {
							fg = rp.amber
						}
						canvas.Label(it.value, rect, gfx.TextStyle{Size: 12, Weight: gfx.WeightMedium, Color: fg, Mono: true})
					case "mono":
						style := gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}
						canvas.Label(canvas.FitLine(it.value, style.Size, style.Weight, rect.Width), rect, style)
					default:
						style := gfx.TextStyle{Size: 12, Color: rp.text}
						canvas.Label(canvas.FitLine(it.value, style.Size, style.Weight, rect.Width), rect, style)
					}
					canvas.Unclip()
				})
				if it.value != "" && it.value != "—" {
					copyBtn := ui.ButtonBase(row.C, state.messages.MenuCopy).Size(22, 22).Radius(5).Ghost().Shrink(0)
					copyBtn.Children(func() {
						ui.Icon(row.C, lucideIcons[iconCopy]).Size(12, 12).Color(rp.faint).Shrink(0)
					})
					if copyBtn.Clicked() {
						val := it.value
						row.C.After(func() { state.copyRemoteProcessValue(val) })
					}
				}
				if row.Index+1 < len(items) {
					ui.Slot(row.C).Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
				}
			})
		}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteContainerOverview)
		ui.Slot(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})
}

func (state *State) declareContainerProcessesTab(c ui.C, rp remoteVisualColors, details *remoteContainerDetails, ct remotetools.Container, shortID string) {
	m := state.messages.Tools
	hintText := "Container-only processes (isolated from host)"
	if state.isRemoteChinese() {
		hintText = "仅显示当前容器内部进程，不混入宿主机系统进程"
	}
	bannerText := fmt.Sprintf("docker top %s — %s", shortID, hintText)
	ui.Row(c).Height(34).FillWidth().Shrink(0).PadSides(0, 8, 0, 12).Radius(8).Items(ui.Center).Gap(8).
		Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.blueBorder, rp.blueSoft)
		}).Children(func() {
		ui.Text(c, bannerText).FontSize(11.5).Color(rp.text).Ellipsis().Grow(1)
		if ui.Button(c, m.RemoteRefresh).Outline().Small().Shrink(0).Disabled(details.processesLoading).Clicked() {
			c.After(func() {
				details.processesLoaded = false
				state.loadRemoteContainerProcesses()
			})
		}
	})

	// Real structured table card (strict column alignment, zero wrap collision)
	ui.Column(c).Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
		// Header strip
		ui.Row(c).Height(30).FillWidth().Shrink(0).Background(rp.shell).PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
			ui.Text(c, m.RemoteColPID).Width(68).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(c, m.RemoteColUser).Width(92).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 12).Shrink(0)
			ui.Text(c, m.RemoteColCPU).Width(58).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(c, m.RemoteColMemory).Width(58).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(c, m.RemoteColTime).Width(88).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 12).Shrink(0)
			ui.Text(c, m.RemoteColCommand).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 6).Grow(1)
		})
		ui.Slot(c).Height(1).FillWidth().Shrink(0).Background(rp.border)

		empty := ""
		if !ct.Running() {
			empty = m.RemoteContainerProcessesNotRun
		} else if len(details.processes) == 0 {
			empty = m.RemoteContainerProcessesEmpty
		}
		notice, _ := state.remoteDetailNotice(details.processesLoading, details.processesFailed, details.processesStatus, empty)
		if notice != "" {
			ui.Column(c).Grow(1).FillWidth().Justify(ui.Center).Items(ui.Center).Pad(16).Children(func() {
				if details.processesLoading {
					ui.Spinner(c).Size(16, 16)
				}
				fg := rp.muted
				if details.processesFailed {
					fg = rp.red
				}
				ui.Wrap(c, notice).FontSize(12).Color(fg).TextCenter().MaxWidth(400)
			})
		} else {
			ui.List(c, &details.processesList, len(details.processes), func(row ui.ListRow) {
				if row.Index < 0 || row.Index >= len(details.processes) {
					return
				}
				p := details.processes[row.Index]
				el := row.Element.Height(32).Shrink(0).FillWidth().Items(ui.Center).PadSides(0, 10, 0, 10)
				if row.Selected() {
					el = el.Background(rp.blueSoft)
				} else {
					el = el.Hover(ui.Look{}.Background(rp.rowHover))
				}
				el.Children(func() {
					ui.Slot(row.C).Fill().Draw(func(d *ui.DrawContext) {
						canvas, rect := d.Canvas, d.Rect
						x := rect.X
						pidStr := "—"
						if p.PID > 0 {
							pidStr = fmt.Sprint(p.PID)
						}
						paintCell := func(w float32, txt string, style gfx.TextStyle, align gfx.Alignment, padL, padR float32) {
							cell := gfx.Rect{X: x + padL, Y: rect.Y, Width: max(w-padL-padR, 0), Height: rect.Height}
							canvas.Clip(gfx.Rect{X: x, Y: rect.Y, Width: w, Height: rect.Height})
							fitted := canvas.FitLine(txt, style.Size, style.Weight, cell.Width)
							canvas.LabelAligned(fitted, cell, style, align)
							canvas.Unclip()
							x += w
						}
						paintCell(68, pidStr, gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}, gfx.AlignEnd, 0, 0)
						paintCell(92, processText(p.User), gfx.TextStyle{Size: 11.5, Color: rp.muted}, gfx.AlignStart, 12, 6)
						paintCell(58, processText(p.CPU), gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}, gfx.AlignEnd, 0, 0)
						paintCell(58, processText(p.Memory), gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true}, gfx.AlignEnd, 0, 0)
						paintCell(88, processText(p.Elapsed), gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true}, gfx.AlignStart, 12, 6)
						rem := max(rect.X+rect.Width-x, 0)
						paintCell(rem, processText(p.Command), gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}, gfx.AlignStart, 6, 14)
					})
					if row.Index+1 < len(details.processes) {
						ui.Slot(row.C).Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
					}
				})
			}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteContainerProcesses)
		}
		ui.Slot(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})

	// Selected process full command preview bar (no cramped inline wrapping!)
	if len(details.processes) > 0 {
		selIdx := details.processesList.Selected()
		if selIdx < 0 || selIdx >= len(details.processes) {
			selIdx = 0
		}
		cmd := processText(details.processes[selIdx].Command)
		copyLbl := "Copy Command"
		if state.isRemoteChinese() {
			copyLbl = "复制命令"
		}
		ui.Row(c).Height(42).FillWidth().Shrink(0).PadSides(0, 10, 0, 12).Radius(8).Items(ui.Center).Gap(10).
			Draw(func(d *ui.DrawContext) {
				d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, rp.shell)
			}).Children(func() {
			ui.Text(c, cmd).FontSize(11.5).Color(rp.muted).Ellipsis().Grow(1)
			if ui.Button(c, copyLbl).Icon(lucideIcons[iconCopy]).Outline().Small().Shrink(0).Clicked() {
				c.After(func() { state.copyRemoteProcessValue(cmd) })
			}
		})
	}
}

func (state *State) declareContainerEnvironmentTab(c ui.C, rp remoteVisualColors, details *remoteContainerDetails, width float32) {
	m := state.messages.Tools
	ui.Column(c).Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Pad(4).Children(func() {
		empty := ""
		if len(details.environment) == 0 {
			empty = m.RemoteContainerEnvironmentEmpty
		}
		notice, tone := state.remoteDetailNotice(details.loading, details.failed, details.status, empty)
		spec := remoteDetailSpec{
			textID: hitRemoteContainerDetailsText, textIDLabel: m.RemoteProcessEnvironment,
			scrollbarID: hitRemoteContainerDetailsScroll, scrollbarLabel: m.RemoteProcessEnvironment,
			notice: notice, noticeTone: tone, width: width - 16,
		}
		if notice == "" {
			spec.columns, spec.header, spec.rows = remoteEnvironmentTable(details.environment,
				[2]string{m.RemoteProcessEnvironmentName, m.RemoteProcessEnvironmentValue})
		}
		state.declareRemoteDetail(c, &details.text, spec)
		ui.Slot(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})
}

func (state *State) declareRemoteContainerDetailsText(c ui.C, width float32) {
	details, m := &state.remote.containerDetails, state.messages.Tools
	activeTab := state.remoteContainerDetailTab()
	if activeTab == hitRemoteContainerDetailsOverview {
		state.declareRemoteDetail(c, &details.text, remoteDetailSpec{
			textID: hitRemoteContainerDetailsText, textIDLabel: m.RemoteContainerDetailsTitle,
			scrollbarID: hitRemoteContainerDetailsScroll, scrollbarLabel: m.RemoteContainerDetailsTitle,
			source: remoteDetailSource(state.remoteContainerOverviewBody(details.container)), width: width,
		})
		return
	}
	if activeTab == hitRemoteContainerDetailsProcesses {
		empty := ""
		if !details.container.Running() {
			empty = m.RemoteContainerProcessesNotRun
		} else if len(details.processes) == 0 {
			empty = m.RemoteContainerProcessesEmpty
		}
		notice, tone := state.remoteDetailNotice(details.processesLoading, details.processesFailed, details.processesStatus, empty)
		spec := remoteDetailSpec{
			textID: hitRemoteContainerDetailsText, textIDLabel: m.RemoteContainerProcesses,
			scrollbarID: hitRemoteContainerDetailsScroll, scrollbarLabel: m.RemoteContainerProcesses,
			notice: notice, noticeTone: tone, width: width,
		}
		if notice == "" {
			spec.source = remoteDetailSource(state.remoteContainerProcessesBody(details.processes))
		}
		state.declareRemoteDetail(c, &details.text, spec)
		return
	}
	empty := ""
	if len(details.environment) == 0 {
		empty = m.RemoteContainerEnvironmentEmpty
	}
	notice, tone := state.remoteDetailNotice(details.loading, details.failed, details.status, empty)
	spec := remoteDetailSpec{
		textID: hitRemoteContainerDetailsText, textIDLabel: m.RemoteProcessEnvironment,
		scrollbarID: hitRemoteContainerDetailsScroll, scrollbarLabel: m.RemoteProcessEnvironment,
		notice: notice, noticeTone: tone, width: width,
	}
	if notice == "" {
		spec.columns, spec.header, spec.rows = remoteEnvironmentTable(details.environment,
			[2]string{m.RemoteProcessEnvironmentName, m.RemoteProcessEnvironmentValue})
	}
	state.declareRemoteDetail(c, &details.text, spec)
}

func (state *State) remoteContainerProcessesBody(procs []remotetools.ContainerProcess) string {
	m := state.messages.Tools
	var b strings.Builder
	fmt.Fprintf(&b, "%-8s %-12s %-7s %-7s %-12s %s", m.RemoteColPID, m.RemoteColUser, m.RemoteColCPU, m.RemoteColMemory, m.RemoteColTime, m.RemoteColCommand)
	for _, p := range procs {
		pid := "—"
		if p.PID > 0 {
			pid = fmt.Sprint(p.PID)
		}
		fmt.Fprintf(&b, "\n%-8s %-12s %-7s %-7s %-12s %s",
			pid, processText(p.User), processText(p.CPU), processText(p.Memory), processText(p.Elapsed), processText(p.Command))
	}
	return b.String()
}

func (state *State) remoteContainerDetailsTextPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	details := &state.remote.containerDetails
	if !details.open {
		return gfx.EventResult{}, false
	}
	return state.remoteDetailTextPointer(event, &details.text, hitRemoteContainerDetailsText)
}

func (state *State) remoteContainerDetailsKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !state.remoteToolsVisible() || !state.remote.containerDetails.open {
		return gfx.EventResult{}, false
	}
	details := &state.remote.containerDetails
	if result, handled := state.remoteDetailTextShortcut(event, &details.text); handled {
		return result, true
	}
	if result, handled := state.remoteDetailKeyboardScroll(event, &details.text,
		hitRemoteContainerDetailsText, hitRemoteContainerDetailsScroll); handled {
		return result, true
	}
	if event.Key == gfx.KeyEscape && !event.Repeat {
		state.closeRemoteContainerDetails()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat && event.Target == hitRemoteContainerDetailsClose {
		state.closeRemoteContainerDetails()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	// The dialog is the page's: its focus trap and the Router's activation of the
	// focused footer button take every key this handler leaves empty, while none
	// of the page's own shortcuts may act underneath it.
	return gfx.EventResult{}, true
}

func (state *State) remoteContainerDetailsScrollPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	details := &state.remote.containerDetails
	if !details.open {
		return gfx.EventResult{}, false
	}
	return state.remoteDetailScrollPointer(event, &details.text, hitRemoteContainerDetailsScroll)
}

func (state *State) remoteContainerDetailsWheel(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	details := &state.remote.containerDetails
	if !details.open {
		return gfx.EventResult{}, false
	}
	return state.remoteDetailWheel(event, &details.text, hitRemoteContainerDetailsText, hitRemoteContainerDetailsScroll)
}
