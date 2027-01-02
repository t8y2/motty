package workbench

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/muxsession"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

// muxPanelHits is the place of the controls the multiplexer panel declares.
var muxPanelHits = tree.Feature("mux-panel")

var (
	hitMuxToggle  = tree.ID(muxPanelHits, "toggle")
	hitMuxDivider = tree.ID(muxPanelHits, "divider")
	hitMuxSearch  = tree.ID(muxPanelHits, "search")
)

// The multiplexer panel lists the tmux, Zellij or Herdr sessions of the host the
// active terminal belongs to, and opens, renames and ends them. Like the session
// manager it is the window's, not a workspace's: it follows whichever terminal
// is on show. The commands run on the terminal's own authenticated connection,
// without the sudo switch (a session belongs to the account that started it),
// and only when the panel asks: opening it, switching programs, the refresh
// button, or after an action. There is no polling.
const (
	muxPanelDefaultWidth = float32(300)
	muxPanelMinWidth     = float32(240)
	muxPanelMaxWidth     = float32(480)
	muxPanelMaxShare     = float32(0.45)
	// muxPanelMinFrame is the content width below which the panel is not shown.
	muxPanelMinFrame = float32(760)
	muxPanelHeader   = float32(40)
	muxRowHeight     = float32(52)
	muxOutputLimit   = 256 << 10
)

// muxLoginWait is how long a list waits for its host to accept the shell
// before its own time limit starts. Tests shorten it.
var muxLoginWait = time.Minute

// muxPanel is the panel's window state. The sessions it lists are kept per host
// and program, so switching tabs between two terminals of one host shows that
// host's list at once, while it is read again (muxTerminalSwitched).
type muxPanel struct {
	open     bool
	width    float32
	resizing bool
	kind     muxsession.Kind
	search   ui.Field
	list     ui.ListState
	hosts    map[muxHostKey]*muxHostView
	rows     []int
	// opening holds while a session's tab opens: the tab is on the host
	// whose list was just read, so showing it or connecting it does not ask
	// for the list again.
	opening bool
	// loggingIn holds the terminals whose list waits for the host to accept
	// the shell, with the connection it waits on (awaitMuxLogin).
	loggingIn map[uint32]muxCommandGate
	// waitedLogin holds the terminals whose wait is over, with its connection:
	// their list is read from then on without waiting again.
	waitedLogin map[uint32]muxCommandGate
}

// muxHostKey names the host whose sessions a list holds: the saved host, or
// for a target typed into the search, the account and server it reached, which
// no saved host ID stands for.
type muxHostKey struct {
	hostID        uint32
	catalog       string
	user, address string
	port          uint16
	jumpPath      string
}

// muxSharedKeyOf names session's host the same way in every window: a saved host
// by its catalog id, as the number HostID is a window's own.
func muxSharedKeyOf(session *Session) muxHostKey {
	if session.host.CatalogID != "" {
		return muxHostKey{catalog: session.host.CatalogID}
	}
	return muxHostKey{user: session.host.User, address: session.host.Address, port: session.host.Port, jumpPath: session.jumpPath}
}

func muxKeyOf(session *Session) muxHostKey {
	if session.HostID != 0 {
		return muxHostKey{hostID: session.HostID}
	}
	return muxHostKey{user: session.host.User, address: session.host.Address, port: session.host.Port, jumpPath: session.jumpPath}
}

type muxHostView struct {
	kinds [len(muxsession.Kinds)]muxKindData
}

// muxKindData is one program's last reading on one host.
type muxKindData struct {
	sessions []muxsession.Session
	loaded   bool
	loading  bool
	// stale marks a list that may be older than the host's. It stays on show
	// while it is read again; a reading already on its way when the list went
	// stale is followed by a fresh one.
	stale   bool
	missing bool
	err     string
	serial  uint32
}

func (panel *muxPanel) view(host muxHostKey) *muxHostView {
	if panel.hosts == nil {
		panel.hosts = make(map[muxHostKey]*muxHostView)
	}
	view := panel.hosts[host]
	if view == nil {
		view = new(muxHostView)
		panel.hosts[host] = view
	}
	return view
}

// muxHost reports whether a session's host can have multiplexer sessions: an
// SSH server, saved or typed into the search, that is not reached over mosh,
// is not kept to its interactive session and is not a Windows host; a WSL
// distribution; or a terminal on this computer unless that computer runs
// Windows, where tmux lives only in a distribution.
func muxHost(session *Session) bool {
	if session == nil {
		return false
	}
	if session.isLocal() {
		return runtime.GOOS != "windows" || session.wslDistro() != ""
	}
	return session.hasServer() && !session.host.probesDisabled() && session.host.System != sshconn.SystemWindows
}

