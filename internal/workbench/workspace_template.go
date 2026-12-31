package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	layoutcore "motty/internal/workspace"
)

const (
	maxWorkspaceTemplateNameRunes = 80
	maxWorkspaceTemplateHosts     = layoutcore.MaxPanes
)

var (
	ErrWorkspaceTemplateName       = errors.New("workbench: workspace template needs a name")
	ErrWorkspaceTemplateHosts      = errors.New("workbench: workspace template needs 1 to 12 hosts")
	ErrWorkspaceTemplateHostID     = errors.New("workbench: workspace template host id is invalid")
	ErrWorkspaceTemplateDupID      = errors.New("workbench: only local terminals and SSH hosts may repeat in a workspace template")
	ErrWorkspaceTemplateLayout     = errors.New("workbench: workspace template layout is invalid")
	ErrWorkspaceTemplateID         = errors.New("workbench: workspace template id is invalid")
	ErrWorkspaceSaveEmptyPane      = errors.New("workbench: workspace has an empty pane")
	ErrWorkspaceSaveMissingSession = errors.New("workbench: workspace pane has no session")
	ErrWorkspaceSaveMissingHost    = errors.New("workbench: workspace pane has no stable host reference")
)

// WorkspaceCommand configures one SSH terminal within a workspace.
type WorkspaceCommand struct {
	Command string `json:"command"`
}

func (command WorkspaceCommand) normalized() WorkspaceCommand {
	command.Command = restoredSingleLineCommand(command.Command)
	return command
}

// WorkspaceTemplate is the small, shareable definition of a saved workspace.
// It references catalog hosts, this computer's default local terminal, or one
// named local shell, and never contains credentials, sessions, or terminal
// state.
type WorkspaceTemplate struct {
	// Indexed like HostIDs, but kept out of the shared template record.
	localDirectories []string

	// Repeated hosts can have a different command in each pane. Templates
	// with unique hosts keep the original host-keyed commands format.
	PaneCommands []WorkspaceCommand `json:"pane_commands,omitempty"`

	Commands map[string]WorkspaceCommand `json:"commands,omitempty"`
	ID       string                      `json:"id"`
	Name     string                      `json:"name"`
	HostIDs  []string                    `json:"host_ids"`
	// Layout is left out when it is zero. A record from before layouts existed
	// holds only Columns, and the save that projects such a record re-encodes
	// it; a zero kind has no name to write and would otherwise fail every save
	// for as long as that record is stored.
	Layout layoutcore.LayoutSpec `json:"layout,omitzero"`
	// Columns is read from files written before layouts existed, which stored
	// only a grid width. normalizeWorkspaceTemplate folds it into Layout.
	Columns uint8 `json:"columns,omitempty"`
}

// A template can be edited on another device. Only reuse this device's
// directories while the saved pane references still match the template.
type savedWorkspaceDirectories struct {
	HostIDs []string `json:"host_ids"`
	Paths   []string `json:"paths"`
}

func (saved *savedState) saveWorkspaceTemplates(templates []WorkspaceTemplate) {
	saved.WorkspaceTemplates = cloneWorkspaceTemplates(templates)
	saved.WorkspaceDirectories = nil
	for i := range saved.WorkspaceTemplates {
		template := &saved.WorkspaceTemplates[i]
		if template.localDirectories == nil {
			continue
		}
		if saved.WorkspaceDirectories == nil {
			saved.WorkspaceDirectories = make(map[string]savedWorkspaceDirectories)
		}
		saved.WorkspaceDirectories[template.ID] = savedWorkspaceDirectories{
			HostIDs: template.HostIDs, Paths: template.localDirectories,
		}
		template.localDirectories = nil
	}
}

func (state *State) restoreWorkspaceTemplates(saved savedState) {
	state.templates = state.templates[:0]
	for _, template := range saved.WorkspaceTemplates {
		normalized, err := normalizeWorkspaceTemplate(template)
		if err != nil {
			continue
		}
		dirs := saved.WorkspaceDirectories[normalized.ID]
		if len(dirs.Paths) == len(normalized.HostIDs) && slices.Equal(dirs.HostIDs, normalized.HostIDs) {
			for i, dir := range dirs.Paths {
				normalized.setLocalDirectory(i, dir)
			}
		}
		state.templates = append(state.templates, normalized)
	}
}

func (template *WorkspaceTemplate) setLocalDirectory(index int, directory string) {
	if !validLocalDirectory(directory) {
		return
	}
	id := template.HostIDs[index]
	if _, named := workspaceLocalShellRef(id); !named && id != workspaceLocalTerminalRef {
		return
	}
	if template.localDirectories == nil {
		template.localDirectories = make([]string, len(template.HostIDs))
	}
	template.localDirectories[index] = directory
}

