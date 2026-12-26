package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"motty/internal/i18n"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (state *State) remoteText(en, zh, ru string) string {
	if state.language == i18n.TraditionalChinese {
		return zh
	}
	return state.noteText(en, zh, ru)
}

// remoteVisualColors holds the semantic accent & surface tokens used to render
// the Containers and Processes windows with custom Viva canvas craft matching
// the Monitor panel's visual polish.
type remoteVisualColors struct {
	dark        bool
	blue        gfx.Color
	blueSoft    gfx.Color
	blueBorder  gfx.Color
	green       gfx.Color
	greenSoft   gfx.Color
	amber       gfx.Color
	amberSoft   gfx.Color
	amberBorder gfx.Color
	red         gfx.Color
	redSoft     gfx.Color
	purple      gfx.Color
	purpleSoft  gfx.Color
	card        gfx.Color
	shell       gfx.Color
	recessed    gfx.Color
	rowHover    gfx.Color
	groupBg     gfx.Color
	border      gfx.Color
	text        gfx.Color
	muted       gfx.Color
	faint       gfx.Color
	onPrimary   gfx.Color
}

func remoteAlpha(c gfx.Color, a float32) gfx.Color {
	c.Alpha = a
	return c
}

func remoteBlend(base, tint gfx.Color, ratio float32) gfx.Color {
	inv := 1 - ratio
	return gfx.Color{
		Red:   base.Red*inv + tint.Red*ratio,
		Green: base.Green*inv + tint.Green*ratio,
		Blue:  base.Blue*inv + tint.Blue*ratio,
		Alpha: base.Alpha,
	}
}

func (state *State) remoteColors() remoteVisualColors {
	pal := state.pal
	surfaceAlpha := func(color gfx.Color) gfx.Color {
		color.Alpha = pal.workspace.Alpha
		return color
	}
	if pal.dark {
		blue := gfx.RGB(88, 166, 255)
		purple := gfx.RGB(192, 132, 252)
		return remoteVisualColors{
			dark:        true,
			blue:        blue,
			blueSoft:    remoteBlend(pal.workspace, blue, 0.14),
			blueBorder:  remoteBlend(pal.workspace, blue, 0.50),
			green:       pal.success,
			greenSoft:   remoteBlend(pal.workspace, pal.success, 0.15),
			amber:       pal.warning,
			amberSoft:   remoteBlend(pal.workspace, pal.warning, 0.16),
			amberBorder: remoteBlend(pal.workspace, pal.warning, 0.52),
			red:         pal.danger,
			redSoft:     remoteBlend(pal.workspace, pal.danger, 0.16),
			purple:      purple,
			purpleSoft:  remoteBlend(pal.workspace, purple, 0.16),
			card:        pal.surface,
			shell:       pal.shell,
			recessed:    pal.workspace,
			rowHover:    pal.surfaceSoft,
			groupBg:     surfaceAlpha(gfx.RGB(26, 31, 40)),
			border:      pal.line,
			text:        pal.text,
			muted:       pal.muted,
			faint:       pal.faint,
			onPrimary:   gfx.RGB(255, 255, 255),
		}
	}
	blue := gfx.RGB(37, 99, 235)
	purple := gfx.RGB(137, 44, 160)
	return remoteVisualColors{
		dark:        false,
		blue:        blue,
		blueSoft:    remoteBlend(pal.workspace, blue, 0.11),
		blueBorder:  remoteBlend(pal.workspace, blue, 0.45),
		green:       pal.success,
		greenSoft:   remoteBlend(pal.workspace, pal.success, 0.14),
		amber:       pal.warning,
		amberSoft:   remoteBlend(pal.workspace, pal.warning, 0.16),
		amberBorder: remoteBlend(pal.workspace, pal.warning, 0.48),
		red:         pal.danger,
		redSoft:     remoteBlend(pal.workspace, pal.danger, 0.13),
		purple:      purple,
		purpleSoft:  remoteBlend(pal.workspace, purple, 0.12),
		card:        pal.surface,
		shell:       pal.shell,
		recessed:    pal.workspace,
		rowHover:    pal.surfaceSoft,
		groupBg:     surfaceAlpha(gfx.RGB(236, 238, 243)),
		border:      pal.line,
		text:        pal.text,
		muted:       pal.muted,
		faint:       pal.faint,
		onPrimary:   gfx.RGB(255, 255, 255),
	}
}

const (
	remoteRowHeightNormal  = float32(38)
	remoteRowHeightGroup   = float32(34)
	remoteHeaderHeightRich = float32(34)
)

// remoteTableActionsWidth returns the fixed trailing column width reserved for
// inline row quick-action buttons on each tab.
func remoteTableActionsWidth(tab remoteTab) float32 {
	switch tab {
	case remoteContainers:
		return 222
	case remoteCompose:
		return 168
	case remoteImages:
		return 124
	case remoteProcesses:
		return 98
	case remoteVolumes:
		return 52
	case remoteNetworks:
		// A resource row shows one icon, but an expanded row shows four: the
		// strip is sized for the widest row so the members' icons never spill
		// into the data columns.
		return 124
	}
	return 0
}

// paintRemotePill draws a rounded pill badge with an optional 6px circular dot
// and returns the rendered pill width.
func paintRemotePill(
	canvas *gfx.Canvas,
	x, y, height float32,
	label string,
	style gfx.TextStyle,
	fill, border, dotColor gfx.Color,
	showDot bool,
	maxWidth float32,
) float32 {
	if label == "" || maxWidth <= 12 {
		return 0
	}
	padX := float32(7)
	dotSpace := float32(0)
	if showDot {
		dotSpace = 11
	}
	availText := max(maxWidth-padX*2-dotSpace, 0)
	if availText <= 0 {
		return 0
	}
	fitted := canvas.FitLine(label, style.Size, style.Weight, availText)
	if style.Mono {
		tw := canvas.TextWidthStyle(label, style)
		if tw > availText && len(label) > 3 {
			fitted = canvas.FitLine(label, style.Size, style.Weight, availText)
		} else {
			fitted = label
		}
	}
	textW := canvas.TextWidthStyle(fitted, style)
	pillW := min(padX*2+dotSpace+textW, maxWidth)
	rect := gfx.Rect{X: x, Y: y, Width: pillW, Height: height}
	rad := height / 2
	if border.Alpha > 0 {
		paintRoundedBorder(canvas, rect, rad, 1, border, fill)
	} else {
		canvas.Rounded(rect, rad, fill)
	}
	cursorX := x + padX
	if showDot {
		dotSize := float32(6)
		canvas.Rounded(gfx.Rect{
			X:      cursorX,
			Y:      y + (height-dotSize)/2,
			Width:  dotSize,
			Height: dotSize,
		}, dotSize/2, dotColor)
		cursorX += dotSpace
	}
	canvas.Label(fitted, gfx.Rect{X: cursorX, Y: y, Width: max(pillW-(cursorX-x)-padX+2, 0), Height: height}, style)
	return pillW
}

// remoteStateColors is the fill, foreground and dot a state reads as: green
// while it runs, amber while it is paused or partly running, muted otherwise.
func remoteStateColors(rp remoteVisualColors, state string) (fill, fg, dot gfx.Color) {
	switch state {
	case "running", "all":
		return rp.greenSoft, rp.green, rp.green
	case "paused", "partial", "restarting":
		return rp.amberSoft, rp.amber, rp.amber
	}
	return rp.card, rp.muted, rp.muted
}

// paintRemoteStatusPill draws the prototype's glowing-dot status pill for a
// container or Compose group state.
func paintRemoteStatusPill(canvas *gfx.Canvas, cell gfx.Rect, rp remoteVisualColors, state, label string) {
	fill, fg, dot := remoteStateColors(rp, state)
	pillH := float32(22)
	y := cell.Y + (cell.Height-pillH)/2
	style := gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg}
	paintRemotePill(canvas, cell.X+8, y, pillH, label, style, fill, gfx.Color{}, dot, true, max(cell.Width-14, 0))
}

// paintRemoteHealthPill draws the container's Docker health check as a badge:
// green healthy, red unhealthy, amber starting, and a muted grey for a container
// that defines no health check.
func paintRemoteHealthPill(canvas *gfx.Canvas, cell gfx.Rect, rp remoteVisualColors, health, label string) {
	var fill, fg, dot gfx.Color
	switch health {
	case "healthy":
		fill, fg, dot = rp.greenSoft, rp.green, rp.green
	case "unhealthy":
		fill, fg, dot = rp.redSoft, rp.red, rp.red
	case "starting":
		fill, fg, dot = rp.amberSoft, rp.amber, rp.amber
	default:
		fill, fg, dot = rp.card, rp.muted, rp.muted
	}
	pillH := float32(20)
	y := cell.Y + (cell.Height-pillH)/2
	style := gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg}
	paintRemotePill(canvas, cell.X+8, y, pillH, label, style, fill, gfx.Color{}, dot, true, max(cell.Width-14, 0))
}

// paintRemoteTreeBranch draws crisp hairline tree connectors matching the
// prototype's .tree-branch vertical & horizontal lines.
func paintRemoteTreeBranch(canvas *gfx.Canvas, cell gfx.Rect, rp remoteVisualColors, isLast bool) {
	lineX := cell.X + 12
	midY := cell.Y + cell.Height/2
	lineH := cell.Height
	if isLast {
		lineH = cell.Height/2 + 1
	}
	canvas.Fill(gfx.Rect{X: lineX, Y: cell.Y, Width: 1, Height: lineH}, rp.border)
	canvas.Fill(gfx.Rect{X: lineX, Y: midY, Width: 12, Height: 1}, rp.border)
}

