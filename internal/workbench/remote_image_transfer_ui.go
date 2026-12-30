package workbench

import (
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

var (
	hitImageTransferDismiss   = tree.ID(remoteToolsHits, "image-transfer-dismiss")
	hitImageTransferClose     = tree.ID(remoteToolsHits, "image-transfer-close")
	hitImageTransferStart     = tree.ID(remoteToolsHits, "image-transfer-start")
	hitImageTransferCancel    = tree.ID(remoteToolsHits, "image-transfer-cancel")
	hitImageTransferRetry     = tree.ID(remoteToolsHits, "image-transfer-retry")
	hitImageTransferAuthField = tree.Sub(remoteToolsHits, tree.Name("image-transfer-auth-field"))
)

func (state *State) imageTransferStageText(stage imageTransferStage) string {
	m := state.messages.Tools
	switch stage {
	case imageTransferStagePreparing:
		return m.RemoteImageTransferStagePreparing
	case imageTransferStageStreaming:
		return m.RemoteImageTransferStageStreaming
	case imageTransferStageVerifying:
		return m.RemoteImageTransferStageVerifying
	case imageTransferStageDone:
		return m.RemoteImageTransferStageDone
	case imageTransferStagePresent:
		return m.RemoteImageTransferStagePresent
	case imageTransferStageCanceled:
		return m.RemoteImageTransferStageCanceled
	case imageTransferStageQueued:
		return m.RemoteImageTransferStageQueued
	}
	return m.RemoteImageTransferStageFailed
}

func (state *State) imageTransferStageColor(stage imageTransferStage, rp remoteVisualColors) gfx.Color {
	switch stage {
	case imageTransferStageDone, imageTransferStagePresent:
		return rp.green
	case imageTransferStageFailed:
		return rp.red
	case imageTransferStageCanceled, imageTransferStageQueued:
		return rp.muted
	case imageTransferStageVerifying:
		return rp.blue
	}
	return rp.green
}

// declareImageTransferDialog declares the image transfer overlay: the target
// picker while no job runs, and the stream's progress or result once one does.
func (state *State) declareImageTransferDialog() {
	it := state.imageTransfer
	if it == nil || !it.open {
		return
	}
	state.refreshImageTransferTargets(it)
	m := state.messages.Tools
	rp := state.remoteColors()
	width := min(float32(620), max(ui.PageBounds().Width-32, 440))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.RemoteImageTransferTitle, Description: m.RemoteImageTransferDescription,
		Width: width, Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitImageTransferDismiss, CloseID: hitImageTransferClose,
	})
	dialog.Body(func() {
		ui.Column().FillWidth().Gap(10).PadSides(4, 4, 8, 4).Children(func() {
			if len(it.images) > 2 {
				ui.Scroll().FillWidth().MaxHeight(140).Scrollbars().Children(func() {
					ui.Column().FillWidth().Gap(6).Children(func() {
						for _, source := range it.images {
							state.declareImageTransferSourceCard(source, rp)
						}
					})
				})
			} else {
				ui.Column().FillWidth().Gap(6).Children(func() {
					for _, source := range it.images {
						state.declareImageTransferSourceCard(source, rp)
					}
				})
			}
			if it.batch != nil {
				state.declareImageTransferBatch(it, rp)
				return
			}
			if it.job != nil {
				state.declareImageTransferProgress(it.job, rp)
				return
			}
			ui.Row().FillWidth().Items(ui.Center).Gap(8).MarginTop(2).Children(func() {
				ui.Text(m.RemoteImageTransferTargets).FontSize(12.5).Weight(gfx.WeightSemibold).Color(rp.text).Grow(1)
				if len(it.targets) > 0 {
					count := fmt.Sprint(len(it.targets))
					ui.Badge(count).Height(20).PadX(7).PadY(0).Items(ui.Center).Radius(10).Background(rp.border).Shrink(0).Children(func() {
						ui.Text(count).FontSize(10.5).Weight(gfx.WeightMedium).Color(rp.muted)
					})
				}
				if ui.Button(m.RemoteImageTransferProbe).Icon(lucideIcons[iconRefresh]).Ghost().Small().Shrink(0).Tooltip(m.RemoteImageTransferProbeHint).Clicked() {
					ui.After(state.reprobeImageTransfer)
				}
			})
			choices := state.imageTransferAddHostChoices(it)
			if (len(choices) > 0 || it.addChoice != "") && len(it.targets) > 0 {
				ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
					ui.Combobox(&it.addChoice, choices, state.imageTransferAddHostName, m.RemoteImageTransferAddHost).
						Describe(func(i int) ui.ComboboxOption { return state.imageTransferAddHostOption(choices[i]) }).
						Placeholder(m.RemoteImageTransferAddHostPlaceholder).Empty(m.RemoteImageTransferAddHostEmpty).Grow(1).Basis(0)
					ui.TextField(&it.search, m.RemoteImageTransferSearch, m.RemoteImageTransferSearchPlaceholder).Height(32).Icon(lucideIcons[iconSearch]).Grow(1).Basis(0)
				})
			} else if len(choices) > 0 || it.addChoice != "" {
				ui.Combobox(&it.addChoice, choices, state.imageTransferAddHostName, m.RemoteImageTransferAddHost).
					Describe(func(i int) ui.ComboboxOption { return state.imageTransferAddHostOption(choices[i]) }).
					Placeholder(m.RemoteImageTransferAddHostPlaceholder).Empty(m.RemoteImageTransferAddHostEmpty).FillWidth()
			} else if len(it.targets) > 0 {
				ui.TextField(&it.search, m.RemoteImageTransferSearch, m.RemoteImageTransferSearchPlaceholder).Height(32).Icon(lucideIcons[iconSearch]).FillWidth()
			}
			if it.addChoice != "" {
				catalogID := it.addChoice
				it.addChoice = ""
				owner := imageTransferWorkbench(state)
				if host, ok := owner.hostByCatalogID(catalogID); ok {
					ui.After(func() { state.addImageTransferTarget(host) })
				}
			}
			if len(it.targets) == 0 {
				hint := m.RemoteImageTransferNoConnected
				if len(choices) == 0 {
					hint = m.RemoteImageTransferNoTargets
				}
				ui.Text(hint).FontSize(12).Color(rp.muted).FillWidth()
			} else {
				visible := imageTransferTargetIndexes(it, it.search.Text())
				if len(visible) == 0 {
					ui.Text(m.RemoteImageTransferNoMatch).FontSize(12).Color(rp.muted).FillWidth()
				} else {
					ui.Scroll().FillWidth().MaxHeight(300).Scrollbars().Children(func() {
						ui.Column().FillWidth().Gap(4).Children(func() {
							for _, index := range visible {
								state.declareImageTransferTargetCard(it, index, rp)
							}
						})
					})
				}
			}
			if len(state.imageTransferUnconfirmedReplacements(it)) > 0 {
				ui.Text(m.RemoteImageTransferReplaceRequired).FontSize(11).Color(rp.amber).FillWidth()
			}
			state.declareImageTransferHistory(rp)
		})
	})
	dialog.Footer(func() {
		m := state.messages.Tools
		if batch := it.batch; batch != nil {
			if !batch.done {
				if dialogButton(m.RemoteImageTransferCancel, components.ButtonSecondary, false).Small().Shrink(0).Clicked() {
					ui.After(state.cancelImageTransfer)
				}
				return
			}
			ui.Spacer()
			retryable := false
			for _, result := range batch.results {
				if result.failed || result.canceled ||
					result.stage == imageTransferStageFailed || result.stage == imageTransferStageCanceled {
					retryable = true
					break
				}
			}
			if retryable {
				if dialogButton(m.RemoteImageTransferRetry, components.ButtonSecondary, false).Small().Shrink(0).Clicked() {
					ui.After(state.retryImageTransfer)
				}
			}
			if dialogButton(m.RemoteImageTransferClose, components.ButtonPrimary, false).Small().Shrink(0).Clicked() {
				ui.After(state.closeImageTransfer)
			}
			return
		}
		if it.job != nil {
			ui.Spacer()
			if dialogButton(m.RemoteImageTransferClose, components.ButtonPrimary, false).Small().Shrink(0).Clicked() {
				ui.After(state.closeImageTransfer)
			}
			return
		}
		ui.Spacer()
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Small().Shrink(0).Clicked() {
			ui.After(state.closeImageTransfer)
		}
		canStart := state.imageTransferCanStart(it)
		if dialogButton(m.RemoteImageTransferStart, components.ButtonPrimary, !canStart).Small().Shrink(0).Clicked() {
			ui.After(state.startImageTransfer)
		}
	})
	if dialog.Dismissed() {
		ui.After(state.closeImageTransfer)
	}
}