func (template WorkspaceTemplate) paneCommand(index int) WorkspaceCommand {
	if index < len(template.PaneCommands) {
		return template.PaneCommands[index]
	}
	return template.Commands[template.HostIDs[index]]
}

func (template WorkspaceTemplate) paneCommands() []WorkspaceCommand {
	commands := make([]WorkspaceCommand, len(template.HostIDs))
	for index := range commands {
		commands[index] = template.paneCommand(index)
	}
	return commands
}

func (template *WorkspaceTemplate) setPaneCommands(commands []WorkspaceCommand) {
	template.Commands, template.PaneCommands = nil, nil
	clean := make([]WorkspaceCommand, len(commands))
	hasCommand := false
	for index, command := range commands {
		if template.HostIDs[index] != workspaceLocalTerminalRef {
			clean[index] = command.normalized()
			hasCommand = hasCommand || clean[index].Command != ""
		}
	}
	if !hasCommand {
		return
	}
	for index, id := range template.HostIDs {
		if slices.Contains(template.HostIDs[:index], id) {
			template.PaneCommands = clean
			return
		}
	}
	template.Commands = make(map[string]WorkspaceCommand)
	for index, command := range clean {
		if command.Command != "" {
			template.Commands[template.HostIDs[index]] = command
		}
	}
}

// NewWorkspaceTemplate validates a new template and assigns its stable id.
func NewWorkspaceTemplate(name string, hostIDs []string, layout layoutcore.LayoutSpec) (WorkspaceTemplate, error) {
	template := WorkspaceTemplate{
		Name: name, HostIDs: slices.Clone(hostIDs), Layout: layout,
	}
	if err := template.validate(); err != nil {
		return WorkspaceTemplate{}, err
	}
	id, err := newWorkspaceTemplateID()
	if err != nil {
		return WorkspaceTemplate{}, err
	}
	template.ID = id
	return template, nil
}

// validate normalizes and checks every field except the id.
func (template *WorkspaceTemplate) validate() error {
	template.Name = strings.TrimSpace(template.Name)
	if !validWorkspaceTemplateName(template.Name) {
		return ErrWorkspaceTemplateName
	}
	if len(template.HostIDs) == 0 || len(template.HostIDs) > maxWorkspaceTemplateHosts {
		return ErrWorkspaceTemplateHosts
	}
	if template.Layout.Validate(len(template.HostIDs)) != nil {
		return ErrWorkspaceTemplateLayout
	}
	if len(template.PaneCommands) != 0 && len(template.PaneCommands) != len(template.HostIDs) {
		return errors.New("workbench: workspace pane commands must match the number of panes")
	}
	for index, hostID := range template.HostIDs {
		hostID = strings.TrimSpace(hostID)
		if hostID != workspaceLocalTerminalRef {
			if _, shell := workspaceLocalShellRef(hostID); !shell && (!validCatalogID(hostID) || hostID == "") {
				return ErrWorkspaceTemplateHostID
			}
		}
		template.HostIDs[index] = hostID
	}
	if len(template.Commands) > 0 || len(template.PaneCommands) > 0 {
		template.setPaneCommands(template.paneCommands())
	} else {
		template.Commands, template.PaneCommands = nil, nil
	}
	return nil
}

// Validate checks a template loaded from persistence, including its id.
func (template WorkspaceTemplate) Validate() error {
	_, err := normalizeWorkspaceTemplate(template)
	return err
}

// normalizeWorkspaceTemplate validates a stored template and returns the
// normalized value persistence should keep instead of discarding it.
func normalizeWorkspaceTemplate(template WorkspaceTemplate) (WorkspaceTemplate, error) {
	if !validWorkspaceTemplateID(template.ID) {
		return WorkspaceTemplate{}, ErrWorkspaceTemplateID
	}
	template.HostIDs = slices.Clone(template.HostIDs)
	if template.Layout.Kind == 0 && template.Columns != 0 {
		template.Layout = layoutcore.GridSpec(template.Columns)
	}
	template.Columns = 0
	if err := template.validate(); err != nil {
		return WorkspaceTemplate{}, err
	}
	return template, nil
}

func validWorkspaceTemplateID(id string) bool {
	if len(id) != len("ws_")+32 || !strings.HasPrefix(id, "ws_") {
		return false
	}
	_, err := hex.DecodeString(id[len("ws_"):])
	return err == nil
}

func newWorkspaceTemplateID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("workbench: generate workspace template id: %w", err)
	}
	return "ws_" + hex.EncodeToString(raw[:]), nil
}

func validWorkspaceTemplateName(value string) bool {
	return value != "" && utf8.RuneCountInString(value) <= maxWorkspaceTemplateNameRunes &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) })
}
