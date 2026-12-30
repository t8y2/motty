package workbench

import (
	"encoding/binary"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/buttongroup"
	"github.com/vivaui/viva/ui/codeeditor"
	uiimage "github.com/vivaui/viva/ui/image"
	"motty/internal/filecontent"
	"motty/internal/i18n"
	"motty/internal/workbench/icons"
)

var documentHits = tree.Feature("document-window")
var (
	hitDocumentTabList       = tree.Sub(documentHits, tree.Name("tabs"))
	hitDocumentTabCloseList  = tree.Sub(documentHits, tree.Name("tab-close"))
	hitDocumentTabBar        = tree.ID(documentHits, "tabs-scroll")
	hitDocumentSave          = tree.ID(documentHits, "save")
	hitDocumentSaveAs        = tree.ID(documentHits, "save-as")
	hitDocumentReload        = tree.ID(documentHits, "reload")
	hitDocumentReloadMenu    = tree.ID(documentHits, "reload-menu")
	hitDocumentReopenMenu    = tree.ID(documentHits, "reopen-menu")
	hitDocumentReopenEncoded = tree.ID(documentHits, "reopen-encoded")
	hitDocumentInput         = tree.ID(documentHits, "editor")
	hitDocumentLineEnding    = tree.ID(documentHits, "line-ending")
	hitDocumentIndent        = tree.ID(documentHits, "indent")
	hitDocumentScroll        = tree.ID(documentHits, "editor-scroll")
	hitDocumentFit           = tree.ID(documentHits, "fit")
	hitDocumentActual        = tree.ID(documentHits, "actual")
	hitDocumentZoomIn        = tree.ID(documentHits, "zoom-in")
	hitDocumentZoomOut       = tree.ID(documentHits, "zoom-out")
	hitDocumentCancel        = tree.ID(documentHits, "cancel")
	hitDocumentDiscard       = tree.ID(documentHits, "discard")
	hitDocumentSaveClose     = tree.ID(documentHits, "save-close")
	hitDocumentSaveMenu      = tree.ID(documentHits, "save-menu")
	hitDocumentCompare       = tree.ID(documentHits, "compare")
	hitDocumentSaveDirect    = tree.ID(documentHits, "save-direct")
	hitDocumentReturnToEdit  = tree.ID(documentHits, "return-to-edit")
	hitDocumentCompareRetry  = tree.ID(documentHits, "compare-retry")
	hitDocumentConfirmUpload = tree.ID(documentHits, "confirm-upload")
	hitDocumentUploadConfirm = tree.ID(documentHits, "upload-confirm")
	hitDocumentLocation      = tree.ID(documentHits, "location")
	hitDocumentPath          = tree.ID(documentHits, "path")
	hitDocumentStatus        = tree.ID(documentHits, "status")
	hitDocumentDiffScroll    = tree.ID(documentHits, "diff-scroll-v")
	hitDocumentDiffScrollX   = tree.ID(documentHits, "diff-scroll-h")
	hitDocumentDiffViewport  = tree.ID(documentHits, "diff-viewport")
	hitDocumentMoveToTab     = tree.ID(documentHits, "move-to-tab")
	hitDocumentTitlebarDock  = tree.ID(documentHits, "titlebar-dock")
	hitDocumentTitlebarPin   = tree.ID(documentHits, "titlebar-pin")
	hitDocumentDetachedChip  = tree.ID(documentHits, "detached-chip")
	hitDocumentPopOut        = tree.ID(documentHits, "pop-out")
)

type fileDocumentUI struct {
	marks       []components.MarkdownCodeRun
	highlighter func(string, string, []components.CodeEditorRun) []components.CodeEditorRun
	// page is the window's page when this document is painted in a window of its
	// own (a paint not made by the shared window manager). compareView declares
	// the comparison body into it.
	page        *ui.Page
	compareView func()
	// contentBox and compare keep the room the page laid out for the editor, the
	// image and the diff; what those paint by hand goes into them.
	contentBox    ui.Box
	sourceBox     ui.Box
	markdownBox   ui.Box
	markdownModes buttongroup.Group
	code          components.CodeEditor
	codeMenu      codeeditor.Menu
	diff          components.CodeDiff
	input         app.TextInput
	// The combobox owns its open state and search. A fresh undecoded file
	// starts a new binding so even a reload can prompt once.
	encodingChoice   *string
	encodingChoices  []string
	promptEncoding   bool
	reopenEncoding   string
	reloadMenuOpen   bool
	reloadMenuAnchor ui.Box
	// lineEndingChoice and indentChoice mirror the document's format and edit
	// options into the footer's selects; the selects write them back through
	// chooseLineEnding and chooseIndent.
	lineEndingChoice  string
	lineEndingChoices []string
	indentChoice      string
	indentChoices     []string
	editorBounds      gfx.Rect
	size              gfx.Size
	picture           uiimage.State
	// saveMenuTrigger is the chevron the save menu hangs under, saveMenuDeclared
	// whether the page declared it in this paint, and saveMenuOpen whether the
	// menu is open.
	saveMenuTrigger  ui.Box
	saveMenuDeclared bool
	saveMenuOpen     bool
	tooltip          components.HoverTooltip
	// caret is the phase of the caret both views draw: the one in the editor and
	// the one in the comparison, which never shows together.
	caret components.CaretBlink
}

func (d *fileDocument) paint(canvas *gfx.Canvas, size gfx.Size) {
	defer canvas.SetReduceMotion(d.owner.beginInterfacePaint(canvas))
	if d.note != nil {
		d.paintNoteWindow(canvas, size)
		return
	}

	canvas.SetTree(&tree)
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { d.click(id) })
	}
	d.ui.size = size
	if d.ui.highlighter == nil {
		d.ui.highlighter = d.highlight
	}
	theme := d.owner.Theme()
	canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, theme.Background)
	d.windowPage().Draw(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, d.declareEditWindow)
	if d.owner.fileWindows.painting {
		d.owner.fileWindows.paintTabsScrollbar(canvas)
	}
	d.paintEditContent(canvas, theme, gfx.Rect{Width: size.Width, Height: size.Height})
}

