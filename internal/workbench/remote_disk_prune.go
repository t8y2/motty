package workbench

import (
	"context"
	"fmt"
	"strings"

	"motty/internal/remotetools"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitRemoteDiskUsageDismiss    = tree.ID(remoteToolsHits, "remote-disk-usage-dismiss")
	hitRemoteDiskUsageClose      = tree.ID(remoteToolsHits, "remote-disk-usage-close")
	hitRemoteDiskPrunePhrase     = tree.ID(remoteToolsHits, "remote-disk-prune-phrase")
	hitRemoteComposeCfgDismiss   = tree.ID(remoteToolsHits, "remote-compose-cfg-dismiss")
	hitRemoteComposeCfgClose     = tree.ID(remoteToolsHits, "remote-compose-cfg-close")
	hitRemoteComposeCfgText      = tree.ID(remoteToolsHits, "remote-compose-cfg-text")
	hitRemoteComposeCfgScroll    = tree.ID(remoteToolsHits, "remote-compose-cfg-scroll")
	hitRemoteImageHistoryDismiss = tree.ID(remoteToolsHits, "remote-image-history-dismiss")
	hitRemoteImageHistoryClose   = tree.ID(remoteToolsHits, "remote-image-history-close")
	hitRemoteImageHistoryText    = tree.ID(remoteToolsHits, "remote-image-history-text")
	hitRemoteImageHistoryScroll  = tree.ID(remoteToolsHits, "remote-image-history-scroll")
)

type remoteDiskUsageDialog struct {
	open         bool
	loading      bool
	failed       bool
	status       string
	rows         []remotetools.DiskUsageRow
	serial       uint64
	cancel       func()
	selected     remotetools.PruneTarget
	phraseEditor text.Editor
	phraseField  ui.Field
	phraseBound  bool
}

func (state *State) openRemoteDiskUsage() {
	if state.remoteCRI() {
		return
	}
	state.closeRemoteDiskUsage()
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	d := &state.remote.diskUsage
	d.serial++
	serial := d.serial
	d.open, d.loading, d.failed, d.status, d.rows = true, true, false, state.messages.Tools.RemoteDiskUsageLoading, nil
	d.selected = remotetools.PruneDanglingImages
	d.phraseEditor = *text.NewEditor("")
	d.phraseBound = false
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	d.cancel = cancel
	runner := state.remoteCommandRunner(session)
	go func() {
		defer cancel()
		rows, err := remotetools.DiskUsage(ctx, runner)
		state.postRemoteToolsUpdate(func(state *State) {
			d := &state.remote.diskUsage
			if !d.open || d.serial != serial {
				return
			}
			d.cancel = nil
			d.loading = false
			if err != nil {
				d.failed, d.status = true, state.remoteErrorText(err)
				return
			}
			d.failed, d.status, d.rows = false, "", rows
		})
	}()
}

func (state *State) closeRemoteDiskUsage() {
	d := &state.remote.diskUsage
	d.serial++
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.open, d.loading, d.failed, d.status, d.rows = false, false, false, "", nil
	d.phraseEditor = *text.NewEditor("")
	d.phraseBound = false
}

