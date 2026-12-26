package workbench

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var workspaceHits = tree.Feature("workspaces")

var (
	hitWorkspaceTemplateRowList       = tree.Sub(workspaceHits, tree.Name("template-row"))
	hitWorkspaceTemplateGap           = tree.Sub(workspaceHits, tree.Name("template-gap"))
	hitWorkspaceTemplateOpen          = tree.Sub(workspaceHits, tree.Name("template-open"))
	hitWorkspaceTemplateMore          = tree.Sub(workspaceHits, tree.Name("template-more"))
	hitWorkspaceLibraryScroll         = tree.ID(workspaceHits, "library-scroll")
	hitWorkspaceNew                   = tree.ID(workspaceHits, "new")
	hitWorkspaceDraftDismiss          = tree.ID(workspaceHits, "draft-dismiss")
	hitWorkspaceDraftCancel           = tree.ID(workspaceHits, "draft-cancel")
	hitWorkspaceDraftSubmit           = tree.ID(workspaceHits, "draft-submit")
	hitWorkspaceDraftName             = tree.ID(workspaceHits, "draft-name")
	hitWorkspaceDraftSearch           = tree.ID(workspaceHits, "draft-search")
	hitWorkspaceDraftHostList         = tree.Sub(workspaceHits, tree.Name("draft-host"))
	hitWorkspaceDraftGroupList        = tree.Sub(workspaceHits, tree.Name("draft-group"))
	hitWorkspaceDraftGroupCheckList   = tree.Sub(workspaceHits, tree.Name("draft-group-check"))
	hitWorkspaceDraftScroll           = tree.ID(workspaceHits, "draft-scroll")
	hitWorkspaceDraftScrollbar        = tree.ID(workspaceHits, "draft-scrollbar")
	hitWorkspaceDraftPreviewScroll    = tree.ID(workspaceHits, "draft-preview-scroll")
	hitWorkspaceDraftPreviewScrollbar = tree.ID(workspaceHits, "draft-preview-scrollbar")
	hitWorkspaceDraftRemoveItem       = tree.Sub(workspaceHits, tree.Name("draft-remove-item"))
)

const (
	workspaceLibraryRowGap           = float32(10)
	workspaceLibraryHeaderHeight     = float32(76)
	workspaceLibraryBottomInset      = float32(12)
	workspaceLibraryScrollbarReserve = float32(10)
)

// clickWorkspaceLibrary expands a template, opens its action, or creates a new
// workspace.
// It reports whether id belonged to the library.
func (state *State) clickWorkspaceLibrary(id gfx.ID) bool {
	if state.activeSection != sectionWorkspaces || state.modal != modalNone {
		return false
	}
	switch {
	case id.Scope() == hitWorkspaceTemplateOpen:
		index, ok := id.In(hitWorkspaceTemplateOpen)
		if ok && index >= 0 && index < len(state.templates) {
			state.selectedWorkspaceTemplateID = state.templates[index].ID
			state.workspaceLibraryExpanded = true
			state.applySelectedWorkspaceTemplate()
		}
	case id.Scope() == hitWorkspaceTemplateMore:
		state.clickWorkspaceTemplateManagement(id)
	case id == hitWorkspaceNew:
		state.openWorkspaceDraft(workspaceDraftTemporary)
	case id.Scope() == hitWorkspaceTemplateRowList:
		index, ok := id.In(hitWorkspaceTemplateRowList)
		if ok && index >= 0 && index < len(state.templates) {
			templateID := state.templates[index].ID
			if state.selectedWorkspaceTemplateID == templateID {
				state.workspaceLibraryExpanded = !state.workspaceLibraryExpanded
			} else {
				state.selectedWorkspaceTemplateID = templateID
				state.workspaceLibraryExpanded = true
			}
		}
	default:
		return false
	}
	return true
}

// workspaceLibraryPointer opens the template hit by the first press of a
// double click, before the row's single-click expansion state can replace the
// pointer target.
func (state *State) workspaceLibraryPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionWorkspaces || state.modal != modalNone ||
		event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	if event.ClickCount > 1 {
		templateID := state.workspaceLibraryPointerID
		state.workspaceLibraryPointerID = ""
		if templateID == "" || event.Target.Scope() != hitWorkspaceTemplateRowList {
			return gfx.EventResult{}, false
		}
		state.selectedWorkspaceTemplateID = templateID
		state.applySelectedWorkspaceTemplate()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	state.workspaceLibraryPointerID = ""
	if index, ok := event.Target.In(hitWorkspaceTemplateRowList); ok &&
		index >= 0 && index < len(state.templates) {
		state.workspaceLibraryPointerID = state.templates[index].ID
	}
	return gfx.EventResult{}, false
}

