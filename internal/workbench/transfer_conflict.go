package workbench

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

var (
	hitTransferConflictCancel     = tree.ID(transferCenterHits, "conflict-cancel")
	hitTransferConflictSkipAll    = tree.ID(transferCenterHits, "conflict-skip-all")
	hitTransferConflictReplaceAll = tree.ID(transferCenterHits, "conflict-replace-all")
	hitTransferConflictReplace    = tree.ID(transferCenterHits, "conflict-replace")
	hitTransferConflictRename     = tree.ID(transferCenterHits, "conflict-rename")
	hitTransferRenameField        = tree.ID(transferCenterHits, "rename-field")
	hitTransferRenameSubmit       = tree.ID(transferCenterHits, "rename-submit")
	transferRenameScope           = tree.ID(transferCenterHits, "rename-scope")
)

type uploadRename struct {
	target transferTarget
	field  ui.Field
	err    string
}

// A prompt captures a finite set of conflicts from one connection. New tasks,
// other connections and newer retry attempts cannot inherit its overwrite choice.
func (state *State) pruneTransferConflict(view *sftpView) bool {
	prompt := &view.conflictPrompt
	prompt.targets = slices.DeleteFunc(prompt.targets, func(target transferTarget) bool {
		entry := state.transfers.capturedEntry(target)
		return entry == nil || entry.snapshot.QueueOrder != target.attempt || !transferRetryEligible(entry, true)
	})
	if rename := view.conflictRename; rename != nil && (len(prompt.targets) == 0 || prompt.targets[0] != rename.target) {
		view.conflictRename = nil
	}
	return len(prompt.targets) > 0
}

func (state *State) transferConflictView() *sftpView {
	if !state.transferCenterAvailable() {
		return nil
	}
	// A file tab declares its own prompt; prioritize it so another connection
	// cannot declare a second dialog over that same page.
	if w := state.activeSFTPWindow(); w != nil {
		if !state.transferConflictAllowed(w.view) {
			return nil
		}
		if state.pruneTransferConflict(w.view) {
			return w.view
		}
	}
	if state.activeSection == sectionTerminal && state.filesPanelShown() {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil && session.files.dialog != sftpDialogNone {
			return nil
		}
	}
	for index := range state.transfers.entries {
		view := state.transfers.entries[index].owner
		if view == nil || view.detached != nil || len(view.conflictPrompt.targets) == 0 || !state.transferConflictAllowed(view) {
			continue
		}
		if state.pruneTransferConflict(view) {
			return view
		}
	}
	return nil
}

func (state *State) transferConflictAllowed(view *sftpView) bool {
	if !state.transferCenterAvailable() || view.dialog != sftpDialogNone {
		return false
	}
	w := view.detached
	// A new automatic prompt must wait for an existing choice on this page.
	if (w == nil || w == state.activeSFTPWindow()) && state.transfers.open && len(state.transfers.batch.targets) > 0 {
		return false
	}
	return w == nil || !w.closeConfirm && w.externalConflict == 0 && !w.bookmark.open && !w.fileProperties.open && len(w.ui.queueBatch.targets) == 0
}

func (state *State) transferConflictShowing(view *sftpView) bool {
	if view == nil || len(view.conflictPrompt.targets) == 0 || !state.transferConflictAllowed(view) {
		return false
	}
	for _, target := range view.conflictPrompt.targets {
		entry := state.transfers.capturedEntry(target)
		if entry != nil && entry.snapshot.QueueOrder == target.attempt && transferRetryEligible(entry, true) {
			return true
		}
	}
	return false
}

func (state *State) declareTransferConflict(c ui.C, view *sftpView) {
	if !state.transferConflictAllowed(view) || !state.pruneTransferConflict(view) {
		return
	}
	prompt, m := &view.conflictPrompt, state.messages.Transfers
	entry := state.transfers.capturedEntry(prompt.targets[0])
	if rename := view.conflictRename; rename != nil {
		state.declareUploadRename(c, rename)
		return
	}
	name, details := entry.title, entry.snapshot.UploadConflict
	if entry.snapshot.Operation == sftpclient.OperationUpload {
		name = view.displayFilename(path.Base(entry.snapshot.Destination))
	}
	if details != nil && entry.snapshot.Recursive {
		name = view.displayFilename(details.RemotePath)
	}
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title:       m.ConflictTitle,
		Description: fmt.Sprintf(m.ConflictPromptFmt, name, len(prompt.targets)),
		Width:       560, Layer: dialogLayer + 2, Scope: dialogScope,
		Header:  components.AlertDialogHeader(c.Theme().Metrics),
		CloseID: hitTransferConflictCancel, InitialFocusID: hitTransferConflictCancel, NoClose: true,
	})
	if details != nil {
		dialog.Body(func() {
			files := state.messages.SFTPWindow
			rows := [...][3]string{
				{"", files.Local, files.Remote},
				{files.Size, fmt.Sprintf("%d B", details.LocalSize), fmt.Sprintf("%d B", details.RemoteSize)},
				{files.Modified,
					cmp.Or(transferDetailTime(details.LocalModTime), files.PropertiesUnknown),
					cmp.Or(transferDetailTime(details.RemoteModTime), files.PropertiesUnknown)},
			}
			ui.Column(c).Gap(4).Children(func() {
				for _, row := range rows {
					ui.Row(c).Height(24).Items(ui.Center).Gap(8).Children(func() {
						ui.Text(c, row[0]).Width(76).Shrink(0).FontSize(c.Theme().Metrics.FontSizeS).Color(state.pal.muted)
						for _, value := range row[1:] {
							ui.Text(c, value).Basis(0).Grow(1).FontSize(c.Theme().Metrics.FontSizeM).Color(state.pal.text)
						}
					})
				}
			})
		})
	}
	dialog.Footer(func() {
		actions := []components.ButtonAction{
			{ID: hitTransferConflictCancel, Label: state.messages.Cancel, Variant: components.ButtonOutline},
			{ID: hitTransferConflictSkipAll, Label: m.SkipAll, Variant: components.ButtonOutline},
		}
		if entry.snapshot.CanRenameUpload {
			actions = append(actions, components.ButtonAction{ID: hitTransferConflictRename, Label: state.messages.SFTPRename, Variant: components.ButtonOutline})
		}
		actions = append(actions,
			components.ButtonAction{ID: hitTransferConflictReplaceAll, Label: m.ReplaceAll, Variant: components.ButtonOutline},
			components.ButtonAction{ID: hitTransferConflictReplace, Label: m.Replace, Variant: components.ButtonDefault},
		)
		state.dialogActionFooterSmall(c, actions...)
	})
}

