package workbench

import (
	"runtime"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/workbench/icons"
)

// hostTypeChoiceHits is the place of the connection-type controls: the split
// sidebar navigation, its filter field, the narrow-window entry button and the
// narrow-window chooser cards.
var hostTypeChoiceHits = tree.Feature("host-type-choice")

var (
	// hitDialogConnectionType is the narrow-window form's connection-type entry,
	// leading to the grouped chooser page where another type can be picked.
	hitDialogConnectionType = tree.ID(hostTypeChoiceHits, "dialog-connection-type")
	// hitHostTypeChoice is one connection type in the sidebar or chooser, keyed
	// by hostConnectionType.
	hitHostTypeChoice = tree.Sub(hostTypeChoiceHits, tree.Name("host-type-choice"))
	// hitHostTypeSearch is the filter input at the top of the connection-type
	// sidebar and the narrow-window chooser.
	hitHostTypeSearch = tree.ID(hostTypeChoiceHits, "type-search")
	// hitHostTypeSidebarScroll is the scrollbar of the connection-type sidebar.
	hitHostTypeSidebarScroll = tree.ID(hostTypeChoiceHits, "type-sidebar-scroll")
	// hitHostTypeChooserScroll is the scrollbar of the narrow-window chooser dialog.
	hitHostTypeChooserScroll = tree.ID(hostTypeChoiceHits, "type-chooser-scroll")
)

const (
	// hostSplitDialogWidth gives the left connection-type sidebar and the right
	// host form generous room without squeezing paired fields or color swatches.
	hostSplitDialogWidth = 920
	// hostSplitMinViewport is the window width below which the host dialog folds
	// its sidebar into a compact entry button at the top of the form.
	hostSplitMinViewport = 820
	// hostTypeSidebarWidth is the left navigation panel width in split mode.
	hostTypeSidebarWidth = 216
	// hostTypeSidebarGap separates the sidebar from the live host form.
	hostTypeSidebarGap = 14
	// hostTypeSidebarMinHeight keeps the sidebar tall enough to display the
	// default and grouped connection types comfortably even on short forms.
	hostTypeSidebarMinHeight = 460
	// hostTypeBannerHeight is the compact active-protocol heading at the top of
	// the right-hand form in split mode (32px row + 12px bottom gap = 44px,
	// matching the narrow-mode connection-type row height).
	hostTypeBannerHeight = 32
	hostTypeBannerGap    = 12
	// hostTypeDialogWidth is the width of the narrow-window grouped chooser.
	hostTypeDialogWidth = 520
	// hostTypeRowHeight is one selectable protocol item in the sidebar.
	hostTypeRowHeight = 32
)

type hostTypeGroup uint8

const (
	hostTypeGroupDefault hostTypeGroup = iota
	hostTypeGroupDesktop
	hostTypeGroupTerminal
	hostTypeGroupFilesWeb
	hostTypeGroupLocal
)

type hostTypeTone uint8

const (
	hostTypeToneSSH hostTypeTone = iota
	hostTypeToneRDP
	hostTypeToneDesktop
	hostTypeToneTerminal
	hostTypeToneWeb
	hostTypeToneLocal
)

type hostTypeSpec struct {
	kind    hostConnectionType
	group   hostTypeGroup
	tone    hostTypeTone
	icon    gfx.Icon
	port    string
	aliases string
	desc    func(i18n.HostTypeMessages) string
}

// hostTypeFilterCache keeps the visible protocol specs across steady-state
// paints so the dialog allocates nothing while the query, language and WSL
// visibility stay unchanged.
type hostTypeFilterCache struct {
	valid    bool
	query    string
	lang     i18n.Language
	allowWSL bool
	count    int
	specs    [len(hostTypeCatalog)]hostTypeSpec
}

var hostTypeGroupOrder = [...]hostTypeGroup{
	hostTypeGroupDefault,
	hostTypeGroupDesktop,
	hostTypeGroupTerminal,
	hostTypeGroupFilesWeb,
	hostTypeGroupLocal,
}

