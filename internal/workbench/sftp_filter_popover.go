package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// declareSFTPFilterPanel hangs the quick condition controls off the sliders
// button in the filter row. The popover edits the query string; it keeps no
// second set of active conditions.
func (state *State) declareSFTPFilterPanel(view *sftpView, folder *sftpFolder, anchor ui.Box, ids sftpFilterPanelIDs, width float32, commitExt func() bool, afterChange func()) {
	if !folder.filterPanelOpen || !anchor.Valid() {
		return
	}
	if commitExt == nil {
		commitExt = func() bool { return state.commitSFTPFilterExtDraft(view, folder) }
	}
	open := true
	dismissed := ui.Popover(anchor, &open, ui.PopoverSpec{
		Scope: ids.dismiss, DismissID: ids.dismiss, ConsumeOutsidePress: true,
		Align: ui.Start, Offset: 6, Width: width, Title: state.messages.Tools.FilesFilterTitle,
	}, func() {
		state.declareSFTPFilterPanelBody(view, folder, ids, commitExt, afterChange)
	})
	if dismissed || !open {
		state.dismissSFTPFilterPanel(view, folder, false)
		if afterChange != nil {
			afterChange()
		}
	}
}

func (state *State) declareSFTPFilterPanelBody(view *sftpView, folder *sftpFolder, ids sftpFilterPanelIDs, commitExt func() bool, afterChange func()) {
	pal, metrics := state.pal, state.Theme().Metrics
	m := state.messages.Tools
	query := folder.filterQuery
	invalid := folder.filterErr != nil
	ui.Column().FillWidth().Gap(8).Children(func() {
		ui.Row().FillWidth().Items(ui.Center).Children(func() {
			ui.Spacer()
			ui.Button(m.FilesFilterReset).Small().Outline().Shrink(0).Hit(ids.reset, m.FilesFilterReset)
		})
		if invalid {
			ui.Wrap(state.sftpFilterErrorMessage(folder.filterErr)).FontSize(metrics.FontSizeS).LineHeight(17).Color(pal.danger)
		} else if folder.filterNotice != "" {
			ui.Wrap(folder.filterNotice).FontSize(metrics.FontSizeS).LineHeight(17).Color(pal.danger)
		}

		state.declareSFTPFilterGroup(m.FilesFilterKind, func() {
			labels := [...]string{m.FilesFilterKindFile, m.FilesFilterKindFolder, m.FilesFilterKindLink}
			for index, kind := range sftpFilterKindPresets {
				state.declareSFTPFilterChip(labels[index], ids.kinds.At(index), query.kinds&kind != 0, invalid)
			}
		})
		state.declareSFTPFilterGroup(m.FilesFilterType, func() {
			labels := [...]string{
				m.FilesFilterTypeImage, m.FilesFilterTypeDocument, m.FilesFilterTypeSpreadsheet,
				m.FilesFilterTypePresentation, m.FilesFilterTypeArchive, m.FilesFilterTypeAudio,
				m.FilesFilterTypeVideo, m.FilesFilterTypeCode, m.FilesFilterTypeOther,
			}
			for index, category := range sftpFilterTypePresets {
				state.declareSFTPFilterChip(labels[index], ids.types.At(index), query.types&category.bit() != 0, invalid)
			}
		})

		ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
			ui.Text(m.FilesFilterExtension).FontSize(metrics.FontSizeS).Color(pal.muted).Width(72).Shrink(0).Ellipsis()
			if !folder.filterExtUIBound {
				folder.filterExtUI.Bind(&folder.filterExtEditor)
				folder.filterExtUIBound = true
			}
			field := ui.TextField(&folder.filterExtUI, m.FilesFilterExtension, m.FilesFilterExtPlaceholder, ui.WithID(ids.ext)).
				Height(30).Grow(1).Disabled(invalid)
			if field.Changed() {
				state.sftpFilterExtDraftEdited(folder)
			}
			if field.Submitted() {
				state.after(func() {
					if commitExt() && afterChange != nil {
						afterChange()
					}
				})
			}
		})

		state.declareSFTPFilterGroup(m.FilesFilterSize, func() {
			labels := [...]string{
				m.FilesFilterSizeUnder100KB, m.FilesFilterSizeUnder1MB, m.FilesFilterSizeAtLeast1MB,
				m.FilesFilterSizeAtLeast100MB, m.FilesFilterSizeAtLeast1GB,
			}
			for index, preset := range sftpFilterSizePresets {
				state.declareSFTPFilterChip(labels[index], ids.sizes.At(index), query.sizePresetActive(preset.op, preset.bytes), invalid)
			}
		})
		state.declareSFTPFilterGroup(m.FilesFilterModified, func() {
			labels := [...]string{m.FilesFilterAge24Hours, m.FilesFilterAge7Days, m.FilesFilterAge30Days}
			for index, age := range sftpFilterAgePresets {
				state.declareSFTPFilterChip(labels[index], ids.ages.At(index), query.agePresetActive(age), invalid)
			}
			state.declareSFTPFilterChip(m.FilesFilterToday, ids.today, query.todayPresetActive(time.Now().Format("2006-01-02")), invalid)
		})
		ui.Wrap(m.FilesFilterCustomHint).FontSize(metrics.FontSizeS).LineHeight(17).Color(pal.muted)
	})
}

func (state *State) sftpFilterExtDraftEdited(folder *sftpFolder) {
	draft := folder.filterExtEditor.String()
	if draft == filterCommittedExtDisplay(folder) {
		folder.filterNotice = ""
		return
	}
	if _, err := parseSFTPFilterExtDraft(draft); err != nil {
		folder.filterNotice = state.sftpFilterErrorMessage(err)
	} else {
		folder.filterNotice = ""
	}
}

func (state *State) declareSFTPFilterGroup(title string, controls func()) {
	pal, metrics := state.pal, state.Theme().Metrics
	ui.Row().FillWidth().Gap(8).Items(ui.Start).Children(func() {
		ui.Text(title).FontSize(metrics.FontSizeS).Color(pal.muted).Width(72).Shrink(0).Ellipsis()
		ui.Flow().Grow(1).MinWidth(0).Gap(6).LineGap(6).Children(controls)
	})
}

func (state *State) declareSFTPFilterChip(label string, id gfx.ID, active, disabled bool) {
	button := ui.Button(label).Height(28).Shrink(0)
	if active {
		button = button.Secondary()
	} else {
		button = button.Outline()
	}
	if disabled {
		button = button.Disabled(true)
	}
	button.Hit(id, label)
}

func sftpWindowFilterPanelIDsFor(side int) sftpFilterPanelIDs {
	return sftpFilterPanelIDs{
		options: sftpWindowFilterOptions[side], reset: sftpWindowFilterReset[side], ext: sftpWindowFilterExt[side],
		today: sftpWindowFilterToday[side], dismiss: sftpWindowFilterDismiss[side],
		kinds: sftpWindowFilterKind[side], types: sftpWindowFilterType[side], sizes: sftpWindowFilterSize[side], ages: sftpWindowFilterAge[side],
	}
}
