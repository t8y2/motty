package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"motty/internal/i18n"
	"motty/internal/remotetools"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitRemoteContainerDetails            = tree.ID(remoteToolsHits, "remote-container-details")
	hitRemoteContainerDetailsDismiss     = tree.ID(remoteToolsHits, "remote-container-details-dismiss")
	hitRemoteContainerDetailsClose       = tree.ID(remoteToolsHits, "remote-container-details-close")
	hitRemoteContainerDetailsOverview    = tree.ID(remoteToolsHits, "remote-container-details-overview")
	hitRemoteContainerDetailsProcesses   = tree.ID(remoteToolsHits, "remote-container-details-processes")
	hitRemoteContainerDetailsNetworks    = tree.ID(remoteToolsHits, "remote-container-details-networks")
	hitRemoteContainerDetailsEnvironment = tree.ID(remoteToolsHits, "remote-container-details-environment")
	hitRemoteContainerDetailsText        = tree.ID(remoteToolsHits, "remote-container-details-text")
	hitRemoteContainerDetailsScroll      = tree.ID(remoteToolsHits, "remote-container-details-scroll")
	hitRemoteContainerNetworkJoin        = tree.ID(remoteToolsHits, "remote-container-network-join")
	hitRemoteContainerNetworkRefresh     = tree.ID(remoteToolsHits, "remote-container-network-refresh")
)