// muxOffered is muxHost for a terminal that is connected now.
func muxOffered(session *Session) bool {
	return muxHost(session) && session.conn != nil && !session.disconnected &&
		session.phase == sshconn.PhaseConnected
}

// muxSession is the terminal the panel lists for, or nil outside the terminal.
func (state *State) muxSession() *Session {
	if !state.terminalPage() {
		return nil
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return session
}

func (state *State) muxPanelWidth(frameWidth float32) float32 {
	width := state.mux.width
	if width <= 0 {
		width = muxPanelDefaultWidth
	}
	return min(max(width, muxPanelMinWidth), min(muxPanelMaxWidth, frameWidth*muxPanelMaxShare))
}

func (state *State) muxPanelVisible() bool {
	if !state.terminalPage() {
		return false
	}
	plan, _ := state.panelPlan(sidePanelMux, state.viewport)
	return plan.docked(sidePanelMux)
}

func (state *State) toggleMuxPanel() {
	panel := &state.mux
	panel.open = !panel.open
	panel.resizing = false
	if panel.open && state.panelInWorkspaceDock(sidePanelMux) {
		state.reconcileWorkspacePanels(state.viewport, sidePanelMux)
	}
	state.refitForPanelEdge()
	if panel.open {
		// A list read before the panel was closed may be old: every one is read
		// again, the one on show now.
		for _, view := range panel.hosts {
			for index := range view.kinds {
				view.kinds[index].stale = true
			}
		}
		state.syncMux()
	}
	state.save()
}

// refitForPanelEdge gives the terminals the room the panel left them.
func (state *State) refitForPanelEdge() {
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

func (state *State) clickMux(id gfx.ID) bool {
	if id != hitMuxToggle {
		return false
	}
	state.toggleMuxPanel()
	return true
}

// closeMuxPanel closes the panel without saving, for the terminal-only window.
func (state *State) closeMuxPanel() {
	if state.mux.open {
		state.mux.open, state.mux.resizing = false, false
		state.refitForPanelEdge()
	}
}

// muxRunner is where a session's multiplexer commands run. The sudo switch is
// not applied: a session belongs to the account that started it.
// muxCommandGate is a connection whose commands wait for its shell to be
// accepted before they start (sshconn.Conn.CommandReady).
type muxCommandGate interface {
	CommandReady(context.Context) error
}

func muxRunner(session *Session) remotestats.DetailRunner {
	if session.isLocal() {
		return commandRunnerFor(session)
	}
	return session.conn
}

// muxData is the reading the panel shows for the active terminal's host.
func (state *State) muxData(session *Session) *muxKindData {
	return &state.mux.view(muxKeyOf(session)).kinds[state.mux.kind]
}

// syncMux reads the sessions of the terminal on show when the panel has none
// for its host and program, or the one it has is stale. It runs at the moments that can change what is on
// show: opening the panel, choosing a program, and switching terminals. The
// declaration never starts a reading: a paint is not an event.
func (state *State) syncMux() {
	if !state.mux.open {
		return
	}
	if session := state.muxSession(); muxOffered(session) {
		if data := state.muxData(session); !data.loaded || data.stale {
			state.refreshMux(session)
		}
	}
}

// muxConnected reads the sessions of a terminal that has just connected, when
// it is the one the open panel shows. A new tab is on show from the moment it
// is dialed, when syncMux has nothing to list yet, and nothing else would ask
// again once it connects. A tab dialed again in place reaches a server whose
// sessions may have changed while it was away, so the list read before is read
// again too, staying on show meanwhile.
func (state *State) muxConnected(session *Session) {
	if !state.mux.open || state.mux.opening || state.muxSession() != session || !muxOffered(session) {
		return
	}
	view := state.mux.view(muxKeyOf(session))
	for index := range view.kinds {
		view.kinds[index].stale = true
	}
	state.syncMux()
}

// muxTerminalSwitched reads the list of the terminal now on show again. A list
// is kept per host, so the one on show may have been read from another
// terminal some time ago, and sessions ended since (from a terminal, or by
// their own last program) would still be offered. The old list stays on show
// while the new one is read.
func (state *State) muxTerminalSwitched() {
	if !state.mux.open || state.mux.opening {
		return
	}
	if session := state.muxSession(); muxOffered(session) {
		state.muxData(session).stale = true
	}
	state.syncMux()
}

// refreshMux reads the active program's sessions off the window thread. While
// a reading is on its way it only marks the list stale: the reading on its way
// may have been asked for before what made the list old, so a fresh one follows
// it.
func (state *State) refreshMux(session *Session) {
	if !muxOffered(session) {
		return
	}
	data := state.muxData(session)
	if data.loading {
		data.stale = true
		return
	}
	if state.awaitMuxLogin(session) {
		return
	}
	data.stale = false
	state.readMux(session, state.mux.kind, nil)
}

// pruneMuxLogins forgets the login waits of terminals that are gone or have
// been dialed again since: the connections they name are not held on to.
func (state *State) pruneMuxLogins() {
	for _, waits := range []map[uint32]muxCommandGate{state.mux.loggingIn, state.mux.waitedLogin} {
		for id, gate := range waits {
			session, ok := state.sessionByIDPointer(id)
			if !ok {
				delete(waits, id)
				continue
			}
			if now, _ := muxRunner(session).(muxCommandGate); now != gate {
				delete(waits, id)
			}
		}
	}
}

// forgetMuxLogin drops a closed terminal's login waits.
func (state *State) forgetMuxLogin(id uint32) {
	delete(state.mux.loggingIn, id)
	delete(state.mux.waitedLogin, id)
}

// muxAwaitingLogin reports whether the terminal's list waits for its host to
// accept the shell. The list is loading then, as far as the panel shows it.
func (state *State) muxAwaitingLogin(session *Session) bool {
	if session == nil {
		return false
	}
	waiting, ok := state.mux.loggingIn[session.ID]
	if !ok {
		return false
	}
	gate, _ := muxRunner(session).(muxCommandGate)
	return waiting == gate
}

// awaitMuxLogin holds a list back while the terminal's host has not accepted
// its shell yet, and reports whether it did. A host slow to log the user in
// holds every command until then, which can take most of a list's time limit:
// the list would fail on a host that answers it at once. The wait is the
// terminal's own and holds nothing of the host's, so another terminal on the
// same host lists it meanwhile. Once the shell is accepted, or after
// muxLoginWait, the list is read if this terminal is still the one on show:
// read, not waited for again, so a shell that never comes ends in the list's
// own error. A terminal no longer on show has its list marked stale.
func (state *State) awaitMuxLogin(session *Session) bool {
	gate, ok := muxRunner(session).(muxCommandGate)
	if !ok {
		return false
	}
	state.pruneMuxLogins()
	if waiting, ok := state.mux.loggingIn[session.ID]; ok && waiting == gate {
		return true
	}
	if state.mux.waitedLogin[session.ID] == gate {
		return false
	}
	// A context that is done already asks without waiting: a shell accepted
	// already, or a connection that is gone, answers something else, and the
	// list reads, or fails, at once.
	now, done := context.WithCancel(context.Background())
	done()
	if err := gate.CommandReady(now); !errors.Is(err, context.Canceled) {
		return false
	}
	if state.mux.loggingIn == nil {
		state.mux.loggingIn = map[uint32]muxCommandGate{}
	}
	// A wait on a connection the terminal has since dialed again in place is
	// superseded: its end reads nothing.
	state.mux.loggingIn[session.ID] = gate
	sessionID := session.ID
	go func() {
		login, stop := context.WithTimeout(context.Background(), muxLoginWait)
		_ = gate.CommandReady(login)
		stop()
		state.aiPost(func(state *State) {
			if state.mux.loggingIn[sessionID] != gate {
				return
			}
			delete(state.mux.loggingIn, sessionID)
			current, ok := state.sessionByIDPointer(sessionID)
			if !ok {
				delete(state.mux.waitedLogin, sessionID)
				return
			}
			if state.mux.waitedLogin == nil {
				state.mux.waitedLogin = map[uint32]muxCommandGate{}
			}
			state.mux.waitedLogin[sessionID] = gate
			if !muxOffered(current) {
				return
			}
			data := state.muxData(current)
			if !state.mux.open || state.muxSession() != current || data.loading {
				data.stale = true
				return
			}
			if now, _ := muxRunner(current).(muxCommandGate); now != gate {
				// Dialed again since: the new connection's login is its own.
				state.refreshMux(current)
				return
			}
			data.stale = false
			state.readMux(current, state.mux.kind, nil)
		})
	}()
	return true
}

// muxReading is what one run of the list command answered.
type muxReading struct {
	listing  muxsession.Listing
	output   []byte
	err      error
	parseErr error
}

// complete reports whether the reading holds every session the host has, so a
// session it does not hold is gone. A failed or cut-short listing is not.
func (reading muxReading) complete() bool {
	return reading.err == nil && reading.parseErr == nil && reading.listing.Complete
}

// readMux runs the list command of one program off the window thread, records
// its answer unless a later reading was asked for meanwhile, and hands the
// answer to done, if any, on the window thread.
func (state *State) readMux(session *Session, kind muxsession.Kind, done func(*State, muxReading)) {
	host, runner := muxKeyOf(session), muxRunner(session)
	data := &state.mux.view(host).kinds[kind]
	data.serial++ // a reading already on its way is older than this one
	serial := data.serial
	data.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		output, err := runner.RunCommand(ctx, kind.ListCommand(), muxOutputLimit)
		cancel()
		listing, parseErr := muxsession.ReadList(kind, output)
		reading := muxReading{listing: listing, output: output, err: err, parseErr: parseErr}
		state.aiPost(func(state *State) {
			if view := state.mux.hosts[host]; view != nil && view.kinds[kind].serial == serial {
				data := &view.kinds[kind]
				state.storeMuxReading(data, reading)
				if data.stale {
					state.syncMux()
				}
			}
			if done != nil {
				done(state, reading)
			}
		})
	}()
}

// storeMuxReading records what one run of the list command answered. A list
// that could not be read leaves the one on show: it says nothing about the
// sessions that list holds.
func (state *State) storeMuxReading(data *muxKindData, reading muxReading) {
	data.loading, data.loaded, data.missing, data.err = false, true, false, ""
	m := state.messages.Mux
	switch {
	case errors.Is(reading.parseErr, muxsession.ErrNotInstalled):
		data.missing, data.sessions = true, nil
	case reading.err != nil && len(reading.output) == 0:
		data.err = fmt.Sprintf(m.ErrorFmt, state.remoteErrorText(reading.err))
	case reading.parseErr != nil:
		data.err = fmt.Sprintf(m.ErrorFmt, reading.parseErr)
	case !reading.listing.Complete:
		problem := reading.listing.Problem
		if problem == "" && reading.err != nil {
			problem = state.remoteErrorText(reading.err)
		}
		data.err = fmt.Sprintf(m.ErrorFmt, cmp.Or(problem, m.Incomplete))
		if len(data.sessions) == 0 {
			data.sessions = reading.listing.Sessions
		}
	default:
		data.sessions = reading.listing.Sessions
	}
}

// muxFilter lists the sessions the search lets through.
func (state *State) muxFilter(sessions []muxsession.Session) []int {
	panel := &state.mux
	panel.rows = panel.rows[:0]
	words := strings.Fields(strings.ToLower(panel.search.Text()))
	for index, session := range sessions {
		name := strings.ToLower(session.Name)
		match := true
		for _, word := range words {
			match = match && strings.Contains(name, word)
		}
		if match {
			panel.rows = append(panel.rows, index)
		}
	}
	return panel.rows
}

// openMuxSession opens a session in a new tab of the host, on the connection the
// terminal already has: attaching to a live one, or bringing back an ended one.
// An empty name starts a new session the program names.
func (state *State) openMuxSession(session *Session, kind muxsession.Kind, name string, create bool) {
	if !muxOffered(session) {
		return
	}
	if create {
		state.openMuxTab(session, kind, name, true)
		return
	}
	// The list on show may be older than the host's: another terminal may have
	// ended the session since it was read. Attaching to a session that is gone
	// opens a tab whose one command fails at once and that can never be used
	// again, so the list is read again first. Only a complete list can say the
	// session is gone; any other answer leaves it to the attach.
	sessionID := session.ID
	state.readMux(session, kind, func(state *State, reading muxReading) {
		current, ok := state.sessionByIDPointer(sessionID)
		if !ok || !muxOffered(current) {
			return
		}
		if reading.complete() && !muxListed(reading.listing.Sessions, name) {
			state.showActionError(state.messages.Mux.ActionFailed, fmt.Sprintf(state.messages.Mux.GoneFmt, name))
			return
		}
		state.openMuxTab(current, kind, name, false)
	})
}

// muxListed reports whether a reading still holds the session called name.
func muxListed(sessions []muxsession.Session, name string) bool {
	for _, entry := range sessions {
		if entry.Name == name {
			return true
		}
	}
	return false
}

// openMuxTab opens the tab that attaches to, or creates, the session. An attach
// follows the reading that found the session, which is the list the panel
// shows: the tab asks for no other. A new session is not on any list yet, so
// the list is read once the tab is open.
func (state *State) openMuxTab(session *Session, kind muxsession.Kind, name string, create bool) {
	command := kind.AttachCommand(name)
	if create {
		command = kind.NewCommand(name)
	}
	err := func() error {
		state.mux.opening = true
		// The multiplexer runs on the host, so the tab reaches the host's files.
		state.pendingCommandSeesHostFiles = true
		// A named session can be attached to again when the tab's connection
		// drops; one the program names itself cannot be found again.
		state.pendingMux = pendingMuxTab{kind: kind, name: name, source: session.ID, host: muxSharedKeyOf(session)}
		defer func() {
			state.mux.opening, state.pendingCommandSeesHostFiles, state.pendingMux = false, false, pendingMuxTab{}
		}()
		return state.openCommandTab(session, name, command)
	}()
	if err != nil {
		state.showActionError(state.messages.Mux.ActionFailed, err.Error())
		return
	}
	if created := state.muxSession(); create && created != nil {
		state.refreshMux(created)
	}
}

// runMuxCommand runs one management command and reads the list again once it is
// done, whether or not it worked: a failure may mean the list was already stale.
func (state *State) runMuxCommand(session *Session, command string) {
	state.runMuxCommandThen(session, command, nil)
}

// runMuxCommandThen is runMuxCommand that also calls done, on the UI thread,
// once the command has succeeded.
func (state *State) runMuxCommandThen(session *Session, command string, done func(*State)) {
	if !muxOffered(session) || command == "" {
		return
	}
	kind, host, runner := state.mux.kind, muxKeyOf(session), muxRunner(session)
	sessionID := session.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		defer cancel()
		output, err := runner.RunCommand(ctx, command, muxOutputLimit)
		state.aiPost(func(state *State) {
			if err != nil {
				detail, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
				if detail == "" {
					detail = state.remoteErrorText(err)
				}
				state.showActionError(state.messages.Mux.ActionFailed, detail)
			} else if done != nil {
				done(state)
			}
			if current, ok := state.sessionByIDPointer(sessionID); ok && muxKeyOf(current) == host && state.mux.kind == kind {
				state.refreshMux(current)
			}
		})
	}()
}

