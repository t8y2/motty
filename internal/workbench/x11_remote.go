package workbench

import (
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/x11fwd"
)

// x11RemoteAccessMode says how far the built-in X11 server's optional TCP port
// reaches. Off keeps the port closed, as it was before the option existed.
type x11RemoteAccessMode uint8

const (
	x11RemoteOff x11RemoteAccessMode = iota
	// x11RemoteLocal listens on 127.0.0.1 only. Programs on this computer must
	// present the cookie in the Xauthority file Motty writes.
	x11RemoteLocal
	// x11RemoteLAN listens on every interface. This computer still needs the
	// cookie; another device is asked about the first time it connects, and the
	// answer is remembered.
	x11RemoteLAN
)

const (
	x11PortBase   = 6000
	x11DisplayMax = 65535 - x11PortBase
)

var settingsX11RemoteAccessChoices = [...]x11RemoteAccessMode{x11RemoteOff, x11RemoteLocal, x11RemoteLAN}

var settingsX11ServerChoices = [...]x11fwd.ServerMode{x11fwd.ServerAuto, x11fwd.ServerBuiltin, x11fwd.ServerExternal}

func x11ServerModeFromString(value string) x11fwd.ServerMode { return x11fwd.ParseServerMode(value) }

func (state *State) settingsX11ServerLabel(mode x11fwd.ServerMode) string {
	switch mode {
	case x11fwd.ServerBuiltin:
		return state.messages.X11ServerBuiltin
	case x11fwd.ServerExternal:
		return state.messages.X11ServerExternal
	}
	return state.messages.X11ServerAuto
}

func x11RemoteAccessFromString(value string) x11RemoteAccessMode {
	switch strings.TrimSpace(value) {
	case "local":
		return x11RemoteLocal
	case "lan":
		return x11RemoteLAN
	}
	return x11RemoteOff
}

func (mode x11RemoteAccessMode) String() string {
	switch mode {
	case x11RemoteLocal:
		return "local"
	case x11RemoteLAN:
		return "lan"
	}
	return "off"
}

func validX11Display(value int) bool { return value >= 0 && value <= x11DisplayMax }

func normalizeX11Display(value int) int {
	if validX11Display(value) {
		return value
	}
	return 0
}

func cleanX11AllowedHosts(hosts []string) []string {
	seen := make(map[string]bool, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		ip := net.ParseIP(strings.TrimSpace(host))
		if ip == nil {
			continue
		}
		text := ip.String()
		if !seen[text] {
			seen[text] = true
			out = append(out, text)
		}
	}
	sort.Strings(out)
	return out
}

// x11AuthorityPath is where the cookie for local TCP connections is written.
// It sits beside the configuration store, under this computer's own directory.
func (state *State) x11AuthorityPath() string {
	return filepath.Join(filepath.Dir(state.options.StatePath), "x11.xauthority")
}

func (state *State) settingsX11RemoteLabel(mode x11RemoteAccessMode) string {
	switch mode {
	case x11RemoteLocal:
		return state.messages.X11RemoteModeLocal
	case x11RemoteLAN:
		return state.messages.X11RemoteModeLAN
	}
	return state.messages.X11RemoteModeOff
}

// x11RemoteErrorKind says which step of opening the port failed.
type x11RemoteErrorKind uint8

const (
	x11RemoteErrNone x11RemoteErrorKind = iota
	x11RemoteErrBind
	x11RemoteErrCookie
)

type x11RemoteError struct {
	kind   x11RemoteErrorKind
	port   int
	path   string
	detail string
}

// x11RemoteConfig is what a window asks the listener to do; the manager keeps
// the process-wide listener in step with it.
type x11RemoteConfig struct {
	mode          x11RemoteAccessMode
	display       int
	allowed       []string
	authorityPath string
	listen        func(network, address string) (net.Listener, error)
}

// x11RemoteManager owns the built-in X11 server's TCP listener. With a Group
// every window shares one manager; a window without a group has its own.
type x11RemoteManager struct {
	group *Group
	owner *State

	mu            sync.Mutex
	server        *x11fwd.TCPListener
	generation    uint64 // bumped whenever the listener stops or starts
	mode          x11RemoteAccessMode
	display       int
	allowed       map[string]bool
	pending       map[string]*x11AccessAsk
	authorityPath string
}

func newX11RemoteManager(group *Group, owner *State) *x11RemoteManager {
	return &x11RemoteManager{
		group: group, owner: owner,
		allowed: make(map[string]bool), pending: make(map[string]*x11AccessAsk),
	}
}