// hitRemoteContainerNetworkLeave and hitRemoteContainerNetworkReaddress name one
// row's own buttons: the network they act on is the row's.
var (
	hitRemoteContainerNetworkLeave     = tree.Sub(remoteToolsHits, tree.Name("remote-container-network-leave"))
	hitRemoteContainerNetworkReaddress = tree.Sub(remoteToolsHits, tree.Name("remote-container-network-readdress"))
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
	// opened, so the overview and the table show the same figures. A tab that
	// samples no usage of its own leaves it to this container's own read.
	usage        remotetools.ContainerUsage
	usageKnown   bool
	usageLoading bool
	usageFailed  bool
	usageStatus  string
	usageRequest uint64
	usageCancel  func()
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
	// The network tab reads where the container is attached, which the listing's
	// sample does not carry, and the networks it can still join.
	networksLoaded  bool
	networksLoading bool
	networksFailed  bool
	networksStatus  string
	// networksNotice is the outcome of the last join, leave or readdress,
	// shown in the tab after the reload once networksLoading ends.
	networksNotice  string
	networksRequest uint64
	networksCancel  func()
	networks        remotetools.ContainerNetworks
	overviewList    ui.ListState
	processesList   ui.ListState
	networksList    ui.ListState
	text            remoteDetailText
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

func (state *State) cancelRemoteContainerUsage() {
	details := &state.remote.containerDetails
	details.usageRequest++
	details.usageLoading = false
	if details.usageCancel != nil {
		details.usageCancel()
		details.usageCancel = nil
	}
}

func (state *State) cancelRemoteContainerNetworks() {
	details := &state.remote.containerDetails
	details.networksRequest++
	details.networksLoading = false
	if details.networksCancel != nil {
		details.networksCancel()
		details.networksCancel = nil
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
	state.cancelRemoteContainerUsage()
	state.cancelRemoteContainerNetworks()
	state.remote.containerDetailsSerial++
	switch tab {
	case hitRemoteContainerDetailsProcesses, hitRemoteContainerDetailsNetworks, hitRemoteContainerDetailsEnvironment:
	default:
		tab = hitRemoteContainerDetailsOverview
	}
	state.remote.containerDetails = remoteContainerDetails{
		open: true, container: container, tab: tab,
		serial: state.remote.containerDetailsSerial,
	}
	if usage, ok := state.remote.containerUsage[container.ID]; ok {
		state.remote.containerDetails.usage = usage
		state.remote.containerDetails.usageKnown = true
	} else {
		// The tab that opened the dialog sampled no usage: images, volumes and
		// networks list the containers that use them, not their figures.
		state.loadRemoteContainerUsage()
	}
	switch tab {
	case hitRemoteContainerDetailsProcesses:
		state.loadRemoteContainerProcesses()
	case hitRemoteContainerDetailsNetworks:
		state.loadRemoteContainerNetworks()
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
	state.cancelRemoteContainerUsage()
	state.cancelRemoteContainerNetworks()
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
	case hitRemoteImageTransfer:
		return lucideIcons[iconSFTPTransfer], true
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
	if container, ok := state.selectedContainer(); ok {
		m := state.messages.Tools
		if menu.Item(m.RemoteContainerCopyID).Icon(lucideIcons[iconCopy]).Disabled(container.ID == "").Clicked() {
			run(func() { state.copyRemoteProcessValue(container.ID) })
		}
		if menu.Item(m.RemoteContainerCopyName).Icon(lucideIcons[iconCopy]).Disabled(container.Name == "" || container.Name == "—").Clicked() {
			run(func() { state.copyRemoteProcessValue(container.Name) })
		}
		menu.Separator()
	}
	emitted := 0
	for index := 0; index < count; index++ {
		action := actions[index]
		if action.ID == hitRemoteClose {
			continue
		}
		if action.Variant == components.ButtonDanger && emitted > 0 {
			// The removal is the one action that destroys what the row names.
			menu.Separator()
		}
		if action.ID == hitRemoteShell && !action.Disabled {
			sub := menu.Sub(action.Label, func(items *ui.MenuItems) {
				state.declareContainerShellMenuItems(items, after)
			})
			if glyph, ok := remoteContainerActionIcon(action.ID); ok {
				sub = sub.Icon(glyph)
			}
			emitted++
			continue
		}
		item := menu.Item(action.Label).Disabled(action.Disabled)
		if action.ID == hitRemoteImageTransfer && action.Disabled {
			if hint := state.imageTransferRowActionHint(); hint != "" {
				item = item.Description(hint)
			}
		}
		if glyph, ok := remoteContainerActionIcon(action.ID); ok {
			item = item.Icon(glyph)
		}
		if action.Variant == components.ButtonDanger {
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
	if !details.open {
		return
	}
	switch tab {
	case hitRemoteContainerDetailsOverview, hitRemoteContainerDetailsProcesses,
		hitRemoteContainerDetailsNetworks, hitRemoteContainerDetailsEnvironment:
	default:
		return
	}
	if tab == hitRemoteContainerDetailsNetworks && state.remoteCRI() {
		return
	}
	if details.tab == tab {
		switch tab {
		case hitRemoteContainerDetailsEnvironment:
			state.loadRemoteContainerEnvironment()
		case hitRemoteContainerDetailsProcesses:
			details.processesLoaded = false
			state.loadRemoteContainerProcesses()
		case hitRemoteContainerDetailsNetworks:
			details.networksLoaded = false
			state.loadRemoteContainerNetworks()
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
	case hitRemoteContainerDetailsNetworks:
		state.cancelRemoteContainerNetworks()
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
	case hitRemoteContainerDetailsNetworks:
		state.loadRemoteContainerNetworks()
	default:
		state.loadRemoteContainerInspect()
	}
}

// loadRemoteContainerNetworks reads where the container is attached and what it
// can join; the network tab is the one tab whose subject the listing never has.
func (state *State) loadRemoteContainerNetworks() {
	details := &state.remote.containerDetails
	if !details.open || details.tab != hitRemoteContainerDetailsNetworks ||
		details.networksLoading || details.networksLoaded && !details.networksFailed {
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		details.networksLoading = false
		details.networksFailed = true
		details.networksLoaded = true
		details.networksStatus = state.messages.History.StatusNotConnected
		return
	}
	if state.remote.stale {
		details.networksLoading = false
		details.networksFailed = true
		details.networksLoaded = true
		details.networksStatus = state.messages.Tools.RemoteRefreshRequired
		return
	}
	sourceID := state.remote.session
	container := details.container
	serial := details.serial
	details.networksRequest++
	request := details.networksRequest
	details.networksLoading, details.networksFailed = true, false
	details.networksStatus = state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	details.networksCancel = cancel
	go func() {
		defer cancel()
		networks, err := remotetools.ReadContainerNetworks(ctx, runner, container.ID)
		state.postRemoteToolsUpdate(func(state *State) {
			state.applyRemoteContainerNetworks(serial, request, sourceID, container, networks, err)
		})
	}()
}

func (state *State) applyRemoteContainerNetworks(
	serial, request uint64,
	sourceID uint32,
	container remotetools.Container,
	networks remotetools.ContainerNetworks,
	err error,
) {
	details := &state.remote.containerDetails
	if !details.open || details.serial != serial || state.remote.session != sourceID ||
		details.networksRequest != request || details.container.ID != container.ID {
		return
	}
	details.networksCancel = nil
	details.networksLoading = false
	details.networksLoaded = true
	if err != nil {
		details.networksFailed = true
		details.networksStatus = state.remoteErrorText(err)
		return
	}
	details.networksFailed, details.networksStatus = false, ""
	details.networks = networks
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
	runner := state.remoteCommandRunner(session)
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
	runner := state.remoteCommandRunner(session)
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
	runner := state.remoteCommandRunner(session)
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

// loadRemoteContainerUsage samples this container's own usage when the tab that
// opened the dialog sampled none: docker stats reads every running container,
// which the image, volume and network tabs have no use for.
func (state *State) loadRemoteContainerUsage() {
	details := &state.remote.containerDetails
	if !details.open || details.usageLoading || details.usageKnown {
		return
	}
	session, ok := state.remoteSession()
	if !ok || state.remote.stale {
		return
	}
	sourceID := state.remote.session
	container := details.container
	serial := details.serial
	details.usageRequest++
	request := details.usageRequest
	details.usageLoading, details.usageFailed = true, false
	details.usageStatus = ""
	runner := state.remoteCommandRunner(session)
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	details.usageCancel = cancel
	go func() {
		defer cancel()
		usage, known, err := remotetools.ContainerUsageOf(ctx, runner, container.ID)
		state.postRemoteToolsUpdate(func(state *State) {
			state.applyRemoteContainerUsage(serial, request, sourceID, container, usage, known, err)
		})
	}()
}

func (state *State) applyRemoteContainerUsage(
	serial, request uint64,
	sourceID uint32,
	container remotetools.Container,
	usage remotetools.ContainerUsage,
	known bool,
	err error,
) {
	details := &state.remote.containerDetails
	if !details.open || details.serial != serial || state.remote.session != sourceID ||
		details.usageRequest != request || details.container.ID != container.ID {
		return
	}
	details.usageCancel = nil
	details.usageLoading = false
	if err != nil {
		details.usageFailed = true
		details.usageStatus = state.remoteErrorText(err)
		return
	}
	if !known {
		// A stopped container reports no sample; the cards keep their dash.
		return
	}
	details.usage, details.usageKnown = usage, true
	details.usageFailed, details.usageStatus = false, ""
	// The listing's own figures stay in step with the sample this dialog read.
	if state.remote.containerUsage == nil {
		state.remote.containerUsage = make(map[string]remotetools.ContainerUsage, 1)
	}
	state.remote.containerUsage[container.ID] = usage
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
var remoteContainerDetailTabIDs = [4]gfx.ID{
	hitRemoteContainerDetailsOverview,
	hitRemoteContainerDetailsProcesses,
	hitRemoteContainerDetailsNetworks,
	hitRemoteContainerDetailsEnvironment,
}

// containerDetailTabs omits the network tab for CRI, whose API has no
// network attachment operations.
func (state *State) containerDetailTabs() []gfx.ID {
	if state.remoteCRI() {
		return []gfx.ID{
			hitRemoteContainerDetailsOverview,
			hitRemoteContainerDetailsProcesses,
			hitRemoteContainerDetailsEnvironment,
		}
	}
	return remoteContainerDetailTabIDs[:]
}

func (state *State) remoteContainerDetailTabLabel(tab gfx.ID) string {
	m := state.messages.Tools
	switch tab {
	case hitRemoteContainerDetailsProcesses:
		return m.RemoteContainerProcesses
	case hitRemoteContainerDetailsNetworks:
		return m.RemoteContainerNetworks
	case hitRemoteContainerDetailsEnvironment:
		return m.RemoteProcessEnvironment
	}
	return m.RemoteContainerOverview
}

func (state *State) remoteContainerDetailTab() gfx.ID {
	switch state.remote.containerDetails.tab {
	case hitRemoteContainerDetailsProcesses:
		return hitRemoteContainerDetailsProcesses
	case hitRemoteContainerDetailsNetworks:
		return hitRemoteContainerDetailsNetworks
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
		memory := details.usage.MemoryUsed
		if details.usage.MemoryLimit != "" {
			memory += " / " + details.usage.MemoryLimit + " (" + containerPercent(details.usage.MemoryPercent) + ")"
		}
		facts = append(facts,
			[2]string{m.RemoteProcessCPU, containerPercent(details.usage.CPUPercent)},
			[2]string{m.RemoteProcessMemory, memory},
		)
		if details.usage.NetIO != "" {
			facts = append(facts, [2]string{m.RemoteContainerNetworkIO, details.usage.NetIO})
		}
		if details.usage.BlockIO != "" {
			facts = append(facts, [2]string{m.RemoteContainerBlockIO, details.usage.BlockIO})
		}
		if details.usage.PIDs != "" {
			facts = append(facts, [2]string{m.RemoteContainerPIDs, details.usage.PIDs})
		}
	} else if details.usageLoading {
		facts = append(facts, [2]string{m.RemoteContainerUsage, m.RemoteLoading})
	} else if details.usageFailed {
		facts = append(facts, [2]string{m.RemoteContainerUsage, details.usageStatus})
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
	}
	// An engine that reports no restart policy (nerdctl's Docker-compatible
	// inspect) has not said "no", so the row is left out rather than filled in.
	if inspect.RestartPolicy != "" {
		rows = append(rows, [2]string{m.RemoteContainerRestartPolicy, processText(inspect.RestartPolicy)})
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

func (state *State) declareRemoteContainerDetailsDialog() {
	details := &state.remote.containerDetails
	if !details.open {
		return
	}
	m := state.messages.Tools
	rp := state.remoteColors()
	ct := details.container
	viewport := ui.PageBounds()
	// Compact, well-proportioned dialog so the main window stays visible around it.
	contentWidth := min(float32(860), max(viewport.Width-48, 380))
	bodyHeight := min(float32(490), max(viewport.Height-150, 280))
	shortID := ct.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	subtitle := ct.Name + " · " + ct.Image + " · " + shortID
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), contentWidth, subtitle, bodyHeight) - smallDialogFooterAdjust(*ui.PageTheme())
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.RemoteContainerDetailsTitle, Description: subtitle, Width: contentWidth,
		Height: height, Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitRemoteContainerDetailsDismiss, CloseID: hitRemoteContainerDetailsClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().PadSides(4, 6, 4, 6).Gap(10).Children(func() {
			// Row 1: Status pill + Compose badge + Quick lifecycle actions
			ui.Row().Height(28).FillWidth().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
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
				ui.Slot().Width(84).Height(22).Shrink(0).Draw(func(d *ui.DrawContext) {
					paintRemotePill(d.Canvas, d.Rect.X, d.Rect.Y, d.Rect.Height, statusLbl,
						gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg},
						fill, border, dot, true, d.Rect.Width)
				})
				if ct.ComposeProject != "" {
					projText := "Compose: " + ct.ComposeProject
					ui.Row().Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.blueSoft).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(projText).FontSize(11).Weight(gfx.WeightMedium).Color(rp.blue).Shrink(0)
					})
				}
				ui.Spacer()
				if ct.Running() {
					if ui.Button(m.RemoteRestart).Outline().Small().Shrink(0).Clicked() {
						ui.After(func() {
							state.remote.selected = state.containerRowKey(ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteRestart)
						})
					}
					if ui.Button(m.RemoteStop).Outline().Small().Shrink(0).Clicked() {
						ui.After(func() {
							state.remote.selected = state.containerRowKey(ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteStop)
						})
					}
					if ui.Button(m.RemoteEnterShell).Small().Shrink(0).Disabled(!state.remoteShellSupported()).Clicked() {
						ui.After(func() {
							state.remote.selected = state.containerRowKey(ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteShell)
						})
					}
				} else {
					if ui.Button(m.RemoteStart).Small().Shrink(0).Clicked() {
						ui.After(func() {
							state.remote.selected = state.containerRowKey(ct.ID)
							state.closeRemoteContainerDetails()
							state.clickRemoteRowAction(hitRemoteStart)
						})
					}
				}
			})

			// Row 2: Main-window-matched recessed pill tab bar with counts
			activeTab := state.remoteContainerDetailTab()
			ui.Row().Height(32).PadSides(2, 3, 2, 3).Radius(8).Items(ui.Center).Gap(2).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, rp.shell)
				}).Children(func() {
				for _, tabID := range state.containerDetailTabs() {
					active := activeTab == tabID
					lbl := state.remoteContainerDetailTabLabel(tabID)
					countText := ""
					if tabID == hitRemoteContainerDetailsProcesses && details.processesLoaded {
						countText = fmt.Sprintf("%d", len(details.processes))
					} else if tabID == hitRemoteContainerDetailsNetworks && details.networksLoaded {
						countText = fmt.Sprintf("%d", len(details.networks.Attached))
					} else if tabID == hitRemoteContainerDetailsEnvironment && details.environmentLoaded {
						countText = fmt.Sprintf("%d", len(details.environment))
					}
					btn := ui.ButtonBase(lbl).Height(26).PadX(10).Gap(5).Radius(6).Ghost().Shrink(0).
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
						ui.Text(lbl).FontSize(12).Weight(weight).Color(fg).Shrink(0)
						if countText != "" {
							ui.Text(countText).FontSize(11).Color(rp.faint).Shrink(0)
						}
					})
					if btn.Clicked() || ui.Canvas().Clicked(tabID) {
						state.selectRemoteContainerDetailTab(tabID)
					}
				}
			})

			// Row 3: Tab content
			switch activeTab {
			case hitRemoteContainerDetailsOverview:
				state.declareContainerOverviewTab(rp, details, ct)
			case hitRemoteContainerDetailsProcesses:
				state.declareContainerProcessesTab(rp, details, ct, shortID)
			case hitRemoteContainerDetailsNetworks:
				state.declareContainerNetworksTab(rp, details, ct)
			default:
				state.declareContainerEnvironmentTab(rp, details, contentWidth-28)
			}
		})
	})
	dialog.Footer(func() {
		if dialogButton(m.RemoteClose, components.ButtonSecondary, false).Small().Shrink(0).AutoFocus().Clicked() {
			ui.After(func() { state.closeRemoteContainerDetails() })
		}
	})
	if dialog.Dismissed() {
		ui.After(func() { state.closeRemoteContainerDetails() })
	}
}

