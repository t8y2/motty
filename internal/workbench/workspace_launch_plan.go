package workbench

import (
	"errors"
	"slices"
	"strings"

	layoutcore "motty/internal/workspace"
)

var (
	ErrWorkspaceLaunchEmpty = errors.New("workbench: workspace launch needs at least one host")
	ErrWorkspaceLaunchFull  = errors.New("workbench: workspace launch supports at most twenty-eight hosts")
)

// WorkspaceLaunchPlan is the resolved, ordered input to one workspace launch.
// Missing keeps the template references this catalog no longer has; a launch
// may proceed with Hosts when at least one remains.
type WorkspaceLaunchPlan struct {
	localDirectories []string

	PaneCommands []WorkspaceCommand
	Commands     map[string]WorkspaceCommand
	Hosts        []Host
	Missing      []string
	Layout       layoutcore.LayoutSpec
}

// PlanWorkspaceLaunch resolves host catalog ids in the catalog's display order.
// Both temporary selections and saved templates go through this function; limit
// is the configured pane ceiling of one workspace.
func PlanWorkspaceLaunch(catalog []Host, hostIDs []string, layout layoutcore.LayoutSpec, limit int) (WorkspaceLaunchPlan, error) {
	if layout.Validate(len(hostIDs)) != nil && len(hostIDs) > 0 && len(hostIDs) <= limit {
		return WorkspaceLaunchPlan{}, ErrWorkspaceTemplateLayout
	}
	selected := make(map[string]int, len(hostIDs))
	panes := 0
	for _, id := range hostIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			selected[id]++
			panes++
		}
	}
	if len(selected) == 0 {
		return WorkspaceLaunchPlan{}, ErrWorkspaceLaunchEmpty
	}
	if panes > limit {
		return WorkspaceLaunchPlan{}, ErrWorkspaceLaunchFull
	}
	found := make(map[string]struct{}, len(selected))
	plan := WorkspaceLaunchPlan{Layout: layout}
	for _, host := range catalog {
		if _, wanted := selected[host.CatalogID]; !wanted {
			continue
		}
		if _, duplicate := found[host.CatalogID]; duplicate {
			continue
		}
		if selected[host.CatalogID] > 1 && !workspaceHostRepeatable(host) {
			return WorkspaceLaunchPlan{}, ErrWorkspaceTemplateDupID
		}
		found[host.CatalogID] = struct{}{}
		plan.Hosts = append(plan.Hosts, host)
	}
	for _, id := range hostIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := found[id]; !exists && !slices.Contains(plan.Missing, id) {
			plan.Missing = append(plan.Missing, id)
		}
	}
	if len(plan.Hosts) == 0 {
		return WorkspaceLaunchPlan{Missing: plan.Missing, Layout: layout}, ErrWorkspaceLaunchEmpty
	}
	return plan, nil
}

// DefaultWorkspaceLayout is the layout a launch uses when none was chosen.
func DefaultWorkspaceLayout(hostCount int) layoutcore.LayoutSpec {
	switch {
	case hostCount <= 1:
		return layoutcore.GridSpec(1)
	case hostCount <= 3:
		return layoutcore.GridSpec(uint8(hostCount))
	default:
		return layoutcore.GridSpec(2)
	}
}