// x11RemoteManager returns the listener's manager: shared by the process when
// the window belongs to a Group, otherwise the window's own.
func (state *State) x11RemoteManager() *x11RemoteManager {
	if group := state.options.Group; group != nil {
		if group.x11Remote == nil {
			group.x11Remote = newX11RemoteManager(group, nil)
		}
		return group.x11Remote
	}
	if state.x11Remote == nil {
		state.x11Remote = newX11RemoteManager(nil, state)
	}
	return state.x11Remote
}

// applyX11RemoteAccess starts, stops or reconfigures the listener to match the
// settings the window now holds. It runs on the window thread.
func (state *State) applyX11RemoteAccess() {
	manager := state.x11RemoteManager()
	pending, err := manager.apply(x11RemoteConfig{
		mode: state.x11RemoteMode, display: state.x11Display, allowed: state.x11AllowedHosts,
		authorityPath: state.x11AuthorityPath(), listen: state.options.ListenLocal,
	})
	state.x11RemoteErr = err
	state.releaseX11Access(manager, pending)
}

// shutdownX11RemoteOnClose stops the listener when the window closing is the
// last one that could show its windows.
func (state *State) shutdownX11RemoteOnClose() {
	if group := state.options.Group; group != nil {
		if group.empty() && group.x11Remote != nil {
			group.x11Remote.shutdown()
		}
		return
	}
	if state.x11Remote != nil {
		state.x11Remote.shutdown()
	}
}

// x11RemoteOwnsDisplay reports whether display names the listener this
// process opened, so SSH forwarding can distinguish it from an external X server.
func (state *State) x11RemoteOwnsDisplay(display x11fwd.Display) bool {
	if display.Network != "tcp" {
		return false
	}
	manager := state.x11RemoteManager()
	manager.mu.Lock()
	active := manager.server != nil
	mode, number := manager.mode, manager.display
	manager.mu.Unlock()
	if !active || mode == x11RemoteOff || display.Number != number {
		return false
	}
	host := display.Host
	if host == "" {
		// DISPLAY=":N" on Windows names localhost.
		host = "localhost"
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}
	if mode == x11RemoteLocal {
		return false
	}
	return isLocalAddress(host, ip)
}

// isLocalAddress reports whether host names an address of this computer.
func isLocalAddress(host string, ip net.IP) bool {
	var candidates []net.IP
	if ip != nil {
		candidates = []net.IP{ip}
	} else {
		resolved, err := net.LookupIP(host)
		if err != nil {
			return false
		}
		candidates = resolved
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		network, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		for _, candidate := range candidates {
			if network.IP.Equal(candidate) {
				return true
			}
		}
	}
	return false
}

// stop closes the listener and forgets its configuration, returning the
// requests still waiting for an answer so the caller can deny them.
func (m *x11RemoteManager) stop() []*x11AccessAsk {
	m.mu.Lock()
	m.generation++
	listener := m.server
	m.server = nil
	m.mode = x11RemoteOff
	m.display = 0
	pending := make([]*x11AccessAsk, 0, len(m.pending))
	for _, ask := range m.pending {
		pending = append(pending, ask)
	}
	m.pending = make(map[string]*x11AccessAsk)
	m.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	return pending
}

func (m *x11RemoteManager) apply(config x11RemoteConfig) ([]*x11AccessAsk, *x11RemoteError) {
	allowed := make(map[string]bool, len(config.allowed))
	for _, host := range config.allowed {
		allowed[host] = true
	}
	m.mu.Lock()
	if m.server != nil && m.mode == config.mode && m.display == config.display {
		m.allowed = allowed
		m.mu.Unlock()
		return nil, nil
	}
	m.mu.Unlock()

	pending := m.stop()
	if config.mode == x11RemoteOff {
		m.forgetAuthorityFile()
		return pending, nil
	}
	var cookie [16]byte
	if _, err := rand.Read(cookie[:]); err != nil {
		m.forgetAuthorityFile()
		return pending, &x11RemoteError{kind: x11RemoteErrCookie, path: config.authorityPath, detail: err.Error()}
	}
	hostname, _ := os.Hostname()
	if err := x11fwd.WriteXauthority(config.authorityPath, x11fwd.CookieEntries(config.display, cookie, hostname)); err != nil {
		m.forgetAuthorityFile()
		return pending, &x11RemoteError{kind: x11RemoteErrCookie, path: config.authorityPath, detail: err.Error()}
	}
	m.mu.Lock()
	m.generation++
	generation := m.generation
	m.allowed = allowed
	m.authorityPath = config.authorityPath
	m.mu.Unlock()
	listener, err := x11fwd.ListenTCP(x11fwd.TCPConfig{
		Display: config.display, LoopbackOnly: config.mode == x11RemoteLocal, Cookie: cookie,
		Authorize: func(remote net.IP) bool { return m.authorize(generation, remote) },
		Serve:     m.serve, Listen: config.listen,
	})
	if err != nil {
		m.mu.Lock()
		m.generation++
		m.mu.Unlock()
		m.forgetAuthorityFile()
		return pending, &x11RemoteError{kind: x11RemoteErrBind, port: x11PortBase + config.display, detail: err.Error()}
	}
	m.mu.Lock()
	m.server = listener
	m.mode = config.mode
	m.display = config.display
	m.mu.Unlock()
	return pending, nil
}

