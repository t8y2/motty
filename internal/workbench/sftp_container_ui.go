package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
)

const (
	containerMenuWidth        = float32(250)
	containerMenuPad          = float32(8)
	containerMenuVisibleRows  = 10
	containerMenuRowHeight    = float32(38)
	containerMenuRowGap       = float32(2)
	containerMenuStatusHeight = float32(48)
	containerMenuScrollGutter = float32(12)
)

func (w *sftpWindow) containerMenuTab() (*sftpPaneTab, int) {
	m := &w.containerMenu
	if w == nil || m.side < 0 || m.side > 1 {
		return nil, -1
	}
	tab, side := w.findTabByID(m.tabID)
	if tab == nil || tab.closed || side != m.side {
		return nil, -1
	}
	if w.visibleTabOn(m.side) != tab {
		return nil, -1
	}
	return tab, side
}

func (w *sftpWindow) closeContainerMenu() {
	if w == nil {
		return
	}
	if w.containerMenu.open || w.containerMenu.loading {
		w.containerMenu.open = false
		w.containerMenu.loading = false
		w.containerMenu.seq++
	}
	w.containerMenu.menuRect = gfx.Rect{}
	w.containerMenu.detail.dismiss()
}

func (w *sftpWindow) toggleContainerMenu(side int, tab *sftpPaneTab) {
	if w == nil || tab == nil {
		return
	}
	state := w.owner
	m := state.messages.SFTPWindow
	if !w.containerFilesSupported(tab) {
		state.showActionError(m.ContainerFiles, m.ContainerUnsupported)
		return
	}
	if !tab.connected() {
		state.showActionError(m.ContainerFiles, m.ContainerUnavailable)
		return
	}
	// The container's files are streamed through the host's own command pipe,
	// which has no sudo form, so the menu is not offered when the session
	// reaches the engine only through sudo.
	if tab.session.sudoCommands {
		state.showActionError(m.ContainerFiles, m.ContainerSudoUnsupported)
		return
	}
	if w.containerMenu.open && w.containerMenu.side == side && w.containerMenu.tabID == tab.id {
		w.closeContainerMenu()
		w.invalidate()
		return
	}
	w.closeHeaderMenu()
	w.closeSubtabMenus()
	w.closeSubtabContextMenu()
	w.setActiveSide(side)
	w.closeContainerMenu()
	w.containerMenu = sftpContainerMenu{
		seq:     w.containerMenu.seq,
		open:    true,
		side:    side,
		tabID:   tab.id,
		loading: true,
	}
	w.containerMenu.searchEditor = *text.NewEditor("")
	w.loadContainerMenu(side, tab)
}

func (w *sftpWindow) loadContainerMenu(side int, tab *sftpPaneTab) {
	state := w.owner
	m := &w.containerMenu
	m.seq++
	seq := m.seq
	m.side, m.tabID = side, tab.id
	m.loading, m.loaded, m.failed = true, false, false
	m.errorText = ""
	m.containers = nil
	m.engine = sftpContainerEngine{}
	if !w.containerFilesSupported(tab) || !tab.connected() || tab.session.conn == nil {
		m.loading = false
		m.failed = true
		m.errorText = state.messages.SFTPWindow.ContainerUnsupported
		w.invalidate()
		return
	}
	source := tab.session
	system := w.containerSystem(tab).String()
	unsupported := state.messages.SFTPWindow.ContainerUnsupported
	ctxBase := state.remoteToolsContext()
	dockerContext := state.activeDockerContext()
	go func() {
		ctx, cancel := context.WithTimeout(ctxBase, remoteTimeout)
		defer cancel()
		runner := remotetools.ForContainerTool(commandRunnerFor(&source), system, source.host.ContainerTool)
		runner = remotetools.ForContext(runner, dockerContext)
		resolved, runtime, err := remotetools.ResolveEngine(ctx, runner)
		var (
			containers []remotetools.Container
			engine     sftpContainerEngine
		)
		if err == nil {
			program, _, dockerContext, ok := remotetools.ResolvedEngine(resolved)
			if !ok {
				err = errors.New(unsupported)
			} else {
				engine = sftpContainerEngine{program: program, dockerContext: dockerContext, runtime: runtime}
				containers, err = remotetools.Containers(ctx, resolved)
			}
		}
		state.aiPost(func(state *State) {
			w.applyContainerMenuResult(seq, side, tab.id, engine, containers, err)
		})
	}()
	w.invalidate()
}

