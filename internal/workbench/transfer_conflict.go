package workbench

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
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

type transferAutoDecision struct {
	worker  *sftpclient.Worker
	attempt uint64
	policy  sftpclient.ExistingPolicy
}

type uploadBatchRef struct {
	worker *sftpclient.Worker
	batch  uint64
}

func (view *sftpView) recordUploadBatch(ids []uint64) {
	if view == nil || view.worker == nil || len(ids) < 2 {
		return
	}
	view.uploadBatchSeq++
	if view.uploadBatches == nil {
		view.uploadBatches = make(map[uint64]uploadBatchRef, len(ids))
	}
	ref := uploadBatchRef{worker: view.worker, batch: view.uploadBatchSeq}
	for _, id := range ids {
		if id != 0 {
			view.uploadBatches[id] = ref
		}
	}
}

func (state *State) pruneUploadBatches(view *sftpView) {
	if view == nil || len(view.uploadBatches) == 0 {
		return
	}
	for id, ref := range view.uploadBatches {
		if view.worker == nil || view.worker != ref.worker {
			delete(view.uploadBatches, id)
			continue
		}
		at := slices.IndexFunc(state.transfers.entries, func(e transferEntry) bool {
			return e.owner == view && e.snapshot.ID == id && !e.removed
		})
		if at < 0 {
			delete(view.uploadBatches, id)
			continue
		}
		entry := &state.transfers.entries[at]
		if !transferActive(entry.snapshot) && !transferRetryEligible(entry, true) {
			delete(view.uploadBatches, id)
		}
	}
}

// A prompt captures a finite set of conflicts from one connection, plus any
// still-active uploads from the same originating upload batch(es) so a
// multi-file upload is answered in one click. Unrelated downloads, other
// batches, new tasks queued afterward, other connections and newer retry
// attempts cannot inherit its overwrite choice.
func (state *State) pruneTransferConflict(view *sftpView) bool {
	prompt := &view.conflictPrompt
	if len(prompt.pending) > 0 {
		prompt.pending = slices.DeleteFunc(prompt.pending, func(target transferTarget) bool {
			entry := state.transfers.capturedEntry(target)
			if entry == nil || entry.snapshot.QueueOrder != target.attempt {
				return true
			}
			if transferRetryEligible(entry, true) {
				if !slices.ContainsFunc(prompt.targets, func(existing transferTarget) bool {
					return existing.entry == target.entry && existing.id == target.id && existing.attempt == target.attempt
				}) {
					prompt.targets = append(prompt.targets, target)
				}
				return true
			}
			return !transferActive(entry.snapshot)
		})
	}
	prompt.targets = slices.DeleteFunc(prompt.targets, func(target transferTarget) bool {
		entry := state.transfers.capturedEntry(target)
		return entry == nil || entry.snapshot.QueueOrder != target.attempt || !transferRetryEligible(entry, true)
	})
	if len(prompt.targets) == 0 {
		prompt.pending = nil
		return false
	}
	return true
}

func (state *State) recordPendingTransferConflict(view *sftpView, pending []transferTarget, policy sftpclient.ExistingPolicy) {
	if len(pending) == 0 {
		return
	}
	if view.conflictAuto == nil {
		view.conflictAuto = make(map[uint64]transferAutoDecision, len(pending))
	}
	for _, target := range pending {
		if target.owner != view || target.worker == nil {
			continue
		}
		view.conflictAuto[target.id] = transferAutoDecision{
			worker:  target.worker,
			attempt: target.attempt,
			policy:  policy,
		}
	}
}

