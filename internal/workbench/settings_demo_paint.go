package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
)

// The demos' scenes. Each plays one moment with the setting's value now:
// what is typed, pressed or received first, then what Motty does about it.

// settingsDemoChord is how a shortcut reads in a demo: its keys as bound
// now, an arrow as the arrow printed on its key, and the words for "no key"
// when it has none.
func (state *State) settingsDemoChord(action shortcutAction) string {
	chord := state.shortcuts.chords.Chord(action)
	if action == shortcutPaste {
		chord = state.terminalPasteChord()
	}
	if !chord.Valid() {
		return state.messages.SettingsDemos.NoKey
	}
	if chord.Modifiers == 0 && chord.Char == 0 {
		switch chord.Key {
		case gfx.KeyRight:
			return "→"
		case gfx.KeyLeft:
			return "←"
		}
	}
	return chordLabel(chord)
}

// settingsDemoModifier is the modifier a link click is held with.
func settingsDemoModifier() string { return modifierKeycap(primaryModifier) }

// settingsDemoCaption is the line under a demo's scene, for the value now.
func (state *State) settingsDemoCaption(demo settingsDemo) string {
	m := &state.messages.SettingsDemos
	pick := func(on bool, yes, no string) string {
		if on {
			return yes
		}
		return no
	}
	switch demo {
	case settingsDemoOutputAlerts:
		return pick(state.backgroundOutputAlerts, m.OutputAlertsOn, m.OutputAlertsOff)
	case settingsDemoLigatures:
		return pick(!state.terminalLigaturesOff, m.LigaturesOn, m.LigaturesOff)
	case settingsDemoClickMove:
		return pick(!state.terminalInputClickOff, m.ClickMoveOn, m.ClickMoveOff)
	case settingsDemoRightPaste:
		return pick(state.terminalRightClickPaste, m.RightPasteOn, m.RightPasteOff)
	case settingsDemoMiddlePaste:
		switch state.terminalMiddleClickAction() {
		case terminalMiddleClickMenu:
			return m.MiddleMenu
		case terminalMiddleClickOff:
			return m.MiddleOff
		default:
			return m.MiddlePaste
		}
	case settingsDemoLinkClick:
		return pick(state.terminalLinkPlainClick, m.LinkOn, fmt.Sprintf(m.LinkOffFmt, settingsDemoModifier()))
	case settingsDemoCopyOnSelect:
		return pick(state.terminalCopyOnSelect, m.CopyOn, fmt.Sprintf(m.CopyOffFmt, state.settingsDemoChord(shortcutCopy)))
	case settingsDemoClipboard:
		switch state.terminalClipboard {
		case terminalClipboardAllow:
			return m.ClipboardAllow
		case terminalClipboardBlock:
			return m.ClipboardBlock
		}
		return m.ClipboardAsk
	case settingsDemoPasteConfirm:
		return pick(!state.pasteConfirmOff, m.PasteConfirmOn, m.PasteConfirmOff)
	case settingsDemoPasteImage:
		return pick(!state.pasteImageOff, m.PasteImageOn, m.PasteImageOff)
	case settingsDemoCompletion:
		switch state.completionMode() {
		case completionInline:
			return fmt.Sprintf(m.CompletionInlineFmt, state.settingsDemoChord(shortcutAcceptSuggestion))
		case completionList:
			return m.CompletionList
		}
		return fmt.Sprintf(m.CompletionShortcutFmt, state.settingsDemoChord(shortcutCompletion))
	case settingsDemoTabCycle:
		return pick(state.history.tabCycle, m.TabCycleOn, m.TabCycleOff)
	case settingsDemoPasswordHint:
		return pick(!state.passwordHintOff, m.PasswordHintOn, m.PasswordHintOff)
	case settingsDemoShare:
		return pick(state.shareConnections != shareConnectionsOff, m.ShareOn, m.ShareOff)
	case settingsDemoFollow:
		return pick(!state.sftpFollowOff, m.FollowOn, m.FollowOff)
	case settingsDemoTerminalFollow:
		return pick(state.sftpTerminalFollow, m.TerminalFollowOn, m.TerminalFollowOff)
	case settingsDemoCloseOnEnd:
		switch state.closeOnEnd {
		case closeOnEndAlways:
			return m.CloseAlways
		case closeOnEndClean:
			return m.CloseClean
		}
		return m.CloseKeep
	case settingsDemoRestore:
		switch state.restoreConnect {
		case restoreConnectActive:
			return m.RestoreActive
		case restoreConnectAll:
			return m.RestoreAll
		}
		return m.RestoreOff
	case settingsDemoReconnect:
		switch state.connectionReconnect {
		case reconnectThree:
			return m.ReconnectThree
		case reconnectForever:
			return m.ReconnectAll
		}
		return m.ReconnectOff
	}
	return ""
}