func (d *fileDocument) paintEditContent(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect) {
	if d.image == nil {
		if d.hasMarkdownView() {
			mode := d.effectiveMarkdownMode(d.ui.size.Width - 24)
			if mode != fileMarkdownPreview && d.ui.sourceBox.Valid() {
				d.ui.editorBounds = d.ui.sourceBox.Rect()
				d.paintCodeEditor(canvas, theme, d.ui.sourceBox.Rect())
			}
			d.finishMarkdownPaint(canvas)
		} else {
			d.ui.editorBounds = d.ui.contentBox.Rect()
			d.paintCodeEditor(canvas, theme, d.ui.contentBox.Rect())
		}
	}
	d.notices.paintAt(canvas, theme, bounds, d.owner.toastPlacement.position())
	d.ui.tooltip.Paint(canvas, theme, bounds, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
}

// declareImageView gives the image view its bitmap and the drag and wheel
// gestures that zoom and pan it in place.
func (d *fileDocument) declareImageView() {
	if d.ui.picture.Pointer == nil {
		d.ui.picture.Pointer = d.ui.picture.Drag
	}
	if d.ui.picture.Scroll == nil {
		d.ui.picture.Scroll = d.ui.picture.Wheel
	}
	d.ui.picture.Bitmap(d.imageBitmap())
	uiimage.View(d.name, &d.ui.picture).Fill()
}

// imageBitmap is the immutable bitmap the image view paints for this document.
func (d *fileDocument) imageBitmap() gfx.Bitmap {
	return gfx.Bitmap{Pix: d.image.Pix, Width: d.image.Width, Height: d.image.Height, Stride: d.image.Width * 4, ID: binary.LittleEndian.Uint64(d.revision.Hash[:8]), Version: 1}
}

// windowPage is the page this paint declares its window in: the shared window's
// one page while the manager paints, else the document's own.
func (d *fileDocument) windowPage() *ui.Page {
	if d.owner.fileWindows.painting {
		return d.owner.fileWindows.editPage(&d.owner.theme, &d.owner.editMenu)
	}
	return d.documentPage()
}

// titlebarWindow is the window whose titlebar is being painted: the shared
// tab window while the manager paints it, else this document's own window.
func (d *fileDocument) titlebarWindow() *app.ContentWindow {
	if d.owner.fileWindows.painting {
		return d.owner.fileWindows.window
	}
	return d.window
}

// declareEditWindow declares the document window: the tab strip when it shares a
// window, the problem line, the room the editor takes, and the footer. What the
// editor, the image and the footer's menus paint themselves goes into the slots
// kept here.
func (d *fileDocument) declareEditWindow() {
	bounds := ui.PageBounds()
	shared := d.owner.fileWindows.painting
	ui.Column().Fill().Children(func() {
		declareDetachedTitlebar(d.owner.pal, detachedTitlebarSpec{
			icon:         lucideIcons[iconFilePen],
			title:        d.name,
			subtitle:     d.source,
			chipID:       hitDocumentDetachedChip,
			chipHint:     d.owner.messages.ModuleWindows.DragChipHint,
			pinID:        hitDocumentTitlebarPin,
			pinHint:      d.owner.messages.ModuleWindows.Pin,
			unpinHint:    d.owner.messages.ModuleWindows.Unpin,
			pinned:       pinnedContentWindow(d.titlebarWindow()),
			onPin:        func() { toggleContentWindowPinned(d.titlebarWindow()) },
			dockID:       hitDocumentTitlebarDock,
			dockHint:     d.owner.messages.ModuleWindows.DockBack,
			dockDisabled: d.closePending() || d.owner.fileWindows.closingAll,
			onDock:       func() { d.owner.moveDocumentToTab(d) },
		})
		d.declareEditBody(bounds, shared)
	})
	d.declareEditOverlays()
	// A note that could not be saved asks in this window too, not only in the
	// workbench window behind it.
	d.owner.declareNoteExit()
}

// Both document hosts anchor their menus after the editor body has laid out the
// footer and keep the dialogs outside that body's clip.
func (d *fileDocument) declareEditOverlays() {
	d.declareSaveMenu()
	d.declareReloadMenu()
	if d.confirm != "" {
		d.declareConfirmation()
	}
}

// The source canvas paints into this slot after layout. Name the same input
// for pointer and keyboard invocation without adding another tab stop.
func (d *fileDocument) declareCodeMenu(box ui.Box) {
	if !d.ready || d.confirm != "" || d.owner.noteExit != nil || d.comparison.active {
		return
	}
	labels := d.owner.messages.CodeEditor
	menu := &d.ui.codeMenu
	menu.Labels = codeeditor.MenuLabels{Undo: labels.Undo, Redo: labels.Redo, ToggleComment: labels.ToggleComment, Indent: labels.Indent, Outdent: labels.Outdent}
	menu.ReadOnly = !d.canEditCode()
	menu.FilterPaste = documentInputText
	if d.edit.findOpen || d.edit.goOpen {
		ui.PopupLayer(popupLayer)
	}
	menu.Declare(box.LabelFor(hitDocumentInput), &d.ui.code, &d.editor)
}

func documentInputText(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
}

// Resolve the active comparison warning at paint time, without replacing an
// unrelated document error or storing a translation across language changes.
func (d *fileDocument) visibleProblem() string {
	if d.problem == "" && d.comparison.active && d.comparison.oversized {
		return d.owner.messages.FileWindow.CompareLimit
	}
	return d.problem
}

func (d *fileDocument) declareEditBody(bounds gfx.Rect, shared bool) {
	theme, m := d.owner.Theme(), d.owner.messages.FileWindow
	d.ui.saveMenuTrigger, d.ui.saveMenuDeclared = ui.Box{}, false
	d.ui.reloadMenuAnchor = ui.Box{}
	d.ui.sourceBox, d.ui.markdownBox = ui.Box{}, ui.Box{}
	contentWidth := max(0, bounds.Width-24)
	ui.Column().Grow(1).Shrink(1).Pad(12).Gap(8).Children(func() {
		if shared {
			d.owner.fileWindows.declareTabsSection(bounds.Width)
			ui.Divider().Background(theme.Border)
		}
		d.declareLocationRow()
		problem := d.visibleProblem()
		if problem == "" && d.endpointWarning {
			problem = m.EndpointStale
		}
		if problem == "" && d.comparison.limitRejected {
			problem = m.CompareLimit
		}
		if problem != "" {
			ui.Paragraph(problem, 4).FontSize(theme.Metrics.FontSizeS).Color(theme.Danger).LineHeight(18)
		}
		ui.Column().FillWidth().Grow(1).MinHeight(64).Pad(1).Radius(radius.control).
			Border(1, d.owner.pal.line).Background(d.owner.pal.surface).Children(func() {
			if d.hasMarkdownView() {
				d.declareMarkdownContent(d.effectiveMarkdownMode(contentWidth))
			} else if d.image != nil {
				d.ui.contentBox = ui.Slot().Grow(1).MinHeight(64).FillWidth().Children(func() {
					d.declareImageView()
				})
			} else {
				d.ui.contentBox = ui.Slot().Grow(1).MinHeight(64).FillWidth()
				d.declareCodeMenu(d.ui.contentBox)
			}
		})
		markdownMode := d.effectiveMarkdownMode(contentWidth)
		showCodeControls := d.image == nil && d.ready && (!d.hasMarkdownView() || markdownMode != fileMarkdownPreview)
		// Even an undecoded or Markdown preview footer carries the format
		// selects and actions. Reserve space for them in every editor mode.
		singleRow := fileFooterSingleRowMinWidth
		if d.owner.language == i18n.Russian {
			singleRow = 1440
		}
		if d.image == nil && (contentWidth < singleRow || d.owner.language == i18n.Russian && d.endpointStale) {
			// At minimum width, keep the format choices separate so neither
			// the wrap control nor the save menu can run off the right edge.
			stack := d.owner.language == i18n.Russian && (contentWidth < 920 || d.endpointStale)
			ui.Column().FillWidth().Gap(6).Shrink(0).Children(func() {
				// A web tab can be narrower than the minimum detached window.
				if stack && contentWidth < 524 {
					ui.Flow().FillWidth().Gap(8).LineGap(6).Items(ui.Center).Children(func() {
						d.declareEncoding(bounds)
						d.declareLineEnding()
						d.declareIndent()
					})
					ui.Row().FillWidth().Height(22).Gap(8).Items(ui.Center).Children(func() {
						d.declareFooterProgress()
						d.declareFooterStatus()
					})
					ui.Flow().FillWidth().Gap(8).LineGap(6).Items(ui.Center).Justify(ui.End).Children(func() {
						if showCodeControls {
							d.declareCodeFooterControls()
						}
						d.declareMarkdownModeSwitch()
						d.declareFooterActions()
					})
					return
				}
				if stack {
					ui.Row().FillWidth().Height(32).Gap(8).Items(ui.Center).Children(func() {
						d.declareEncoding(bounds)
						d.declareLineEnding()
						d.declareIndent()
					})
				}
				ui.Row().FillWidth().Height(32).Gap(8).Items(ui.Center).Children(func() {
					d.declareFooterProgress()
					d.declareFooterStatus()
					if !stack {
						d.declareLineEnding()
						d.declareIndent()
					}
					if showCodeControls {
						d.declareCodeFooterControls()
					}
				})
				ui.Row().FillWidth().Height(32).Gap(8).Items(ui.Center).Children(func() {
					if !stack {
						d.declareEncoding(bounds)
					}
					d.declareMarkdownModeSwitch()
					ui.Slot().Grow(1)
					d.declareFooterActions()
				})
			})
		} else {
			ui.Row().Height(32).Gap(8).Items(ui.Center).Children(func() {
				if d.image == nil {
					d.declareEncoding(bounds)
					d.declareLineEnding()
					d.declareIndent()
				}
				d.declareMarkdownModeSwitch()
				d.declareFooterProgress()
				d.declareFooterStatus()
				if d.image != nil {
					d.pageButton("fit", hitDocumentFit, m.Fit).Small().Outline()
					d.pageButton("actual", hitDocumentActual, m.Actual).Small().Outline()
					d.pageButton("zoom-out", hitDocumentZoomOut, "−").Small().Outline()
					d.pageButton("zoom-in", hitDocumentZoomIn, "+").Small().Outline()
				}
				if showCodeControls {
					d.declareCodeFooterControls()
				}
				d.declareFooterActions()
			})
		}
	})
}

// locationFolder is the folder the document is in, which is what the location
// row shows: the file's own name is the window title, so cutting a long folder
// at its end never hides the name. The whole path stays in the row's hint.
func (d *fileDocument) locationFolder() string {
	dir := path.Dir(filepath.ToSlash(d.location))
	if d.local {
		dir = filepath.Dir(d.location)
	}
	if dir == "." || dir == "" {
		return d.location
	}
	return dir
}

// declareLocationRow declares a single-line row with the folder of the active
// document above the editor, so the path reads without hovering. When hosted
// in a main-window tab, it also holds the top-right button to pop the document
// back out into a separate window.
func (d *fileDocument) declareLocationRow() {
	showPopOut := d.inMainTab && d.owner.options.OpenContentWindow != nil
	if d.location == "" && !showPopOut {
		return
	}
	theme := d.owner.Theme()
	folder := d.locationFolder()
	height := float32(20)
	if showPopOut {
		height = barTabHeight
	}
	ui.Row().FillWidth().Height(height).Gap(8).Shrink(0).Items(ui.Center).Children(func() {
		if d.location != "" {
			ui.Text(folder).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).
				Ellipsis().LineHeight(20).Grow(1).Shrink(1).MinWidth(0).
				HitWith(hitDocumentPath, folder, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: d.location})
		} else {
			ui.Spacer()
		}
		if showPopOut {
			declareDocumentActionButton(d.owner.pal, hitDocumentPopOut, icons.ExternalLink, d.owner.messages.FileWindow.PopOutWindow, barTabHeight, d.closePending())
		}
	})
}