// forgetAuthorityFile removes the cookie file the listener last wrote.
func (m *x11RemoteManager) forgetAuthorityFile() {
	m.mu.Lock()
	path := m.authorityPath
	m.authorityPath = ""
	m.mu.Unlock()
	if path != "" {
		_ = os.Remove(path)
	}
}

func (m *x11RemoteManager) shutdown() {
	pending := m.stop()
	for _, ask := range pending {
		if ask.state != nil {
			ask.state.dropX11Ask(ask)
		} else {
			ask.answer(false)
		}
	}
	m.forgetAuthorityFile()
}

// targetState picks the window whose built-in server shows the windows of a
// TCP client: the group's first open window, or the only window of a manager
// without a group.
func (m *x11RemoteManager) targetState() *State {
	if m.group == nil {
		if m.owner != nil && !m.owner.callbacksClosed.Load() {
			return m.owner
		}
		return nil
	}
	m.group.mu.Lock()
	members := append([]*State(nil), m.group.members...)
	m.group.mu.Unlock()
	for _, member := range members {
		if !member.callbacksClosed.Load() {
			return member
		}
	}
	return nil
}

// serve hands an authorized TCP client to the built-in display server of the
// window that shows X11 windows.
func (m *x11RemoteManager) serve(setup []byte, conn io.ReadWriteCloser) {
	target := m.targetState()
	if target == nil {
		conn.Close()
		return
	}
	target.x11Builtin().Serve(setup, conn)
}

// allow remembers an address the user allowed for this listener.
func (m *x11RemoteManager) allow(address string) {
	m.mu.Lock()
	m.allowed[address] = true
	m.mu.Unlock()
}

// finishAsk forgets a settled question so a later connection from the same
// address asks again.
func (m *x11RemoteManager) finishAsk(address string, ask *x11AccessAsk) {
	m.mu.Lock()
	if m.pending[address] == ask {
		delete(m.pending, address)
	}
	m.mu.Unlock()
}

// authorize decides a connection from another computer. An allowed address is
// admitted at once. Any other asks the user once: connections from the same
// address while the question is open wait for the same answer.
func (m *x11RemoteManager) authorize(generation uint64, remote net.IP) bool {
	address := remote.String()
	m.mu.Lock()
	if m.generation != generation {
		m.mu.Unlock()
		return false
	}
	if m.allowed[address] {
		m.mu.Unlock()
		return true
	}
	ask := m.pending[address]
	fresh := false
	if ask == nil {
		ask = &x11AccessAsk{ip: address, manager: m, done: make(chan struct{})}
		m.pending[address] = ask
		fresh = true
	}
	m.mu.Unlock()
	if !fresh {
		<-ask.done
		return ask.allow
	}

	target := m.targetState()
	if target == nil {
		m.finishAsk(address, ask)
		ask.answer(false)
		return false
	}
	// Enqueue under the manager lock so a concurrent stop either sees the ask
	// in pending or stops it from being queued at all.
	m.mu.Lock()
	queued := false
	if m.generation == generation {
		ask.state = target
		target.x11Access.mu.Lock()
		target.x11Access.queue = append(target.x11Access.queue, ask)
		target.x11Access.mu.Unlock()
		queued = true
	} else {
		delete(m.pending, address)
	}
	m.mu.Unlock()
	if !queued {
		ask.answer(false)
		return false
	}
	target.wakeForX11Access()
	<-ask.done
	return ask.allow
}

// x11AccessAsk is one "allow this device?" question. Its answer is delivered
// by closing done, so every connection waiting on the same address sees it.
type x11AccessAsk struct {
	ip      string
	manager *x11RemoteManager
	state   *State
	done    chan struct{}
	allow   bool
	once    sync.Once
}