// hostTypeCatalog orders every connection type by everyday frequency and usage
// scenario: SSH sits pinned in the Default group at the top, followed by
// Remote desktop (RDP, VNC, SPICE), Remote terminal, Files & web, and Local &
// devices.
var hostTypeCatalog = [...]hostTypeSpec{
	{
		kind: connectionSSH, group: hostTypeGroupDefault, tone: hostTypeToneSSH,
		icon: icons.Terminal, port: "22", aliases: "ssh sftp linux server unix",
		desc: func(m i18n.HostTypeMessages) string { return m.DescSSH },
	},
	{
		kind: connectionRDP, group: hostTypeGroupDesktop, tone: hostTypeToneRDP,
		icon: icons.Monitor, port: "3389", aliases: "rdp windows remote desktop mstsc",
		desc: func(m i18n.HostTypeMessages) string { return m.DescRDP },
	},
	{
		kind: connectionVNC, group: hostTypeGroupDesktop, tone: hostTypeToneDesktop,
		icon: icons.Monitor, port: "5900", aliases: "vnc rfb macos screen sharing",
		desc: func(m i18n.HostTypeMessages) string { return m.DescVNC },
	},
	{
		kind: connectionSPICE, group: hostTypeGroupDesktop, tone: hostTypeToneDesktop,
		icon: icons.LayoutDashboard, port: "5900", aliases: "spice kvm proxmox pve qemu vm",
		desc: func(m i18n.HostTypeMessages) string { return m.DescSPICE },
	},
	{
		kind: connectionMosh, group: hostTypeGroupTerminal, tone: hostTypeToneTerminal,
		icon: icons.RadioTower, port: "", aliases: "mosh udp mobile roaming ssh",
		desc: func(m i18n.HostTypeMessages) string { return m.DescMosh },
	},
	{
		kind: connectionET, group: hostTypeGroupTerminal, tone: hostTypeToneTerminal,
		icon: icons.Activity, port: "2022", aliases: "et eternal terminal reconnect",
		desc: func(m i18n.HostTypeMessages) string { return m.DescET },
	},
	{
		kind: connectionTelnet, group: hostTypeGroupTerminal, tone: hostTypeToneTerminal,
		icon: icons.SquareTerminal, port: "23", aliases: "telnet switch router legacy",
		desc: func(m i18n.HostTypeMessages) string { return m.DescTelnet },
	},
	{
		kind: connectionSerial, group: hostTypeGroupTerminal, tone: hostTypeToneTerminal,
		icon: icons.Serial, port: "COM", aliases: "serial com tty console uart baud",
		desc: func(m i18n.HostTypeMessages) string { return m.DescSerial },
	},
	{
		kind: connectionFTP, group: hostTypeGroupFilesWeb, tone: hostTypeToneWeb,
		icon: icons.FolderOpen, port: "21", aliases: "ftp ftps file transfer",
		desc: func(m i18n.HostTypeMessages) string { return m.DescFTP },
	},
	{
		kind: connectionWeb, group: hostTypeGroupFilesWeb, tone: hostTypeToneWeb,
		icon: icons.Globe, port: "HTTPS", aliases: "web http https browser url panel",
		desc: func(m i18n.HostTypeMessages) string { return m.DescWeb },
	},
	{
		kind: connectionLocal, group: hostTypeGroupLocal, tone: hostTypeToneLocal,
		icon: icons.SquareTerminal, port: "", aliases: "local shell bash zsh powershell cmd terminal",
		desc: func(m i18n.HostTypeMessages) string { return m.DescLocal },
	},
	{
		kind: connectionWSL, group: hostTypeGroupLocal, tone: hostTypeToneLocal,
		icon: icons.Linux, port: "", aliases: "wsl windows ubuntu linux subsystem",
		desc: func(m i18n.HostTypeMessages) string { return m.DescWSL },
	},
	{
		kind: connectionADB, group: hostTypeGroupLocal, tone: hostTypeToneLocal,
		icon: icons.Plug, port: "5555", aliases: "adb android usb scrcpy phone",
		desc: func(m i18n.HostTypeMessages) string { return m.DescADB },
	},
}