// paintSettingsDemo draws a demo's scene at its moment.
func (state *State) paintSettingsDemo(demo settingsDemo, s *demoScene) {
	switch demo {
	case settingsDemoOutputAlerts:
		state.demoOutputAlerts(s)
	case settingsDemoLigatures:
		state.demoLigatures(s)
	case settingsDemoClickMove:
		state.demoClickMove(s)
	case settingsDemoRightPaste:
		state.demoRightPaste(s)
	case settingsDemoMiddlePaste:
		state.demoMiddlePaste(s)
	case settingsDemoLinkClick:
		state.demoLinkClick(s)
	case settingsDemoCopyOnSelect:
		state.demoCopyOnSelect(s)
	case settingsDemoClipboard:
		state.demoClipboard(s)
	case settingsDemoPasteConfirm:
		state.demoPasteConfirm(s)
	case settingsDemoPasteImage:
		state.demoPasteImage(s)
	case settingsDemoCompletion:
		state.demoCompletion(s)
	case settingsDemoTabCycle:
		state.demoTabCycle(s)
	case settingsDemoPasswordHint:
		state.demoPasswordHint(s)
	case settingsDemoShare:
		state.demoShare(s)
	case settingsDemoFollow:
		state.demoFollow(s, false)
	case settingsDemoTerminalFollow:
		state.demoFollow(s, true)
	case settingsDemoCloseOnEnd:
		state.demoCloseOnEnd(s)
	case settingsDemoRestore:
		state.demoRestore(s)
	case settingsDemoReconnect:
		state.demoReconnect(s)
	}
}

// demoTab draws a tab of Motty's strip at scene coordinates: its name in
// the color an output alert gives it, and a ring when it is the tab in front.
func (s *demoScene) demoTab(x, y float32, name string, ink gfx.Color, front float32) float32 {
	pal := s.state.pal
	width := s.canvas.TextWidthWeight(name, metrics.FontSizeS, gfx.WeightMedium) + 20
	box := gfx.Rect{X: s.rect.X + x, Y: s.rect.Y + y, Width: width, Height: 20}
	s.canvas.Rounded(box, 6, pal.surface)
	if front > 0 {
		s.canvas.RoundedOutline(box, 6, 1.5, withAlpha(pal.text, front))
	}
	s.canvas.LabelCenter(name, box, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: ink})
	return x + width + 5
}

