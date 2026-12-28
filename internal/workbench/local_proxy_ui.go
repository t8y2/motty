package workbench

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"motty/internal/sshconn"
	"motty/internal/systemproxy"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

const (
	defaultLocalProxyPort  uint16  = 7897
	dockerProxyDocsURL             = "https://docs.docker.com/engine/daemon/proxy/"
	localProxyMainHeight   float32 = 190
	localProxyDockerHeight float32 = 780
)

var localProxyHits = tree.Feature("local-proxy")

var (
	hitLocalProxyOpen          = tree.ID(localProxyHits, "open")
	hitLocalProxyDismiss       = tree.ID(localProxyHits, "dismiss")
	hitLocalProxyClose         = tree.ID(localProxyHits, "close")
	hitLocalProxyPort          = tree.ID(localProxyHits, "port")
	hitLocalProxyStart         = tree.ID(localProxyHits, "start")
	hitLocalProxyStartDocker   = tree.ID(localProxyHits, "start-docker-copy")
	hitLocalProxyTest          = tree.ID(localProxyHits, "test")
	hitLocalProxyStop          = tree.ID(localProxyHits, "stop")
	hitLocalProxyEnableCopy    = tree.ID(localProxyHits, "enable-copy")
	hitLocalProxyDisableCopy   = tree.ID(localProxyHits, "disable-copy")
	hitLocalProxyDocker        = tree.ID(localProxyHits, "docker")
	hitLocalProxyDockerBack    = tree.ID(localProxyHits, "docker-back")
	hitLocalProxyDockerDocs    = tree.ID(localProxyHits, "docker-docs")
	hitLocalProxyDockerConfig  = tree.ID(localProxyHits, "docker-config-copy")
	hitLocalProxyDockerRestore = tree.ID(localProxyHits, "docker-restore-copy")
	hitLocalProxyScroll        = tree.ID(localProxyHits, "scroll")
	hitLocalProxyMore          = tree.ID(localProxyHits, "more")
)

type localProxyUI struct {
	session     uint32
	port        text.Editor
	docker      bool
	more        bool
	copyTarget  localProxyTarget
	copyDocker  bool // the pending start should copy the Docker setup command
	returnFocus gfx.ID
	// topBody asks the next declaration to show the body from its top: the
	// view or the extra section changed.
	topBody bool
	// bodyScroll is the body's scroll position, as of the last declaration.
	bodyScroll         *ui.ScrollState
	lastRemotePort     uint16
	lastStopped        bool
	restoreDocker      bool // the stopped tunnel's restore command must include Docker
	copied             gfx.ID
	copyError          string
	copyErrorSelection ui.TextSelectionState // what the user selected of copyError, to copy it
	retryCopy          gfx.ID
	// The dialog's body is part of the window page; these are the slots its
	// declaration leaves for the hand-painted field and phase line.
	// portForm and portText are the port field's row and text, bound to port when first declared.
	portForm  ui.FormFieldState
	portText  ui.Field
	portBound bool
}

func (state *State) openLocalProxy(session *Session) {
	if _, ok := state.localProxyTarget(session); !ok || session.host.isDesktop() {
		return
	}
	state.localProxyUI = localProxyUI{session: session.ID}
	port := state.localProxyPort
	if !state.localProxyPortSet {
		port = localProxySystemPort(state.lookupSystemProxy)
	}
	if snapshot := state.localProxySnapshot(session); snapshot.LocalPort != 0 {
		port = snapshot.LocalPort
	}
	state.localProxyUI.port.Insert(strconv.Itoa(int(port)))
	state.localProxyUI.port.SetSelection(text.Range{End: state.localProxyUI.port.RuneCount()})
	state.modal, state.modalSession = modalLocalProxy, session.ID
}

