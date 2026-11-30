package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/muxsession"
	"motty/internal/workbench/icons"
)

var (
	hitMuxOpenList   = tree.Sub(muxPanelHits, tree.Name("open"))
	hitMuxRenameList = tree.Sub(muxPanelHits, tree.Name("rename"))
	hitMuxEndList    = tree.Sub(muxPanelHits, tree.Name("end"))
	hitMuxNew        = tree.ID(muxPanelHits, "new")
	hitMuxRefresh    = tree.ID(muxPanelHits, "refresh")
	hitMuxClose      = tree.ID(muxPanelHits, "close")
)

// muxPanelBounds is where the panel stands: at the window's edge on its side,
// inside the session manager when both are on that side.
func (state *State) muxPanelBounds() (gfx.Rect, bool) {
	frame := state.toolbarDockFrame(state.viewport, true)
	extent := state.muxPanelExtent(state.muxFrameWidth(state.viewport))
	if extent <= 0 || frame.Height <= 0 {
		return gfx.Rect{}, false
	}
	width := extent - 1
	left := state.panelOnLeft(sidePanelMux)
	hosts := state.hostsPanelExtent(frame.Width)
	if hosts > 0 && state.panelOnLeft(sidePanelHosts) != left {
		hosts = 0
	}
	x := frame.X + frame.Width - hosts - width
	if left {
		x = frame.X + hosts
	}
	return gfx.Rect{X: x, Y: frame.Y, Width: width, Height: frame.Height}, true
}

// declareMuxPanel declares the panel in the workbench page: a header with its
// actions, the program tabs, a search box and the sessions, then the divider the
// user drags to size it.
func (state *State) declareMuxPanel(c ui.C) {
	bounds, ok := state.muxPanelBounds()
	if !ok || !state.terminalPage() {
		return
	}
	session := state.muxSession()
	m, pal, panel := state.messages.Mux, state.pal, &state.mux
	offered := muxOffered(session)
	var data *muxKindData
	if offered {
		data = state.muxData(session)
	}
	left := state.panelOnLeft(sidePanelMux)
	divider := bounds.X + bounds.Width
	if !left {
		divider = bounds.X - muxPanelEdge
	}
	c.Part("mux-panel")
	ui.Column(c).Absolute().Left(bounds.X).Top(bounds.Y).Size(bounds.Width, bounds.Height).Clip().Background(pal.workspace).Children(func() {
		ui.Row(c).Height(muxPanelHeader).Shrink(0).FillWidth().PadSides(0, 6, 0, 12).Gap(2).Items(ui.Center).Children(func() {
			ui.Text(c, m.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Shrink(0)
			title := ""
			if session != nil {
				title = session.Title
			}
			ui.Text(c, title).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1).MinWidth(0).MarginSides(0, 0, 0, 6)
			usable := offered && data != nil && !data.missing
			if ui.Button(c, m.New).Icon(lucideIcons[iconPlus]).IconOnly().Ghost().Size(28, 28).Shrink(0).Hit(hitMuxNew, m.New).
				Tooltip(m.New).Disabled(!usable).Clicked() {
				c.After(func() { state.openMuxNewForm(session) })
			}
			if ui.Button(c, m.Refresh).Icon(lucideIcons[iconRefresh]).IconOnly().Ghost().Size(28, 28).Shrink(0).Hit(hitMuxRefresh, m.Refresh).
				Tooltip(m.Refresh).Disabled(!offered || data.loading).Clicked() {
				c.After(func() { state.refreshMux(session) })
			}
			if ui.Button(c, m.Close).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(28, 28).Shrink(0).Hit(hitMuxClose, m.Close).
				Tooltip(m.Close).Clicked() {
				c.After(func() {
					state.toggleMuxPanel()
					c.Canvas().RequestFocus(state.activeTerminalFocusHit())
				})
			}
		})
		previous := panel.kind
		ui.Tabs(c, &panel.kind, muxsession.Kinds[:], muxsession.Kind.Label).FillWidth().Height(32).Shrink(0).MarginSides(0, 8, 8, 8)
		if panel.kind != previous {
			panel.search.SetText("")
			panel.list.Select(-1)
			c.After(state.syncMux)
		}
		ui.Row(c).Height(36).Shrink(0).FillWidth().PadSides(0, 8, 6, 8).Items(ui.Center).Children(func() {
			input := ui.TextField(c, &panel.search, m.Search, m.Search, ui.WithID(hitMuxSearch)).
				Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(28).Grow(1).MinWidth(0)
			if panel.search.Text() != "" {
				input = input.Action(lucideIcons[iconClose], state.messages.SearchClear)
				if input.ActionClicked() {
					panel.search.SetText("")
				}
			}
		})
		state.declareMuxBody(c, session, data)
	})
	ui.Slot(c).Absolute().Left(divider).Top(bounds.Y).Size(muxPanelEdge, bounds.Height).
		HitWith(hitMuxDivider, m.Resize, gfx.HitOptions{SkipFocus: true, Cursor: gfx.PointerCursorResizeHorizontal}).
		Draw(state.drawMuxEdge)
}