func (state *State) askPruneFromDiskUsage(target remotetools.PruneTarget, label string, risky bool) {
	m := state.messages.Tools
	desc := state.pruneConfirmDescription(target)
	state.closeRemoteDiskUsage()
	if !risky {
		state.confirmRemote(label+"?", desc, label, func(state *State) {
			state.runPruneAction(target)
		})
		return
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	phrase := m.RemotePrunePhrase
	state.openForm(formDialog{
		title:       label + "?",
		description: desc,
		submit:      label,
		danger:      true,
		run: func(state *State, form *formDialog) string {
			if strings.TrimSpace(form.value(0)) != phrase {
				return fmt.Sprintf(m.RemotePrunePhraseMismatchFmt, phrase)
			}
			state.restoreRemoteToolsSurface()
			state.runPruneAction(target)
			return ""
		},
		cancel: back,
	}, formField{label: fmt.Sprintf(m.RemotePrunePhraseFieldFmt, phrase), placeholder: phrase})
}

func (state *State) pruneConfirmDescription(target remotetools.PruneTarget) string {
	for _, opt := range state.pruneOptionCards() {
		if opt.target == target {
			return opt.desc
		}
	}
	return state.messages.Tools.RemoteDiskUsageHint
}

type pruneOptionCard struct {
	target  remotetools.PruneTarget
	label   string
	desc    string
	confirm bool
	risky   bool
}

func (state *State) pruneOptionCards() []pruneOptionCard {
	m := state.messages.Tools
	t := state.remoteText
	return []pruneOptionCard{
		{remotetools.PruneDanglingImages, m.RemotePruneDangling, t("Remove only untagged (<none>:<none>) layers with no references.", "仅清理未标记 (<none>:<none>) 且未被引用的悬空层，安全无损。", "Удалятся только слои без тегов (<none>:<none>), на которые нет ссылок."), false, false},
		{remotetools.PruneStoppedContainers, m.RemotePruneStoppedContainers, t("Permanently removes all stopped containers and any data in their writable layers (unmounted changes cannot be recovered).", "将永久移除所有已停止容器及其可写层中的数据（未挂载到数据卷的改动将永久丢失，无法恢复）。", "Все остановленные контейнеры и данные в их записываемых слоях удалятся безвозвратно. Восстановить изменения вне томов не получится."), true, false},
		{remotetools.PruneUnusedNetworks, m.RemotePruneUnusedNetworks, t("Remove custom networks with no connected containers.", "移除无容器接入的自定义网络（保留内置网络）。", "Удалятся пользовательские сети без подключённых контейнеров. Встроенные сети останутся."), false, false},
		{remotetools.PruneBuildCache, m.RemotePruneBuildCache, t("Clear Docker build cache; future builds will rebuild layers.", "清理 Docker BuildKit / 构建缓存，下次构建会重新拉层。", "Кэш сборки Docker будет очищен. При следующей сборке слои придётся создать заново."), false, false},
		{remotetools.PruneUnusedImages, m.RemotePruneUnusedImages, t("High risk: removes all unreferenced images including tagged ones.", "高危：移除所有无容器引用的镜像（含带标签备用镜像）。", "Высокий риск: удалятся все образы, на которые не ссылаются контейнеры, включая образы с тегами."), true, true},
		{remotetools.PruneUnusedVolumes, m.RemotePruneUnusedVolumes, t("Unused volumes and their data are permanently deleted. Depending on the Docker or Podman version, this may include named volumes.", "未使用的卷及其数据将被永久删除。某些版本的 Docker 或 Podman 也会删除未使用的具名卷。", "Неиспользуемые тома удалятся безвозвратно вместе с данными. В зависимости от версии Docker или Podman могут удалиться и именованные тома."), true, true},
	}
}

func (state *State) declareRemoteDiskUsageDialog() {
	d := &state.remote.diskUsage
	if !d.open {
		return
	}
	if !d.phraseBound {
		d.phraseField.Bind(&d.phraseEditor)
		d.phraseBound = true
	}
	m, pal, theme := state.messages.Tools, state.pal, *ui.PageTheme()
	rp := state.remoteColors()
	options := state.pruneOptionCards()
	active := options[0]
	for _, opt := range options {
		if opt.target == d.selected {
			active = opt
			break
		}
	}
	phrase := m.RemotePrunePhrase
	canRun := !d.loading && (!active.risky || strings.TrimSpace(d.phraseEditor.String()) == phrase)

	width := min(float32(780), max(ui.PageBounds().Width-32, 420))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.RemoteDiskUsageTitle, Description: m.RemoteDiskUsageHint,
		Width: width, Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitRemoteDiskUsageDismiss, CloseID: hitRemoteDiskUsageClose,
	})
	dialog.Body(func() {
		ui.Column().FillWidth().Gap(12).PadSides(4, 4, 8, 4).Children(func() {
			// 4 custom-drawn Monitor-style metric cards from `docker system df`.
			if d.loading {
				ui.Row().Height(74).FillWidth().Items(ui.Center).Justify(ui.Center).Gap(8).
					Draw(func(dc *ui.DrawContext) { paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, rp.border, rp.recessed) }).Children(func() {
					ui.Spinner().Size(16, 16)
					ui.Text(m.RemoteDiskUsageLoading).FontSize(12.5).Color(pal.muted)
				})
			} else if d.failed {
				ui.Paragraph(d.status, 4).FontSize(theme.Metrics.FontSizeM).Color(pal.danger)
			} else if len(d.rows) > 0 {
				ui.Row().Height(82).FillWidth().Shrink(0).Gap(10).Children(func() {
					for i := 0; i < len(d.rows) && i < 4; i++ {
						row := d.rows[i]
						reclaimColor := rp.muted
						if row.Reclaimable != "" && !strings.HasPrefix(row.Reclaimable, "0B") && !strings.HasPrefix(row.Reclaimable, "0 B") {
							if strings.Contains(strings.ToLower(row.Type), "container") {
								reclaimColor = rp.green
							} else {
								reclaimColor = rp.amber
							}
						}
						sub := row.Reclaimable
						if sub != "" {
							sub = state.remoteText("", "可回收 ", "Можно освободить: ") + sub
						}
						lbl, val := state.diskUsageLabel(row.Type), row.Size
						ui.Slot().Grow(1).Basis(0).FillHeight().Draw(func(dc *ui.DrawContext) {
							paintRemoteMetricCard(dc.Canvas, dc.Rect, rp, lbl, val, sub, reclaimColor)
						})
					}
				})
			}

			// 2-column selectable prune category cards (1:1 prototype).
			catHeading := state.remoteText("Select Prune Category", "选择清理类别", "Что очистить")
			ui.Text(catHeading).FontSize(12).Weight(gfx.WeightSemibold).Color(rp.text)
			for rowIdx := 0; rowIdx < len(options); rowIdx += 2 {
				ui.Row().FillWidth().Gap(8).Shrink(0).Children(func() {
					for j := rowIdx; j < rowIdx+2 && j < len(options); j++ {
						opt := options[j]
						selected := d.selected == opt.target
						title, summary := state.pruneCardText(opt)
						card := ui.ButtonBase(title).Grow(1).Basis(0).Height(68).Radius(8).PadSides(8, 12, 8, 12).Ghost().
							Draw(func(dc *ui.DrawContext) {
								borderCol, fillCol := rp.border, rp.recessed
								if selected {
									borderCol, fillCol = rp.blue, rp.blueSoft
								}
								paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, borderCol, fillCol)
							})
						card.Children(func() {
							ui.Column().Fill().Gap(4).Children(func() {
								ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
									ui.Text(title).FontSize(12).Weight(gfx.WeightSemibold).Color(rp.text).Ellipsis().Grow(1)
									badgeText, badgeBg, badgeFg := state.remoteText("Safe", "安全范围", "Безопасно"), rp.greenSoft, rp.green
									if opt.risky {
										badgeBg, badgeFg = rp.redSoft, rp.red
										badgeText = state.remoteText("High Risk", "高危清理", "Высокий риск")
									} else if opt.confirm {
										badgeBg, badgeFg = rp.amberSoft, rp.amber
										badgeText = state.remoteText("Confirm", "需确认", "Подтвердить")
									}
									ui.Row().Height(18).PadSides(0, 6, 0, 6).Radius(9).Background(badgeBg).Items(ui.Center).Shrink(0).Children(func() {
										ui.Text(badgeText).FontSize(10.5).Weight(gfx.WeightMedium).Color(badgeFg).Shrink(0)
									})
								})
								ui.Text(summary).FontSize(11).Color(rp.muted).Ellipsis().FillWidth()
							})
						})
						if card.Clicked() {
							target := opt.target
							ui.After(func() {
								d.selected = target
								d.phraseEditor = *text.NewEditor("")
								d.phraseBound = false
							})
						}
					}
				})
			}

			// Confirmation panel + inline phrase gate for risky prune targets.
			ui.Column().FillWidth().Pad(12).Gap(8).Radius(8).
				Draw(func(dc *ui.DrawContext) {
					borderCol := rp.border
					if active.risky {
						borderCol = remoteAlpha(rp.red, 0.45)
					} else if active.confirm {
						borderCol = rp.amberBorder
					}
					paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, borderCol, rp.recessed)
				}).Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
					ui.Text(active.label).FontSize(12).Weight(gfx.WeightSemibold).Color(rp.text).Grow(1)
					if active.risky {
						warnTag := state.remoteText("Phrase Required", "高危操作 · 需输入确认短语", "Введите фразу для подтверждения")
						ui.Row().Height(20).PadSides(0, 8, 0, 8).Radius(5).Background(rp.redSoft).Items(ui.Center).Shrink(0).Children(func() {
							ui.Text(warnTag).FontSize(11).Weight(gfx.WeightMedium).Color(rp.red).Shrink(0)
						})
					} else if active.confirm {
						confirmTag := state.remoteText("Deletes Writable Layer · Confirmation Required", "清除可写层数据 · 需二次确认", "Данные слоя удалятся · Подтвердите удаление")
						ui.Row().Height(20).PadSides(0, 8, 0, 8).Radius(5).Background(rp.amberSoft).Items(ui.Center).Shrink(0).Children(func() {
							ui.Text(confirmTag).FontSize(11).Weight(gfx.WeightMedium).Color(rp.amber).Shrink(0)
						})
					} else {
						safeTag := state.remoteText("Safe Scope", "安全清理范围", "Безопасная очистка")
						ui.Row().Height(20).PadSides(0, 8, 0, 8).Radius(5).Background(rp.greenSoft).Items(ui.Center).Shrink(0).Children(func() {
							ui.Text(safeTag).FontSize(11).Weight(gfx.WeightMedium).Color(rp.green).Shrink(0)
						})
					}
				})
				ui.Wrap(active.desc).FontSize(11.5).Color(rp.muted).FillWidth()
				if active.risky {
					ui.Row().FillWidth().Items(ui.Center).Gap(10).MarginTop(2).Children(func() {
						ui.Text(fmt.Sprintf(m.RemotePrunePhraseFieldFmt, phrase)).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.red).Shrink(0)
						ui.TextField(&d.phraseField, phrase, phrase, ui.WithID(hitRemoteDiskPrunePhrase)).Width(180).Height(28).Shrink(0)
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(m.RemoteRefresh).Outline().Small().Shrink(0).Disabled(d.loading).Clicked() {
			ui.After(state.openRemoteDiskUsage)
		}
		ui.Spacer()
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Small().Shrink(0).Clicked() {
			ui.After(state.closeRemoteDiskUsage)
		}
		runBtn := ui.Button(active.label).Danger().Small().Shrink(0).Disabled(!canRun)
		if runBtn.Clicked() {
			target, label, needsConfirm, risky := active.target, active.label, active.confirm, active.risky
			ui.After(func() {
				if needsConfirm && !risky {
					state.askPruneFromDiskUsage(target, label, false)
					return
				}
				state.closeRemoteDiskUsage()
				state.runPruneAction(target)
			})
		}
	})
	if dialog.Dismissed() {
		ui.After(state.closeRemoteDiskUsage)
	}
}

