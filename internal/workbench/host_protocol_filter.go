package workbench

import "github.com/vivaui/viva/ui"

const (
	hostFilterWidth = 124
	hostFilterGap   = 10
)

func (state *State) hostFiltersWidth() float32 {
	if len(state.hostTagChoices) > 1 {
		return 2*hostFilterWidth + hostFilterGap
	}
	return hostFilterWidth
}

// Keep room for the search field even with the icon-only toolbar.
func (state *State) hostFiltersBelow(width float32) bool {
	return width < 2*hostsBodyMargin+140+state.hostFiltersWidth()+4*toolbarIconButton+5*hostFilterGap
}

var hostTypeFilters = append([]hostConnectionType{connectionAll}, hostConnectionChoices[:]...)

func (kind hostConnectionType) matches(host Host) bool {
	return kind == connectionAll || kind.protocol() == host.Protocol &&
		(host.Protocol != protocolSSH || kind.terminal() == host.Terminal)
}

func (state *State) hostTypeSelect(value *hostConnectionType) ui.Box {
	return ui.Select(value, hostTypeFilters, state.hostConnectionChoiceLabel).
		Label(state.messages.SessionLogs.FilterProtocol).Small()
}

func (state *State) declareHostsFilters() {
	filter := func(box ui.Box) {
		if box.Size(hostFilterWidth, toolbarHeight).Shrink(0).MarginSides(0, hostFilterGap, 0, 0).
			Disabled(state.hostSort.enabled).Changed() {
			ui.After(state.syncVisible)
		}
	}
	filter(state.hostTypeSelect(&state.hostSearchType))
	if len(state.hostTagChoices) > 1 {
		m := state.messages.HostTags
		label := func(tag string) string {
			if tag == "" {
				return m.All
			}
			return tag
		}
		filter(ui.Select(&state.hostSearchTag, state.hostTagChoices, label).Label(m.Filter).Small())
	}
}