// hintRemotePillValue offers the whole address of a pill the row had to cut.
// A pill that fits asks for no hint: the tooltip is only what the row hid.
func hintRemotePillValue(canvas *gfx.Canvas, value string, style gfx.TextStyle, bounds gfx.Rect, dot bool) {
	avail := bounds.Width - 14 // the pill's own side padding
	if dot {
		avail -= 11
	}
	if avail <= 0 || canvas.TextWidthStyle(value, style) <= avail {
		return
	}
	canvas.HoverHint(0, bounds, value)
}

func (state *State) declareContainerOverviewTab(rp remoteVisualColors, details *remoteContainerDetails, ct remotetools.Container) {
	m := state.messages.Tools
	cpuVal, memVal, netVal, pidsVal := "—", "—", "—", "—"
	switch {
	case details.usageKnown:
		cpuVal = containerPercent(details.usage.CPUPercent)
		memVal = details.usage.MemoryUsed
		if details.usage.MemoryLimit != "" {
			memVal += " / " + details.usage.MemoryLimit
		}
		netVal = details.usage.NetIO
		pidsVal = details.usage.PIDs
	case details.usageLoading:
		// The sample is on its way: the cards say so rather than reading as a
		// container with nothing to report.
		cpuVal, memVal, netVal, pidsVal = "…", "…", "…", "…"
	}
	// 4 compact Monitor-style metric cards
	ui.Row().Height(60).FillWidth().Shrink(0).Gap(8).Children(func() {
		ui.Slot().Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessCPU, cpuVal, "", gfx.Color{})
		})
		ui.Slot().Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessMemory, memVal, "", gfx.Color{})
		})
		ui.Slot().Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteContainerNetworkIO, netVal, "", gfx.Color{})
		})
		ui.Slot().Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
			paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteContainerPIDs, pidsVal, "", gfx.Color{})
		})
	})
	if details.usageFailed && details.usageStatus != "" {
		ui.Text(details.usageStatus).FontSize(11).Color(rp.red).Shrink(0).Ellipsis()
	}

	// Structured rounded key-value details card
	items := state.containerOverviewItems(ct)
	ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
		ui.List(&details.overviewList, len(items), func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(items) {
				return
			}
			it := items[row.Index]
			// Long ids, mount paths and commands are trimmed to the value column;
			// pointing at the row shows the whole of them.
			el := row.Element.Height(26).Shrink(0).FillWidth().Items(ui.Center).PadSides(0, 10, 0, 12).Gap(10).
				EllipsisTooltip(true)
			if row.Selected() {
				el = el.Background(rp.rowHover)
			} else {
				el = el.Hover(ui.Look{}.Background(rp.rowHover))
			}
			el.Children(func() {
				ui.Text(it.label).Width(92).FontSize(11.5).Color(rp.muted).Ellipsis().Shrink(0)
				ui.Slot().Grow(1).FillHeight().Draw(func(d *ui.DrawContext) {
					canvas, rect := d.Canvas, d.Rect
					canvas.Clip(rect)
					switch it.kind {
					case "port":
						style := gfx.TextStyle{Size: 11, Color: rp.blue, Mono: true}
						paintRemotePill(canvas, rect.X, rect.Y+(rect.Height-20)/2, 20, it.value,
							style, rp.card, rp.border, gfx.Color{}, false, rect.Width)
						hintRemotePillValue(canvas, it.value, style, rect, false)
					case "network":
						style := gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}
						paintRemotePill(canvas, rect.X, rect.Y+(rect.Height-20)/2, 20, it.value,
							style, rp.card, rp.border, rp.blue, true, rect.Width)
						hintRemotePillValue(canvas, it.value, style, rect, true)
					case "mount":
						x := rect.X
						if it.extra != "" {
							pw := paintRemotePill(canvas, x, rect.Y+(rect.Height-20)/2, 20, it.extra,
								gfx.TextStyle{Size: 10.5, Weight: gfx.WeightMedium, Color: rp.blue, Mono: true},
								rp.blueSoft, gfx.Color{}, gfx.Color{}, false, 110)
							x += pw + 8
						}
						avail := max(rect.X+rect.Width-x, 0)
						canvas.LabelEllipsis(it.value, gfx.Rect{X: x, Y: rect.Y, Width: avail, Height: rect.Height},
							gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true})
					case "state":
						fg := rp.muted
						if it.value == "running" {
							fg = rp.green
						} else if it.value == "paused" {
							fg = rp.amber
						}
						canvas.Label(it.value, rect, gfx.TextStyle{Size: 12, Weight: gfx.WeightMedium, Color: fg, Mono: true})
					case "mono":
						canvas.LabelEllipsis(it.value, rect, gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true})
					default:
						canvas.LabelEllipsis(it.value, rect, gfx.TextStyle{Size: 12, Color: rp.text})
					}
					canvas.Unclip()
				})
				if it.value != "" && it.value != "—" {
					copyBtn := ui.ButtonBase(state.messages.MenuCopy).Size(22, 22).Radius(5).Ghost().Shrink(0)
					copyBtn.Children(func() {
						ui.Icon(lucideIcons[iconCopy]).Size(12, 12).Color(rp.faint).Shrink(0)
					})
					if copyBtn.Clicked() {
						val := it.value
						ui.After(func() { state.copyRemoteProcessValue(val) })
					}
				}
				if row.Index+1 < len(items) {
					ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
				}
			})
		}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteContainerOverview)
		ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})
}

