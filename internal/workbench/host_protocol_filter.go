package workbench

import "github.com/vivaui/viva/ui"

const hostTypeSelectWidth = 124

// When even icon-only toolbar actions would crowd out the search input, the
// protocol selector gets its own row below them.
const hostTypeSeparateRowWidth = 2*hostsBodyMargin + 140 + hostTypeSelectWidth + 4*toolbarIconButton + 5*10

var hostTypeFilters = append([]hostConnectionType{connectionAll}, hostConnectionChoices[:]...)

func (kind hostConnectionType) matches(host Host) bool {
	return kind == connectionAll || kind.protocol() == host.Protocol &&
		(host.Protocol != protocolSSH || kind.terminal() == host.Terminal)
}

func (state *State) hostTypeSelect(value *hostConnectionType) ui.Box {
	return ui.Select(value, hostTypeFilters, state.hostConnectionChoiceLabel).
		Label(state.messages.SessionLogs.FilterProtocol).Small()
}

func (state *State) declareHostsTypeFilter() {
	if state.hostTypeSelect(&state.hostSearchType).Size(hostTypeSelectWidth, toolbarHeight).
		Shrink(0).MarginSides(0, 10, 0, 0).Disabled(state.hostSort.enabled).Changed() {
		ui.After(state.syncVisible)
	}
}
