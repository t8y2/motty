package workbench

import (
	"runtime"
	"slices"
	"strings"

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
	// hitHostTypeSearch is the filter input at the top of the connection-type sidebar.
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
	// popular and grouped connection types comfortably even on short forms.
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
	hostTypeGroupPopular hostTypeGroup = iota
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

var hostTypeGroupOrder = [...]hostTypeGroup{
	hostTypeGroupPopular,
	hostTypeGroupDesktop,
	hostTypeGroupTerminal,
	hostTypeGroupFilesWeb,
	hostTypeGroupLocal,
}

// hostTypeCatalog orders every connection type by everyday frequency and usage
// scenario: SSH and RDP sit pinned under Popular at the top, followed by
// grouped desktop, terminal, file/web and local/device protocols.
var hostTypeCatalog = [...]hostTypeSpec{
	{
		kind: connectionSSH, group: hostTypeGroupPopular, tone: hostTypeToneSSH,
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
	case hostTypeGroupPopular:
		return m.GroupPopular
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

// connectionChoices are the connection types the host dialog offers: WSL is only
// offered where it can run, or when a WSL host is what the form already shows.
func (editor *hostEditor) connectionChoices() []hostConnectionType {
	choices := make([]hostConnectionType, 0, len(hostTypeCatalog))
	for _, spec := range hostTypeCatalog {
		if spec.kind == connectionWSL && runtime.GOOS != "windows" && editor.protocol != protocolWSL {
			continue
		}
		choices = append(choices, spec.kind)
	}
	return choices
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
	query := strings.ToLower(strings.TrimSpace(editor.typeSearch.Text()))
	visible := make([]hostTypeSpec, 0, len(hostTypeCatalog))
	for _, spec := range hostTypeCatalog {
		if spec.kind == connectionWSL && runtime.GOOS != "windows" && editor.protocol != protocolWSL {
			continue
		}
		if !state.hostTypeMatches(spec, query) {
			continue
		}
		visible = append(visible, spec)
	}
	return visible
}

func (state *State) declareHostTypeIconTile(spec hostTypeSpec, tileSize, iconSize, tileRadius float32) {
	bg, fg := hostTypeToneColors(state.pal, spec.tone)
	ui.Column().Size(tileSize, tileSize).Radius(tileRadius).Background(bg).
		Items(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Icon(spec.icon).Size(iconSize, iconSize).Color(fg)
	})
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

	panel := ui.Column().Width(hostTypeSidebarWidth).FillHeight().Shrink(0).
		Background(sidebarBg).Border(1, withAlpha(pal.line, 0.9)).Radius(radius.popup).
		PadSides(10, 8, 8, 8).Gap(8)
	panel.Children(func() {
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
				editor.typeSearch.SetText("")
				if canvas := ui.Canvas(); canvas != nil {
					canvas.RequestFocus(hitDialogLabel)
				}
			})
		}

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
					var items []hostTypeSpec
					for _, spec := range visible {
						if spec.group == group {
							items = append(items, spec)
						}
					}
					if len(items) == 0 {
						continue
					}
					if groupPainted > 0 {
						ui.Divider().Background(withAlpha(pal.line, 0.7)).MarginSides(5, 6, 4, 6)
					}
					ui.Text(hostTypeGroupLabel(m.HostTypes, group)).
						FontSize(max(metrics.FontSizeS-1, 10.5)).Weight(gfx.WeightSemibold).Color(pal.faint).
						LineHeight(16).MarginSides(2, 6, 3, 8)
					for _, spec := range items {
						state.declareHostTypeSidebarItem(spec, spec.kind == current)
					}
					groupPainted++
				}
			})
		})
	})
}