// muxNameError says what is wrong with a name the user typed, or "".
func (state *State) muxNameError(kind muxsession.Kind, name string, sessions []muxsession.Session, own string) string {
	m := state.messages.Mux
	switch {
	case !muxsession.ValidName(name):
		return m.NameInvalid
	case !kind.ValidNameFor(name):
		return m.NameInvalidTmux
	}
	for _, session := range sessions {
		if session.Name == name && name != own {
			return m.NameExists
		}
	}
	return ""
}

func (state *State) openMuxNewForm(session *Session) {
	kind, m := state.mux.kind, state.messages.Mux
	sessions := state.muxData(session).sessions
	sessionID := session.ID
	state.openForm(formDialog{
		title: m.New, submit: m.Create,
		run: func(state *State, form *formDialog) string {
			name := strings.TrimSpace(form.value(0))
			if name != "" {
				if message := state.muxNameError(kind, name, sessions, ""); message != "" {
					return message
				}
			}
			if current, ok := state.sessionByIDPointer(sessionID); ok && state.mux.kind == kind {
				state.openMuxSession(current, kind, name, true)
			}
			return ""
		},
	}, formField{label: m.Name, placeholder: m.NamePlaceholder})
}

func (state *State) openMuxRenameForm(session *Session, entry muxsession.Session) {
	kind, m := state.mux.kind, state.messages.Mux
	sessions := state.muxData(session).sessions
	sessionID := session.ID
	form := state.openForm(formDialog{
		title: m.RenameTitle, submit: m.RenameSubmit,
		run: func(state *State, form *formDialog) string {
			name := strings.TrimSpace(form.value(0))
			if message := state.muxNameError(kind, name, sessions, entry.Name); message != "" {
				return message
			}
			if name != entry.Name {
				if current, ok := state.sessionByIDPointer(sessionID); ok && state.mux.kind == kind {
					host := muxSharedKeyOf(current)
					state.runMuxCommandThen(current, kind.RenameCommand(entry.Name, name), func(state *State) {
						state.renameMuxTabs(host, kind, entry.Name, name)
					})
				}
			}
			return ""
		},
	}, formField{label: m.Name})
	form.set(0, entry.Name)
}