// hostTypeKindsAll and hostTypeKindsNoWSL keep connectionChoices allocation-free.
var (
	hostTypeKindsAll = [...]hostConnectionType{
		connectionSSH, connectionRDP, connectionVNC, connectionSPICE,
		connectionMosh, connectionET, connectionTelnet, connectionSerial,
		connectionFTP, connectionWeb, connectionLocal, connectionWSL, connectionADB,
	}
	hostTypeKindsNoWSL = [...]hostConnectionType{
		connectionSSH, connectionRDP, connectionVNC, connectionSPICE,
		connectionMosh, connectionET, connectionTelnet, connectionSerial,
		connectionFTP, connectionWeb, connectionLocal, connectionADB,
	}
)

func hostTypeSpecFor(kind hostConnectionType) hostTypeSpec {
	for _, spec := range hostTypeCatalog {
		if spec.kind == kind {
			return spec
		}
	}
	return hostTypeCatalog[0]
}

func hostTypeGroupLabel(m i18n.HostTypeMessages, group hostTypeGroup) string {
	switch group {
	case hostTypeGroupDefault:
		return m.GroupDefault
	case hostTypeGroupDesktop:
		return m.GroupDesktop
	case hostTypeGroupTerminal:
		return m.GroupTerminal
	case hostTypeGroupFilesWeb:
		return m.GroupFilesWeb
	default:
		return m.GroupLocal
	}
}

func hostTypeToneColors(pal *palette, tone hostTypeTone) (bg, fg gfx.Color) {
	if pal.dark {
		switch tone {
		case hostTypeToneSSH:
			return withAlpha(gfx.RGB(96, 165, 250), 0.16), gfx.RGB(115, 178, 252)
		case hostTypeToneRDP:
			return withAlpha(gfx.RGB(56, 189, 248), 0.16), gfx.RGB(72, 200, 252)
		case hostTypeToneDesktop:
			return withAlpha(gfx.RGB(167, 139, 250), 0.16), gfx.RGB(182, 156, 252)
		case hostTypeToneTerminal:
			return withAlpha(gfx.RGB(74, 222, 128), 0.15), gfx.RGB(94, 228, 144)
		case hostTypeToneWeb:
			return withAlpha(gfx.RGB(251, 146, 60), 0.16), gfx.RGB(252, 164, 88)
		default:
			return withAlpha(gfx.RGB(148, 163, 184), 0.16), gfx.RGB(196, 206, 220)
		}
	}
	switch tone {
	case hostTypeToneSSH:
		return withAlpha(gfx.RGB(37, 99, 235), 0.12), gfx.RGB(29, 78, 216)
	case hostTypeToneRDP:
		return withAlpha(gfx.RGB(2, 132, 199), 0.12), gfx.RGB(3, 105, 161)
	case hostTypeToneDesktop:
		return withAlpha(gfx.RGB(124, 58, 237), 0.11), gfx.RGB(109, 40, 217)
	case hostTypeToneTerminal:
		return withAlpha(gfx.RGB(21, 128, 61), 0.11), gfx.RGB(21, 128, 61)
	case hostTypeToneWeb:
		return withAlpha(gfx.RGB(234, 88, 12), 0.11), gfx.RGB(194, 65, 12)
	default:
		return withAlpha(gfx.RGB(71, 85, 105), 0.10), gfx.RGB(71, 85, 105)
	}
}

func (state *State) hostDialogUsesSidebar(viewport gfx.Rect) bool {
	return viewport.Width >= hostSplitMinViewport
}

func (state *State) hostDialogWidthFor(viewport gfx.Rect) float32 {
	if state.hostDialogUsesSidebar(viewport) {
		return hostSplitDialogWidth
	}
	return hostDialogWidth
}

func (editor *hostEditor) allowsWSLChoice() bool {
	return runtime.GOOS == "windows" || editor.protocol == protocolWSL
}

// connectionChoices are the connection types the host dialog offers: WSL is only
// offered where it can run, or when a WSL host is what the form already shows.
func (editor *hostEditor) connectionChoices() []hostConnectionType {
	if editor.allowsWSLChoice() {
		return hostTypeKindsAll[:]
	}
	return hostTypeKindsNoWSL[:]
}

func (state *State) hostTypeMatches(spec hostTypeSpec, query string) bool {
	if query == "" {
		return true
	}
	label := strings.ToLower(state.hostConnectionChoiceLabel(spec.kind))
	desc := strings.ToLower(spec.desc(state.messages.HostTypes))
	port := strings.ToLower(spec.port)
	return strings.Contains(label, query) ||
		strings.Contains(spec.aliases, query) ||
		strings.Contains(desc, query) ||
		strings.Contains(port, query)
}

