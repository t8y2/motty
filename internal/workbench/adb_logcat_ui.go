package workbench

import (
	"fmt"
	"strings"

	"motty/internal/adb"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	adbLogcatHits         = tree.Feature("adb-logcat")
	hitLogcatBuffer       = tree.ID(adbLogcatHits, "buffer")
	hitLogcatLevel        = tree.ID(adbLogcatHits, "level")
	hitLogcatTag          = tree.ID(adbLogcatHits, "tag")
	hitLogcatProcess      = tree.ID(adbLogcatHits, "process")
	hitLogcatProcessMenu  = tree.ID(adbLogcatHits, "process-menu")
	hitLogcatProcessApply = tree.ID(adbLogcatHits, "process-apply")
	hitLogcatSearch       = tree.ID(adbLogcatHits, "search")
	hitLogcatPause        = tree.ID(adbLogcatHits, "pause")
	hitLogcatClear        = tree.ID(adbLogcatHits, "clear")
	hitLogcatCopy         = tree.ID(adbLogcatHits, "copy")
	hitLogcatExport       = tree.ID(adbLogcatHits, "export")
)

const (
	logcatToolbarWideBreakpoint float32 = 760
	logcatToolbarRowHeight      float32 = 38
)

func (state *State) logcatBufferLabel(buffer adb.LogcatBuffer) string {
	m := state.messages.RemoteLogs
	switch buffer {
	case adb.LogcatBufferDefault:
		return m.LogcatBufferDefault
	case adb.LogcatBufferMain:
		return "main"
	case adb.LogcatBufferSystem:
		return "system"
	case adb.LogcatBufferCrash:
		return "crash"
	default:
		return string(buffer)
	}
}

func (state *State) logcatLevelLabel(level logcatLevel) string {
	switch level {
	case logcatLevelVerbose:
		return "V · Verbose"
	case logcatLevelDebug:
		return "D · Debug"
	case logcatLevelInfo:
		return "I · Info"
	case logcatLevelWarn:
		return "W · Warn"
	case logcatLevelError:
		return "E · Error"
	case logcatLevelFatal:
		return "F · Fatal"
	default:
		return "V · Verbose"
	}
}

func (state *State) declareADBLogcatPanel(session *Session, view *remoteLogView, frame gfx.Rect, height float32) {
	lc := view.logcat
	m, p := state.messages.RemoteLogs, state.pal
	view.snapshotADBLogcat()
	view.updateMatches()
	connected := session.canViewRemoteLogs()
	paused := lc.paused.Load()
	streaming := connected && view.cancel != nil && view.snapshot.ready && !view.snapshot.done && !lc.resolvingPID && !lc.clearing && !lc.retracking
	live := streaming && !paused

	ui.Part("remote-logs")
	ui.Column().Absolute().Left(frame.X).Top(frame.Y+frame.Height-height).
		Size(frame.Width, height).Clip().Background(p.workspace).Children(func() {
		ui.Slot().Height(remoteLogSplitHeight).FillWidth().Background(p.surface).
			HitWith(hitRemoteLogDivider, m.LogcatTitle, gfx.HitOptions{SkipFocus: true, Cursor: gfx.PointerCursorResizeVertical}).
			Draw(func(d *ui.DrawContext) {
				d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y, Width: d.Rect.Width, Height: 1}, p.line)
				d.Canvas.Fill(gfx.Rect{X: d.Rect.X + (d.Rect.Width-26)/2, Y: d.Rect.Y + 3, Width: 26, Height: 1}, p.muted)
			})
		ui.Row().Height(remoteLogHeaderHeight).PadX(10).Gap(6).Items(ui.Center).Background(p.shell).Children(func() {
			ui.Icon(lucideIcons[iconFileClock]).Size(16, 16).Shrink(0)
			ui.Text(m.LogcatTitle).Weight(gfx.WeightSemibold).Color(p.text).Shrink(0)
			if live {
				ui.Slot().Size(7, 7).Shrink(0).Radius(3.5).Background(p.success)
			} else if paused {
				ui.Slot().Size(7, 7).Shrink(0).Radius(3.5).Background(p.warning)
			}
			title := session.Title
			if badge := lc.pidBadge(); badge != "" {
				title += " · " + badge
			}
			ui.Text(title).Color(p.muted).Grow(1).Ellipsis()

			pauseIcon, pauseLabel, pauseStyle := iconPause, m.LogcatPause, iconButtonQuiet
			if paused || !streaming {
				pauseIcon, pauseLabel = iconPlay, m.LogcatResume
				if paused {
					pauseStyle = iconButtonActive
				}
			}
			if state.declareIconButton(hitLogcatPause, pauseIcon, pauseLabel, !connected || lc.resolvingPID || lc.clearing, pauseStyle).Size(28, 28).Clicked() {
				ui.After(func() { state.toggleADBLogcatPause(session, view) })
			}
			if state.declareIconButton(hitLogcatClear, iconTrash, m.LogcatClear, !connected || lc.resolvingPID || lc.clearing, iconButtonQuiet).Size(28, 28).Clicked() {
				ui.After(func() { state.askClearADBLogcat(session, view) })
			}
			hasSelection := !view.selection.Empty()
			if state.declareIconButton(hitLogcatCopy, iconCopy, m.LogcatCopySelected, !hasSelection, iconButtonQuiet).Size(28, 28).Clicked() {
				ui.After(func() {
					if value, ok := view.selectedText(); ok {
						state.copyRemoteLogText(value)
					}
				})
			}
			hasExportable := len(view.snapshot.lines) > 0 && (!view.filterActive() || len(view.matches) > 0)
			if state.declareIconButton(hitLogcatExport, iconDownload, m.LogcatExport, !hasExportable, iconButtonQuiet).Size(28, 28).Clicked() {
				ui.After(func() { state.exportADBLogcat(session, view) })
			}

			label, icon := m.Expand, remoteLogExpandIcon
			if view.expanded {
				label, icon = m.Restore, remoteLogRestoreIcon
			}
			if ui.Button(label).Icon(icon).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(label).Clicked() {
				ui.After(func() {
					view.expanded = !view.expanded
					state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
				})
			}
			if ui.Button(m.Close).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.Close).Clicked() {
				ui.After(func() { state.closeRemoteLogs(session) })
			}
		})
		ui.Slot().Height(remoteLogRuleHeight).FillWidth().Background(p.line)

		wide := frame.Width >= logcatToolbarWideBreakpoint
		toolbarHeight := logcatToolbarRowHeight
		if !wide {
			toolbarHeight = logcatToolbarRowHeight * 2
		}
		state.declareADBLogcatToolbar(session, view, wide)
		ui.Slot().Height(remoteLogRuleHeight).FillWidth().Background(p.line)

		bodyHeight := max(0, height-remoteLogHeaderHeight-remoteLogRuleHeight-remoteLogSplitHeight-toolbarHeight-remoteLogRuleHeight)
		state.declareRemoteLogOutputBody(session, view, frame.Width, bodyHeight)
	})
}