func (state *State) declareContainerProcessesTab(rp remoteVisualColors, details *remoteContainerDetails, ct remotetools.Container, shortID string) {
	m := state.messages.Tools
	hintText := state.remoteText("Container-only processes (isolated from host)", "仅显示当前容器内部进程，不混入宿主机系统进程", "Только процессы контейнера, без процессов хоста")
	bannerText := fmt.Sprintf("%s top %s — %s", state.remote.runtime.Command(), shortID, hintText)
	if state.remoteCRI() {
		bannerText = fmt.Sprintf("%s %s — %s", state.remote.runtime.DisplayName(), shortID, hintText)
	}
	ui.Row().Height(34).FillWidth().Shrink(0).PadSides(0, 8, 0, 12).Radius(8).Items(ui.Center).Gap(8).
		Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.blueBorder, rp.blueSoft)
		}).Children(func() {
		ui.Text(bannerText).FontSize(11.5).Color(rp.text).Ellipsis().Grow(1)
		if ui.Button(m.RemoteRefresh).Outline().Small().Shrink(0).Disabled(details.processesLoading).Clicked() {
			ui.After(func() {
				details.processesLoaded = false
				state.loadRemoteContainerProcesses()
			})
		}
	})

	// Real structured table card (strict column alignment, zero wrap collision)
	ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
		// Header strip
		ui.Row().Height(30).FillWidth().Shrink(0).Background(rp.shell).PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
			ui.Text(m.RemoteColPID).Width(68).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(m.RemoteColUser).Width(92).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 12).Shrink(0)
			ui.Text(m.RemoteColCPU).Width(58).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(m.RemoteColMemory).Width(58).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().Shrink(0)
			ui.Text(m.RemoteColTime).Width(88).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 12).Shrink(0)
			ui.Text(m.RemoteColCommand).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 6).Grow(1)
		})
		ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)

		empty := ""
		if !ct.Running() {
			empty = m.RemoteContainerProcessesNotRun
		} else if len(details.processes) == 0 {
			empty = m.RemoteContainerProcessesEmpty
		}
		notice, _ := state.remoteDetailNotice(details.processesLoading, details.processesFailed, details.processesStatus, empty)
		if notice != "" {
			ui.Column().Grow(1).FillWidth().Justify(ui.Center).Items(ui.Center).Pad(16).Children(func() {
				if details.processesLoading {
					ui.Spinner().Size(16, 16)
				}
				fg := rp.muted
				if details.processesFailed {
					fg = rp.red
				}
				ui.Wrap(notice).FontSize(12).Color(fg).TextCenter().MaxWidth(400)
			})
		} else {
			ui.List(&details.processesList, len(details.processes), func(row ui.ListRow) {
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
					ui.Slot().Fill().Draw(func(d *ui.DrawContext) {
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
						ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
					}
				})
			}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteContainerProcesses)
		}
		ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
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
		copyLbl := state.remoteText("Copy Command", "复制命令", "Копировать команду")
		ui.Row().Height(42).FillWidth().Shrink(0).PadSides(0, 10, 0, 12).Radius(8).Items(ui.Center).Gap(10).
			Draw(func(d *ui.DrawContext) {
				d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, rp.shell)
			}).Children(func() {
			ui.Text(cmd).FontSize(11.5).Color(rp.muted).Ellipsis().Grow(1)
			if ui.Button(copyLbl).Icon(lucideIcons[iconCopy]).Outline().Small().Shrink(0).Clicked() {
				ui.After(func() { state.copyRemoteProcessValue(cmd) })
			}
		})
	}
}