// workspaceLibraryKey opens the selected template from a row or the page while
// the library is showing. The library owns Enter only when no other editor or
// popup has already claimed it.
func (state *State) workspaceLibraryKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionWorkspaces || state.modal != modalNone || event.Release ||
		event.Key != gfx.KeyEnter || event.Repeat || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	if event.Target != (gfx.ID{}) && event.Target.Scope() != hitWorkspaceTemplateRowList {
		return gfx.EventResult{}, false
	}
	index := state.selectedWorkspaceTemplateIndex()
	if index < 0 {
		return gfx.EventResult{}, false
	}
	if event.Target != (gfx.ID{}) {
		row, ok := event.Target.In(hitWorkspaceTemplateRowList)
		if !ok || row < 0 || row >= len(state.templates) {
			return gfx.EventResult{}, false
		}
		state.selectedWorkspaceTemplateID = state.templates[row].ID
	}
	state.applySelectedWorkspaceTemplate()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (state *State) workspaceTemplatePlan(template WorkspaceTemplate) (WorkspaceLaunchPlan, error) {
	plan, err := PlanWorkspaceLaunch(state.workspaceLaunchCatalog(template.HostIDs), template.HostIDs, template.Layout, state.workspacePanes())
	if err != nil {
		return plan, err
	}
	plan.Commands = template.Commands
	plan.PaneCommands = template.PaneCommands
	plan.localDirectories = template.localDirectories
	return orderedWorkspaceLaunch(plan, template.HostIDs), nil
}

// applySelectedWorkspaceTemplate resolves the saved host references through the
// same launch planner as every other workspace. A partial launch proceeds and
// reports the references it skipped; an empty one changes no tab or session.
func (state *State) applySelectedWorkspaceTemplate() {
	index := state.selectedWorkspaceTemplateIndex()
	if index < 0 {
		return
	}
	template := state.templates[index]
	plan, err := state.workspaceTemplatePlan(template)
	if err != nil {
		detail := state.messages.WorkspaceTemplateApplyFailed
		if err == ErrWorkspaceLaunchEmpty && len(plan.Missing) > 0 {
			detail = state.messages.WorkspaceTemplateNoHosts
		}
		state.showActionWarning(template.Name, detail)
		return
	}
	workspaceID, _, err := state.launchWorkspaceWithIdentity(plan, template.Name, workspaceLaunchIdentity{
		managedLayout: plan.Layout,
	})
	if err != nil {
		state.showActionWarning(template.Name, state.messages.WorkspaceTemplateApplyFailed)
		return
	}
	state.fitWorkspaceTerminals(workspaceID)
	if len(plan.Missing) > 0 {
		state.showActionWarning(template.Name,
			fmt.Sprintf(state.messages.WorkspaceTemplateMissingListFmt, strings.Join(plan.Missing, ", ")))
	}
}

// selectedWorkspaceTemplateIndex keeps the selection valid as templates load
// or change. The library defaults to its first row without persisting that
// choice.
func (state *State) selectedWorkspaceTemplateIndex() int {
	if len(state.templates) == 0 {
		state.selectedWorkspaceTemplateID = ""
		state.workspaceLibraryExpanded = false
		return -1
	}
	for index := range state.templates {
		if state.templates[index].ID == state.selectedWorkspaceTemplateID {
			return index
		}
	}
	state.selectedWorkspaceTemplateID = state.templates[0].ID
	state.workspaceLibraryExpanded = true
	return 0
}

func (state *State) expandedWorkspaceTemplateIndex() int {
	index := state.selectedWorkspaceTemplateIndex()
	if !state.workspaceLibraryExpanded {
		return -1
	}
	return index
}