func (state *State) declareADBLogcatToolbar(session *Session, view *remoteLogView, wide bool) {
	lc := view.logcat
	m := state.messages.RemoteLogs
	connected := session.canViewRemoteLogs()

	declareBuffer := func() {
		current := lc.buffer
		sel := ui.Select(&lc.buffer, logcatBufferChoices, state.logcatBufferLabel, ui.WithID(hitLogcatBuffer)).
			Label(m.LogcatBuffer).Small().Width(96).Disabled(!connected || lc.resolvingPID || lc.clearing)
		if sel.Changed() {
			target := lc.buffer
			lc.buffer = current
			ui.After(func() {
				state.requestADBLogcat(session, view, target, lc.appliedProcess)
			})
		}
	}
	declareLevel := func() {
		ui.Select(&lc.minLevel, logcatLevelChoices, state.logcatLevelLabel, ui.WithID(hitLogcatLevel)).
			Label(m.LogcatLevel).Small().Width(116)
	}
	declareTag := func() {
		ui.TextField(&lc.tagField, m.LogcatTag, m.LogcatTagPlaceholder, ui.WithID(hitLogcatTag)).
			Height(28).MinWidth(100).Grow(1)
	}
	declareProcess := func() {
		ui.Row().Gap(4).Items(ui.Center).Grow(1).MinWidth(120).Children(func() {
			field := ui.TextField(&lc.processField, m.LogcatProcess, m.LogcatProcessPlaceholder, ui.WithID(hitLogcatProcess)).
				Height(28).MinWidth(80).Grow(1).Disabled(!connected || lc.resolvingPID || lc.clearing)
			if field.Submitted() {
				ui.After(func() { state.applyADBLogcatProcess(session, view) })
			}
			menuStyle := iconButtonQuiet
			if lc.processMenu {
				menuStyle = iconButtonActive
			}
			menuBtn := state.declareIconButton(hitLogcatProcessMenu, iconChevronDown, m.LogcatProcessPick, !connected || lc.resolvingPID || lc.clearing, menuStyle).Size(28, 28)
			if menuBtn.Clicked() {
				lc.processMenu = !lc.processMenu
				if lc.processMenu {
					ui.After(func() { state.loadADBLogcatProcesses(session, view) })
				}
			}
			if lc.processMenu && connected && state.modal == modalNone {
				state.declareADBLogcatProcessMenu(session, view, menuBtn)
			} else if !connected || state.modal != modalNone {
				lc.processMenu = false
			}
			applyStyle := iconButtonQuiet
			if lc.processDirty() {
				applyStyle = iconButtonActive
			}
			if state.declareIconButton(hitLogcatProcessApply, iconRefresh, m.LogcatProcessApply, !connected || lc.resolvingPID || lc.clearing, applyStyle).Size(28, 28).Clicked() {
				ui.After(func() { state.applyADBLogcatProcess(session, view) })
			}
		})
	}
	declareSearch := func() {
		ui.TextField(&view.query, m.Search, m.Search, ui.WithID(hitLogcatSearch)).
			Icon(lucideIcons[iconSearch]).Height(28).MinWidth(90).Grow(1)
	}

	if wide {
		ui.Row().Height(logcatToolbarRowHeight).PadX(8).Gap(6).Items(ui.Center).Children(func() {
			declareBuffer()
			declareLevel()
			declareTag()
			declareProcess()
			declareSearch()
			state.declareRemoteLogAutoScroll(view)
		})
		return
	}

	ui.Column().FillWidth().Children(func() {
		ui.Row().Height(logcatToolbarRowHeight).PadX(8).Gap(6).Items(ui.Center).Children(func() {
			declareBuffer()
			declareLevel()
			declareTag()
		})
		ui.Row().Height(logcatToolbarRowHeight).PadX(8).Gap(6).Items(ui.Center).Children(func() {
			declareProcess()
			declareSearch()
			state.declareRemoteLogAutoScroll(view)
		})
	})
}