func (state *State) declareImageTransferTargetCard(it *imageTransferState, index int, rp remoteVisualColors) {
	target := it.targets[index]
	m := state.messages.Tools
	selectable := target.status == imageTransferTargetReady && state.imageTransferTargetConnected(target) &&
		state.imageTransferTargetEligible(target)
	retryable := target.status == imageTransferTargetError
	selected := selectable && it.selected[target]
	title := state.imageTransferHostTitle(target.host)
	detail := state.imageTransferTargetDetail(target)
	checks := state.imageTransferTargetImageChecks(target)
	height := float32(48) + float32(16*len(checks))
	ui.Column().FillWidth().Gap(4).Children(func() {
		card := ui.ButtonBase(title).FillWidth().Height(height).Radius(10).Ghost().
			Disabled(!selectable && !retryable)
		card.Draw(func(dc *ui.DrawContext) {
			if selected {
				dc.Canvas.RoundedBorder(dc.Rect, 10, 1, rp.blueBorder, rp.blueSoft)
			} else {
				dc.Canvas.Rounded(dc.Rect, 10, rp.recessed)
			}
		})
		card.Children(func() {
			ui.Row().Fill().PadSides(0, 10, 0, 10).Gap(10).Items(ui.Center).Children(func() {
				if target.status == imageTransferTargetProbing {
					ui.Spinner().Size(12, 12).Shrink(0)
				} else {
					dotColor := rp.muted
					switch target.status {
					case imageTransferTargetReady:
						if selectable {
							dotColor = rp.green
						} else {
							dotColor = rp.amber
						}
					case imageTransferTargetError:
						dotColor = rp.red
					case imageTransferTargetAuth:
						dotColor = rp.amber
					}
					ui.Slot().Size(8, 8).Shrink(0).Draw(func(dc *ui.DrawContext) {
						dc.Canvas.Rounded(dc.Rect, 4, dotColor)
					})
				}
				ui.Column().FillHeight().Grow(1).Basis(0).Gap(1).Justify(ui.Center).Children(func() {
					textColor, detailColor := rp.text, rp.muted
					if target.status == imageTransferTargetReady && !selectable {
						textColor, detailColor = rp.muted, rp.faint
					}
					ui.Text(title).FontSize(12.5).Weight(gfx.WeightSemibold).Color(textColor).Ellipsis().FillWidth()
					ui.Text(detail).FontSize(11).Color(detailColor).Ellipsis().FillWidth()
					for _, check := range checks {
						ui.Text(check.note).FontSize(11).Color(check.color).Ellipsis().FillWidth()
					}
				})
				if selectable {
					ui.Slot().Size(16, 16).Shrink(0).Draw(func(dc *ui.DrawContext) {
						if selected {
							dc.Canvas.DrawIcon(lucideIcons[iconCheck], dc.Rect, rp.blue)
							return
						}
						dc.Canvas.RoundedBorder(dc.Rect, 4, 1, rp.border, rp.recessed)
					})
				}
			})
		})
		if card.Clicked() && (selectable || retryable) {
			ui.After(func() {
				current := state.imageTransfer
				if current != it || index < 0 || index >= len(current.targets) || current.targets[index] != target {
					return
				}
				if retryable {
					state.reprobeImageTransferTarget(target)
					return
				}
				if current.selected == nil {
					current.selected = make(map[*imageTransferTarget]bool)
				}
				if current.selected[target] {
					delete(current.selected, target)
				} else {
					current.selected[target] = true
				}
				state.invalidateImageTransfer()
			})
		}
		if target.status == imageTransferTargetAuth {
			state.declareImageTransferAuthPanel(target, index, rp)
		}
		for _, check := range checks {
			if !check.replace {
				continue
			}
			check := check
			ui.Row().FillWidth().PadSides(10, 10, 0, 10).Gap(6).Items(ui.Center).Children(func() {
				ui.Spacer()
				label := fmt.Sprintf(m.RemoteImageTransferReplaceConfirmFmt, check.ref)
				if check.confirmed {
					label = fmt.Sprintf(m.RemoteImageTransferReplaceConfirmedFmt, check.ref)
				}
				btn := ui.Button(label).Ghost().Small().Shrink(0).Disabled(!selectable)
				if check.confirmed {
					btn = btn.Icon(lucideIcons[iconCheck])
				}
				if btn.Clicked() {
					ui.After(func() { state.toggleImageTransferReplacement(target, it, check.ref, check.existingID) })
				}
			})
		}
	})
}

