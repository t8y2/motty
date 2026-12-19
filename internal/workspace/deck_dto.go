package workspace

import "fmt"

// DeckDTOVersion is the stable multi-workspace persistence format.
const DeckDTOVersion uint16 = 1

// DeckDTO is the persistence boundary for workspace tabs and pane bindings.
type DeckDTO struct {
	Version         uint16         `json:"version"`
	ActiveWorkspace WorkspaceID    `json:"active_workspace,omitempty"`
	Workspaces      []WorkspaceDTO `json:"workspaces,omitempty"`
	TabGroups       []TabGroupDTO  `json:"tab_groups,omitempty"`
}

// WorkspaceDTO stores one independent split tree.
type WorkspaceDTO struct {
	PaneMaximized bool            `json:"pane_maximized,omitempty"`
	ID            WorkspaceID     `json:"id"`
	Title         string          `json:"title"`
	Color         string          `json:"color,omitempty"`
	Locked        bool            `json:"locked,omitempty"`
	Named         bool            `json:"named,omitempty"`
	GroupID       TabGroupID      `json:"group_id,omitempty"`
	ActivePane    PaneID          `json:"active_pane,omitempty"`
	Layout        DTO             `json:"layout"`
	Panes         []PaneDTO       `json:"panes,omitempty"`
	Context       ContextStateDTO `json:"context,omitempty"`
}

// ContextStateDTO persists one workspace's shared panel presentation.
// MonitorLeft and Side are the sides a file written before the panels followed
// their tools kept; they are read once, to move the tools there, and DTO no
// longer writes them.
type ContextStateDTO struct {
	MonitorOpen  bool        `json:"monitor_open,omitempty"`
	MonitorWidth float32     `json:"monitor_width,omitempty"`
	MonitorLeft  bool        `json:"monitor_left,omitempty"`
	Kind         ContextKind `json:"kind,omitempty"`
	Open         bool        `json:"open,omitempty"`
	Width        float32     `json:"width,omitempty"`
	Side         ContextSide `json:"side,omitempty"`
}

// PaneDTO stores one stable pane and its optional session association.
type PaneDTO struct {
	ID        PaneID    `json:"id"`
	SessionID SessionID `json:"session,omitempty"`
	// Store focus on the pane so it follows the new ID on import and
	// stays out of reusable layout templates.
	TabFocused bool `json:"tab_focused,omitempty"`
}

// DTO returns a deep, deterministic snapshot in workspace and visual pane
// order. Runtime slot generations are canonicalized by Layout.DTO.
func (deck *Deck) DTO() DeckDTO {
	dto := DeckDTO{Version: DeckDTOVersion, ActiveWorkspace: deck.activeWorkspace}
	if len(deck.workspaces) == 0 {
		return dto
	}
	dto.Workspaces = make([]WorkspaceDTO, len(deck.workspaces))
	for index := range deck.workspaces {
		workspace := &deck.workspaces[index]
		entry := WorkspaceDTO{
			PaneMaximized: workspace.paneMaximized,
			ID:            workspace.id, Title: workspace.title, Color: workspace.color, Locked: workspace.locked, Named: workspace.named, GroupID: workspace.groupID, ActivePane: workspace.activePane,
			Layout:  workspace.layout.DTO(),
			Context: ContextStateDTO{Kind: workspace.context.Kind, Open: workspace.context.Open, Width: normalizeContext(workspace.context).Width, MonitorOpen: workspace.context.MonitorOpen, MonitorWidth: workspace.context.MonitorWidth},
		}
		visual := workspace.layout.Sessions(nil)
		entry.Panes = make([]PaneDTO, 0, len(visual))
		for _, item := range visual {
			pane, _ := workspace.pane(PaneID(item))
			entry.Panes = append(entry.Panes, PaneDTO{
				ID: pane.ID, SessionID: pane.SessionID, TabFocused: workspace.layout.hasTabFocus(item),
			})
		}
		dto.Workspaces[index] = entry
	}
	if len(deck.groups) > 0 {
		dto.TabGroups = make([]TabGroupDTO, len(deck.groups))
		for index, group := range deck.groups {
			dto.TabGroups[index] = TabGroupDTO{
				ID:        group.ID,
				Title:     group.Title,
				Color:     group.Color,
				Collapsed: group.Collapsed,
			}
		}
	}
	return dto
}

// RestoreDeck validates and reconstructs a deck at the default pane limit.
// Callers can safely fall back to a zero Deck when this returns an error; no
// partial state is returned.
func RestoreDeck(dto DeckDTO) (Deck, error) {
	return RestoreDeckLimit(dto, DefaultMaxPanes)
}