// paintRemotePortPills draws compact monospace port badges (stripping leading
// 0.0.0.0: or [::]:) or falls back to a muted short ID / dash.
// paintRemotePortPills draws as many of a container's ports as the cell holds
// and returns how many it had to leave behind: a row whose ports all fit shows
// them all, and the caller decides what the ones beyond it offer.
func paintRemotePortPills(canvas *gfx.Canvas, cell gfx.Rect, rp remoteVisualColors, ports, fallbackID string) int {
	pad := float32(8)
	avail := cell.Width - pad*2
	if avail <= 10 {
		return 0
	}
	if strings.TrimSpace(ports) == "" {
		txt := fallbackID
		if len(txt) > 12 {
			txt = txt[:12]
		}
		if txt == "" {
			txt = "—"
		}
		style := gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true}
		canvas.Label(canvas.FitLine(txt, style.Size, style.Weight, avail),
			gfx.Rect{X: cell.X + pad, Y: cell.Y, Width: avail, Height: cell.Height}, style)
		return 0
	}
	pillH := float32(20)
	y := cell.Y + (cell.Height-pillH)/2
	x := cell.X + pad
	right := cell.X + cell.Width - pad
	style := gfx.TextStyle{Size: 11, Color: rp.blue, Mono: true}

	// Pre-parse all parts so we know the total count before painting anything.
	// A port published on every address is one pill for IPv4 and IPv6; one
	// bound to a single address, such as 127.0.0.1 alone, keeps its address.
	parts := remoteContainerPortList(ports)

	// First pass: try to fit badges without reserving space for "+N".
	// This lets rows where all ports fit display them all without truncation.
	const overflowBadgeWidth = float32(30) // enough for "+99"
	const gap = float32(4)
	const pillPadX = float32(7)
	const minRem = float32(44)

	// measurePill estimates the pill width for a given label (mirrors paintRemotePill logic).
	measurePill := func(label string, s gfx.TextStyle) float32 {
		tw := canvas.TextWidthStyle(label, s)
		return pillPadX*2 + tw
	}

	// Count how many parts fit into effectiveRight starting at x.
	countFit := func(effectiveRight float32) int {
		cx := x
		count := 0
		for _, part := range parts {
			rem := effectiveRight - cx
			if rem < minRem {
				break
			}
			w := measurePill(part, style)
			if w > rem {
				w = rem
			}
			cx += w + gap
			count++
		}
		return count
	}

	// Try without reserving overflow badge space.
	drawn := countFit(right)
	extra := len(parts) - drawn

	// If not all fit, reserve space for "+N" and recount.
	if extra > 0 {
		drawn = countFit(right - overflowBadgeWidth - gap)
		extra = len(parts) - drawn
	}

	// Single actual paint pass.
	effectiveRight := right
	if extra > 0 {
		effectiveRight = right - overflowBadgeWidth - gap
	}
	cx := x
	for i, part := range parts {
		if i >= drawn {
			break
		}
		rem := effectiveRight - cx
		w := paintRemotePill(canvas, cx, y, pillH, part, style, rp.card, rp.border, gfx.Color{}, false, rem)
		if w <= 0 {
			break
		}
		cx += w + gap
	}
	if extra > 0 {
		tag := "+" + strconv.Itoa(extra)
		paintRemotePill(canvas, cx, y, pillH, tag, gfx.TextStyle{Size: 11, Color: rp.muted, Mono: true},
			rp.card, rp.border, gfx.Color{}, false, right-cx)
	}
	return extra
}

// paintRemoteMetricCard draws a Monitor-style rounded metric summary card used
// in Container Details Overview and Disk Usage & Prune dialogs.
func paintRemoteMetricCard(
	canvas *gfx.Canvas,
	bounds gfx.Rect,
	rp remoteVisualColors,
	label, value, sub string,
	subColor gfx.Color,
) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	paintRoundedBorder(canvas, bounds, 8, 1, rp.border, rp.recessed)
	padX := float32(12)
	innerW := max(bounds.Width-padX*2, 0)
	canvas.Label(canvas.FitLine(label, 11.5, gfx.WeightRegular, innerW),
		gfx.Rect{X: bounds.X + padX, Y: bounds.Y + 9, Width: innerW, Height: 16},
		gfx.TextStyle{Size: 11.5, Color: rp.muted})
	valY := bounds.Y + 28
	valH := float32(22)
	valStyle := gfx.TextStyle{Size: 14.5, Weight: gfx.WeightSemibold, Color: rp.text, Mono: true}
	canvas.Label(canvas.FitLine(value, valStyle.Size, valStyle.Weight, innerW),
		gfx.Rect{X: bounds.X + padX, Y: valY, Width: innerW, Height: valH}, valStyle)
	if sub != "" {
		if subColor.Alpha == 0 {
			subColor = rp.muted
		}
		canvas.Label(canvas.FitLine(sub, 11, gfx.WeightMedium, innerW),
			gfx.Rect{X: bounds.X + padX, Y: bounds.Y + bounds.Height - 22, Width: innerW, Height: 16},
			gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: subColor})
	}
}

// paintRemoteRowCells draws every data column of table row rowIdx on a single
// gfx.Canvas pass.
func (state *State) paintRemoteRowCells(d *ui.DrawContext, rowIdx int) {
	view := &state.remote
	if rowIdx < 0 || rowIdx >= len(view.rows) {
		return
	}
	record := &view.rows[rowIdx]
	rp := state.remoteColors()
	canvas := d.Canvas
	bounds := d.Rect
	tab := view.paintTab
	pad := float32(8)
	x, remaining := bounds.X, bounds.Width

	// Group header row inside Containers tab spans across the leading columns
	// cleanly with layers icon, bold project name, and running/total pill.
	if record.kind == remoteRowGroupHeader {
		canvas.Clip(bounds)
		iconRect := gfx.Rect{X: x + 4, Y: bounds.Y + (bounds.Height-14)/2, Width: 14, Height: 14}
		canvas.DrawIcon(lucideIcons[iconListTree], iconRect, rp.blue)
		nameStyle := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightSemibold, Color: rp.text}
		nameX := iconRect.X + iconRect.Width + 6
		nameW := min(canvas.TextWidthStyle(record.cells[0], nameStyle), max(bounds.Width-180, 40))
		canvas.Label(canvas.FitLine(record.cells[0], nameStyle.Size, nameStyle.Weight, nameW),
			gfx.Rect{X: nameX, Y: bounds.Y, Width: nameW, Height: bounds.Height}, nameStyle)
		badgeX := nameX + nameW + 10
		if badgeX+40 < bounds.X+bounds.Width {
			paintRemoteStatusPill(canvas, gfx.Rect{X: badgeX - 8, Y: bounds.Y, Width: bounds.X + bounds.Width - badgeX + 8, Height: bounds.Height},
				rp, record.state, record.cells[1])
		}
		canvas.Unclip()
		return
	}

	// A container under a resource is read as one line: its facts are laid out
	// in order of importance rather than in the resource's own columns.
	if record.kind == remoteRowContainerChild {
		state.paintRemoteContainerChild(canvas, bounds, rp, record)
		return
	}
	for col := 0; col < view.tableCount; col++ {
		spec := view.tableColumns[col]
		width := spec.Width
		if col == 0 && record.kind.groupRow() && width > 22 {
			width -= 22
		}
		if width <= 0 {
			width = max(remaining, 0)
		}
		cell := gfx.Rect{X: x, Y: bounds.Y, Width: width, Height: bounds.Height}
		canvas.Clip(cell)
		state.paintRemoteSingleCell(canvas, cell, rp, tab, record, col, spec.Alignment, pad)
		canvas.Unclip()
		x += width
		remaining -= width
	}
}