func (state *State) declareHostTypeSidebarItem(spec hostTypeSpec, active bool) {
	pal := state.pal
	canvas := ui.Canvas()
	id := hitHostTypeChoice.At(int(spec.kind))
	label := state.hostConnectionChoiceLabel(spec.kind)
	hovered := canvas != nil && canvas.Hovered() == id
	focused := canvas != nil && canvas.FocusVisible() == id

	bg := gfx.Color{}
	textColor := pal.muted
	weight := gfx.WeightMedium
	switch {
	case active:
		bg = pal.surface
		textColor = pal.text
		weight = gfx.WeightSemibold
	case hovered:
		bg = pal.surfaceSoft
		textColor = pal.text
	}

	row := ui.Row().FillWidth().Height(hostTypeRowHeight).Shrink(0).
		PadSides(0, 8, 0, 6).Gap(8).Items(ui.Center).Radius(radius.control).Background(bg).
		HitWith(id, label, gfx.HitOptions{
			Role:     gfx.RoleButton,
			Selected: active,
			Hint:     spec.desc(state.messages.HostTypes),
		})
	if active {
		row = row.Border(1, withAlpha(pal.line, 0.95))
	}
	if focused {
		row = row.Stroke(1.5, withAlpha(pal.focus, 0.65))
	}
	row.Children(func() {
		barColor := gfx.Color{}
		if active {
			barColor = pal.accent
		}
		ui.Column().Size(3, 16).Radius(2).Background(barColor).Shrink(0)
		state.declareHostTypeIconTile(spec, 22, 13, 6)
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(weight).Color(textColor).
			LineHeight(18).Grow(1).Shrink(1).Ellipsis()
		if spec.port != "" {
			portBg := withAlpha(pal.surfaceSoft, 0.9)
			if active {
				portBg = pal.surfaceSoft
			}
			ui.Row().Height(18).PadX(5).Items(ui.Center).Radius(4).Background(portBg).Shrink(0).Children(func() {
				ui.Text(spec.port).Mono().FontSize(max(metrics.FontSizeS-1.5, 10)).Color(pal.faint).LineHeight(14)
			})
		}
	})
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
	initial := hitHostTypeChoice.At(int(current))
	if len(visible) > 0 {
		found := false
		for _, spec := range visible {
			if spec.kind == current {
				found = true
				break
			}
		}
		if !found {
			initial = hitHostTypeChoice.At(int(visible[0].kind))
		}
	}
	viewport := dialogViewport()
	bodyHeight := min(float32(480), max(viewport.Height-220, 260))
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, hostTypeDialogWidth, "", bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.hostDialogTitle(), Width: hostTypeDialogWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDialogClose, InitialFocusID: initial,
	})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().ScrollbarSize(6).
			ScrollbarIDs(hitHostTypeChooserScroll, gfx.ID{}).
			ScrollbarLabels(m.FieldConnectionType, "").Children(func() {
			ui.Column().FillWidth().PadSides(2, 8, 4, 2).Gap(10).Children(func() {
				for _, group := range hostTypeGroupOrder {
					var items []hostTypeSpec
					for _, spec := range visible {
						if spec.group == group {
							items = append(items, spec)
						}
					}
					if len(items) == 0 {
						continue
					}
					ui.Column().FillWidth().Gap(6).Children(func() {
						ui.Text(hostTypeGroupLabel(m.HostTypes, group)).
							FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).LineHeight(16)
						for index := 0; index < len(items); index += 2 {
							first := items[index]
							hasSecond := index+1 < len(items)
							ui.Row().FillWidth().Gap(8).Children(func() {
								state.declareHostTypeChooserCard(first, first.kind == current)
								if hasSecond {
									second := items[index+1]
									state.declareHostTypeChooserCard(second, second.kind == current)
								} else {
									ui.Slot().Grow(1).Basis(0)
								}
							})
						}
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		ui.Button(m.Cancel).Secondary().Hit(hitDialogCancel, m.Cancel)
	})
}

func (state *State) declareHostTypeChooserCard(spec hostTypeSpec, active bool) {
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
					ui.Text(spec.port).Mono().FontSize(max(metrics.FontSizeS-1.5, 10)).Color(pal.faint).LineHeight(14)
				}
			})
			ui.Text(desc).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(17).Ellipsis()
		})
	})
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
// name, group, tags, color and notes survive; protocol-specific fields reset
// cleanly and the form scrolls back to the top.
func (state *State) chooseHostConnection(kind hostConnectionType) {
	editor := &state.editor
	previous := editor.connectionType()
	editor.connection = kind
	editor.applyConnection(previous)
	if editor.protocol == protocolWSL {
		state.listWSLDistros()
	}
	if editor.protocol == protocolLocal && !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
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
	if slices.Contains(state.editor.connectionChoices(), kind) {
		state.chooseHostConnection(kind)
	}
	return true
}

// hostTypeKey handles arrow navigation and Enter/Space activation for focused
// connection-type items in both the split sidebar and the narrow chooser.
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
	case gfx.KeyEnter, gfx.KeySpace:
		state.chooseHostConnection(targetKind)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitDialogLabel, FocusVisible: true}
	case gfx.KeyUp, gfx.KeyLeft:
		if at == 0 {
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitHostTypeChoice.At(int(specs[at-1].kind)), FocusVisible: true}
	case gfx.KeyDown, gfx.KeyRight:
		if at+1 >= len(specs) {
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitHostTypeChoice.At(int(specs[at+1].kind)), FocusVisible: true}
	default:
		return gfx.EventResult{}
	}
}