// demoOutputAlerts is the tab strip with two tabs at work behind the one in
// front: as the terminal's own alerts do, a tab's title turns blue while it
// prints, green once it has gone quiet, and yellow when a command failed,
// until the tab is looked at.
func (state *State) demoOutputAlerts(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.panel()
	on := state.backgroundOutputAlerts
	blue := gfx.RGB24(0x75b8ff)
	if !pal.dark {
		blue = gfx.RGB24(0x2465a8)
	}
	prodInk, buildInk := pal.text, pal.text
	opened := s.ramp(0.79, 0.82)
	if on {
		switch {
		case s.t >= 0.14 && s.t < 0.44:
			prodInk = blue
		case s.t >= 0.44 && s.t < 0.80:
			prodInk = pal.success
		}
		if s.t >= 0.54 {
			buildInk = pal.warning
		}
	}
	x := s.demoTab(8, 8, "prod", prodInk, opened)
	x = s.demoTab(x, 8, "build", buildInk, 0)
	s.demoTab(x, 8, "logs", pal.text, 1-opened)
	screen := gfx.Rect{X: s.rect.X + 8, Y: s.rect.Y + 34, Width: s.rect.Width - 16, Height: 52}
	s.canvas.Rounded(screen, 6, s.bg)
	style := gfx.TextStyle{Size: 10.5, Mono: true, MonoFace: s.font}
	line := func(n int, value string, color gfx.Color, alpha float32) {
		if alpha <= 0 {
			return
		}
		style.Color = withAlpha(color, color.Alpha*alpha)
		if demoProse(value) {
			style = gfx.TextStyle{Size: 10.5, Color: style.Color}
		}
		s.canvas.Label(value, gfx.Rect{X: screen.X + 8, Y: screen.Y + 4 + float32(n)*15, Width: screen.Width - 16, Height: 15}, style)
		style = gfx.TextStyle{Size: 10.5, Mono: true, MonoFace: s.font}
	}
	logs := 1 - opened
	line(0, m.OutputWatching, s.dim, logs)
	line(1, "12:01 GET /api 200", s.fg, logs)
	line(2, "12:01 GET /api 200", s.fg, logs)
	line(0, "$ ./deploy.sh", s.fg, opened)
	line(1, m.OutputDeployed, s.green, opened)
	step, ink := "", pal.text
	switch {
	case !on && s.t >= 0.18:
		step = m.OutputNot
	case !on:
	case s.t >= 0.14 && s.t < 0.44:
		step, ink = m.OutputRunning, blue
	case s.t >= 0.44 && s.t < 0.54:
		step, ink = m.OutputDone, pal.success
	case s.t >= 0.54 && s.t < 0.80:
		step, ink = m.OutputFailed, pal.warning
	}
	s.words(8, 92, step, ink, 1, gfx.WeightMedium)
}

// demoLigatures is code typed as it is, then shaped as the terminal shapes
// it: with ligatures on, the font's own joined signs where it has them, as
// in the terminal; with them off, one character a cell.
func (state *State) demoLigatures(s *demoScene) {
	m := &state.messages.SettingsDemos
	s.terminal()
	on := s.ligatures
	col := s.prompt(0)
	// What is being typed is never joined: the change is what the setting does.
	s.ligatures = false
	s.text(0, col, s.typed("a != b", false), s.fg, 1)
	s.ligatures = on
	shown := s.fx()
	for n, line := range []string{"a != b  => ok", "x -> y  <= 10"} {
		s.text(n+1, 0, line, s.yellow, shown)
	}
	note := m.LigaturesNoteOff
	if on {
		note = m.LigaturesNoteOn
	}
	s.text(3, 0, note, s.dim, s.fx2())
}

func (state *State) demoClickMove(s *demoScene) {
	s.terminal()
	col := s.prompt(0)
	end := s.text(0, col, "git commit -m 'fix tpyo'", s.fg, 1)
	target := col + 20
	if !state.terminalInputClickOff {
		s.cursor(0, end, s.gone())
		s.cursor(0, target, s.fx())
	} else {
		s.cursor(0, end, 1)
	}
	s.pointerAt(150, 90, 0, target+0.5)
}

func (state *State) demoRightPaste(s *demoScene) {
	m := &state.messages
	s.terminal()
	col := s.prompt(0)
	at := col
	if state.terminalRightClickPaste {
		at = s.text(0, col, s.typed("kubectl get pods", true), s.fg, 1)
	}
	s.cursor(0, at, 1)
	x, y := s.at(0, col+2)
	s.pointer(170, 90, x-s.rect.X, y-s.rect.Y+demoLine/2)
	if !state.terminalRightClickPaste {
		s.menu(x-s.rect.X+6, y-s.rect.Y+demoLine, 96, demoMenu{rows: []string{m.MenuCopy, m.MenuPaste, m.MenuSelectAll}, chosen: 1}, s.fx())
	}
}

func (state *State) demoMiddlePaste(s *demoScene) {
	m := &state.messages
	s.terminal()
	col := s.prompt(0)
	at := col
	if state.terminalMiddleClickAction() == terminalMiddleClickPaste {
		at = s.text(0, col, s.typed("kubectl get pods", true), s.fg, 1)
	}
	s.cursor(0, at, 1)
	x, y := s.at(0, col+2)
	s.pointer(170, 90, x-s.rect.X, y-s.rect.Y+demoLine/2)
	if state.terminalMiddleClickAction() == terminalMiddleClickMenu {
		s.menu(x-s.rect.X+6, y-s.rect.Y+demoLine, 96, demoMenu{rows: []string{m.MenuCopy, m.MenuPaste, m.MenuSelectAll}, chosen: 1}, s.fx())
	}
}