// declareEncoding declares the footer's encoding select: a label and the page's
// drop-down, whose value is the document's encoding, empty for Automatic.
func (d *fileDocument) declareEncoding(bounds gfx.Rect) {
	theme, m := d.owner.Theme(), d.owner.messages.FileWindow
	if d.ui.encodingChoice == nil || d.ui.promptEncoding {
		d.ui.encodingChoice = new(string)
	}
	*d.ui.encodingChoice = d.format.Encoding
	if d.ui.encodingChoices == nil {
		d.ui.encodingChoices = append([]string{""}, filecontent.Encodings...)
	}
	// Automatic detection has already failed for an undecoded file.
	choices := d.ui.encodingChoices
	if !d.ready {
		choices = filecontent.Encodings
	}
	width := min(220, bounds.Width*.4)
	if d.owner.language == i18n.Russian {
		width = min(220, max(0, bounds.Width-24))
	}
	ui.Row().Width(width).Height(32).Gap(4).Items(ui.Center).Shrink(0).Children(func() {
		label := ui.Text(m.Encoding + ":").FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).LineHeight(22).Shrink(0)
		selector := ui.Combobox(d.ui.encodingChoice, choices, d.encodingLabel, m.Encoding).Placeholder(m.Auto).
			Empty(d.owner.messages.HostEncodingsEmpty).Height(32).Grow(1).
			Disabled(d.busy || d.comparison.active)
		label.Label(m.Encoding).LabelFor(selector.N().ID)
		if d.owner.language == i18n.Russian {
			selector.Basis(0).MinWidth(0).Shrink(1)
		}
		if d.ui.promptEncoding {
			selector.InitiallyOpen(true)
			d.ui.promptEncoding = false
		}
		// Enter commits on a keyboard repaint. ui.After only delivers
		// callbacks from pointer and click paints.
		if selector.Changed() {
			d.chooseEncoding(*d.ui.encodingChoice)
		}
	})
}

// saving reports whether the document is currently waiting on an in-flight save
// to local disk or the remote server.
func (d *fileDocument) saving() bool {
	return d.busy && (d.comparison.saving || d.saveInFlight)
}

// declareFooterProgress declares the spinner the footer shows while the
// document is waiting on a save, reload or server read: the status text alone
// read as if the work had already finished. The files panel's status row shows
// the same spinner for its busy state.
func (d *fileDocument) declareFooterProgress() {
	if d.busy {
		ui.Spinner().Size(16, 16).Shrink(0)
	}
}

func (d *fileDocument) declareFooterStatus() {
	theme := d.owner.Theme()
	status := d.footerStatus()
	statusColor := theme.MutedForeground
	if d.busy {
		statusColor = theme.Foreground
	}
	ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(statusColor).Ellipsis().LineHeight(22).Grow(1).Shrink(1).MinWidth(0).
		HitWith(hitDocumentStatus, status, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: status})
}

func (d *fileDocument) declareCodeFooterControls() {
	d.declareDocumentLanguage()
	if d.canFormatConfig() {
		d.pageButton("format", hitDocumentFormat, d.owner.messages.CodeEditor.Format).Small().Outline().Disabled(!d.canEditCode())
	}
	wrap := d.owner.messages.CodeEditor.WrapOn
	if d.edit.noWrap {
		wrap = d.owner.messages.CodeEditor.WrapOff
	}
	d.pageButton("wrap", hitDocumentWrap, wrap).Small().Outline()
}