func (state *State) visibleHostTypeSpecs() []hostTypeSpec {
	editor := &state.editor
	cache := &editor.form.typeCache
	raw := editor.typeSearch.Text()
	allowWSL := editor.allowsWSLChoice()
	if cache.valid && cache.query == raw && cache.lang == state.language && cache.allowWSL == allowWSL {
		return cache.specs[:cache.count]
	}
	query := strings.ToLower(strings.TrimSpace(raw))
	count := 0
	for _, spec := range hostTypeCatalog {
		if spec.kind == connectionWSL && !allowWSL {
			continue
		}
		if query != "" && !state.hostTypeMatches(spec, query) {
			continue
		}
		cache.specs[count] = spec
		count++
	}
	cache.valid = true
	cache.query = raw
	cache.lang = state.language
	cache.allowWSL = allowWSL
	cache.count = count
	return cache.specs[:count]
}

func (state *State) declareHostTypeIconTile(spec hostTypeSpec, tileSize, iconSize, tileRadius float32) {
	bg, fg := hostTypeToneColors(state.pal, spec.tone)
	ui.Column().Size(tileSize, tileSize).Radius(tileRadius).Background(bg).
		Items(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Icon(spec.icon).Size(iconSize, iconSize).Color(fg)
	})
}

func (state *State) declareHostTypeSearchField(visible []hostTypeSpec) ui.Box {
	editor, m := &state.editor, state.messages
	field := ui.TextField(&editor.typeSearch, m.FieldConnectionType, m.HostTypes.SearchPlaceholder, ui.WithID(hitHostTypeSearch)).
		Icon(lucideIcons[iconSearch]).Height(30).FillWidth().Shrink(0)
	if editor.typeSearch.Text() != "" {
		field = field.Action(lucideIcons[iconClose], m.SearchClear)
		if field.ActionClicked() {
			editor.typeSearch.SetText("")
		}
	}
	if field.Submitted() && len(visible) > 0 {
		first := visible[0].kind
		ui.After(func() {
			state.chooseHostConnection(first)
			editor.pendingFocus = hitDialogLabel
		})
	}
	return field
}

// declareHostTypeSidebar declares the left-hand grouped connection-type
// navigation panel of the split New/Edit Host dialog.
func (state *State) declareHostTypeSidebar() {
	editor, form := &state.editor, &state.editor.form
	pal, m := state.pal, state.messages
	current := editor.connectionType()
	sidebarBg := pal.workspace
	if pal.dark {
		sidebarBg = pal.shell
	}
	visible := state.visibleHostTypeSpecs()
	form.sidebarItemCount = 0

	panel := ui.Column().Width(hostTypeSidebarWidth).FillHeight().Shrink(0).
		Background(sidebarBg).Border(1, withAlpha(pal.line, 0.9)).Radius(radius.popup).
		PadSides(10, 8, 8, 8).Gap(8)
	panel.Children(func() {
		form.sidebarSearchBox = state.declareHostTypeSearchField(visible)

		scroller := ui.Scroll().FillWidth().Grow(1).Basis(0).
			Scrollbars().ScrollbarSize(6).
			ScrollbarIDs(hitHostTypeSidebarScroll, gfx.ID{}).
			ScrollbarLabels(m.FieldConnectionType, "")
		form.sidebarScroll = scroller.ScrollState()
		form.sidebarBox = scroller
		scroller.Children(func() {
			ui.Column().FillWidth().PadSides(0, 4, 4, 0).Gap(2).Children(func() {
				if len(visible) == 0 {
					ui.Text(m.HostTypes.NoMatch).FontSize(metrics.FontSizeS).Color(pal.muted).
						LineHeight(18).MarginSides(12, 8, 8, 8)
					return
				}
				groupPainted := 0
				for _, group := range hostTypeGroupOrder {
					var groupItems [len(hostTypeCatalog)]hostTypeSpec
					groupCount := 0
					for _, spec := range visible {
						if spec.group == group {
							groupItems[groupCount] = spec
							groupCount++
						}
					}
					if groupCount == 0 {
						continue
					}
					if groupPainted > 0 {
						ui.Divider().Background(withAlpha(pal.line, 0.7)).MarginSides(5, 6, 4, 6)
					}
					ui.Text(hostTypeGroupLabel(m.HostTypes, group)).
						FontSize(max(metrics.FontSizeS-1, 10.5)).Weight(gfx.WeightSemibold).Color(pal.muted).
						LineHeight(16).MarginSides(2, 6, 3, 8)
					for index := 0; index < groupCount; index++ {
						spec := groupItems[index]
						box := state.declareHostTypeSidebarItem(spec, spec.kind == current)
						if form.sidebarItemCount < len(form.sidebarItemBoxes) {
							form.sidebarItemBoxes[form.sidebarItemCount] = box
							form.sidebarItemKinds[form.sidebarItemCount] = spec.kind
							form.sidebarItemCount++
						}
					}
					groupPainted++
				}
			})
		})
	})
}