func (ask *x11AccessAsk) answer(allow bool) {
	ask.once.Do(func() {
		ask.allow = allow
		close(ask.done)
	})
}

type x11AccessState struct {
	mu       sync.Mutex
	queue    []*x11AccessAsk
	current  *x11AccessAsk
	remember bool
}

func (state *State) wakeForX11Access() {
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	} else if state.options.Post != nil {
		state.options.Post(state.Wake)
	}
}

func (state *State) nextX11AccessAsk() *x11AccessAsk {
	state.x11Access.mu.Lock()
	defer state.x11Access.mu.Unlock()
	if len(state.x11Access.queue) == 0 {
		return nil
	}
	ask := state.x11Access.queue[0]
	state.x11Access.queue = state.x11Access.queue[1:]
	if len(state.x11Access.queue) == 0 {
		state.x11Access.queue = nil
	}
	return ask
}

// dropX11Ask removes a question from the window that was showing it and
// answers it "no".
func (state *State) dropX11Ask(ask *x11AccessAsk) {
	if state.x11Access.current == ask {
		state.x11Access.current = nil
		if state.modal == modalX11Access {
			state.modal = modalNone
		}
	} else {
		state.x11Access.mu.Lock()
		for index, queued := range state.x11Access.queue {
			if queued == ask {
				state.x11Access.queue = append(state.x11Access.queue[:index], state.x11Access.queue[index+1:]...)
				break
			}
		}
		state.x11Access.mu.Unlock()
	}
	ask.answer(false)
}

// releaseX11Access denies the questions the stopped listener can no longer
// answer, here and in any other window of the group that showed one.
func (state *State) releaseX11Access(manager *x11RemoteManager, pending []*x11AccessAsk) {
	for _, ask := range pending {
		manager.finishAsk(ask.ip, ask)
		if ask.state != nil && ask.state != state {
			ask.state.dropX11Ask(ask)
		} else {
			state.dropX11Ask(ask)
		}
	}
	if current := state.x11Access.current; current != nil && current.manager == manager {
		manager.finishAsk(current.ip, current)
		state.dropX11Ask(current)
	}
	state.x11Access.mu.Lock()
	var dropped []*x11AccessAsk
	kept := state.x11Access.queue[:0]
	for _, ask := range state.x11Access.queue {
		if ask.manager == manager {
			dropped = append(dropped, ask)
		} else {
			kept = append(kept, ask)
		}
	}
	state.x11Access.queue = kept
	state.x11Access.mu.Unlock()
	for _, ask := range dropped {
		manager.finishAsk(ask.ip, ask)
		ask.answer(false)
	}
}

// closeX11Access denies everything this window was still asking when it closes.
func (state *State) closeX11Access() {
	state.x11Access.mu.Lock()
	queue := state.x11Access.queue
	state.x11Access.queue = nil
	state.x11Access.mu.Unlock()
	for _, ask := range queue {
		ask.manager.finishAsk(ask.ip, ask)
		ask.answer(false)
	}
	if current := state.x11Access.current; current != nil {
		state.x11Access.current = nil
		current.manager.finishAsk(current.ip, current)
		current.answer(false)
	}
}

// settleX11Access answers the question on screen.
func (state *State) settleX11Access(allow bool) {
	ask := state.x11Access.current
	if ask == nil {
		return
	}
	state.x11Access.current = nil
	ask.manager.finishAsk(ask.ip, ask)
	ask.answer(allow)
}

// rememberX11Host puts a device the user chose to remember on the allow list.
func (state *State) rememberX11Host(host string) {
	hosts := append(append([]string(nil), state.x11AllowedHosts...), host)
	state.x11AllowedHosts = cleanX11AllowedHosts(hosts)
	state.x11RemoteManager().allow(host)
	state.save()
}

func (state *State) beginX11DisplayEdit() {
	state.x11DisplayEdit.begin(state.x11Display, 0)
}

func (state *State) commitX11DisplayEdit() {
	display, ok := state.x11DisplayEdit.commit()
	if !ok || !validX11Display(display) {
		state.showActionWarning(state.messages.X11RemoteDisplay, state.messages.ErrX11DisplayInvalid)
		return
	}
	if display != state.x11Display {
		state.x11Display = display
		state.applyX11RemoteAccess()
		state.save()
	}
}

