package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"

	"motty/internal/i18n"
)

// quickConnectHintHits is the feature namespace for the host search bar's
// quick-connect syntax popover and empty-state direct-connect controls.
var quickConnectHintHits = tree.Feature("quick-connect-hint")

var (
	hitQuickConnectPopover        = tree.ID(quickConnectHintHits, "popover")
	hitQuickConnectPopoverDismiss = tree.ID(quickConnectHintHits, "popover-dismiss")
	hitQuickConnectExample        = tree.Sub(quickConnectHintHits, tree.Name("example"))
	hitQuickConnectPanelExample   = tree.Sub(quickConnectHintHits, tree.Name("panel-example"))
	hitConnectEmpty               = tree.ID(quickConnectHintHits, "connect-empty")
	hitHostsPanelQuickConnect     = tree.ID(hostsPanelHits, "quick-connect")
	hitHostsPanelConnectEmpty     = tree.ID(hostsPanelHits, "connect-empty")
)

const quickConnectPopoverWidth = float32(310)

// quickConnectPreview describes what the current search query will connect to
// when submitted from either the hosts page or the sidebar hosts panel.
type quickConnectPreview struct {
	canConnect    bool
	isTemporary   bool
	protocolLabel string
	displayTarget string
}

type quickConnectExampleSpec struct {
	badge    string
	template string
	desc     func(i18n.QuickConnectHintMessages) string
}

var quickConnectExamples = [...]quickConnectExampleSpec{
	{
		badge:    "SSH",
		template: "ssh user@192.168.1.10",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescSSH },
	},
	{
		badge:    "SSH :port",
		template: "ssh -p 2222 user@192.168.1.10",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescSSHPort },
	},
	{
		badge:    "SFTP",
		template: "sftp://user@192.168.1.10",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescSFTP },
	},
	{
		badge:    "Telnet",
		template: "telnet 192.168.1.10 23",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescTelnet },
	},
	{
		badge:    "RDP",
		template: "rdp://user@192.168.1.10",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescRDP },
	},
	{
		badge:    "VNC",
		template: "vnc://192.168.1.10:5900",
		desc:     func(m i18n.QuickConnectHintMessages) string { return m.DescVNC },
	},
}

// Keep the search filters separate: an explicit protocol replaces only the
// type filter. The sidebar has its own type and no group or tag filter.
type quickConnectScope struct {
	kind    hostConnectionType
	tag     string
	group   string
	groupOn bool
	allow   func(Host) bool
}

func (state *State) hostsPageConnectionScope() quickConnectScope {
	return quickConnectScope{kind: state.hostSearchType, tag: state.hostSearchTag, group: state.hostFilter, groupOn: state.hostFilterOn}
}

func (scope quickConnectScope) matches(host Host) bool {
	return scope.kind.matches(host) && matchesHostTag(host.Tags, scope.tag) &&
		(!scope.groupOn || hostGroupWithin(strings.TrimSpace(host.Group), scope.group)) &&
		(scope.allow == nil || scope.allow(host))
}

// applyProtocol resolves an explicit protocol or a toolbar default once for
// both preview and submission. Only an explicit choice relaxes the type filter.
func (scope *quickConnectScope) applyProtocol(parsed *connection) {
	parsed.quickConnect = true
	if parsed.explicitProtocol {
		scope.kind = connectionAll
		return
	}
	if scope.kind == connectionAll {
		return
	}
	protocol, terminal, ok := scope.kind.quickConnectTarget()
	if !ok {
		parsed.quickConnect = false
		return
	}
	parsed.protocol = protocol
	parsed.files = protocol.filesOnly()
	parsed.terminal = terminal
	parsed.explicitProtocol = true
	if !parsed.explicitPort {
		parsed.port = Host{Protocol: protocol}.defaultPort()
	}
}