func (state *State) declareImageTransferAuthPanel(target *imageTransferTarget, targetIndex int, rp remoteVisualColors) {
	m := state.messages.Tools
	ui.Column().FillWidth().Gap(8).PadSides(10, 12, 10, 12).Radius(8).Background(rp.amberSoft).Border(1, rp.amberBorder).Children(func() {
		switch target.authPhase {
		case sshconn.PhaseHostKeyPrompt:
			hint := m.RemoteImageTransferAuthHostKey
			if target.authHostKey.Changed {
				hint = m.RemoteImageTransferAuthHostKeyChanged
			}
			ui.Text(hint).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.text).FillWidth()
			if target.authHostKey.Fingerprint != "" {
				ui.Text(fmt.Sprintf(m.RemoteImageTransferAuthFingerprintFmt, target.authHostKey.Fingerprint)).FontSize(11).Color(rp.text).Ellipsis().FillWidth()
			}
			if target.authHostKey.Address != "" {
				info := target.authHostKey.Address
				if target.authHostKey.Type != "" {
					info += " · " + target.authHostKey.Type
				}
				ui.Text(info).FontSize(10.5).Color(rp.muted).Ellipsis().FillWidth()
			}
			ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
				ui.Spacer()
				if ui.Button(m.RemoteImageTransferAuthCancel).Ghost().Small().Shrink(0).Clicked() {
					ui.After(func() { state.cancelImageTransferTargetAuth(target) })
				}
				if ui.Button(m.RemoteImageTransferAuthReject).Outline().Small().Shrink(0).Clicked() {
					ui.After(func() {
						state.answerImageTransferAuth(target, imageTransferAuthAnswer{kind: imageTransferAuthReject})
					})
				}
				if ui.Button(m.RemoteImageTransferAuthTrust).Primary().Small().Shrink(0).Clicked() {
					ui.After(func() {
						state.answerImageTransferAuth(target, imageTransferAuthAnswer{kind: imageTransferAuthTrust})
					})
				}
			})
		case sshconn.PhasePasswordPrompt:
			ui.Text(m.RemoteImageTransferAuthTitle).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.text).FillWidth()
			state.declareImageTransferAuthQuestions(target, targetIndex)
			state.declareImageTransferAuthActions(target, func() { state.submitImageTransferAuthAnswers(target) })
		case sshconn.PhaseKeyPassphrasePrompt:
			ui.Text(m.RemoteImageTransferAuthTitle).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.text).FillWidth()
			state.declareImageTransferAuthPassphrase(target, targetIndex)
			state.declareImageTransferAuthActions(target, func() { state.submitImageTransferAuthPassphrase(target) })
		default:
			hint := m.RemoteImageTransferAuthSecurityKey
			if !target.authSecurityKey {
				hint = m.RemoteImageTransferAuthTitle
			}
			ui.Text(hint).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.text).FillWidth()
			ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
				ui.Spacer()
				if ui.Button(m.RemoteImageTransferAuthCancel).Ghost().Small().Shrink(0).Clicked() {
					ui.After(func() { state.cancelImageTransferTargetAuth(target) })
				}
			})
		}
	})
}

