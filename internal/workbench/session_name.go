package workbench

import (
	"strconv"
	"strings"

	layoutcore "motty/internal/workspace"
)

// cleanSessionTitle cleans a name, chosen by the user or derived from the
// connection. The @ name has its own normalization and numbering.
func cleanSessionTitle(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return "session"
	}
	return base
}

// autoSessionTitle assigns a name once, so closing a neighbour cannot rename it.
func (state *State) autoSessionTitle(title string) string {
	base := cleanSessionTitle(title)
	if !state.numberDuplicateTabs {
		return base
	}
	for suffix := 1; ; suffix++ {
		candidate := base
		if suffix > 1 {
			candidate += "-" + strconv.Itoa(suffix)
		}
		available := true
		for index := range state.sessions {
			other := &state.sessions[index]
			if other.Title == candidate {
				available = false
				break
			}
		}
		if available {
			return candidate
		}
	}
}

// Assign once, rather than numbering while painting: closing or reordering a
// tab must not change the names already used in questions and @ references.
func (state *State) uniqueMentionName(title string, sessionID uint32) string {
	base := mentionSlug(title)
	if base == "" {
		base = "session-" + sessionHandle(sessionID)
	}
	for suffix := 1; ; suffix++ {
		candidate := base
		if suffix > 1 {
			candidate += "-" + strconv.Itoa(suffix)
		}
		available := true
		for index := range state.sessions {
			other := &state.sessions[index]
			if other.ID != sessionID && strings.EqualFold(sessionMentionName(other), candidate) {
				available = false
				break
			}
		}
		if available {
			return candidate
		}
	}
}

// A one-terminal tab and its session share a name. A split workspace keeps its
// group title; its individual terminals still have their own names.
func (state *State) renameSession(session *Session, title string) {
	session.Title = cleanSessionTitle(title)
	session.Mention = state.uniqueMentionName(session.Title, session.ID)
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if ok && len(state.deck.Panes(workspace, nil)) == 1 {
		_ = state.deck.Rename(workspace, session.Title)
	}
}

// nameCollapsedWorkspace gives a split tab that is down to one terminal that
// terminal's name, as a one-terminal tab has. Closing panes does not rename a
// tab otherwise, and the stored title is what renaming and saving start from.
// A name the user or a template gave the tab stays, and so does the title of a
// tab whose remaining pane is empty.
func (state *State) nameCollapsedWorkspace(workspaceID layoutcore.WorkspaceID) {
	panes := state.deck.Panes(workspaceID, nil)
	if len(panes) != 1 || panes[0].SessionID == 0 {
		return
	}
	for _, workspace := range state.deck.Workspaces(nil) {
		if workspace.ID != workspaceID {
			continue
		}
		if session, ok := state.sessionByIDPointer(uint32(panes[0].SessionID)); ok && state.workspaceTitleAutomatic(workspace) {
			_ = state.deck.Rename(workspaceID, session.Title)
		}
		return
	}
}

// legacyCustomSessionTitle 兼容未保存名称来源的旧记录。
// 默认标题仅为主机名或主机名加自动编号，其余名称按自定义保留。
func legacyCustomSessionTitle(title, base string) bool {
	base = cleanSessionTitle(base)
	if title == base {
		return false
	}
	suffix, numbered := strings.CutPrefix(title, base+"-")
	if numbered {
		number, err := strconv.Atoi(suffix)
		if err == nil && number >= 2 && strconv.Itoa(number) == suffix {
			return false
		}
	}
	return true
}

// 保存显式 false，以区别旧版本完全没有来源标记的记录。
func savedCustomSessionTitle(custom bool) *bool { return &custom }

func restoredCustomSessionTitle(custom *bool, title, base string) bool {
	if custom != nil {
		return *custom
	}
	return legacyCustomSessionTitle(title, base)
}
