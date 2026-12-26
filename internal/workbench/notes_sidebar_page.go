package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/workbench/icons"
)

// hitNoteSidebarSurface blocks presses on the panel's blank surface from
// reaching the terminal underneath it. It does nothing when clicked.
var hitNoteSidebarSurface = tree.ID(notesHits, "sidebar-surface")

func (s *State) noteSidebarCanExpandAll() bool {
	for _, folder := range s.notes.folders {
		if !s.noteSidebarState().content.view.expanded[folder.ID] {
			return true
		}
	}
	return false
}

// declareNoteSidebar declares the notes panel beside the terminals in the
// workbench page: its width splitter, its tree and the preview of the selected
// note.
func (s *State) declareNoteSidebar() {
	if !s.noteSidebarVisible() || s.sidePanelDetached(sidePanelNotes) {
		return
	}
	v := s.noteSidebarState()
	n := &v.content
	s.noteTokens()
	s.noteTokensFor(&n.view)
	p := s.ensureNotePage(n, noteSurfaceSidebar)

	placement := s.workspaceDockPlan(s.deck.ActiveWorkspace(), s.viewport).at[sidePanelNotes]
	if !placement.Docked {
		v.bounds = gfx.Rect{}
		return
	}
	b := placement.Panel
	v.bounds = b
	n.sourceBounds, n.previewBounds = gfx.Rect{}, gfx.Rect{}
	s.syncNoteSidebar()
	s.noteTreeRows(n, true)
	s.declareDockHandle(sidePanelNotes, b, infoBarHeight)
	column := ui.Column().Absolute().Left(b.X).Top(b.Y).Width(b.Width).Height(b.Height)
	column.DrawOver(p.afterLayout)
	column.Children(func() {
		s.declareNoteSidebarColumn(n, b, b.Width)
	})
	s.declareDockPlacement(sidePanelNotes, s.noteText("Resize notes panel", "调整笔记侧栏宽度", "Изменить ширину панели заметок"), placement)
	s.declareNoteOverlays(n)
	if focus := n.view.focus; !focus.IsZero() {
		// A one-shot request: the terminal beside the panel asks for the keyboard
		// on every paint, and a repeated request would take the title's back.
		ui.Canvas().RequestFocusOnce(focus)
		n.view.focus = gfx.ID{}
	}
}

// declareNoteSidebarColumn declares the panel itself: the note tree, and the
// selected note under it.
func (s *State) declareNoteSidebarColumn(n *notesUI, b gfx.Rect, maxWidth float32) {
	p := &n.page
	v := s.noteSidebarState()
	background := s.pal.workspace
	if !s.sidePanelDetached(sidePanelNotes) {
		background = s.wallpaperSurface(background)
	}
	{
		panel := ui.Column().Width(min(b.Width, maxWidth)).FillHeight().Background(background).
			HitWith(hitNoteSidebarSurface, "", gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, SkipTab: true})
		panel.Children(func() {
			inset := gfx.Insets{Left: 1, Right: 1, Top: 1, Bottom: 1}
			ui.Column().Fill().MarginSides(inset.Top, inset.Right, inset.Bottom, inset.Left).Children(func() {
				if n.selected == "" {
					s.declareNoteSidebarTree(n, b.Width-2, b.Height-2)
					v.splitDragging = false
					return
				}
				usable := max(0, b.Height-2-1)
				minTop, minBottom := float32(120), float32(160)
				if usable < minTop+minBottom {
					minTop = usable * 120 / 280
					minBottom = usable - minTop
				}
				if p.side.Pos == 0 {
					p.side.Pos = usable * v.fraction
				}
				top := min(max(p.side.Pos, minTop), max(minTop, usable-minBottom))
				ui.Column().Height(top).FillWidth().Children(func() {
					s.declareNoteSidebarTree(n, b.Width-2, top)
				})
				p.side.StepFraction = .05
				ui.Splitter(&p.side).SplitterThickness(1).Mins(minTop, minBottom).Label(s.noteText("Resize note browser sections", "调整笔记上下区域", "Изменить высоту разделов панели заметок"))
				ui.Column().Grow(1).FillWidth().Children(func() {
					s.declareNoteSidebarEditor(n, b.Width-2)
				})
			})
		})
	}
}

