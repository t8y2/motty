package workbench

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

var (
	hitTransferConflictCancel     = tree.ID(transferCenterHits, "conflict-cancel")
	hitTransferConflictSkipAll    = tree.ID(transferCenterHits, "conflict-skip-all")
	hitTransferConflictKeepBoth   = tree.ID(transferCenterHits, "conflict-keep-both")
	hitTransferConflictReplaceAll = tree.ID(transferCenterHits, "conflict-replace-all")
	hitTransferConflictReplace    = tree.ID(transferCenterHits, "conflict-replace")
)

// A prompt captures a finite set of conflicts from one connection. New tasks,
// other connections and newer retry attempts cannot inherit its overwrite choice.
func (state *State) pruneTransferConflict(view *sftpView) bool {
	prompt := &view.conflictPrompt
	prompt.targets = slices.DeleteFunc(prompt.targets, func(target transferTarget) bool {
		entry := state.transfers.capturedEntry(target)
		return entry == nil || entry.snapshot.QueueOrder != target.attempt || !transferRetryEligible(entry, true)
	})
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
	return w == nil || !w.closeConfirm && !w.sudoSFTPOpen && w.externalConflict == 0 && !w.bookmark.open && !w.fileProperties.open && len(w.ui.queueBatch.targets) == 0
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
	name, details := entry.title, entry.snapshot.UploadConflict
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
				{files.Size, formatBytes(details.LocalSize), formatBytes(details.RemoteSize)},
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
		if canKeepBoth(entry) {
			actions = append(actions, components.ButtonAction{ID: hitTransferConflictKeepBoth, Label: state.messages.SFTPDownloadKeepBoth, Variant: components.ButtonOutline})
		}
		actions = append(actions,
			components.ButtonAction{ID: hitTransferConflictReplaceAll, Label: m.ReplaceAll, Variant: components.ButtonOutline},
			components.ButtonAction{ID: hitTransferConflictReplace, Label: m.Replace, Variant: components.ButtonDefault},
		)
		state.dialogActionFooterSmall(c, actions...)
	})
}

func canKeepBoth(entry *transferEntry) bool {
	if entry == nil || entry.snapshot.Recursive {
		return false
	}
	return entry.snapshot.Operation == sftpclient.OperationUpload ||
		entry.snapshot.Operation == sftpclient.OperationRemoteCopy
}

func (state *State) clickTransferConflict(view *sftpView, id gfx.ID) bool {
	if !state.transferConflictAllowed(view) || !state.pruneTransferConflict(view) {
		return false
	}
	switch id {
	case hitTransferConflictCancel:
		view.conflictPrompt = transferBatch{}
		view.invalidateDetached()
	case hitTransferConflictSkipAll, hitTransferConflictReplaceAll, hitTransferConflictReplace, hitTransferConflictKeepBoth:
		batch := view.conflictPrompt
		if id == hitTransferConflictKeepBoth && !canKeepBoth(state.transfers.capturedEntry(batch.targets[0])) {
			return false
		}
		view.conflictPrompt = transferBatch{}
		if id == hitTransferConflictReplace || id == hitTransferConflictKeepBoth {
			view.conflictPrompt = batch
			view.conflictPrompt.targets = slices.Clone(batch.targets[1:])
			batch.targets = batch.targets[:1]
		}
		switch id {
		case hitTransferConflictSkipAll:
			batch.policy = sftpclient.ExistingSkip
		case hitTransferConflictKeepBoth:
			batch.policy = sftpclient.ExistingKeepBoth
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
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat && state.clickTransferConflict(view, event.Target) {
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}