func (state *State) paintRemoteSingleCell(
	canvas *gfx.Canvas,
	cell gfx.Rect,
	rp remoteVisualColors,
	tab remoteTab,
	record *remoteRow,
	col int,
	align components.TableAlignment,
	pad float32,
) {
	textVal := record.cells[col]
	m := state.messages.Tools

	switch tab {
	case remoteContainers:
		switch col {
		case 0: // Name + inline short ID (with tree branch if grouped child)
			cursorX := cell.X + pad
			if record.kind == remoteRowComposeChild {
				paintRemoteTreeBranch(canvas, cell, rp, record.isLastChild)
				cursorX = cell.X + 28
			}
			avail := max(cell.X+cell.Width-cursorX-pad, 0)
			nameStyle := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}
			idStyle := gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true}
			idW := float32(0)
			if record.shortID != "" && avail > 110 {
				idW = canvas.TextWidthStyle(record.shortID, idStyle) + 8
			}
			nameMax := max(avail-idW, 20)
			fittedName := canvas.FitLine(textVal, nameStyle.Size, nameStyle.Weight, nameMax)
			nameW := canvas.TextWidthStyle(fittedName, nameStyle)
			canvas.Label(fittedName, gfx.Rect{X: cursorX, Y: cell.Y, Width: nameW, Height: cell.Height}, nameStyle)
			if idW > 0 && cursorX+nameW+8 < cell.X+cell.Width-pad {
				canvas.Label(record.shortID, gfx.Rect{
					X: cursorX + nameW + 8, Y: cell.Y,
					Width: cell.X + cell.Width - (cursorX + nameW + 8) - pad, Height: cell.Height,
				}, idStyle)
			}
			return
		case 1: // Image (muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
			return
		case 2: // CPU % (mono, amber when high)
			fg := rp.text
			weight := gfx.WeightRegular
			if record.state != "running" || textVal == "—" {
				fg = rp.faint
			} else if record.cpuPercent >= 50 {
				fg, weight = rp.amber, gfx.WeightSemibold
			}
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Weight: weight, Color: fg, Mono: true}, align, pad)
			return
		case 3: // Memory (mono muted)
			fg := rp.muted
			if textVal == "—" {
				fg = rp.faint
			}
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: fg, Mono: true}, align, pad)
			return
		case 4: // State -> glowing status pill!
			paintRemoteStatusPill(canvas, cell, rp, record.state, state.remoteStatusLabel(record.state, textVal))
			return
		case 5: // Ports pills, the host network, or the short ID
			if strings.TrimSpace(record.ports) == "" && remoteHostNetwork(record.networks) {
				pad := float32(8)
				pillH := float32(20)
				paintRemotePill(canvas, cell.X+pad, cell.Y+(cell.Height-pillH)/2, pillH, m.RemoteContainerHostNetwork,
					gfx.TextStyle{Size: 11, Color: rp.amber}, rp.amberSoft, rp.border, gfx.Color{}, false, cell.Width-2*pad)
				return
			}
			paintRemotePortPills(canvas, cell, rp, record.ports, record.shortID)
			return
		case 6: // Network throughput (mono, right)
			fg := rp.text
			if textVal == "—" {
				fg = rp.faint
			}
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: fg, Mono: true}, align, pad)
			return
		case 7: // Health pill
			paintRemoteHealthPill(canvas, cell, rp, record.health, textVal)
			return
		case 8: // Human Status (muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
			return
		}

	case remoteCompose:
		if record.kind == remoteRowComposeProject {
			switch col {
			case 0: // Layers icon + bold project name + member count pill
				cursorX := cell.X + 4
				canvas.DrawIcon(lucideIcons[iconListTree], gfx.Rect{
					X: cursorX, Y: cell.Y + (cell.Height-14)/2, Width: 14, Height: 14,
				}, rp.blue)
				cursorX += 20
				nameStyle := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightSemibold, Color: rp.text}
				avail := max(cell.X+cell.Width-cursorX-pad, 0)
				fitted := canvas.FitLine(textVal, nameStyle.Size, nameStyle.Weight, avail)
				nw := canvas.TextWidthStyle(fitted, nameStyle)
				canvas.Label(fitted, gfx.Rect{X: cursorX, Y: cell.Y, Width: nw, Height: cell.Height}, nameStyle)
				return
			case 1: // Status summary pill
				pillText := textVal
				if record.memberCount > 0 {
					pillText = state.groupUsageLabel(record)
				}
				paintRemoteStatusPill(canvas, cell, rp, record.state, pillText)
				return
			case 2: // Config files (mono muted)
				paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true}, align, pad)
				return
			}
		} else if record.kind == remoteRowComposeChild {
			switch col {
			case 0: // Tree connector + blue service badge + container name + short ID
				paintRemoteTreeBranch(canvas, cell, rp, record.isLastChild)
				cursorX := cell.X + 28
				right := cell.X + cell.Width - pad
				if record.service != "" && right-cursorX > 70 {
					pw := paintRemotePill(canvas, cursorX, cell.Y+(cell.Height-20)/2, 20, record.service,
						gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.blue, Mono: true},
						rp.blueSoft, gfx.Color{}, gfx.Color{}, false, min(right-cursorX-40, 110))
					if pw > 0 {
						cursorX += pw + 7
					}
				}
				nameStyle := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}
				avail := max(right-cursorX, 0)
				fitted := canvas.FitLine(textVal, nameStyle.Size, nameStyle.Weight, avail)
				nw := canvas.TextWidthStyle(fitted, nameStyle)
				canvas.Label(fitted, gfx.Rect{X: cursorX, Y: cell.Y, Width: nw, Height: cell.Height}, nameStyle)
				if record.shortID != "" && cursorX+nw+60 < right {
					canvas.Label(record.shortID, gfx.Rect{
						X: cursorX + nw + 8, Y: cell.Y, Width: right - (cursorX + nw + 8), Height: cell.Height,
					}, gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true})
				}
				return
			case 1: // Child status pill + usage summary
				pillLabel := state.remoteStatusLabel(record.state, record.state)
				pillH := float32(22)
				y := cell.Y + (cell.Height-pillH)/2
				var fill, fg, dot gfx.Color
				switch record.state {
				case "running":
					fill, fg, dot = rp.greenSoft, rp.green, rp.green
				case "paused":
					fill, fg, dot = rp.amberSoft, rp.amber, rp.amber
				default:
					fill, fg, dot = rp.card, rp.muted, rp.muted
				}
				pw := paintRemotePill(canvas, cell.X+pad, y, pillH, pillLabel,
					gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg},
					fill, gfx.Color{}, dot, true, max(cell.Width-pad*2, 0))
				if record.state == "running" && cell.Width-pad*2-pw > 60 {
					// Append compact CPU/Mem metrics after the pill when available.
					if idx := strings.Index(textVal, "· "); idx >= 0 {
						metric := strings.TrimSpace(textVal[idx+len("· "):])
						metricX := cell.X + pad + pw + 8
						canvas.Label(canvas.FitLine(metric, 11.5, gfx.WeightRegular, max(cell.X+cell.Width-metricX-pad, 0)),
							gfx.Rect{X: metricX, Y: cell.Y, Width: max(cell.X+cell.Width-metricX-pad, 0), Height: cell.Height},
							gfx.TextStyle{Size: 11.5, Color: rp.muted, Mono: true})
					}
				}
				return
			case 2: // Child image
				paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
				return
			}
		}

	case remoteImages:
		switch col {
		case 0: // Repository:Tag or the dangling badge; the usage column carries the count
			style := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}
			if record.dangling {
				style.Color = rp.amber
				style.Mono = true
			}
			avail := max(cell.Width-pad*2, 20)
			fitted := canvas.FitLine(textVal, style.Size, style.Weight, avail)
			nw := canvas.TextWidthStyle(fitted, style)
			canvas.Label(fitted, gfx.Rect{X: cell.X + pad, Y: cell.Y, Width: nw, Height: cell.Height}, style)
			if !record.dangling {
				return
			}
			badgeX := cell.X + pad + nw + 8
			if badgeX+48 < cell.X+cell.Width-pad {
				paintRemotePill(canvas, badgeX, cell.Y+(cell.Height-20)/2, 20, m.RemoteFilterDangling,
					gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.amber},
					rp.amberSoft, gfx.Color{}, gfx.Color{}, false, cell.X+cell.Width-pad-badgeX)
			}
			return
		case 1: // Image ID (mono muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted, Mono: true}, align, pad)
			return
		case 2: // Size (mono)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.text, Mono: true}, align, pad)
			return
		case 3: // Created (muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
			return
		case 4: // Usage: one status pill with a dot and how many containers use it
			label, tone := m.RemoteUnused, "stopped"
			if record.inUse {
				label, tone = m.RemoteColInUse, "running"
			}
			if record.memberCount > 0 {
				label = fmt.Sprintf("%s (%d)", label, record.memberCount)
			}
			paintRemoteStatusPill(canvas, cell, rp, tone, label)
			return
		}

	case remoteVolumes:
		switch col {
		case 0:
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}, align, pad)
			return
		case 3:
			// Which containers use the volume: a pill, or the lookup's state.
			label, fill, fg := m.RemoteUnused, rp.card, rp.muted
			if record.usageUnknown {
				label, fill, fg = textVal, rp.amberSoft, rp.amber
			} else if record.inUse && textVal != "" {
				label, fill, fg = textVal, rp.greenSoft, rp.green
			}
			paintRemotePill(canvas, cell.X+pad, cell.Y+(cell.Height-20)/2, 20, label,
				gfx.TextStyle{Size: 11.5, Weight: gfx.WeightMedium, Color: fg},
				fill, gfx.Color{}, gfx.Color{}, false, max(cell.Width-pad*2, 0))
			return
		default:
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
			return
		}

	case remoteNetworks:
		switch col {
		case 0: // Name; the usage column carries how many containers use it
			style := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}
			avail := max(cell.Width-pad*2, 20)
			canvas.Label(canvas.FitLine(textVal, style.Size, style.Weight, avail),
				gfx.Rect{X: cell.X + pad, Y: cell.Y, Width: avail, Height: cell.Height}, style)
			return
		case 1: // Subnet
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted, Mono: true}, align, pad)
			return
		case 2: // Usage: the members' running summary, or the unused badge
			paintRemoteStatusPill(canvas, cell, rp, record.state, state.groupUsageLabel(record))
			return
		default: // ID (mono), driver and scope
			mono := col == 3
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted, Mono: mono}, align, pad)
			return
		}

	case remoteProcesses:
		switch col {
		case 0: // PID (mono)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.text, Mono: true}, align, pad)
			return
		case 1: // User (muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted}, align, pad)
			return
		case 2: // CPU % (amber bold when >= 10%)
			fg, weight := rp.text, gfx.WeightRegular
			if record.cpuPercent >= 10 {
				fg, weight = rp.amber, gfx.WeightSemibold
			}
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Weight: weight, Color: fg, Mono: true}, align, pad)
			return
		case 3, 4, 5: // Mem %, Elapsed, Ports (mono muted)
			paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12, Color: rp.muted, Mono: true}, align, pad)
			return
		case 6: // Container/Host scope pill + monospace command
			cursorX := cell.X + pad
			right := cell.X + cell.Width - pad
			if state.remote.hasContainerEngine && right-cursorX > 110 {
				if record.containerName != "" {
					pw := paintRemotePill(canvas, cursorX, cell.Y+(cell.Height-20)/2, 20, record.containerName,
						gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.blue},
						rp.blueSoft, gfx.Color{}, rp.blue, true, min(right-cursorX-60, 140))
					if pw > 0 {
						cursorX += pw + 8
					}
				} else {
					hostLbl := state.remoteText("Host", "宿主机", "Хост")
					pw := paintRemotePill(canvas, cursorX, cell.Y+(cell.Height-20)/2, 20, hostLbl,
						gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.muted},
						rp.card, gfx.Color{}, gfx.Color{}, false, 72)
					if pw > 0 {
						cursorX += pw + 8
					}
				}
			}
			avail := max(right-cursorX, 0)
			style := gfx.TextStyle{Size: 12, Color: rp.text, Mono: true}
			canvas.Label(canvas.FitLine(textVal, style.Size, style.Weight, avail),
				gfx.Rect{X: cursorX, Y: cell.Y, Width: avail, Height: cell.Height}, style)
			return
		}
	}

	paintRemoteCellText(canvas, cell, textVal, gfx.TextStyle{Size: 12.5, Color: rp.text}, align, pad)
}

