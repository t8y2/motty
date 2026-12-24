package workbench

import (
	"github.com/vivaui/viva/ui"

	"motty/internal/desktop"
)

// The quality menu of a remote desktop's bar: the same choices as the host
// editor's Quality and bandwidth section, for the session that is open. They
// are saved with the host, so the next connection starts the same way. A VNC
// session takes them at once; RDP fixes them in its handshake, so a change asks
// to connect again, as the tab's menu does.

// setDesktopQuality changes the quality choices of a session's host, saves them
// and gives them to the session: VNC applies them to the running connection,
// anything else asks to reconnect. The resolution menu changes a host the same
// way.
func (state *State) setDesktopQuality(session *Session, change func(*Host)) {
	host := session.host
	change(&host)
	if host.ColorDepth == session.host.ColorDepth && host.PreferredEncoding == session.host.PreferredEncoding &&
		host.desktopEffects() == session.host.desktopEffects() &&
		host.DesktopWidth == session.host.DesktopWidth && host.DesktopHeight == session.host.DesktopHeight &&
		host.DesktopScale == session.host.DesktopScale {
		return
	}
	if index := state.hostIndex(session.HostID); index >= 0 {
		state.replaceHost(index, state.hosts[index], hostWithQuality(state.hosts[index], host))
		state.save()
	} else {
		session.host = host
	}
	// The web transport implements QualityAdjuster for VNC, including when
	// it carries an RDP session. RDP must always renegotiate on reconnect.
	if host.Protocol == protocolVNC && session.desk != nil {
		if adjuster, ok := session.desk.session.(desktop.QualityAdjuster); ok {
			if err := adjuster.SetQuality(session.host.ColorDepth, session.host.PreferredEncoding); err != nil {
				state.showActionFailure(state.messages.Desktop.Quality, err, err.Error())
			} else {
				session.reusePolicy.colorDepth = session.host.ColorDepth
				session.reusePolicy.desktopEncoding = session.host.PreferredEncoding
			}
			return
		}
	}
	if state.canReconnectLive(session) {
		state.askSessionLink(session, false)
	}
}

// hostWithQuality is saved with the quality choices of chosen: nothing else of
// the saved host is taken from the session's copy.
func hostWithQuality(saved, chosen Host) Host {
	saved.ColorDepth, saved.PreferredEncoding, saved.Effects = chosen.ColorDepth, chosen.PreferredEncoding, chosen.Effects
	saved.DesktopWidth, saved.DesktopHeight, saved.DesktopScale = chosen.DesktopWidth, chosen.DesktopHeight, chosen.DesktopScale
	return saved
}

// declareDesktopQualityMenu declares the menu under the bar's quality button.
func (state *State) declareDesktopQualityMenu(session *Session, view *desktopView, anchor ui.Box) {
	if !view.qualityMenu {
		return
	}
	m := state.messages.Desktop
	host := session.host
	rdp := host.Protocol == protocolRDP
	depths, currentDepth := colorDepthSelection(rdp, host.ColorDepth, host.PreferredEncoding)
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &view.qualityMenu, func(menu *ui.MenuItems) {
		menu.WidthRange(240, 240)
		if rdp {
			menu.Label(m.QualityReconnectNote)
		}
		menu.Label(m.ColorDepthField)
		for _, depth := range depths {
			if menu.Item(state.colorDepthLabel(depth)).Chosen(currentDepth == depth).Clicked() {
				ui.After(func() {
					state.setDesktopQuality(session, func(host *Host) {
						depth.apply(rdp, &host.ColorDepth, &host.PreferredEncoding)
					})
				})
			}
		}
		if rdp {
			// A fixed resolution is at 100% whatever the host chose.
			_, fixed := host.fixedDesktopSize()
			menu.Separator()
			menu.Label(m.RemoteScaleField)
			for _, scale := range desktopScaleChoices {
				current := host.DesktopScale.resolved()
				if fixed {
					current = desktopScaleStandard
				}
				if menu.Item(state.desktopScaleLabel(scale)).Chosen(current == scale).Disabled(fixed).Clicked() {
					ui.After(func() { state.setDesktopQuality(session, func(host *Host) { host.DesktopScale = scale.stored() }) })
				}
			}
		}
		menu.Separator()
		if !rdp {
			menu.Label(m.EncodingPreferenceField)
			for _, encoding := range vncEncodings {
				if menu.Item(state.desktopEncodingLabel(encoding)).Chosen(host.PreferredEncoding == encoding).Clicked() {
					ui.After(func() { state.setDesktopQuality(session, func(host *Host) { host.PreferredEncoding = encoding }) })
				}
			}
			return
		}
		menu.Label(m.QualityHeading)
		effects := host.desktopEffects()
		for index, effect := range effectChoices(m, &effects) {
			if menu.Item(effect.label).Checked(*effect.setting).Clicked() {
				ui.After(func() {
					state.setDesktopQuality(session, func(host *Host) {
						next := host.desktopEffects()
						flipped := effectChoices(m, &next)[index].setting
						*flipped = !*flipped
						if next == desktop.DefaultEffects() {
							host.Effects = nil
						} else {
							host.Effects = &next
						}
					})
				})
			}
		}
	})
}