func (d *fileDocument) declareFooterActions() {
	m := d.owner.messages.FileWindow
	reloadDisabled := d.busy || d.comparison.active || d.endpointStale
	if d.ready && d.image == nil && !d.sourceFormat.BOM {
		d.ui.reloadMenuAnchor = ui.SplitButton(ui.SplitButtonSpec{
			PrimaryID: hitDocumentReload, MenuID: hitDocumentReloadMenu,
			Label: m.Reload, MenuLabel: m.ReloadOptions,
			Hint: m.Reload, MenuHint: m.ReloadOptions,
			Icon: lucideIcons[iconChevronDown], Open: d.ui.reloadMenuOpen,
		}).Small().Outline().Height(32).Disabled(reloadDisabled)
	} else {
		d.ui.reloadMenuOpen = false
		d.pageButton("reload", hitDocumentReload, m.Reload).Small().Outline().Disabled(reloadDisabled)
	}
	if d.endpointStale {
		d.pageButton("save-as", hitDocumentSaveAs, m.SaveAs).Small().Disabled(d.busy || !d.ready)
	}
	if d.image == nil {
		disabled := d.busy || !d.ready || !d.dirty() || d.comparison.active || d.endpointStale || (d.view != nil && d.view.reverifyPending)
		if d.local {
			saveLabel := m.Save
			if d.saving() {
				saveLabel = m.Saving
			}
			d.pageButton("save", hitDocumentSave, saveLabel).Small().Disabled(disabled)
		} else {
			d.declareSaveSplit(disabled)
		}
	}
}

// encodingLabel names one choice of the encoding select.
func (d *fileDocument) encodingLabel(name string) string {
	if name == "" {
		return d.owner.messages.FileWindow.Auto
	}
	return name
}

// declareLineEnding declares the footer's line ending select: the break the
// document's lines save with, LF, CRLF or CR. A document whose breaks are
// mixed shows a Mixed choice, so picking LF or CRLF unifies it in one step.
func (d *fileDocument) declareLineEnding() {
	m := d.owner.messages.FileWindow
	if d.ui.lineEndingChoices == nil {
		d.ui.lineEndingChoices = []string{"\n", "\r\n", "\r"}
	}
	choices := d.ui.lineEndingChoices
	choice := d.lineEndingState()
	if !d.ready {
		// An undecoded document has no lines to report; it shows the default.
		choice = "\n"
	}
	if choice == "" {
		choice = "mixed"
		choices = append(slices.Clone(choices), "mixed")
	}
	if d.ui.lineEndingChoice != choice {
		d.ui.lineEndingChoice = choice
	}
	width := float32(88)
	if d.owner.language == i18n.Russian {
		width = 144
	}
	selector := ui.Select(&d.ui.lineEndingChoice, choices, d.lineEndingLabel).
		Label(m.LineEnding).Width(width).Height(32).
		Disabled(d.busy || !d.ready || d.comparison.active)
	if selector.Changed() {
		ending := d.ui.lineEndingChoice
		ui.After(func() { d.chooseLineEnding(ending) })
	}
}

// lineEndingLabel names one choice of the line ending select.
func (d *fileDocument) lineEndingLabel(ending string) string {
	switch ending {
	case "\r\n":
		return "CRLF"
	case "\r":
		return "CR"
	case "mixed":
		return d.owner.messages.FileWindow.MixedLineEnding
	}
	return "LF"
}

// declareIndent declares the footer's indentation select: Tabs or a number of
// spaces per indent. A width the document's own detection produced that is not
// one of the presets joins the choices, so the select never invents a value.
func (d *fileDocument) declareIndent() {
	m := d.owner.messages.FileWindow
	choice := "tab"
	if !d.edit.options.HardTabs {
		// A document that never decoded carries zero options; it shows the
		// default four spaces instead of a width of one.
		width := d.edit.options.TabWidth
		if width < 1 {
			width = 4
		}
		choice = strconv.Itoa(width)
	}
	if d.ui.indentChoice != choice {
		d.ui.indentChoice = choice
	}
	if d.ui.indentChoices == nil {
		d.ui.indentChoices = []string{"tab", "2", "4", "8"}
	}
	choices := d.ui.indentChoices
	if !slices.Contains(choices, choice) {
		choices = append(slices.Clone(choices), choice)
		sort.Strings(choices)
	}
	width := float32(112)
	if d.owner.language == i18n.Russian {
		width = 144
	}
	selector := ui.Select(&d.ui.indentChoice, choices, d.indentLabel).
		Label(m.Indentation).Width(width).Height(32).
		Disabled(d.busy || !d.ready || d.comparison.active)
	if selector.Changed() {
		picked := d.ui.indentChoice
		ui.After(func() { d.chooseIndent(picked) })
	}
}

// indentLabel names one choice of the indentation select.
func (d *fileDocument) indentLabel(choice string) string {
	code := d.owner.messages.CodeEditor
	if choice == "tab" {
		return code.IndentTabs
	}
	width, err := strconv.Atoi(choice)
	if err != nil {
		return choice
	}
	return fmt.Sprintf(code.IndentSpaces, width)
}

// declareSaveSplit declares the remote save action and the chevron that opens
// the action beside it as one split button: the halves share a surface, only the
// group's outer corners are rounded, and a hairline separates them. Both halves
// keep the application's own identities, so the central dispatcher handles their
// clicks.
func (d *fileDocument) declareSaveSplit(disabled bool) {
	m := d.owner.messages.FileWindow
	label := m.Save
	if d.saving() {
		label = m.Saving
	}
	width := float32(112)
	if d.owner.language == i18n.Russian {
		width = 152 // Leave room for the localized saving label in either mode.
	}
	if d.owner.options.OpenContentWindow == nil {
		// Without content windows there is no compare window to open, so the
		// remote save is a single button with no actions menu.
		d.ui.saveMenuOpen = false
		d.ui.saveMenuDeclared = false
		ui.Button(label).Primary().Small().Width(width).Height(32).Disabled(disabled).Hit(hitDocumentSave, label)
		return
	}
	save := ui.SplitButton(ui.SplitButtonSpec{
		PrimaryID: hitDocumentSave, MenuID: hitDocumentSaveMenu,
		Label: label, MenuLabel: m.SaveOptions,
		Hint: label, MenuHint: m.SaveOptions,
		Icon: lucideIcons[iconChevronDown], Open: d.ui.saveMenuOpen,
	}).Small().Width(width).Height(32)
	save = save.Disabled(disabled)
	d.ui.saveMenuTrigger = save
	d.ui.saveMenuDeclared = true
}

// declareSaveMenu declares the open save menu under the chevron: the actions
// that work on the server's copy of the document.
func (d *fileDocument) declareSaveMenu() {
	if !d.ui.saveMenuOpen || !d.ui.saveMenuDeclared {
		return
	}
	m := d.owner.messages.FileWindow
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitDocumentCompare, Label: m.CompareSave, Icon: lucideIcons[iconColumns2]})
	ui.Menu(d.ui.saveMenuTrigger, &d.ui.saveMenuOpen, func(menu *ui.MenuItems) {
		menu.WidthRange(184, 184)
		rows.declare(d.owner.after, menu, func(id gfx.ID) { d.click(id) })
	})
}

func (d *fileDocument) declareReloadMenu() {
	if !d.ui.reloadMenuOpen {
		return
	}
	m := d.owner.messages.FileWindow
	var rows menuRows
	rows.add(components.ContextMenuItem{
		ID: hitDocumentReopenMenu, Label: m.ReopenEncoding + "…", Disabled: !d.canReopenEncoding(),
	})
	ui.Menu(d.ui.reloadMenuAnchor, &d.ui.reloadMenuOpen, func(menu *ui.MenuItems) {
		rows.declare(d.owner.after, menu, func(id gfx.ID) { d.click(id) })
	})
}

// pageButton is a footer button of the page, named by key so its identity does
// not move when a neighbouring control comes or goes. Its click is the page's,
// handled after the paint that delivered it.
func (d *fileDocument) pageButton(key string, id gfx.ID, label string) ui.Box {
	ui.Key(key)
	button := ui.Button(label)
	if button.Clicked() {
		ui.After(func() { d.click(id) })
	}
	return button
}