// =============================================================================
// Compose YAML read-only preview dialog
// =============================================================================

type remoteComposeConfigDialog struct {
	open      bool
	project   string
	path      string
	loading   bool
	failed    bool
	status    string
	content   string
	lines     []string
	truncated bool
	serial    uint64
	cancel    func()
	list      ui.ListState
	text      remoteDetailText
}

func splitDialogLines(content string) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.TrimRight(content, "\n")
	if content == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

func (state *State) openRemoteComposeConfig() {
	m := state.messages.Tools
	project, ok := state.selectedCompose()
	if !ok {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	firstPath, _, _ := strings.Cut(project.ConfigFiles, ",")
	firstPath = strings.TrimSpace(firstPath)
	state.closeRemoteComposeConfig()
	d := &state.remote.composeConfig
	d.serial++
	serial := d.serial
	d.open, d.project, d.path = true, project.Name, firstPath
	if firstPath == "" {
		d.loading, d.failed, d.status = false, true, m.RemoteComposeConfigEmpty
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		d.loading, d.failed, d.status = false, true, state.messages.History.StatusNotConnected
		return
	}
	d.loading, d.failed, d.status = true, false, m.RemoteComposeConfigLoading
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	d.cancel = cancel
	runner := state.remoteCommandRunner(session)
	go func() {
		defer cancel()
		content, truncated, err := remotetools.ReadComposeFile(ctx, runner, firstPath)
		state.postRemoteToolsUpdate(func(state *State) {
			d := &state.remote.composeConfig
			if !d.open || d.serial != serial {
				return
			}
			d.cancel = nil
			d.loading = false
			if err != nil {
				d.failed, d.status = true, state.remoteErrorText(err)
				return
			}
			d.failed, d.status, d.content, d.truncated = false, "", content, truncated
			d.lines = splitDialogLines(content)
			d.text.reset()
		})
	}()
}

func (state *State) closeRemoteComposeConfig() {
	d := &state.remote.composeConfig
	d.serial++
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.open, d.loading, d.failed, d.status, d.content, d.lines, d.truncated = false, false, false, "", "", nil, false
}

func paintYAMLLine(canvas *gfx.Canvas, rect gfx.Rect, rp remoteVisualColors, line string) {
	if line == "" {
		return
	}
	canvas.Clip(rect)
	defer canvas.Unclip()
	base := gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}
	trimmed := strings.TrimLeft(line, " \t")
	indentLen := len(line) - len(trimmed)
	indent := line[:indentLen]
	x := rect.X
	if indent != "" {
		x += canvas.TextWidthStyle(indent, base)
	}
	right := rect.X + rect.Width
	if strings.HasPrefix(trimmed, "#") {
		style := gfx.TextStyle{Size: 11.5, Color: rp.faint, Mono: true}
		canvas.Label(canvas.FitLine(trimmed, style.Size, style.Weight, max(right-x, 0)),
			gfx.Rect{X: x, Y: rect.Y, Width: max(right-x, 0), Height: rect.Height}, style)
		return
	}
	// List marker "- "
	isList := false
	if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
		isList = true
		dashStyle := gfx.TextStyle{Size: 11.5, Weight: gfx.WeightSemibold, Color: rp.amber, Mono: true}
		dashW := canvas.TextWidthStyle("- ", dashStyle)
		canvas.Label("- ", gfx.Rect{X: x, Y: rect.Y, Width: dashW, Height: rect.Height}, dashStyle)
		x += dashW
		trimmed = strings.TrimPrefix(trimmed, "-")
		trimmed = strings.TrimPrefix(trimmed, " ")
	}
	if key, rest, ok := strings.Cut(trimmed, ":"); ok && !strings.HasPrefix(trimmed, `"`) && !strings.HasPrefix(trimmed, `'`) &&
		key != "" && !strings.Contains(key, "://") && !(isList && (rest != "" && !strings.HasPrefix(rest, " "))) {
		keyWeight := gfx.WeightRegular
		if indentLen == 0 {
			keyWeight = gfx.WeightSemibold
		}
		keyStyle := gfx.TextStyle{Size: 11.5, Weight: keyWeight, Color: rp.blue, Mono: true}
		kw := canvas.TextWidthStyle(key, keyStyle)
		canvas.Label(key, gfx.Rect{X: x, Y: rect.Y, Width: min(kw, max(right-x, 0)), Height: rect.Height}, keyStyle)
		x += kw
		colonStyle := gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true}
		cw := canvas.TextWidthStyle(":", colonStyle)
		if x < right {
			canvas.Label(":", gfx.Rect{X: x, Y: rect.Y, Width: cw, Height: rect.Height}, colonStyle)
		}
		x += cw
		if rest != "" && x < right {
			valColor := rp.text
			valTrim := strings.TrimSpace(rest)
			if strings.HasPrefix(valTrim, `"`) || strings.HasPrefix(valTrim, `'`) {
				valColor = rp.green
			} else if valTrim == "true" || valTrim == "false" || valTrim == "always" || valTrim == "unless-stopped" || valTrim == "no" {
				valColor = rp.amber
			} else if strings.HasPrefix(valTrim, "#") {
				valColor = rp.faint
			}
			valStyle := gfx.TextStyle{Size: 11.5, Color: valColor, Mono: true}
			canvas.Label(canvas.FitLine(rest, valStyle.Size, valStyle.Weight, max(right-x, 0)),
				gfx.Rect{X: x, Y: rect.Y, Width: max(right-x, 0), Height: rect.Height}, valStyle)
		}
		return
	}
	valColor := rp.text
	if strings.HasPrefix(trimmed, `"`) || strings.HasPrefix(trimmed, `'`) {
		valColor = rp.green
	}
	style := gfx.TextStyle{Size: 11.5, Color: valColor, Mono: true}
	canvas.Label(canvas.FitLine(trimmed, style.Size, style.Weight, max(right-x, 0)),
		gfx.Rect{X: x, Y: rect.Y, Width: max(right-x, 0), Height: rect.Height}, style)
}