func (state *State) demoLinkClick(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.terminal()
	col := s.text(0, 0, m.LinkDocs+" ", s.fg, 1)
	link := "https://motty.page/docs"
	if !state.terminalLinkPlainClick {
		s.selection(0, col, 7)
	}
	s.text(0, col, link, s.blue, 1)
	x, y := s.at(0, col)
	s.canvas.Fill(gfx.Rect{X: x, Y: y + demoLine - 4, Width: float32(len(link)) * s.cell, Height: 1}, s.blue)
	prompt := s.prompt(1)
	s.cursor(1, prompt, 1)
	s.pointerAt(170, 100, 0, col+4)
	if state.terminalLinkPlainClick {
		s.pill(m.LinkOpened, pal.success, s.fx(), true)
		return
	}
	s.pill(fmt.Sprintf(state.messages.SettingsDemos.LinkOffFmt, settingsDemoModifier()), pal.text, s.fx(), true)
}

func (state *State) demoCopyOnSelect(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.terminal()
	s.selection(0, 0, 21)
	s.text(0, 0, "prod.example.com:2222", s.fg, 1)
	col := s.prompt(1)
	s.cursor(1, col, 1)
	x, y := s.at(0, 21)
	s.pointer(demoPadX, demoPadY+demoLine/2, x-s.rect.X, y-s.rect.Y+demoLine/2)
	if state.terminalCopyOnSelect {
		s.pill(m.Copied, pal.success, s.fx2(), true)
		return
	}
	s.pill(fmt.Sprintf(m.CopyOffFmt, state.settingsDemoChord(shortcutCopy)), pal.text, s.fx2(), true)
}

func (state *State) demoClipboard(s *demoScene) {
	m := &state.messages
	d := m.SettingsDemos
	pal := state.pal
	s.terminal()
	s.text(0, 0, d.ClipboardVim, s.dim, 1)
	s.text(1, 0, d.ClipboardRequest, s.dim, s.ramp(0.2, 0.26))
	switch state.terminalClipboard {
	case terminalClipboardAllow:
		s.pill(d.ClipboardUpdated, pal.success, s.fx(), true)
	case terminalClipboardBlock:
		s.pill(d.ClipboardBlocked, pal.danger, s.fx(), true)
	default:
		s.menu(12, 50, 0, demoMenu{
			title: fmt.Sprintf(d.ClipboardAskFmt, "prod"),
			rows:  []string{m.ClipboardAllowOnce, m.ClipboardAlwaysAllow, d.ClipboardDeny}, inline: true,
		}, s.fx())
	}
}

func (state *State) demoPasteConfirm(s *demoScene) {
	m := &state.messages
	s.terminal()
	lines := []string{"rm -rf build/", "make", "make install"}
	if state.pasteConfirmOff {
		for n, line := range lines {
			col := s.prompt(n)
			alpha := []float32{1, s.fx(), s.fx2()}[n]
			if n == 0 {
				line = s.typed(line, false)
			}
			s.text(n, col, line, s.fg, alpha)
		}
		return
	}
	col := s.prompt(0)
	s.cursor(0, col, 1)
	s.menu(12, 32, 0, demoMenu{
		title:  fmt.Sprintf(m.SettingsDemos.PasteLinesFmt, len(lines)),
		detail: lines[0] + " · " + lines[1] + " · " + lines[2],
		rows:   []string{m.PasteReview.Whole, m.PasteReview.Lines, m.Cancel}, inline: true,
	}, s.fx())
}