func (d *fileDocument) paintComparison(canvas *gfx.Canvas, size gfx.Size) {
	defer canvas.SetReduceMotion(d.owner.beginInterfacePaint(canvas))
	canvas.SetTree(&tree)
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { d.clickComparison(id) })
	}
	uiState := &d.comparison.ui
	uiState.size = size
	if uiState.highlighter == nil {
		uiState.highlighter = d.highlightComparison
	}
	theme, m := d.owner.Theme(), d.owner.messages.FileWindow
	canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, theme.Background)
	d.comparisonPage().Draw(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, uiState.compareView)

	uiState.editorBounds = uiState.contentBox.Rect()
	value := d.editor.String()
	selection := d.editor.Selection()
	caret := d.editor.ByteOffset(d.editor.Caret())
	focused := canvas.Focused() == hitDocumentInput
	showCaret := false
	if focused && selection.Start == selection.End {
		showCaret = uiState.caret.Lit(canvas, caret)
	} else {
		uiState.caret.Rest()
	}
	snapshot := components.CodeDiffSnapshot{
		Result: d.comparison.result, ID: hitDocumentInput, Label: m.DiffLabel,
		Value: value, Language: d.syntaxLanguage(), Highlight: uiState.highlighter,
		AddedColor: theme.Success, RemovedColor: theme.Danger,
		FontSize: d.owner.terminalFontSize, MonoFace: d.owner.terminalFontFace, TabWidth: d.edit.options.TabWidth,
		Disabled: d.busy || d.comparison.loading || d.comparison.confirm, Focused: focused,
		ShowCaret:      showCaret,
		Caret:          caret,
		SelectionStart: d.editor.ByteOffset(selection.Start), SelectionEnd: d.editor.ByteOffset(selection.End),
		CaretColor:          d.owner.pal.cursor,
		VerticalScrollbarID: hitDocumentDiffScroll, HorizontalScrollbarID: hitDocumentDiffScrollX,
		ViewportID: hitDocumentDiffViewport,
	}
	fontSize := d.owner.terminalFontSize
	if fontSize <= 0 {
		fontSize = theme.Metrics.FontSizeM
	}
	cellWidth, _ := canvas.MonoCellSize(fontSize, d.owner.terminalFontFace)
	if uiState.contentBox.Rect().Width < 2*(40*cellWidth+72) {
		snapshot.Layout = components.CodeDiffStacked
	}
	if marked, ok := d.editor.Composition(); ok {
		snapshot.CompositionStart = d.editor.ByteOffset(marked.Start)
		snapshot.CompositionEnd = d.editor.ByteOffset(marked.End)
	}
	uiState.diff.Paint(canvas, theme, uiState.contentBox.Rect(), snapshot)
	uiState.tooltip.Paint(canvas, theme, gfx.Rect{Width: size.Width, Height: size.Height}, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
}

// comparisonPage is the page that lays out the comparison window's body. It
// lives with the comparison's UI so a window opened for one document keeps its
// own page.
func (d *fileDocument) comparisonPage() *ui.Page {
	uiState := &d.comparison.ui
	if uiState.page == nil {
		uiState.compareView = d.declareComparisonWindow
		uiState.page = ui.NewPage(ui.PageConfig{
			Tree: &tree, Root: fmt.Sprintf("file-comparison-%d", fileWindowPageSeq.Add(1)), Theme: &d.owner.theme, EditMenu: &d.owner.editMenu, View: uiState.compareView,
		})
	}
	return uiState.page
}

// declareComparisonWindow declares the comparison window: the file's name, the
// version counts and the room the diff takes, with the actions under it. The
// buttons keep their application identities and are painted after the page.
func (d *fileDocument) declareComparisonWindow() {
	uiState := &d.comparison.ui
	theme, m := *ui.PageTheme(), d.owner.messages.FileWindow
	uiState.contentBox = ui.Box{}
	ui.Column().Fill().Children(func() {
		declareWindowTitlebar(d.owner.pal, m.CompareSave, d.name)
		ui.Column().Grow(1).Shrink(1).Pad(12).Gap(8).Children(func() {
			ui.Text(d.name).FontSize(18).Bold().Color(theme.Foreground).Ellipsis().LineHeight(32).
				HitWith(hitDocumentLocation, d.name, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: d.source + " · " + d.location})
			if problem := d.visibleProblem(); problem != "" {
				ui.Paragraph(problem, 4).FontSize(theme.Metrics.FontSizeS).Color(theme.Danger).LineHeight(18)
			}
			ui.Row().Height(28).Gap(10).Items(ui.Center).Children(func() {
				ui.Text(m.ServerVersion).Grow(1).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(theme.MutedForeground).Ellipsis()
				ui.Text(fmt.Sprintf(m.CompareAddedRemoved, d.comparison.result.Stats.Added, d.comparison.result.Stats.Removed)).
					FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis()
				ui.Text(m.LocalVersion).Grow(1).TextEnd().FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(theme.MutedForeground).Ellipsis()
			})
			if d.comparison.result.Stats.Coarse {
				ui.Text(m.CompareCoarse).FontSize(theme.Metrics.FontSizeS).Color(d.owner.pal.warning).Ellipsis()
			}
			ui.Column().FillWidth().Grow(1).MinHeight(64).Pad(1).Radius(radius.control).
				Border(1, d.owner.pal.line).Background(d.owner.pal.surface).Children(func() {
				uiState.contentBox = ui.Slot().Grow(1).MinHeight(64).FillWidth()
			})
			ui.Row().Height(32).Gap(8).Items(ui.Center).Children(func() {
				d.declareFooterProgress()
				status := d.comparisonStatus()
				statusColor := theme.MutedForeground
				if d.busy {
					statusColor = theme.Foreground
				}
				ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(statusColor).Ellipsis().LineHeight(22).Grow(1).
					HitWith(hitDocumentStatus, status, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: status})
				if d.comparison.conflict {
					ui.Button(m.CompareRetry).Small().Outline().Hit(hitDocumentCompareRetry, m.CompareRetry).Disabled(d.busy)
				}
				ui.Button(m.ReturnToEdit).Small().Outline().Hit(hitDocumentReturnToEdit, m.ReturnToEdit).Disabled(d.busy || d.comparison.saving)
				saveLabel := m.Save
				if d.comparison.saving {
					saveLabel = m.Saving
				}
				ui.Button(saveLabel).Primary().Small().Hit(hitDocumentConfirmUpload, saveLabel).Disabled(!d.canUploadComparison())
			})
		})
	})
	if d.comparison.confirm {
		d.declareComparisonConfirmation()
	}
}

func (d *fileDocument) footerStatus() string {
	m := d.owner.messages.FileWindow
	if d.image != nil {
		return fmt.Sprintf("%s · %d × %d · %s", strings.ToUpper(d.image.Format), d.image.Width, d.image.Height, m.ReadOnly)
	}
	var status string
	if d.status != nil && d.status != &d.owner.messages.FileWindow.Ready {
		status = *d.status
	}
	if d.hasMarkdownView() && d.effectiveMarkdownMode(d.ui.size.Width-24) == fileMarkdownPreview {
		if d.dirty() && !d.busy {
			status = m.Dirty
		}
		if status == "" {
			return m.Preview
		}
		return m.Preview + " · " + status
	}
	if d.dirty() && !d.busy {
		status = m.Dirty
	}
	if !d.ready {
		return status
	}
	// The line ending and indentation have their own selects in the footer, so
	// the status text carries the caret position and the save state only.
	position := d.positionStatus()
	if status == "" {
		return position
	}
	if d.busy {
		return status + " · " + position
	}
	return position + " · " + status
}