// workspaceLibrarySectionUI is what the workspace library's declaration leaves
// for its paint.
type workspaceLibrarySectionUI struct {
	create, empty, scroll ui.Box
	newWidth              float32
	newIcon               uint8
	condensed             bool
	contentWidth          float32
	contentHeight         float32
	// emptyDraw paints the icon of the reserved empty page once it is laid out.
	// It is kept so a paint does not build a closure for the hook.
	emptyDraw func(*ui.DrawContext)
}

// declareWorkspaceLibrary declares the workspace library in the workbench page:
// its header with the create button, its rows or empty state, and its divider.
func (state *State) declareWorkspaceLibrary() {
	m, pal := state.messages, state.pal
	bounds := state.catalogSectionBounds()
	newWidth, newIcon := toolbarButtonLayout(ui.Canvas(), m.WorkspaceNew, iconPlus, iconPlus, bounds.Width < 520)
	view := &state.sectionBodies.workspaceLibrary
	*view = workspaceLibrarySectionUI{newWidth: newWidth, newIcon: newIcon, condensed: bounds.Width < 520}
	padding := float32(22)
	if bounds.Width < 340 {
		padding = 12
	}
	body := ui.Column().Fill().PadSides(18, padding, 0, padding)
	body.Children(func() {
		if bounds.Width < 520 {
			ui.Text(m.WorkspaceLibraryTitle).FontSize(20).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(28).Ellipsis()
			ui.Row().Gap(8).MarginSides(12, 0, 20, 0).Children(func() {
				view.create = state.declareButtonSized(hitWorkspaceNew, m.WorkspaceNew, newIcon, false, false, true, toolbarFont, bounds.Width < 520).Size(newWidth, toolbarHeight)
			})
		} else {
			ui.Row().MinHeight(74).Gap(10).MarginSides(0, 0, 14, 0).Items(ui.Start).Children(func() {
				ui.Column().Grow(1).Gap(6).Children(func() {
					ui.Text(m.WorkspaceLibraryTitle).FontSize(20).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(28).Ellipsis()
					ui.Paragraph(m.WorkspaceLibraryDescription, 2).FontSize(12).LineHeight(19).Color(pal.muted)
				})
				view.create = state.declareButtonSized(hitWorkspaceNew, m.WorkspaceNew, newIcon, false, false, true, toolbarFont, bounds.Width < 520).Size(newWidth, toolbarHeight)
			})
		}
		if len(state.templates) == 0 {
			view.empty = state.reserveEmptyPage(bounds, m.WorkspaceLibraryEmpty, m.WorkspaceLibraryEmptySub, m.WorkspaceNew, hitWorkspaceNew, iconColumns2, true)
			if view.emptyDraw == nil {
				view.emptyDraw = func(d *ui.DrawContext) { state.drawReservedEmptyPage(d.Canvas, view.empty, iconColumns2) }
			}
		} else {
			state.declareWorkspaceLibraryList(view, bounds, padding)
		}
		ui.Divider().Background(pal.line)
	})
	if len(state.templates) == 0 {
		body.Clip().DrawOver(view.emptyDraw)
	}
}

// declareWorkspaceLibraryList declares the template rows in a page scroll area:
// the rows and their cards are painted into a slot, while their open buttons and
// the inline command editor are page controls over them.
func (state *State) declareWorkspaceLibraryList(view *workspaceLibrarySectionUI, bounds gfx.Rect, padding float32) {
	contentWidth := max(0, bounds.Width-2*padding-workspaceLibraryScrollbarReserve)
	rows, contentHeight := state.workspaceLibraryRowLayout(contentWidth, state.expandedWorkspaceTemplateIndex())
	view.contentWidth, view.contentHeight = contentWidth, contentHeight
	scroll := ui.Scroll().Grow(1).MarginSides(0, 0, 14, 0)
	view.scroll = scroll
	area := scroll.ScrollState()
	if state.workspaceLibraryScroll != state.workspaceLibraryScrollSynced {
		area.ScrollTo(state.workspaceLibraryScroll)
		state.workspaceLibraryScrollSynced = state.workspaceLibraryScroll
		ui.Canvas().RequestFrame()
	}
	scroll.Children(func() {
		content := ui.Stack().FillWidth().Height(contentHeight)
		content.Children(func() {
			ui.Slot().Absolute().Inset(0).Draw(func(d *ui.DrawContext) {
				state.drawWorkspaceLibraryRows(d, contentWidth, contentHeight)
			})
			state.declareWorkspaceLibraryRowActions(contentWidth, rows)
			state.declareWorkspaceInlineEditor(contentWidth, rows)
		})
	})
	scroll.DrawOver(func(d *ui.DrawContext) {
		state.workspaceLibraryBounds = d.Rect
		state.workspaceLibraryContent = contentHeight
		state.workspaceLibraryScroll = area.Offset
		state.workspaceLibraryScrollSynced = area.Offset
		drag := &state.workspaceLibraryDrag
		if at := drag.At(); drag.Dragging() && pointInRect(at.X, at.Y, d.Rect) {
			const edge = float32(36)
			delta := max(0, at.Y-(d.Rect.Y+d.Rect.Height-edge)) - max(0, d.Rect.Y+edge-at.Y)
			next := min(max(0, area.Offset+delta/2), max(0, contentHeight-d.Rect.Height))
			if next != area.Offset {
				state.workspaceLibraryScroll = next
				d.Canvas.RequestFrameIn(time.Second / 60)
			}
		}
	})
}

