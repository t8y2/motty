package workbench

import (
	"crypto/rand"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitQuickName    = tree.ID(commandsHits, "quick-name")
	hitQuickCommand = tree.ID(commandsHits, "quick-command")
	hitQuickConfirm = tree.ID(commandsHits, "quick-confirm")
	hitQuickCancel  = tree.ID(commandsHits, "quick-cancel")
	hitQuickDismiss = tree.ID(commandsHits, "quick-dismiss")
	hitQuickClose   = tree.ID(commandsHits, "quick-close")
)

type quickSaveDialog struct {
	name, command       ui.Field
	nameForm, groupForm ui.FormFieldState
	group, problem      string
	choices             []string
	fromDraft, run      bool
}

func (state *State) openQuickSave(s *Session, source string, fromDraft bool) {
	if state.modal != modalNone || s == nil || s.term == nil {
		return
	}
	if fromDraft && (s.term.commandDraft == nil || s.term.commandDraft.GetEditor() == nil || s.term.commandDraft.GetEditor().CompositionActive()) {
		return
	}
	command := sanitizeSnippetCommand(source)
	first, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	if first == "" {
		return
	}
	d := &state.snippets.quickSaveDialog
	*d = quickSaveDialog{fromDraft: fromDraft, run: true, group: state.commands.hostGroups[s.savedCatalogID()], choices: slices.Clone(state.snippets.groups)}
	d.name.SetText(cleanSnippetText(first, maxSnippetName))
	d.command.SetText(command)
	d.command.Select(0, 0)
	state.modal = modalQuickSave
	state.modalSession = s.ID
}

func (state *State) declareQuickSaveDialog() {
	d, m := &state.snippets.quickSaveDialog, state.messages.Tools
	const width = 510
	body := float32(218)
	if d.problem != "" {
		body += 24
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), width, "", body)
	dialog := ui.Dialog(ui.DialogSpec{Title: m.SaveAsSnippet, Width: width, Height: height, Layer: dialogLayer, Scope: dialogScope,
		CloseID: hitQuickClose, DismissID: hitQuickDismiss, InitialFocusID: hitQuickName})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).Children(func() {
			ui.Row().FillWidth().Height(62).Gap(14).Children(func() {
				ui.FormField(&d.nameForm, m.SnippetColumnName).Grow(1).MinWidth(0).FillHeight().Children(func() {
					ui.TextField(&d.name, m.SnippetColumnName, m.SnippetNamePlaceholder, ui.WithID(hitQuickName), ui.SelectAllOnFocus()).FillWidth()
				})
				ui.FormField(&d.groupForm, m.SnippetColumnGroup).FillHeight().Width(184).Children(func() {
					combo := ui.Combobox(&d.group, d.choices, nil, m.SnippetColumnGroup).Clearable().Creatable(state.messages.HostGroupCreatePrefix).
						Placeholder(m.CommandsUngrouped).FillWidth().Height(34)
					if name, ok := combo.Created(); ok {
						path := normalizeSnippetGroupPath(name)
						if !validSnippetGroup(name) {
							d.problem = m.SnippetGroupRenameInvalid
							d.group = name
							if !slices.Contains(d.choices, name) {
								d.choices = append(d.choices, name)
							}
							return
						}
						for _, known := range d.choices {
							if sameSnippetGroup(known, path) {
								path = known
								break
							}
						}
						if !slices.Contains(d.choices, path) {
							d.choices = append(d.choices, path)
						}
						d.group = path
						d.problem = ""
					}
				})
			})
			metrics := ui.PageTheme().Metrics
			ui.Column().FillWidth().Grow(1).Gap(metrics.GapItem / 2).Children(func() {
				ui.Text(m.SnippetColumnCommand).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).LineHeight(metrics.FontSizeM + 4).LabelFor(hitQuickCommand)
				ui.TextArea(&d.command, m.SnippetColumnCommand, m.SnippetCommandPlaceholder, ui.WithID(hitQuickCommand), ui.ShowScrollbar()).Mono().FillWidth().Grow(1)
			})
			ui.Checkbox(&d.run, m.SnippetRun).Color(state.pal.text).FillWidth()
			if d.problem != "" {
				ui.Text(d.problem).FontSize(ui.PageTheme().Metrics.FontSizeS).LineHeight(16).Color(state.pal.danger)
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitQuickCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitQuickConfirm, Label: m.SnippetSave, Variant: components.ButtonPrimary})
	})
}

func (state *State) clickQuickSaveDialog(id gfx.ID) {
	switch id {
	case hitQuickCancel, hitQuickClose, hitQuickDismiss:
		state.closeModal()
	case hitQuickConfirm:
		if state.modal == modalQuickSave {
			state.saveQuickCommand()
		}
	}
}

func (state *State) saveQuickCommand() {
	d, m := &state.snippets.quickSaveDialog, state.messages.Tools
	if d.name.GetEditor().CompositionActive() || d.command.GetEditor().CompositionActive() {
		return
	}
	entry := snippet{recordID: rand.Text(), Name: cleanSnippetText(d.name.Text(), maxSnippetName), Command: sanitizeSnippetCommand(d.command.Text()),
		Group: normalizeSnippetGroupPath(d.group), Run: d.run, NoBarHint: true}
	switch {
	case entry.Name == "":
		d.problem = m.SnippetErrorName
		return
	case strings.TrimSpace(entry.Command) == "":
		d.problem = m.SnippetErrorCommand
		return
	case d.group != "" && !validSnippetGroup(d.group):
		d.problem = m.SnippetGroupRenameInvalid
		return
	case len(entry.Command) > maxSnippetCommand || !snippetRecordFits(entry, len(state.snippets.list)):
		d.problem = m.SnippetErrorTooLong
		return
	}
	state.snippets.list = append(state.snippets.list, entry)
	state.refreshSnippets()
	if err := state.saveWithResult(); err != nil {
		// Recovery can reload or reorder the catalog. Only unwind our insertion.
		if at := state.snippetIndexByRecordID(entry.recordID); at >= 0 {
			state.snippets.list = slices.Delete(state.snippets.list, at, at+1)
			state.refreshSnippets()
		}
		d.problem = state.messages.ActionFeedback.ChangeSaveFailed
		return
	}
	if state.activeSessionID == state.modalSession && state.commands.shown {
		if state.activeCommandFilter() != nil && !state.commandGroupVisible(entry.Group) {
			state.toggleCommandGroupVisible(entry.Group)
		}
		if state.commandGroupVisible(entry.Group) {
			for path := commandGroupKey(entry.Group); path != ""; path = snippetGroupParent(path) {
				delete(state.commands.collapsedGroups, path)
			}
			state.commands.revealID = entry.recordID
		}
	}
	state.closeModal()
	state.showActionInfo(m.SnippetSaved, entry.Name)
}
