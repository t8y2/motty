package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
)

func (state *State) cancelRemoteProcessEnvironment() {
	details := &state.remote.processDetails
	details.environmentRequest++
	details.loading = false
	if details.environmentCancel != nil {
		details.environmentCancel()
		details.environmentCancel = nil
	}
}

func (state *State) loadRemoteProcessEnvironment() {
	details := &state.remote.processDetails
	if !details.open || details.tab != hitRemoteProcessDetailsEnv ||
		details.loading || details.environmentLoaded && !details.failed {
		return
	}
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		details.loading = false
		details.failed = true
		details.environmentLoaded = true
		details.status = state.messages.History.StatusNotConnected
		return
	}
	if view.stale {
		details.loading = false
		details.failed = true
		details.environmentLoaded = true
		details.status = state.messages.Tools.RemoteRefreshRequired
		return
	}
	sourceID := view.session
	process := details.process
	serial := details.serial
	details.environmentRequest++
	request := details.environmentRequest
	details.loading = true
	details.failed = false
	details.status = ""
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	parent := state.remoteToolsContext()
	ctx, cancel := context.WithTimeout(parent, remoteTimeout)
	details.environmentCancel = cancel
	go func() {
		defer cancel()
		environment, err := remotetools.ReadProcessEnvironment(ctx, runner, process)
		state.postRemoteToolsUpdate(func(state *State) {
			state.applyRemoteProcessEnvironment(serial, request, sourceID, process, environment, err)
		})
	}()
}

func (state *State) applyRemoteProcessEnvironment(
	serial, request uint64,
	sourceID uint32,
	process remotetools.Process,
	environment []remotetools.ProcessEnvironmentVariable,
	err error,
) {
	details := &state.remote.processDetails
	if !details.open || details.serial != serial || state.remote.session != sourceID ||
		details.environmentRequest != request ||
		remotetools.ProcessKey(details.process) != remotetools.ProcessKey(process) {
		return
	}
	details.environmentCancel = nil
	details.loading = false
	details.environmentLoaded = true
	if err != nil {
		details.failed = true
		if errors.Is(err, remotetools.ErrProcessEnvironmentUnsupported) {
			details.status = state.messages.Tools.RemoteProcessEnvironmentUnsupported
		} else {
			details.status = state.remoteErrorText(err)
		}
		return
	}
	details.failed = false
	details.status = ""
	details.environment = environment
	details.text.clearSelection()
}