// The attached-networks table's columns: what driver, address, gateway, subnet,
// link address and alias cells take, the actions strip's width, and the row's
// horizontal insets. The header and the rows share them so the two line up.
const (
	netColDriver  = float32(58)
	netColIPv4    = float32(94)
	netColGateway = float32(94)
	netColSubnet  = float32(108)
	netColMAC     = float32(120)
	netColActions = float32(52)
	netRowPadL    = float32(10)
	netRowPadR    = float32(6)
	netRowGap     = float32(8)
)

// declareContainerNetworksTab shows where the container is attached and offers
// what the engine does on a live container: joining a network, leaving one, and
// a new address, which is a leave and a join.
func (state *State) declareContainerNetworksTab(rp remoteVisualColors, details *remoteContainerDetails, ct remotetools.Container) {
	m := state.messages.Tools
	links := details.networks.Attached
	changing := state.remote.actionPending(remoteContainerPendingKey(ct.ID))
	notice, tone := "", gfx.Color{}
	switch {
	case details.networksLoading && !details.networksLoaded:
		notice, tone = m.RemoteLoading, rp.muted
	case details.networksFailed:
		notice, tone = details.networksStatus, rp.red
	case details.networksNotice != "" && !details.networksLoading:
		notice, tone = details.networksNotice, rp.green
	case details.networksLoaded && len(links) == 0:
		notice, tone = m.RemoteContainerNetworksEmpty, rp.muted
	}
	drivers := make(map[string]string, len(details.networks.Available))
	for _, option := range details.networks.Available {
		drivers[option.Name] = option.Driver
	}
	ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
		ui.Row().Height(34).FillWidth().Shrink(0).PadSides(0, 10, 0, 10).Items(ui.Center).Gap(8).Children(func() {
			if notice != "" {
				ui.Text(notice).FontSize(11.5).Color(tone).Ellipsis().Grow(1)
			} else {
				ui.Text(fmt.Sprintf(m.RemoteContainerNetworkAttachedFmt, len(links))).FontSize(11.5).Color(rp.muted).Ellipsis().Grow(1)
			}
			if ui.Button(m.RemoteContainerNetworkJoin).Icon(lucideIcons[iconPlus]).Outline().Small().Shrink(0).
				Disabled(changing || details.networksLoading || !details.networksLoaded).Clicked() {
				ui.After(func() { state.askJoinContainerNetwork() })
			}
			if ui.Button(m.RemoteRefresh).Outline().Small().Shrink(0).Disabled(details.networksLoading).Clicked() {
				ui.After(func() {
					details.networksLoaded, details.networksFailed = false, false
					details.networksNotice = ""
					state.loadRemoteContainerNetworks()
				})
			}
		})
		ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
		// The header names each column the rows print, with the same widths and
		// gaps as the rows so every label sits over its values.
		ui.Row().Height(26).FillWidth().Shrink(0).Items(ui.Center).
			PadSides(0, netRowPadR, 0, netRowPadL).Gap(netRowGap).Children(func() {
			labelStyle := func(label string) ui.Box {
				return ui.Text(label).FontSize(10.5).Weight(gfx.WeightMedium).Color(rp.faint).Ellipsis()
			}
			labelStyle(m.RemoteColNetwork).Grow(1).MinWidth(110)
			labelStyle(m.RemoteColDriver).Width(netColDriver).Shrink(0)
			labelStyle(m.RemoteContainerNetworkColIPv4).Width(netColIPv4).Shrink(0)
			labelStyle(m.RemoteContainerNetworkColGateway).Width(netColGateway).Shrink(0)
			labelStyle(m.RemoteColSubnet).Width(netColSubnet).Shrink(0)
			labelStyle(m.RemoteContainerNetworkColMAC).Width(netColMAC).Shrink(0)
			labelStyle(m.RemoteContainerNetworkColAliases).Grow(1).MinWidth(70)
			ui.Slot().Width(netColActions).Shrink(0)
		})
		ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
		ui.List(&details.networksList, len(links), func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(links) {
				return
			}
			link := links[row.Index]
			el := row.Element.Height(34).Shrink(0).FillWidth().Items(ui.Center).
				PadSides(0, netRowPadR, 0, netRowPadL).Gap(netRowGap)
			if row.Selected() {
				el = el.Background(rp.rowHover)
			} else {
				el = el.Hover(ui.Look{}.Background(rp.rowHover))
			}
			el.Children(func() {
				// The flexible name and alias columns share the room the fixed
				// columns leave, so the alias stays readable; a narrow window
				// ellipsizes either and the tooltip carries the whole text.
				ui.Text(link.Name).FontSize(12).Weight(gfx.WeightMedium).Color(rp.text).Mono().
					Ellipsis().Grow(1).MinWidth(110)
				driver := drivers[link.Name]
				if driver == "" {
					driver = "—"
				}
				ui.Text(driver).Width(netColDriver).FontSize(11).Color(rp.muted).Ellipsis().Shrink(0)
				address := link.IPAddress
				if address == "" {
					address = "—"
				}
				ui.Text(address).Width(netColIPv4).FontSize(11.5).Color(rp.text).Mono().Ellipsis().Shrink(0)
				gateway := link.Gateway
				if gateway == "" {
					gateway = "—"
				}
				ui.Text(gateway).Width(netColGateway).FontSize(11).Color(rp.muted).Mono().Ellipsis().Shrink(0)
				subnet := details.networks.Addressing[link.Name].Subnet
				if subnet == "" {
					subnet = "—"
				}
				ui.Text(subnet).Width(netColSubnet).FontSize(11).Color(rp.muted).Mono().Ellipsis().Shrink(0)
				mac := link.MAC
				if mac == "" {
					mac = "—"
				}
				ui.Text(mac).Width(netColMAC).FontSize(11).Color(rp.faint).Mono().Ellipsis().Shrink(0)
				aliases := strings.Join(link.Aliases, ", ")
				if aliases == "" {
					aliases = "—"
				}
				ui.Text(aliases).FontSize(11).Color(rp.muted).Ellipsis().Grow(1).MinWidth(70)
				actions := ui.Row().Width(netColActions).Height(24).Items(ui.Center).Gap(8).Shrink(0)
				actions.Children(func() {
					readdress := ui.ButtonBase(m.RemoteContainerNetworkReaddress).Size(22, 22).Radius(5).Ghost().Shrink(0).
						Tooltip(m.RemoteContainerNetworkReaddress).Disabled(changing)
					readdress.Children(func() { ui.Icon(lucideIcons[iconPencil]).Size(12, 12).Color(rp.faint).Shrink(0) })
					if readdress.Clicked() {
						network, current := link.Name, link.IPAddress
						ui.After(func() { state.askReaddressContainerNetwork(network, current) })
					}
					leave := ui.ButtonBase(m.RemoteContainerNetworkLeave).Size(22, 22).Radius(5).Ghost().Shrink(0).
						Tooltip(m.RemoteContainerNetworkLeave).Disabled(changing)
					leave.Children(func() { ui.Icon(lucideIcons[iconClose]).Size(12, 12).Color(rp.faint).Shrink(0) })
					if leave.Clicked() {
						network := link.Name
						ui.After(func() { state.askLeaveContainerNetwork(network) })
					}
				})
				if row.Index+1 < len(links) {
					ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
				}
			})
		}).Grow(1).Shrink(1).FillWidth().Label(m.RemoteContainerNetworks)
		ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})
}