// paintX11RemoteSettings declares the Connection page's X11 remote access
// rows: the reach of the built-in server's TCP port, the display number that
// sets the port, how local programs connect, and the devices already allowed.
func (state *State) paintX11RemoteSettings(page *settingsPage) {
	m := state.messages
	page.editing("x11_server")
	settingsChoiceRow(page, m.X11Server, m.X11ServerDescription, &state.x11Server, settingsX11ServerChoices[:], state.settingsX11ServerLabel,
		func() { state.save() }, nil)
	description := ""
	switch state.x11RemoteMode {
	case x11RemoteLocal:
		description = m.X11RemoteLocalDescription
	case x11RemoteLAN:
		description = m.X11RemoteLANDescription
	}
	page.editing("x11_remote_access")
	settingsChoiceRow(page, m.X11RemoteAccess, description, &state.x11RemoteMode, settingsX11RemoteAccessChoices[:], state.settingsX11RemoteLabel,
		func() { state.applyX11RemoteAccess(); state.save() }, nil)
	if state.x11RemoteMode == x11RemoteOff {
		return
	}
	port := x11PortBase + state.x11Display
	page.editing("x11_display")
	page.lineWith(m.X11RemoteDisplay, fmt.Sprintf(m.X11RemoteDisplayDescriptionFmt, port), 84, func() {
		state.x11DisplayEdit.declare(hitSettingsX11Display, m.X11RemoteDisplay, 84, state.x11Display, 0)
	})
	if err := state.x11RemoteErr; err != nil {
		detail := fmt.Sprintf(m.X11RemoteBindErrorFmt, err.port, err.detail)
		if err.kind == x11RemoteErrCookie {
			detail = fmt.Sprintf(m.X11RemoteCookieErrorFmt, err.path, err.detail)
		}
		page.hintRow(detail)
	} else {
		page.hintRow(fmt.Sprintf(m.X11RemoteWarningFmt, port))
		page.hintRow(fmt.Sprintf(m.X11RemoteCookieHintFmt, state.x11Display, state.x11AuthorityPath()))
	}
	if len(state.x11AllowedHosts) > 0 {
		page.editing("x11_allowed_hosts")
		page.actionRow(m.X11RemoteAllowedDevices, strings.Join(state.x11AllowedHosts, ", "), false,
			components.ButtonAction{ID: hitSettingsX11ForgetAccess, Label: m.X11RemoteForgetDevices, Variant: components.ButtonDefault})
	}
}

func (state *State) clickX11Access(id gfx.ID) {
	switch id {
	case hitX11AccessRemember:
		state.x11Access.remember = !state.x11Access.remember
	case hitX11AccessDismiss, hitX11AccessClose, hitX11AccessDeny:
		state.closeModal()
		state.showNextPrompt()
	case hitX11AccessAllow:
		ask := state.x11Access.current
		remember := state.x11Access.remember
		if ask != nil && remember {
			// Admit the device before the waiting connection is released, so a
			// connection arriving at that instant cannot open a second question.
			ask.manager.allow(ask.ip)
		}
		state.settleX11Access(true)
		if ask != nil && remember {
			state.rememberX11Host(ask.ip)
		}
		state.closeModal()
		state.showNextPrompt()
	}
}

// x11AccessKey makes Escape deny and Enter on Allow answer the question.
func (state *State) x11AccessKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalX11Access || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.clickX11Access(hitX11AccessDeny)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key == gfx.KeyEnter && event.Target == hitX11AccessAllow {
		state.clickX11Access(hitX11AccessAllow)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

var x11AccessHits = tree.Feature("x11-access")

var (
	hitX11AccessDismiss  = tree.ID(x11AccessHits, "dismiss")
	hitX11AccessClose    = tree.ID(x11AccessHits, "close")
	hitX11AccessDeny     = tree.ID(x11AccessHits, "deny")
	hitX11AccessAllow    = tree.ID(x11AccessHits, "allow")
	hitX11AccessRemember = tree.ID(x11AccessHits, "remember")
)

func (state *State) declareX11AccessDialog() {
	m := state.messages
	ask := state.x11Access.current
	ip := ""
	if ask != nil {
		ip = ask.ip
	}
	description := fmt.Sprintf(m.X11AccessDescriptionFmt, ip)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, description, dialogCheckRowHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.X11AccessTitle, Description: description, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitX11AccessDismiss, CloseID: hitX11AccessClose, InitialFocusID: hitX11AccessDeny,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			state.declareDialogCheck(hitX11AccessRemember, m.X11AccessRemember, state.x11Access.remember, dialogCheckGapAbove, dialogCheckGapBelow)
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitX11AccessDeny, Label: m.X11AccessDeny, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitX11AccessAllow, Label: m.X11AccessAllow, Variant: components.ButtonPrimary},
		)
	})
}