func (state *State) askEndMuxSession(session *Session, entry muxsession.Session) {
	kind, m := state.mux.kind, state.messages.Mux
	sessionID := session.ID
	title, body, submit := m.EndTitle, fmt.Sprintf(m.EndFmt, entry.Name), m.EndSubmit
	if entry.Exited {
		title, body, submit = m.RemoveTitle, fmt.Sprintf(m.RemoveFmt, entry.Name), m.Remove
	}
	state.openForm(formDialog{
		title: title, description: body, submit: submit, danger: true,
		run: func(state *State, _ *formDialog) string {
			if current, ok := state.sessionByIDPointer(sessionID); ok && state.mux.kind == kind {
				state.runMuxCommand(current, kind.EndCommand(entry))
			}
			return ""
		},
	})
}

// muxSubtitle is the second line of a session's row: what the program says
// about it, in the words the program uses.
func (state *State) muxSubtitle(kind muxsession.Kind, session muxsession.Session) string {
	m := state.messages.Mux
	var parts []string
	if session.Exited {
		parts = append(parts, m.Ended)
	}
	switch {
	case session.Windows == 1:
		parts = append(parts, m.WindowOne)
	case session.Windows > 1:
		parts = append(parts, fmt.Sprintf(m.WindowsFmt, session.Windows))
	}
	if session.Active != "" && session.Active != session.Name {
		parts = append(parts, session.Active)
	}
	if session.Age != "" {
		parts = append(parts, fmt.Sprintf(m.AgeFmt, session.Age))
	}
	return strings.Join(parts, " · ")
}