// declareNoteSidebarEditor declares the selected note beside the terminals: its
// title, its view switch and, unless it is previewing, the formatting bar and
// the source editor. It is the notes page's editor at the panel's width.
func (s *State) declareNoteSidebarEditor(n *notesUI, width float32) {
	p, v := &n.page, &n.view
	n.sourceBounds, n.previewBounds = gfx.Rect{}, gfx.Rect{}
	v.documentBounds = gfx.Rect{Width: width}
	if s.noteIndex(n.selected) < 0 {
		return
	}
	mode := v.mode
	if mode != noteSource && mode != notePreview && mode != noteSplit {
		mode = notePreview
	}
	if mode == noteSplit && width < 640 {
		mode = noteSource
	}
	if mode != noteSplit {
		v.splitScroll.active = false
	}
	hasImages := len(n.noteImageRefs()) > 0
	ui.Column().FillWidth().FillHeight().MarginSides(6, 6, 6, 6).Children(func() {
		ui.Row().Height(28).Items(ui.Center).Children(func() {
			p.title.Bind(&n.title)
			ui.TextField(&p.title, s.noteText("Title", "标题", "Заголовок"), s.noteText("Untitled", "无标题", "Без названия"), ui.WithID(hitNoteTitle)).
				Height(28).FontSize(16).Grow(1)
			if hasImages {
				s.declareNoteToolbarButton(hitNoteLoadImages, s.noteText("Load images", "加载图片", "Загрузить изображения"), icons.Image, false)
			}
			s.declareNoteToolbarButton(hitNoteSideOpen, s.noteText("Open in window", "在窗口中打开", "Открыть в окне"), icons.ExternalLink, false)
			s.declareNoteModeSwitch(n)
		})
		ui.Divider().Height(1).MarginSides(4, 0, 0, 0).Background(s.pal.line)
		if n.editing.findOpen && mode != notePreview {
			s.declareNoteFindBar(n)
		}
		if mode != notePreview {
			s.declareNoteFormattingFlow(n)
		}
		if n.error != "" || n.problem != "" {
			message := n.error
			if n.problem != "" {
				message = n.problem
			}
			ui.TextSelectionArea(&n.errorSelection).Children(func() {
				ui.Text(message).FontSize(11).Color(s.pal.danger).MarginSides(4, 0, 0, 0)
			})
		}
		s.declareNoteLinkNotice(n, width, 0, 0)
		content := ui.Column().Grow(1).FillWidth().MarginSides(6, 0, 0, 0)
		content.Children(func() {
			switch mode {
			case notePreview:
				s.declareNotePreview(n, max(1, width-12), true)
			case noteSource:
				ui.Slot().Grow(1).FillWidth().Draw(p.drawSource)
			default:
				pane := max(1, (width-12-16)/2)
				ui.Row().Grow(1).FillWidth().Children(func() {
					ui.Column().Grow(1).Basis(0).FillHeight().Children(func() {
						ui.Slot().Grow(1).FillWidth().Draw(p.drawSource)
					})
					ui.Slot().Width(16)
					ui.Column().Grow(1).Basis(0).FillHeight().Children(func() {
						s.declareNotePreview(n, pane, true)
					})
				})
			}
		})
	})
}