func (state *State) declareImageTransferAuthQuestions(target *imageTransferTarget, targetIndex int) {
	m := state.messages.Tools
	questions := target.authQuestions
	if len(questions) == 0 {
		questions = []sshconn.Question{{Text: m.RemoteImageTransferAuthPassword, Secret: true}}
	}
	if len(target.authFields) != len(questions) || len(target.authEditors) != len(questions) {
		target.authFields = make([]dialogField, len(questions))
		target.authEditors = make([]text.Editor, len(questions))
	}
	for index, question := range questions {
		label := strings.TrimSpace(question.Text)
		if label == "" {
			label = m.RemoteImageTransferAuthPassword
		}
		target.authFields[index].declare(state, &target.authEditors[index], dialogFieldSpec{
			ID:          hitImageTransferAuthField.At(targetIndex*16 + index),
			Label:       label,
			Description: strings.TrimSpace(question.Context),
			Secret:      question.Secret,
			Height:      62,
		})
	}
}

func (state *State) declareImageTransferAuthPassphrase(target *imageTransferTarget, targetIndex int) {
	m := state.messages.Tools
	if len(target.authFields) != 1 || len(target.authEditors) != 1 {
		target.authFields = make([]dialogField, 1)
		target.authEditors = make([]text.Editor, 1)
	}
	target.authFields[0].declare(state, &target.authEditors[0], dialogFieldSpec{
		ID:          hitImageTransferAuthField.At(targetIndex * 16),
		Label:       m.RemoteImageTransferAuthKeyPassphrase,
		Description: target.authIdentity,
		Secret:      true,
		Height:      62,
	})
}