// paintRemoteContainerChild draws one container that uses a resource on a
// single line: service badge, name, short ID, state, then the facts that
// resource is about (addresses for a network, ports and image for both).
func (state *State) paintRemoteContainerChild(canvas *gfx.Canvas, bounds gfx.Rect, rp remoteVisualColors, record *remoteRow) {
	m := state.messages.Tools
	canvas.Clip(bounds)
	defer canvas.Unclip()
	paintRemoteTreeBranch(canvas, bounds, rp, record.isLastChild)
	nameStyle := gfx.TextStyle{Size: 12.5, Weight: gfx.WeightMedium, Color: rp.text}
	idStyle := gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true}
	addressStyle := gfx.TextStyle{Size: 12, Color: rp.muted, Mono: true}
	macStyle := gfx.TextStyle{Size: 11, Color: rp.faint, Mono: true}
	imageStyle := gfx.TextStyle{Size: 11.5, Color: rp.muted}
	cursor := bounds.X + 28
	// The trailing quick-action strip is drawn over the row, so the member's
	// facts must stop before it rather than run under the icons.
	right := bounds.X + bounds.Width - 8 - remoteTableActionsWidth(state.remote.paintTab)
	if right <= cursor {
		return
	}
	if record.service != "" && right-cursor > 140 {
		pw := paintRemotePill(canvas, cursor, bounds.Y+(bounds.Height-20)/2, 20, record.service,
			gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: rp.blue, Mono: true},
			rp.blueSoft, gfx.Color{}, gfx.Color{}, false, min(right-cursor-80, 110))
		if pw > 0 {
			cursor += pw + 7
		}
	}
	name := canvas.FitLine(record.cells[0], nameStyle.Size, nameStyle.Weight, max(right-cursor-40, 24))
	nameW := canvas.TextWidthStyle(name, nameStyle)
	canvas.Label(name, gfx.Rect{X: cursor, Y: bounds.Y, Width: nameW, Height: bounds.Height}, nameStyle)
	cursor += nameW + 8
	if record.shortID != "" && right-cursor > 60 {
		w := min(canvas.TextWidthStyle(record.shortID, idStyle), right-cursor-40)
		canvas.Label(record.shortID, gfx.Rect{X: cursor, Y: bounds.Y, Width: w, Height: bounds.Height}, idStyle)
		cursor += w + 10
	}
	if record.listed && record.state != "" && right-cursor > 80 {
		fill, fg, dot := remoteStateColors(rp, record.state)
		pw := paintRemotePill(canvas, cursor, bounds.Y+(bounds.Height-20)/2, 20,
			state.remoteStatusLabel(record.state, record.state),
			gfx.TextStyle{Size: 11, Weight: gfx.WeightMedium, Color: fg},
			fill, gfx.Color{}, dot, true, min(right-cursor-40, 96))
		if pw > 0 {
			cursor += pw + 10
		}
	}
	switch state.remote.paintTab {
	case remoteImages:
		// The image names the row itself; the container's own facts follow.
	default:
		address := record.ipv4
		if record.ipv6 != "" {
			if address != "" {
				address += " · "
			}
			address += record.ipv6
		}
		if address != "" && right-cursor > 100 {
			w := min(canvas.TextWidthStyle(address, addressStyle), right-cursor-70)
			canvas.Label(canvas.FitLine(address, addressStyle.Size, addressStyle.Weight, w),
				gfx.Rect{X: cursor, Y: bounds.Y, Width: w, Height: bounds.Height}, addressStyle)
			cursor += w + 10
		}
		if record.mac != "" && right-cursor > 120 {
			w := min(canvas.TextWidthStyle(record.mac, macStyle), right-cursor-70)
			canvas.Label(canvas.FitLine(record.mac, macStyle.Size, macStyle.Weight, w),
				gfx.Rect{X: cursor, Y: bounds.Y, Width: w, Height: bounds.Height}, macStyle)
			cursor += w + 10
		}
	}
	if !record.listed {
		// The engine keeps the endpoint after its container is gone, or the
		// container listing failed: say so instead of leaving the line blank.
		w := max(right-cursor, 0)
		canvas.Label(canvas.FitLine(m.RemoteNetworkMemberUnlisted, 11.5, gfx.WeightRegular, w),
			gfx.Rect{X: cursor, Y: bounds.Y, Width: w, Height: bounds.Height},
			gfx.TextStyle{Size: 11.5, Color: rp.muted})
		return
	}
	// The image is pinned to the right edge; the ports take what is between.
	imageW := float32(0)
	if record.cells[4] != "" && right-cursor > 200 {
		imageW = min(canvas.TextWidthStyle(record.cells[4], imageStyle), 220)
	}
	if record.ports != "" && right-cursor > 110 {
		portWidth := min(right-cursor-imageW-12, 210)
		if portWidth > 60 {
			hidden := paintRemotePortPills(canvas,
				gfx.Rect{X: cursor, Y: bounds.Y, Width: portWidth, Height: bounds.Height},
				rp, record.ports, record.shortID)
			if hidden > 0 {
				// The pills left behind are only a count; pointing at the member
				// lists every port and the networks it is on, as the container
				// tab's port column does.
				canvas.HoverHint(0, bounds, state.remoteContainerPortsTip(record))
			}
		}
	}
	if imageW > 0 {
		canvas.Label(canvas.FitLine(record.cells[4], imageStyle.Size, imageStyle.Weight, imageW),
			gfx.Rect{X: right - imageW, Y: bounds.Y, Width: imageW, Height: bounds.Height}, imageStyle)
	}
}

func paintRemoteCellText(canvas *gfx.Canvas, cell gfx.Rect, value string, style gfx.TextStyle, align components.TableAlignment, pad float32) {
	avail := max(cell.Width-pad*2, 0)
	if avail <= 0 || value == "" {
		return
	}
	fitted := canvas.FitLine(value, style.Size, style.Weight, avail)
	rect := gfx.Rect{X: cell.X + pad, Y: cell.Y, Width: avail, Height: cell.Height}
	switch align {
	case components.TableAlignRight:
		canvas.LabelAligned(fitted, rect, style, gfx.AlignEnd)
	case components.TableAlignCenter:
		canvas.LabelCenter(fitted, rect, style)
	default:
		canvas.Label(fitted, rect, style)
	}
}

// Keep the full action and warning in the confirmation panel. The two-column
// chooser has room for only a short title beside the risk badge.
func (state *State) pruneCardText(opt pruneOptionCard) (string, string) {
	m := &state.messages.Tools
	switch opt.target {
	case remotetools.PruneDanglingImages:
		return m.RemoteCardDangling, m.RemoteCardDanglingHint
	case remotetools.PruneStoppedContainers:
		return m.RemoteCardStopped, m.RemoteCardStoppedHint
	case remotetools.PruneUnusedNetworks:
		return m.RemoteCardNetworks, m.RemoteCardNetworksHint
	case remotetools.PruneBuildCache:
		return m.RemoteBuildCache, m.RemoteCardCacheHint
	case remotetools.PruneUnusedImages:
		return m.RemoteCardImages, m.RemoteCardImagesHint
	case remotetools.PruneUnusedVolumes:
		return m.RemoteCardVolumes, m.RemoteCardVolumesHint
	}
	return opt.label, opt.desc
}

// Localize only known categories. Keep unknown engine output verbatim.
func (state *State) diskUsageLabel(label string) string {
	m := &state.messages.Tools
	switch label {
	case "Images":
		return m.RemoteTabImages
	case "Containers":
		return m.RemoteTabContainers
	case "Local Volumes":
		return m.RemoteLocalVolumes
	case "Build Cache":
		return m.RemoteBuildCache
	}
	return label
}

func (state *State) remoteStatusLabel(rawState, fallback string) string {
	m := state.messages.Tools
	if state.language == i18n.Russian {
		// Filter names are plural; a badge describes a single container.
		if label := remoteContainerStateText(rawState, m); label != rawState {
			return label
		}
	}
	switch rawState {
	case "running":
		return m.RemoteFilterRunning
	case "paused":
		return state.remoteText("Paused", "已暂停", "Приостановлен")
	case "exited", "dead", "created":
		return m.RemoteFilterStopped
	}
	if fallback != "" {
		return fallback
	}
	return rawState
}

// =============================================================================
// 1:1 Prototype Titlebar, Primary Tab Bar, Secondary Filter Bar & Footer Bar
// =============================================================================

