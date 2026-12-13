package workbench

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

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
	// muxLoginWait is how long a list waits for its host to accept the shell
	// before its own time limit starts.
	muxLoginWait = time.Minute
	// muxAttachPoll is how long after a tab's shell opens the list is first
	// read to see the tab attach. Each reading that does not show it doubles
	// the wait, up to muxAttachPollMax: an attach that takes a while is still
	// seen, at the cost of a reading every half minute.
	muxAttachPoll    = time.Second
	muxAttachPollMax = 30 * time.Second
	// muxShellWait is how long at most a terminal's shell waits for a reading
	// that watches an attach on its host (muxWatchRead).
	muxShellWait = 3 * time.Second
)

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
	// attachPoll and attachPollMax, when set, replace muxAttachPoll and
	// muxAttachPollMax: a test does not wait seconds for an attach.
	attachPoll, attachPollMax time.Duration
	// shellWait, when set, replaces muxShellWait.
	shellWait time.Duration
	// watchReads holds, per host, the reading a watched attach has on its
	// way, and the terminals whose shells wait for it (muxWatchRead).
	watchReads map[muxHostKey]*muxWatchRead
}

// muxWatchRead is a reading of the list that watches an attach. It holds a
// session of its own on the host's connection while it runs, and a server
// bounds the sessions a connection may carry (OpenSSH's MaxSessions): a
// terminal that asks for its shell meanwhile could be refused the last one.
// Such a terminal waits in deferred until the reading is done. The attach
// watch is the one that waits for a shell, not the other way round.
type muxWatchRead struct {
	deferred []uint32
	// cancel ends the reading. A terminal that has waited muxShellWait cancels
	// it rather than ask for its shell beside it, and the reading returns once
	// the server has let go of its session (sshconn.WithChannelRelease).
	cancel context.CancelFunc
}

// muxDeferShell holds back the shell of session while a reading that watches
// an attach on its host is on its way, and reports whether it did. The shell
// is asked for once the reading is done.
func (state *State) muxDeferShell(session *Session) bool {
	if session.isLocal() {
		return false
	}
	host := muxKeyOf(session)
	read := state.mux.watchReads[host]
	if read == nil {
		return false
	}
	if slices.Contains(read.deferred, session.ID) {
		return true
	}
	if len(read.deferred) == 0 {
		// A reading that hangs would hold the terminals back for as long as
		// the command may run. Past muxShellWait it is canceled, and they ask
		// for their shells once its session is released.
		time.AfterFunc(cmp.Or(state.mux.shellWait, muxShellWait), func() {
			state.aiPost(func(state *State) {
				if state.mux.watchReads[host] == read {
					read.cancel()
				}
			})
		})
	}
	read.deferred = append(read.deferred, session.ID)
	return true
}

// muxShellOpening reports whether a terminal on host is opening its shell, so
// a reading that watches an attach waits rather than take a session that
// shell may need.
func (state *State) muxShellOpening(host muxHostKey) bool {
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term != nil && session.term.opening != nil && !session.isLocal() && muxKeyOf(session) == host {
			return true
		}
	}
	return false
}

// muxWatchReadDone ends the watch reading on host and asks for the shells
// that waited for it.
func (state *State) muxWatchReadDone(host muxHostKey) {
	read := state.mux.watchReads[host]
	delete(state.mux.watchReads, host)
	if read == nil {
		return
	}
	for _, id := range read.deferred {
		if session, ok := state.sessionByIDPointer(id); ok {
			state.openShell(session)
		}
	}
}

// muxHostKey names the host whose sessions a list holds: the saved host, or
// for a target typed into the search, the account and server it reached, which
// no saved host ID stands for.
type muxHostKey struct {
	hostID        uint32
	user, address string
	port          uint16
	jumpPath      string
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
	return session.hasServer() && !session.host.interactiveOnly() && session.host.System != sshconn.SystemWindows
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
	return state.terminalPage() && state.windowDockPlan(state.viewport).docked(sidePanelMux)
}

func (state *State) toggleMuxPanel() {
	panel := &state.mux
	panel.open = !panel.open
	panel.resizing = false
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

// muxCommandGate is a connection whose commands wait for its shell to be
// accepted before they start (sshconn.Conn.CommandReady).
type muxCommandGate interface {
	CommandReady(context.Context) error
}

// muxRunner is where a session's multiplexer commands run. The sudo switch is
// not applied: a session belongs to the account that started it.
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
	data.stale = false
	state.readMux(session, state.mux.kind, nil)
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
	state.readMuxWithin(context.Background(), session, kind, done)
}