// inspectQuickConnectQuery mirrors connectQuery and connectParsedInScope so
// that preview state and actual connection submission agree on saved-host
// filtering, hidden matches, and single-label hostnames.
//
// When allowBareHost is true (both host lists use visibleCount == 0), a
// single-label hostname such as "localhost" or "nas" that parseConnection
// accepts is treated as a temporary connection target. When allowBareHost is
// false, plain search words stay filters unless they name a visible saved host
// or look like a network endpoint.
func (state *State) inspectQuickConnectQuery(raw string, scope quickConnectScope, allowBareHost bool) quickConnectPreview {
	query := strings.TrimSpace(raw)
	if query == "" {
		return quickConnectPreview{}
	}
	hiddenMatch := false
	for _, host := range state.hosts {
		if strings.EqualFold(host.Label, query) || strings.EqualFold(host.Address, query) {
			if !scope.matches(host) {
				hiddenMatch = true
				continue
			}
			return quickConnectPreview{
				canConnect:    true,
				isTemporary:   false,
				protocolLabel: state.hostProtocolChoiceLabel(host.Protocol),
				displayTarget: redactLaunchText(query),
			}
		}
	}
	if hiddenMatch {
		return quickConnectPreview{}
	}
	parsed, err := parseConnection(query)
	if err != nil || (!allowBareHost && !looksLikeConnectionTarget(query, parsed)) {
		return quickConnectPreview{}
	}
	scope.applyProtocol(&parsed)
	parsed = state.resolveFileTarget(parsed)
	endpointHidden := false
	for _, host := range state.hosts {
		if targetNamesHost(host, parsed) {
			if !scope.matches(host) {
				endpointHidden = true
				continue
			}
			return quickConnectPreview{
				canConnect:    true,
				isTemporary:   false,
				protocolLabel: state.hostProtocolChoiceLabel(host.Protocol),
				displayTarget: redactLaunchText(query),
			}
		}
	}
	if !parsed.explicitProtocol {
		for _, host := range state.hosts {
			if targetNamesEndpoint(host, parsed) {
				if !scope.matches(host) {
					endpointHidden = true
					continue
				}
				return quickConnectPreview{
					canConnect:    true,
					isTemporary:   false,
					protocolLabel: state.hostProtocolChoiceLabel(host.Protocol),
					displayTarget: redactLaunchText(query),
				}
			}
		}
	}
	if endpointHidden {
		return quickConnectPreview{}
	}
	return quickConnectPreview{
		canConnect:    true,
		isTemporary:   true,
		protocolLabel: state.connectPickerQuickProtocolLabel(parsed),
		displayTarget: redactLaunchText(query),
	}
}

// hostsPageVisibleHostCount returns how many saved hosts pass both the search
// box filters (state.visible) and the active group filter (state.inHostFilter).
func (state *State) hostsPageVisibleHostCount() int {
	if !state.hostFilterOn {
		return len(state.visible)
	}
	count := 0
	for _, index := range state.visible {
		if state.inHostFilter(state.hosts[index]) {
			count++
		}
	}
	return count
}

// filteredHostsPageTarget resolves a non-explicit hosts-page search query
// against the currently visible hosts matching scope when no saved host matches
// query exactly by label or address. It returns handled=true when the query
// should resolve to the returned host (or stay on the filtered list when
// host.ID == 0) instead of falling through to quick-connect.
func (state *State) filteredHostsPageTarget(query string, scope quickConnectScope) (Host, bool) {
	for _, host := range state.hosts {
		if strings.EqualFold(host.Label, query) || strings.EqualFold(host.Address, query) {
			return Host{}, false
		}
	}
	// A target such as [2001:db8::1] names the unbracketed endpoint.
	// Let the normal resolver enforce its scope before considering notes.
	if parsed, err := parseConnection(query); err == nil &&
		(parsed.explicitProtocol || parsed.user != "" || parsed.explicitPort || !strings.EqualFold(parsed.host, query)) {
		return Host{}, false
	}
	match, count := 0, 0
	for _, index := range state.visible {
		host := &state.hosts[index]
		if !scope.matches(*host) {
			continue
		}
		if host.ID == state.selectedHostID {
			return *host, true
		}
		match = index
		count++
	}
	if count == 1 {
		return state.hosts[match], true
	}
	return Host{}, count > 1
}

// submitHostsPageSearch executes the hosts page's search/connect action using
// the same scoped target decision shared by the preview, toolbar Connect
// button, empty-state quick-connect button, and Enter in hitSearch.
func (state *State) submitHostsPageSearch() {
	if state.typedQuery() == "" {
		state.connectSelectedHost()
		return
	}
	state.connectTyped()
}

// hostsPageQuickConnectPreview evaluates the hosts page's search query under
// its active connection-type, group, and tag filters.
func (state *State) hostsPageQuickConnectPreview() quickConnectPreview {
	query := state.typedQuery()
	scope := state.hostsPageConnectionScope()
	if query != "" {
		if host, handled := state.filteredHostsPageTarget(query, scope); handled {
			if host.ID == 0 {
				return quickConnectPreview{}
			}
			return quickConnectPreview{
				canConnect:    true,
				isTemporary:   false,
				protocolLabel: state.hostProtocolChoiceLabel(host.Protocol),
				displayTarget: redactLaunchText(query),
			}
		}
	}
	return state.inspectQuickConnectQuery(query, scope, state.hostsPageVisibleHostCount() == 0)
}