// muxRailTool is the rail's entry for the panel: offered for a terminal on an
// SSH host that can list sessions, lit while the panel is on show.
func (state *State) muxRailTool(session *Session) (barTool, bool) {
	if !muxHost(session) || !state.toolbarVisible(toolbarTerminal, hitMuxToggle) {
		return barTool{}, false
	}
	style := iconButtonQuiet
	if state.muxPanelVisible() {
		style = iconButtonActive
	}
	return barTool{id: hitMuxToggle, icon: iconPanelsTopLeft, hint: state.messages.Mux.Title, style: style, disabled: !muxOffered(session)}, true
}

// pendingMuxTab is the multiplexer session a command tab about to open attaches
// to, and the tab it is opened from.
type pendingMuxTab struct {
	kind   muxsession.Kind
	name   string
	source uint32
	host   muxHostKey
}

// renameMuxTabs follows a rename the panel made into the tabs attached to the
// session, so a tab that attaches again finds it under its new name.
//
// Every window's tabs follow it: a tab moved to another window attaches to the
// same session, and a check there must not take the old name to be gone.
func (state *State) renameMuxTabs(host muxHostKey, kind muxsession.Kind, from, to string) {
	windows := []*State{state}
	if state.options.Group != nil {
		windows = state.options.Group.windows()
	}
	for _, window := range windows {
		for index := range window.sessions {
			tab := &window.sessions[index]
			if tab.muxName == from && tab.muxKind == kind && window.muxTabSharedHost(tab) == host {
				tab.muxName = to
				tab.containerCommand = kind.AttachCommand(to)
			}
		}
	}
}

