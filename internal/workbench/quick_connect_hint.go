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

// inspectQuickConnectQuery reports whether raw names a saved host or a valid
// temporary connection target under the active connection-type filter. When
// allowBareHost is true (used on the hosts page once no saved host matches),
// single-label hostnames such as "localhost" that parseConnection accepts are
// also treated as temporary targets, matching Enter's connectQuery behavior.
func (state *State) inspectQuickConnectQuery(raw string, kind hostConnectionType, allowBareHost bool) quickConnectPreview {
	query := strings.TrimSpace(raw)
	if query == "" {
		return quickConnectPreview{}
	}
	for _, host := range state.hosts {
		if strings.EqualFold(host.Label, query) || strings.EqualFold(host.Address, query) {
			return quickConnectPreview{
				canConnect:    true,
				isTemporary:   false,
				protocolLabel: state.hostProtocolChoiceLabel(host.Protocol),
				displayTarget: redactLaunchText(query),
			}
		}
	}
	parsed, err := parseConnection(query)
	if err != nil || (!allowBareHost && !looksLikeConnectionTarget(query, parsed)) {
		return quickConnectPreview{}
	}
	if kind != connectionAll && !parsed.explicitProtocol {
		if protocol, terminal, ok := kind.quickConnectTarget(); ok {
			parsed.protocol = protocol
			parsed.terminal = terminal
			parsed.explicitProtocol = true
		}
	}
	return quickConnectPreview{
		canConnect:    true,
		isTemporary:   true,
		protocolLabel: state.connectPickerQuickProtocolLabel(parsed),
		displayTarget: redactLaunchText(query),
	}
}

// hostsPageQuickConnectPreview evaluates the hosts page's search query with
// single-label hostnames enabled whenever no saved host matches the filter.
func (state *State) hostsPageQuickConnectPreview() quickConnectPreview {
	return state.inspectQuickConnectQuery(state.typedQuery(), state.hostSearchType, len(state.visible) == 0)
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

// declareQuickConnectHintPopover declares the syntax-example popover anchored
// to either the hosts page search bar or the sidebar hosts panel search box.
func (state *State) declareQuickConnectHintPopover(anchor ui.Box, open *bool, forPanel bool) {
	if open == nil || !*open {
		return
	}
	ui.PopupLayer(dialogLayer)
	spec := ui.PopoverSpec{
		Scope:               hitQuickConnectPopover,
		DismissID:           hitQuickConnectPopoverDismiss,
		ConsumeOutsidePress: true,
		KeepOpenOnAnchor:    true,
		Side:                components.PopoverBottom,
		Align:               ui.Start,
		Offset:              6,
		Width:               quickConnectPopoverWidth,
		Padding:             12,
	}
	if ui.Popover(anchor, open, spec, func() {
		state.declareQuickConnectHintBody(forPanel)
	}) {
		*open = false
	}
}

func (state *State) declareQuickConnectHintBody(forPanel bool) {
	pal := state.pal
	m := state.messages.QuickConnectHint
	scope := hitQuickConnectExample
	if forPanel {
		scope = hitQuickConnectPanelExample
	}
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
				if canvas != nil && (canvas.Hovered() == id || canvas.Pressed() == id) {
					bg = pal.surfaceSoft
				}
				ui.Column().FillWidth().PadSides(6, 8, 6, 8).Gap(2).Radius(6).Background(bg).
					HitWith(id, ex.template, gfx.HitOptions{Role: gfx.RoleButton, Hint: ex.desc(m)}).Children(func() {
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

// clickQuickConnectHint handles clicks on syntax popover examples, empty-state
// quick-connect buttons, and the sidebar quick-connect trigger.
func (state *State) clickQuickConnectHint(id gfx.ID) bool {
	if index, ok := id.In(hitQuickConnectExample); ok && index >= 0 && index < len(quickConnectExamples) {
		state.fillHostsPageSearch(quickConnectExamples[index].template)
		return true
	}
	if index, ok := id.In(hitQuickConnectPanelExample); ok && index >= 0 && index < len(quickConnectExamples) {
		state.fillHostsPanelSearch(quickConnectExamples[index].template)
		return true
	}
	switch id {
	case hitConnectEmpty:
		state.connectTyped()
		return true
	case hitHostsPanelQuickConnect, hitHostsPanelConnectEmpty:
		panel := &state.hostsPanel
		query := strings.TrimSpace(panel.search.Text())
		if query != "" && state.hostsPanelQueryConnects(query) {
			kind := panel.kind
			state.pendingWorkspace, state.pendingPane = 0, 0
			state.connectQuery(query, kind, func(host Host) bool { return kind.matches(host) }, "")
		}
		return true
	}
	return false
}