// applyPendingTransferConflicts applies any recorded bulk conflict decision
// (Replace All / Skip All) to already-queued transfers from that prompt once
// they report a conflict, and prunes decisions whose transfers have settled.
// When transferID is non-zero, it reports whether that transfer no longer needs
// a conflict prompt.
func (state *State) applyPendingTransferConflicts(view *sftpView, transferID uint64) bool {
	if view == nil {
		return false
	}
	handled := false
	retried := false
	for id, decision := range view.conflictAuto {
		if view.worker == nil || view.worker != decision.worker {
			delete(view.conflictAuto, id)
			continue
		}
		at := slices.IndexFunc(state.transfers.entries, func(e transferEntry) bool {
			return e.owner == view && e.snapshot.ID == id && !e.removed
		})
		if at < 0 {
			delete(view.conflictAuto, id)
			continue
		}
		entry := &state.transfers.entries[at]
		if entry.snapshot.QueueOrder != decision.attempt {
			delete(view.conflictAuto, id)
			continue
		}
		if transferRetryEligible(entry, true) {
			delete(view.conflictAuto, id)
			if decision.worker.Retry(id, decision.policy) {
				retried = true
				view.errorText = ""
				if id == transferID {
					handled = true
				}
			}
			continue
		}
		if !transferActive(entry.snapshot) {
			delete(view.conflictAuto, id)
		}
	}
	if retried {
		state.refreshSFTPTransfers(view)
	}
	state.pruneUploadBatches(view)
	if transferID != 0 && !handled {
		at := slices.IndexFunc(state.transfers.entries, func(e transferEntry) bool {
			return e.owner == view && e.snapshot.ID == transferID && !e.removed
		})
		if at < 0 || !transferRetryEligible(&state.transfers.entries[at], true) {
			handled = true
		}
	}
	return handled
}

// transferConflictOrigin returns the captured origin of view's pending
// automatic conflict prompt, falling back to view's own origin when empty.
func (state *State) transferConflictOrigin(view *sftpView) transferOrigin {
	if view == nil {
		return transferOriginMain
	}
	if len(view.conflictPrompt.targets) > 0 {
		if entry := state.transfers.capturedEntry(view.conflictPrompt.targets[0]); entry != nil {
			return entry.origin
		}
		return view.conflictPrompt.origin
	}
	return transferOriginFor(view)
}

// transferConflictDetachedWindow returns the detached dual-pane workspace
// window that should host view's conflict prompt, or nil when the main window
// hosts it.
func (state *State) transferConflictDetachedWindow(view *sftpView) *sftpWindow {
	if state.transferConflictOrigin(view) == transferOriginSFTPWorkspace && state.sftpWorkspaceDetached() {
		return state.sftpWorkspace
	}
	return nil
}

func (state *State) conflictDeclaredByActiveSFTPWindow(view *sftpView) bool {
	w := state.activeSFTPWindow()
	return w != nil && w.ownsTransferConflict(view)
}

func (w *sftpWindow) ownsTransferConflict(view *sftpView) bool {
	if w == nil || w.owner == nil || view == nil {
		return false
	}
	return w.owner.transferConflictOrigin(view) == transferOriginSFTPWorkspace
}

func (state *State) transferConflictView() *sftpView {
	if !state.transferCenterAvailable() {
		return nil
	}
	// A file tab declares its own prompt; prioritize it so another connection
	// cannot declare a second dialog over that same page.
	if w := state.activeSFTPWindow(); w != nil {
		if w.openDialogTab() != nil {
			return nil
		}
		if conflict := w.windowTransferConflict(); conflict != nil {
			return conflict
		}
	}
	if state.activeSection == sectionTerminal && state.filesPanelShown() {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil && session.files.dialogOpen() {
			return nil
		}
	}
	for index := range state.transfers.entries {
		view := state.transfers.entries[index].owner
		if view == nil || len(view.conflictPrompt.targets) == 0 || state.transferConflictDetachedWindow(view) != nil || !state.transferConflictAllowed(view) {
			continue
		}
		if state.pruneTransferConflict(view) {
			return view
		}
	}
	return nil
}

// One page has one automatic prompt. Keep its owner and attempt stable
// until the user answers, even if an earlier tab reports a new conflict.
func (w *sftpWindow) presentedTransferConflict() *sftpView {
	target := w.presentedConflict
	v := target.owner
	if v == nil || !w.ownsTransferConflict(v) || !w.owner.transferConflictAllowed(v) || !w.owner.pruneTransferConflict(v) ||
		v.conflictPrompt.targets[0] != target {
		return nil
	}
	return v
}

