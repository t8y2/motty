package workbench

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// programAlertKind is what a tab strip shows for a pane out of view: an OSC
// 7501 state, or a notification the user missed. The order is urgency, so the
// most urgent pane wins a combined tab.
type programAlertKind uint8

const (
	programAlertNone programAlertKind = iota
	// programAlertUnread is a notification the user has not seen. It ranks
	// below every reported status: a program's own state says more.
	programAlertUnread
	programAlertWorking
	programAlertDone
	programAlertError
	programAlertBlocked
)

func programAlertFor(status term.ProgramStatus, present bool) programAlertKind {
	if !present {
		return programAlertNone
	}
	switch status.State {
	case term.ProgramWorking:
		return programAlertWorking
	case term.ProgramDone:
		return programAlertDone
	case term.ProgramBlocked:
		return programAlertBlocked
	case term.ProgramError:
		return programAlertError
	}
	return programAlertNone
}

// updateProgramStatus records what the terminal's OSC 7501 store reports for
// a session. The callback runs during Write; identical statuses change
// nothing, so a program reporting in a loop does not wake the window.
func (state *State) updateProgramStatus(session *Session, status term.ProgramStatus, present bool) {
	if session.programStatusOK == present && (!present || session.programStatus == status) {
		return
	}
	blocked := present && status.State == term.ProgramBlocked
	newlyBlocked := blocked && !(session.programStatusOK && session.programStatus.State == term.ProgramBlocked)
	session.programStatus, session.programStatusOK = status, present
	if !present {
		session.programStatus = term.ProgramStatus{}
	}
	if newlyBlocked {
		state.requestAttention()
	}
	session.tabProgramValid = false
	session.tabDetailValid = false
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// workspaceProgramAlert is the most urgent mark among a workspace's panes the
// user cannot see: a program status of a pane off screen, or a missed
// notification of a pane off screen or hidden behind another in its workspace.
// The pane itself already shows what it is doing; the tab strip shows it once
// the user looks elsewhere.
func (state *State) workspaceProgramAlert(id layoutcore.WorkspaceID) programAlertKind {
	kind := programAlertNone
	for i := range state.sessions {
		session := &state.sessions[i]
		owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if !ok || owner != id {
			continue
		}
		// A pane hidden in its own workspace keeps its missed notification; a
		// reported status is shown in the pane only once it is on screen.
		if session.notifyUnseen && !state.notificationTerminalVisible(session) {
			kind = max(kind, programAlertUnread)
		}
		if session.programStatusOK && !state.outputTerminalVisible(session) {
			kind = max(kind, programAlertFor(session.programStatus, true))
		}
	}
	return kind
}

// workspaceMissedNotification is the text of the missed notification that
// marks a workspace's tab, from whichever of its panes raised it.
func (state *State) workspaceMissedNotification(id layoutcore.WorkspaceID) string {
	for i := range state.sessions {
		session := &state.sessions[i]
		if !session.notifyUnseen {
			continue
		}
		owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if ok && owner == id && !state.notificationTerminalVisible(session) {
			return session.notifyUnseenHint
		}
	}
	return ""
}

// markWorkspaceProgramStatusSeen clears done and error records for a
// workspace's terminals as the user brings the workspace back on screen. A
// missed notification clears only for a pane the user can see: one hidden
// behind a maximized pane or another pane tab keeps it.
func (state *State) markWorkspaceProgramStatusSeen(id layoutcore.WorkspaceID) {
	if id == 0 {
		return
	}
	for _, pane := range state.deck.Panes(id, nil) {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			continue
		}
		if state.paneVisible(id, pane.ID) {
			state.markNotificationSeen(session)
		}
		if session.term == nil || session.term.screen == nil {
			continue
		}
		session.term.screen.MarkProgramStatusSeen()
	}
}

func (state *State) markActiveProgramStatusSeen() {
	state.markWorkspaceProgramStatusSeen(state.deck.ActiveWorkspace())
}

// programStatusHint is the hover hint of a session's most urgent record. It is
// cached on the session because a warm tab strip must not allocate.
func (state *State) programStatusHint(session *Session) string {
	if !session.programStatusOK {
		return ""
	}
	if session.tabProgramValid && session.tabProgramOK && session.tabProgram == session.programStatus {
		return session.tabProgramLine
	}
	line := state.buildProgramStatusHint(session.programStatus, session.programStatusOK)
	session.tabProgram, session.tabProgramOK = session.programStatus, session.programStatusOK
	session.tabProgramLine, session.tabProgramValid = line, true
	return line
}