func (state *State) declareImageTransferAuthActions(target *imageTransferTarget, submit func()) {
	m := state.messages.Tools
	ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
		ui.Spacer()
		if ui.Button(m.RemoteImageTransferAuthCancel).Ghost().Small().Shrink(0).Clicked() {
			ui.After(func() { state.cancelImageTransferTargetAuth(target) })
		}
		if ui.Button(m.RemoteImageTransferAuthSubmit).Primary().Small().Shrink(0).Clicked() {
			ui.After(submit)
		}
	})
}

func (state *State) declareImageTransferSourceCard(source *imageTransferSource, rp remoteVisualColors) {
	m, theme := state.messages.Tools, *ui.PageTheme()
	ui.Column().FillWidth().PadSides(10, 12, 10, 12).Gap(3).Radius(10).Background(rp.recessed).Border(1, rp.border).Children(func() {
		ui.Text(fmt.Sprintf(m.RemoteImageTransferSourceFmt, source.key)).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(rp.text).Ellipsis().FillWidth()
		switch {
		case source.infoErr != nil:
			ui.Paragraph(state.imageTransferErrorText(source.infoErr), 4).FontSize(12).Color(rp.red)
		case !source.infoReady:
			ui.Row().FillWidth().Height(20).Items(ui.Center).Gap(8).Children(func() {
				ui.Spinner().Size(12, 12)
				ui.Text(m.RemoteImageTransferProbing).FontSize(11.5).Color(rp.muted)
			})
		default:
			ui.Text(imageTransferImageText(source.info) + " · " + m.RemoteImageTransferSize + " " + monitorBytes(uint64(max(source.info.Size, 0)))).FontSize(11.5).Color(rp.muted).FillWidth()
		}
	})
}