// askJoinContainerNetwork asks for the network and, optionally, the address the
// container takes there. The engine assigns one from the network's subnet when
// the field is left empty.
func (state *State) askJoinContainerNetwork() {
	details := &state.remote.containerDetails
	if !details.open {
		return
	}
	m := state.messages.Tools
	names := make([]string, 0, len(details.networks.Available))
	notes := make(map[string]string, len(details.networks.Available))
	for _, option := range details.networks.Available {
		names = append(names, option.Name)
		addressing := details.networks.Addressing[option.Name]
		parts := make([]string, 0, 3)
		if driver := strings.TrimSpace(option.Driver); driver != "" {
			parts = append(parts, driver)
		}
		if subnet := strings.TrimSpace(addressing.Subnet); subnet != "" {
			parts = append(parts, subnet)
		}
		parts = append(parts, fmt.Sprintf(m.RemoteContainerNetworkChoiceContainersFmt, len(addressing.Used)))
		notes[option.Name] = strings.Join(parts, " · ")
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	state.openForm(formDialog{
		title: m.RemoteContainerNetworkJoinTitle, description: m.RemoteContainerNetworkJoinDescription,
		submit: m.RemoteContainerNetworkJoin,
		run: func(state *State, form *formDialog) string {
			network := strings.TrimSpace(form.value(0))
			ip := strings.TrimSpace(form.value(1))
			if !remotetools.ValidName(network) {
				return m.RemoteContainerNetworkBadName
			}
			if options := state.remote.containerDetails.networks.Available; len(options) > 0 {
				known := false
				for _, option := range options {
					known = known || option.Name == network
				}
				if !known {
					return fmt.Sprintf(m.RemoteContainerNetworkUnknownFmt, network)
				}
			}
			if ip != "" && !remotetools.ValidStaticIP(ip) {
				return m.RemoteContainerNetworkBadIP
			}
			container := state.remote.containerDetails.container
			if ip != "" {
				if problem := state.staticAddressProblem(network, ip, container.ID); problem != "" {
					return problem
				}
			}
			state.restoreRemoteToolsSurface()
			state.runContainerNetworkAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteContainerNetworkJoin+" "+network),
				func(ctx context.Context, runner remotetools.Runner) error {
					return remotetools.ContainerJoinNetwork(ctx, runner, network, container.ID, ip)
				})
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteContainerNetworkField, placeholder: m.RemoteContainerNetworkFieldPlaceholder, choices: names, choiceNotes: notes},
		formField{label: m.RemoteContainerNetworkOptionalIPField})
}