// muxTabSharedHost is the host a multiplexer tab's session runs on, named as
// muxSharedKeyOf names it so windows can compare it: that of the tab it was
// opened from while that tab is open, whose route the tab, never dialed through
// sshConfigFor, may not carry itself.
//
// The tab keeps the name its source tab gave the host when it opened: a tab
// moved to another window, or whose source tab was closed, still names it so.
func (state *State) muxTabSharedHost(tab *Session) muxHostKey {
	if tab.muxHost != (muxHostKey{}) {
		return tab.muxHost
	}
	if source, ok := state.sessionByIDPointer(tab.muxSource); ok && tab.muxSource != 0 {
		return muxSharedKeyOf(source)
	}
	return muxSharedKeyOf(tab)
}

// reattachMux brings a tab's multiplexer session back after its connection
// ended, when the user asks to connect again. The attach runs on the tab it was
// opened from while that tab is connected, so the host is logged in to again
// only when it has to be; it never connects that other tab itself.
func (state *State) reattachMux(session *Session) {
	borrow, wait := state.muxRedialSource(session)
	if state.muxWaitForSource(session, wait) {
		// The tab it was opened from is coming back: attach on it once it has,
		// rather than log in to the host a second time.
		session.muxManual = true
		state.postponeMuxReconnect(session)
		state.status = state.messages.Mux.Loading
		return
	}
	state.reattachMuxChecked(session, borrow, false)
}

// reattachMuxChecked dials a multiplexer tab again, borrowing the connection of
// tab borrow if that is not 0. Over that connection it first reads the host's
// sessions, as the panel does before it opens one: a session that is gone ends
// the tab for good, saying so, instead of an attach that fails on every Enter.
// A list that cannot be read says nothing, and leaves it to the attach. A tab
// with no connected tab to look through, or one on this machine, dials first and
// looks on the connection it gets, before its shell attaches (checkMuxOnOpen).
func (state *State) reattachMuxChecked(session *Session, borrow uint32, automatic bool) {
	if session.muxChecking {
		return
	}
	session.muxCheckOnOpen = false
	source, ok := state.sessionByIDPointer(borrow)
	if borrow == 0 || !ok {
		if state.leaveRestoredMuxTab(session) {
			return
		}
		session.muxCheckOnOpen = true
		state.redialMux(session, 0, automatic)
		return
	}
	// A source still logging in answers no command until it has: the tab
	// borrows it at once and looks once the shared connection is up.
	if gate, ok := muxRunner(source).(muxCommandGate); ok {
		now, done := context.WithCancel(context.Background())
		done()
		if errors.Is(gate.CommandReady(now), context.Canceled) {
			session.muxCheckOnOpen = true
			state.redialMux(session, borrow, automatic)
			return
		}
	}
	tabID, kind, name := session.ID, session.muxKind, session.muxName
	session.muxChecking = true
	if !automatic {
		state.status = state.messages.Mux.Loading
	}
	state.checkMux(source, kind, func(state *State, reading muxReading) {
		tab, ok := state.sessionByIDPointer(tabID)
		if !ok {
			return
		}
		tab.muxChecking = false
		if tab.muxName == "" || !state.canReconnect(tab) {
			return // brought back, or ended, some other way meanwhile
		}
		if tab.muxManual {
			automatic = false // Connect was pressed while it looked
		}
		if automatic && !tab.muxRestoring && state.connectionReconnect == reconnectOff {
			return // automatic reconnect was turned off meanwhile: Enter still works
		}
		renamed := tab.muxName != name || tab.muxKind != kind
		if !renamed && muxGone(reading, kind, name) {
			state.endGoneMuxTab(tab)
			return
		}
		// The source may have dropped while the list was read.
		borrow, wait := state.muxRedialSource(tab)
		if state.muxWaitForSource(tab, wait) {
			tab.muxManual = tab.muxManual || !automatic
			state.postponeMuxReconnect(tab)
			return
		}
		if renamed {
			// Renamed while the list was read: look for it under its new name.
			state.reattachMuxChecked(tab, borrow, automatic)
			return
		}
		if borrow == 0 && state.leaveRestoredMuxTab(tab) {
			return
		}
		state.redialMux(tab, borrow, automatic)
	})
}