// markVisibleNotificationsSeen drops the missed notifications of the terminals
// the user sees again as the window comes back: a terminal that stayed on
// screen behind another application has been looked at.
func (state *State) markVisibleNotificationsSeen() {
	if state.inBackground() {
		return
	}
	for i := range state.sessions {
		session := &state.sessions[i]
		if session.notifyUnseen && state.notificationTerminalVisible(session) {
			state.markNotificationSeen(session)
		}
	}
}

// markNotificationSeen drops a terminal's missed notification once the user is
// back with it.
func (state *State) markNotificationSeen(session *Session) {
	if !session.notifyUnseen {
		return
	}
	session.notifyUnseen, session.notifyUnseenHint = false, ""
}

func (state *State) buildProgramStatusHint(status term.ProgramStatus, present bool) string {
	if !present {
		return ""
	}
	m := state.messages.ProgramStatus
	label := ""
	switch status.State {
	case term.ProgramIdle:
		label = m.Idle
	case term.ProgramWorking:
		label = m.Working
	case term.ProgramDone:
		label = m.Done
	case term.ProgramBlocked:
		label = m.Blocked
	case term.ProgramError:
		label = m.Error
	}
	if label == "" {
		return ""
	}
	if (status.State == term.ProgramWorking || status.State == term.ProgramBlocked) && status.HasProgress {
		label += " " + strconv.Itoa(status.Progress) + "%"
	}
	var builder strings.Builder
	builder.WriteString(label)
	if status.State == term.ProgramBlocked {
		kind := ""
		switch status.Kind {
		case term.ProgramKindPermission:
			kind = m.Permission
		case term.ProgramKindQuestion:
			kind = m.Question
		case term.ProgramKindAuth:
			kind = m.Auth
		}
		if kind != "" {
			builder.WriteString(" · ")
			builder.WriteString(kind)
		}
	}
	if app := cleanProgramDisplayText(status.App, 40); app != "" {
		builder.WriteString(" · ")
		builder.WriteString(app)
	}
	title := cleanProgramDisplayText(status.Title, 80)
	if title != "" {
		builder.WriteString(" · ")
		builder.WriteString(title)
	}
	if message := cleanProgramDisplayText(status.Message, 240); message != "" && message != title {
		builder.WriteByte('\n')
		builder.WriteString(message)
	}
	return builder.String()
}

// cleanProgramDisplayText bounds one record's text and disarms text direction
// overrides and invisible formatting characters before it is shown outside the
// terminal grid.
func cleanProgramDisplayText(value string, limit int) string {
	if value == "" || limit <= 0 {
		return ""
	}
	var builder strings.Builder
	count := 0
	truncated := false
	for _, r := range value {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue
		case r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
			r = ' '
		case unicode.IsControl(r):
			continue
		case unicode.IsSpace(r) && r != ' ':
			r = ' '
		}
		if count >= limit {
			truncated = true
			break
		}
		builder.WriteRune(r)
		count++
	}
	text := strings.TrimSpace(builder.String())
	if truncated {
		text += "…"
	}
	return text
}

func (state *State) programAlertColor(kind programAlertKind) gfx.Color {
	switch kind {
	case programAlertWorking:
		if state.pal.dark {
			return gfx.RGB24(0x75b8ff)
		}
		return gfx.RGB24(0x2465a8)
	case programAlertDone:
		return state.pal.success
	case programAlertBlocked, programAlertUnread:
		return state.pal.warning
	case programAlertError:
		return state.pal.danger
	}
	return gfx.Color{}
}

// paintCompactProgramAlert marks a compact sidebar tab that carries no title
// with a small dot in the corner of its badge.
func (state *State) paintCompactProgramAlert(canvas *gfx.Canvas, badge gfx.Rect, kind programAlertKind) {
	color := state.programAlertColor(kind)
	const size = float32(6)
	rect := gfx.Rect{X: badge.X + badge.Width - size, Y: badge.Y, Width: size, Height: size}
	if kind != programAlertDone && kind != programAlertUnread && !canvas.ReduceMotion() {
		phase := float64(canvas.Now()%(2400*time.Millisecond)) / float64(2400*time.Millisecond)
		color.Alpha = .55 + .45*float32(.5-.5*math.Cos(2*math.Pi*phase))
		canvas.RequestFrameIn(pulseStep)
	}
	canvas.Rounded(rect, size/2, color)
}