func (state *State) demoPasteImage(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.terminal()
	width := s.canvas.TextWidth(m.ImageClipboard, metrics.FontSizeS) + 16
	s.chip(gfx.Rect{X: s.rect.X + 10, Y: s.rect.Y + 8, Width: width, Height: 22}, m.ImageClipboard, pal.text, 1, pal.surface)
	col := s.prompt(2)
	key := state.settingsDemoChord(shortcutPaste)
	if !state.pasteImageOff {
		col = s.text(2, col, s.typed("~/.cache/motty/paste/0912.png", true), s.fg, 1)
		s.cursor(2, col, 1)
		s.pill(key, pal.text, s.fx(), true)
		return
	}
	s.cursor(2, col, 1)
	s.pill(key, pal.text, s.fx(), false)
	s.words(demoPadX, s.rect.Height-24, fmt.Sprintf(m.ImageNothingFmt, key), s.dim, s.fx2(), gfx.WeightRegular)
}

func (state *State) demoCompletion(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.terminal()
	col := s.text(0, s.prompt(0), "git ch", s.fg, 1)
	s.cursor(0, col, 1)
	x, y := s.at(1, col)
	switch state.completionMode() {
	case completionInline:
		s.text(0, col+1, "eckout main", s.dim, s.fx())
		key := state.settingsDemoChord(shortcutAcceptSuggestion)
		after := s.text(3, 0, key+" ", s.fg, s.fx2())
		s.text(3, after, m.CompletionAccept, s.dim, s.fx2())
	case completionList:
		s.menu(x-s.rect.X, y-s.rect.Y, 120, demoMenu{rows: []string{"checkout", "cherry-pick", "checkout -b"}}, s.fx())
	default:
		s.text(2, 0, m.CompletionQuiet, s.dim, 1-s.fx())
		s.pill(state.settingsDemoChord(shortcutCompletion), pal.text, s.fx(), false)
		s.menu(x-s.rect.X, y-s.rect.Y, 120, demoMenu{rows: []string{"checkout", "cherry-pick"}}, s.fx2())
	}
}

func (state *State) demoTabCycle(s *demoScene) {
	pal := state.pal
	s.terminal()
	col := s.text(0, s.prompt(0), "git ch", s.fg, 1)
	s.cursor(0, col, 1)
	s.pill("Tab", pal.text, s.fx(), false)
	if !state.history.tabCycle {
		s.text(1, 0, "checkout  cherry  cherry-pick", s.dim, s.fx2())
		return
	}
	x, y := s.at(1, col)
	chosen := 0
	if s.fx() > 0.5 {
		chosen = 1
	}
	s.menu(x-s.rect.X, y-s.rect.Y, 120, demoMenu{rows: []string{"checkout", "cherry-pick", "cherry"}, chosen: chosen}, 1)
}

func (state *State) demoPasswordHint(s *demoScene) {
	m := &state.messages
	s.terminal()
	s.text(0, s.prompt(0), "sudo systemctl restart nginx", s.fg, 1)
	col := s.text(1, 0, m.SettingsDemos.PasswordPrompt+" ", s.fg, 1)
	s.cursor(1, col, 1)
	if state.passwordHintOff {
		s.text(3, 0, m.SettingsDemos.PasswordNone, s.dim, s.fx())
		return
	}
	s.menu(12, 44, 0, demoMenu{
		title: m.SettingsVault, rows: []string{"deploy @ prod   ••••••••"},
	}, s.fx())
}

func (state *State) demoShare(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.panel()
	split := func(y float32, n int, alpha float32) {
		if alpha <= 0 {
			return
		}
		box := gfx.Rect{X: s.rect.X + 10, Y: s.rect.Y + y, Width: 74, Height: 30}
		s.canvas.Rounded(box, 5, withAlpha(s.bg, alpha))
		s.canvas.Label(fmt.Sprintf(m.ShareSplitFmt, n), gfx.Rect{X: box.X + 8, Y: box.Y + 7, Width: 64, Height: 16}, gfx.TextStyle{Size: metrics.FontSizeS, Color: withAlpha(s.fg, alpha)})
	}
	split(8, 1, 1)
	split(52, 2, s.ramp(0.38, 0.42))
	host := gfx.Rect{X: s.rect.X + s.rect.Width - 80, Y: s.rect.Y + 28, Width: 70, Height: 30}
	s.canvas.RoundedBorder(host, 6, 1, pal.line, pal.surface)
	s.canvas.LabelCenter("prod", host, gfx.TextStyle{Size: metrics.FontSizeS, Color: pal.text})
	left, mid := float32(84), s.rect.Width/2
	hostX := host.X - s.rect.X
	s.polyline([]gfx.Point{{X: left, Y: 23}, {X: mid, Y: 23}, {X: mid, Y: 43}, {X: hostX, Y: 43}}, s.ramp(0.05, 0.30), pal.success, 2, false)
	if state.shareConnections != shareConnectionsOff {
		s.polyline([]gfx.Point{{X: left, Y: 67}, {X: mid, Y: 67}, {X: mid, Y: 43}}, s.ramp(0.44, 0.52), pal.success, 2, false)
		s.words(96, 92, m.ShareReuse, pal.success, s.ramp(0.46, 0.52), gfx.WeightMedium)
		return
	}
	s.polyline([]gfx.Point{{X: left, Y: 67}, {X: hostX, Y: 53}}, s.ramp(0.44, 0.85), pal.muted, 2, true)
	s.words(96, 92, m.ShareLogin, pal.muted, s.ramp(0.46, 0.52), gfx.WeightRegular)
}