// muxGone reports whether a reading of kind's sessions shows that session name
// is gone: the list is whole, it can show the name, and the name is not in it.
// A host with no server running (after a restart) lists no session at all.
func muxGone(reading muxReading, kind muxsession.Kind, name string) bool {
	return reading.complete() && muxListShows(kind, name) && !muxListed(reading.listing.Sessions, name)
}

// checkMuxOnOpen looks for a tab's session on the connection its dial brought,
// before its shell attaches, for a tab that could not look before it dialed. A
// session that is gone ends the tab, as endGoneMuxTab does, and lets the
// connection go; otherwise the shell opens as it would have.
func (state *State) checkMuxOnOpen(session *Session) {
	tabID, kind, name, conn := session.ID, session.muxKind, session.muxName, session.conn
	session.muxChecking = true
	state.checkMux(session, kind, func(state *State, reading muxReading) {
		tab, ok := state.sessionByIDPointer(tabID)
		if !ok {
			return
		}
		tab.muxChecking = false
		if tab.conn != conn || tab.term == nil || tab.term.ended {
			return // the connection this look was for is gone
		}
		if tab.muxName == name && tab.muxKind == kind && muxGone(reading, kind, name) {
			if t := tab.term; t != nil {
				t.write([]byte("\r\n"))
				t.say(sgrMuted, fmt.Sprintf(state.messages.Mux.ReattachGoneFmt, name))
			}
			// Only this tab lets go of a borrowed connection: the tab it was
			// borrowed from stays connected.
			state.disconnect(tab)
			return
		}
		state.openShell(tab)
	})
}

// muxSourceWaitLimit bounds how long a tab waits for the tab it was opened from
// to come back. A source left at a password prompt, or failing to connect,
// would otherwise keep it waiting for ever; past this it dials on its own.
const muxSourceWaitLimit = 30 * time.Second

// muxWaitForSource reports whether a tab should keep waiting for its source tab,
// given muxRedialSource's wait, and starts or ends the tab's wait accordingly.
func (state *State) muxWaitForSource(session *Session, wait bool) bool {
	if !wait {
		session.muxWaiting, session.muxWaitSince = false, 0
		return false
	}
	now := state.now()
	if !session.muxWaiting {
		session.muxWaiting, session.muxWaitSince = true, now
	}
	if now-session.muxWaitSince >= muxSourceWaitLimit {
		session.muxWaiting, session.muxWaitSince = false, 0
		return false
	}
	return true
}

// muxListShows reports whether the list of kind's sessions shows name as it is.
// A tmux run with no UTF-8 locale, as a command over SSH often is, lists every
// character outside ASCII as "_", though attaching by the name still works:
// the list cannot say such a session is gone.
func muxListShows(kind muxsession.Kind, name string) bool {
	if kind != muxsession.Tmux {
		return true
	}
	for index := 0; index < len(name); index++ {
		if name[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// postponeMuxReconnect keeps a multiplexer tab's automatic reconnect waiting a
// little longer without spending a try, with a timer of its own: a hidden
// window paints no frames to bring the next look.
func (state *State) postponeMuxReconnect(session *Session) {
	if !session.muxManual && !session.muxRestoring && state.connectionReconnect == reconnectOff {
		// Automatic reconnect was turned off: nothing is to come back on its own.
		state.cancelReconnect(session)
		return
	}
	if !session.reconnectPending {
		session.reconnectPending = true
		state.reconnectWaiters++
	}
	session.reconnectDue = state.now() + reconnectMuxSourceWait
	if session.reconnectStop != nil {
		session.reconnectStop()
	}
	session.reconnectStop = state.scheduleWake(reconnectMuxSourceWait)
}

// muxCheckTimeout bounds the look for a session before a tab attaches again. A
// source tab whose connection has died without saying so yet (a laptop just
// woken) answers nothing; past this the tab attaches as it would have, and the
// attach says what it finds.
var muxCheckTimeout = 3 * time.Second

// checkMux reads kind's sessions on session's connection for a tab about to
// attach again, and hands the reading to done on the UI thread. Unlike readMux
// it leaves the panel's list alone: a reading cut short by muxCheckTimeout says
// nothing about the sessions on show.
func (state *State) checkMux(session *Session, kind muxsession.Kind, done func(*State, muxReading)) {
	runner := muxRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), muxCheckTimeout)
		output, err := runner.RunCommand(ctx, kind.ListCommand(), muxOutputLimit)
		cancel()
		listing, parseErr := muxsession.ReadList(kind, output)
		reading := muxReading{listing: listing, output: output, err: err, parseErr: parseErr}
		state.aiPost(func(state *State) { done(state, reading) })
	}()
}