func (state *State) declareHostTypeSidebarItem(spec hostTypeSpec, active bool) ui.Box {
	pal := state.pal
	canvas := ui.Canvas()
	id := hitHostTypeChoice.At(int(spec.kind))
	label := state.hostConnectionChoiceLabel(spec.kind)
	hovered := canvas != nil && canvas.Hovered() == id
	focused := canvas != nil && canvas.FocusVisible() == id

	// The viewport can cap both protocols at the same height. Keep the
	// selection change visible even when the dialog itself cannot move.
	selected := float32(0)
	weight := gfx.WeightMedium
	if active {
		selected = 1
		weight = gfx.WeightSemibold
	}
	selected = canvas.Animate(id, 0, selected, hostFormMotion)
	bg := withAlpha(pal.surface, 0)
	textColor := pal.muted
	if hovered {
		bg, textColor = pal.surfaceSoft, pal.text
	}
	bg = mixColor(bg, pal.surface, selected)
	textColor = mixColor(textColor, pal.text, selected)

	row := ui.Row().FillWidth().Height(hostTypeRowHeight).Shrink(0).
		PadSides(0, 8, 0, 6).Gap(8).Items(ui.Center).Radius(radius.control).Background(bg).
		HitWith(id, label, gfx.HitOptions{
			Role:     gfx.RoleButton,
			Selected: active,
			Hint:     spec.desc(state.messages.HostTypes),
		})
	if selected > 0 {
		row = row.Border(1, withAlpha(pal.line, 0.95*selected))
	}
	if focused {
		row = row.Stroke(1.5, withAlpha(pal.focus, 0.65))
	}
	row.Children(func() {
		barColor := withAlpha(pal.accent, pal.accent.Alpha*selected)
		ui.Column().Size(3, 16).Radius(2).Background(barColor).Shrink(0)
		state.declareHostTypeIconTile(spec, 22, 13, 6)
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(weight).Color(textColor).
			LineHeight(18).Grow(1).Shrink(1).Ellipsis()
		if spec.port != "" {
			portBg := mixColor(withAlpha(pal.surfaceSoft, 0.9), pal.surfaceSoft, selected)
			ui.Row().Height(18).PadX(5).Items(ui.Center).Radius(4).Background(portBg).Shrink(0).Children(func() {
				ui.Text(spec.port).Mono().FontSize(max(metrics.FontSizeS-1.5, 10)).Color(pal.muted).LineHeight(14)
			})
		}
	})
	return row
}

// declareHostProtocolBanner declares the minimal active-protocol heading at the
// top of the right-hand form in split mode: icon tile + protocol name only.
func (state *State) declareHostProtocolBanner() {
	pal := state.pal
	spec := hostTypeSpecFor(state.editor.connectionType())
	label := state.hostConnectionChoiceLabel(spec.kind)

	ui.Row().FillWidth().Height(hostTypeBannerHeight).Shrink(0).
		MarginSides(0, 0, hostTypeBannerGap, 0).
		Gap(9).Items(ui.Center).
		Children(func() {
			state.declareHostTypeIconTile(spec, 26, 15, 7)
			ui.Text(label).FontSize(metrics.FontSizeL).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(22).Ellipsis()
		})
}