func (state *State) askClearADBLogcat(session *Session, view *remoteLogView) {
	if session.remoteLogs != view || view.logcat == nil || !session.canViewRemoteLogs() {
		return
	}
	lc := view.logcat
	if lc.clearing || lc.resolvingPID {
		return
	}
	sessionID, device, buffer := session.ID, session.host.Address, lc.buffer
	m := state.messages.RemoteLogs
	state.openForm(formDialog{
		title:       m.LogcatClear,
		description: fmt.Sprintf(m.LogcatClearDescriptionFmt, device, state.logcatBufferLabel(buffer)),
		submit:      m.LogcatClear,
		danger:      true,
		initial:     hitFormCancel,
		run: func(state *State, _ *formDialog) string {
			current, ok := state.sessionByIDPointer(sessionID)
			if ok && current.host.Address == device && current.remoteLogs == view && view.logcat == lc && lc.buffer == buffer {
				state.clearADBLogcat(current, view)
			}
			return ""
		},
	})
}

func (state *State) adbLogcatStatus(session *Session, view *remoteLogView) (status string, color gfx.Color, retry, shown bool) {
	lc := view.logcat
	m, p := state.messages.RemoteLogs, state.pal
	switch {
	case !session.canViewRemoteLogs():
		return m.LogcatDisconnected, p.warning, false, true
	case lc.clearing:
		return m.LogcatClearing, p.muted, false, true
	case lc.resolvingPID:
		return fmt.Sprintf(m.LogcatResolvingPIDFmt, lc.lookupPackage), p.muted, false, true
	case lc.actionErr != "":
		retryable := lc.actionErr != m.LogcatInvalidProcess && lc.actionErr != m.LogcatUnsupported
		return lc.actionErr, p.warning, retryable && (lc.lookupPackage != "" || view.cancel == nil || view.snapshot.done), true
	case lc.paused.Load():
		dropped := lc.droppedWhilePaused.Load()
		if dropped > 0 {
			return fmt.Sprintf(m.LogcatPausedSkippedFmt, dropped), p.warning, false, true
		}
		return m.LogcatPaused, p.warning, false, true
	case lc.retracking:
		return fmt.Sprintf(m.LogcatWaitingProcessFmt, lc.retrackPackage), p.warning, true, true
	case lc.processMissing != "":
		return fmt.Sprintf(m.LogcatProcessNotFoundFmt, lc.processMissing), p.warning, true, true
	case view.buffer == nil:
		return "", gfx.Color{}, false, false
	case view.snapshot.done || view.cancel == nil:
		status = m.LogcatStopped
		if view.snapshot.err != nil {
			status += " · " + view.snapshot.err.Error()
		}
		return status, p.warning, true, true
	case !view.snapshot.ready:
		return m.LogcatStarting, p.muted, false, true
	default:
		return "", gfx.Color{}, false, false
	}
}