func (w *sftpWindow) windowTransferConflict() *sftpView {
	if w.openDialogTab() != nil {
		return nil
	}
	if v := w.presentedTransferConflict(); v != nil {
		return v
	}
	for side := range w.panes {
		for _, tab := range w.panes[side].tabs {
			if tab == nil || tab.closed || tab.view == nil || len(tab.view.conflictPrompt.targets) == 0 || !w.ownsTransferConflict(tab.view) {
				continue
			}
			if w.owner.transferConflictAllowed(tab.view) && w.owner.pruneTransferConflict(tab.view) {
				return tab.view
			}
		}
	}
	for index := range w.owner.transfers.entries {
		view := w.owner.transfers.entries[index].owner
		if view == nil || len(view.conflictPrompt.targets) == 0 || !w.ownsTransferConflict(view) {
			continue
		}
		if w.owner.transferConflictAllowed(view) && w.owner.pruneTransferConflict(view) {
			return view
		}
	}
	return nil
}

func (state *State) transferConflictAllowed(view *sftpView) bool {
	if view == nil || view.dialog != sftpDialogNone {
		return false
	}
	origin := state.transferConflictOrigin(view)
	center := state.transferViewForTransferOrigin(origin)
	if !state.transferCenterAvailableFor(center) || center.open && len(center.batch.targets) > 0 {
		return false
	}
	if w := state.transferConflictDetachedWindow(view); w != nil {
		return !w.closeConfirm && !w.sudoSFTPOpen && w.externalConflict == 0 && w.openBookmarkTab() == nil && !w.fileProperties.open
	}
	if origin == transferOriginSFTPWorkspace {
		if w := state.activeSFTPWindow(); w != nil {
			return !w.closeConfirm && !w.sudoSFTPOpen && w.externalConflict == 0 && w.openBookmarkTab() == nil && !w.fileProperties.open
		}
	}
	return true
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

func (state *State) declareTransferConflict(view *sftpView) {
	if !state.transferConflictAllowed(view) || !state.pruneTransferConflict(view) {
		return
	}
	prompt, m := &view.conflictPrompt, state.messages.Transfers
	entry := state.transfers.capturedEntry(prompt.targets[0])
	name, details := entry.title, entry.snapshot.UploadConflict
	if entry.snapshot.Operation == sftpclient.OperationDownload && !entry.snapshot.Recursive {
		name = filepath.Base(entry.snapshot.Destination)
	} else if details != nil && details.MergeDirectory {
		name = view.displayFilename(path.Base(details.RemotePath))
	} else if details != nil && entry.snapshot.Recursive {
		name = view.displayFilename(details.RemotePath)
	} else if entry.snapshot.Archive != nil && entry.snapshot.ConflictPath != "" {
		name = view.displayFilename(entry.snapshot.ConflictPath)
	}
	// Bulk answers only exist when the prompt speaks for more than one file of
	// the same upload batch; a lone conflict offers the same three choices as
	// the download conflict dialog.
	others := len(prompt.targets) + len(prompt.pending) - 1
	title, action := m.ConflictTitle, m.Replace
	description := fmt.Sprintf(m.ConflictPromptFmt, name)
	switch entry.snapshot.Conflict {
	case sftpclient.DestinationRemoved:
		title, action = m.DestinationRemoved, m.Recreate
		description = fmt.Sprintf(m.RecreateFmt, name)
	case sftpclient.DestinationChanged:
		title = m.DestinationChanged
		description = fmt.Sprintf(m.ReplaceChangedFmt, name)
	default:
		if details != nil && details.MergeDirectory {
			title, action = m.FolderConflictTitle, m.MergeAndReplace
			promptFmt := m.FolderMergeFmt
			if entry.snapshot.Archive != nil {
				promptFmt = m.BundleMergeFmt
			}
			description = fmt.Sprintf(promptFmt, name)
		}
		if others > 0 {
			description = fmt.Sprintf(m.ConflictBatchPromptFmt, description, others)
		}
	}
	actions := []components.ButtonAction{
		{ID: hitTransferConflictCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
	}
	if others > 0 {
		actions = append(actions,
			components.ButtonAction{ID: hitTransferConflictSkipAll, Label: m.SkipAll, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitTransferConflictReplaceAll, Label: m.ReplaceAll, Variant: components.ButtonDefault},
		)
	}
	actions = append(actions, components.ButtonAction{ID: hitTransferConflictReplace, Label: action, Variant: components.ButtonDanger})
	if canKeepBoth(entry) {
		actions = append(actions, components.ButtonAction{ID: hitTransferConflictKeepBoth, Label: state.messages.SFTPDownloadKeepBoth, Variant: components.ButtonPrimary})
	}

	// Keep the entire conflict choice visible even when the translated
	// batch actions need more room than the description.
	theme := ui.PageTheme()
	metrics := theme.Metrics
	width := 2*(metrics.PadSurface+metrics.GapItem) + float32(len(actions)-1)*metrics.GapItem
	button := components.BeginButton(ui.Canvas(), *theme, gfx.ID{}, gfx.Rect{}).Small()
	for _, item := range actions {
		width += max(style.DialogButtonMinWidth, button.SizeToFit(item.Label).BoundsWidth())
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title:       title,
		Description: description,
		Width:       max(560, width), Layer: dialogLayer + 2, Scope: dialogScope,
		Header:  components.AlertDialogHeader(metrics),
		CloseID: hitTransferConflictCancel, InitialFocusID: hitTransferConflictCancel, NoClose: true,
	})
	if details != nil && !details.MergeDirectory {
		dialog.Body(func() {
			files := state.messages.SFTPWindow
			rows := [...][3]string{
				{"", files.Local, files.Remote},
				{files.Size, formatBytes(details.LocalSize), formatBytes(details.RemoteSize)},
				{files.Modified,
					cmp.Or(transferDetailTime(details.LocalModTime), files.PropertiesUnknown),
					cmp.Or(transferDetailTime(details.RemoteModTime), files.PropertiesUnknown)},
			}
			ui.Column().Gap(4).Children(func() {
				for _, row := range rows {
					ui.Row().Height(24).Items(ui.Center).Gap(8).Children(func() {
						ui.Text(row[0]).Width(76).Shrink(0).FontSize(ui.PageTheme().Metrics.FontSizeS).Color(state.pal.muted)
						for _, value := range row[1:] {
							ui.Text(value).Basis(0).Grow(1).FontSize(ui.PageTheme().Metrics.FontSizeM).Color(state.pal.text)
						}
					})
				}
			})
		})
	}
	dialog.Footer(func() {
		state.dialogActionFooterSmall(actions...)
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
	target := view.conflictPrompt.targets[0]
	origin := state.transferConflictOrigin(view)
	w := state.transferConflictDetachedWindow(view)
	if w == nil {
		if active := state.activeSFTPWindow(); active != nil && active.ownsTransferConflict(view) {
			w = active
		}
	}
	if w != nil && w.presentedConflict.owner != nil && w.presentedConflict != target {
		// Never apply a late click to the next prompt.
		return true
	}
	switch id {
	case hitTransferConflictCancel:
		view.conflictPrompt = transferBatch{}
		state.invalidateTransferViews()
	case hitTransferConflictSkipAll, hitTransferConflictReplaceAll, hitTransferConflictReplace, hitTransferConflictKeepBoth:
		if len(view.conflictPrompt.pending) > 0 && view.worker != nil {
			state.refreshSFTPTransfers(view)
			if !state.pruneTransferConflict(view) || view.conflictPrompt.targets[0] != target {
				state.invalidateTransferViews()
				return true
			}
		}
		batch := view.conflictPrompt
		if id == hitTransferConflictKeepBoth && !canKeepBoth(state.transfers.capturedEntry(batch.targets[0])) {
			return false
		}
		view.conflictPrompt = transferBatch{}
		if id == hitTransferConflictReplace || id == hitTransferConflictKeepBoth {
			view.conflictPrompt = batch
			view.conflictPrompt.targets = slices.Clone(batch.targets[1:])
			if len(view.conflictPrompt.targets) == 0 {
				view.conflictPrompt.pending = nil
			}
			batch.targets = batch.targets[:1]
			batch.pending = nil
		}
		switch id {
		case hitTransferConflictSkipAll:
			batch.policy = sftpclient.ExistingSkip
		case hitTransferConflictKeepBoth:
			batch.policy = sftpclient.ExistingKeepBoth
		}
		if id == hitTransferConflictReplaceAll || id == hitTransferConflictSkipAll {
			state.recordPendingTransferConflict(view, batch.pending, batch.policy)
		}
		state.dispatchTransferBatchFor(state.transferViewForTransferOrigin(origin), batch)
		state.applyPendingTransferConflicts(view, 0)
		// Conflicts that arrived after this prompt need their own choice.
		state.showTransferConflict(view)
		state.invalidateTransferViews()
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