// redialMux dials a multiplexer tab again, on tab borrow's connection if that
// is not 0.
func (state *State) redialMux(session *Session, borrow uint32, automatic bool) {
	session.muxBorrow = borrow
	if automatic {
		if session.restored {
			// The restore's attach is the tab's first connection in this
			// run: it starts the tab's record, as a dial the user asks for does.
			state.startSessionLog(session, session.host)
		}
		state.startConnectionMode(session, session.host, true)
		return
	}
	state.startConnection(session, session.host)
	state.status = state.messages.StatusOpened + session.Title
}

// endGoneMuxTab stops a tab whose session the host's list no longer holds: it
// says so and dials nothing, and no automatic retry follows. Enter still looks
// again: a rename the panel was making while the list was read, or a list read
// where the session's server does not answer, can be wrong, and a tab must not
// be lost to it.
func (state *State) endGoneMuxTab(session *Session) {
	state.cancelReconnect(session)
	gone := fmt.Sprintf(state.messages.Mux.ReattachGoneFmt, session.muxName)
	if t := session.term; t != nil {
		t.write([]byte("\r\n"))
		t.say(sgrMuted, gone)
		t.say(sgrMuted, state.endedHint(session))
		return
	}
	// A restored tab has no terminal to say it in: its page says it.
	session.autoRestore, session.muxRestoring = false, false
	session.restoreNote = gone
	state.status = gone
}

// leaveRestoredMuxTab keeps a multiplexer tab that a restore started on its
// page when it has no connection of its source tab to borrow, and reports
// whether it did: the restore dials the tabs it counts, and a multiplexer tab
// is not one of them, so it never logs in on its own. Connect still does.
func (state *State) leaveRestoredMuxTab(session *Session) bool {
	if !session.muxRestoring {
		return false
	}
	state.cancelReconnect(session)
	session.muxRestoring, session.autoRestore, session.muxManual = false, false, false
	session.restoreNote = state.messages.SessionRestoreNeedsYou
	return true
}

// restoreMux attaches in the local shell or borrows the source tab's SSH
// connection. A remote tab stays on its page when its source cannot lend.
func (state *State) restoreMux(session *Session) {
	local := session.isLocal()
	borrow, wait := state.muxRedialSource(session)
	if !local && borrow == 0 && !wait {
		return
	}
	session.muxRestoring, session.autoRestore = !local, true
	session.pendingExecute = pendingSFTPExecute{}
	if state.muxWaitForSource(session, wait) {
		state.postponeMuxReconnect(session)
		return
	}
	state.reattachMuxChecked(session, borrow, true)
}

// reconnectMuxSourceWait is how long an automatic reattach waits before it
// looks again at a source tab that is still coming back.
const reconnectMuxSourceWait = time.Second

// muxRedialSource says whose connection a multiplexer tab dialing again
// borrows: its source tab's, while that is connected. wait reports that the
// source tab is coming back, so an automatic retry can wait to borrow it. A
// tab on this machine borrows nothing, and one whose source tab was closed or
// moved away dials on its own.
func (state *State) muxRedialSource(session *Session) (borrow uint32, wait bool) {
	if session.isLocal() || session.muxSource == 0 {
		return 0, false
	}
	source, ok := state.sessionByIDPointer(session.muxSource)
	if !ok {
		session.muxSource = 0
		return 0, false
	}
	if source.conn == nil {
		// Joining another tab's connection that is still coming up, or a
		// multiplexer tab looking for its session before it attaches, counts
		// as coming back.
		return 0, source.reconnectPending || source.waitingFor != nil || source.muxChecking
	}
	// The live status, not the last one this wake applied: a transport that
	// has just dropped cannot lend a channel.
	switch source.conn.Status().Phase {
	case sshconn.PhaseConnected:
		return source.ID, false
	case sshconn.PhaseClosed, sshconn.PhaseFailed:
		return 0, source.reconnectPending
	}
	return 0, true
}
