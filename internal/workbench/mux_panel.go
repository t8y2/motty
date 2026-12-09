package workbench

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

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
	missing  bool
	err      string
	serial   uint32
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
		// A list read before the panel was closed may be old: forget every one,
		// and the declaration reads the one on show again.
		for _, view := range panel.hosts {
			for index := range view.kinds {
				view.kinds[index].loaded = false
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
// for its host and program. It runs at the moments that can change what is on
// show: opening the panel, choosing a program, and switching terminals. The
// declaration never starts a reading: a paint is not an event.
func (state *State) syncMux() {
	if !state.mux.open {
		return
	}
	if session := state.muxSession(); muxOffered(session) && !state.muxData(session).loaded {
		state.refreshMux(session)
	}
}

// muxConnected reads the sessions of a terminal that has just connected, when
// it is the one the open panel shows. A new tab is on show from the moment it
// is dialed, when syncMux has nothing to list yet, and nothing else would ask
// again once it connects. A tab dialed again in place reaches a server whose
// sessions may have changed while it was away, so the list read before is
// forgotten too.
func (state *State) muxConnected(session *Session) {
	if !state.mux.open || state.muxSession() != session || !muxOffered(session) {
		return
	}
	view := state.mux.view(muxKeyOf(session))
	for index := range view.kinds {
		view.kinds[index].loaded = false
	}
	state.syncMux()
}

// muxTerminalSwitched reads the list of the terminal now on show again. A list
// is kept per host, so the one on show may have been read from another
// terminal some time ago, and sessions ended since (from a terminal, or by
// their own last program) would still be offered. The old list stays on show
// while the new one is read.
func (state *State) muxTerminalSwitched() {
	if !state.mux.open {
		return
	}
	if session := state.muxSession(); muxOffered(session) {
		state.muxData(session).loaded = false
	}
	state.syncMux()
}

// refreshMux reads the active program's sessions off the window thread. It
// does nothing while a reading is on its way.
func (state *State) refreshMux(session *Session) {
	if !muxOffered(session) {
		return
	}
	kind, host := state.mux.kind, muxKeyOf(session)
	data := state.muxData(session)
	if data.loading {
		return
	}
	data.serial++
	serial := data.serial
	data.loading = true
	runner := muxRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		defer cancel()
		output, err := runner.RunCommand(ctx, kind.ListCommand(), muxOutputLimit)
		sessions, parseErr := muxsession.ParseList(kind, output)
		state.aiPost(func(state *State) {
			view := state.mux.hosts[host]
			if view == nil || view.kinds[kind].serial != serial {
				return
			}
			state.storeMuxReading(&view.kinds[kind], sessions, output, err, parseErr)
		})
	}()
}

// storeMuxReading records what one run of the list command answered.
func (state *State) storeMuxReading(data *muxKindData, sessions []muxsession.Session, output []byte, err, parseErr error) {
	data.loading, data.loaded, data.missing, data.err = false, true, false, ""
	m := state.messages.Mux
	switch {
	case errors.Is(parseErr, muxsession.ErrNotInstalled):
		data.missing, data.sessions = true, nil
	case err != nil && len(output) == 0:
		data.err = fmt.Sprintf(m.ErrorFmt, state.remoteErrorText(err))
	case parseErr != nil:
		data.err = fmt.Sprintf(m.ErrorFmt, parseErr)
	default:
		data.sessions = sessions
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
	// again, so the list is read again first, and the tab opens only for a
	// session the host still has.
	host, runner, sessionID := muxKeyOf(session), muxRunner(session), session.ID
	data := state.muxData(session)
	data.serial++ // a reading already on its way would only be older than this one
	serial := data.serial
	data.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		defer cancel()
		output, err := runner.RunCommand(ctx, kind.ListCommand(), muxOutputLimit)
		sessions, parseErr := muxsession.ParseList(kind, output)
		state.aiPost(func(state *State) {
			if view := state.mux.hosts[host]; view != nil && view.kinds[kind].serial == serial {
				state.storeMuxReading(&view.kinds[kind], sessions, output, err, parseErr)
			}
			current, ok := state.sessionByIDPointer(sessionID)
			if !ok || !muxOffered(current) {
				return
			}
			if err == nil && parseErr == nil && !muxListed(sessions, name) {
				state.showActionError(state.messages.Mux.ActionFailed, fmt.Sprintf(state.messages.Mux.GoneFmt, name))
				return
			}
			// A list that could not be read decides nothing: the attach says
			// for itself whether the session is there.
			state.openMuxTab(current, kind, name, false)
		})
	}()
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

// openMuxTab opens the tab that attaches to, or creates, the session.
func (state *State) openMuxTab(session *Session, kind muxsession.Kind, name string, create bool) {
	command := kind.AttachCommand(name)
	if create {
		command = kind.NewCommand(name)
	}
	if err := state.openCommandTab(session, name, command); err != nil {
		state.showActionError(state.messages.Mux.ActionFailed, err.Error())
		return
	}
	// The tab that opened is on show now, on the same host: read the list again.
	if created := state.muxSession(); created != nil {
		state.refreshMux(created)
	}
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