func (w *sftpWindow) applyContainerMenuResult(seq uint64, side int, tabID uint64, engine sftpContainerEngine, containers []remotetools.Container, err error) {
	if w == nil || w.closed || w.containerMenu.seq != seq {
		return
	}
	if w.containerMenu.side != side || w.containerMenu.tabID != tabID {
		return
	}
	m := &w.containerMenu
	m.loading = false
	m.loaded = true
	m.engine = engine
	if err != nil {
		m.failed = true
		m.containers = nil
		m.errorText = w.owner.containerMenuErrorText(err)
	} else {
		m.failed = false
		m.containers = containers
		m.errorText = ""
	}
	w.invalidate()
}

// clickContainerMenuPopup handles presses inside the container popover. It
// returns true for every hit that belongs to the menu so the page underneath
// does not also act on the press.
func (w *sftpWindow) clickContainerMenuPopup(id gfx.ID) bool {
	if w == nil || w.closed || !w.containerMenu.open {
		return false
	}
	m := &w.containerMenu
	if id == hitSFTPContainerRefresh {
		if tab, side := w.containerMenuTab(); tab != nil {
			m.open = true
			w.loadContainerMenu(side, tab)
		}
		return true
	}
	if id == hitSFTPContainerCard || id == hitSFTPContainerSearch || id == hitSFTPContainerDetailCard {
		return true
	}
	if _, ok := id.In(sftpWindowContainerDetails); ok {
		return true
	}
	tab, side := w.containerMenuTab()
	if tab == nil {
		w.closeContainerMenu()
		return true
	}
	if id == hitSFTPContainerHost {
		w.closeContainerMenu()
		w.switchTabContainer(tab, side, nil)
		return true
	}
	if index, ok := id.In(sftpWindowContainerRows); ok {
		if index < 0 || index >= len(m.containers) {
			return true
		}
		container := m.containers[index]
		if !container.Running() || !remotetools.ValidContainerFileID(container.ID) {
			return true
		}
		w.closeContainerMenu()
		w.switchTabContainer(tab, side, &sftpContainerTarget{
			id:     container.ID,
			name:   container.Name,
			engine: m.engine,
		})
		return true
	}
	return false
}