// declareHostTypeDialog declares the grouped connection-type chooser page used
// on narrow windows where the split sidebar cannot sit beside the form.
func (state *State) declareHostTypeDialog() {
	editor, pal, m := &state.editor, state.pal, state.messages
	current := editor.connectionType()
	visible := state.visibleHostTypeSpecs()
	initial := hitHostTypeSearch
	if len(visible) > 0 {
		initial = hitHostTypeChoice.At(int(visible[0].kind))
		for _, spec := range visible {
			if spec.kind == current {
				initial = hitHostTypeChoice.At(int(current))
				break
			}
		}
	}
	viewport := dialogViewport()
	bodyHeight := min(float32(500), max(viewport.Height-220, 260))
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, hostTypeDialogWidth, "", bodyHeight)
	height = editor.form.dialogHeight(viewport, height)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.hostDialogTitle(), Width: hostTypeDialogWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDialogClose, InitialFocusID: initial,
	})
	dialog.Body(func() {
		form := &state.editor.form
		form.chooserItemCount = 0
		chrome := &state.chrome
		if chrome.hostTypeChooserDraw == nil {
			chrome.hostTypeChooserDraw = state.drawHostTypeChooserOverlay
		}
		ui.Column().Fill().Gap(10).Children(func() {
			state.declareHostTypeSearchField(visible)
			scroller := ui.Scroll().FillWidth().Grow(1).Basis(0).Scrollbars().ScrollbarSize(6).
				ScrollbarIDs(hitHostTypeChooserScroll, gfx.ID{}).
				ScrollbarLabels(m.FieldConnectionType, "")
			form.chooserScroll = scroller.ScrollState()
			form.chooserBox = scroller
			scroller.Children(func() {
				content := ui.Column().FillWidth().PadSides(2, 8, 4, 2).Gap(10)
				content.Children(func() {
					if len(visible) == 0 {
						ui.Text(m.HostTypes.NoMatch).FontSize(metrics.FontSizeS).Color(pal.muted).
							LineHeight(18).MarginSides(12, 8, 8, 8)
						return
					}
					for _, group := range hostTypeGroupOrder {
						var groupItems [len(hostTypeCatalog)]hostTypeSpec
						groupCount := 0
						for _, spec := range visible {
							if spec.group == group {
								groupItems[groupCount] = spec
								groupCount++
							}
						}
						if groupCount == 0 {
							continue
						}
						ui.Column().FillWidth().Gap(6).Children(func() {
							ui.Text(hostTypeGroupLabel(m.HostTypes, group)).
								FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).LineHeight(16)
							for index := 0; index < groupCount; index += 2 {
								first := groupItems[index]
								hasSecond := index+1 < groupCount
								ui.Row().FillWidth().Gap(8).Children(func() {
									firstBox := state.declareHostTypeChooserCard(first, first.kind == current)
									if form.chooserItemCount < len(form.chooserItemBoxes) {
										form.chooserItemBoxes[form.chooserItemCount] = firstBox
										form.chooserItemKinds[form.chooserItemCount] = first.kind
										form.chooserItemCount++
									}
									if hasSecond {
										second := groupItems[index+1]
										secondBox := state.declareHostTypeChooserCard(second, second.kind == current)
										if form.chooserItemCount < len(form.chooserItemBoxes) {
											form.chooserItemBoxes[form.chooserItemCount] = secondBox
											form.chooserItemKinds[form.chooserItemCount] = second.kind
											form.chooserItemCount++
										}
									} else {
										ui.Slot().Grow(1).Basis(0)
									}
								})
							}
						})
					}
				})
				content.DrawOver(chrome.hostTypeChooserDraw)
			})
		})
	})
	dialog.Footer(func() {
		ui.Button(m.Cancel).Secondary().Hit(hitDialogCancel, m.Cancel)
	})
}

func (state *State) drawHostTypeChooserOverlay(d *ui.DrawContext) {
	form := &state.editor.form
	if !form.chooserBox.Valid() {
		form.chooserViewport = gfx.Rect{}
		return
	}
	form.chooserViewport = form.chooserBox.Rect()
	focused := d.Canvas.Focused()
	for i := 0; i < form.chooserItemCount; i++ {
		if !form.chooserItemBoxes[i].Valid() {
			continue
		}
		id := hitHostTypeChoice.At(int(form.chooserItemKinds[i]))
		if focused == id && form.lastFocus != id {
			form.lastFocus = id
			if form.revealChooser(form.chooserItemBoxes[i].Rect()) {
				d.Canvas.RequestFrameIn(time.Nanosecond)
			}
			break
		}
	}
}