// The painted row and its page action share the space up to the More button.
func (state *State) workspaceLibraryOpenWidth(canvas *gfx.Canvas, compact bool) float32 {
	if compact {
		return 28
	}
	return components.BeginButton(canvas, state.Theme(), gfx.ID{}, gfx.Rect{}).
		Small().Height(28).WithIcon(lucideIcons[iconPlay]).SizeToFit(state.messages.WorkspaceEnter).BoundsWidth()
}

// workspaceLibraryRowButtons is where a row's open and more buttons go,
// vertically centered on the 76px header midline (bounds.Y + 38).
func workspaceLibraryRowButtons(bounds gfx.Rect, openWidth float32) (open, more gfx.Rect) {
	more = gfx.Rect{X: bounds.X + bounds.Width - 16 - 28, Y: bounds.Y + 22, Width: 28, Height: 32}
	open = gfx.Rect{X: more.X - 8 - openWidth, Y: bounds.Y + 24, Width: openWidth, Height: 28}
	return open, more
}

// declareWorkspaceLibraryRowActions declares the Enter button of every template
// row; the more button stays painted with the rest of the row.
func (state *State) declareWorkspaceLibraryRowActions(contentWidth float32, rows []workspaceLibraryRow) {
	m := state.messages
	for _, row := range rows {
		bounds := gfx.Rect{Width: contentWidth, Height: row.bounds.Height, Y: row.bounds.Y}
		compact := bounds.Width < 340
		openBounds, _ := workspaceLibraryRowButtons(bounds, state.workspaceLibraryOpenWidth(ui.Canvas(), compact))
		button := ui.Button(m.WorkspaceEnter).Small().Outline().Icon(lucideIcons[iconPlay]).
			Hit(hitWorkspaceTemplateOpen.At(row.index), m.WorkspaceEnter).
			Absolute().Left(openBounds.X).Top(openBounds.Y)
		if compact {
			button.IconOnly().Size(openBounds.Height, openBounds.Height)
		} else {
			button.Height(openBounds.Height)
		}
	}
}