// drawMuxEdge paints the line between the panel and the terminals, in the pixel
// of the divider's strip next to the panel.
func (state *State) drawMuxEdge(d *ui.DrawContext) {
	x := d.Rect.X
	if !state.panelOnLeft(sidePanelMux) {
		x += d.Rect.Width - 1
	}
	d.Canvas.Fill(gfx.Rect{X: x, Y: d.Rect.Y, Width: 1, Height: d.Rect.Height}, state.pal.line)
}

// declareMuxNotice declares what stands where the list would: why there is none.
func (state *State) declareMuxNotice(c ui.C, message string, action func()) {
	pal := state.pal
	ui.Column(c).Grow(1).FillWidth().Items(ui.Center).PadSides(28, 20, 0, 20).Gap(12).Children(func() {
		ui.Paragraph(c, message, 6).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18).FillWidth()
		if action != nil {
			if ui.Button(c, state.messages.Mux.New).Icon(lucideIcons[iconPlus]).Secondary().Height(32).Clicked() {
				c.After(action)
			}
		}
	})
}

func (state *State) declareMuxBody(c ui.C, session *Session, data *muxKindData) {
	m, panel := state.messages.Mux, &state.mux
	kind := panel.kind
	switch {
	case !muxOffered(session):
		state.declareMuxNotice(c, m.Unavailable, nil)
		return
	case data.missing:
		state.declareMuxNotice(c, fmt.Sprintf(m.NotInstalledFmt, kind.Label()), nil)
		return
	case data.err != "" && len(data.sessions) == 0:
		state.declareMuxNotice(c, data.err, nil)
		return
	case !data.loaded:
		state.declareMuxNotice(c, m.Loading, nil)
		return
	}
	rows := state.muxFilter(data.sessions)
	if len(rows) == 0 {
		if panel.search.Text() != "" {
			state.declareMuxNotice(c, state.messages.NoMatches, nil)
		} else {
			state.declareMuxNotice(c, m.Empty, func() { state.openMuxNewForm(session) })
		}
		return
	}
	sessions := data.sessions
	ui.List(c, &panel.list, len(rows), func(row ui.ListRow) {
		if row.Index >= len(rows) {
			return
		}
		state.declareMuxRow(row, session, kind, sessions[rows[row.Index]])
	}).Grow(1).Basis(0).MinHeight(0).FillWidth().PadSides(0, 4, 4, 4).Scrollbars().Label(m.Title)
	if index, submitted := panel.list.Submitted(); submitted && index >= 0 && index < len(rows) {
		entry := sessions[rows[index]]
		c.After(func() { state.openMuxSession(session, kind, entry.Name, false) })
	}
}

func (state *State) declareMuxRow(row ui.ListRow, session *Session, kind muxsession.Kind, entry muxsession.Session) {
	m, pal := state.messages.Mux, state.pal
	subtitle := state.muxSubtitle(kind, entry)
	label := entry.Name
	if subtitle != "" {
		label += ", " + subtitle
	}
	if entry.Attached {
		label += ", " + m.Attached
	}
	nameColor := pal.text
	if entry.Exited {
		nameColor = pal.muted
	}
	row.Element.Height(muxRowHeight).PadX(8).Label(label).Radius(radius.control)
	if row.Selected() {
		row.Element.Background(pal.surfaceSoft)
	}
	c := row.C
	row.Element.Children(func() {
		ui.Row(c).Fill().Items(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, icons.PanelsTopLeft).Size(16, 16).Shrink(0).Color(pal.muted)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Items(ui.Center).Gap(6).Children(func() {
					ui.Text(c, entry.Name).Weight(gfx.WeightMedium).Color(nameColor).Ellipsis().Shrink(1)
					if entry.Attached {
						ui.Slot(c).Size(7, 7).Shrink(0).Radius(3.5).Background(pal.success)
					}
				})
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis()
				}
			})
			index := row.Index
			if ui.Button(c, m.Open).Icon(lucideIcons[iconTerminal]).IconOnly().Ghost().Size(26, 26).Shrink(0).
				Hit(hitMuxOpenList.At(index), m.Open).Tooltip(m.Open).Clicked() {
				c.After(func() { state.openMuxSession(session, kind, entry.Name, false) })
			}
			if kind.CanRename(entry) {
				if ui.Button(c, m.Rename).Icon(lucideIcons[iconPencil]).IconOnly().Ghost().Size(26, 26).Shrink(0).
					Hit(hitMuxRenameList.At(index), m.Rename).Tooltip(m.Rename).Clicked() {
					c.After(func() { state.openMuxRenameForm(session, entry) })
				}
			}
			end := m.End
			if entry.Exited {
				end = m.Remove
			}
			if ui.Button(c, end).Icon(lucideIcons[iconTrash]).IconOnly().Ghost().Color(pal.danger).Size(26, 26).Shrink(0).
				Hit(hitMuxEndList.At(index), end).Tooltip(end).Clicked() {
				c.After(func() { state.askEndMuxSession(session, entry) })
			}
		})
	})
}