func (state *State) declareHostTypeChooserCard(spec hostTypeSpec, active bool) ui.Box {
	pal := state.pal
	canvas := ui.Canvas()
	id := hitHostTypeChoice.At(int(spec.kind))
	label := state.hostConnectionChoiceLabel(spec.kind)
	desc := spec.desc(state.messages.HostTypes)
	hovered := canvas != nil && canvas.Hovered() == id
	focused := canvas != nil && canvas.FocusVisible() == id

	bg := pal.workspace
	if pal.dark {
		bg = pal.shell
	}
	if active || hovered {
		bg = pal.surfaceSoft
	}
	border := withAlpha(pal.line, 0.9)
	if active {
		border = pal.accent
	}
	card := ui.Row().Grow(1).Basis(0).Height(62).PadSides(9, 10, 9, 10).Gap(10).Items(ui.Center).
		Radius(radius.control).Background(bg).Border(1, border).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Selected: active})
	if focused {
		card = card.Stroke(1.5, withAlpha(pal.focus, 0.65))
	}
	card.Children(func() {
		state.declareHostTypeIconTile(spec, 32, 16, 8)
		ui.Column().Grow(1).Shrink(1).Gap(2).Children(func() {
			ui.Row().Gap(6).Items(ui.Center).Children(func() {
				ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(19).Ellipsis()
				if spec.port != "" {
					ui.Text(spec.port).Mono().FontSize(max(metrics.FontSizeS-1.5, 10)).Color(pal.muted).LineHeight(14)
				}
			})
			ui.Text(desc).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(17).Ellipsis()
		})
	})
	return card
}

// declareHostConnectionEntry declares the narrow-window form's connection-type
// entry button: shows the current type with its icon and opens the grouped
// chooser page on click.
func (state *State) declareHostConnectionEntry() ui.Box {
	editor, m := &state.editor, state.messages
	spec := hostTypeSpecFor(editor.connectionType())
	label := state.hostConnectionChoiceLabel(spec.kind)
	var button ui.Box
	ui.Row().FillWidth().Height(34).Gap(8).Items(ui.Center).Children(func() {
		ui.Text(m.FieldConnectionType).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
			Color(state.pal.muted).LineHeight(20)
		state.declareHostTypeIconTile(spec, 22, 13, 6)
		button = ui.Button(label).Outline().Icon(lucideIcons[iconChevronDown]).Height(32).
			Hit(hitDialogConnectionType, label)
	})
	return button
}

// openHostTypeChooser shows the grouped connection-type chooser page over the
// form on narrow windows.
func (state *State) openHostTypeChooser() {
	editor := &state.editor
	editor.choosingType = true
	editor.identityOpen, editor.credentialOpen = false, false
	state.dialogError = ""
}

// chooseHostConnection switches the form to kind in place. Shared fields like
// name, group, tags, color and notes survive; any running connection test is
// cancelled, protocol-specific credentials follow applyConnection's rules, and
// the form scrolls back to the top.
func (state *State) chooseHostConnection(kind hostConnectionType) {
	editor := &state.editor
	previous := editor.connectionType()
	if kind != previous {
		state.cancelHostTest()
	}
	editor.connection = kind
	editor.applyConnection(previous)
	if editor.protocol == protocolWSL {
		state.listWSLDistros()
	}
	if editor.protocol == protocolLocal && !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	editor.typeSearch.SetText("")
	editor.choosingType = false
	editor.identityOpen, editor.credentialOpen = false, false
	editor.groupPicker.control.Open = false
	editor.tagPicker.control.Open = false
	editor.form.scrollTo(0)
	state.dialogError = ""
}

// clickHostType handles clicks on the connection-type entry and on protocol
// items in either the split sidebar or the narrow-window chooser.
func (state *State) clickHostType(id gfx.ID) bool {
	if id == hitDialogConnectionType {
		state.openHostTypeChooser()
		return true
	}
	if id.Scope() != hitHostTypeChoice {
		return false
	}
	kind := hostConnectionType(item(id))
	for _, allowed := range state.editor.connectionChoices() {
		if allowed == kind {
			state.chooseHostConnection(kind)
			break
		}
	}
	return true
}