// declareWorkspaceInlineEditor declares the command editor of the template card
// it was opened on, over the cards in the scroll content.
func (state *State) declareWorkspaceInlineEditor(contentWidth float32, rows []workspaceLibraryRow) {
	edit, m := &state.workspaceCommandEdit, state.messages
	if edit.template == "" {
		return
	}
	templateIndex := slices.IndexFunc(state.templates, func(template WorkspaceTemplate) bool {
		return template.ID == edit.template
	})
	if templateIndex < 0 || templateIndex >= len(rows) || !rows[templateIndex].expanded {
		return
	}
	template := state.templates[templateIndex]
	hostIndex := edit.pane
	cells := workspaceLayoutCells(len(template.HostIDs), template.Layout)
	if hostIndex >= len(cells) || template.HostIDs[hostIndex] != edit.host {
		return
	}
	row := rows[templateIndex].bounds
	bounds := gfx.Rect{Width: contentWidth, Height: row.Height, Y: row.Y}
	panel := gfx.Rect{X: bounds.X + 12, Y: bounds.Y + workspaceLibraryHeaderHeight, Width: max(0, bounds.Width-24)}
	content := gfx.Rect{X: panel.X, Y: panel.Y + workspaceLibraryLayoutHeight(bounds.Width), Width: panel.Width, Height: workspaceTemplateCardHeight(template)}
	box := pixelBounds(content, cells[hostIndex]).Inset(gfx.All(4))
	editor := gfx.Rect{X: box.X + 10, Y: box.Y + 88, Width: max(0, box.Width-20), Height: 52}
	edit.field.Invalid = edit.error != ""
	buttons := min(float32(116), editor.Width*.45)
	ui.Row().Absolute().Left(editor.X).Top(editor.Y).Width(editor.Width).Height(52).Gap(8).Items(ui.Start).Children(func() {
		ui.TextField(&edit.field, m.WorkspaceCommandField, "", ui.WithID(hitWorkspaceInlineField)).Height(32).Grow(1)
		ui.Row().Width(buttons).Height(26).Shrink(0).MarginTop(3).Gap(8).Items(ui.Center).Justify(ui.End).Children(func() {
			ui.Button(m.WorkspaceCommandSave).XSmall().Outline().Shrink(0).
				Hit(hitWorkspaceInlineSave, m.WorkspaceCommandSave)
			ui.Button(m.Cancel).XSmall().Secondary().Shrink(0).
				Hit(hitWorkspaceInlineCancel, m.Cancel)
		})
	})
}

type workspaceLibraryRow struct {
	index    int
	expanded bool
	bounds   gfx.Rect
}

func (state *State) drawWorkspaceLibraryRows(d *ui.DrawContext, contentWidth, contentHeight float32) {
	canvas, content := d.Canvas, d.Rect
	if contentWidth <= 0 || contentHeight <= 0 {
		return
	}
	rows, _ := state.workspaceLibraryRowLayout(contentWidth, state.expandedWorkspaceTemplateIndex())
	// The cards are painted from this paint's slot: give them the content rect
	// as the viewport so the whole grid is drawn, not only what the previous
	// paint's scroll bounds said. The rows themselves are culled to the scroll
	// area's viewport, as the hand-painted list culled them.
	viewport := state.workspaceLibraryBounds
	if viewport.Width <= 0 || viewport.Height <= 0 {
		viewport = content
	}
	state.workspaceLibraryBounds, state.workspaceLibraryContent = content, contentHeight
	state.workspaceTemplateMoreBounds = state.workspaceTemplateMoreBounds[:0]
	for _, row := range rows {
		rect := row.bounds
		rect.X += content.X
		rect.Y += content.Y
		id := hitWorkspaceTemplateRowList.At(row.index)
		visible := rect.Y+rect.Height >= viewport.Y && rect.Y < viewport.Y+viewport.Height
		if visible {
			state.paintWorkspaceLibraryRow(canvas, rect, row.index, state.templates[row.index], row.expanded)
		}
		// Keep the dragged header registered when edge scrolling takes it
		// off screen. Cards inside an expanded row have their own gestures.
		if visible || state.workspaceLibraryDrag.Source() == id {
			header := rect
			header.Height = workspaceLibraryHeaderHeight
			d.DragSource(&state.workspaceLibraryDrag, id, header)
		}
	}
	state.workspaceLibraryDropTargets(d, viewport, rows)
}

// A gap takes drops from the midpoint of one row to the midpoint of the
// next. Use the actual heights, including the expanded template's panes.
func (state *State) workspaceLibraryDropTargets(d *ui.DrawContext, viewport gfx.Rect, rows []workspaceLibraryRow) {
	drag := &state.workspaceLibraryDrag
	if len(rows) < 2 {
		return
	}
	if state.workspaceLibraryDrop == nil {
		state.workspaceLibraryDrop = state.moveWorkspaceTemplate
	}
	top, y := d.Rect.Y, d.Rect.Y
	for slot := 0; slot <= len(rows); slot++ {
		bottom := d.Rect.Y + d.Rect.Height
		if slot < len(rows) {
			row := rows[slot].bounds
			bottom = d.Rect.Y + row.Y + row.Height/2
			if slot > 0 {
				y = d.Rect.Y + row.Y - workspaceLibraryRowGap/2 - 1
			}
		} else {
			y = bottom - 2
		}
		area := intersectRect(gfx.Rect{X: d.Rect.X, Y: top, Width: rows[0].bounds.Width, Height: bottom - top}, viewport)
		top = bottom
		if area.Height <= 0 || area.Width <= 0 {
			continue
		}
		d.DropTarget(drag, hitWorkspaceTemplateGap.At(slot), area, nil, state.workspaceLibraryDrop)
		// Scroll can move a new target under a stationary pointer.
		if at := drag.At(); !drag.Dragging() || !pointInRect(at.X, at.Y, area) {
			continue
		}
		if from := item(drag.Source()); slot != from && slot != from+1 {
			d.Canvas.Fill(gfx.Rect{X: area.X + 4, Y: y, Width: area.Width - 8, Height: 2}, state.pal.accent)
		}
	}
}