func (state *State) declareRemoteComposeConfigDialog() {
	d := &state.remote.composeConfig
	if !d.open {
		return
	}
	if len(d.lines) == 0 && d.content != "" {
		d.lines = splitDialogLines(d.content)
	}
	m := state.messages.Tools
	rp := state.remoteColors()
	viewport := ui.PageBounds()
	contentWidth := min(float32(740), max(viewport.Width-48, 380))
	bodyHeight := min(float32(440), max(viewport.Height-170, 260))
	desc := d.project
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), contentWidth, desc, bodyHeight) - smallDialogFooterAdjust(*ui.PageTheme())
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.RemoteComposeConfigTitle, Description: desc, Width: contentWidth, Height: height,
		Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitRemoteComposeCfgDismiss, CloseID: hitRemoteComposeCfgClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().PadSides(4, 6, 4, 6).Gap(8).Children(func() {
			// Compact file path & actions header strip
			if d.path != "" {
				copyPathLbl := state.remoteText("Copy Path", "复制路径", "Копировать путь")
				copyAllLbl := state.remoteText("Copy YAML", "复制全文", "Копировать YAML")
				ui.Row().Height(34).FillWidth().Shrink(0).PadSides(0, 8, 0, 10).Radius(8).Items(ui.Center).Gap(8).
					Draw(func(dc *ui.DrawContext) {
						paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, rp.border, rp.shell)
					}).Children(func() {
					ui.Icon(lucideIcons[iconFile]).Size(13, 13).Color(rp.blue).Shrink(0)
					ui.Text(d.path).FontSize(11.5).Color(rp.muted).Ellipsis().Grow(1)
					if len(d.lines) > 0 {
						lineLbl := fmt.Sprintf(state.remoteText("%d lines", "%d 行", "Строк: %d"), len(d.lines))
						ui.Row().Height(20).PadSides(0, 7, 0, 7).Radius(5).Background(rp.card).Items(ui.Center).Shrink(0).Children(func() {
							ui.Text(lineLbl).FontSize(10.5).Color(rp.faint).Shrink(0)
						})
					}
					if ui.Button(copyPathLbl).Outline().Small().Shrink(0).Clicked() {
						path := d.path
						ui.After(func() { state.copyRemoteProcessValue(path) })
					}
					if d.content != "" {
						if ui.Button(copyAllLbl).Outline().Small().Shrink(0).Clicked() {
							body := d.content
							ui.After(func() { state.copyRemoteProcessValue(body) })
						}
					}
				})
			}
			if d.truncated {
				ui.Text(m.RemoteComposeConfigTruncated).FontSize(11).Color(rp.amber).Shrink(0)
			}

			// Syntax-highlighted YAML viewer card with line-number gutter
			ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
				notice, _ := state.remoteDetailNotice(d.loading, d.failed, d.status, "")
				if notice != "" {
					ui.Column().Grow(1).FillWidth().Justify(ui.Center).Items(ui.Center).Pad(16).Gap(8).Children(func() {
						if d.loading {
							ui.Spinner().Size(16, 16)
						}
						fg := rp.muted
						if d.failed {
							fg = rp.red
						}
						ui.Wrap(notice).FontSize(12).Color(fg).TextCenter().MaxWidth(420)
					})
				} else {
					ui.List(&d.list, len(d.lines), func(row ui.ListRow) {
						if row.Index < 0 || row.Index >= len(d.lines) {
							return
						}
						lineText := d.lines[row.Index]
						lineNum := fmt.Sprintf("%d", row.Index+1)
						el := row.Element.Height(22).Shrink(0).FillWidth().Items(ui.Center)
						if row.Selected() {
							el = el.Background(rp.blueSoft)
						} else {
							el = el.Hover(ui.Look{}.Background(rp.rowHover))
						}
						el.Children(func() {
							ui.Slot().Fill().Draw(func(dc *ui.DrawContext) {
								canvas, rect := dc.Canvas, dc.Rect
								gutterW := float32(42)
								gutter := gfx.Rect{X: rect.X, Y: rect.Y, Width: gutterW, Height: rect.Height}
								canvas.Fill(gutter, rp.shell)
								canvas.Fill(gfx.Rect{X: rect.X + gutterW - 1, Y: rect.Y, Width: 1, Height: rect.Height}, rp.border)
								canvas.LabelAligned(lineNum, gfx.Rect{X: rect.X, Y: rect.Y, Width: gutterW - 8, Height: rect.Height},
									gfx.TextStyle{Size: 10.5, Color: rp.faint, Mono: true}, gfx.AlignEnd)
								codeRect := gfx.Rect{X: rect.X + gutterW + 10, Y: rect.Y, Width: max(rect.Width-gutterW-18, 0), Height: rect.Height}
								paintYAMLLine(canvas, codeRect, rp, lineText)
							})
						})
					}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteComposeConfigTitle)
				}
				ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(dc *ui.DrawContext) {
					paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, rp.border, gfx.Color{})
				})
			})
		})
	})
	dialog.Footer(func() {
		if dialogButton(m.RemoteClose, components.ButtonSecondary, false).Small().Shrink(0).AutoFocus().Clicked() {
			ui.After(state.closeRemoteComposeConfig)
		}
	})
	if dialog.Dismissed() {
		ui.After(state.closeRemoteComposeConfig)
	}
}