func (d *fileDocument) comparisonStatus() string {
	m := d.owner.messages.FileWindow
	switch {
	case d.comparison.saving:
		return m.SavingChanges
	case d.comparison.loading:
		return m.Comparing
	case d.comparison.conflict:
		return m.CompareConflict
	case d.comparison.oversized:
		return m.CompareLimit
	case d.comparison.pending:
		return m.CompareUpdating
	case d.comparison.result.Stats.Added+d.comparison.result.Stats.Removed == 0:
		return m.CompareEqual
	default:
		return m.CompareReady
	}
}

// declareComparisonConfirmation declares the comparison window's confirmation
// before its changes are written to the server.
func (d *fileDocument) declareComparisonConfirmation() {
	m := d.owner.messages.FileWindow
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SaveConfirmFinalTitle, Description: m.SaveConfirmFinalDescription, Width: 512, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDocumentCancel, InitialFocusID: hitDocumentCancel, NoClose: true,
	})
	dialog.Footer(func() {
		// The alert dialog these replace gave both actions a 72px least width
		// and the small button height.
		ui.Button(m.Cancel).Small().Outline().MinWidth(72).Hit(hitDocumentCancel, m.Cancel)
		ui.Button(m.Save).Primary().Small().MinWidth(72).Hit(hitDocumentUploadConfirm, m.Save)
	})
}

// declareConfirmation declares the question the document asks before it is
// reopened, reloaded, closed or saved over the server's copy.
func (d *fileDocument) declareConfirmation() {
	m := d.owner.messages.FileWindow
	if d.confirm == "reopen-encoding" {
		dialog := ui.Dialog(ui.DialogSpec{
			Title: m.ReopenEncoding, Width: 360, Layer: dialogLayer,
			Scope: dialogScope, CloseID: hitDocumentCancel, NoClose: true,
		})
		dialog.Body(func() {
			ui.Combobox(&d.ui.reopenEncoding, filecontent.Encodings, nil, m.Encoding).
				FillWidth().Empty(d.owner.messages.HostEncodingsEmpty)
		})
		dialog.Footer(func() {
			ui.Button(m.Cancel).Small().Outline().MinWidth(72).Hit(hitDocumentCancel, m.Cancel)
			ui.Button(m.Reopen).Primary().Small().MinWidth(72).
				Disabled(d.ui.reopenEncoding == d.sourceFormat.Encoding).
				Hit(hitDocumentReopenEncoded, m.Reopen)
		})
		return
	}
	if d.confirm == "conflict" {
		title, description := m.ConflictRemoteTitle, fmt.Sprintf(m.ConflictRemoteDescriptionFmt, d.name)
		reloadLabel := m.ConflictReloadRemote
		if d.local {
			title, description = m.ConflictLocalTitle, fmt.Sprintf(m.ConflictLocalDescriptionFmt, d.name)
			reloadLabel = m.ConflictReloadLocal
		}
		dialog := ui.Dialog(ui.DialogSpec{
			Title: title, Description: description, Width: 520, Layer: dialogLayer,
			Scope: dialogScope, CloseID: hitDocumentCancel, InitialFocusID: hitDocumentCancel, NoClose: true,
		})
		dialog.Footer(func() {
			keep := components.ButtonAction{ID: hitDocumentCancel, Label: m.ConflictKeepLocal, Variant: components.ButtonDefault}
			reload := components.ButtonAction{ID: hitDocumentDiscard, Label: reloadLabel, Variant: components.ButtonDanger}
			if d.local {
				d.owner.dialogActionFooterSmall(keep,
					components.ButtonAction{ID: hitDocumentSaveAs, Label: m.SaveAs, Variant: components.ButtonDefault},
					reload)
				return
			}
			if d.owner.options.OpenContentWindow == nil {
				d.owner.dialogActionFooterSmall(keep, reload)
				return
			}
			d.owner.dialogActionFooterSmall(keep,
				components.ButtonAction{ID: hitDocumentCompare, Label: m.CompareSave, Variant: components.ButtonDefault},
				reload)
		})
		return
	}
	if d.confirm == "reload" {
		dialog := ui.Dialog(ui.DialogSpec{
			Title: m.ConfirmTitle, Description: m.ConfirmReload, Width: 512, Layer: dialogLayer,
			Scope: dialogScope, CloseID: hitDocumentCancel, InitialFocusID: hitDocumentCancel, NoClose: true,
		})
		dialog.Footer(func() {
			// The alert dialog this replaces gave both actions a 72px least width
			// and the small button height.
			ui.Button(m.Cancel).Small().Outline().MinWidth(72).Hit(hitDocumentCancel, m.Cancel)
			ui.Button(m.Discard).Small().Danger().MinWidth(72).Hit(hitDocumentDiscard, m.Discard)
		})
		return
	}
	if d.confirm == "save" {
		dialog := ui.Dialog(ui.DialogSpec{
			Title: m.SaveConfirmTitle, Description: m.SaveConfirmDescription, Width: 500, Layer: dialogLayer,
			Scope: dialogScope, CloseID: hitDocumentCancel, InitialFocusID: hitDocumentCancel, NoClose: true,
		})
		dialog.Footer(func() {
			d.owner.dialogActionFooterSmall(components.ButtonAction{ID: hitDocumentCancel, Label: m.Cancel, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitDocumentSaveDirect, Label: m.SaveDirect},
			)
		})
		return
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.ConfirmTitle, Description: m.ConfirmClose, Width: 460, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDocumentCancel, InitialFocusID: hitDocumentCancel, NoClose: true,
	})
	dialog.Footer(func() {
		if d.endpointStale {
			d.owner.dialogActionFooterSmall(components.ButtonAction{ID: hitDocumentDiscard, Label: m.Discard, Variant: components.ButtonDanger},
				components.ButtonAction{ID: hitDocumentCancel, Label: m.Cancel, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitDocumentSaveAs, Label: m.SaveAs},
			)
			return
		}
		d.owner.dialogActionFooterSmall(components.ButtonAction{ID: hitDocumentDiscard, Label: m.Discard, Variant: components.ButtonDanger},
			components.ButtonAction{ID: hitDocumentCancel, Label: m.Cancel, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitDocumentSaveClose, Label: m.SaveClose},
		)
	})
}
func (d *fileDocument) click(id gfx.ID) {
	if d.owner.clickNoteExit(id) {
		return
	}
	// Dock-back and pin from the custom titlebar are handled once by
	// declareDetachedTitlebar's btn.Clicked().
	if id == hitDocumentTitlebarDock || id == hitDocumentTitlebarPin {
		return
	}
	if id == hitDocumentMoveToTab {
		d.owner.moveDocumentToTab(d)
		return
	}
	if id == hitDocumentPopOut {
		d.owner.popOutDocumentTab(d)
		return
	}
	if !d.inMainTab && d.owner.fileWindows.clickTab(id) {
		return
	}
	if d.note != nil {
		d.clickNoteWindow(id)
		return
	}
	if d.notices.click(id) {
		return
	}
	if d.confirm != "" {
		switch id {
		case hitDocumentCancel:
			cancelClose := d.closeCanceled
			conflict := d.confirm == "conflict"
			if d.confirm == "close" {
				d.closeCanceled = nil
			}
			d.confirm = ""
			if conflict {
				d.clearEditProblem()
			}
			d.confirmCloseAfter = false
			d.allowClose = nil
			d.afterClosed = nil
			d.closeAfter = false
			if cancelClose != nil {
				cancelClose()
			}
		case hitDocumentReopenEncoded:
			if d.confirm == "reopen-encoding" && d.canReopenEncoding() && d.ui.reopenEncoding != d.sourceFormat.Encoding {
				d.confirm = ""
				d.reinterpretEncoding(d.ui.reopenEncoding)
			}
		case hitDocumentSaveClose:
			d.saveDirect(true)
		case hitDocumentSaveAs:
			d.saveAs(d.confirm == "close")
		case hitDocumentSaveDirect:
			closeAfter := d.confirmCloseAfter
			d.confirm = ""
			d.confirmCloseAfter = false
			d.saveDirect(closeAfter)
		case hitDocumentCompare:
			if d.confirm == "conflict" && d.beginComparison() {
				d.confirm = ""
			}
		case hitDocumentDiscard:
			if d.confirm == "conflict" {
				d.reload()
				return
			}
			if d.confirm == "reload" {
				d.reload()
			} else {
				d.closeAllowed()
			}
		}
		return
	}
	if d.clickCode(id) {
		return
	}
	if d.clickMarkdown(id) {
		return
	}
	switch {
	case id == hitDocumentSave:
		d.requestSave(false)
	case id == hitDocumentSaveAs:
		d.saveAs(false)
	case id == hitDocumentSaveMenu:
		if !d.busy && d.ready && d.dirty() && !d.comparison.active && !d.endpointStale && (d.view == nil || !d.view.reverifyPending) {
			d.ui.saveMenuOpen = !d.ui.saveMenuOpen
		}
	case id == hitDocumentCompare:
		d.ui.saveMenuOpen = false
		d.beginComparison()
	case id == hitDocumentReloadMenu:
		d.ui.reloadMenuOpen = !d.ui.reloadMenuOpen
	case id == hitDocumentReopenMenu:
		d.ui.reloadMenuOpen = false
		if d.canReopenEncoding() {
			d.ui.reopenEncoding = d.sourceFormat.Encoding
			d.confirm = "reopen-encoding"
		}
	case id == hitDocumentReload:
		if d.comparison.active {
			return
		}
		if d.dirty() {
			d.confirm = "reload"
		} else {
			d.reload()
		}
	case id == hitDocumentFit:
		d.ui.picture.Fit()
	case id == hitDocumentActual:
		d.ui.picture.Actual().Pan(gfx.Point{})
	case id == hitDocumentZoomIn:
		d.ui.picture.ZoomBy(1.25)
	case id == hitDocumentZoomOut:
		d.ui.picture.ZoomBy(.8)
	}
}