func (state *State) declareUploadRename(c ui.C, rename *uploadRename) {
	m := state.messages
	dialog := ui.Dialog(c, ui.DialogSpec{Title: m.Transfers.UploadAs, Width: 460, Scope: transferRenameScope, Layer: dialogLayer + 2,
		CloseID: hitTransferConflictCancel, InitialFocusID: hitTransferRenameField, NoClose: true})
	dialog.Body(func() {
		ui.TextField(c, &rename.field, m.SFTPNewName, m.SFTPNewName, ui.WithID(hitTransferRenameField)).FillWidth()
		if rename.err != "" {
			ui.Text(c, rename.err).Color(state.pal.danger)
		}
	})
	dialog.Footer(func() {
		state.dialogActionFooterSmall(c,
			components.ButtonAction{ID: hitTransferConflictCancel, Label: m.Cancel, Variant: components.ButtonOutline},
			components.ButtonAction{ID: hitTransferRenameSubmit, Label: m.SFTPUpload, Variant: components.ButtonDefault})
	})
}

func (state *State) submitUploadRename(view *sftpView, rename *uploadRename) {
	name := rename.field.Text()
	if strings.TrimSpace(name) == "" || !validRemoteBaseName(name) || strings.ContainsAny(name, "\r\n") {
		rename.err = state.messages.SFTPErrRenameInvalid
		return
	}
	raw, err := view.remoteFilename(name)
	if err != nil {
		rename.err = state.sftpNameEncodingError(view, name)
		return
	}
	target := rename.target
	if !target.worker.RetryUploadAs(target.id, target.attempt, raw) {
		state.refreshSFTPTransfers(view)
		state.pruneTransferConflict(view)
		if view.conflictRename == rename {
			rename.err = state.messages.SFTPUnavailable
		}
		return
	}
	view.conflictRename = nil
	view.errorText = ""
	state.refreshSFTPTransfers(view)
	state.showTransferConflict(view)
}

func (state *State) clickTransferConflict(view *sftpView, id gfx.ID) bool {
	if !state.transferConflictAllowed(view) || !state.pruneTransferConflict(view) {
		return false
	}
	if rename := view.conflictRename; rename != nil {
		switch id {
		case hitTransferConflictCancel:
			view.conflictRename = nil
		case hitTransferRenameSubmit:
			state.submitUploadRename(view, rename)
		default:
			return false
		}
		view.invalidateDetached()
		return true
	}
	switch id {
	case hitTransferConflictRename:
		target := view.conflictPrompt.targets[0]
		entry := state.transfers.capturedEntry(target)
		if !entry.snapshot.CanRenameUpload {
			return false
		}
		rename := &uploadRename{target: target}
		editor := text.NewEditor(view.displayFilename(path.Base(entry.snapshot.Destination)))
		editor.SetSelection(text.Range{End: editor.RuneCount()})
		rename.field.Bind(editor)
		view.conflictRename = rename
		view.invalidateDetached()
	case hitTransferConflictCancel:
		view.conflictPrompt = transferBatch{}
		view.invalidateDetached()
	case hitTransferConflictSkipAll, hitTransferConflictReplaceAll, hitTransferConflictReplace:
		batch := view.conflictPrompt
		view.conflictPrompt = transferBatch{}
		if id == hitTransferConflictSkipAll {
			batch.policy = sftpclient.ExistingSkip
		}
		if id == hitTransferConflictReplace {
			view.conflictPrompt = batch
			view.conflictPrompt.targets = slices.Clone(batch.targets[1:])
			batch.targets = batch.targets[:1]
		}
		state.dispatchTransferBatch(batch)
		// Conflicts that arrived after this prompt need their own choice.
		state.showTransferConflict(view)
		view.invalidateDetached()
	default:
		return false
	}
	return true
}

func (state *State) transferConflictKey(view *sftpView, event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release || event.Modifiers != 0 || !state.transferConflictAllowed(view) || !state.pruneTransferConflict(view) {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.clickTransferConflict(view, hitTransferConflictCancel)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if view.conflictRename != nil && event.Target == hitTransferRenameField && event.Key == gfx.KeyEnter && !event.Repeat {
		state.clickTransferConflict(view, hitTransferRenameSubmit)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat && state.clickTransferConflict(view, event.Target) {
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}
