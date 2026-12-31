package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"
)

const (
	hostFilterWidth = 124
	hostFilterGap   = 10
)

// The toolbar decides whether to move the filters to a second row before
// declaring them. Reserve the same space as the small Select, including its
// widest choice, so picking a protocol cannot move the search field.
func (state *State) hostProtocolFilterWidth(canvas *gfx.Canvas) float32 {
	_, size := style.SelectGeometry(metrics, style.SizeSmall)
	var widest float32
	for _, kind := range hostTypeFilters {
		widest = max(widest, canvas.TextWidthWeight(state.hostConnectionChoiceLabel(kind), size, gfx.WeightRegular))
	}
	return max(hostFilterWidth, widest+style.SelectDefaultWidth(metrics))
}

func (state *State) hostFiltersWidth() float32 {
	width := max(hostFilterWidth, state.chrome.hostProtocolWidth)
	if len(state.hostTagChoices) > 1 {
		width += hostFilterWidth + hostFilterGap
	}
	return width
}

// Keep room for the search field even with the icon-only toolbar.
func (state *State) hostFiltersBelow(width float32) bool {
	return width < 2*sectionHeaderInset+140+state.hostFiltersWidth()+4*toolbarIconButton+5*hostFilterGap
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
		if box.Height(toolbarHeight).Shrink(0).MarginSides(0, hostFilterGap, 0, 0).
			Disabled(state.hostSort.enabled).Changed() {
			ui.After(state.syncVisible)
		}
	}
	// The select can cache a fallback font's narrower measurement on startup.
	// Use the width already measured for this frame's toolbar as its minimum.
	filter(state.hostTypeSelect(&state.hostSearchType).MinWidth(max(hostFilterWidth, state.chrome.hostProtocolWidth)))
	if len(state.hostTagChoices) > 1 {
		m := state.messages.HostTags
		label := func(tag string) string {
			if tag == "" {
				return m.All
			}
			return tag
		}
		filter(ui.Select(&state.hostSearchTag, state.hostTagChoices, label).Label(m.Filter).Small().Width(hostFilterWidth))
	}
}