func (d *fileDocument) clickComparison(id gfx.ID) {
	if d.comparison.confirm {
		switch id {
		case hitDocumentCancel:
			d.comparison.confirm = false
			d.comparison.ui.tooltip = components.HoverTooltip{}
		case hitDocumentUploadConfirm:
			d.uploadComparison()
		}
		return
	}
	switch id {
	case hitDocumentReturnToEdit:
		d.cancelComparison()
	case hitDocumentCompareRetry:
		d.refreshComparison()
	case hitDocumentConfirmUpload:
		d.confirmComparisonUpload()
	}
}

func (d *fileDocument) refreshComparison() {
	if d.busy || !d.comparison.active || d.worker == nil {
		return
	}
	if !fileDiffWithinLimit(d.editor.String()) {
		d.comparison.oversized = true
		d.notices.show(d.name, d.owner.messages.FileWindow.CompareLimit, components.ToastWarning)
		d.invalidateWindows()
		return
	}
	c := &d.comparison
	c.loading = true
	c.pending = false
	c.conflict = false
	c.oversized = false
	c.saving = false
	c.confirm = false
	c.generation++
	d.busy = true
	d.problem = ""
	d.status = &d.owner.messages.FileWindow.Comparing
	if !d.worker.ReadDocument(d.location) {
		d.busy = false
		c.loading = false
		c.conflict = true
		d.status = &d.owner.messages.SFTPUnavailable
		d.problem = *d.status
		d.notices.show(d.name, d.problem, components.ToastError)
	}
	d.invalidateWindows()
}

func (d *fileDocument) textInput(context app.TextInputContext) *app.TextInput {
	if d.owner.noteExit != nil {
		return nil
	}
	if d.note != nil {
		return d.noteWindowTextInput(context)
	}

	if input := d.barTextInput(context.ID); input != nil {
		return input
	}
	if context.ID != hitDocumentInput || !d.ready || d.busy || d.confirm != "" || d.comparison.confirm {
		return nil
	}
	d.ui.input.Editor = nil
	d.ui.input.State = app.TextStateOf(&d.editor)
	d.ui.input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
		if d.ready && !d.busy && d.confirm == "" {
			before := d.editor.String()
			if event.Kind == app.TextInsert || event.Kind == app.TextPaste {
				event.Text = documentInputText(event.Text)
			}
			event.Apply(&d.editor)
			if d.comparison.active && d.editor.String() != before {
				d.scheduleDiff()
			}
		}
		return app.TextStateOf(&d.editor), nil
	}
	return &d.ui.input
}

func (d *fileDocument) comparisonTextInput(context app.TextInputContext) *app.TextInput {
	if context.ID != hitDocumentInput || !d.comparison.active || !d.ready || d.busy || d.comparison.confirm {
		return nil
	}
	input := &d.comparison.ui.input
	input.Editor = nil
	input.State = app.TextStateOf(&d.editor)
	input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
		if d.comparison.active && d.ready && !d.busy && !d.comparison.confirm {
			before := d.editor.String()
			if event.Kind == app.TextInsert || event.Kind == app.TextPaste {
				event.Text = documentInputText(event.Text)
			}
			event.Apply(&d.editor)
			if d.editor.String() != before {
				d.scheduleDiff()
			}
		}
		return app.TextStateOf(&d.editor), nil
	}
	return input
}