// demoFollow is the terminal beside the file panel: the terminal changes
// directory and the panel follows, or the reader opens a folder in the panel
// and the terminal follows.
func (state *State) demoFollow(s *demoScene, fromPanel bool) {
	pal := state.pal
	s.panel()
	term := gfx.Rect{X: s.rect.X + 8, Y: s.rect.Y + 8, Width: 150, Height: s.rect.Height - 16}
	s.canvas.Rounded(term, 6, s.bg)
	files := gfx.Rect{X: term.X + term.Width + 8, Y: term.Y, Width: s.rect.X + s.rect.Width - term.X - term.Width - 16, Height: term.Height}
	s.canvas.Rounded(files, 6, pal.surface)
	mono := gfx.TextStyle{Size: 11, Mono: true, MonoFace: s.font}
	termLine := func(value string, color gfx.Color) {
		mono.Color = color
		s.canvas.Label(value, gfx.Rect{X: term.X + 8, Y: term.Y + 6, Width: term.Width - 16, Height: 18}, mono)
	}
	path := func(value string, alpha float32) {
		if alpha <= 0 {
			return
		}
		box := gfx.Rect{X: files.X + 6, Y: files.Y + 6, Width: files.Width - 12, Height: 18}
		s.canvas.Rounded(box, 4, withAlpha(pal.surfaceSoft, alpha))
		mono.Color = withAlpha(pal.muted, alpha)
		s.canvas.Label(value, gfx.Rect{X: box.X + 6, Y: box.Y + 1, Width: box.Width - 12, Height: 16}, mono)
	}
	entry := func(n int, value string, alpha float32, chosen bool) {
		if alpha <= 0 {
			return
		}
		box := gfx.Rect{X: files.X + 6, Y: files.Y + 28 + float32(n)*18, Width: files.Width - 12, Height: 18}
		if chosen {
			s.canvas.Rounded(box, 3, withAlpha(pal.accentSoft, alpha))
		}
		s.canvas.Label(value, gfx.Rect{X: box.X + 4, Y: box.Y + 1, Width: box.Width - 8, Height: 16}, gfx.TextStyle{Size: metrics.FontSizeS, Color: withAlpha(pal.text, alpha)})
	}
	if !fromPanel {
		termLine("$ "+s.typed("cd /var/log", false), s.fg)
		if state.sftpFollowOff {
			path("~", 1)
			entry(0, "app/", 1, false)
			entry(1, ".bashrc", 1, false)
			return
		}
		path("~", s.gone())
		path("/var/log", s.fx())
		entry(0, "app/", s.gone(), false)
		entry(1, ".bashrc", s.gone(), false)
		entry(0, "nginx/", s.fx(), false)
		entry(1, "syslog", s.fx(), false)
		return
	}
	command := "$ "
	if state.sftpTerminalFollow {
		command += s.typed("cd /etc/nginx", true)
	}
	termLine(command, s.fg)
	path("/etc", 1)
	entry(0, "nginx/", 1, true)
	entry(1, "ssh/", 1, false)
	s.pointer(files.X-s.rect.X+files.Width-20, s.rect.Height-14, files.X-s.rect.X+20, files.Y-s.rect.Y+36)
}