// RestoreDeckLimit is RestoreDeck at the configured pane ceiling. The file is
// checked against what a build can hold, not against the setting, so lowering
// the limit never throws away a workspace that already holds more panes; the
// setting only refuses to add new ones.
func RestoreDeckLimit(dto DeckDTO, limit int) (Deck, error) {
	limit = normalizePaneLimit(limit)
	if err := dto.ValidateLimit(MaxPanes); err != nil {
		return Deck{}, err
	}
	deck := Deck{activeWorkspace: dto.ActiveWorkspace, paneLimit: limit}
	deck.workspaces = make([]workspaceRecord, len(dto.Workspaces))
	for index := range dto.Workspaces {
		entry := dto.Workspaces[index]
		layout, err := Restore(entry.Layout)
		if err != nil {
			return Deck{}, err
		}
		workspace := workspaceRecord{
			paneMaximized: entry.PaneMaximized && len(entry.Panes) > 1,
			id:            entry.ID, title: entry.Title, color: entry.Color, locked: entry.Locked, named: entry.Named, groupID: entry.GroupID, activePane: entry.ActivePane, layout: layout,
			panes:    make([]Pane, len(entry.Panes)),
			context:  normalizeContext(ContextState{Kind: entry.Context.Kind, Open: entry.Context.Open, Width: entry.Context.Width, MonitorOpen: entry.Context.MonitorOpen, MonitorWidth: entry.Context.MonitorWidth}),
			revision: 1,
		}
		for paneIndex, pane := range entry.Panes {
			workspace.panes[paneIndex] = Pane{ID: pane.ID, SessionID: pane.SessionID}
			if pane.TabFocused {
				workspace.layout.rememberTabFocus(SessionID(pane.ID))
			}
			deck.nextPane = max(deck.nextPane, pane.ID)
		}
		deck.nextWorkspace = max(deck.nextWorkspace, entry.ID)
		deck.workspaces[index] = workspace
	}
	if len(dto.TabGroups) > 0 {
		deck.groups = make([]TabGroup, len(dto.TabGroups))
		for index, group := range dto.TabGroups {
			deck.groups[index] = TabGroup{
				ID:        group.ID,
				Title:     group.Title,
				Color:     group.Color,
				Collapsed: group.Collapsed,
			}
		}
	}
	deck.normalizeGroups()
	if err := deck.Validate(); err != nil {
		return Deck{}, err
	}
	return deck, nil
}

// Validate rejects malformed, oversized, duplicated, disconnected, or
// inconsistently bound workspace persistence at the default pane limit.
func (dto DeckDTO) Validate() error {
	return dto.ValidateLimit(DefaultMaxPanes)
}

// ValidateLimit is Validate at the configured pane ceiling.
func (dto DeckDTO) ValidateLimit(limit int) error {
	limit = normalizePaneLimit(limit)
	if dto.Version != DeckDTOVersion || len(dto.Workspaces) > MaxWorkspaces {
		return fmt.Errorf("%w: invalid deck header", ErrInvalidLayout)
	}
	if len(dto.Workspaces) == 0 {
		if dto.ActiveWorkspace != 0 {
			return fmt.Errorf("%w: empty deck has active workspace", ErrInvalidLayout)
		}
		return nil
	}
	workspaceIDs := make(map[WorkspaceID]struct{}, len(dto.Workspaces))
	paneIDs := make(map[PaneID]struct{})
	sessionIDs := make(map[SessionID]struct{})
	activeWorkspace := false
	for _, workspace := range dto.Workspaces {
		if workspace.ID == 0 || len(workspace.Panes) > limit {
			return ErrInvalidLayout
		}
		if _, exists := workspaceIDs[workspace.ID]; exists {
			return ErrInvalidLayout
		}
		workspaceIDs[workspace.ID] = struct{}{}
		if workspace.ID == dto.ActiveWorkspace {
			activeWorkspace = true
		}
		if err := workspace.Layout.Validate(); err != nil {
			return err
		}
		if workspace.Context.Side > ContextRight {
			return ErrInvalidLayout
		}
		if err := validateContext(ContextState{Kind: workspace.Context.Kind, Open: workspace.Context.Open, Width: workspace.Context.Width}); err != nil {
			return err
		}
		if len(workspace.Layout.Nodes) != 0 && len(workspace.Panes)*2-1 != len(workspace.Layout.Nodes) || len(workspace.Layout.Nodes) == 0 && len(workspace.Panes) != 0 {
			return ErrInvalidLayout
		}
		activePane := workspace.ActivePane == 0 && len(workspace.Panes) == 0
		listed := make(map[PaneID]struct{}, len(workspace.Panes))
		for _, pane := range workspace.Panes {
			if pane.ID == 0 {
				return ErrInvalidLayout
			}
			if _, exists := paneIDs[pane.ID]; exists {
				return ErrInvalidLayout
			}
			paneIDs[pane.ID] = struct{}{}
			listed[pane.ID] = struct{}{}
			if pane.ID == workspace.ActivePane {
				activePane = true
			}
			if pane.SessionID != 0 {
				if _, exists := sessionIDs[pane.SessionID]; exists {
					return ErrInvalidLayout
				}
				sessionIDs[pane.SessionID] = struct{}{}
			}
		}
		for _, node := range workspace.Layout.Nodes {
			if node.Kind != KindLeaf {
				continue
			}
			if _, ok := listed[PaneID(node.Session)]; !ok {
				return ErrInvalidLayout
			}
		}
		if !activePane {
			return ErrInvalidLayout
		}
	}
	if !activeWorkspace {
		return ErrInvalidLayout
	}
	return nil
}