// logcatLineAppearance picks foreground color, font weight, and optional
// critical row highlight for an Android logcat line.
func (state *State) logcatLineAppearance(meta logcatLineMeta) (fg gfx.Color, weight float32, critical bool) {
	p := state.pal
	if meta.critical {
		return p.danger, gfx.WeightSemibold, true
	}
	if !meta.parsed {
		if meta.banner {
			return p.muted, gfx.WeightRegular, false
		}
		return p.termFG, gfx.WeightRegular, false
	}
	switch meta.level {
	case logcatLevelVerbose:
		return p.muted, gfx.WeightRegular, false
	case logcatLevelDebug:
		c := p.ansi[4]
		return gfx.RGB(c[0], c[1], c[2]), gfx.WeightRegular, false
	case logcatLevelInfo:
		return p.termFG, gfx.WeightRegular, false
	case logcatLevelWarn:
		return p.warning, gfx.WeightRegular, false
	case logcatLevelError:
		return p.danger, gfx.WeightRegular, false
	case logcatLevelFatal:
		return p.danger, gfx.WeightSemibold, true
	default:
		return p.termFG, gfx.WeightRegular, false
	}
}

// paintSearchHighlights fills translucent highlight rectangles under every
// precomputed match range within line[rowStart:rowEnd].
func (state *State) paintSearchHighlights(canvas *gfx.Canvas, line string, rowStart, rowEnd int32, textX, rowY, cellWidth float32, ranges [][2]int) {
	if len(ranges) == 0 || cellWidth <= 0 || rowEnd <= rowStart {
		return
	}
	highlightColor := withAlpha(state.pal.warning, 0.30)
	for _, r := range ranges {
		lo := max(int(rowStart), r[0])
		hi := min(int(rowEnd), r[1])
		if lo >= hi {
			continue
		}
		x := textX + float32(remoteLogCells(line[rowStart:lo]))*cellWidth
		w := float32(remoteLogCells(line[lo:hi])) * cellWidth
		if w > 0 {
			canvas.Fill(gfx.Rect{X: x, Y: rowY, Width: w, Height: remoteLogRowHeight}, highlightColor)
		}
	}
}

// cleanTrailingCR strips trailing carriage returns that legacy adb transports
// append before line feeds while leaving internal control characters intact for
// normal sanitization.
func trimLogLineEnding(raw []byte) string {
	s := strings.TrimSuffix(string(raw), "\n")
	for strings.HasSuffix(s, "\r") {
		s = s[:len(s)-1]
	}
	return s
}

func (state *State) logcatEmptyStateLabel(view *remoteLogView) string {
	m := state.messages.RemoteLogs
	lc := view.logcat
	if view.filterActive() && len(view.snapshot.lines) > 0 && view.outputRows() == 0 {
		return m.NoMatches
	}
	if lc.paused.Load() || lc.clearing || lc.resolvingPID || lc.retracking || lc.processMissing != "" || lc.actionErr != "" {
		return ""
	}
	if len(view.snapshot.lines) == 0 {
		if view.snapshot.done {
			return ""
		}
		return m.LogcatWaiting
	}
	return ""
}

const logcatProcessMenuLimit = 40

func (state *State) declareADBLogcatProcessMenu(session *Session, view *remoteLogView, anchor ui.Box) {
	lc := view.logcat
	m := state.messages.RemoteLogs
	filter := strings.ToLower(strings.TrimSpace(lc.processField.Text()))
	ui.Menu(anchor, &lc.processMenu, func(menu *ui.MenuItems) {
		if lc.appliedProcess != "" {
			if menu.Item(m.LogcatProcessClear).Clicked() {
				ui.After(func() {
					lc.processField.SetText("")
					state.applyADBLogcatProcessValue(session, view, "")
				})
			}
		}
		if lc.loadingProcs && len(lc.procs) == 0 {
			menu.Item(m.LogcatProcessLoading).Disabled(true)
		} else if lc.procErr != "" && len(lc.procs) == 0 {
			menu.Item(lc.procErr).Disabled(true)
		} else {
			shown := 0
			for _, proc := range lc.procs {
				pidText := fmt.Sprintf("%d", proc.PID)
				if filter != "" && !strings.Contains(strings.ToLower(proc.Name), filter) && !strings.Contains(pidText, filter) {
					continue
				}
				label := fmt.Sprintf("%s (%d)", proc.Name, proc.PID)
				value := proc.Name
				if _, ok := adb.NormalizePackageName(value); !ok {
					value = pidText
				}
				if menu.Item(label).Clicked() {
					selected := value
					ui.After(func() {
						lc.processField.SetText(selected)
						state.applyADBLogcatProcessValue(session, view, selected)
					})
				}
				shown++
				if shown >= logcatProcessMenuLimit {
					break
				}
			}
			if shown == 0 {
				menu.Item(m.LogcatProcessEmpty).Disabled(true)
			}
		}
		if menu.Item(m.LogcatProcessRefresh).Disabled(lc.loadingProcs).Clicked() {
			ui.After(func() {
				lc.processMenu = true
				state.loadADBLogcatProcesses(session, view)
			})
		}
	})
}