// askLeaveContainerNetwork asks before taking the container off a network, which
// costs it that network's connectivity at once.
func (state *State) askLeaveContainerNetwork(network string) {
	details := &state.remote.containerDetails
	if !details.open || network == "" {
		return
	}
	m := state.messages.Tools
	container := details.container
	state.confirmRemote(m.RemoteContainerNetworkLeave,
		fmt.Sprintf(m.RemoteContainerNetworkLeaveDescriptionFmt, network), m.RemoteContainerNetworkLeave,
		func(state *State) {
			state.runContainerNetworkAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteContainerNetworkLeave+" "+network),
				func(ctx context.Context, runner remotetools.Runner) error {
					return remotetools.ContainerLeaveNetwork(ctx, runner, network, container.ID)
				})
		})
}

// askReaddressContainerNetwork asks for the address the container takes when it
// rejoins the network: the engine has no command that moves one in place.
func (state *State) askReaddressContainerNetwork(network, current string) {
	details := &state.remote.containerDetails
	if !details.open || network == "" {
		return
	}
	m := state.messages.Tools
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	form := state.openForm(formDialog{
		title:       m.RemoteContainerNetworkReaddress,
		description: fmt.Sprintf(m.RemoteContainerNetworkReaddressDescriptionFmt, network),
		submit:      m.RemoteContainerNetworkReaddress,
		run: func(state *State, form *formDialog) string {
			ip := strings.TrimSpace(form.value(0))
			if !remotetools.ValidStaticIP(ip) {
				return m.RemoteContainerNetworkBadIP
			}
			container := state.remote.containerDetails.container
			if problem := state.staticAddressProblem(network, ip, container.ID); problem != "" {
				return problem
			}
			state.restoreRemoteToolsSurface()
			state.runContainerNetworkAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteContainerNetworkReaddress+" "+network+" → "+ip),
				func(ctx context.Context, runner remotetools.Runner) error {
					if err := remotetools.ContainerLeaveNetwork(ctx, runner, network, container.ID); err != nil {
						return err
					}
					if err := remotetools.ContainerJoinNetwork(ctx, runner, network, container.ID, ip); err != nil {
						// The leave already detached the container: put it back on
						// its previous address rather than leaving it without the
						// network the user only meant to renumber.
						if restoreErr := remotetools.ContainerJoinNetwork(ctx, runner, network, container.ID, current); restoreErr != nil {
							return fmt.Errorf("%w; restore failed: %v", err, restoreErr)
						}
						return err
					}
					return nil
				})
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteContainerNetworkIPField})
	if current != "" {
		form.set(0, current)
	}
}

