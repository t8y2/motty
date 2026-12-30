package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hitCommandPin = tree.Sub(commandsHits, tree.Name("pinned"))

// Only the ordered record IDs are a preference. The command, name, group
// and execution policy always belong to the catalog.
type commandPins struct {
	ids                     []string
	indices                 []int
	positions               map[int]int
	visible                 []pinButton
	reserve, leading, total float32
	bounds                  gfx.Rect
	scroll                  *ui.ScrollState
	reveal                  string
	drag                    ui.DragState
	accept                  func(gfx.ID, gfx.ID) bool
	drop                    func(gfx.ID, gfx.ID)
}

type pinButton struct {
	index int
	width float32
}

func (p *commandPins) pinned(index int) bool {
	_, ok := p.positions[index]
	return ok
}

// Resolve indices once per catalog change. Two commands with identical
// names or bodies must never inherit each other's pin.
func (state *State) refreshCommandPins() {
	p := &state.commands.pins
	p.drag.Cancel()
	clear(p.positions)
	p.indices = p.indices[:0]
	if len(p.ids) == 0 {
		return
	}
	byID := make(map[string]int, len(p.ids))
	for _, id := range p.ids {
		if id != "" {
			byID[id] = -1
		}
	}
	for i := range state.snippets.list {
		e := &state.snippets.list[i]
		if _, ok := byID[e.recordID]; ok {
			byID[e.recordID] = i
		}
	}
	if p.positions == nil {
		p.positions = make(map[int]int, len(p.ids))
	}
	ids := p.ids[:0]
	for _, id := range p.ids {
		if i, ok := byID[id]; ok && i >= 0 {
			p.positions[i] = len(ids)
			ids = append(ids, id)
			p.indices = append(p.indices, i)
			delete(byID, id)
		}
	}
	p.ids = ids
}

func (state *State) toggleCommandPin(index int) {
	if index < 0 || index >= len(state.snippets.list) {
		return
	}
	p := &state.commands.pins
	entry := &state.snippets.list[index]
	if pos, ok := p.positions[index]; ok {
		p.ids = slices.Delete(p.ids, pos, pos+1)
	} else {
		if !entry.canCompose() || entry.recordID == "" {
			return
		}
		p.ids = append(p.ids, entry.recordID)
		p.reveal = entry.recordID
		state.commands.composer.open = true
		state.borderless.composer = state.borderlessActive()
	}
	state.refreshCommandPins()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.save()
}

func (state *State) visibleCommandPin(index int) bool {
	if !state.composerShown() || state.composerSession() == nil || !state.commands.pins.pinned(index) || index < 0 || index >= len(state.snippets.list) {
		return false
	}
	entry := &state.snippets.list[index]
	return entry.canCompose() && state.commandGroupVisible(entry.Group)
}

// The pin strip and bottom drawer share one row. A sidebar (or a hidden
// drawer) leaves the pins their own row just above the draft.
func (state *State) measureCommandPins(canvas *gfx.Canvas, size gfx.Size) {
	c := &state.commands
	p := &c.pins
	previous := p.reserve
	p.visible = p.visible[:0]
	p.reserve, p.leading, p.total = 0, 0, 0
	p.bounds = gfx.Rect{}
	p.scroll = nil
	if state.borderless.composer && !state.terminalPage() {
		p.reserve = previous // Keep only the background grid reservation, not the hits.
	} else if state.composerShown() && len(p.indices) > 0 && state.composerSession() != nil {
		state.layoutCommandPins(canvas, size)
	}
	if len(p.visible) == 0 {
		p.drag.Cancel()
	}
	if previous != p.reserve {
		state.fitTerminals()
		state.fitSFTP(size)
	}
}

func (state *State) layoutCommandPins(canvas *gfx.Canvas, size gfx.Size) {
	c := &state.commands
	p := &c.pins
	integrated := state.commandsShown() && c.placement == commandsPlacementBottom
	height := commandsBarHeight
	if integrated {
		height = state.commandsDrawerHeight()
	}
	if (size.Height-state.windowBarReserve()-height)*commandsMaxBarShare < composerMinHeight {
		return
	}
	visibility := state.commandVisibility()
	for _, index := range p.indices {
		entry := &state.snippets.list[index]
		if !entry.canCompose() || !visibility.visible(entry.Group) {
			continue
		}
		w := state.commandTagWidth(canvas, entry)
		if len(p.visible) > 0 {
			p.total += commandsTagGap
		}
		p.total += w
		p.visible = append(p.visible, pinButton{index, w})
	}
	if len(p.visible) == 0 {
		return
	}
	width := size.Width - state.verticalTabsReserve(size) - 2*composerInset
	if integrated {
		_, available := state.commandsStripContent(state.commandsBarRect())
		width = max(0, available/2-commandsSectionGapX)
		if len(p.visible) == len(state.snippets.list) {
			width = available
		}
		if width < composerPrompt+composerGap+commandsMinTagWidth {
			p.visible = p.visible[:0]
			return
		}
		// Keep a whole button next to the divider at the start of a
		// scrolling strip. Give the remaining space back to the drawer.
		used := float32(composerPrompt + composerGap)
		for n, button := range p.visible {
			next := used + button.width
			if n > 0 {
				next += commandsTagGap
			}
			if next > width {
				break
			}
			used = next
		}
		if used > composerPrompt+composerGap {
			width = used
		}
		p.leading = width + commandsSectionGapX
	} else {
		p.reserve = commandsBarHeight
	}
	p.bounds.Width = min(width, composerPrompt+composerGap+p.total)
}