// readMuxWithin is readMux under parent: a reading canceled through it is not
// recorded, and the list keeps what it showed.
func (state *State) readMuxWithin(parent context.Context, session *Session, kind muxsession.Kind, done func(*State, muxReading)) {
	host, runner := muxKeyOf(session), muxRunner(session)
	data := &state.mux.view(host).kinds[kind]
	data.serial++ // a reading already on its way is older than this one
	serial := data.serial
	data.loading = true
	go func() {
		// The time limit is the command's. A host slow to log the user in holds
		// every command until its shell is accepted, which can take most of
		// the limit: the list would fail on a host that answers it at once.
		// The login gets a limit of its own, so a shell that never comes still
		// ends in an error and not in a list loading forever.
		var output []byte
		var err error
		if ready, ok := runner.(muxCommandGate); ok {
			login, stop := context.WithTimeout(parent, muxLoginWait)
			err = ready.CommandReady(login)
			stop()
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(parent, remoteTimeout)
			output, err = runner.RunCommand(ctx, kind.ListCommand(), muxOutputLimit)
			cancel()
		}
		listing, parseErr := muxsession.ReadList(kind, output)
		reading := muxReading{listing: listing, output: output, err: err, parseErr: parseErr}
		state.aiPost(func(state *State) {
			if view := state.mux.hosts[host]; view != nil && view.kinds[kind].serial == serial {
				data := &view.kinds[kind]
				if parent.Err() != nil {
					data.loading = false
				} else {
					state.storeMuxReading(data, reading)
				}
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
// shows: opening the tab asks for no other. That reading was taken before the
// tab attached, so it shows the session without the tab's client: the list is
// read again until it shows the tab attached (watchMuxAttach). A new session
// is not on any list yet, so the list is read once the tab is open.
func (state *State) openMuxTab(session *Session, kind muxsession.Kind, name string, create bool) {
	command := kind.AttachCommand(name)
	if create {
		command = kind.NewCommand(name)
	}
	err := func() error {
		state.mux.opening = true
		defer func() { state.mux.opening = false }()
		return state.openCommandTab(session, name, command)
	}()
	if err != nil {
		state.showActionError(state.messages.Mux.ActionFailed, err.Error())
		return
	}
	created := state.muxSession()
	if create {
		if created != nil {
			state.refreshMux(created)
		}
		return
	}
	if created == nil || created == session {
		return
	}
	state.watchMuxAttach(created.ID, muxKeyOf(created), kind, name, cmp.Or(state.mux.attachPoll, muxAttachPoll))
}

// watchMuxAttach reads the list again, a while after a tab opened to attach to
// a session and then at growing intervals, until the list shows the session as
// the attach leaves it (muxAttachSettled), the tab ends, or nothing is on show.
// Only the list says the tab's client has attached: the tab's first output may
// come from the shell's startup files before the attach ran, and an attach
// that succeeds need not print anything more.
//
// Every reading is a session of its own on the tab's connection, and a server
// bounds how many one connection may carry (OpenSSH's MaxSessions). So no
// reading is taken until the tab's shell is open: one taken while it opens
// could use the last session the shell needs. Once the shell holds its
// session, a reading the server refuses means the connection has none to
// spare: the watch ends, and the list is read when it is next on show,
// rather than asking again and again for a session the shell is holding. The
// readings are taken one after another, never two at once.
func (state *State) watchMuxAttach(tabID uint32, host muxHostKey, kind muxsession.Kind, name string, wait time.Duration) {
	time.AfterFunc(wait, func() {
		state.aiPost(func(state *State) {
			tab, ok := state.sessionByIDPointer(tabID)
			if !ok || !muxOffered(tab) || !state.mux.open || tab.term == nil || tab.term.ended {
				// The tab ended, or nothing is on show: the list is read when
				// its host is next on show.
				state.mux.view(host).kinds[kind].stale = true
				state.syncMux()
				return
			}
			if tab.term.shell == nil || state.muxShellOpening(host) || state.mux.watchReads[host] != nil {
				// The tab's shell is still opening, or opening again over a
				// connection of its own after the shared one was full; or
				// another terminal on the host is asking for its shell, or
				// another watch is reading. The reading waits its turn.
				state.watchMuxAttach(tabID, host, kind, name, wait)
				return
			}
			if state.mux.watchReads == nil {
				state.mux.watchReads = make(map[muxHostKey]*muxWatchRead)
			}
			ctx, cancel := context.WithCancel(sshconn.WithChannelRelease(context.Background()))
			state.mux.watchReads[host] = &muxWatchRead{cancel: cancel}
			var serial uint32
			state.readMuxWithin(ctx, tab, kind, func(state *State, reading muxReading) {
				canceled := ctx.Err() != nil
				cancel()
				state.muxWatchReadDone(host)
				data := &state.mux.view(host).kinds[kind]
				if canceled || data.serial != serial {
					// The reading gave way to a terminal's shell, or a later
					// reading was asked for and this one was not kept. Either
					// way the list on show has yet to say anything, whatever
					// this reading found or was refused, so the watch goes on.
					state.watchMuxAttach(tabID, host, kind, name, wait)
					return
				}
				if sshconn.IsSessionRefused(reading.err) {
					// Not the list's fault: what is on show still stands.
					data.err, data.stale = "", true
					return
				}
				if !muxAttachSettled(kind, reading, name) {
					state.watchMuxAttach(tabID, host, kind, name, min(2*wait, cmp.Or(state.mux.attachPollMax, muxAttachPollMax)))
				}
			})
			serial = state.mux.view(host).kinds[kind].serial
		})
	})
}

// muxAttachSettled reports whether a reading shows session name as an attach
// leaves it: running, and for tmux, the one program that lists its clients,
// attached. A complete reading without the session says the attach found
// nothing to attach to. A reading that failed says nothing.
func muxAttachSettled(kind muxsession.Kind, reading muxReading, name string) bool {
	if reading.err != nil || reading.parseErr != nil {
		return false
	}
	for _, entry := range reading.listing.Sessions {
		if entry.Name == name {
			return !entry.Exited && (entry.Attached || kind != muxsession.Tmux)
		}
	}
	return reading.listing.Complete
}

// runMuxCommand runs one management command and reads the list again once it is
// done, whether or not it worked: a failure may mean the list was already stale.
func (state *State) runMuxCommand(session *Session, command string) {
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
					state.runMuxCommand(current, kind.RenameCommand(entry.Name, name))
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