// staticAddressProblem reports what stops ip being given to the container on
// the network, or "" when the address is free.
func (state *State) staticAddressProblem(network, ip, containerID string) string {
	m := state.messages.Tools
	addressing, ok := state.remote.containerDetails.networks.Addressing[network]
	if !ok {
		return fmt.Sprintf(m.RemoteContainerNetworkAddressUnknownFmt, network)
	}
	err := remotetools.CheckStaticAddress(addressing, ip, containerID)
	var failure *remotetools.Failure
	switch {
	case err == nil:
		return ""
	case errors.Is(err, remotetools.ErrAddressTaken):
		holder := ""
		if errors.As(err, &failure) {
			holder = failure.Message
		}
		return fmt.Sprintf(m.RemoteContainerNetworkAddressTakenFmt, ip, holder)
	case errors.Is(err, remotetools.ErrAddressOutsideSubnet):
		return fmt.Sprintf(m.RemoteContainerNetworkAddressOutsideFmt, ip, addressing.Subnet)
	case errors.Is(err, remotetools.ErrAddressReserved):
		return m.RemoteContainerNetworkAddressReserved
	}
	return state.remoteErrorText(err)
}

// runContainerNetworkAction changes where a container is attached, then reads
// the endpoint list and the tab's listing again: both move with the change.
func (state *State) runContainerNetworkAction(done string, action func(context.Context, remotetools.Runner) error) {
	view := &state.remote
	details := &view.containerDetails
	if !details.open || view.stale || view.collectedAt.IsZero() {
		reason := state.messages.Tools.RemoteRefreshRequired
		view.status, view.failed = reason, true
		if details.open {
			details.networksLoaded, details.networksFailed = true, true
			details.networksStatus, details.networksNotice = reason, ""
		}
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	keys := []string{remoteContainerPendingKey(details.container.ID)}
	token := state.beginRemoteAction(keys)
	if token == 0 {
		return
	}
	sourceID, dockerContext := session.ID, view.dockerContext
	detailsSerial := details.serial
	details.networksNotice = ""
	view.failed, view.status = false, state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		err := action(ctx, runner)
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			state.endRemoteAction(keys, token)
			if view.session != sourceID || view.dockerContext != dockerContext {
				return
			}
			if !state.remoteToolsVisible() {
				return
			}
			if err != nil {
				reason := state.remoteErrorText(err)
				view.failed, view.status = true, reason
				if details := &view.containerDetails; details.open && details.serial == detailsSerial {
					details.networksLoaded, details.networksFailed = true, true
					details.networksStatus, details.networksNotice = reason, ""
				}
				return
			}
			view.failed, view.status = false, done
			if details := &view.containerDetails; details.open && details.serial == detailsSerial {
				details.networksLoaded, details.networksFailed = false, false
				details.networksStatus, details.networksNotice = "", done
				state.loadRemoteContainerNetworks()
			}
			state.requestRemoteRefresh(false)
			state.setRemoteActionNote(done)
		})
	}()
}

func (state *State) declareContainerEnvironmentTab(rp remoteVisualColors, details *remoteContainerDetails, width float32) {
	m := state.messages.Tools
	ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Pad(4).Children(func() {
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
		state.declareRemoteDetail(&details.text, spec)
		ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
		})
	})
}

func (state *State) declareRemoteContainerDetailsText(width float32) {
	details, m := &state.remote.containerDetails, state.messages.Tools
	activeTab := state.remoteContainerDetailTab()
	if activeTab == hitRemoteContainerDetailsOverview {
		state.declareRemoteDetail(&details.text, remoteDetailSpec{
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
		state.declareRemoteDetail(&details.text, spec)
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
	state.declareRemoteDetail(&details.text, spec)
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