// hostsPanelQuickConnectPreview evaluates the sidebar hosts panel's search
// query under its active connection-type filter with the same bare-host rule
// as the hosts page.
func (state *State) hostsPanelQuickConnectPreview() quickConnectPreview {
	panel := &state.hostsPanel
	return state.inspectQuickConnectQuery(
		panel.search.Text(),
		state.hostsPanelQuickConnectScope(),
		len(panel.hosts) == 0,
	)
}

// hostsConnectButtonLabel returns the toolbar button text for the current
// search query: "Connect <Proto>" for a recognized temporary target, or the
// default "Connect" otherwise.
func (state *State) hostsConnectButtonLabel(preview quickConnectPreview) string {
	if preview.isTemporary && preview.protocolLabel != "" {
		return fmt.Sprintf(state.messages.ConnectWithProtocolFmt, preview.protocolLabel)
	}
	return state.messages.Connect
}

// truncateSingleLine fits value within maxWidth on a single line, adding an
// ellipsis only when measurement shows it would overflow.
func truncateSingleLine(canvas *gfx.Canvas, value string, fontSize, weight, maxWidth float32) string {
	if canvas == nil || value == "" || maxWidth <= 0 {
		return value
	}
	var scratch [1]string
	lines := canvas.WrapLines(scratch[:0], value, fontSize, weight, maxWidth, 1)
	if len(lines) == 0 {
		return value
	}
	return lines[0]
}

// clampQuickConnectIndex keeps the active example index in range.
func clampQuickConnectIndex(index int) int {
	if index < 0 || index >= len(quickConnectExamples) {
		return 0
	}
	return index
}

// declareQuickConnectHintPopover declares the syntax-example popover anchored
// to either the hosts page search bar or the sidebar hosts panel search box.
func (state *State) declareQuickConnectHintPopover(anchor ui.Box, open *bool, activeIndex *int, forPanel bool) {
	if open == nil || !*open {
		return
	}
	scope := hitQuickConnectExample
	returnFocus := hitSearch
	if forPanel {
		scope = hitQuickConnectPanelExample
		returnFocus = hitHostsPanelSearch
	}
	active := 0
	if activeIndex != nil {
		active = clampQuickConnectIndex(*activeIndex)
		*activeIndex = active
	}
	ui.PopupLayer(dialogLayer)
	spec := ui.PopoverSpec{
		Scope:               hitQuickConnectPopover,
		DismissID:           hitQuickConnectPopoverDismiss,
		InitialFocusID:      scope.At(active),
		ConsumeOutsidePress: true,
		KeepOpenOnAnchor:    true,
		Side:                components.PopoverBottom,
		Align:               ui.Start,
		Offset:              6,
		Width:               quickConnectPopoverWidth,
		Padding:             12,
	}
	if ui.Popover(anchor, open, spec, func() {
		state.declareQuickConnectHintBody(scope, active)
	}) {
		*open = false
		state.pendingFocus = returnFocus
	}
}

func (state *State) declareQuickConnectHintBody(scope gfx.Scope, active int) {
	pal := state.pal
	m := state.messages.QuickConnectHint
	canvas := ui.Canvas()
	ui.Column().FillWidth().Gap(8).Children(func() {
		ui.Column().FillWidth().Gap(2).Children(func() {
			ui.Text(m.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text)
			ui.Paragraph(m.Subtitle, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(17).FillWidth()
		})
		ui.Column().FillWidth().Gap(3).Children(func() {
			for index, ex := range quickConnectExamples {
				id := scope.At(index)
				var bg gfx.Color
				if canvas != nil && (canvas.FocusVisible() == id || canvas.Hovered() == id || canvas.Pressed() == id) {
					bg = pal.surfaceSoft
				}
				ui.Column().FillWidth().PadSides(6, 8, 6, 8).Gap(2).Radius(radius.control).Background(bg).
					Focus(ui.Look{}.Ring(1.5, pal.focus)).
					HitWith(id, ex.template, gfx.HitOptions{
						Role:    gfx.RoleButton,
						Hint:    ex.desc(m),
						SkipTab: index != active,
					}).Children(func() {
					ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
						ui.Row().PadSides(1, 5, 1, 5).Radius(4).Background(pal.surface).Shrink(0).Children(func() {
							ui.Text(ex.badge).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightSemibold).Color(pal.accent)
						})
						ui.Text(ex.template).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).Ellipsis().Grow(1).MinWidth(0)
					})
					ui.Text(ex.desc(m)).FontSize(metrics.FontSizeS - 1).Color(pal.muted).Ellipsis().FillWidth()
				})
			}
		})
	})
}