func (w *remoteToolsWindow) remoteTitlebarMeta(rp remoteVisualColors) (iconGlyph gfx.Icon, iconColor gfx.Color, badgeText string, badgeBg, badgeFg gfx.Color) {
	iconGlyph = lucideIcons[iconDocker]
	iconColor = rp.blue
	badgeBg, badgeFg = rp.card, rp.muted
	if w.mode == remoteModeProcesses {
		iconGlyph = lucideIcons[iconProcess]
		iconColor = rp.green
		if sys := commandSystem(&w.session).String(); sys != "" {
			badgeText = strings.ToUpper(sys[:1]) + sys[1:]
		}
		return
	}
	if w.ui.remote.runtimeKnown {
		switch w.ui.remote.runtime {
		case remotetools.RuntimePodman:
			iconGlyph = lucideIcons[iconPodman]
			iconColor = rp.purple
			badgeText = "Podman"
			badgeBg, badgeFg = rp.purpleSoft, rp.purple
		case remotetools.RuntimeContainerd, remotetools.RuntimeContainerdK8s, remotetools.RuntimeContainerdCRI:
			iconGlyph = lucideIcons[iconContainerd]
			iconColor = rp.green
			badgeText = "containerd"
			badgeBg, badgeFg = rp.greenSoft, rp.green
		case remotetools.RuntimeCRIO:
			iconGlyph = lucideIcons[iconContainerd]
			iconColor = rp.amber
			badgeText = "CRI-O"
			badgeBg, badgeFg = rp.amberSoft, rp.amber
		default:
			badgeText = "Docker"
			badgeBg, badgeFg = rp.blueSoft, rp.blue
		}
	}
	return
}

func (w *remoteToolsWindow) declarePrototypeTitlebar() {
	rp := w.ui.remoteColors()
	pal := w.ui.pal
	leading, trailing := ui.TitlebarInsets()
	iconGlyph, iconColor, badgeText, badgeBg, badgeFg := w.remoteTitlebarMeta(rp)
	canDock := w.owner != nil && !w.owner.terminalOnly

	hoveredChip := canDock && ui.Canvas().Hovered() == hitRemoteToolsDetachedChip
	chipBg := gfx.Color{}
	if hoveredChip {
		chipBg = pal.tabHover
	}

	ui.Row().Height(standaloneTitlebarHeight-1).Shrink(0).Background(rp.shell).
		PadSides(0, trailing+8, 0, leading+10).
		Items(ui.Center).Gap(8).Children(func() {
		chip := ui.Row().Height(24).Shrink(0).PadSides(0, 8, 0, 6).Gap(6).
			Items(ui.Center).Radius(radius.item).Background(chipBg)
		if canDock {
			chip.HitWith(hitRemoteToolsDetachedChip, w.windowTitle(), gfx.HitOptions{
				Role:      gfx.RoleButton,
				SkipFocus: true,
				Hint:      w.ui.messages.ModuleWindows.DragChipHint,
			})
		} else {
			chip.MovesWindow()
		}
		chip.Children(func() {
			ui.Icon(iconGlyph).Size(15, 15).Color(iconColor).Shrink(0)
			ui.Text(w.windowTitle()).FontSize(13).Weight(gfx.WeightSemibold).Color(rp.text).Shrink(0)
		})
		ui.Row().Grow(1).Shrink(1).MinWidth(0).FillHeight().Items(ui.Center).Gap(8).MovesWindow().Children(func() {
			if sub := w.subtitle(); sub != "" {
				ui.Text("· " + sub).FontSize(12).Color(rp.muted).Ellipsis().Shrink(1)
			}
			if badgeText != "" {
				ui.Row().Height(20).PadSides(0, 7, 0, 7).Radius(5).Background(badgeBg).Items(ui.Center).Shrink(0).Children(func() {
					ui.Text(badgeText).FontSize(11).Weight(gfx.WeightMedium).Color(badgeFg).Shrink(0)
				})
			}
			ui.Spacer()
		})
		// The pin is offered regardless of canDock: it does not depend on docking,
		// and this titlebar only renders in the standalone window. Its state is
		// read from the window itself, so a host that cannot keep the level, such
		// as the headless host, leaves the button showing the granted (unpinned)
		// state instead of the requested one.
		pinIcon, pinHint := icons.Pin, w.ui.messages.ModuleWindows.Pin
		if pinnedContentWindow(w.window) {
			pinIcon, pinHint = icons.PinOff, w.ui.messages.ModuleWindows.Unpin
		}
		pin := ui.Button(pinHint).Icon(pinIcon).IconOnly().Ghost().
			Size(24, 24).Shrink(0).Hit(hitRemoteToolsTitlebarPin, pinHint).
			Tooltip(pinHint)
		if pin.Clicked() {
			ui.After(func() { toggleContentWindowPinned(w.window) })
		}
		if canDock {
			dockHint := w.ui.messages.ModuleWindows.DockBack
			btn := ui.Button(dockHint).Icon(icons.PanelsTopLeft).IconOnly().Ghost().
				Size(24, 24).Shrink(0).Hit(hitRemoteToolsTitlebarDock, dockHint).
				Tooltip(dockHint)
			if btn.Clicked() {
				owner := w.owner
				ui.After(func() { owner.dockRemoteToolToPanel(w, nil) })
			}
		}
	})
	ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
}

func (state *State) remoteTabItemCount(tab remoteTab) (int, bool) {
	view := &state.remote
	if view.tab == tab {
		if view.collectedAt.IsZero() && len(view.containers) == 0 && len(view.composeGroups) == 0 && len(view.resources) == 0 && len(view.procs) == 0 {
			return 0, false
		}
		switch tab {
		case remoteContainers:
			return len(view.containers), true
		case remoteCompose:
			if len(view.composeGroups) > 0 {
				return len(view.composeGroups), true
			}
			return len(view.compose), true
		case remoteImages, remoteVolumes, remoteNetworks:
			return len(view.resources), true
		case remoteProcesses:
			return len(view.procs), true
		}
	}
	cache := &view.tabCache[tab]
	if !cache.attempted {
		return 0, false
	}
	switch tab {
	case remoteContainers:
		return len(cache.containers), true
	case remoteCompose:
		if len(cache.composeGroups) > 0 {
			return len(cache.composeGroups), true
		}
		return len(cache.compose), true
	case remoteImages, remoteVolumes, remoteNetworks:
		return len(cache.resources), true
	case remoteProcesses:
		return len(cache.procs), true
	}
	return 0, false
}

func (state *State) remoteCachedDanglingCount() int {
	view := &state.remote
	if view.tab == remoteImages {
		return state.danglingImageCount()
	}
	count := 0
	for _, r := range view.tabCache[remoteImages].resources {
		if r.Dangling {
			count++
		}
	}
	return count
}

func (w *remoteToolsWindow) declarePrototypePrimaryToolbar() remoteTab {
	view := &w.ui.remote
	rp := w.ui.remoteColors()
	m := w.ui.messages.Tools
	tab := view.tab
	dangling := w.ui.remoteCachedDanglingCount()
	// Wrap the two groups by their measured widths, including counts, the
	// selected Docker context and the localized auto-refresh label.
	ui.Flow().Gap(10).LineGap(8).Items(ui.Center).Shrink(0).FillWidth().Background(rp.recessed).
		PadSides(8, 16, 8, 16).Children(func() {
		if w.mode == remoteModeProcesses {
			w.declareProcessScopeStrip(rp)
		} else {
			w.declareContainerTabStrip(rp, dangling)
		}
		ui.Flow().Grow(1).Gap(6).Items(ui.Center).Justify(ui.End).Children(func() {
			if w.mode == remoteModeContainers && len(view.dockerContexts) > 1 {
				activeCtx := w.ui.activeDockerContext()
				ctxTip := fmt.Sprintf(m.RemoteDockerContextFmt, activeCtx)
				ctxBtn := ui.ButtonBase(ctxTip).Height(30).PadX(9).Gap(5).Radius(7).Outline().Shrink(0).
					Disabled(view.loading).Tooltip(ctxTip).Hit(hitRemoteDockerContext, ctxTip)
				ctxBtn.Children(func() {
					ui.Icon(lucideIcons[iconHosts]).Size(13, 13).Color(rp.muted).Shrink(0)
					ui.Text(activeCtx).FontSize(12).Weight(gfx.WeightMedium).Color(rp.text).Shrink(0)
					ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(rp.muted).Shrink(0)
				})
				if ctxBtn.Clicked() {
					view.dockerContextMenuOpen = !view.dockerContextMenuOpen
				}
				ui.Menu(ctxBtn, &view.dockerContextMenuOpen, w.ui.declareRemoteDockerContextMenu)
			}
			if w.mode == remoteModeContainers && !w.ui.remoteCRI() {
				diskDisabled := view.noDocker && view.collectedAt.IsZero()
				diskBtn := ui.ButtonBase(m.RemoteDiskUsage).Height(30).PadX(10).Gap(6).Radius(7).Outline().Shrink(0).
					Disabled(diskDisabled).Tooltip(m.RemoteDiskUsage).Hit(hitRemoteDiskUsage, m.RemoteDiskUsage)
				diskBtn.Children(func() {
					ui.Icon(lucideIcons[iconHardDrive]).Size(14, 14).Color(rp.green).Shrink(0)
					ui.Text(m.RemoteDiskUsage).FontSize(12).Weight(gfx.WeightMedium).Color(rp.text).Shrink(0)
					if dangling > 0 {
						ui.Slot().Size(7, 7).Radius(3.5).Background(rp.amber).Shrink(0)
					}
				})
				if diskBtn.Clicked() || ui.Canvas().Clicked(hitRemoteDiskUsage) {
					ui.After(func() { w.act(hitRemoteDiskUsage) })
				}
			}
			w.declareRefreshControls()
			w.declarePrototypeSudo(rp)
		})
	}

	if inline {
		ui.Row().Shrink(0).FillWidth().Background(w.owner.interfaceGroundPassthrough(rp.recessed)).
			PadSides(8, 16, 8, 16).Items(ui.Center).Gap(10).Children(func() {
			if w.mode == remoteModeProcesses {
				w.declareProcessScopeStrip(rp)
			} else {
				w.declareContainerTabStrip(rp, dangling)
			}
			declareControls()
		})
	} else {
		ui.Column().Shrink(0).FillWidth().Background(w.owner.interfaceGroundPassthrough(rp.recessed)).
			PadSides(8, 16, 8, 16).Gap(8).Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Children(func() {
				if w.mode == remoteModeProcesses {
					w.declareProcessScopeStrip(rp)
				} else {
					w.declareContainerTabStrip(rp, dangling)
				}
				ui.Spacer()
			})
			declareControls()
		})
	}
	ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
	return tab
}