func localProxySystemPort(lookup func() systemproxy.Settings) uint16 {
	if lookup == nil {
		return defaultLocalProxyPort
	}
	settings := lookup()
	raw := settings.HTTP
	if raw == "" {
		raw = settings.HTTPS
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil {
		return defaultLocalProxyPort
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" {
		return defaultLocalProxyPort
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil || port == 0 {
		return defaultLocalProxyPort
	}
	return uint16(port)
}

func (state *State) localProxySession() *Session {
	session, ok := state.sessionByIDPointer(state.localProxyUI.session)
	if !ok {
		return nil
	}
	return session
}

func (state *State) localProxyPortValue() (uint16, bool) {
	value := strings.TrimSpace(state.localProxyUI.port.String())
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return uint16(port), true
}

func (state *State) localProxyUIPortLocked() bool {
	phase := state.localProxySnapshot(state.localProxySession()).Phase
	return phase == localProxyConnecting || phase == localProxyConnected
}

func (state *State) localProxyActionVisible(session *Session) bool {
	if session == nil || !session.host.isSSH() || session.host.bootTerminal() || session.isLocal() || session.host.isDesktop() {
		return false
	}
	_, ok := state.localProxyTarget(session)
	return ok
}

func (state *State) clickLocalProxy(id gfx.ID) {
	switch id {
	case hitLocalProxyOpen:
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openLocalProxy(session)
	case hitLocalProxyDismiss, hitLocalProxyClose:
		state.closeModal()
	case hitLocalProxyDocker:
		state.localProxyUI.copyTarget = localProxyTarget{}
		state.localProxyUI.docker = true
		state.localProxyUI.topBody = true
	case hitLocalProxyDockerBack:
		state.localProxyUI.docker = false
		state.localProxyUI.topBody = true
	case hitLocalProxyMore:
		state.localProxyUI.more = !state.localProxyUI.more
		state.localProxyUI.topBody = true
	case hitLocalProxyDockerDocs:
		if err := state.options.OpenURL(dockerProxyDocsURL); err != nil {
			state.localProxyUI.copyError = state.messages.LocalProxy.OpenDocsFailed
		}
	case hitLocalProxyStart:
		if state.startLocalProxy() {
			state.localProxyUI.copyTarget, _ = state.localProxyTarget(state.localProxySession())
			state.localProxyUI.copyDocker = false
		}
	case hitLocalProxyStartDocker:
		if port := state.localProxyCommandPort(); port != 0 {
			target, _ := state.localProxyTarget(state.localProxySession())
			if state.copyLocalProxyAndReturn(id, localProxyDockerConfigCommand(port), state.messages.LocalProxy.DockerSetupNotice) {
				state.localProxyManager().MarkDockerConfigured(target)
			}
		} else if state.startLocalProxy() {
			state.localProxyUI.copyTarget, _ = state.localProxyTarget(state.localProxySession())
			state.localProxyUI.copyDocker = true
		}
	case hitLocalProxyTest:
		if target, ok := state.localProxyTarget(state.localProxySession()); ok {
			state.localProxyManager().Test(target)
		}
	case hitLocalProxyStop:
		snapshot := state.localProxySnapshot(state.localProxySession())
		connected := snapshot.Phase == localProxyConnected
		state.stopLocalProxy()
		if connected {
			state.localProxyUI.restoreDocker = snapshot.DockerConfigured
			notice := state.messages.LocalProxy.StoppedNotice
			if snapshot.DockerConfigured {
				notice = state.messages.LocalProxy.StoppedDockerNotice
			}
			state.copyLocalProxyAndReturn(id, localProxyRestoreCommand(snapshot.DockerConfigured), notice)
		}
	case hitLocalProxyEnableCopy:
		if port := state.localProxyCommandPort(); port != 0 {
			state.copyLocalProxyAndReturn(id, localProxyEnableCommand(port), state.messages.LocalProxy.SetupNotice)
		}
	case hitLocalProxyDisableCopy:
		docker := state.localProxyUI.restoreDocker || state.localProxySnapshot(state.localProxySession()).DockerConfigured
		notice := state.messages.LocalProxy.RestoreNotice
		if docker {
			notice = state.messages.LocalProxy.RestoreDockerNotice
		}
		state.copyLocalProxyAndReturn(id, localProxyRestoreCommand(docker), notice)
	case hitLocalProxyDockerConfig:
		if port := state.localProxyCommandPort(); port != 0 {
			target, _ := state.localProxyTarget(state.localProxySession())
			if state.copyLocalProxyText(id, localProxyDockerConfigCommand(port)) {
				state.localProxyManager().MarkDockerConfigured(target)
			}
		}
	case hitLocalProxyDockerRestore:
		state.copyLocalProxyText(id, localProxyDockerRestoreCommand())
	}
}

func (state *State) localProxyPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.modal != modalLocalProxy || event.Kind != gfx.PointerUp || event.Button != gfx.PointerButtonPrimary ||
		event.Target != hitLocalProxyDismiss && event.Target != hitLocalProxyClose {
		return gfx.EventResult{}, false
	}
	state.clickLocalProxy(event.Target)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
}

func (state *State) localProxyCommandPort() uint16 {
	snapshot := state.localProxySnapshot(state.localProxySession())
	if snapshot.Phase == localProxyConnected {
		return snapshot.RemotePort
	}
	return 0
}

func (state *State) startLocalProxy() bool {
	session := state.localProxySession()
	target, ok := state.localProxyTarget(session)
	if !ok {
		state.localProxyUI.copyError = state.messages.LocalProxy.Unavailable
		return false
	}
	port, ok := state.localProxyPortValue()
	if !ok {
		state.localProxyUI.copyError = state.messages.LocalProxy.InvalidPort
		return false
	}
	state.localProxyPort = port
	state.localProxyPortSet = true
	state.localProxyUI.copyError = ""
	state.localProxyUI.retryCopy = gfx.ID{}
	state.localProxyUI.copied = gfx.ID{}
	state.localProxyUI.lastRemotePort = 0
	state.localProxyUI.lastStopped = false
	state.localProxyUI.restoreDocker = false
	session.localProxy, _ = state.localProxyManager().Start(target, session.conn, port, session.localProxy)
	state.joinLocalProxyUsers(target)
	state.save()
	return true
}

// Only the panel that initiated this attempt may copy its result. Closing or
// replacing the panel must not overwrite the clipboard when startup finishes.
func (state *State) finishLocalProxyStart() {
	if state.modal != modalLocalProxy || state.localProxyUI.copyTarget.ConnectionGeneration == 0 {
		return
	}
	session := state.localProxySession()
	target, ok := state.localProxyTarget(session)
	if !ok || target != state.localProxyUI.copyTarget || session.ID != state.activeSessionID {
		state.localProxyUI.copyTarget = localProxyTarget{}
		return
	}
	snapshot := state.localProxyManager().Snapshot(target)
	if snapshot.Phase == localProxyConnecting {
		return
	}
	docker := state.localProxyUI.copyDocker
	state.localProxyUI.copyTarget = localProxyTarget{}
	state.localProxyUI.copyDocker = false
	if snapshot.Phase == localProxyConnected {
		if docker {
			if state.copyLocalProxyAndReturn(hitLocalProxyStartDocker, localProxyDockerConfigCommand(snapshot.RemotePort), state.messages.LocalProxy.DockerSetupNotice) {
				state.localProxyManager().MarkDockerConfigured(target)
			}
			return
		}
		state.copyLocalProxyAndReturn(hitLocalProxyEnableCopy, localProxyEnableCommand(snapshot.RemotePort), state.messages.LocalProxy.SetupNotice)
	}
}

func (state *State) copyLocalProxyAndReturn(id gfx.ID, value, notice string) bool {
	if !state.copyLocalProxyText(id, value) {
		return false
	}
	state.RevealSession(state.localProxyUI.session)
	focus := state.activeTerminalFocusHit()
	state.closeModal()
	state.localProxyUI.returnFocus = focus
	state.showActionInfo(state.messages.LocalProxy.Title, notice)
	return true
}

func (state *State) paintLocalProxyFocus(canvas *gfx.Canvas) {
	focus := state.localProxyUI.returnFocus
	state.localProxyUI.returnFocus = gfx.ID{}
	if !focus.IsZero() && state.modal == modalNone && state.activeSection == sectionTerminal && focus == state.activeTerminalFocusHit() {
		canvas.RequestFocus(focus)
	}
}

func (state *State) stopLocalProxy() {
	state.localProxyUI.copyTarget = localProxyTarget{}
	state.localProxyUI.copyDocker = false
	session := state.localProxySession()
	target, ok := state.localProxyTarget(session)
	if !ok {
		return
	}
	snapshot := state.localProxyManager().Snapshot(target)
	if snapshot.RemotePort != 0 {
		state.localProxyUI.lastRemotePort = snapshot.RemotePort
	}
	state.localProxyUI.lastStopped = snapshot.Phase != localProxyDisconnected
	state.localProxyManager().Stop(target)
	state.localProxyUI.copied = gfx.ID{}
	state.localProxyUI.copyError = ""
}

func (state *State) copyLocalProxyText(id gfx.ID, value string) bool {
	if value == "" {
		return false
	}
	if state.options.SetClipboardText == nil {
		state.localProxyUI.copyError = state.messages.LocalProxy.CopyUnavailable
		state.localProxyUI.retryCopy = id
		return false
	}
	if err := state.options.SetClipboardText(value); err != nil {
		state.localProxyUI.copied = gfx.ID{}
		state.localProxyUI.copyError = fmt.Sprintf(state.messages.LocalProxy.CopyFailedFmt, err)
		state.localProxyUI.retryCopy = id
		return false
	}
	state.localProxyUI.copied = id
	state.localProxyUI.copyError = ""
	state.localProxyUI.retryCopy = gfx.ID{}
	return true
}

func (state *State) localProxyKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalLocalProxy {
		return gfx.EventResult{}, false
	}
	if event.Release || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		if state.localProxyUI.docker {
			state.localProxyUI.docker = false
			state.localProxyUI.topBody = true
			return gfx.EventResult{Handled: true, Repaint: true}, true
		} else {
			state.closeModal()
			return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
		}
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && (event.Target == hitLocalProxyDismiss || event.Target == hitLocalProxyClose) {
		state.clickLocalProxy(event.Target)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
	}
	if event.Key == gfx.KeyEnter {
		switch event.Target {
		case hitLocalProxyPort, hitLocalProxyStart:
			if !state.localProxyUIPortLocked() {
				state.clickLocalProxy(hitLocalProxyStart)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		case hitLocalProxyTest:
			if state.localProxySnapshot(state.localProxySession()).Phase == localProxyConnected {
				state.clickLocalProxy(hitLocalProxyTest)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		case hitLocalProxyStop:
			state.clickLocalProxy(hitLocalProxyStop)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	if scroll := state.localProxyUI.bodyScroll; scroll != nil {
		const step = 32
		offset, page := scroll.Offset, max(scroll.Viewport*0.9, step)
		switch event.Key {
		case gfx.KeyUp:
			offset -= step
		case gfx.KeyDown:
			offset += step
		case gfx.KeyPageUp:
			offset -= page
		case gfx.KeyPageDown:
			offset += page
		case gfx.KeyHome:
			offset = 0
		case gfx.KeyEnd:
			offset = scroll.Max()
		default:
			return gfx.EventResult{}, false
		}
		before := scroll.Offset
		scroll.ScrollTo(offset)
		return gfx.EventResult{Handled: true, Repaint: scroll.Offset != before}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) localProxyContentHeight(snapshot localProxySnapshot) float32 {
	if state.localProxyUI.docker {
		return localProxyDockerHeight
	}
	height := localProxyMainHeight
	if snapshot.Phase == localProxyConnected || snapshot.Phase == localProxyConnecting {
		height += 100
	}
	if state.localProxyUI.more {
		height += 450
	}
	if state.localProxyUI.copyError != "" {
		height += 45
	}
	return height
}

func (state *State) localProxyPhaseLine(snapshot localProxySnapshot) (string, gfx.Color) {
	m, pal := state.messages.LocalProxy, state.pal
	switch snapshot.Phase {
	case localProxyConnecting:
		return m.Starting, pal.accent
	case localProxyConnected:
		return m.Connected, pal.success
	case localProxyFailed:
		return state.localProxyErrorText(snapshot.Err), pal.danger
	default:
		if state.localProxyUI.lastStopped && state.localProxyUI.lastRemotePort != 0 {
			return fmt.Sprintf(m.StoppedFmt, state.localProxyUI.lastRemotePort), pal.warning
		}
		return m.StartHint, pal.muted
	}
}

func (state *State) localProxyErrorText(err error) string {
	m := state.messages.LocalProxy
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errLocalProxyUnavailable):
		return m.Unavailable
	case errors.Is(err, errLocalProxyInvalidPort):
		return m.InvalidPort
	case errors.Is(err, errLocalProxyProbe):
		return m.ProxyDialFailed
	case errors.Is(err, errLocalProxyForwarding):
		return m.ForwardingRefused
	case errors.Is(err, errLocalProxyBinding):
		return m.BindingRejected
	case errors.Is(err, errLocalProxySSHDisconnected), errors.Is(err, sshconn.ErrDisconnected):
		return m.SSHDisconnected
	case errors.Is(err, errLocalProxyAuth):
		return m.ProxyAuthRequired
	case errors.Is(err, errLocalProxyTunnel):
		return m.TestFailed
	default:
		return m.ProtocolMismatch
	}
}

func (state *State) localProxyServerText(session *Session) string {
	if session == nil {
		return state.messages.LocalProxy.Unavailable
	}
	return fmt.Sprintf(state.messages.LocalProxy.ServerFmt, state.sessionAddress(session.host))
}

// declareLocalProxyDialog declares the proxy dialog in the window page: the
// scrolling body and its rows are page elements, and the field, phase line and
// buttons are painted into the slots they leave.
func (state *State) declareLocalProxyDialog() {
	m, theme := state.messages.LocalProxy, state.Theme()
	session := state.localProxySession()
	snapshot := state.localProxySnapshot(session)
	if snapshot.RemotePort != 0 {
		state.localProxyUI.lastRemotePort = snapshot.RemotePort
	}
	title, description, closeID := m.Title, state.localProxyServerText(session), hitLocalProxyClose
	if state.localProxyUI.docker {
		title, description, closeID = m.DockerTitle, m.DockerHint, hitLocalProxyDockerBack
	}
	contentHeight := state.localProxyContentHeight(snapshot)
	width := float32(520)
	if state.localProxyUI.docker {
		width = 620
	}
	initialFocus := hitLocalProxyPort
	if snapshot.Phase == localProxyConnected {
		initialFocus = hitLocalProxyEnableCopy
	} else if snapshot.Phase == localProxyConnecting {
		initialFocus = hitLocalProxyStop
	}
	if state.localProxyUI.docker {
		initialFocus = hitLocalProxyDockerBack
	}
	viewport := dialogViewport()
	width = min(width, max(float32(360), viewport.Width-32))
	bodyHeight := min(contentHeight, max(float32(180), viewport.Height-210))
	height := dialogContentHeight(ui.Canvas(), theme, viewport, width, description, bodyHeight)
	proxy := &state.localProxyUI
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitLocalProxyDismiss, CloseID: closeID, InitialFocusID: initialFocus,
	})
	dialog.Body(func() {
		area := ui.Scroll().Fill().AlwaysScrollbars().ScrollbarIDs(hitLocalProxyScroll, gfx.ID{}).ScrollbarLabels(title, "")
		proxy.bodyScroll = area.ScrollState()
		if proxy.topBody {
			area.ScrollState().ScrollTo(0)
			proxy.topBody = false
		}
		area.Children(func() {
			content := ui.Column().FillWidth().PadSides(2, 4, 10, 6).Gap(8)
			content.Children(func() {
				if proxy.docker {
					state.declareLocalProxyDockerBody(snapshot)
					return
				}
				state.declareLocalProxyMainBody(snapshot)
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(state.localProxyActions(snapshot)...)
	})
}

func (state *State) localProxyActions(snapshot localProxySnapshot) []components.ButtonAction {
	m := state.messages.LocalProxy
	if state.localProxyUI.docker {
		return []components.ButtonAction{
			{ID: hitLocalProxyDockerBack, Label: m.TerminalUsage, Variant: components.ButtonSecondary},
			{ID: hitLocalProxyClose, Label: m.BackToTerminal, Variant: components.ButtonDefault},
		}
	}
	switch snapshot.Phase {
	case localProxyConnecting:
		return []components.ButtonAction{{ID: hitLocalProxyStop, Label: state.messages.Cancel, Variant: components.ButtonSecondary}}
	case localProxyConnected:
		return []components.ButtonAction{
			{ID: hitLocalProxyStop, Label: m.Stop, Variant: components.ButtonDanger, Outline: true},
			{ID: hitLocalProxyEnableCopy, Label: m.EnableCopy, Variant: components.ButtonPrimary},
		}
	default:
		if state.localProxyUI.retryCopy == hitLocalProxyStop || state.localProxyUI.retryCopy == hitLocalProxyDisableCopy {
			return []components.ButtonAction{
				{ID: hitLocalProxyStart, Label: m.Start, Variant: components.ButtonSecondary},
				{ID: hitLocalProxyDisableCopy, Label: m.DisableCopy, Variant: components.ButtonPrimary},
			}
		}
		return []components.ButtonAction{
			{ID: hitLocalProxyStartDocker, Label: m.StartDockerCopy, Variant: components.ButtonSecondary},
			{ID: hitLocalProxyStart, Label: m.Start, Variant: components.ButtonPrimary},
		}
	}
}

// declareLocalProxyMainBody declares the main view's rows in the dialog body and
// keeps the slots its hand-painted controls go in.
func (state *State) declareLocalProxyMainBody(snapshot localProxySnapshot) {
	m, pal, theme := state.messages.LocalProxy, state.pal, state.Theme()
	proxy := &state.localProxyUI
	locked := snapshot.Phase == localProxyConnecting || snapshot.Phase == localProxyConnected
	fieldHeight, hint, description := float32(60), m.PortHint, ""
	if locked {
		fieldHeight, hint, description = 90, m.PortLockedHint, m.PortLockedHint
	}
	if !proxy.portBound {
		proxy.portText.Bind(&proxy.port)
		proxy.portBound = true
	}
	proxy.portForm.For, proxy.portForm.Description = hitLocalProxyPort, description
	proxy.portText.Disabled, proxy.portText.Hint = locked, hint
	ui.FormField(&proxy.portForm, m.PortLabel).FillWidth().Height(fieldHeight).Children(func() {
		ui.TextField(&proxy.portText, m.PortLabel, strconv.Itoa(int(defaultLocalProxyPort)), ui.WithID(hitLocalProxyPort))
	})
	ui.Wrap(m.ScopeWarning).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	ui.Wrap(m.AccessWarning).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	if snapshot.Phase != localProxyDisconnected || state.localProxyUI.lastStopped {
		state.declareLocalProxyPhase(snapshot)
	}
	if snapshot.Phase == localProxyConnected {
		ui.Wrap(m.StopHint).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	}
	if state.localProxyUI.copyError != "" {
		ui.TextSelectionArea(&state.localProxyUI.copyErrorSelection).Children(func() {
			ui.Wrap(state.localProxyUI.copyError).FontSize(theme.Metrics.FontSizeS).Color(pal.danger).LineHeight(18)
		})
	}
	ui.Flow().FillWidth().Gap(8).Children(func() {
		ui.Button(m.DockerTitle).Link().Hit(hitLocalProxyDocker, m.DockerTitle).Height(32).Grow(1).Shrink(0)
		label, icon := m.More, uint8(iconChevronRight)
		if state.localProxyUI.more {
			label, icon = m.Less, iconChevronDown
		}
		ui.Button(label).Link().Icon(lucideIcons[icon]).Hit(hitLocalProxyMore, label).Height(32).Grow(1).Shrink(0)
	})
	if state.localProxyUI.more {
		ui.Flow().FillWidth().Gap(8).Children(func() {
			ui.Button(m.Test).Outline().Disabled(snapshot.Phase != localProxyConnected || snapshot.TestPhase == localProxyTestRunning).
				Hit(hitLocalProxyTest, m.Test).Height(34).Grow(1).Shrink(0)
			ui.Button(m.DisableCopy).Outline().Hit(hitLocalProxyDisableCopy, m.DisableCopy).Height(34).Grow(1).Shrink(0)
		})
		if snapshot.TestPhase != localProxyTestIdle {
			line, color := state.localProxyTestLine(snapshot)
			ui.Wrap(line).FontSize(theme.Metrics.FontSizeS).Color(color).LineHeight(18)
		}
		ui.Text(m.HowItWorks).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		ui.Wrap(m.Flow).FontSize(theme.Metrics.FontSizeS).Color(pal.text).LineHeight(18)
		ui.Wrap(m.TerminalHint).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		ui.Wrap(m.ProtocolHint).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		ui.Wrap(m.GitSSHWarning).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		if snapshot.RemotePort != 0 {
			ui.Wrap(fmt.Sprintf(m.RemoteAddressFmt, snapshot.RemotePort)).FontSize(theme.Metrics.FontSizeS).Color(pal.text).LineHeight(18)
		}
	}
}

// declareLocalProxyPhase declares the phase line: an icon, and the line in its color, one row tall.
func (state *State) declareLocalProxyPhase(snapshot localProxySnapshot) {
	theme := state.Theme()
	line, color := state.localProxyPhaseLine(snapshot)
	icon := uint8(iconCircleCheck)
	if color == state.pal.warning || color == state.pal.danger || color == state.pal.muted {
		icon = iconAlert
	}
	ui.Row().Height(24).Gap(6).Children(func() {
		ui.Icon(lucideIcons[icon]).Size(16, 16).Color(color).Shrink(0).Self(ui.Start).MarginSides(3, 0, 0, 0)
		ui.Text(line).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).Ellipsis().Grow(1).Height(24).LineHeight(24)
	})
}

func (state *State) localProxyTestLine(snapshot localProxySnapshot) (string, gfx.Color) {
	switch snapshot.TestPhase {
	case localProxyTestRunning:
		return state.messages.LocalProxy.Testing, state.pal.accent
	case localProxyTestSucceeded:
		return state.messages.LocalProxy.TestSucceeded, state.pal.success
	default:
		return state.localProxyErrorText(snapshot.TestErr), state.pal.danger
	}
}

func (state *State) localProxyCopyLabel(id gfx.ID, normal, copied string) string {
	if state.localProxyUI.copied == id {
		return copied
	}
	return normal
}

// declareLocalProxyDockerBody declares the Docker view's rows in the dialog body
// with its buttons.
func (state *State) declareLocalProxyDockerBody(snapshot localProxySnapshot) {
	m, pal, theme := state.messages.LocalProxy, state.pal, state.Theme()
	port := state.localProxyCommandPort()
	ui.Wrap(m.DockerScope).FontSize(theme.Metrics.FontSizeS).Color(pal.warning).LineHeight(18)
	ui.Wrap(m.DockerWarning).FontSize(theme.Metrics.FontSizeS).Color(pal.danger).LineHeight(18)
	ui.Text(m.DockerSteps).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text)
	if port != 0 {
		ui.Text(m.DockerStepSetup).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text)
		ui.Wrap(m.DockerConfigDesc).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		for _, line := range strings.Split(localProxyDockerConfigCommand(port), "\n") {
			ui.Text(line).Mono().FontSize(11).Color(pal.text).LineHeight(16)
		}
	} else {
		ui.Text(m.DockerTunnelOff).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.warning)
		ui.Wrap(m.DockerTunnelOffDesc).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	}
	ui.Flow().FillWidth().Gap(8).Children(func() {
		if port != 0 {
			label := state.localProxyCopyLabel(hitLocalProxyDockerConfig, m.DockerCopyConfig, m.DockerCopiedConfig)
			ui.Button(label).Outline().Hit(hitLocalProxyDockerConfig, label).Height(34).Grow(1).Shrink(0)
		}
		ui.Button(m.OpenDockerDocs).Outline().Hit(hitLocalProxyDockerDocs, m.OpenDockerDocs).Height(34).Grow(1).Shrink(0)
	})
	if port != 0 {
		ui.Text(m.DockerStepRestore).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text)
		ui.Wrap(m.DockerRestoreDesc).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	} else {
		ui.Text(m.DockerStepRestoreOff).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text)
		ui.Wrap(m.DockerRestoreOffDesc).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	}
	for _, line := range strings.Split(localProxyDockerRestoreCommand(), "\n") {
		ui.Text(line).Mono().FontSize(11).Color(pal.text).LineHeight(16)
	}
	ui.Row().Height(34).Children(func() {
		label := state.localProxyCopyLabel(hitLocalProxyDockerRestore, m.DockerCopyRestore, m.DockerCopiedRestore)
		ui.Button(label).Outline().Hit(hitLocalProxyDockerRestore, label).Grow(1)
	})
	if state.localProxyUI.copyError != "" {
		ui.TextSelectionArea(&state.localProxyUI.copyErrorSelection).Children(func() {
			ui.Text(state.localProxyUI.copyError).FontSize(theme.Metrics.FontSizeS).Color(pal.danger)
		})
	}
}

func localProxyDockerConfigCommand(port uint16) string {
	if port == 0 {
		return ""
	}
	return fmt.Sprintf("sudo mkdir -p /etc/systemd/system/docker.service.d\nsudo tee /etc/systemd/system/docker.service.d/motty-proxy.conf >/dev/null <<'EOF'\n[Service]\nEnvironment=\"HTTP_PROXY=http://127.0.0.1:%d\"\nEnvironment=\"HTTPS_PROXY=http://127.0.0.1:%d\"\nEOF\nsudo systemctl daemon-reload && sudo systemctl restart docker", port, port)
}

func localProxyDockerRestoreCommand() string {
	return "sudo rm -f /etc/systemd/system/docker.service.d/motty-proxy.conf\nsudo systemctl daemon-reload && sudo systemctl restart docker"
}

func localProxyRestoreCommand(docker bool) string {
	if docker {
		return localProxyDisableCommand() + "\n" + localProxyDockerRestoreCommand()
	}
	return localProxyDisableCommand()
}