func (state *State) declareImageTransferBatch(it *imageTransferState, rp remoteVisualColors) {
	m := state.messages.Tools
	batch := it.batch
	current := len(batch.results)
	if !batch.done && current < len(batch.tasks) {
		current++
	}
	if current == 0 {
		current = len(batch.results)
	}
	ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
		ui.Text(fmt.Sprintf(m.RemoteImageTransferBatchFmt, current, len(batch.tasks))).FontSize(12.5).Weight(gfx.WeightSemibold).Color(rp.text).Grow(1)
		if !batch.done {
			ui.Spinner().Size(12, 12).Shrink(0)
		}
	})
	if !batch.done && it.job != nil {
		state.declareImageTransferProgress(it.job, rp)
	}
	ui.Scroll().FillWidth().MaxHeight(240).Scrollbars().Children(func() {
		ui.Column().FillWidth().Gap(4).Children(func() {
			for index, task := range batch.tasks {
				state.declareImageTransferBatchRow(it, index, task, rp)
			}
		})
	})
}

func (state *State) declareImageTransferBatchRow(it *imageTransferState, index int, task imageTransferTask, rp remoteVisualColors) {
	batch := it.batch
	stage := imageTransferStageQueued
	errText, detail := "", ""
	if index < len(batch.results) {
		result := batch.results[index]
		stage = result.stage
		if result.err != nil {
			errText = state.imageTransferErrorText(result.err)
		}
		if !result.canceled && result.bytes > 0 && (result.stage == imageTransferStageDone || result.stage == imageTransferStagePresent) {
			detail = monitorBytes(uint64(result.bytes))
			if result.elapsed > 0 {
				detail += " · " + result.elapsed.Truncate(time.Second).String()
			}
		}
	} else if !batch.done && index == len(batch.results) && it.job != nil {
		snapshot := it.job.snapshot()
		stage = snapshot.stage
		if snapshot.err != nil {
			errText = state.imageTransferErrorText(snapshot.err)
		}
	}
	stageColor := state.imageTransferStageColor(stage, rp)
	ui.Column().FillWidth().Gap(2).PadSides(8, 10, 8, 10).Radius(8).Background(rp.recessed).Border(1, rp.border).Children(func() {
		ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
			ui.Text(task.imageRef + " → " + state.imageTransferHostTitle(task.target.host)).FontSize(11.5).Color(rp.text).Ellipsis().Grow(1)
			ui.Text(state.imageTransferStageText(stage)).FontSize(11).Weight(gfx.WeightSemibold).Color(stageColor).Shrink(0)
		})
		if errText != "" {
			ui.Text(errText).FontSize(10.5).Color(rp.red).Ellipsis().FillWidth()
		}
		if detail != "" {
			ui.Text(detail).FontSize(10.5).Color(rp.muted).Ellipsis().FillWidth()
		}
	})
}

func (state *State) declareImageTransferHistory(rp remoteVisualColors) {
	m := state.messages.Tools
	history := imageTransferWorkbench(state).imageTransferHistory
	if len(history) == 0 {
		return
	}
	ui.Row().FillWidth().Items(ui.Center).Gap(8).MarginTop(2).Children(func() {
		ui.Text(m.RemoteImageTransferHistory).FontSize(12.5).Weight(gfx.WeightSemibold).Color(rp.text).Grow(1)
		if ui.Button(m.RemoteImageTransferHistoryClear).Ghost().Small().Shrink(0).Clicked() {
			ui.After(state.clearImageTransferHistory)
		}
	})
	ui.Scroll().FillWidth().MaxHeight(140).Scrollbars().Children(func() {
		ui.Column().FillWidth().Gap(3).Children(func() {
			for _, record := range history {
				stage := imageTransferRecordStage(record.Status)
				stageColor := state.imageTransferStageColor(stage, rp)
				detail := record.Time.Local().Format("01-02 15:04") + " · " + state.imageTransferStageText(stage)
				if source := state.imageTransferMaskedHostText(record.Source); source != "" {
					detail = source + " · " + detail
				}
				if record.Bytes > 0 {
					detail += " · " + monitorBytes(uint64(record.Bytes))
				}
				if record.DurationMS > 0 {
					detail += " · " + (time.Duration(record.DurationMS) * time.Millisecond).Truncate(time.Second).String()
				}
				ui.Column().FillWidth().Gap(1).PadSides(8, 10, 8, 10).Radius(8).Background(rp.recessed).Border(1, rp.border).Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
						ui.Text(record.Image + " → " + state.imageTransferMaskedHostText(record.Target)).FontSize(11.5).Color(rp.text).Ellipsis().Grow(1)
						ui.Text(state.imageTransferStageText(stage)).FontSize(10.5).Weight(gfx.WeightSemibold).Color(stageColor).Shrink(0)
					})
					ui.Text(detail).FontSize(10.5).Color(rp.muted).Ellipsis().FillWidth()
					if record.Error != "" {
						ui.Text(record.Error).FontSize(10.5).Color(rp.red).Ellipsis().FillWidth()
					}
				})
			}
		})
	})
}