func (w *remoteToolsWindow) declareContainerTabStrip(rp remoteVisualColors, dangling int) {
	view := &w.ui.remote
	ui.Row().Height(34).PadSides(2, 3, 2, 3).Radius(9).Items(ui.Center).Gap(2).Shrink(1).
		Draw(func(d *ui.DrawContext) {
			paintRoundedBorder(d.Canvas, d.Rect, 9, 1, rp.border, rp.shell)
		}).Children(func() {
		for _, candidate := range w.ui.containerTabs() {
			active := view.tab == candidate
			label := w.ui.remoteTabLabel(candidate)
			count, hasCount := w.ui.remoteTabItemCount(candidate)
			tabID := hitRemoteTabChoice.At(int(candidate))
			btn := ui.ButtonBase(label).Height(30).PadX(10).Gap(5).Radius(6).Ghost().Shrink(0).
				HitWith(tabID, label, gfx.HitOptions{Role: gfx.RoleRadio, Checked: active})
			if active {
				btn = btn.Draw(func(d *ui.DrawContext) {
					paintRoundedBorder(d.Canvas, d.Rect, 6, 1, rp.border, rp.card)
				})
			}
			btn.Children(func() {
				fg := rp.muted
				weight := gfx.WeightRegular
				if active {
					fg, weight = rp.text, gfx.WeightSemibold
				}
				ui.Text(label).FontSize(12).Weight(weight).Color(fg).Shrink(0)
				if hasCount {
					ui.Text(strconv.Itoa(count)).FontSize(11).Color(rp.faint).Shrink(0)
				}
				if candidate == remoteImages && dangling > 0 {
					warnTxt := fmt.Sprintf(w.ui.remoteText("%d dangling", "%d 悬空", "Без тегов: %d"), dangling)
					ui.Row().Height(18).PadSides(0, 6, 0, 6).Radius(9).Background(rp.amberSoft).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(warnTxt).FontSize(10.5).Weight(gfx.WeightMedium).Color(rp.amber).Shrink(0)
					})
				}
			})
			if btn.Clicked() || ui.Canvas().Clicked(tabID) {
				if w.ui.remote.tab != candidate {
					w.ui.remote.tab = candidate
					w.ui.applyRemoteTab()
				}
			}
		}
	})
}

func (w *remoteToolsWindow) declareProcessScopeStrip(rp remoteVisualColors) {
	view := &w.ui.remote
	if !view.hasContainerEngine {
		ui.Row().Height(32).Items(ui.Center).Gap(8).Children(func() {
			ui.Text(w.ui.messages.Tools.RemoteProcessesTitle).FontSize(13).Weight(gfx.WeightSemibold).Color(rp.text)
			if len(view.procs) > 0 {
				ui.Row().Height(20).PadSides(0, 7, 0, 7).Radius(10).Background(rp.card).Items(ui.Center).Children(func() {
					ui.Text(strconv.Itoa(len(view.procs))).FontSize(11).Color(rp.muted)
				})
			}
		})
		return
	}
	total := len(view.procs)
	hostCount, containerCount := 0, 0
	for _, p := range view.procs {
		if p.ContainerName != "" {
			containerCount++
		} else {
			hostCount++
		}
	}
	counts := [3]int{total, hostCount, containerCount}
	ui.Row().Height(34).PadSides(3, 4, 3, 4).Radius(8).Items(ui.Center).Gap(2).Shrink(1).
		Draw(func(d *ui.DrawContext) {
			paintRoundedBorder(d.Canvas, d.Rect, 8, 1, rp.border, rp.shell)
		}).Children(func() {
		for idx, scope := range remoteProcessScopeChoices {
			active := view.processScope == scope
			label := fmt.Sprintf("%s (%d)", w.ui.remoteProcessScopeLabel(scope), counts[idx])
			btn := ui.ButtonBase(label).Height(26).PadX(10).Radius(6).Ghost().Shrink(0)
			fg := rp.muted
			weight := gfx.WeightRegular
			if active {
				weight = gfx.WeightSemibold
				if scope == processScopeContainer {
					fg = rp.blue
					btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 6, rp.blueSoft) })
				} else {
					fg = rp.text
					btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 6, rp.card) })
				}
			}
			btn.Children(func() {
				ui.Text(label).FontSize(12).Weight(weight).Color(fg).Shrink(0)
			})
			if btn.Clicked() {
				next := scope
				ui.After(func() {
					view.processScope = next
					view.resetScroll = true
					w.ui.rebuildRemoteRows()
				})
			}
		}
	})
}

func (w *remoteToolsWindow) declarePrototypeSudo(rp remoteVisualColors) {
	session := &w.session
	if commandSystem(session) == sshconn.SystemWindows || session.isLocal() {
		return
	}
	label := w.ui.messages.SudoCommandsEnable
	active := session.sudoCommands
	if active {
		label = w.ui.messages.SudoCommandsDisable
	}
	btn := ui.ButtonBase(label).Height(32).PadX(9).Gap(5).Radius(7).Ghost().Shrink(0).
		Tooltip(label).Hit(w.ui.remoteSudoID(), label)
	if active {
		btn = btn.Draw(func(d *ui.DrawContext) {
			paintRoundedBorder(d.Canvas, d.Rect, 7, 1, rp.amberBorder, rp.amberSoft)
		})
	} else {
		btn = btn.Outline()
	}
	btn.Children(func() {
		iconColor := rp.muted
		if active {
			iconColor = rp.amber
		}
		ui.Icon(lucideIcons[iconLock]).Size(14, 14).Color(iconColor).Shrink(0)
		if active {
			ui.Text("Sudo").FontSize(11.5).Weight(gfx.WeightSemibold).Color(rp.amber).Shrink(0)
		}
	})
	if btn.Clicked() {
		ui.After(func() { w.act(hitRemoteSudo) })
	}
}

func (state *State) remoteSearchPlaceholder(tab remoteTab) string {
	m := state.messages.Tools
	switch tab {
	case remoteContainers:
		return state.remoteText(m.RemoteSearchPlaceholder, "搜索容器名、镜像、端口、Compose 项目", "Контейнер, образ, порт, проект Compose")
	case remoteCompose:
		return state.remoteText(m.RemoteSearchPlaceholder, "搜索 Compose 项目名、服务名、配置文件路径", "Проект Compose, сервис, путь к файлу")
	case remoteImages:
		return state.remoteText(m.RemoteSearchPlaceholder, "搜索镜像仓库、标签、ID", "Репозиторий, тег или ID образа")
	case remoteVolumes, remoteNetworks:
		return state.remoteText(m.RemoteSearchPlaceholder, "搜索名称、ID、网段或驱动", "Имя, ID, подсеть или драйвер")
	case remoteProcesses:
		return state.remoteText(m.RemoteSearchPlaceholder, "搜索 PID、用户、命令行或所属容器", "PID, пользователь, команда, контейнер")
	}
	return m.RemoteSearchPlaceholder
}