func (state *State) declareCommandPins() {
	p := &state.commands.pins
	if p.bounds.Width <= composerPrompt+composerGap {
		return
	}
	frame := state.fullWorkspacePixelBounds(state.viewport)
	top := state.toolbarDockFrame(state.viewport, true).Bottom()
	if p.reserve > 0 {
		ui.Slot().Absolute().Left(frame.X).Top(top).Size(frame.Width, p.reserve).Background(state.composerGround())
		ui.Slot().Absolute().Left(frame.X).Top(top).Size(frame.Width, 1).Background(state.pal.line)
	}
	p.bounds.X, p.bounds.Y, p.bounds.Height = frame.X+composerInset, top+commandsChipInset, commandsStripChipHeight
	if p.accept == nil {
		p.accept = state.canMovePin
		p.drop = state.moveCommandPin
		p.drag.OnMove = p.scrollDrag
	}
	b := p.bounds
	ui.Part("pinned-commands")
	ui.Row().Absolute().Left(b.X).Top(b.Y).Size(b.Width, b.Height).Items(ui.Center).Gap(composerGap).Children(func() {
		ui.Icon(lucideIcons[iconPin]).Size(composerPrompt, composerPrompt).Shrink(0).Color(state.pal.muted)
		area := ui.Scroll().Sideways().Grow(1).MinWidth(0).FillHeight().Scrollbars().ScrollbarSize(3)
		p.scroll = area.ScrollState()
		if p.reveal != "" {
			left := float32(0)
			for _, button := range p.visible {
				if state.snippets.list[button.index].recordID == p.reveal {
					p.scroll.ScrollToX(min(left, max(p.scroll.OffsetX, left+button.width-(b.Width-composerPrompt-composerGap))))
					break
				}
				left += button.width + commandsTagGap
			}
			p.reveal = ""
		}
		area.Children(func() {
			ui.Row().Width(p.total).Height(b.Height).Gap(commandsTagGap).Children(func() {
				for _, button := range p.visible {
					state.declareCommandPin(button)
				}
			})
		})
	})
	if p.leading > 0 && len(p.visible) < len(state.snippets.list) {
		ui.Slot().Absolute().Left(b.Right()+commandsSectionGapX/2).Top(b.Y+4).Size(1, b.Height-8).Background(state.pal.line)
	}
}

func (state *State) declareCommandPin(button pinButton) {
	p := &state.commands.pins
	index := button.index
	entry := &state.snippets.list[index]
	id := hitCommandPin.At(index)
	state.openSnippetBarMenuOn(ui.Canvas(), id, index)
	b := ui.Button(entry.Name).XSmall().Secondary().Shadow(gfx.ShadowNone).Size(button.width, commandsStripChipHeight).Shrink(0).Radius(cornerPx(6)).
		Hit(id, entry.Name).Tooltip(state.messages.Tools.LoadDraft)
	if entry.Icon != snippetIconAuto {
		b.Gap(commandsTagIconGap).Children(func() {
			ui.Icon(state.snippetIconArt(entry.Icon)).Size(commandsTagIconSize, commandsTagIconSize).Shrink(0).Color(state.commandGroupInk(entry.Group, state.pal.surfaceHot))
			ui.Text(entry.Name).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).MinWidth(0).Ellipsis()
		})
	}
	if state.modal == modalNone && !state.snippetMenu.open && !state.commands.filterOpen && !state.commands.sortOpen {
		b.DragSource(&p.drag).DropTarget(&p.drag, p.accept, p.drop)
		if p.drag.Target() == id {
			b.Border(1, state.pal.accent)
		} else if p.drag.Source() == id {
			b.Disabled(true)
		}
		if b.Clicked() {
			key, sessionID := entry.recordID, state.activeSessionID
			ui.After(func() {
				if i := state.snippetIndexByRecordID(key); state.activeSessionID == sessionID && state.visibleCommandPin(i) {
					state.editCommandDraft(i, true)
				}
			})
		}
	}
}

func (state *State) canMovePin(src, dst gfx.ID) bool {
	i, a := src.In(hitCommandPin)
	j, b := dst.In(hitCommandPin)
	return a && b && i != j && state.modal == modalNone && state.visibleCommandPin(i) && state.visibleCommandPin(j)
}

func (state *State) moveCommandPin(src, dst gfx.ID) {
	if !state.canMovePin(src, dst) {
		return
	}
	p := &state.commands.pins
	// Reorder only references, even when the drawer uses alphabetical order.
	from, to := p.positions[item(src)], p.positions[item(dst)]
	key := p.ids[from]
	p.ids = slices.Delete(p.ids, from, from+1)
	p.ids = slices.Insert(p.ids, to, key)
	p.reveal = key
	state.refreshCommandPins()
	state.save()
}

func (p *commandPins) scrollDrag(event gfx.PointerEvent) {
	if p.scroll == nil || p.scroll.MaxX() <= 0 || !pointInRect(event.X, event.Y, p.bounds) {
		return
	}
	left, right := p.bounds.X+composerPrompt+composerGap+16, p.bounds.Right()-16
	if event.X < left {
		p.scroll.ScrollToX(p.scroll.OffsetX - (left - event.X))
	}
	if event.X > right {
		p.scroll.ScrollToX(min(p.scroll.MaxX(), p.scroll.OffsetX+event.X-right))
	}
}

func (state *State) scrollCommandPins(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	p := &state.commands.pins
	if p.scroll == nil || !pointInRect(event.X, event.Y, p.bounds) {
		return gfx.EventResult{}, false
	}
	delta := event.StepXIn(commandsScrollStep, p.bounds.Width)
	if delta == 0 {
		delta = event.StepYIn(commandsScrollStep, p.bounds.Width)
	}
	old := p.scroll.OffsetX
	p.scroll.ScrollToX(min(old+delta, p.scroll.MaxX()))
	return gfx.EventResult{Handled: true, Repaint: p.scroll.OffsetX != old}, true
}