func (state *State) declareImageTransferProgress(job *imageTransferJob, rp remoteVisualColors) {
	m := state.messages.Tools
	snapshot := job.snapshot()
	stageColor := state.imageTransferStageColor(snapshot.stage, rp)
	ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
		ui.Text(snapshot.imageRef + " → " + state.imageTransferProgressTarget(snapshot)).FontSize(12).Color(rp.muted).Ellipsis().Grow(1)
		ui.Text(state.imageTransferStageText(snapshot.stage)).FontSize(12).Weight(gfx.WeightSemibold).Color(stageColor).Shrink(0)
	})
	percent := 0
	ratio := float64(0)
	if snapshot.finished && !snapshot.failed && !snapshot.canceled {
		ratio, percent = 1, 100
	} else if snapshot.total > 0 {
		ratio = float64(snapshot.bytes) / float64(snapshot.total)
		if ratio > 1 {
			ratio = 1
		}
		if snapshot.stage == imageTransferStageVerifying && ratio < .99 {
			ratio = .99
		}
		if ratio >= 1 {
			ratio = .99
		}
		percent = int(ratio * 100)
	}
	barColor := rp.green
	if snapshot.failed {
		barColor = rp.red
	} else if snapshot.canceled {
		barColor = rp.muted
	} else if snapshot.stage == imageTransferStageVerifying {
		barColor = rp.blue
	}
	ui.Slot().FillWidth().Height(8).Draw(func(dc *ui.DrawContext) {
		track := dc.Rect
		dc.Canvas.Rounded(track, 4, rp.border)
		if ratio > 0 {
			fill := track
			fill.Width = max(float32(1), track.Width*float32(ratio))
			dc.Canvas.Rounded(fill, 4, barColor)
		}
	})
	progressText := monitorBytes(uint64(max(snapshot.bytes, 0)))
	if snapshot.total > 0 {
		progressText = fmt.Sprintf(m.RemoteImageTransferProgressFmt, progressText, monitorBytes(uint64(snapshot.total))) + fmt.Sprintf(" · %d%%", percent)
	}
	ui.Text(progressText).FontSize(12).Color(rp.text).FillWidth()
	meta := fmt.Sprintf(m.RemoteImageTransferSpeedFmt, monitorBytes(uint64(max(snapshot.speed, 0)))) +
		" · " + fmt.Sprintf(m.RemoteImageTransferElapsedFmt, snapshot.elapsed.Truncate(time.Second).String())
	ui.Text(meta).FontSize(11).Color(rp.muted).FillWidth()
	if snapshot.finished {
		if snapshot.failed {
			ui.Paragraph(state.imageTransferErrorText(snapshot.err), 5).FontSize(12).Color(rp.red)
		} else if snapshot.canceled {
			ui.Text(m.RemoteImageTransferStageCanceled).FontSize(12).Color(rp.muted).FillWidth()
		}
	}
}