func containerMenuFiltered(m *sftpContainerMenu, query string) []int {
	containers := m.containers
	query = strings.ToLower(strings.TrimSpace(query))
	filtered := make([]int, 0, len(containers))
	for index, container := range containers {
		if query != "" {
			haystack := strings.ToLower(container.Name + "\n" + container.Image)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		filtered = append(filtered, index)
	}
	return filtered
}

// containerMenuDetailFields lists the labeled facts the details hover card
// shows for a container.
func (state *State) containerMenuDetailFields(container remotetools.Container) []hostDetailField {
	m := state.messages.Tools
	fields := make([]hostDetailField, 0, 8)
	add := func(label, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		fields = append(fields, hostDetailField{label: label, value: value})
	}
	name := container.Name
	if name == "" {
		name = container.ID
	}
	add(m.RemoteColName, name)
	add(m.RemoteColID, container.ID)
	add(m.RemoteColImage, container.Image)
	add(m.RemoteColState, remoteContainerStateText(container.State, m))
	add(m.RemoteColStatus, remoteContainerStatusText(container.Status, m))
	add(m.RemoteContainerPorts, container.Ports)
	add(m.RemoteContainerNetworks, container.Networks)
	if container.ComposeProject != "" {
		compose := container.ComposeProject
		if container.ComposeService != "" {
			compose += " / " + container.ComposeService
		}
		add(m.RemoteTabCompose, compose)
	}
	return fields
}

// containerMenuDetailHint formats the same fields as plain text.
func (state *State) containerMenuDetailHint(container remotetools.Container) string {
	lines := []string{state.messages.Tools.RemoteContainerDetailsTitle}
	for _, field := range state.containerMenuDetailFields(container) {
		lines = append(lines, fmt.Sprintf("%s: %s", field.label, field.value))
	}
	return strings.Join(lines, "\n")
}

func (w *sftpWindow) declareContainerMenu() {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	m := &w.containerMenu
	if !m.open {
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	if m.side < 0 || m.side > 1 {
		m.open = false
		m.menuRect = gfx.Rect{}
		return
	}
	anchor := w.ui.containerAnchor[m.side]
	if !anchor.Valid() {
		m.open = false
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	tab, side := w.containerMenuTab()
	if tab == nil || side != m.side {
		m.open = false
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	currentID := ""
	if tab.container != nil {
		currentID = tab.container.id
	}
	declareContainerMenuPopup(w.owner, m, anchor, currentID, tab.container == nil)
}

// declareContainerMenuPopup draws the container picker popover from the given
// toolbar anchor for either the SFTP window or the session file panel.
func declareContainerMenuPopup(state *State, m *sftpContainerMenu, anchor ui.Box, currentID string, hostActive bool) {
	if state == nil || m == nil {
		return
	}
	if !m.open {
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	if !anchor.Valid() {
		m.open = false
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	pal, mmsg := state.pal, state.messages.SFTPWindow
	divider := state.sftpPaneDivider()
	query := m.searchEditor.String()
	filtered := containerMenuFiltered(m, query)
	m.detail.beginPaint()
	spec := ui.PopoverSpec{
		Side:                components.PopoverBottom,
		Align:               ui.End,
		Offset:              4,
		Width:               containerMenuWidth,
		Padding:             containerMenuPad,
		Margin:              8,
		ConsumeOutsidePress: true,
	}
	if ui.Popover(anchor, &m.open, spec, func() {
		ui.Column().FillWidth().Gap(8).
			HitWith(hitSFTPContainerCard, mmsg.ContainerFiles, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
			DrawOver(func(d *ui.DrawContext) {
				m.menuRect = gfx.Rect{
					X:      d.Rect.X - containerMenuPad,
					Y:      d.Rect.Y - containerMenuPad,
					Width:  d.Rect.Width + 2*containerMenuPad,
					Height: d.Rect.Height + 2*containerMenuPad,
				}
			}).Children(func() {
			if !m.searchBound {
				m.searchField.Bind(&m.searchEditor)
				m.searchBound = true
			}
			refreshHovered := ui.Canvas().Hovered() == hitSFTPContainerRefresh && !m.loading
			refreshFill := gfx.Color{}
			refreshFg := pal.muted
			if refreshHovered {
				refreshFill = pal.tabHover
				refreshFg = pal.text
			} else if m.loading {
				refreshFg = pal.faint
			}
			ui.Row().FillWidth().Height(32).Gap(8).Items(ui.Center).Children(func() {
				ui.TextField(&m.searchField, mmsg.ContainerMenuSearchPlaceholder, mmsg.ContainerMenuSearchPlaceholder, ui.WithID(hitSFTPContainerSearch)).
					Icon(lucideIcons[iconSearch]).Height(32).Grow(1)
				ui.Row().Size(32, 32).Shrink(0).Center().Radius(radius.item).Background(refreshFill).Border(1, divider).
					HitWith(hitSFTPContainerRefresh, state.messages.SFTPRefresh, gfx.HitOptions{Role: gfx.RoleButton, Disabled: m.loading, Hint: state.messages.SFTPRefresh}).
					Children(func() {
						ui.Icon(lucideIcons[iconRefresh]).Size(14, 14).Color(refreshFg)
					})
			})

			// Host filesystem entry.
			hostHovered := ui.Canvas().Hovered() == hitSFTPContainerHost
			hostFill := pal.tab
			hostFg := pal.muted
			if hostActive {
				hostFill, hostFg = pal.tabActive, pal.text
			} else if hostHovered {
				hostFill, hostFg = pal.tabHover, pal.text
			}
			ui.Row().FillWidth().Height(32).PadSides(0, 8, 0, 8).Gap(8).Items(ui.Center).
				Radius(radius.item).Background(hostFill).
				HitWith(hitSFTPContainerHost, mmsg.ContainerHostFiles, gfx.HitOptions{Role: gfx.RoleButton, Selected: hostActive}).
				Children(func() {
					ui.Icon(lucideIcons[iconFolderOpen]).Size(15, 15).Shrink(0).Color(hostFg)
					ui.Text(mmsg.ContainerHostFiles).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(hostFg).Ellipsis().Grow(1)
				})

			ui.Divider().Height(1).FillWidth().Background(divider)

			switch {
			case m.loading:
				containerMenuStatus(mmsg.ContainerMenuLoading, pal.muted)
			case m.failed:
				containerMenuStatus(m.errorText, pal.danger)
			case len(m.containers) == 0:
				containerMenuStatus(mmsg.ContainerMenuEmpty, pal.muted)
			case len(filtered) == 0:
				containerMenuStatus(mmsg.ContainerMenuNoMatch, pal.muted)
			default:
				rowCount := min(len(filtered), containerMenuVisibleRows)
				listHeight := float32(rowCount)*containerMenuRowHeight + float32(max(rowCount-1, 0))*containerMenuRowGap
				scroll := ui.Scroll().FillWidth().Height(listHeight).Clip().ScrollbarSize(8)
				if len(filtered) > containerMenuVisibleRows {
					scroll = scroll.AlwaysScrollbars()
				} else {
					scroll = scroll.Scrollbars()
				}
				scroll.Children(func() {
					column := ui.Column().FillWidth().Gap(containerMenuRowGap)
					if len(filtered) > containerMenuVisibleRows {
						column = column.PadSides(0, containerMenuScrollGutter, 0, 0)
					}
					column.Children(func() {
						for _, index := range filtered {
							if index < 0 || index >= len(m.containers) {
								continue
							}
							container := m.containers[index]
							rowID := sftpWindowContainerRows.At(index)
							detailID := sftpWindowContainerDetails.At(index)
							hovered := ui.Canvas().Hovered()
							if disabledID := ui.Canvas().HoveredDisabled(); !disabledID.IsZero() {
								hovered = disabledID
							}
							rowHovered := hovered == rowID || hovered == detailID
							detailHovered := hovered == detailID
							selected := currentID != "" && currentID == container.ID
							running := container.Running() && remotetools.ValidContainerFileID(container.ID)
							label := container.Name
							if label == "" {
								label = container.ID
							}
							sub := container.Status
							if sub == "" {
								sub = container.State
							}
							fg := pal.text
							subFg := pal.muted
							if !container.Running() {
								fg = pal.faint
								subFg = pal.faint
							}
							fill := pal.tab
							switch {
							case selected:
								fill, fg = pal.tabActive, pal.text
								if !container.Running() {
									fg = pal.muted
								}
							case rowHovered && running:
								fill, fg = pal.tabHover, pal.text
							}
							detailFill := gfx.Color{}
							detailFg := pal.muted
							if !container.Running() {
								detailFg = pal.faint
							}
							if detailHovered {
								detailFill = pal.tabHover
								detailFg = pal.text
							}
							var detailBox ui.Box
							ui.Row().FillWidth().Height(containerMenuRowHeight).PadSides(0, 8, 0, 6).Gap(8).Items(ui.Center).
								Radius(radius.item).Background(fill).
								HitWith(rowID, label, gfx.HitOptions{Role: gfx.RoleButton, Disabled: !running, Selected: selected}).
								Children(func() {
									ui.Icon(lucideIcons[iconDocker]).Size(16, 16).Shrink(0).Color(fg)
									ui.Column().Grow(1).Shrink(1).Gap(1).Children(func() {
										ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg).LineHeight(16).Ellipsis()
										if sub != "" {
											ui.Text(sub).FontSize(max(metrics.FontSizeS-1, 9)).Color(subFg).LineHeight(14).Ellipsis()
										}
									})
									detailBox = ui.Row().Size(22, 22).Shrink(0).Center().Radius(radius.item).Background(detailFill).
										HitWith(detailID, state.messages.Tools.RemoteContainerDetailsTitle, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true}).
										DrawOver(func(d *ui.DrawContext) {
											if detailHovered || m.detail.containerID == container.ID {
												m.detail.iconRect = d.Rect
											}
										}).
										Children(func() {
											ui.Icon(lucideIcons[iconInfo]).Size(14, 14).Color(detailFg)
										})
								})
							if detailHovered && detailBox.Valid() {
								m.detail.hoverID = container.ID
								m.detail.hoverTarget = detailID
								m.detail.hoverBox = detailBox
							}
							if m.detail.containerID == container.ID && detailBox.Valid() {
								m.detail.currentID = container.ID
								m.detail.currentBox = detailBox
							}
						}
					})
				})
			}
		})
	}) {
		m.open = false
		m.loading = false
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
	}
	if m.open {
		declareContainerDetailPreview(state, m)
	}
}

func containerMenuStatus(label string, color gfx.Color) {
	ui.Column().FillWidth().Height(containerMenuStatusHeight).Pad(8).Center().Children(func() {
		ui.Wrap(label).FillWidth().FontSize(metrics.FontSizeS).Color(color).LineHeight(16).TextCenter()
	})
}