// =============================================================================
// Image Layer History dialog (Structured Table + Dockerfile Verb Pills + Preview)
// =============================================================================

type remoteImageHistoryDialog struct {
	open    bool
	image   string
	loading bool
	failed  bool
	status  string
	layers  []remotetools.ImageHistoryLayer
	serial  uint64
	cancel  func()
	list    ui.ListState
	text    remoteDetailText
}

func splitDockerfileInstruction(raw string) (verb, rest string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// Legacy docker history prefixes like "/bin/sh -c #(nop)  ENV FOO=bar"
	if after, ok := strings.CutPrefix(s, "/bin/sh -c #(nop)"); ok {
		s = strings.TrimSpace(after)
	} else if after, ok := strings.CutPrefix(s, "/bin/sh -c "); ok {
		return "RUN", strings.TrimSpace(after)
	}
	s = strings.TrimSuffix(s, "# buildkit")
	s = strings.TrimSpace(s)
	head, tail, found := strings.Cut(s, " ")
	switch strings.ToUpper(head) {
	case "RUN", "COPY", "ADD", "ENV", "ARG", "WORKDIR", "EXPOSE", "USER", "LABEL", "ENTRYPOINT", "CMD", "HEALTHCHECK", "VOLUME", "STOPSIGNAL", "SHELL":
		if found {
			return strings.ToUpper(head), strings.TrimSpace(tail)
		}
		return strings.ToUpper(head), ""
	}
	return "", s
}