// declarePrototypeSecondaryBar renders the single sleek secondary toolbar strip
// combining compact search, live-counted filter pills, and right-aligned context
// actions (matching the prototype's secondary strip 1:1).
func (w *remoteToolsWindow) declarePrototypeSecondaryBar(tab remoteTab) {
	view := &w.ui.remote
	rp := w.ui.remoteColors()
	m := w.ui.messages.Tools
	search := &view.searches[tab]
	if !search.fieldBound {
		search.field.Bind(search.queryEditor())
		search.fieldBound = true
	}
	query := search.queryEditor().String()

	ui.Row().Height(46).Shrink(0).FillWidth().Background(w.owner.interfaceGroundPassthrough(rp.shell)).
		PadSides(0, 16, 0, 16).Items(ui.Center).Gap(10).Children(func() {
		// Compact search field (260-340px)
		field := ui.TextField(&search.field, m.RemoteSearch, w.ui.remoteSearchPlaceholder(tab), ui.WithID(w.ui.remoteSearchID())).
			Width(310).Height(30).Shrink(1).Icon(lucideIcons[iconSearch]).NavigationKeys()
		if query != "" {
			field = field.Action(lucideIcons[iconClose], m.RemoteSearchClear)
		}
		if field.Changed() {
			view.resetScroll = true
			w.ui.rebuildRemoteRows()
		}
		if field.ActionClicked() {
			w.ui.clearRemoteSearch()
		}

		// Context-aware middle filter pills & right actions
		switch tab {
		case remoteContainers:
			runningCount := 0
			for _, ct := range view.containers {
				if ct.Running() {
					runningCount++
				}
			}
			stoppedCount := len(view.containers) - runningCount
			counts := [3]int{len(view.containers), runningCount, stoppedCount}
			ui.Row().Height(30).PadSides(2, 3, 2, 3).Radius(7).Items(ui.Center).Gap(2).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					paintRoundedBorder(d.Canvas, d.Rect, 7, 1, rp.border, rp.recessed)
				}).Children(func() {
				for idx, f := range remoteContainerFilterChoices {
					active := view.containerFilter == f
					lbl := fmt.Sprintf("%s (%d)", w.ui.remoteContainerFilterLabel(f), counts[idx])
					btn := ui.ButtonBase(lbl).Height(24).PadX(8).Radius(5).Ghost().Shrink(0)
					fg, weight := rp.muted, gfx.WeightRegular
					if active {
						weight = gfx.WeightMedium
						if f == containerFilterRunning {
							fg = rp.green
							btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 5, rp.greenSoft) })
						} else {
							fg = rp.text
							btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 5, rp.card) })
						}
					}
					btn.Children(func() {
						ui.Text(lbl).FontSize(11.5).Weight(weight).Color(fg).Shrink(0)
					})
					if btn.Clicked() {
						next := f
						ui.After(func() {
							view.containerFilter = next
							view.resetScroll = true
							w.ui.rebuildRemoteRows()
						})
					}
				}
			})
			ui.Spacer()
			groupLabel := m.RemoteGroupByCompose
			if view.containerGroupMode {
				groupLabel = m.RemoteFlatList
			}
			grpBtn := ui.ButtonBase(groupLabel).Height(30).PadX(10).Gap(6).Radius(7).Ghost().Shrink(0)
			grpColor := rp.muted
			if view.containerGroupMode {
				grpColor = rp.blue
				grpBtn = grpBtn.Draw(func(d *ui.DrawContext) {
					paintRoundedBorder(d.Canvas, d.Rect, 7, 1, rp.blueBorder, rp.blueSoft)
				})
			} else {
				grpBtn = grpBtn.Outline()
			}
			grpBtn.Children(func() {
				ui.Icon(lucideIcons[iconListTree]).Size(13, 13).Color(grpColor).Shrink(0)
				ui.Text(groupLabel).FontSize(12).Weight(gfx.WeightMedium).Color(grpColor).Shrink(0)
			})
			if grpBtn.Clicked() {
				ui.After(func() {
					view.containerGroupMode = !view.containerGroupMode
					view.resetScroll = true
					w.ui.rebuildRemoteRows()
				})
			}

		case remoteCompose:
			ui.Spacer()
			if ui.Button(m.RemoteComposeExpandAll).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteComposeExpandAll).Hit(hitRemoteComposeExpandAll, m.RemoteComposeExpandAll).Clicked() {
				ui.After(func() { w.act(hitRemoteComposeExpandAll) })
			}
			if ui.Button(m.RemoteComposeCollapseAll).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteComposeCollapseAll).Hit(hitRemoteComposeCollapseAll, m.RemoteComposeCollapseAll).Clicked() {
				ui.After(func() { w.act(hitRemoteComposeCollapseAll) })
			}

		case remoteNetworks:
			ui.Spacer()
			if ui.Button(m.RemoteNetworkExpandAll).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteNetworkExpandAll).Hit(hitRemoteGroupExpandAll, m.RemoteNetworkExpandAll).Clicked() {
				ui.After(func() { w.act(hitRemoteGroupExpandAll) })
			}
			if ui.Button(m.RemoteNetworkCollapseAll).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteNetworkCollapseAll).Hit(hitRemoteGroupCollapseAll, m.RemoteNetworkCollapseAll).Clicked() {
				ui.After(func() { w.act(hitRemoteGroupCollapseAll) })
			}
			if ui.Button(m.RemoteCreate).Primary().Icon(lucideIcons[iconPlus]).Small().Shrink(0).
				Disabled(view.stale || view.collectedAt.IsZero() || view.actionPending(remoteCreatePendingKey(remoteNetworks))).Clicked() {
				ui.After(func() { w.act(hitRemoteCreate) })
			}

		case remoteImages:
			dangling := w.ui.danglingImageCount()
			counts := [2]int{len(view.resources), dangling}
			ui.Row().Height(30).PadSides(2, 3, 2, 3).Radius(7).Items(ui.Center).Gap(2).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					paintRoundedBorder(d.Canvas, d.Rect, 7, 1, rp.border, rp.recessed)
				}).Children(func() {
				for idx, f := range remoteImageFilterChoices {
					active := view.imageFilter == f
					lbl := fmt.Sprintf("%s (%d)", w.ui.remoteImageFilterLabel(f), counts[idx])
					btn := ui.ButtonBase(lbl).Height(24).PadX(8).Radius(5).Ghost().Shrink(0)
					fg, weight := rp.muted, gfx.WeightRegular
					if active {
						weight = gfx.WeightMedium
						if f == imageFilterDangling {
							fg = rp.amber
							btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 5, rp.amberSoft) })
						} else {
							fg = rp.text
							btn = btn.Draw(func(d *ui.DrawContext) { d.Canvas.Rounded(d.Rect, 5, rp.card) })
						}
					}
					btn.Children(func() {
						ui.Text(lbl).FontSize(11.5).Weight(weight).Color(fg).Shrink(0)
					})
					if btn.Clicked() {
						next := f
						ui.After(func() {
							view.imageFilter = next
							view.resetScroll = true
							w.ui.rebuildRemoteRows()
						})
					}
				}
			})
			ui.Spacer()
			if ui.Button(m.RemoteImageExpandAll).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteImageExpandAll).Hit(hitRemoteGroupExpandAll, m.RemoteImageExpandAll).Clicked() {
				ui.After(func() { w.act(hitRemoteGroupExpandAll) })
			}
			if ui.Button(m.RemoteImageCollapseAll).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Outline().Size(30, 30).Shrink(0).
				Tooltip(m.RemoteImageCollapseAll).Hit(hitRemoteGroupCollapseAll, m.RemoteImageCollapseAll).Clicked() {
				ui.After(func() { w.act(hitRemoteGroupCollapseAll) })
			}
			if ui.Button(m.RemotePull).Icon(lucideIcons[iconDownload]).Small().Shrink(0).
				Disabled(view.stale || view.collectedAt.IsZero() || view.actionPending(remotePullPendingKey)).Clicked() {
				ui.After(func() { w.act(hitRemotePull) })
			}

		case remoteVolumes:
			ui.Spacer()
			if ui.Button(m.RemoteCreate).Primary().Icon(lucideIcons[iconPlus]).Small().Shrink(0).
				Disabled(view.stale || view.collectedAt.IsZero() || view.actionPending(remoteCreatePendingKey(remoteVolumes))).Clicked() {
				ui.After(func() { w.act(hitRemoteCreate) })
			}

		case remoteProcesses:
			ui.Spacer()
			if view.searchSummary != "" {
				ui.Text(view.searchSummary).FontSize(11.5).Color(rp.muted).Ellipsis().Shrink(1).
					HitWith(w.ui.remoteSearchScopeID(), view.searchSummary, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: view.searchSummary})
			}
		}
	})
	ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
}