// declareNoteSidebarTree declares the panel's browser: the scope row and the
// tree of the notes it shows.
func (s *State) declareNoteSidebarTree(n *notesUI, width, height float32) {
	p := &n.page
	rows := n.view.treeScratch.rows
	expandLabel := s.noteText("Collapse all", "收起全部", "Свернуть всё")
	expandIcon := icons.ListX
	if s.noteSidebarCanExpandAll() || len(s.notes.folders) == 0 {
		expandLabel = s.noteText("Expand all", "展开全部", "Развернуть всё")
		expandIcon = icons.ListTree
	}
	disabled := len(s.notes.folders) == 0 || n.query.String() != ""
	linked := s.noteText("Linked only", "只看关联", "Только связанные")
	ui.Column().FillWidth().Height(height).Children(func() {
		ui.Row().Height(30).MarginSides(8, 8, 0, 8).Gap(6).Items(ui.Center).Children(func() {
			// The expand control was a ghost button, not a quiet icon: its
			// hover and focus are the button recipe's, as before.
			s.noteIconButton(hitNoteSideExpand, expandIcon, expandLabel, 28, false).
				Disabled(disabled)
			// New note is the row's compose action, beside the search, not a
			// button of its own: the panel is narrow, and the small icon
			// leaves the list the height the full-width button took.
			s.noteIconButton(hitNoteSideAdd, icons.SquarePen, s.noteText("New note", "新建笔记", "Новая заметка"), 28, false)
			p.query.Bind(&n.query)
			field := ui.TextField(&p.query, s.noteText("Search title, body and tags", "搜索标题、正文和标签", "Поиск по названию, тексту и меткам"), s.noteText("Search title, body and tags", "搜索标题、正文和标签", "Поиск по названию, тексту и меткам"), ui.WithID(hitNoteSearch)).
				Height(30).Grow(1)
			if field.Changed() {
				s.noteSearchChanged(n)
			}
			ui.Row().Gap(8).Items(ui.Center).Shrink(0).Children(func() {
				s.switchBox(hitNoteSideLinked, s.pageFlag(!n.sideAll), linked)
				ui.Text(linked).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(s.pal.text)
			})
			if !s.sidePanelDetached(sidePanelNotes) {
				s.noteIconButton(hitNoteSideClose, icons.X, s.noteText("Close notes sidebar", "关闭笔记侧栏", "Закрыть панель заметок"), 24, true)
			}
		})
		ui.Divider().Height(1).MarginSides(7, 8, 0, 8).Background(s.pal.line)
		area := ui.Column().Grow(1).FillWidth().MarginSides(6, 6, 6, 6).
			HitWith(hitNoteListScroll, s.noteText("Scroll notes", "滚动笔记", "Прокрутить заметки"), gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
		area.Children(func() {
			// An empty list says why, where its first row would be: nothing
			// matches the search, the host has no notes linked to it while
			// Linked only hides the rest, or there are no notes at all.
			if len(rows) == 0 {
				message := s.noteText("No notes yet.", "暂无笔记。", "Заметок пока нет.")
				switch {
				case n.query.String() != "":
					message = s.noteText("No matching notes.", "没有匹配的笔记。", "Заметки не найдены.")
				case !n.sideAll && len(s.notes.list) > 0:
					message = s.noteText("No notes are linked to this host.", "此主机还没有关联的笔记。", "С этим хостом не связано ни одной заметки.")
				}
				ui.Text(message).FontSize(12).Color(s.pal.muted).MarginSides(8, 0, 0, 8)
			}
			ui.Tree(&p.tree, len(rows), p.label, p.content).Grow(1).FillWidth().Scrollbars().
				Label(s.noteText("Scroll notes", "滚动笔记", "Прокрутить заметки"))
			s.noteTreeChanges(n, true)
		})
	})
}

// noteSidebarWheel scrolls the panel's preview over the panes, where the page's
// own scroll areas are laid out outside its flow.
func (s *State) noteSidebarWheel(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	n := &s.noteSidebarState().content
	if n.previewBounds.Width <= 0 || !pointInRect(event.X, event.Y, n.previewBounds) {
		return gfx.EventResult{}, false
	}
	maximum := max(0, n.previewHeight-n.previewBounds.Height)
	step := event.DeltaY
	if event.Pages != 0 {
		step = event.StepYIn(1, n.previewBounds.Height)
	}
	next := min(max(0, n.previewScroll+step), maximum)
	if next != n.previewScroll {
		n.setPreviewScroll(next)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{Handled: true}, true
}

// noteSidebarAfterLayout keeps the saved split and width in step with the
// panel's splitters once the page has laid them out.
func (s *State) noteSidebarAfterLayout(n *notesUI) {
	p := &n.page
	base := s.baseWorkspacePixelBounds(s.viewport)
	if p.side.Pos != 0 {
		side := s.noteSidebarState()
		usable := max(1, base.Height-3)
		fraction := min(max(p.side.Pos/usable, 0), 1)
		if fraction != side.fraction {
			side.fraction = fraction
		}
		if p.side.Dragging() {
			p.sideWasDragging = true
		} else if p.sideWasDragging {
			p.sideWasDragging = false
			s.save()
		}
	}
}