func (state *State) moveWorkspaceTemplate(source, target gfx.ID) {
	from, to := item(source), item(target)
	// A sync or another window may have replaced the pressed row.
	if state.activeSection != sectionWorkspaces || state.modal != modalNone ||
		from < 0 || from >= len(state.templates) || state.templates[from].ID != state.workspaceLibraryPointerID {
		return
	}
	state.workspaceLibraryPointerID = ""
	if to > from {
		to--
	}
	ordered := slices.Clone(state.templates)
	if !moveWorkspaceItem(ordered, from, to) {
		return
	}
	previous := state.templates
	state.templates = ordered
	if !state.saveResult() {
		state.templates = previous
		return
	}
	state.workspaceTemplateFocusPending = hitWorkspaceTemplateRowList.At(to)
}

func (state *State) workspaceLibraryRowLayout(width float32, expandedIndex int) ([]workspaceLibraryRow, float32) {
	width = max(0, width)
	rows := make([]workspaceLibraryRow, 0, len(state.templates))
	y := float32(0)
	for index := range state.templates {
		if index > 0 {
			y += workspaceLibraryRowGap
		}
		expanded := index == expandedIndex
		template := state.templates[index]
		height := workspaceLibraryRowHeight(template, width, expanded)
		rows = append(rows, workspaceLibraryRow{
			index: index, expanded: expanded,
			bounds: gfx.Rect{
				X: 0, Y: y, Width: width, Height: height,
			},
		})
		y += height
	}
	return rows, y
}

// workspaceLibraryLayoutHeight is the room above a template's cards for its
// strip of layouts, at the row's width.
func workspaceLibraryLayoutHeight(width float32) float32 {
	return workspacePresetStripHeight(max(0, width-32)) + 14
}

func workspaceLibraryRowHeight(template WorkspaceTemplate, width float32, expanded bool) float32 {
	if !expanded {
		return workspaceLibraryHeaderHeight
	}
	return workspaceLibraryHeaderHeight + workspaceLibraryLayoutHeight(width) + workspaceTemplateCardHeight(template) + workspaceLibraryBottomInset
}