// fillHostsPageSearch replaces the hosts page search box text with template,
// closes the syntax popover, and focuses the search input.
func (state *State) fillHostsPageSearch(template string) {
	state.chrome.quickConnectHintOpen = false
	state.search = text.Editor{}
	state.search.Insert(template)
	state.syncVisible()
	state.pendingFocus = hitSearch
}

// fillHostsPanelSearch replaces the sidebar hosts panel search box text with
// template, closes the syntax popover, and focuses the panel search input.
func (state *State) fillHostsPanelSearch(template string) {
	state.hostsPanel.hintOpen = false
	state.hostsPanel.search.SetText(template)
	state.hostsPanel.stale = true
	state.pendingFocus = hitHostsPanelSearch
}

// quickConnectHintKeyPress handles arrow/Home/End navigation, Enter/Space
// activation, and Escape dismissal with focus return for the syntax popover.
func (state *State) quickConnectHintKeyPress(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release || state.modal != modalNone {
		return gfx.EventResult{}, false
	}
	var (
		open        *bool
		activeIndex *int
		scope       gfx.Scope
		searchHit   gfx.ID
		forPanel    bool
	)
	switch {
	case state.chrome.quickConnectHintOpen && state.paintsHostsPage():
		open = &state.chrome.quickConnectHintOpen
		activeIndex = &state.chrome.quickConnectHintIndex
		scope = hitQuickConnectExample
		searchHit = hitSearch
	case state.hostsPanel.hintOpen && state.hostsPanelVisible():
		open = &state.hostsPanel.hintOpen
		activeIndex = &state.hostsPanel.hintIndex
		scope = hitQuickConnectPanelExample
		searchHit = hitHostsPanelSearch
		forPanel = true
	default:
		return gfx.EventResult{}, false
	}

	if event.Key == gfx.KeyEscape && event.Modifiers == 0 {
		*open = false
		state.pendingFocus = searchHit
		return gfx.EventResult{Handled: true, Repaint: true, Focus: searchHit, FocusVisible: true}, true
	}

	index, onExample := event.Target.In(scope)
	if !onExample || index < 0 || index >= len(quickConnectExamples) {
		return gfx.EventResult{}, false
	}

	count := len(quickConnectExamples)
	switch event.Key {
	case gfx.KeyDown:
		next := (index + 1) % count
		*activeIndex = next
		return gfx.EventResult{Handled: true, Repaint: true, Focus: scope.At(next), FocusVisible: true}, true
	case gfx.KeyUp:
		next := (index - 1 + count) % count
		*activeIndex = next
		return gfx.EventResult{Handled: true, Repaint: true, Focus: scope.At(next), FocusVisible: true}, true
	case gfx.KeyHome:
		*activeIndex = 0
		return gfx.EventResult{Handled: true, Repaint: true, Focus: scope.At(0), FocusVisible: true}, true
	case gfx.KeyEnd:
		last := count - 1
		*activeIndex = last
		return gfx.EventResult{Handled: true, Repaint: true, Focus: scope.At(last), FocusVisible: true}, true
	case gfx.KeyEnter, gfx.KeySpace:
		if event.Modifiers != 0 {
			return gfx.EventResult{}, false
		}
		*activeIndex = index
		template := quickConnectExamples[index].template
		if forPanel {
			state.fillHostsPanelSearch(template)
		} else {
			state.fillHostsPageSearch(template)
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: searchHit, FocusVisible: true}, true
	}
	return gfx.EventResult{}, false
}

// clickQuickConnectHint handles clicks on syntax popover examples, empty-state
// quick-connect buttons, and the sidebar quick-connect trigger.
func (state *State) clickQuickConnectHint(id gfx.ID) bool {
	if index, ok := id.In(hitQuickConnectExample); ok && index >= 0 && index < len(quickConnectExamples) {
		state.chrome.quickConnectHintIndex = index
		state.fillHostsPageSearch(quickConnectExamples[index].template)
		return true
	}
	if index, ok := id.In(hitQuickConnectPanelExample); ok && index >= 0 && index < len(quickConnectExamples) {
		state.hostsPanel.hintIndex = index
		state.fillHostsPanelSearch(quickConnectExamples[index].template)
		return true
	}
	switch id {
	case hitConnectEmpty:
		state.submitHostsPageSearch()
		return true
	case hitHostsPanelQuickConnect, hitHostsPanelConnectEmpty:
		panel := &state.hostsPanel
		if panel.stale {
			state.rebuildHostsPanelRows()
		}
		query := strings.TrimSpace(panel.search.Text())
		if query != "" && state.hostsPanelQuickConnectPreview().canConnect {
			state.pendingWorkspace, state.pendingPane = 0, 0
			state.connectQuery(query, state.hostsPanelQuickConnectScope())
		}
		return true
	}
	return false
}