func (d *fileDocument) key(event gfx.KeyEvent) gfx.EventResult {
	if d.owner.noteExit != nil {
		return d.owner.noteExitKey(event)
	}
	if !event.Release && !event.Repeat &&
		(event.Target == hitDocumentMoveToTab || event.Target == hitDocumentPopOut) &&
		(event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) {
		d.click(event.Target)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if d.note != nil {
		return d.noteWindowKey(event)
	}

	if event.Release {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if d.confirm != "" {
		if event.Key == gfx.KeyEscape {
			d.click(hitDocumentCancel)
			return handled
		}
		return gfx.EventResult{}
	}
	if result, ok := d.clipboardShortcut(event, false); ok {
		return result
	}
	if result, ok := d.codeKey(event); ok {
		return result
	}
	return gfx.EventResult{}
}

func (d *fileDocument) comparisonKey(event gfx.KeyEvent) gfx.EventResult {
	if event.Release || !d.comparison.active {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if d.comparison.confirm {
		if event.Key == gfx.KeyEscape {
			d.comparison.confirm = false
			return handled
		}
		return gfx.EventResult{}
	}
	if result, ok := d.clipboardShortcut(event, true); ok {
		return result
	}
	if event.Target == hitDocumentInput {
		if command, ok := components.CodeEditorCommandForKey(event); ok && d.ready && !d.busy && command.Apply(&d.editor) {
			d.scheduleDiff()
			d.comparison.ui.diff.RevealCaret(d.editor.String(), d.editor.ByteOffset(d.editor.Caret()))
			return handled
		}
		if movement, extend := components.TextareaMovementForKey(event.Key, event.Modifiers); movement != components.TextareaMoveNone {
			value := d.editor.String()
			offset := d.comparison.ui.diff.Move(value, d.editor.ByteOffset(d.editor.Caret()), movement)
			d.editor.MoveTo(utf8.RuneCountInString(value[:offset]), extend)
			d.comparison.ui.diff.RevealCaret(value, offset)
			return handled
		}
	}
	if event.Target == hitDocumentDiffViewport || event.Target == hitDocumentDiffScroll || event.Target == hitDocumentDiffScrollX {
		if result, ok := d.comparison.ui.diff.ScrollForKey(event.Key, event.Modifiers&gfx.ModifierShift != 0); ok {
			return result
		}
	}
	return gfx.EventResult{}
}

func (d *fileDocument) clipboardEditor(target gfx.ID) *text.Editor {
	switch target {
	case hitDocumentInput:
		return &d.editor
	case hitDocumentFind:
		return &d.edit.find.Query
	case hitDocumentReplace:
		return &d.edit.find.Replacement
	case hitDocumentGoTo:
		return &d.edit.goEditor
	default:
		return nil
	}
}

// clipboardShortcut handles copy and paste for the document's editor and its
// find, replace and go-to fields. comparison selects the diff view's input and
// caret reveal instead of the code editor's.
func (d *fileDocument) clipboardShortcut(event gfx.KeyEvent, comparison bool) (gfx.EventResult, bool) {
	if d.owner == nil || event.Release {
		return gfx.EventResult{}, false
	}
	chord, ok := keymap.FromEvent(event)
	if !ok {
		return gfx.EventResult{}, false
	}
	action := d.owner.shortcuts.actionFor(chord)
	if action != shortcutPaste && action != shortcutCopy {
		return gfx.EventResult{}, false
	}
	if event.Repeat {
		return gfx.EventResult{Handled: true}, true
	}
	context := app.TextInputContext{ID: event.Target}
	input := d.textInput(context)
	if comparison {
		input = d.comparisonTextInput(context)
	}
	if input != nil {
		if action == shortcutPaste {
			if d.owner.options.ClipboardText != nil && input.OnEvent != nil {
				value, err := d.owner.options.ClipboardText()
				if err == nil && value != "" {
					_, _ = input.OnEvent(app.TextEvent{Kind: app.TextPaste, Text: value})
					if event.Target == hitDocumentInput {
						if comparison {
							d.comparison.ui.diff.RevealCaret(d.editor.String(), d.editor.ByteOffset(d.editor.Caret()))
						} else {
							d.ui.code.Reveal(d.editor.ByteOffset(d.editor.Caret()))
						}
					}
					return gfx.EventResult{Handled: true, Repaint: true}, true
				}
			}
			return gfx.EventResult{Handled: true}, true
		}
		if selected := editorSelectedText(d.clipboardEditor(event.Target)); selected != "" {
			return gfx.EventResult{Handled: true, ClipboardText: selected}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	// Focus is outside any text input of this file window: consume copy/paste
	// so the menu bar fallback never forwards it to the main terminal window.
	return gfx.EventResult{Handled: true}, true
}

func (d *fileDocument) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if d.owner.noteExit != nil {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if d.note != nil {
		return d.noteWindowShortcut(event)
	}

	if result, ok := d.markdownShortcut(event); ok {
		return result
	}
	if result, ok := d.clipboardShortcut(event, false); ok {
		return result
	}
	if event.Release {
		return gfx.EventResult{}
	}
	if result, ok := d.codeShortcut(event); ok {
		return result
	}
	if event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 {
		return gfx.EventResult{}
	}
	switch strings.ToLower(event.Text) {
	case "s":
		if d.confirm == "" {
			d.requestSave(false)
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	case "w":
		if d.inMainTab {
			d.owner.requestCloseDocumentTab(d)
		} else if d.window != nil {
			d.window.RequestClose()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (d *fileDocument) comparisonShortcut(event gfx.KeyEvent) gfx.EventResult {
	if event.Release || !d.comparison.active {
		return gfx.EventResult{}
	}
	if result, ok := d.clipboardShortcut(event, true); ok {
		return result
	}
	if event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 {
		return gfx.EventResult{}
	}
	if command, ok := components.CodeEditorCommandForKey(event); ok && event.Target == hitDocumentInput && d.ready && !d.busy && !d.comparison.confirm && command.Apply(&d.editor) {
		d.scheduleDiff()
		d.comparison.ui.diff.RevealCaret(d.editor.String(), d.editor.ByteOffset(d.editor.Caret()))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	switch strings.ToLower(event.Text) {
	case "s":
		if !d.comparison.confirm {
			d.confirmComparisonUpload()
		}
	case "w":
		if d.comparison.window != nil {
			d.comparison.window.RequestClose()
		}
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (d *fileDocument) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if d.owner.noteExit != nil {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if d.note != nil {
		return d.noteWindowScroll(event)
	}

	if d.confirm != "" {
		return gfx.EventResult{Handled: true}
	}
	if d.image != nil {
		return d.ui.picture.Wheel(event)
	}
	if d.hasMarkdownView() && d.effectiveMarkdownMode(d.ui.size.Width-24) == fileMarkdownPreview {
		return d.markdownScroll(event)
	}
	return d.ui.code.Scroll(event)
}

func (d *fileDocument) pointer(event gfx.PointerEvent) gfx.EventResult {
	if d.owner.noteExit != nil {
		if isNoteExitHit(event.Target) {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	if d.note != nil {
		return d.noteWindowPointer(event)
	}

	if d.confirm != "" {
		return gfx.EventResult{}
	}
	if result, handled := d.markdownScrollbarPointer(event); handled {
		return result
	}
	if d.image != nil {
		return d.ui.picture.Drag(event)
	}
	if d.hasMarkdownView() && d.effectiveMarkdownMode(d.ui.size.Width-24) == fileMarkdownPreview {
		return gfx.EventResult{}
	}
	return d.ui.code.Pointer(event)
}

func (d *fileDocument) comparisonScroll(event gfx.ScrollEvent) gfx.EventResult {
	if !d.comparison.active || d.comparison.confirm {
		return gfx.EventResult{Handled: true}
	}
	return d.comparison.ui.diff.Scroll(event)
}

func (d *fileDocument) comparisonPointer(event gfx.PointerEvent) gfx.EventResult {
	if !d.comparison.active || d.comparison.confirm {
		return gfx.EventResult{}
	}
	return d.comparison.ui.diff.Pointer(event)
}

func documentLanguage(name string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	if ext == "md" || ext == "markdown" {
		return "markdown"
	}
	if strings.EqualFold(name, "Dockerfile") {
		return "sh"
	}
	if ext == "conf" || ext == "config" || ext == "env" || ext == "properties" {
		return "ini"
	}
	if ext == "xml" || ext == "html" || ext == "svg" {
		return "xml"
	}
	return ext
}