func (state *State) demoCloseOnEnd(s *demoScene) {
	m := &state.messages.SettingsDemos
	pal := state.pal
	s.panel()
	s.words(10, 8, m.CloseEnded, pal.muted, 1, gfx.WeightRegular)
	exitAlpha, failAlpha := float32(1), float32(1)
	result := m.CloseAllKept
	switch state.closeOnEnd {
	case closeOnEndAlways:
		exitAlpha, failAlpha, result = s.gone(), s.gone(), m.CloseAllGone
	case closeOnEndClean:
		exitAlpha, result = s.gone(), m.CloseCleanGone
	}
	x := float32(10)
	for index, name := range []string{m.CloseExit, m.CloseFailed} {
		alpha := []float32{exitAlpha, failAlpha}[index]
		width := s.canvas.TextWidth(name, metrics.FontSizeS) + 18
		box := gfx.Rect{X: s.rect.X + x, Y: s.rect.Y + 32, Width: width, Height: 22}
		if alpha > 0 {
			s.chip(box, name, pal.text, alpha, pal.surface)
		}
		x += width + 6
	}
	s.words(10, 66, result, pal.text, s.fx(), gfx.WeightMedium)
}

func (state *State) demoRestore(s *demoScene) {
	m := &state.messages
	pal := state.pal
	s.panel()
	before, after := 1-s.ramp(0.40, 0.46), s.ramp(0.42, 0.48)
	s.words(10, 8, m.SettingsDemos.RestoreReopen, pal.text, before, gfx.WeightRegular)
	s.words(10, 8, state.settingsDemoCaption(settingsDemoRestore), pal.text, after, gfx.WeightSemibold)
	names := []string{"prod", "staging", "db01"}
	gap := float32(6)
	width := (s.rect.Width - 20 - gap*2) / 3
	for index, name := range names {
		box := gfx.Rect{X: s.rect.X + 10 + float32(index)*(width+gap), Y: s.rect.Y + 34, Width: width, Height: 44}
		s.canvas.Rounded(box, 7, pal.surface)
		front := name == "staging"
		if front {
			s.canvas.RoundedOutline(box, 7, 1.5, pal.text)
		}
		s.canvas.Label(name, gfx.Rect{X: box.X + 8, Y: box.Y + 5, Width: box.Width - 16, Height: 16}, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightSemibold, Color: pal.text})
		connects := state.restoreConnect == restoreConnectAll || state.restoreConnect == restoreConnectActive && front
		status := gfx.Rect{X: box.X + 8, Y: box.Y + 23, Width: box.Width - 16, Height: 15}
		small := gfx.TextStyle{Size: 11, Color: withAlpha(pal.muted, before)}
		s.canvas.Label(m.HostStateIdle, status, small)
		if connects {
			small = gfx.TextStyle{Size: 11, Weight: gfx.WeightSemibold, Color: withAlpha(pal.success, after)}
			s.canvas.Label("● "+m.HostStateConnected, status, small)
		} else {
			small.Color = withAlpha(pal.muted, after)
			s.canvas.Label(m.HostStateIdle, status, small)
		}
	}
}

func (state *State) demoReconnect(s *demoScene) {
	m := &state.messages
	d := m.SettingsDemos
	s.terminal()
	s.text(0, s.prompt(0), "tail -f app.log", s.fg, 1)
	s.text(1, 0, d.ReconnectLost, s.red, 1)
	switch state.connectionReconnect {
	// The retries count up, then give way to the line that it connected.
	case reconnectThree:
		attempt := min(1+int(s.ramp(0.45, 0.64)*3), 3)
		s.text(2, 0, fmt.Sprintf(d.ReconnectRetryFmt, attempt), s.yellow, s.fx()*(1-s.fx2()))
		s.text(2, 0, d.Reconnected, s.green, s.fx2())
	case reconnectForever:
		attempt := 10 + min(int(s.ramp(0.45, 0.64)*3), 2)
		s.text(2, 0, fmt.Sprintf(d.ReconnectForeverFmt, attempt), s.yellow, s.fx()*(1-s.fx2()))
		s.text(2, 0, d.Reconnected, s.green, s.fx2())
	default:
		s.text(2, 0, m.Desktop.ReconnectHint, s.dim, s.fx())
	}
}