func (state *State) paintWorkspaceLibraryRow(canvas *gfx.Canvas, bounds gfx.Rect, index int,
	template WorkspaceTemplate, expanded bool) {
	pal, m := state.pal, state.messages
	rowID := hitWorkspaceTemplateRowList.At(index)
	headerBounds := bounds
	headerBounds.Height = min(headerBounds.Height, workspaceLibraryHeaderHeight)
	hovered := canvas.Hovered() == rowID
	pressed := canvas.Pressed() == rowID
	focused := canvas.FocusVisible() == rowID
	background, border := pal.surface, pal.line
	switch {
	case pressed:
		background, border = pal.surfaceHot, pal.windowStroke
	case hovered:
		background, border = pal.surfaceSoft, pal.windowStroke
	case expanded:
		border = pal.windowStroke
	}
	paintRoundedBorder(canvas, bounds, radius.control, 1, border, background)
	if focused {
		paintRoundedBorder(canvas, bounds, radius.control, 1.5, pal.focus, background)
	}

	hostLabels := make([]string, 0, len(template.HostIDs))
	missing := 0
	for _, catalogID := range template.HostIDs {
		if host, ok := state.workspaceHostByID(catalogID); ok {
			hostLabels = append(hostLabels, host.Label)
		} else {
			hostLabels = append(hostLabels, catalogID)
			missing++
		}
	}
	hostCount := fmt.Sprintf(m.WorkspaceTemplateHostCountFmt, len(template.HostIDs))
	if len(template.HostIDs) == 1 {
		hostCount = m.WorkspaceSingleHost
	}
	label := template.Name + ", " + hostCount + ", " + state.workspacePresetLabel(template.Layout)
	if len(hostLabels) > 0 {
		label += ", " + strings.Join(hostLabels, ", ")
	}
	canvas.HitWithOptions(rowID, headerBounds, label, gfx.HitOptions{
		Role: gfx.RoleButton, Hint: m.WorkspaceOpenHint,
		Selected: expanded, Expanded: expanded, Expandable: true,
	})

	chevronColor := pal.muted
	if hovered || focused || expanded {
		chevronColor = pal.text
	}
	target := float32(0)
	if expanded {
		target = float32(math.Pi)
	}
	transform := gfx.IconTransform{Rotate: canvas.Animate(rowID, 0, target, gfx.SpringMotion(220*time.Millisecond, 0))}
	canvas.DrawIconTransformed(lucideIcons[iconChevronDown], gfx.Rect{
		X: bounds.X + 16, Y: bounds.Y + 30, Width: 16, Height: 16,
	}, chevronColor, transform)

	compact := bounds.Width < 340
	openBounds, moreBounds := workspaceLibraryRowButtons(bounds, state.workspaceLibraryOpenWidth(canvas, compact))
	for len(state.workspaceTemplateMoreBounds) <= index {
		state.workspaceTemplateMoreBounds = append(state.workspaceTemplateMoreBounds, gfx.Rect{})
	}
	state.workspaceTemplateMoreBounds[index] = moreBounds
	state.paintIconButton(canvas, hitWorkspaceTemplateMore.At(index), iconEllipsis, moreBounds,
		m.WorkspaceTemplateActions, false, iconButtonQuiet, background)
	titleX := bounds.X + 48
	titleWidth := max(0, openBounds.X-titleX-12)
	canvas.Label(elide(canvas, template.Name, 16, gfx.WeightSemibold, titleWidth), gfx.Rect{X: titleX, Y: bounds.Y + 11, Width: titleWidth, Height: 24}, gfx.TextStyle{Size: 16, Weight: gfx.WeightSemibold, Color: pal.text})
	meta, metaColor := hostCount, pal.muted
	if missing > 0 {
		meta += " · " + m.WorkspaceTemplateMissingFmt
		metaColor = state.workspaceStatusInk(pal.warning)
	}
	canvas.Label(elide(canvas, meta, 12, gfx.WeightRegular, titleWidth), gfx.Rect{X: titleX, Y: bounds.Y + 39, Width: titleWidth, Height: 20}, gfx.TextStyle{Size: 12, Color: metaColor})
	// The row's Enter button is a page control declared over the painted row.

	if !expanded {
		return
	}

	state.paintWorkspaceLibraryHosts(canvas, bounds, template, index)
}

func (state *State) paintWorkspaceLibraryHosts(canvas *gfx.Canvas, bounds gfx.Rect, template WorkspaceTemplate, index int) {
	panel := gfx.Rect{X: bounds.X + 12, Y: bounds.Y + workspaceLibraryHeaderHeight, Width: max(0, bounds.Width-24)}
	state.paintWorkspaceLayoutPresets(canvas, gfx.Rect{X: panel.X + 4, Y: panel.Y + 4, Width: max(0, panel.Width-8), Height: workspacePresetStripHeight(max(0, panel.Width-8))}, hitWorkspaceTemplatePresets, index*len(workspacePresets), template.Layout)
	items := workspaceTemplateItems(template)
	height := workspaceTemplateCardHeight(template)
	content := gfx.Rect{X: panel.X, Y: panel.Y + workspaceLibraryLayoutHeight(bounds.Width), Width: panel.Width, Height: height}
	state.paintWorkspaceCards(canvas, content, state.workspaceLibraryBounds, items, template.Layout, workspaceCardsTemplate, template.ID, index)

}

func (state *State) scrollWorkspaceLibrary(event gfx.ScrollEvent) gfx.EventResult {
	if state.activeSection != sectionWorkspaces || state.modal != modalNone ||
		!pointInRect(event.X, event.Y, state.workspaceLibraryBounds) {
		return gfx.EventResult{}
	}
	result := state.windowPage().RouteWheel(event)
	result.Handled = true
	return result
}