func isZeroLayerSize(size string) bool {
	s := strings.TrimSpace(strings.ToUpper(size))
	return s == "" || s == "0B" || s == "0 B"
}

func (state *State) openRemoteImageHistory() {
	if state.remoteCRI() {
		return
	}
	m := state.messages.Tools
	res, ok := state.selectedResource()
	if !ok {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	state.closeRemoteImageHistory()
	d := &state.remote.imageHistory
	d.serial++
	serial := d.serial
	label := res.Key
	if len(res.Cells) > 0 && res.Cells[0] != "" {
		label = res.Cells[0]
	}
	d.open, d.image, d.loading, d.failed, d.status = true, label, true, false, m.RemoteImageHistoryLoading
	ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
	d.cancel = cancel
	runner := state.remoteCommandRunner(session)
	go func() {
		defer cancel()
		layers, err := remotetools.ImageHistory(ctx, runner, res.Key)
		state.postRemoteToolsUpdate(func(state *State) {
			d := &state.remote.imageHistory
			if !d.open || d.serial != serial {
				return
			}
			d.cancel = nil
			d.loading = false
			if err != nil {
				d.failed, d.status = true, state.remoteErrorText(err)
				return
			}
			d.failed, d.status, d.layers = false, "", layers
			d.list.Select(0)
			d.text.reset()
		})
	}()
}

func (state *State) closeRemoteImageHistory() {
	d := &state.remote.imageHistory
	d.serial++
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.open, d.loading, d.failed, d.status, d.layers = false, false, false, "", nil
}

func (state *State) declareRemoteImageHistoryDialog() {
	d := &state.remote.imageHistory
	if !d.open {
		return
	}
	m := state.messages.Tools
	rp := state.remoteColors()
	viewport := ui.PageBounds()
	// Compact, structured dialog matching our main window aesthetic.
	contentWidth := min(float32(780), max(viewport.Width-48, 400))
	bodyHeight := min(float32(460), max(viewport.Height-170, 280))
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), contentWidth, d.image, bodyHeight) - smallDialogFooterAdjust(*ui.PageTheme())
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.RemoteImageHistoryTitle, Description: d.image, Width: contentWidth, Height: height,
		Layer: dialogLayer + 2, Scope: dialogScope,
		DismissID: hitRemoteImageHistoryDismiss, CloseID: hitRemoteImageHistoryClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().PadSides(4, 6, 4, 6).Gap(8).Children(func() {
			// Summary badge strip
			if !d.loading && !d.failed && len(d.layers) > 0 {
				nonZero := 0
				for _, l := range d.layers {
					if !isZeroLayerSize(l.Size) {
						nonZero++
					}
				}
				totalLbl := fmt.Sprintf(state.remoteText("%d layers", "共 %d 层", "Слоёв: %d"), len(d.layers))
				dataLbl := fmt.Sprintf(state.remoteText("%d with data", "%d 个数据层", "С данными: %d"), nonZero)
				hintLbl := state.remoteText("Select a layer below to inspect or copy its full command", "点击任意层可在下方查看并一键复制完整构建指令", "Выберите слой, чтобы посмотреть или скопировать команду целиком")
				ui.Row().Height(24).FillWidth().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
					ui.Row().Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.blueSoft).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(totalLbl).FontSize(11).Weight(gfx.WeightMedium).Color(rp.blue).Shrink(0)
					})
					ui.Row().Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.amberSoft).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(dataLbl).FontSize(11).Weight(gfx.WeightMedium).Color(rp.amber).Shrink(0)
					})
					ui.Text(hintLbl).FontSize(11.5).Color(rp.faint).Ellipsis().Grow(1)
				})
			}

			// Structured layer history table card
			ui.Column().Grow(1).Shrink(1).FillWidth().Radius(8).Background(rp.recessed).Children(func() {
				// Table header
				colSize := state.remoteText("Size", "大小", "Размер")
				colID := state.remoteText("Layer ID", "层 ID", "ID слоя")
				colAge := state.remoteText("Created", "创建于", "Создан")
				colCmd := state.remoteText("Instruction", "构建指令", "Инструкция")
				ui.Row().Height(30).FillWidth().Shrink(0).Background(rp.shell).PadSides(0, 10, 0, 8).Items(ui.Center).Children(func() {
					ui.Text("#").Width(32).FontSize(11).Weight(gfx.WeightMedium).Color(rp.faint).TextCenter().Shrink(0)
					ui.Text(colSize).Width(78).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).TextEnd().PadSides(0, 8, 0, 0).Shrink(0)
					ui.Text(colID).Width(96).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 8).Shrink(0)
					ui.Text(colAge).Width(90).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 4).Shrink(0)
					ui.Text(colCmd).FontSize(11.5).Weight(gfx.WeightMedium).Color(rp.muted).PadSides(0, 6, 0, 6).Grow(1)
				})
				ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)

				notice, _ := state.remoteDetailNotice(d.loading, d.failed, d.status, "")
				if notice != "" {
					ui.Column().Grow(1).FillWidth().Justify(ui.Center).Items(ui.Center).Pad(16).Gap(8).Children(func() {
						if d.loading {
							ui.Spinner().Size(16, 16)
						}
						fg := rp.muted
						if d.failed {
							fg = rp.red
						}
						ui.Wrap(notice).FontSize(12).Color(fg).TextCenter().MaxWidth(420)
					})
				} else {
					ui.List(&d.list, len(d.layers), func(row ui.ListRow) {
						if row.Index < 0 || row.Index >= len(d.layers) {
							return
						}
						layer := d.layers[row.Index]
						el := row.Element.Height(34).Shrink(0).FillWidth().Items(ui.Center).PadSides(0, 10, 0, 8)
						if row.Selected() {
							el = el.Background(rp.blueSoft)
						} else {
							el = el.Hover(ui.Look{}.Background(rp.rowHover))
						}
						el.Children(func() {
							ui.Slot().Fill().Draw(func(dc *ui.DrawContext) {
								canvas, rect := dc.Canvas, dc.Rect
								x := rect.X
								// # index
								canvas.LabelCenter(fmt.Sprintf("%d", row.Index+1),
									gfx.Rect{X: x, Y: rect.Y, Width: 32, Height: rect.Height},
									gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true})
								x += 32

								// Size pill (highlighted when non-zero)
								sizeW := float32(78)
								if !isZeroLayerSize(layer.Size) {
									st := gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.amber, Mono: true}
									tw := min(canvas.TextWidthStyle(layer.Size, st)+14, sizeW-8)
									paintRemotePill(canvas, x+sizeW-tw-8, rect.Y+(rect.Height-20)/2, 20, layer.Size,
										st, rp.amberSoft, gfx.Color{}, gfx.Color{}, false, tw)
								} else {
									canvas.LabelAligned(layer.Size,
										gfx.Rect{X: x, Y: rect.Y, Width: sizeW - 8, Height: rect.Height},
										gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true}, gfx.AlignEnd)
								}
								x += sizeW

								// Layer ID
								idW := float32(96)
								idStr := shortContainerImageID(layer.ID)
								idCol := rp.muted
								if idStr == "<missing>" || idStr == "" {
									idStr = "<missing>"
									idCol = rp.faint
								}
								canvas.Clip(gfx.Rect{X: x, Y: rect.Y, Width: idW, Height: rect.Height})
								canvas.Label(canvas.FitLine(idStr, 11, gfx.WeightRegular, idW-14),
									gfx.Rect{X: x + 8, Y: rect.Y, Width: idW - 14, Height: rect.Height},
									gfx.TextStyle{Size: 11, Color: idCol, Mono: true})
								canvas.Unclip()
								x += idW

								// Created age
								ageW := float32(90)
								canvas.Clip(gfx.Rect{X: x, Y: rect.Y, Width: ageW, Height: rect.Height})
								canvas.Label(canvas.FitLine(layer.CreatedSince, 11, gfx.WeightRegular, ageW-10),
									gfx.Rect{X: x + 4, Y: rect.Y, Width: ageW - 10, Height: rect.Height},
									gfx.TextStyle{Size: 11, Color: rp.muted})
								canvas.Unclip()
								x += ageW

								// Instruction verb pill + single-line command
								rem := max(rect.X+rect.Width-x, 0)
								canvas.Clip(gfx.Rect{X: x, Y: rect.Y, Width: rem, Height: rect.Height})
								curX := x + 6
								verb, rest := splitDockerfileInstruction(layer.CreatedBy)
								if verb != "" {
									vFill, vFg := rp.card, rp.muted
									switch verb {
									case "RUN":
										vFill, vFg = rp.blueSoft, rp.blue
									case "COPY", "ADD":
										vFill, vFg = rp.greenSoft, rp.green
									case "ENTRYPOINT", "CMD", "HEALTHCHECK":
										vFill, vFg = rp.amberSoft, rp.amber
									}
									pw := paintRemotePill(canvas, curX, rect.Y+(rect.Height-20)/2, 20, verb,
										gfx.TextStyle{Size: 10.5, Weight: gfx.WeightSemibold, Color: vFg, Mono: true},
										vFill, gfx.Color{}, gfx.Color{}, false, 96)
									curX += pw + 7
								}
								cmdAvail := max(rect.X+rect.Width-curX-14, 0)
								cmdStyle := gfx.TextStyle{Size: 11.5, Color: rp.text, Mono: true}
								canvas.Label(canvas.FitLine(rest, cmdStyle.Size, cmdStyle.Weight, cmdAvail),
									gfx.Rect{X: curX, Y: rect.Y, Width: cmdAvail, Height: rect.Height}, cmdStyle)
								canvas.Unclip()
							})
							if row.Index+1 < len(d.layers) {
								ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(rp.border)
							}
						})
					}).Grow(1).Shrink(1).FillWidth().AlwaysScrollbars().ScrollbarSize(8).Label(m.RemoteImageHistoryTitle)
				}
				ui.Slot().Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(dc *ui.DrawContext) {
					paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, rp.border, gfx.Color{})
				})
			})

			// Selected layer full command preview card
			if len(d.layers) > 0 {
				sel := d.list.Selected()
				if sel < 0 || sel >= len(d.layers) {
					sel = 0
				}
				layer := d.layers[sel]
				copyLbl := state.remoteText("Copy Command", "复制指令", "Копировать команду")
				layerHeader := fmt.Sprintf(state.remoteText("Layer #%d · %s · %s", "第 %d 层 · %s · %s", "Слой № %d · %s · %s"), sel+1, layer.Size, layer.CreatedSince)
				ui.Column().Height(80).FillWidth().Shrink(0).PadSides(8, 10, 8, 12).Gap(5).Radius(8).
					Draw(func(dc *ui.DrawContext) {
						paintRoundedBorder(dc.Canvas, dc.Rect, 8, 1, rp.border, rp.shell)
					}).Children(func() {
					ui.Row().Height(22).FillWidth().Items(ui.Center).Gap(8).Children(func() {
						ui.Text(layerHeader).FontSize(11).Weight(gfx.WeightMedium).Color(rp.muted).Grow(1)
						if ui.Button(copyLbl).Icon(lucideIcons[iconCopy]).Outline().Small().Shrink(0).Clicked() {
							cmd := layer.CreatedBy
							ui.After(func() { state.copyRemoteProcessValue(cmd) })
						}
					})
					ui.Paragraph(layer.CreatedBy, 2).FontSize(11.5).Color(rp.text).LineHeight(17).FillWidth()
				})
			}
		})
	})
	dialog.Footer(func() {
		if dialogButton(m.RemoteClose, components.ButtonSecondary, false).Small().Shrink(0).AutoFocus().Clicked() {
			ui.After(state.closeRemoteImageHistory)
		}
	})
	if dialog.Dismissed() {
		ui.After(state.closeRemoteImageHistory)
	}
}