// hostTypeKey handles arrow navigation and Enter/Space activation for focused
// connection-type items in both the single-column split sidebar and the
// two-column narrow chooser.
func (state *State) hostTypeKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalNewHost || event.Release || event.Modifiers != 0 ||
		event.Target.Scope() != hitHostTypeChoice {
		return gfx.EventResult{}
	}
	specs := state.visibleHostTypeSpecs()
	if len(specs) == 0 {
		return gfx.EventResult{}
	}
	targetKind := hostConnectionType(item(event.Target))
	if event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace {
		state.chooseHostConnection(targetKind)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitDialogLabel, FocusVisible: true}
	}
	if state.editor.choosingType {
		return state.hostTypeGridKey(specs, targetKind, event.Key)
	}
	at := -1
	for index, spec := range specs {
		if spec.kind == targetKind {
			at = index
			break
		}
	}
	if at < 0 {
		return gfx.EventResult{}
	}
	switch event.Key {
	case gfx.KeyUp, gfx.KeyLeft:
		if at == 0 {
			return gfx.EventResult{Handled: true}
		}
		nextKind := specs[at-1].kind
		state.editor.form.revealSidebarKind(nextKind)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitHostTypeChoice.At(int(nextKind)), FocusVisible: true}
	case gfx.KeyDown, gfx.KeyRight:
		if at+1 >= len(specs) {
			return gfx.EventResult{Handled: true}
		}
		nextKind := specs[at+1].kind
		state.editor.form.revealSidebarKind(nextKind)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitHostTypeChoice.At(int(nextKind)), FocusVisible: true}
	default:
		return gfx.EventResult{}
	}
}

// hostTypeGridKey moves focus across the narrow chooser's two-column grouped
// card grid according to each card's visual row and column.
func (state *State) hostTypeGridKey(specs []hostTypeSpec, targetKind hostConnectionType, key gfx.Key) gfx.EventResult {
	var rows [len(hostTypeCatalog)][2]hostConnectionType
	var rowLens [len(hostTypeCatalog)]int
	rowCount := 0
	curRow, curCol := -1, -1
	for _, group := range hostTypeGroupOrder {
		var groupItems [len(hostTypeCatalog)]hostConnectionType
		groupCount := 0
		for _, spec := range specs {
			if spec.group == group {
				groupItems[groupCount] = spec.kind
				groupCount++
			}
		}
		for index := 0; index < groupCount; index += 2 {
			rows[rowCount][0] = groupItems[index]
			rowLens[rowCount] = 1
			if groupItems[index] == targetKind {
				curRow, curCol = rowCount, 0
			}
			if index+1 < groupCount {
				rows[rowCount][1] = groupItems[index+1]
				rowLens[rowCount] = 2
				if groupItems[index+1] == targetKind {
					curRow, curCol = rowCount, 1
				}
			}
			rowCount++
		}
	}
	if curRow < 0 {
		return gfx.EventResult{}
	}
	nextRow, nextCol := curRow, curCol
	switch key {
	case gfx.KeyLeft:
		if curCol == 0 {
			return gfx.EventResult{Handled: true}
		}
		nextCol = curCol - 1
	case gfx.KeyRight:
		if curCol+1 >= rowLens[curRow] {
			return gfx.EventResult{Handled: true}
		}
		nextCol = curCol + 1
	case gfx.KeyUp:
		if curRow == 0 {
			return gfx.EventResult{Handled: true}
		}
		nextRow = curRow - 1
		nextCol = min(curCol, rowLens[nextRow]-1)
	case gfx.KeyDown:
		if curRow+1 >= rowCount {
			return gfx.EventResult{Handled: true}
		}
		nextRow = curRow + 1
		nextCol = min(curCol, rowLens[nextRow]-1)
	default:
		return gfx.EventResult{}
	}
	nextKind := rows[nextRow][nextCol]
	state.editor.form.revealChooserKind(nextKind)
	return gfx.EventResult{
		Handled:      true,
		Repaint:      true,
		Focus:        hitHostTypeChoice.At(int(nextKind)),
		FocusVisible: true,
	}
}