// declareRemoteProcessDetailsBody declares the dialog's body: the facts about the
// process in two columns of pairs, the tabs under them, and the tab's content as
// a page scroll area.
func (state *State) declareRemoteProcessDetailsBody(c ui.C, width float32, process remotetools.Process, collectedAt time.Time) {
	rp := state.remoteColors()
	details, m := &state.remote.processDetails, state.messages.Tools
	stateLabel := processStateText(state, process.State)

	ui.Column(c).Fill().PadSides(4, 6, 4, 6).Gap(10).Children(func() {
		// Row 1: Identity & Scope pill strip (PID, state, host/container, user, PPID)
		ui.Row(c).Height(26).FillWidth().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
			// PID pill
			pidLbl := fmt.Sprintf("PID %d", process.PID)
			ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.blueSoft).Items(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, pidLbl).FontSize(11.5).Weight(gfx.WeightSemibold).Color(rp.blue).Shrink(0)
			})
			// State glowing pill
			stFill, stBorder, stFg, stDot := rp.recessed, rp.border, rp.muted, rp.muted
			rawUpper := strings.ToUpper(strings.TrimSpace(process.State))
			switch {
			case strings.HasPrefix(rawUpper, "R"):
				stFill, stBorder, stFg, stDot = rp.greenSoft, gfx.Color{}, rp.green, rp.green
			case strings.HasPrefix(rawUpper, "Z") || strings.HasPrefix(rawUpper, "X"):
				stFill, stBorder, stFg, stDot = rp.redSoft, gfx.Color{}, rp.red, rp.red
			case strings.HasPrefix(rawUpper, "T") || strings.HasPrefix(rawUpper, "D"):
				stFill, stBorder, stFg, stDot = rp.amberSoft, gfx.Color{}, rp.amber, rp.amber
			}
			stPill := ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(11).Items(ui.Center).Gap(5).Shrink(0)
			if stBorder.Alpha > 0 {
				stPill = stPill.Draw(func(d *ui.DrawContext) { d.Canvas.RoundedBorder(d.Rect, 11, 1, stBorder, stFill) })
			} else {
				stPill = stPill.Background(stFill)
			}
			stPill.Children(func() {
				ui.Slot(c).Size(6, 6).Radius(3).Background(stDot).Shrink(0)
				ui.Text(c, stateLabel).FontSize(11).Weight(gfx.WeightMedium).Color(stFg).Shrink(0)
			})
			// Scope badge (container or host)
			if process.ContainerName != "" {
				ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Background(rp.blueSoft).Items(ui.Center).Gap(5).Shrink(0).Children(func() {
					ui.Slot(c).Size(6, 6).Radius(3).Background(rp.blue).Shrink(0)
					ui.Text(c, process.ContainerName).FontSize(11).Weight(gfx.WeightMedium).Color(rp.blue).Shrink(0)
				})
			} else if state.remote.hasContainerEngine {
				hostLbl := "Host"
				if state.isRemoteChinese() {
					hostLbl = "宿主机"
				}
				ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Items(ui.Center).Shrink(0).
					Draw(func(d *ui.DrawContext) { d.Canvas.RoundedBorder(d.Rect, 6, 1, rp.border, rp.recessed) }).Children(func() {
					ui.Text(c, hostLbl).FontSize(11).Color(rp.muted).Shrink(0)
				})
			}
			// User & PPID compact badges
			userLbl := m.RemoteProcessUser + ": " + processText(process.User)
			ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Items(ui.Center).Shrink(0).
				Draw(func(d *ui.DrawContext) { d.Canvas.RoundedBorder(d.Rect, 6, 1, rp.border, rp.recessed) }).Children(func() {
				ui.Text(c, userLbl).FontSize(11).Color(rp.muted).Shrink(0)
			})
			ppidLbl := "PPID " + processInteger(process.ParentPID)
			ui.Row(c).Height(22).PadSides(0, 8, 0, 8).Radius(6).Items(ui.Center).Shrink(0).
				Draw(func(d *ui.DrawContext) { d.Canvas.RoundedBorder(d.Rect, 6, 1, rp.border, rp.recessed) }).Children(func() {
				ui.Text(c, ppidLbl).FontSize(11).Color(rp.muted).Shrink(0)
			})
			ui.Spacer(c)
		})

		// Row 2: 4 Monitor-style metric cards (CPU, Memory + RSS, Virtual, Elapsed + CollectedAt)
		cpuVal := processPercent(process.CPU)
		memVal := processPercent(process.Memory)
		rssSub := ""
		if process.ResidentBytes > 0 {
			rssSub = m.RemoteProcessResidentMemory + " " + processBytes(process.ResidentBytes)
		}
		vszVal := processBytes(process.VirtualBytes)
		elapsedVal := processText(process.Elapsed)
		collectedSub := ""
		if !collectedAt.IsZero() {
			collectedSub = m.RemoteProcessCollectedAt + " " + processCollectedAt(collectedAt)
		}
		ui.Row(c).Height(70).FillWidth().Shrink(0).Gap(8).Children(func() {
			ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
				subCol := gfx.Color{}
				if process.CPU >= 10 {
					subCol = rp.amber
				}
				paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessCPU, cpuVal, "", subCol)
			})
			ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
				paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessMemory, memVal, rssSub, rp.blue)
			})
			ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
				paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessVirtualMemory, vszVal, "", gfx.Color{})
			})
			ui.Slot(c).Grow(1).Basis(0).FillHeight().Draw(func(d *ui.DrawContext) {
				paintRemoteMetricCard(d.Canvas, d.Rect, rp, m.RemoteProcessElapsed, elapsedVal, collectedSub, rp.faint)
			})
		})

		// Row 3: Recessed pill tab bar + quick copy command button
		activeTab := state.remoteProcessDetailTab()
		ui.Row(c).Height(32).FillWidth().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Height(32).PadSides(2, 3, 2, 3).Radius(8).Items(ui.Center).Gap(2).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, rp.shell)
				}).Children(func() {
				for _, tabID := range remoteProcessDetailTabIDs {
					active := activeTab == tabID
					lbl := state.remoteProcessDetailTabLabel(tabID)
					countText := ""
					if tabID == hitRemoteProcessDetailsEnv && details.environmentLoaded {
						countText = fmt.Sprintf("%d", len(details.environment))
					}
					btn := ui.ButtonBase(c, lbl).Height(26).PadX(10).Gap(5).Radius(6).Ghost().Shrink(0).
						HitWith(tabID, lbl, gfx.HitOptions{Role: gfx.RoleTab, Selected: active})
					if active {
						btn = btn.Draw(func(d *ui.DrawContext) {
							d.Canvas.RoundedBorder(d.Rect, 6, 1, rp.border, rp.card)
						})
					}
					btn.Children(func() {
						fg, weight := rp.muted, gfx.WeightRegular
						if active {
							fg, weight = rp.text, gfx.WeightSemibold
						}
						ui.Text(c, lbl).FontSize(12).Weight(weight).Color(fg).Shrink(0)
						if countText != "" {
							ui.Text(c, countText).FontSize(11).Color(rp.faint).Shrink(0)
						}
					})
					if btn.Clicked() || c.Canvas().Clicked(tabID) {
						state.selectRemoteProcessDetailTab(tabID)
					}
				}
			})
			ui.Spacer(c)
			if activeTab != hitRemoteProcessDetailsEnv && details.commandValue != "" {
				copyLbl := "Copy Command"
				if state.isRemoteChinese() {
					copyLbl = "复制命令"
				}
				if ui.Button(c, copyLbl).Icon(lucideIcons[iconCopy]).Outline().Small().Shrink(0).Clicked() {
					cmd := details.commandValue
					c.After(func() { state.copyRemoteProcessValue(cmd) })
				}
			}
		})

		// Row 4: Rounded card container for selectable Command / Environment text
		ui.Column(c).Grow(1).Basis(0).FillWidth().Radius(8).Background(rp.recessed).PadSides(6, 8, 6, 8).Gap(0).Children(func() {
			if activeTab != hitRemoteProcessDetailsEnv {
				if details.commandStatus != "" {
					color := rp.muted
					if details.commandFailed {
						color = rp.red
					}
					ui.Text(c, details.commandStatus).Height(28).LineHeight(28).Shrink(0).FontSize(11.5).Color(color).Ellipsis()
				}
				state.declareRemoteDetail(c, &details.text, remoteDetailSpec{
					textID: hitRemoteProcessDetailsText, textIDLabel: m.RemoteProcessDetailsTitle,
					scrollbarID: hitRemoteProcessDetailsScroll, scrollbarLabel: m.RemoteProcessDetailsTitle,
					source: remoteDetailSource(processText(details.commandValue)), width: width - 28,
				})
			} else {
				empty := ""
				if len(details.environment) == 0 {
					empty = m.RemoteProcessEnvironmentEmpty
				}
				notice, tone := state.remoteDetailNotice(details.loading, details.failed, details.status, empty)
				spec := remoteDetailSpec{
					textID: hitRemoteProcessDetailsText, textIDLabel: m.RemoteProcessEnvironment,
					scrollbarID: hitRemoteProcessDetailsScroll, scrollbarLabel: m.RemoteProcessEnvironment,
					notice: notice, noticeTone: tone, width: width - 28,
				}
				if notice == "" {
					spec.columns, spec.header, spec.rows = remoteEnvironmentTable(details.environment,
						[2]string{m.RemoteProcessEnvironmentName, m.RemoteProcessEnvironmentValue})
				}
				state.declareRemoteDetail(c, &details.text, spec)
			}
			ui.Slot(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(d *ui.DrawContext) {
				d.Canvas.RoundedBorder(d.Rect, 8, 1, rp.border, gfx.Color{})
			})
		})
	})
}

func (state *State) remoteProcessEnvironmentWheel(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	details := &state.remote.processDetails
	if !details.open {
		return gfx.EventResult{}, false
	}
	return state.remoteDetailWheel(event, &details.text, hitRemoteProcessDetailsText, hitRemoteProcessDetailsScroll)
}