// declareRemoteRowQuickActions renders the trailing compact inline icon/pill
// buttons for a single row so common actions are 1 click away (1:1 prototype).
func (state *State) declareRemoteRowQuickActions(record *remoteRow, height float32, tab remoteTab, act func(gfx.ID)) {
	width := remoteTableActionsWidth(tab)
	if width <= 0 || act == nil {
		return
	}
	view := &state.remote
	rp := state.remoteColors()
	m := state.messages.Tools
	disabled := view.stale || view.collectedAt.IsZero()
	rowPending := state.remoteRowActionPending(record, tab)
	rowDisabled := disabled || rowPending

	runOnRow := func(id gfx.ID) {
		key := record.key
		ui.After(func() {
			state.remote.selected = key
			act(id)
		})
	}
	iconCustomAct := func(label string, glyph gfx.Icon, tint gfx.Color, dis bool, onClick func()) {
		btn := ui.ButtonBase(label).Size(24, 24).Radius(5).Ghost().Shrink(0).Disabled(dis).Tooltip(label)
		btn.Children(func() {
			col := tint
			if dis {
				col.Alpha *= 0.4
			}
			ui.Icon(glyph).Size(13, 13).Color(col).Shrink(0)
		})
		if btn.Clicked() {
			onClick()
		}
	}
	iconAct := func(label string, glyph gfx.Icon, tint gfx.Color, id gfx.ID, dis bool) {
		iconCustomAct(label, glyph, tint, dis, func() { runOnRow(id) })
	}
	shellDisabled := rowDisabled || !state.remoteShellSupported()

	ui.Row().Width(width).Height(height).Shrink(0).PadSides(0, 10, 0, 4).
		Justify(ui.End).Items(ui.Center).Gap(3).Children(func() {
		if record.kind == remoteRowGroupHeader {
			projName := record.parentKey
			iconCustomAct(m.RemoteComposeViewConfig, lucideIcons[iconCodeXml], rp.muted, false, func() {
				ui.After(func() { state.openRemoteComposeConfigByName(projName) })
			})
			return
		}
		if record.kind == remoteRowContainerChild {
			// A member row is a container, whatever resource it is listed
			// under, so it offers the container's actions. Four icons fit the
			// trailing strip; stop and restart stay in the footer and the
			// context menu.
			if record.state == "running" {
				iconAct(m.RemoteEnterShell, lucideIcons[iconTerminal], rp.blue, hitRemoteShell, shellDisabled)
			} else {
				iconAct(m.RemoteStart, lucideIcons[iconPlay], rp.green, hitRemoteStart, rowDisabled)
			}
			iconAct(m.RemoteLogs, lucideIcons[iconFile], rp.muted, hitRemoteLogs, rowDisabled)
			key := record.key
			iconCustomAct(m.RemoteContainerDetails, lucideIcons[iconInfo], rp.muted, false, func() {
				ui.After(func() {
					state.remote.selected = key
					if ct, ok := state.selectedContainer(); ok {
						state.openRemoteContainerDetails(ct)
					}
				})
			})
			iconAct(m.RemoteRemove, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled)
			return
		}

		switch tab {
		case remoteContainers:
			cid := record.containerID
			switch record.state {
			case "running":
				iconAct(m.RemoteRestart, lucideIcons[iconRefresh], rp.muted, hitRemoteRestart, rowDisabled)
				iconAct(m.RemoteStop, lucideIcons[iconStop], rp.muted, hitRemoteStop, rowDisabled)
				if !state.remoteCRI() {
					iconAct(m.RemotePause, lucideIcons[iconPause], rp.muted, hitRemotePause, rowDisabled)
				}
				iconAct(m.RemoteEnterShell, lucideIcons[iconTerminal], rp.blue, hitRemoteShell, shellDisabled)
			case "paused":
				if !state.remoteCRI() {
					iconAct(m.RemoteUnpause, lucideIcons[iconPlay], rp.green, hitRemoteUnpause, rowDisabled)
				}
				iconAct(m.RemoteStop, lucideIcons[iconStop], rp.muted, hitRemoteStop, rowDisabled)
			default:
				iconAct(m.RemoteStart, lucideIcons[iconPlay], rp.green, hitRemoteStart, rowDisabled)
			}
			iconAct(m.RemoteLogs, lucideIcons[iconFile], rp.muted, hitRemoteLogs, rowDisabled)
			iconCustomAct(m.RemoteContainerProcesses, lucideIcons[iconProcess], rp.muted, false, func() {
				ui.After(func() {
					state.remote.selected = cid
					if ct, ok := state.selectedContainer(); ok {
						state.openRemoteContainerDetailsOnTab(ct, hitRemoteContainerDetailsProcesses)
					}
				})
			})
			iconCustomAct(m.RemoteContainerDetails, lucideIcons[iconInfo], rp.muted, false, func() {
				ui.After(func() {
					state.remote.selected = cid
					if ct, ok := state.selectedContainer(); ok {
						state.openRemoteContainerDetails(ct)
					}
				})
			})
			iconAct(m.RemoteRemove, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled)

		case remoteCompose:
			if record.kind == remoteRowComposeProject {
				iconAct(m.RemoteComposeViewConfig, lucideIcons[iconCodeXml], rp.muted, hitRemoteComposeViewConfig, strings.TrimSpace(record.cells[2]) == "")
				iconAct(m.RemoteStart, lucideIcons[iconPlay], rp.green, hitRemoteStart, rowDisabled)
				iconAct(m.RemoteRestart, lucideIcons[iconRefresh], rp.muted, hitRemoteRestart, rowDisabled)
				iconAct(m.RemoteStop, lucideIcons[iconStop], rp.muted, hitRemoteStop, rowDisabled)
				iconAct(m.RemoteDown, lucideIcons[iconTrash], rp.red, hitRemoteDown, rowDisabled)
			} else if record.kind == remoteRowComposeChild {
				if record.state == "running" {
					iconAct(m.RemoteRestart, lucideIcons[iconRefresh], rp.muted, hitRemoteRestart, rowDisabled)
					iconAct(m.RemoteStop, lucideIcons[iconStop], rp.muted, hitRemoteStop, rowDisabled)
					iconAct(m.RemoteEnterShell, lucideIcons[iconTerminal], rp.blue, hitRemoteShell, shellDisabled)
				} else {
					iconAct(m.RemoteStart, lucideIcons[iconPlay], rp.green, hitRemoteStart, rowDisabled)
				}
				iconAct(m.RemoteLogs, lucideIcons[iconFile], rp.muted, hitRemoteLogs, rowDisabled)
				key := record.key
				iconCustomAct(m.RemoteContainerDetails, lucideIcons[iconInfo], rp.muted, false, func() {
					ui.After(func() {
						state.remote.selected = key
						if ct, ok := state.selectedContainer(); ok {
							state.openRemoteContainerDetails(ct)
						}
					})
				})
				iconAct(m.RemoteRemove, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled)
			}

		case remoteImages:
			if !state.remoteCRI() {
				iconAct(m.RemoteImageHistory, lucideIcons[iconHistory], rp.muted, hitRemoteImageHistory, false)
				iconAct(m.RemoteImageTag, lucideIcons[iconTags], rp.muted, hitRemoteImageTag, rowDisabled)
				iconAct(m.RemoteExport, lucideIcons[iconFileDown], rp.muted, hitRemoteExport, rowDisabled)
			}
			removeLabel := m.RemoteRemove
			if record.inUse {
				removeLabel = m.RemoteImageInUseRemove
			}
			iconAct(removeLabel, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled || record.inUse)

		case remoteVolumes:
			removeLabel := m.RemoteRemove
			if record.inUse {
				removeLabel = m.RemoteVolumeInUseRemove
			} else if record.usageUnknown {
				removeLabel = m.RemoteVolumeUsageUnknown
			}
			iconAct(removeLabel, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled || record.inUse || record.usageUnknown)

		case remoteNetworks:
			iconAct(m.RemoteRemove, lucideIcons[iconTrash], rp.red, hitRemoteRemove, rowDisabled)

		case remoteProcesses:
			procBlocked := rowDisabled || !record.selectable
			key := record.key
			iconCustomAct(m.RemoteProcessDetails, lucideIcons[iconInfo], rp.muted, false, func() {
				ui.After(func() {
					state.remote.selected = key
					if proc, ok := state.remoteProcessByKey(key); ok {
						state.openRemoteProcessDetails(proc)
					}
				})
			})
			iconAct(m.RemoteTerminate, lucideIcons[iconStop], rp.muted, hitRemoteTerminate, procBlocked)
			iconAct(m.RemoteForceKill, lucideIcons[iconTrash], rp.red, hitRemoteKill, procBlocked)
		}
	})
}

// declarePrototypeFooterBar renders either the highlighted blue Batch Action
// Bar (when >=1 row is checked) or the calm status & freshness footer bar.
func (w *remoteToolsWindow) declarePrototypeFooterBar(tab remoteTab) {
	view := &w.ui.remote
	rp := w.ui.remoteColors()
	m := w.ui.messages.Tools
	checked := w.ui.checkedCount()

	if checked > 0 {
		actions, count := w.ui.remoteToolActions()
		ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.blueBorder)
		ui.Flow().Gap(remoteToolsActionGap).Items(ui.Center).Shrink(0).FillWidth().Background(rp.blueSoft).
			PadSides(9, 16, 9, 16).Children(func() {
			// Primary solid pill: "已选 N 项"
			ui.Row().Height(24).PadSides(0, 10, 0, 10).Radius(12).Background(rp.blue).Items(ui.Center).Shrink(0).Children(func() {
				ui.Text(fmt.Sprintf(m.RemoteSelectedCountFmt, checked)).FontSize(11.5).Weight(gfx.WeightSemibold).Color(rp.onPrimary).Shrink(0)
			})
			if ui.Button(m.RemoteClearSelection).Ghost().Small().Shrink(0).Clicked() {
				ui.After(func() { w.act(hitRemoteClearSelection) })
			}
			ui.Spacer()
			// The selection count and clear button replace action 0.
			for i := 1; i < count; i++ {
				action := actions[i]
				btn := remoteToolsButton(ui.Button(action.Label).Small().Shrink(0), action.Variant)
				if action.Disabled {
					btn = btn.Disabled(true)
				}
				if btn.Clicked() {
					id := action.ID
					ui.After(func() { w.act(id) })
				}
			}
		})
		return
	}

	// Calm status bar (default state when nothing is checked)
	status := view.status
	missingDocker := view.noDocker && tab != remoteProcesses && view.collectedAt.IsZero()
	if view.loading && len(view.rows) == 0 && !missingDocker {
		status = ""
	}
	if missingDocker && !view.loading || w.ui.remoteStatusInPlaceholder(tab) {
		status = ""
	}
	if status == "" && !view.failed && !view.loading && len(view.rows) > 0 {
		if tab == remoteProcesses {
			status = w.ui.remoteText("Click a row to inspect details · Check rows to signal in batch (StartIdentity guarded)", "点击行可直接查看进程详情；勾选复选框可批量终止（StartIdentity 防 PID 复用保护）", "Нажмите на строку для просмотра. Отметьте процессы для отправки сигнала с проверкой StartIdentity.")
		} else {
			status = w.ui.remoteText("Double-click a row for details · Check rows for batch actions", "双击行可查看详情；勾选左侧复选框触发批量操作，悬停操作图标可查看提示", "Дважды нажмите на строку для просмотра. Отметьте строки для групповых действий.")
		}
	}
	statusColor := rp.muted
	if view.failed {
		statusColor = rp.red
	}
	rightText := view.snapshotStatus
	if rightText == "" {
		rightText = view.searchSummary
	} else if view.searchSummary != "" {
		rightText = view.searchSummary + "  " + rightText
	}

	ui.Slot().Height(1).FillWidth().Shrink(0).Background(rp.border)
	ui.Row().Height(36).Shrink(0).FillWidth().Background(w.owner.interfaceGroundPassthrough(rp.shell)).
		PadSides(0, 16, 0, 16).Items(ui.Center).Gap(12).Children(func() {
		ui.Text(status).FontSize(11.5).Color(statusColor).Ellipsis().Grow(1).Shrink(1)
		if rightText != "" {
			ui.Text(rightText).FontSize(11.5).Color(rp.faint).Shrink(0).
				HitWith(w.ui.remoteSnapshotStatusID(), rightText, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: view.searchSummary})
		}
	})
}

func (state *State) openRemoteComposeConfigByName(projectName string) {
	if projectName == "" {
		return
	}
	// Try matching in existing compose projects or groups first.
	for _, g := range state.remote.composeGroups {
		if g.Project.Name == projectName {
			state.remote.selected = projectName
			state.openRemoteComposeConfig()
			return
		}
	}
	for _, p := range state.remote.compose {
		if p.Name == projectName {
			state.remote.selected = projectName
			state.openRemoteComposeConfig()
			return
		}
	}
	// If opened from Containers tab where Compose cache isn't loaded yet, switch
	// to Compose tab and expand this project so the user can inspect it right away.
	state.ensureRemoteMaps()
	state.remote.composeExpanded[projectName] = true
	state.remote.tab = remoteCompose
	state.applyRemoteTab()
}
