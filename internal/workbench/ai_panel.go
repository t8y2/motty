package workbench

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"motty/internal/ai/agent"
	"motty/internal/ai/risk"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The assistant's panel: a column at the right edge of a terminal workspace.
// This file is its behaviour (state, events, layout reservation); the painting
// is in ai_panel_paint.go.
//
// Hit identities are names in the assistant panel's place of the tree; its lists
// are scopes whose rows are numbered items.
//
// aiPanelHits is the place of the controls this file paints.
var aiPanelHits = tree.Feature("ai-panel")

var (
	hitAIToggle                   = tree.ID(aiPanelHits, "ai-toggle")
	hitAIClose                    = tree.ID(aiPanelHits, "ai-close")
	hitAINew                      = tree.ID(aiPanelHits, "ai-new")
	hitAIHistory                  = tree.ID(aiPanelHits, "ai-history")
	hitAIHostMemory               = tree.ID(aiPanelHits, "ai-host-memory")
	hitAISetup                    = tree.ID(aiPanelHits, "ai-setup")
	hitAISend                     = tree.ID(aiPanelHits, "ai-send")
	hitAIEditCancel               = tree.ID(aiPanelHits, "ai-edit-cancel")
	hitAIEditSend                 = tree.ID(aiPanelHits, "ai-edit-send")
	hitAISelectionDismiss         = tree.ID(aiPanelHits, "selection-dismiss")
	hitAISelectionCopy            = tree.ID(aiPanelHits, "selection-copy")
	hitAISelectionAdd             = tree.ID(aiPanelHits, "selection-add")
	hitAIInput                    = tree.ID(aiPanelHits, "ai-input")
	hitAIConfirm                  = tree.ID(aiPanelHits, "ai-confirm")
	hitAIApprove                  = tree.ID(aiPanelHits, "ai-approve")
	hitAIDecline                  = tree.ID(aiPanelHits, "ai-decline")
	hitAIApprovalCopy             = tree.ID(aiPanelHits, "ai-approval-copy")
	hitAIApprovalSize             = tree.ID(aiPanelHits, "ai-approval-expand")
	hitAIApprovalPopup            = tree.ID(aiPanelHits, "ai-approval-popup")
	hitAIApprovalOpenPanel        = tree.ID(aiPanelHits, "ai-approval-open-panel")
	hitAIToEnd                    = tree.ID(aiPanelHits, "ai-to-end")
	hitAIMessageViewport          = tree.ID(aiPanelHits, "ai-message-viewport")
	hitAIMessageBar               = tree.ID(aiPanelHits, "ai-message-scroll-bar")
	hitAIMessageNavigation        = tree.ID(aiPanelHits, "ai-message-navigation")
	hitAIMessageNavigationTooltip = tree.ID(aiPanelHits, "ai-message-navigation-tooltip")
	hitAIHistoryBar               = tree.ID(aiPanelHits, "ai-history-scroll-bar")
	hitAIDrawerDismiss            = tree.ID(aiPanelHits, "ai-drawer-dismiss")
	hitAIModelChip                = tree.ID(aiPanelHits, "ai-model-chip")
	hitAIDivider                  = tree.ID(aiPanelHits, "ai-divider")
	hitAIComposerGrip             = tree.ID(aiPanelHits, "ai-composer-grip")
	hitAIAutoScope                = tree.ID(aiPanelHits, "ai-auto-scope")
	hitAIAutoPopover              = tree.ID(aiPanelHits, "ai-auto-popover")
	hitAIAutoPopoverDismiss       = tree.ID(aiPanelHits, "ai-auto-popover-dismiss")
	hitAIAutoChoiceAsk            = tree.ID(aiPanelHits, "ai-auto-choice-ask")
	hitAIAutoChoiceLow            = tree.ID(aiPanelHits, "ai-auto-choice-low")
	hitAIAutoChoiceMedium         = tree.ID(aiPanelHits, "ai-auto-choice-medium")
	hitAIAutoChoiceHigh           = tree.ID(aiPanelHits, "ai-auto-choice-high")
	hitAIComposerAdd              = tree.ID(aiPanelHits, "ai-composer-add")
	hitAIModelPopover             = tree.ID(aiPanelHits, "ai-model-popover")
	hitAIModelPopoverDismiss      = tree.ID(aiPanelHits, "ai-model-popover-dismiss")
	hitAIReasoningReset           = tree.ID(aiPanelHits, "ai-reasoning-reset")
	hitAIModelPickerOpen          = tree.ID(aiPanelHits, "ai-model-picker-open")
	hitAIModelPickerBack          = tree.ID(aiPanelHits, "ai-model-picker-back")
	hitAIModelPickerSearch        = tree.ID(aiPanelHits, "ai-model-picker-search")
	hitAIModelPickerSettings      = tree.ID(aiPanelHits, "ai-model-picker-settings")
	hitAIRunStatus                = tree.ID(aiPanelHits, "ai-run-status")
)

const (
	aiExamples      = 3
	aiMaxHistory    = 50
	aiMaxRowHits    = 3000
	aiMaxCopyBlocks = 32
	aiMaxLinkRows   = 64
	aiMenuModels    = 1000 // and the most it lists for one provider
)

var (
	hitAIExamples       = tree.Sub(aiPanelHits, tree.Name("ai-examples"))       // the example prompts
	hitAIHistoryOpen    = tree.Sub(aiPanelHits, tree.Name("ai-history-open"))   // saved conversations, to open
	hitAIHistoryDelete  = tree.Sub(aiPanelHits, tree.Name("ai-history-delete")) // and to delete
	hitAIHistoryRename  = tree.Sub(aiPanelHits, tree.Name("ai-history-rename")) // and to rename
	hitAIRenameClose    = tree.ID(aiPanelHits, "ai-rename-close")
	hitAIRenameCancel   = tree.ID(aiPanelHits, "ai-rename-cancel")
	hitAIRenameSubmit   = tree.ID(aiPanelHits, "ai-rename-submit")
	hitAIRenameField    = tree.ID(aiPanelHits, "ai-rename-field")
	hitAIRows           = tree.Sub(aiPanelHits, tree.Name("ai-rows"))             // collapsible rows of the conversation
	hitAICopies         = tree.Sub(aiPanelHits, tree.Name("ai-copies"))           // copy buttons of code blocks
	hitAIAnswerText     = tree.Sub(aiPanelHits, tree.Name("ai-answer-text"))      // selectable primary text of a conversation row
	hitAIEdit           = tree.Sub(aiPanelHits, tree.Name("ai-edit"))             // opens a user message for editing in the message box
	hitAIModelPickerRow = tree.Sub(aiPanelHits, tree.Name("ai-model-picker-row")) // rows of the unified model popover's list: provider headers and models
	hitAIToolOutputText = tree.Sub(aiPanelHits, tree.Name("ai-tool-output-text")) // selectable output of a tool row
	hitAICopyAnswer     = tree.ID(aiPanelHits, "ai-copy-answer")                  // copy the last answer
	hitAILinks          = tree.Sub(aiPanelHits, tree.Name("ai-links"))            // links in the assistant's answers
	hitAIMentions       = tree.Sub(aiPanelHits, tree.Name("ai-mentions"))         // sessions an @ can name
)

// The copy buttons inside a tool card: its command's, and its output's.
var (
	hitAIToolCommandCopy = tree.Sub(aiPanelHits, tree.Name("ai-tool-command-copy"))
	hitAIToolOutputCopy  = tree.Sub(aiPanelHits, tree.Name("ai-tool-output-copy"))
)

// The terminal menu's assistant items.
var (
	hitTerminalMenuAddToAI = tree.ID(terminalMenuHits, "add-to-ai")
	hitTerminalMenuAsk     = tree.ID(terminalMenuHits, "ask")
	hitTerminalMenuExplain = tree.ID(terminalMenuHits, "explain")
)

const (
	aiPanelWidth  = float32(380)            // the preferred width of the docked panel
	aiPanelMin    = float32(300)            // the least it can be dragged to
	aiDockAt      = float32(900)            // narrower windows get a drawer instead
	aiCopiedFor   = 1500 * time.Millisecond // how long a copy button shows its check
	aiMinTerminal = float32(360)            // the panes keep at least this much beside the panel
)

func (state *State) inAIPanel(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	// The page-declared elements live under the workbench page's assistant
	// container (or a detached assistant window's page root); the ones this
	// package paints by hand keep their own feature.
	if tree.Within(id.Scope(), aiPanelHits) || tree.Within(id.Scope(), aiPanelScope()) {
		return true
	}
	if state != nil {
		if w := state.moduleWindows.panels[sidePanelAssistant]; w != nil && !w.closed && w.root != "" {
			return tree.Within(id.Scope(), tree.Sub(tree.Feature(w.root), tree.Name(aiPanelPart)))
		}
	}
	return false
}

type aiDragKind uint8

const (
	aiDragNone aiDragKind = iota
	aiDragHeight
)

// aiLinkRow is a message whose links were painted: its first hit number.
type aiLinkRow struct{ base, row int }

// aiTextPart identifies one independently selectable block in a conversation row.
type aiTextPart uint8

const (
	aiTextPrimary aiTextPart = iota // an answer, a user message, or a tool's command
	aiTextOutput                    // a tool's expanded output
	aiTextPartCount
)

// aiTextLayout is the selection contract shared by Markdown answers and the
// plain-text blocks of user messages and tool cards. Offsets are source bytes.
type aiTextLayout interface {
	TextLen() int
	// PlainText is the whole selectable text, read in place: it is only valid
	// until the block is laid out again.
	PlainText() string
	SelectedText(ui.TextRange) string
	OffsetAt(gfx.Point) (int, bool)
}

// aiTextSurface numbers a block of conversation text in reading order, which is
// how a selection spans several: the rows from the top, and in a row its blocks
// in the order of aiTextPart. A row without a block still has its numbers.
func aiTextSurface(row int, part aiTextPart) int { return row*int(aiTextPartCount) + int(part) }

// aiTextSurfaceRow is the row and block a number stands for.
func aiTextSurfaceRow(surface int) (row int, part aiTextPart) {
	return surface / int(aiTextPartCount), aiTextPart(surface % int(aiTextPartCount))
}

// textSurfaces is how many numbers the conversation's blocks use.
func (panel *aiPanel) textSurfaces() int { return len(panel.rows) * int(aiTextPartCount) }

// textLength is the length of one block's selectable text, 0 for a block a row
// does not have.
func (panel *aiPanel) textLength(surface int) int {
	row, part := aiTextSurfaceRow(surface)
	if row < 0 || row >= len(panel.rows) {
		return 0
	}
	if layout := panel.rows[row].textLayout(part); layout != nil {
		return layout.TextLen()
	}
	return 0
}

// textOf is the text of one block of conversation text, which a selection by
// words or lines reads in place to find where the word or line ends.
func (panel *aiPanel) textOf(surface int) string {
	row, part := aiTextSurfaceRow(surface)
	if row < 0 || row >= len(panel.rows) {
		return ""
	}
	if layout := panel.rows[row].textLayout(part); layout != nil {
		return layout.PlainText()
	}
	return ""
}

// clearAITextSelection drops the selection, a drag in progress included.
func (panel *aiPanel) clearAITextSelection() {
	panel.selectionMenu = false
	panel.textSelect.Clear()
}

// hasSelectableText reports whether any painted or laid-out row holds selectable text.
func (panel *aiPanel) hasSelectableText() bool {
	for surface := range panel.textSurfaces() {
		if panel.textLength(surface) > 0 {
			return true
		}
	}
	return false
}

// selectionFor is the Markdown highlight to paint for one row, empty for every
// other row and for plain-text blocks, which have their own painter.
func (panel *aiPanel) selectionFor(index int) ui.TextRange {
	return panel.textSelect.In(aiTextSurface(index, aiTextPrimary))
}

// hasAITextSelection reports whether there is text to copy.
func (panel *aiPanel) hasAITextSelection() bool {
	return !panel.textSelect.Empty()
}

// A context click belongs to the block it hit. Unlike a drag, it must
// not extend to the nearest block across the gap between messages.
func (panel *aiPanel) onSelectedText(event gfx.PointerEvent) bool {
	row, part, ok := aiTextTarget(event.Target)
	if !ok || row >= len(panel.rows) {
		return false
	}
	span := panel.textSelect.In(aiTextSurface(row, part))
	layout := panel.rows[row].textLayout(part)
	if span.Anchor == span.Focus || layout == nil {
		return false
	}
	at, ok := layout.OffsetAt(gfx.Point{X: event.X, Y: event.Y})
	return ok && at >= min(span.Anchor, span.Focus) && at <= max(span.Anchor, span.Focus)
}

// aiTextSelectionText is the selected source text, when it is still there. A
// selection that runs through several messages copies each one's part, a blank
// line between them.
func (panel *aiPanel) aiTextSelectionText() (string, bool) {
	if !panel.hasAITextSelection() {
		return "", false
	}
	text := panel.textSelect.Text(panel.textSurfaces(), "\n\n", func(surface int, part ui.TextRange) string {
		row, block := aiTextSurfaceRow(surface)
		if layout := panel.rows[row].textLayout(block); layout != nil {
			return layout.SelectedText(part)
		}
		return ""
	})
	return text, text != ""
}

// aiSelectionEnds is the text of the blocks of one row that hold an end of the
// selection, taken before the row is rebuilt.
type aiSelectionEnds [2]struct {
	held bool
	text string
}

// selectionEnds records the blocks of row that hold the selection's ends. A
// selection indexes source text, so an end survives a rebuild only when the new
// block still begins with the old one.
func (panel *aiPanel) selectionEnds(row int) (ends aiSelectionEnds) {
	if panel.textSelect.Empty() {
		return ends
	}
	for end, point := range [2]ui.TextPoint{panel.textSelect.Anchor, panel.textSelect.Focus} {
		if pointRow, part := aiTextSurfaceRow(point.Surface); pointRow == row && row < len(panel.rows) {
			if layout := panel.rows[row].textLayout(part); layout != nil {
				ends[end].held = true
				ends[end].text = layout.SelectedText(ui.TextRange{Focus: layout.TextLen()})
			}
		}
	}
	return ends
}

// keepSelectionEnds clears the selection when a rebuilt row no longer begins
// with the text an end of the selection pointed into.
func (panel *aiPanel) keepSelectionEnds(row int, ends aiSelectionEnds) {
	for end, point := range [2]ui.TextPoint{panel.textSelect.Anchor, panel.textSelect.Focus} {
		if !ends[end].held {
			continue
		}
		_, part := aiTextSurfaceRow(point.Surface)
		layout := panel.rows[row].textLayout(part)
		if layout == nil || !strings.HasPrefix(layout.PlainText(), ends[end].text) {
			panel.clearAITextSelection()
			return
		}
	}
}

// textPointAt is where a window point lies in the conversation's text, for a
// selection that is being dragged: the block under it, or else the nearest
// painted block, so a drag that leaves a message or crosses the gap between two
// goes on into the next. Above a block it is the block's start and below it its
// end.
func (panel *aiPanel) textPointAt(point gfx.Point) (ui.TextPoint, bool) {
	var (
		best     ui.TextPoint
		found    bool
		bestDist float32
	)
	for row := panel.textFirst; row >= 0 && row <= panel.textLast && row < len(panel.rows); row++ {
		view := &panel.rows[row]
		for part := aiTextPart(0); part < aiTextPartCount; part++ {
			bounds, painted := view.textBounds(part)
			layout := view.textLayout(part)
			if !painted || layout == nil {
				continue
			}
			dy := max(bounds.Y-point.Y, point.Y-(bounds.Y+bounds.Height), 0)
			dx := max(bounds.X-point.X, point.X-(bounds.X+bounds.Width), 0)
			dist := dy*1_000_000 + dx
			if found && dist >= bestDist {
				continue
			}
			offset := 0
			switch {
			case point.Y < bounds.Y:
			case point.Y > bounds.Y+bounds.Height:
				offset = layout.TextLen()
			default:
				at, ok := layout.OffsetAt(point)
				if !ok {
					continue
				}
				offset = at
			}
			best, bestDist, found = ui.TextPoint{Surface: aiTextSurface(row, part), Offset: offset}, dist, true
		}
	}
	return best, found
}

// aiScrollbarState is the active list's painted geometry, accessible value and
// pointer gesture. dragGeometry stays fixed while content streams beneath it.
type aiScrollbarState struct {
	geometry     components.MessageScrollerGeometry
	value        string
	percent      int
	valueHistory bool
}

// aiPanel is what the panel keeps beyond the conversation itself: layout caches,
// the geometry of the last paint and small view state. It is all derived or
// cosmetic; nothing here is saved.
type aiPanel struct {
	targetOpen                  bool
	targetBounds                gfx.Rect
	targetTitle, targetValue    string
	targetWidth, targetFontSize float32
	rows                        []aiRowView

	// history shows the saved conversations in place of the messages.
	history       bool
	historyDates  []string
	historySearch aiHistorySearch
	find          aiMessageFind

	// The conversation and the saved-conversation history are page Lists: Viva
	// measures and places their rows, keeps which are on screen and owns their
	// scroll offsets. The panel keeps the scratch a paint needs, and the policy
	// the lists cannot express: following the conversation's end, and the offset
	// a reader comes back to after the history replaced the conversation.
	messageList ui.ListState
	historyList ui.ListState
	// Only the current paint owns the list or empty-state scroll area.
	messageScroll, historyScroll, emptyScroll *ui.ScrollState
	// messageRow, historyRow, messageChrome and historyChrome are kept so a paint
	// makes no closures: the Lists declare their rows with them.
	messageRow, historyRow       func(ui.ListRow)
	messageChrome, historyChrome func(*ui.DrawContext)
	// scrollToEnd asks the next conversation paint to jump to the end; the
	// reader's place is kept across a visit to the history by restoreMessage and
	// restoreOffset. followSuppressed holds the conversation where the reader
	// left it after a scrollbar drag, until they reach its end again.
	scrollToEnd                bool
	restoreMessage             bool
	restoreOffset              float32
	followSuppressed           bool
	rowWidth, cell, cellHeight float32
	paintedRows                []aiPaintedRow
	paintedHistory             []aiPaintedHistoryRow
	copySlots                  []aiCopySlot
	statusLabel                string
	messageOffset              float32
	resizeAnchor               int     // 1-based row index anchored across a width resize (0 = none)
	resizeAnchorFrac           float32 // fraction (0..1) of the anchored row scrolled past the viewport top
	historyTop                 float32
	// drawerOpen is the page Drawer's visibility in drawer mode, kept between
	// paints so its scope and presence stay stable.
	drawerOpen bool

	// focusBack asks the next paint to put the keyboard back in the terminal
	// after the panel closed from inside itself, which a trapped drawer used to
	// do for the user.
	focusBack bool

	// Geometry of the last paint, for the wheel and the text input.
	rect      gfx.Rect // the whole panel; empty when it was not painted
	list      gfx.Rect // the message list (or the history list)
	listing   bool     // list is the history list
	maxScroll float32  // largest scroll offset of the message list
	maxTop    float32  // and of the history list

	// fitted records the workspace and room the panel took when the terminals
	// were last sized.
	fittedWorkspace layoutcore.WorkspaceID
	fitted          gfx.Rect

	input app.TextInput // the native editor of the message box, reused

	// dropping is whether files are being dragged over the panel; chips are the
	// waiting attachments' places above the message box, chipRows their rows.
	dropping bool
	chips    []aiChip
	chipRows int

	copyTargets [aiMaxCopyBlocks]string
	// rowSlots are the row elements of the last paint, in the order the List
	// declared them. They are only valid during the paint that filled them and
	// are emptied at the start of the next.
	rowSlots  []ui.Box
	copyCount int
	copied    string // the code last copied, so its button shows it
	copiedAt  time.Duration

	// linkTable says which message each run of link hits of the last paint
	// belongs to: hit number n is in the row whose base is the largest not above n.
	linkTable [aiMaxLinkRows]aiLinkRow
	linkRows  int
	linkBase  int

	// Scratch space reused by every layout so a paint allocates nothing.
	wrapped     []string
	statusLines []string
	usageLines  []string

	// inputLayout is the message box's rows and scroll, and composer where the box
	// was painted, for the wheel.
	inputLayout components.TextareaLayout
	composer    gfx.Rect

	// pointer is the last pointer position in the window, for hover-only message
	// actions. answer is where the last answer, with its action row, was painted;
	// answerOver is whether the pointer was in it at the last paint or move.
	pointer    gfx.Point
	answer     gfx.Rect
	answerOver bool
	// userHover is the row of the user message whose edit button was shown
	// at the last pointer event or paint, or -1.
	userHover int
	// editRow is the 1-based row of the user message being edited, or 0.
	// editDraft and editAttachments are the composer contents set aside until
	// the edit is sent or canceled.
	editRow         int
	editDraft       string
	editAttachments []aiAttachment

	// textSelect is the conversation text selected with the pointer, and the drag
	// that is extending it. It may run through several messages and is never
	// saved. textFirst and textLast are the rows the last paint put on screen,
	// the ones a drag can reach; -1 when none was painted.
	textSelect    ui.TextSelection
	selectionMenu bool
	selectionAt   gfx.Point
	// Opening the panel resizes the terminal and can clear its selection
	// before the matching repeat or release reaches the key router.
	selectionShortcut   keymap.Chord
	focusInput          bool
	textFirst, textLast int

	// focusTarget asks the next paint to move keyboard focus to a control or text block.
	focusTarget gfx.ID
	contextMenu aiContextMenu

	// The active message or history scrollbar's geometry and pointer drag.
	scrollbar aiScrollbarState

	// navLane is the width for the next layout. The current pass captures it
	// before measuring overflow at the independent, unreserved width.
	navLane     float32
	navFullRows []aiRowView

	// Message navigation is derived from ai.items and kept only while its
	// conversation row structure is unchanged.
	navRows             []int
	navPreviews         []string
	navConv             int64
	navRevision         uint64
	navItemCount        int
	navCacheValid       bool
	navHoverIndex       int
	navHovering         bool
	navTouchIndex       int
	navTouchSet         bool
	navKeyboardIndex    int
	navKeyboardSet      bool
	navScrollOffset     float32
	navQuestionLines    []string
	navReplyLines       []string
	navQuestionText     string
	navReplyText        string
	navLinesWidth       float32
	navLinesFont        uint32
	navLinesSize        float32
	navQuestionEllipsis gfx.EllipsisCache
	navReplyEllipsis    gfx.EllipsisCache
	navBounds           gfx.Rect
	navTooltipBounds    gfx.Rect

	// Dragging the panel's left edge or the message box's top edge.
	drag      aiDragKind
	dragFrom  float32 // where the pointer was when the box's edge was taken
	dragStart float32 // and how tall the box was
	boxHeight float32 // how tall it was painted

	// The unified model & reasoning popover and composer quick menus:
	// menusShown records whether the last paint declared one of them.
	modelMenu            bool
	modelPickerView      bool
	routeOriginalView    bool
	modelPickerFocus     bool
	modelPickerIndex     int
	modelPickerQuery     string
	modelPickerScroll    *ui.ScrollState
	modelSearch          text.Editor
	modelSearchField     ui.Field
	modelSearchKey       func(gfx.KeyEvent) gfx.EventResult
	modelSearchBound     bool
	modelPickerRows      []aiModelPickerRowRef
	addMenu              bool
	autoFocus            bool
	autoIndex            int
	autoTypeahead        components.MenuTypeahead
	menusShown           bool
	reasoningSliderState ui.SliderState
	reasoningSliderFocus bool
	reasoningSlider      aiReasoningSliderState
	reasoningSliderDraw  func(*ui.DrawContext)
	approvalLay          aiApprovalLayout
	approvalPopupRect    gfx.Rect
	approvalPopupOver    func(*ui.DrawContext)

	// modelPickerCollapsed holds the providers, by ID, whose models the
	// model picker folds under their header; it lasts while the app runs. A
	// search opens a folded provider that has a match, and it stays open
	// after the search. modelPickerSearchFolded holds the ones the user
	// folded during the current search, which that search leaves folded.
	modelPickerCollapsed    map[string]bool
	modelPickerSearchFolded map[string]bool

	// mode is how the workbench page placed the panel in its last paint, and
	// declared whether it declared it at all.
	mode     aiPanelMode
	declared bool

	// overDraw paints what the page's declaration left for the last pass: the
	// hand-painted controls and the chrome over them. It runs on the page's
	// DrawOver, after its children, whose own backgrounds would otherwise cover
	// a control's surface. composerDraw paints the native textarea into the box
	// the page reserved. Both are kept as method values so a paint allocates
	// nothing.
	overDraw     func(*ui.DrawContext)
	composerDraw func(*ui.DrawContext)
	body         aiBody
	pageScratch  aiPanelPageScratch

	// importPages is the provider import dialog's page and the slots its
	// hand-painted buttons go into.
	importPages aiImportPages

	// The approval scope chip and the menu it opens. The scope itself belongs to
	// the conversation (ai.autoUpTo); this is only its view state.
	autoMenu bool

	// Reasoning effort override for the active conversation.
	reasoningEffort string

	// mentions is what the @ before the caret can name, from the last layout.
	mentionBuf       [maxMentionSuggestions]mentionName
	mentions         []mentionName
	mentionIndex     int
	mentionText      string
	mentionSelection text.Range
	mentionDismissed bool

	// Strings made from the state once, not every paint.
	storeNotice                string
	storeNoticeFor             error
	confirmFor                 *aiApproval
	confirmField               ui.Field // the confirmation word's page field, bound to ai.confirm
	confirmBound               bool
	confirmFormat, confirmText string
	moreCount                  int
	moreFormat, moreText       string
}

// workspaceHasDesktop reports whether any pane of workspace holds a remote
// desktop session (RDP, VNC, or SPICE). On a remote desktop workspace the
// assistant floats as an overlay drawer instead of docking beside the pane so
// toggling it never resizes the pane or triggers remote resolution changes.
func (state *State) workspaceHasDesktop(workspace layoutcore.WorkspaceID) bool {
	if workspace == 0 {
		return false
	}
	var panes [layoutcore.MaxPanes]layoutcore.Pane
	for _, pane := range state.deck.Panes(workspace, panes[:0]) {
		if pane.SessionID == 0 {
			continue
		}
		if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && session != nil && (session.desk != nil || session.host.isDesktop()) {
			return true
		}
	}
	return false
}

// aiPanelWorkspace identifies the workspace shown in the main window, or
// returns zero for a section page.
func (state *State) aiPanelWorkspace() layoutcore.WorkspaceID {
	if state.terminalPage() {
		return state.deck.ActiveWorkspace()
	}
	return 0
}

func (state *State) aiPanelVisible() bool {
	if workspace := state.aiPanelWorkspace(); workspace != 0 {
		return state.ai.openWorkspaces[workspace]
	}
	return state.ai.open
}

func (state *State) setAIPanelVisibility(open bool) {
	workspace := state.aiPanelWorkspace()
	if workspace == 0 {
		state.ai.open = open
		return
	}
	if !open {
		delete(state.ai.openWorkspaces, workspace)
		return
	}
	if state.ai.openWorkspaces == nil {
		state.ai.openWorkspaces = make(map[layoutcore.WorkspaceID]bool)
	}
	state.ai.openWorkspaces[workspace] = true
}

// aiDocked reports whether the open panel has its place beside the panes of the
// workspace; when it has not, it is a drawer over them.
func (state *State) aiDocked(workspace layoutcore.WorkspaceID, size gfx.Size) bool {
	return state.workspaceDockPlan(workspace, size).docked(sidePanelAssistant)
}

// aiSectionGeometry is how the panel stands beside a section, where it is a card
// of its own and the section's card makes room for it.
type aiSectionGeometry struct {
	// ok is whether the panel stands beside the section; it does not on a
	// terminal page, where it belongs to the workspace's terminals (aiDocked),
	// or where there is no room for it.
	ok bool
	// card is the panel's card, gap the strip between it and the section's card,
	// and area the room the two share.
	card, gap, area gfx.Rect
	// plan is the panel's place as the dock sees it, for sizing it by its edge.
	plan dockPlan
	// The margins the section's card keeps, which grow by the room the panel
	// takes on the edge it is docked to.
	right, left, bottom float32
}

// aiSection places the panel beside the section when no host is open. Replace the
// terminal divider with a gap between cards and an outer margin.
func (state *State) aiSection(size gfx.Size) aiSectionGeometry {
	m := sectionCardMargin
	geometry := aiSectionGeometry{right: m, bottom: m}
	if state.terminalPage() || !state.aiPanelVisible() || state.sidePanelDetached(sidePanelAssistant) {
		return geometry
	}
	edge := state.panelEdge(sidePanelAssistant)
	if size.Width < aiDockAt && edge != components.DockBottom {
		return geometry
	}
	left, right := state.toolbarDockSideReserveFor(true, false), state.toolbarDockSideReserveFor(false, false)
	reserve := state.toolbarDockBottomReserve(false)
	rail := state.navigationRailWidth()
	area := gfx.Rect{X: left + rail, Y: windowBarHeight, Width: max(size.Width-left-rail-right, 0), Height: max(size.Height-windowBarHeight-reserve, 0)}
	var level dockLevel
	spec := state.dockSpec(sidePanelAssistant, state.aiPreferredWidth(size), area)
	if edge != components.DockBottom {
		spec.Min, spec.Keep = aiPanelMin, aiMinTerminal
		spec.Extent = max(spec.Extent, aiPanelMin)
	}
	level.add(sidePanelAssistant, spec)
	plan := level.solve(state, area, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
	placement := plan.at[sidePanelAssistant]
	if !placement.Docked {
		return geometry
	}
	height := max(size.Height-windowBarHeight-m-reserve, 0)
	switch edge {
	case components.DockLeft:
		extent := placement.Panel.Width
		x := left + rail
		if !state.navigationRailShown() {
			x += m
		}
		geometry.card = gfx.Rect{X: x, Y: windowBarHeight, Width: extent, Height: height}
		geometry.gap = gfx.Rect{X: x + extent, Y: windowBarHeight, Width: m, Height: height}
		geometry.left = extent + m
	case components.DockRight:
		extent := placement.Panel.Width
		x := size.Width - right - extent - m
		geometry.card = gfx.Rect{X: x, Y: windowBarHeight, Width: extent, Height: height}
		geometry.gap = gfx.Rect{X: x - m, Y: windowBarHeight, Width: m, Height: height}
		geometry.right = extent + 2*m
	default:
		extent := placement.Panel.Height
		x := left + rail
		if !state.navigationRailShown() {
			x += m
		}
		y := size.Height - reserve - m - extent
		width := max(size.Width-right-m-x, 0)
		geometry.card = gfx.Rect{X: x, Y: y, Width: width, Height: extent}
		geometry.gap = gfx.Rect{X: x, Y: y - m, Width: width, Height: m}
		geometry.bottom = extent + 2*m
	}
	geometry.ok, geometry.area = true, area
	geometry.plan = plan
	geometry.plan.at[sidePanelAssistant].Panel = geometry.card
	geometry.plan.at[sidePanelAssistant].Divider = geometry.gap
	return geometry
}

// aiPanelSync resizes the terminals when the panel's claim on the window
// changed. Opening, closing and the posted events that open it all go through
// here, so the rows and columns always follow what the panes are given.
func (state *State) aiPanelSync() {
	workspace := state.aiPanelWorkspace()
	var claim gfx.Rect
	if state.ai.openWorkspaces[workspace] {
		claim = state.workspaceDockPlan(workspace, state.viewport).rect(sidePanelAssistant)
	}
	panel := &state.ai.panel
	if claim == panel.fitted && (claim == (gfx.Rect{}) || workspace == panel.fittedWorkspace) {
		return
	}
	panel.fittedWorkspace, panel.fitted = workspace, claim
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

// setAIPanelOpen shows or hides the panel.
func (state *State) setAIPanelOpen(open bool) {
	ai := &state.ai
	ai.panel.focusInput = false
	if !open {
		state.closeDetachedSidePanel(sidePanelAssistant)
	}
	if state.aiPanelVisible() == open {
		if open && state.sidePanelDetached(sidePanelAssistant) {
			state.detachSidePanelAt(sidePanelAssistant, nil)
		}
		return
	}
	willDetach := open && (state.sidePanelDetached(sidePanelAssistant) || state.moduleDefaultDetached(moduleAssistantPanel))
	if open {
		id := state.aiPanelWorkspace()
		if id != 0 && !willDetach && state.monitorShown(id) && !state.sidePanelDetachedForWorkspace(sidePanelMonitor, id) && !state.monitorAndAICanCoexist(id, state.viewport) {
			state.closeMonitor()
		}
		// A stale hand-back from an earlier close must not fire after a reopen.
		ai.panel.focusBack = false
		// The model line reads what the database holds, so open it now rather
		// than during a paint.
		_, _ = state.aiStore()
	}
	state.setAIPanelVisibility(open)
	if willDetach {
		state.detachSidePanelAt(sidePanelAssistant, nil)
	}
	if !open {
		if ai.panel.messageScroll != nil {
			// The panel's List stops being declared, so the page drops its offset;
			// remember where the reader was for the next open.
			ai.panel.restoreOffset = ai.panel.messageScroll.Offset
			ai.panel.restoreMessage = !ai.panel.messageScroll.AtEnd()
		}
		ai.panel.targetOpen = false
		ai.panel.find = aiMessageFind{}
		ai.panel.leaveHistory()
		ai.panel.modelMenu = false
		ai.panel.modelPickerView = false
		ai.panel.addMenu = false
		ai.panel.autoMenu = false
		ai.panel.reasoningSlider.Reset()
		ai.panel.contextMenu.open = false
		ai.panel.clearAITextSelection()
	}
	state.aiPanelSync()
	state.save()
}

// reconcileWorkspacePanels keeps the open workspace panels within what the
// dock can show after a change to the open set, a panel's edge or size, the
// window size or the active workspace. The window must never hold two drawers,
// and never a scope-less assistant drawer under the monitor's trapped one.
//
// The assistant and the monitor must both dock; when they cannot, the monitor
// keeps the space and the assistant closes, its conversation preserved, as
// showMonitor already decides for the reverse order. keep names the panel the
// user just opened or moved, which stays: moving or opening the assistant
// closes the monitor instead of the assistant. keep may be zero for a passive
// change such as a window resize or a workspace switch. Opening the files panel
// also closes a monitor that cannot dock beside it, so the files panel the user
// asked for is the one shown.
func (state *State) reconcileWorkspacePanels(size gfx.Size, keep sidePanel) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		return
	}
	if state.terminalPage() && state.ai.openWorkspaces[workspace] && !state.sidePanelDetached(sidePanelAssistant) &&
		state.monitorShown(workspace) && !state.sidePanelDetachedForWorkspace(sidePanelMonitor, workspace) &&
		!state.monitorAndAICanCoexist(workspace, size) {
		if keep == sidePanelAssistant {
			state.closeMonitor()
		} else {
			state.setAIPanelOpen(false)
		}
	}
	if keep == sidePanelFiles && !state.sidePanelDetachedForWorkspace(sidePanelFiles, workspace) &&
		state.monitorShown(workspace) && !state.sidePanelDetachedForWorkspace(sidePanelMonitor, workspace) {
		plan := state.workspaceDockPlan(workspace, size)
		if !plan.docked(sidePanelFiles) || !plan.docked(sidePanelMonitor) {
			state.closeMonitor()
		}
	}
	// Track which panel won the single narrow-viewport drawer slot without
	// disposing live remote tool instances or cancelling in-flight actions.
	// Only claim preference when the panel actually overflows into a drawer;
	// passive resizes (keep == 0) clear stale preferences once the viewport can
	// dock panels normally so shrinking later uses the deterministic fallback
	// order (Monitor > Files > Processes > Containers).
	plan := state.workspaceDockPlan(workspace, size)
	switch keep {
	case sidePanelMonitor, sidePanelFiles, sidePanelProcesses, sidePanelContainers:
		if state.workspaceDrawerCandidate(keep, workspace, plan) {
			state.preferredDrawerPanel = keep
		} else if state.preferredDrawerPanel == keep {
			state.preferredDrawerPanel = 0
		}
	case 0:
		if pref := state.preferredDrawerPanel; pref != 0 && !state.workspaceDrawerCandidate(pref, workspace, plan) {
			state.preferredDrawerPanel = 0
		}
	}
}

// toggleAIPanel is the window-bar button, the shortcut and the palette entry:
// it only controls panel visibility, preserving the current page and tab.
func (state *State) toggleAIPanel() {
	if state.elevated {
		return // no agent belongs in an administrator's shell
	}
	if state.aiPanelVisible() {
		state.setAIPanelOpen(false)
		return
	}
	state.setAIPanelOpen(true)
}

// openAIPanelWith shows the panel and puts prompt in the message box without
// sending it, after whatever the user had already typed.
func (state *State) openAIPanelWith(prompt string) {
	if state.elevated {
		return
	}
	ai := &state.ai
	if !state.aiPanelVisible() {
		state.toggleAIPanel()
	} else if state.sidePanelDetached(sidePanelAssistant) {
		state.detachSidePanelAt(sidePanelAssistant, nil)
	}
	ai.panel.leaveHistory()
	ai.panel.focusInput = true
	if existing := ai.input.String(); strings.TrimSpace(existing) != "" {
		ai.input.MoveTo(utf8.RuneCountInString(existing), false)
		sep := "\n\n"
		if strings.HasSuffix(existing, "\n\n") {
			sep = ""
		} else if strings.HasSuffix(existing, "\n") {
			sep = "\n"
		}
		ai.input.Insert(sep + prompt)
	} else {
		ai.input = text.Editor{}
		ai.input.Insert(prompt)
	}
	if state.sidePanelDetached(sidePanelAssistant) {
		if w := state.moduleWindows.panels[sidePanelAssistant]; w != nil && !w.closed && w.window != nil && !w.window.Closed() {
			w.window.Show()
			w.window.Invalidate()
		}
		return
	}
	state.invalidateWindow()
}

// aiPanelReset forgets the layout of the conversation shown.
func (state *State) aiPanelReset() {
	panel := &state.ai.panel
	clear(panel.rows)
	panel.rows = panel.rows[:0]
	panel.messageList = ui.ListState{}
	panel.scrollToEnd = true
	panel.followSuppressed, panel.restoreMessage = false, false
	panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
	panel.leaveHistory()
	panel.find = aiMessageFind{}
	panel.navCacheValid = false
	panel.navLane, panel.navFullRows = 0, nil
	panel.navScrollOffset = 0
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
	panel.contextMenu.open = false
	panel.copied = ""
	panel.userHover = -1
	panel.clearAITextSelection()
}

// aiPanelResetMessages forgets the heights measured for the conversation shown
// and asks the next paint to put the reader at its end.
func (state *State) aiPanelResetMessages() {
	panel := &state.ai.panel
	panel.navLane, panel.navFullRows = 0, nil
	panel.messageList = ui.ListState{}
	panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
	panel.navScrollOffset = 0
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	state.aiMessagesToEnd()
}

// aiMessagesToEnd puts the conversation at its newest row, and makes it follow
// the rows that arrive after it.
func (state *State) aiMessagesToEnd() {
	if state.ai.aiConversation != state.ai.selected {
		return
	}
	panel := &state.ai.panel
	panel.scrollToEnd = true
	panel.followSuppressed, panel.restoreMessage = false, false
	panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
	if panel.messageScroll != nil {
		panel.messageScroll.ScrollToEnd()
	}
}

func (state *State) aiPanelClick(id gfx.ID) bool {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return false
	}
	// Modal controls (including AI rename) are dispatched by State.Click.
	if state.modalBlocksPanel() || !state.inAIPanel(id) {
		return false
	}
	ai := &state.ai
	panel := &ai.panel
	switch {
	case id == hitAIMessageNavigation || id == hitAIMessageNavigationTooltip:
		if index := state.aiMessageNavigationClickIndex(); index >= 0 && index < len(panel.navRows) {
			state.jumpAIMessage(panel.navRows[index])
		}
		return true
	case id == hitAITarget:
		if ai.run == nil {
			panel.targetOpen = !panel.targetOpen
			panel.modelMenu = false
			panel.addMenu = false
			panel.autoMenu = false
			panel.contextMenu.open = false
		}
	case id == hitAITargetDismiss:
		panel.targetOpen = false
	case id.Scope() == hitAITargets || id.Scope() == hitAITargetTabs:
		state.aiChooseTarget(id)
	case id == hitAIToggle:
		state.toggleAIPanel()
	case id == hitAIDrawerDismiss:
		state.closeAIPanel()
	case id.Scope() == hitAIAttachRemove:
		if index, ok := id.In(hitAIAttachRemove); ok {
			state.aiRemoveAttachment(index)
		}
	case id == hitAIHostMemory:
		state.openHostMemoryEditor("")
	case id == hitAISetup:
		state.openAIModelSettings()
		if ai.needLogin != "" {
			id := ai.needLogin
			ai.needLogin = ""
			state.aiInspectProvider(id)
			state.aiStartCLILogin(id, false)
		}
	case id == hitAIComposerAdd:
		panel.targetOpen = false
		panel.modelMenu = false
		panel.autoMenu = false
		panel.addMenu = !panel.addMenu
	case id == hitAIModelChip:
		panel.routeOriginalView = false
		state.routePause()
		panel.targetOpen = false
		panel.addMenu = false
		panel.autoMenu = false
		panel.contextMenu.open = false
		panel.modelMenu = !panel.modelMenu
		if panel.modelMenu {
			_, levels, ok := state.aiCurrentModelReasoning()
			panel.modelPickerView = !ok || len(levels) == 0
			panel.modelPickerIndex = -1
			panel.modelPickerQuery = ""
			clear(panel.modelPickerSearchFolded)
			panel.modelSearch = text.Editor{}
			panel.reasoningSlider.Reset()
			panel.reasoningSliderFocus = !panel.modelPickerView
			panel.modelPickerFocus = panel.modelPickerView
			state.aiSyncReasoningSliderValue()
		}
	case id == hitAIModelPickerOpen:
		panel.modelPickerView = true
		panel.modelPickerFocus = true
		panel.modelPickerIndex = -1
		panel.modelPickerQuery = ""
		clear(panel.modelPickerSearchFolded)
		panel.modelSearch = text.Editor{}
	case id == hitAIModelPickerBack:
		panel.modelPickerView = false
		panel.reasoningSlider.Reset()
		panel.reasoningSliderFocus = true
		state.aiSyncReasoningSliderValue()
	case id == hitAIReasoningReset:
		panel.reasoningEffort = ""
		state.aiSyncReasoningSliderValue()
		panel.reasoningSlider.Burst()
	case id == hitRouteOriginal:
		panel.routeOriginalView = true
	case id == hitRouteBack:
		panel.routeOriginalView = false
		panel.modelPickerFocus = true
	case id == hitRouteRestore || id == hitRouteHistory || id == hitRouteLock:
		panel.modelMenu = false
		panel.modelPickerView = false
		panel.routeOriginalView = false
		panel.reasoningSlider.Reset()
		state.routePickerAction(id)
	case id == hitAIModelPickerSettings:
		panel.modelMenu = false
		panel.modelPickerView = false
		panel.reasoningSlider.Reset()
		state.openAIModelSettings()
	case id.Scope() == hitAIModelPickerRow:
		if index, ok := id.In(hitAIModelPickerRow); ok {
			state.aiChooseModelFromPicker(index)
		}
	case id == hitAIAutoScope:
		panel.targetOpen = false
		panel.addMenu = false
		panel.modelMenu = false
		panel.contextMenu.open = false
		panel.autoMenu = !panel.autoMenu
		if panel.autoMenu {
			panel.autoIndex = state.aiCurrentAutoIndex()
			panel.autoFocus = true
			panel.autoTypeahead.Reset()
		}
	case id == hitAIAutoChoiceAsk:
		panel.autoMenu = false
		panel.contextMenu.open = false
		state.dropEscalationApprovals()
		state.setAIMode(agent.ModeAsk)
	case id == hitAIAutoChoiceLow:
		state.aiChooseAgentScope(risk.Low)
	case id == hitAIAutoChoiceMedium:
		state.aiChooseAgentScope(risk.Medium)
	case id == hitAIAutoChoiceHigh:
		state.aiChooseAgentScope(risk.High)
	case id == hitAISend:
		if ai.run != nil {
			state.aiStop()
		} else {
			state.aiPanelSend()
		}
	case id == hitAIApprove:
		state.aiAnswerApproval(true)
	case id == hitAIDecline:
		state.aiAnswerApproval(false)
	case id == hitAIApprovalCopy:
		if len(ai.approvals) > 0 {
			command := ai.approvals[0].request.Summary
			state.aiCopyPanelText(command)
		}
	case id == hitAIApprovalSize:
		panel.approvalLay.expanded = !panel.approvalLay.expanded
	case id == hitAIApprovalOpenPanel:
		if state.fullscreenDesktop() == nil {
			state.setAIPanelOpen(true)
		}
	case id == hitAIToEnd:
		state.aiMessagesToEnd()
	case id.Scope() == hitAIExamples:
		_, _, examples := state.aiEmptyTexts()
		index, _ := id.In(hitAIExamples)
		ai.input = text.Editor{}
		ai.input.Insert(examples[index])
	case id.Scope() == hitAIMentions:
		if index, _ := id.In(hitAIMentions); index < len(panel.mentions) {
			state.acceptMention(panel.mentions[index].name)
		}
	case id.Scope() == hitAIHistoryOpen:
		if index, _ := id.In(hitAIHistoryOpen); index < len(ai.conversations) {
			row := ai.conversations[index]
			query := panel.historySearch.query
			if row.live != nil && (row.live == ai.selected || slices.Contains(ai.background, row.live)) {
				state.aiSwitchConversation(row.live)
			} else {
				state.aiOpenConversation(row.id())
			}
			if !panel.history && query != "" && !strings.Contains(strings.ToLower(row.Title), strings.ToLower(query)) {
				state.openAISearch()
				panel.find.input.editor.Insert(query)
			}
		}
	case id == hitAIHistoryExportAll:
		if panel.history {
			state.openAIHistoryExport(0, "")
		}
	case id.Scope() == hitAIHistoryExport:
		if index, ok := id.In(hitAIHistoryExport); ok && panel.history && index < len(ai.conversations) {
			row := ai.conversations[index]
			if row.id() != 0 {
				state.openAIHistoryExport(row.id(), row.Title)
			}
		}
	case id.Scope() == hitAIHistoryRename:
		if index, ok := id.In(hitAIHistoryRename); ok && index < len(ai.conversations) {
			state.openAIRename(index)
		}
	case id.Scope() == hitAIHistoryDelete:
		if index, _ := id.In(hitAIHistoryDelete); index < len(ai.conversations) {
			state.aiPanelDeleteConversation(index)
		}
	case id.Scope() == hitAIRows:
		if index, _ := id.In(hitAIRows); index < len(panel.rows) {
			panel.rows[index].expanded = !panel.rows[index].expanded
			panel.rows[index].touched = true
		}
	case id.Scope() == hitAILinks:
		if index, ok := id.In(hitAILinks); ok {
			state.aiOpenLink(index)
		}
	case id == hitAICopyAnswer:
		state.aiCopyAnswer()
	case id.Scope() == hitAIEdit:
		if index, ok := id.In(hitAIEdit); ok {
			state.aiEditMessage(index)
		}
	case id == hitAIEditCancel:
		state.aiCancelEdit()
	case id == hitAIEditSend:
		if panel.editRow > 0 {
			state.aiPanelSend()
		}
	case id.Scope() == hitAICopies:
		if index, _ := id.In(hitAICopies); index < panel.copyCount {
			state.aiCopyPanelText(panel.copyTargets[index])
		}
	case id.Scope() == hitAIToolCommandCopy || id.Scope() == hitAIToolOutputCopy:
		if index, ok := id.In(id.Scope()); ok {
			state.aiCopyToolPart(index, id.Scope() == hitAIToolOutputCopy)
		}
	}
	return true
}

// closeAIPanel closes the panel from inside itself: the keyboard goes back to
// the terminal the panel covered.
func (state *State) closeAIPanel() {
	state.ai.panel.focusBack = true
	state.setAIPanelOpen(false)
}

// toggleAIHistory shows the saved conversations in place of the messages, or
// the messages again. The conversation's List is not declared while its history
// is, so the page drops its scroll state; the panel remembers where the reader
// was and puts them back when the conversation returns.
func (state *State) toggleAIHistory() {
	panel := &state.ai.panel
	if !panel.history && panel.messageScroll != nil {
		panel.restoreOffset = panel.messageScroll.Offset
		panel.restoreMessage = !panel.messageScroll.AtEnd()
	}
	state.aiCancelEdit()
	panel.find = aiMessageFind{}
	if panel.history {
		panel.leaveHistory()
	} else {
		panel.history = true
	}
	panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	panel.contextMenu.open = false
	panel.clearAITextSelection()
	if panel.history {
		panel.focusInput = false
		panel.focusTarget = hitAIHistorySearch
		state.aiPanelLoadHistory()
	}
}

// aiCopyToolPart copies the command or the output of the tool card at row index.
// What goes on the clipboard is the command the card ran or the output it got,
// with the output's own line breaks: the card's words, its status and its
// ellipses stay behind.
func (state *State) aiCopyToolPart(index int, output bool) {
	ai := &state.ai
	if index < 0 || index >= len(ai.items) || ai.items[index].kind != aiTool {
		return
	}
	command, result := aiToolCopyTexts(&ai.items[index])
	value := command
	if output {
		value = result
	}
	state.aiCopyPanelText(value)
}

func (state *State) aiCopyFailed(err error) { state.ai.notice = err.Error() }

func (state *State) aiCopyPanelText(value string) {
	if value == "" {
		return
	}
	state.writeClipboardText(value, func() {
		panel := &state.ai.panel
		panel.copied, panel.copiedAt = value, state.now()
	}, state.aiCopyFailed)
}

// aiCopyAnswer copies the last assistant answer as Markdown.
func (state *State) aiCopyAnswer() {
	ai := &state.ai
	for index := len(ai.items) - 1; index >= 0; index-- {
		if ai.items[index].kind != aiAssistant {
			continue
		}
		state.aiCopyPanelText(ai.items[index].text)
		return
	}
}

// aiPanelSend sends the message box; the model line is read from the settings,
// so a send without a model only tells the user how to get one.
//
// The history page is for reading, so a question sent from it starts a
// conversation of its own instead of continuing the one the page covers, and
// the page gives way to it once it goes out. An interjection while a request
// runs belongs to that request's conversation, which the page gives way to.
// Only the user's own send does this: a queued interjection or a retry the
// assistant sends always continues its conversation.
func (state *State) aiPanelSend() {
	ai := &state.ai
	if ai.panel.editRow > 0 {
		state.aiSend()
		return
	}
	if !ai.panel.history {
		state.aiSend()
		return
	}
	if ai.run != nil {
		if state.aiInterject() {
			ai.panel.leaveHistory()
		}
		return
	}
	state.aiSendIn(true)
}

// aiPanelLoadHistory reads the saved conversations for the history list.
func (state *State) aiPanelLoadHistory() {
	state.settleGroupAIHistory()
	ai := &state.ai
	query := ai.panel.historySearch.query
	st, err := state.aiStore()
	if err != nil || st == nil {
		state.setAIHistory(nil, query)
		return
	}
	if query != "" {
		state.searchAIHistory(query)
		return
	}
	list, err := st.Conversations("", aiMaxHistory)
	if err != nil {
		ai.notice = err.Error()
		return
	}
	state.setAIHistory(list, "")
}

func (state *State) aiPanelDeleteConversation(index int) {
	state.settleGroupAIHistory()
	ai := &state.ai
	st, err := state.aiStore()
	if err != nil || st == nil {
		return
	}
	row := ai.conversations[index]
	id := row.id()
	if row.live.busy() {
		return
	}
	if id != 0 {
		if err := st.DeleteConversation(id); err != nil {
			ai.notice = err.Error()
			return
		}
	}
	ai.background = slices.DeleteFunc(ai.background, func(c *aiConversation) bool { return c == row.live })
	if row.live == ai.selected || id != 0 && ai.conv == id {
		query := ai.panel.historySearch.query
		state.aiDiscardTranscript()
		ai.panel.history = true
		ai.panel.historySearch.input.editor.Insert(query)
		ai.panel.historySearch.query = query
	}
	state.aiPanelLoadHistory()
}

// aiTrackPointer follows the pointer for the hover-only actions under the last
// answer. Nothing under the pointer is a hit while it rests on the answer's text,
// so the runtime would not repaint when it enters or leaves; this reports whether
// it did, and the caller asks for the repaint.
func (state *State) aiTrackPointer(event gfx.PointerEvent) (repaint bool) {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return false
	}
	panel := &state.ai.panel
	if event.Kind == gfx.PointerDown && event.Target != hitAISend && (event.Target == hitAIInput || event.Target == hitAIModelChip || event.Target == hitRouteTarget || pointInRect(event.X, event.Y, panel.composer)) {
		state.routePause()
	}
	navigationChanged := false
	previousPointer := panel.pointer
	switch event.Kind {
	case gfx.PointerDown, gfx.PointerMove, gfx.PointerUp:
		panel.pointer = gfx.Point{X: event.X, Y: event.Y}
	case gfx.PointerExit:
		panel.pointer = gfx.Point{}
	default:
		return false
	}
	over := pointInRect(panel.pointer.X, panel.pointer.Y, panel.answer)
	changed := over != panel.answerOver
	panel.answerOver = over
	userHover := -1
	if event.Kind != gfx.PointerExit && state.aiCanEdit() {
		for index := range panel.paintedRows {
			painted := &panel.paintedRows[index]
			if painted.view.kind == aiUser && pointInRect(panel.pointer.X, panel.pointer.Y, painted.view.userHot) {
				userHover = painted.index
				break
			}
		}
	}
	if userHover != panel.userHover {
		panel.userHover = userHover
		changed = true
	}
	if event.Kind == gfx.PointerExit {
		if panel.navHovering || panel.navHoverIndex >= 0 {
			navigationChanged = true
		}
		panel.navHovering, panel.navHoverIndex = false, -1
		if panel.navTouchSet {
			navigationChanged = true
		}
		panel.navTouchSet, panel.navTouchIndex = false, -1
	} else if event.Device == gfx.PointerTouch {
		if panel.navHovering || panel.navHoverIndex >= 0 {
			navigationChanged = true
		}
		panel.navHovering, panel.navHoverIndex = false, -1
	} else {
		overRail := pointInRect(event.X, event.Y, panel.navBounds)
		overTooltip := pointInRect(event.X, event.Y, panel.navTooltipBounds)
		if event.Captured && event.Target != hitAIMessageNavigation && event.Target != hitAIMessageNavigationTooltip {
			overRail, overTooltip = false, false
		}
		wasHovering, wasIndex := panel.navHovering, panel.navHoverIndex
		panel.navHovering = overTooltip
		if overRail {
			panel.navHoverIndex = state.aiMessageNavigationIndexAt(event.Y)
			panel.navHovering = true
		} else if !overTooltip {
			panel.navHoverIndex = -1
		}
		// The wave follows the pointer within a tick as well as across ticks.
		// Horizontal movement within the lane does not change its shape.
		wasOverRail := pointInRect(previousPointer.X, previousPointer.Y, panel.navBounds)
		waveChanged := overRail && (!wasOverRail || previousPointer.Y != event.Y)
		navigationChanged = waveChanged || wasHovering != panel.navHovering || wasIndex != panel.navHoverIndex
	}
	if event.Kind == gfx.PointerDown && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
		!panel.selectionMenu && !panel.contextMenu.open && panel.hasAITextSelection() {
		if _, _, onText := aiTextTarget(event.Target); !onText {
			panel.clearAITextSelection()
			changed = true
		}
	}
	return changed || navigationChanged
}

// aiTextTarget resolves a selectable-text hit to its conversation row and block.
func aiTextTarget(id gfx.ID) (row int, part aiTextPart, ok bool) {
	switch id.Scope() {
	case hitAIAnswerText:
		row, ok = id.In(hitAIAnswerText)
		return row, aiTextPrimary, ok
	case hitAIToolOutputText:
		row, ok = id.In(hitAIToolOutputText)
		return row, aiTextOutput, ok
	default:
		return 0, aiTextPrimary, false
	}
}

// aiScrollbarGeometry turns the message scroller's painted geometry into the
// scroll area geometry viva's scrollbar gesture reads.
func aiScrollbarGeometry(g components.MessageScrollerGeometry) base.ScrollAreaGeometry {
	return base.ScrollAreaGeometry{
		Bounds:        g.Bounds,
		Viewport:      g.Viewport,
		Content:       g.Content,
		VerticalTrack: g.Track,
		VerticalThumb: g.Thumb,
		OffsetY:       g.Offset,
		MaxOffsetY:    g.MaxOffset,
	}
}

// dragAIScrollbar hands the press on the panel's bar to viva's scrollbar: a press
// on the thumb drags it, and a press beside it pages towards the pointer, one page
// at a time, repeating while it is held and stopping when the thumb reaches the
// pointer. The panel keeps only the policy that a conversation being held must not
// be dragged to its end by streaming.
func (state *State) dragAIScrollbar(canvas *gfx.Canvas, scroll *ui.ScrollState, bar gfx.ID, g components.MessageScrollerGeometry, history bool) {
	if scroll == nil || g.MaxOffset <= 0 || g.Viewport.Height <= 0 {
		return
	}
	scroll.Content, scroll.Viewport, scroll.Offset = g.Content.Height, g.Viewport.Height, g.Offset
	frame := base.Frame{Surface: canvas}
	frame.DragScrollbar(scroll, bar, aiScrollbarGeometry(g), base.AxisY)
	if history {
		return
	}
	panel := &state.ai.panel
	if scroll.Dragging() {
		// A held conversation stays where the reader put it: streaming must not
		// drag it to the end under their hand.
		panel.followSuppressed = true
		panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
		scroll.Follow(false)
		return
	}
	if scroll.AtEnd() {
		panel.followSuppressed = false
	}
}

// aiPanelPointer moves the focus to the message box when an example is released,
// and follows a drag of the panel's or the box's edge.
//
// It begins, extends and ends a selection of one conversation text block. The
// text hit is a focusable group outside the Tab order; links and copy buttons
// are declared after it and still win the press.
func (state *State) aiPanelPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	// The panel and its menus are part of the page now: the window gives the
	// page's controls and the open menu's backdrop their presses first. The
	// identities this file paints by hand are outside the page, so a press on
	// them falls through to the gestures below.
	if state.aiMenuShown() {
		if state.aiPageOwns(event.Target) || aiModelPopoverHit(event.Target) || aiAutoPopoverHit(event.Target) {
			// The page's menu rows, SliderBase, and popover controls take their
			// choice in the page's event pass.
			return gfx.EventResult{}, true
		}
		// An open chip menu owns the pointer over the rest of the window.
		return gfx.EventResult{Handled: true}, true
	}
	return state.aiPanelPointerGesture(event)
}

// aiPageOwns reports whether id is named by the page routing the assistant's
// pointer: the workbench page in the main window, or the detached assistant
// window's own page, whose popup menus take their presses and choices in its
// event pass.
func (state *State) aiPageOwns(id gfx.ID) bool {
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelAssistant && w.root != "" {
		return !id.IsZero() && tree.Within(id.Scope(), tree.Feature(w.root))
	}
	return windowPageOwns(id)
}

// aiPanelPointerGesture is what the panel does with a pointer event after the
// page has had it: the scrollbar, a text selection, the mentions, the examples
// and a drag of an edge. A press on a List row that the page gives to its rows
// and one that falls through to the panel's painted identities act the same way.
func (state *State) aiPanelPointerGesture(event gfx.PointerEvent) (gfx.EventResult, bool) {
	panel := &state.ai.panel
	if state.aiMenuShown() {
		// Called by the page for a press while a chip menu is open: the menu owns
		// the window and the press goes nowhere.
		return gfx.EventResult{Handled: true}, true
	}
	if result, handled := state.aiPanelMenuPointer(event); handled {
		return result, true
	}
	if scroll := panel.messageScroll; scroll != nil {
		if result := scroll.DragContent(hitAIMessageViewport, event); result.Handled || result.Repaint {
			if scroll.ContentDragging() {
				panel.followSuppressed = true
				scroll.Follow(false)
			}
			state.aiUpdateScrollPosition(scroll, false)
			return result, true
		}
	}
	primary := event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone
	if event.Kind == gfx.PointerDown && primary {
		if _, _, ok := aiTextTarget(event.Target); ok {
			if result := panel.textSelect.PointerWithText(event, panel.textPointAt, panel.textOf); result.Handled {
				return gfx.EventResult{Handled: true, Repaint: result.Changed, Focus: event.Target}, true
			}
		}
	} else if panel.textSelect.Dragging() {
		// A hovered move does not belong to the press and does not extend the
		// selection, matching the terminal's drag; leaving the window ends the
		// drag and keeps what was selected.
		if result := panel.textSelect.PointerWithText(event, panel.textPointAt, panel.textOf); result.Handled {
			return gfx.EventResult{Handled: true, Repaint: result.Changed}, true
		}
	}
	if event.Kind == gfx.PointerExit {
		if panel.navHovering || panel.navTouchSet {
			panel.navHovering = false
			panel.navHoverIndex = -1
			panel.navTouchIndex, panel.navTouchSet = -1, false
			return gfx.EventResult{Repaint: true}, true
		}
	} else if event.Target == hitAIMessageNavigation || event.Target == hitAIMessageNavigationTooltip {
		previous := panel.navHoverIndex
		overRail := pointInRect(event.X, event.Y, panel.navBounds)
		overTooltip := pointInRect(event.X, event.Y, panel.navTooltipBounds)
		if event.Captured && !overRail && !overTooltip {
			panel.navHovering, panel.navHoverIndex = false, -1
			panel.navTouchIndex, panel.navTouchSet = -1, false
			return gfx.EventResult{Repaint: previous >= 0}, true
		}
		touch := event.Device == gfx.PointerTouch
		panel.navHovering = !touch && overTooltip
		if overRail {
			panel.navHoverIndex = state.aiMessageNavigationIndexAt(event.Y)
			panel.navHovering = !touch
			if touch && (event.Kind == gfx.PointerDown || event.Kind == gfx.PointerUp) {
				panel.navTouchIndex, panel.navTouchSet = panel.navHoverIndex, panel.navHoverIndex >= 0
			}
		} else if !overTooltip {
			panel.navHoverIndex = -1
		}
		if touch {
			panel.navHoverIndex = -1
		}
		changed := previous != panel.navHoverIndex
		// Keep the event unhandled so Viva can complete a normal click on the
		// slider; the separate handled result keeps it out of unrelated panel
		// gestures.
		return gfx.EventResult{Repaint: changed}, true
	} else if event.Kind == gfx.PointerMove && panel.navHovering {
		panel.navHovering, panel.navHoverIndex = false, -1
		panel.navTouchIndex, panel.navTouchSet = -1, false
		return gfx.EventResult{Repaint: true}, true
	}
	if event.Kind == gfx.PointerMove {
		if index, ok := event.Target.In(hitAIMentions); ok && index < len(panel.mentions) && panel.mentionIndex != index {
			panel.mentionIndex = index
			return gfx.EventResult{Repaint: true}, true
		}
	}
	if event.Kind == gfx.PointerUp && (event.Target.Scope() == hitAIExamples || event.Target.Scope() == hitAIMentions) && event.Button == gfx.PointerButtonPrimary {
		// The click that follows fills the prompt in; the box takes the focus so the
		// user can edit it or press Enter.
		return gfx.EventResult{Focus: hitAIInput, Repaint: true}, true
	}
	if event.Kind == gfx.PointerDown && event.Target == hitAIComposerGrip {
		if event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone {
			return gfx.EventResult{}, true
		}
		panel.drag, panel.dragFrom, panel.dragStart = aiDragHeight, event.Y, panel.boxHeight
		return state.aiDrag(event), true
	}
	if panel.drag == aiDragNone {
		return gfx.EventResult{}, false
	}
	switch event.Kind {
	case gfx.PointerMove:
		if event.Captured {
			return state.aiDrag(event), true
		}
	case gfx.PointerUp:
		result := state.aiDrag(event)
		panel.drag = aiDragNone
		state.save()
		result.Handled = true
		return result, true
	case gfx.PointerExit:
		panel.drag = aiDragNone
		return gfx.EventResult{Handled: true}, true
	}
	return gfx.EventResult{Handled: true}, true
}

// aiDrag follows the pointer while the panel's inner edge or the message box's
// top edge is being dragged.
func (state *State) aiDrag(event gfx.PointerEvent) gfx.EventResult {
	ai, panel := &state.ai, &state.ai.panel
	switch panel.drag {
	case aiDragHeight:
		ai.composerHeight = max(panel.dragStart+panel.dragFrom-event.Y, 0)
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

// aiPanelScroll scrolls the message list, or the history list. A wheel over the
// rest of the panel is swallowed: it must not scroll the terminal behind it.
func (state *State) aiPanelScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	// The chip menus are the workbench page's popups: WindowConfig offers the
	// wheel to the page first, and an open menu owns the wheel over the whole
	// window, scrolling its own list where the pointer is over it and going
	// nowhere otherwise.
	if state.aiMenuShown() {
		return gfx.EventResult{Handled: true}, true
	}
	return state.aiPanelScrollGesture(event)
}

// aiPanelScrollGesture is the wheel's work before the page's other scroll
// areas: the composer's own scroll, the conversation or history list, and
// swallowing a wheel over the rest of the panel so the terminal behind it stays
// still.
func (state *State) aiPanelScrollGesture(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	panel := &state.ai.panel
	if state.aiMenuShown() {
		// Called from the page for a wheel over the list control while a chip
		// menu is open: the menu owns the window's wheel.
		return gfx.EventResult{Handled: true}, true
	}
	if panel.approvalPopupRect.Width > 0 && pointInRect(event.X, event.Y, panel.approvalPopupRect) {
		if approval := &panel.approvalLay; approval.scroll != nil && pointInRect(event.X, event.Y, approval.bounds) {
			return approval.scroll.Wheel(event), true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if panel.rect.Width <= 0 || !pointInRect(event.X, event.Y, panel.rect) {
		return gfx.EventResult{}, false
	}
	if approval := &panel.approvalLay; approval.scroll != nil && pointInRect(event.X, event.Y, approval.bounds) {
		return approval.scroll.Wheel(event), true
	}
	if pointInRect(event.X, event.Y, panel.composer) {
		step := event.DeltaY
		if event.Pages != 0 {
			step = event.StepYIn(1, panel.inputLayout.Content.Height)
		}
		panel.inputLayout.ScrollBy(step)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if !panel.listing && len(panel.navRows) > 0 && pointInRect(event.X, event.Y, panel.navBounds) {
		state.ensureAIMessageNavigation()
		beforeOffset, beforeHover, beforeIndex := panel.navScrollOffset, panel.navHovering, panel.navHoverIndex
		step := event.StepYIn(24, panel.navBounds.Height)
		maxOffset := aiMessageNavigationMaxOffset(len(panel.navRows), panel.navBounds.Height)
		panel.navScrollOffset = min(max(panel.navScrollOffset+step, 0), maxOffset)
		panel.navHovering = true
		panel.navHoverIndex = state.aiMessageNavigationIndexAt(event.Y)
		return gfx.EventResult{
			Handled: true,
			Repaint: beforeOffset != panel.navScrollOffset || !beforeHover || beforeIndex != panel.navHoverIndex,
		}, true
	}
	if !pointInRect(event.X, event.Y, panel.list) {
		return gfx.EventResult{Handled: true}, true
	}
	return state.aiPanelScrollBy(event.StepYIn(24, panel.list.Height)), true
}

// aiActiveScroll is the scroll state of the list the panel is showing, or nil
// before its first paint.
func (state *State) aiActiveScroll() (scroll *ui.ScrollState, history bool) {
	panel := &state.ai.panel
	if panel.listing {
		return panel.historyScroll, true
	}
	if panel.emptyScroll != nil {
		return panel.emptyScroll, false
	}
	return panel.messageScroll, false
}

// aiUpdateScrollPosition keeps the panel's history and live conversation state
// in sync with the active viewport after it scrolls.
func (state *State) aiUpdateScrollPosition(scroll *ui.ScrollState, history bool) {
	panel := &state.ai.panel
	if history {
		panel.historyTop = scroll.Offset
	} else if scroll == panel.messageScroll {
		panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
		if scroll.AtEnd() && !scroll.Dragging() {
			panel.followSuppressed = false
		}
	}
}

// aiPanelScrollTo moves the active list to an absolute offset.
func (state *State) aiPanelScrollTo(offset float32) gfx.EventResult {
	scroll, history := state.aiActiveScroll()
	if scroll == nil {
		return gfx.EventResult{Handled: true}
	}
	before := scroll.Offset
	scroll.ScrollTo(min(max(offset, 0), scroll.Max()))
	state.aiUpdateScrollPosition(scroll, history)
	return gfx.EventResult{Handled: true, Repaint: scroll.Offset != before}
}

// aiPanelScrollKey preserves the arrow keys of the composer and other controls.
// Page keys remain available from the rest of the panel.
func (state *State) aiPanelScrollKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	scroll, history := state.aiActiveScroll()
	if scroll == nil {
		return gfx.EventResult{}, false
	}
	step := float32(24)
	switch {
	case event.Target == hitAIHistoryBar && history, event.Target == hitAIMessageBar && !history:
		// A focused scrollbar offers the full set of scroll keys.
	case event.Target == hitAIInput || event.Modifiers != 0:
		return gfx.EventResult{}, false
	case event.Key == gfx.KeyPageUp || event.Key == gfx.KeyPageDown:
	case !history && scroll == state.ai.panel.messageScroll && aiMessageScrollFocus(event.Target) &&
		(event.Key == gfx.KeyUp || event.Key == gfx.KeyDown):
	default:
		return gfx.EventResult{}, false
	}
	if scroll == state.ai.panel.messageScroll {
		step = aiSizes.bodyLine
	}
	result := scroll.Key(event, step)
	if result.Handled {
		state.aiUpdateScrollPosition(scroll, history)
	}
	return result, result.Handled
}

// aiPanelScrollBy moves the list by step pixels. Reaching the end of the
// conversation makes it follow new messages again; leaving it stops that.
func (state *State) aiPanelScrollBy(step float32) gfx.EventResult {
	scroll, _ := state.aiActiveScroll()
	if scroll == nil {
		return gfx.EventResult{Handled: true}
	}
	return state.aiPanelScrollTo(scroll.Offset + step)
}

func (state *State) aiPanelKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	if state.modal != modalNone || event.Target == hitAIToggle {
		return gfx.EventResult{}, false
	}
	// WindowConfig gives the page's controls and shortcuts their keys first; the
	// chip menus are the page's popups, so their rows take keys there too. The
	// identities this file declares by hand are outside the page, so their keys
	// fall through to the handling below.
	if state.aiMenuShown() {
		return state.aiPanelKeyGesture(event)
	}
	if !state.inAIPanel(event.Target) {
		return gfx.EventResult{}, false
	}
	return state.aiPanelKeyGesture(event)
}

// aiPanelKeyGesture is the panel's key handling for an event the page leaves to
// the window. A key the page gives to one of its List rows acts like one aimed
// at the panel's painted identities.
func (state *State) aiPanelKeyGesture(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	if state.modal != modalNone || event.Target == hitAIToggle {
		return gfx.EventResult{}, false
	}
	ai := &state.ai
	panel := &ai.panel
	if state.aiMenuShown() {
		if panel.autoMenu && (event.Target == hitAIAutoScope || aiAutoPopoverHit(event.Target)) {
			if result, handled := state.aiAutoPopoverKey(event); handled {
				return result, true
			}
		}
		if panel.modelMenu && panel.modelPickerView && (event.Target == hitAIModelChip || aiModelPopoverHit(event.Target)) {
			if event.Target == hitAIModelPickerSearch {
				if result, handled := state.aiModelPickerKey(event); handled {
					return result, true
				}
				if event.Key == gfx.KeyEscape {
					return gfx.EventResult{}, true
				}
				return gfx.EventResult{}, false
			}
			// Only the search box uses Enter to accept the highlighted search
			// result; Back, Manage models, and focused rows activate themselves
			// via Viva's standard Enter/Space click delivery, which folds and
			// opens a provider's header. Left and Right fold and open it too.
			if rowIdx, ok := event.Target.In(hitAIModelPickerRow); ok && !event.Release &&
				(event.Key == gfx.KeyDown || event.Key == gfx.KeyUp || event.Key == gfx.KeyLeft || event.Key == gfx.KeyRight) {
				return state.aiModelPickerRowArrowKey(rowIdx, event.Key), true
			}
		}
		switch event.Key {
		case gfx.KeyEscape, gfx.KeyEnter, gfx.KeySpace, gfx.KeyTab:
			return gfx.EventResult{}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if !state.inAIPanel(event.Target) {
		return gfx.EventResult{}, false
	}
	if event.Target == hitAIFindField || event.Target == hitAIHistorySearch {
		result := state.aiSearchKey(event)
		return result, result.Handled
	}
	if result, handled := state.aiMessageNavigationKey(event); handled {
		return result, true
	}
	if event.Target.Scope() == hitAIExamples && (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat {
		return gfx.EventResult{Focus: hitAIInput, Repaint: true}, true
	}
	// Up and Down open the approval menu and focus its current choice.
	if event.Target == hitAIAutoScope && !panel.autoMenu && !event.Repeat &&
		(event.Key == gfx.KeyDown || event.Key == gfx.KeyUp) {
		panel.targetOpen = false
		panel.addMenu = false
		panel.modelMenu = false
		panel.autoMenu = true
		panel.autoIndex = state.aiCurrentAutoIndex()
		panel.autoFocus = true
		panel.autoTypeahead.Reset()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if result, handled := state.aiPanelScrollKey(event); handled {
		return result, true
	}
	if event.Target == hitAITarget && ai.run == nil && !panel.targetOpen && (event.Key == gfx.KeyDown || event.Key == gfx.KeyUp) {
		panel.targetOpen = true
		panel.modelMenu = false
		return handled, true
	}
	if event.Target == hitAIInput {
		if _, composing := ai.input.Composition(); composing {
			return gfx.EventResult{}, false
		}
	}
	if state.aiMentionKey(event) {
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAIInput}, true
	}
	if event.Target == hitAIInput {
		// Up, Down, Home, End and the page keys move by the rows the box wrapped to.
		if movement, extend := components.TextareaMovementForKey(event.Key, event.Modifiers); movement != components.TextareaMoveNone {
			value := ai.input.String()
			to := panel.inputLayout.Move(value, aiByteOffset(value, ai.input.Caret()), movement)
			ai.input.MoveTo(utf8.RuneCountInString(value[:to]), extend)
			return handled, true
		}
	}
	switch event.Key {
	case gfx.KeyEscape:
		if event.Repeat {
			return handled, true
		}
		if panel.find.open {
			state.closeAIFind()
			return handled, true
		}
		if ai.panel.editRow > 0 {
			if _, composing := ai.input.Composition(); composing && event.Target == hitAIInput {
				return gfx.EventResult{}, false // the input method owns Escape
			}
			state.aiCancelEdit()
			return handled, true
		}
		if len(ai.approvals) > 0 {
			state.aiAnswerApproval(false)
			return handled, true
		}
		if panel.history {
			state.toggleAIHistory()
			handled.Focus = hitAIInput
			return handled, true
		}
		if _, _, onText := aiTextTarget(event.Target); (onText || event.Target == hitAIMessageViewport) && panel.hasAITextSelection() {
			// Approvals, history and menus have already had their chance above;
			// at this point Escape belongs to the selected conversation text.
			panel.clearAITextSelection()
			return handled, true
		}
		if _, composing := ai.input.Composition(); composing && event.Target == hitAIInput {
			return gfx.EventResult{}, false // the input method owns Escape
		}
		if event.Target == hitAIInput {
			// Back to the terminal the panel is about.
			return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
		}
	case gfx.KeyEnter:
		switch event.Target {
		case hitAIInput:
			if event.Repeat {
				return handled, true
			}
			if event.Modifiers&gfx.ModifierShift != 0 {
				ai.input.Insert("\n")
				return handled, true
			}
			if !state.ai.settings.sendKey.sendsOnEnter() && !isSendChord(event) {
				// The reader asked for Ctrl+Enter to send: a bare Enter makes a
				// line, the way Shift+Enter does on the default.
				ai.input.Insert("\n")
				return handled, true
			}
			state.aiPanelEnter()
			return handled, true
		case hitAIConfirm:
			if !event.Repeat {
				state.aiAnswerApproval(true)
			}
			return handled, true
		}

	}
	return gfx.EventResult{}, false
}

// aiPanelEnter is Enter in the message box. With a question waiting for an
// answer and nothing typed, it answers yes (when the word is in, if one was
// asked for); otherwise it sends.
func (state *State) aiPanelEnter() {
	ai := &state.ai
	if len(ai.approvals) > 0 && strings.TrimSpace(ai.input.String()) == "" {
		state.aiAnswerApproval(true)
		return
	}
	state.aiPanelSend()
}

// aiPanelShortcut handles the chords of the message box that the native text
// system must not see first. With Ctrl+Enter chosen as the send key,
// Ctrl+Enter (Cmd+Enter on macOS) sends; on the default it is left alone as it
// always was. Ctrl+J (Cmd+J on macOS) starts a new
// line too, for keyboards and input methods where Shift+Enter is taken;
// Shift+Enter itself reaches the native editor as app.TextInsertLineBreak (see
// aiPanelText). On selectable conversation text it owns the copy chord, so a
// selection never falls through to the terminal's copy.
func (state *State) aiPanelShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.inAIPanel(event.Target) && !state.modalBlocksPanel() && !state.aiMenuShown() {
		if chord, ok := keymap.FromEvent(event); ok && state.shortcuts.actionFor(chord) == shortcutFind {
			state.openAISearch()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	// Native windows deliver printable menu keys through OnShortcut.
	if state.ai.panel.autoMenu && state.aiMenuShown() {
		if result, handled := state.aiAutoPopoverKey(event); handled {
			return result, true
		}
	}
	if _, _, onText := aiTextTarget(event.Target); onText || event.Target == hitAIMessageViewport {
		if chord, ok := keymap.FromEvent(event); ok {
			switch state.shortcuts.actionFor(chord) {
			case shortcutCopy:
				if !event.Repeat {
					state.aiCopyTextSelection()
				}
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case shortcutSelectAll:
				if !event.Repeat {
					state.aiSelectAll()
				}
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
	}
	if event.Target == hitAIInput && isSendChord(event) && !state.ai.settings.sendKey.sendsOnEnter() {
		if _, composing := state.ai.input.Composition(); composing {
			// An input method holding a composition owns the keys it is
			// reading, the same way the named-key route leaves them alone.
			return gfx.EventResult{}, false
		}
		if !event.Repeat {
			state.aiPanelEnter()
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Target != hitAIInput || event.Text != "j" || event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 ||
		event.Modifiers&^(gfx.ModifierControl|gfx.ModifierMeta) != 0 {
		return gfx.EventResult{}, false
	}
	if !event.Repeat {
		state.ai.input.Insert("\n")
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// aiItemSelectableText returns the selectable text of an item directly from
// conversation state when its row has not been laid out yet (for example,
// off-screen messages in a long conversation).
func aiItemSelectableText(item *aiItem, part aiTextPart, expanded bool) string {
	switch item.kind {
	case aiAssistant, aiUser, aiNotice:
		if part == aiTextPrimary {
			return item.text
		}
	case aiReasoning:
		if part == aiTextPrimary && expanded {
			return item.text
		}
	case aiTool:
		switch part {
		case aiTextPrimary:
			return aiToolDetail(item)
		case aiTextOutput:
			if expanded && item.result != "" {
				return aiToolShownOutput(item.result)
			}
		}
	}
	return ""
}

// aiToolShownOutput returns the capped tool output string matching aiLayoutTool.
func aiToolShownOutput(result string) string {
	if len(result) <= aiMaxOutBytes {
		return result
	}
	cut := aiMaxOutBytes
	for cut > 0 && !utf8.RuneStart(result[cut]) {
		cut--
	}
	return result[:cut] + "…"
}

// aiTextSurfaces is the total number of selectable text surface slots across
// the entire conversation, including off-screen rows.
func (state *State) aiTextSurfaces() int {
	return len(state.ai.items) * int(aiTextPartCount)
}

// aiTextLength returns the byte length of one surface's selectable text,
// using the cached layout for laid-out rows and falling back to state.ai.items
// for off-screen rows that have not been laid out yet.
func (state *State) aiTextLength(surface int) int {
	row, part := aiTextSurfaceRow(surface)
	if row < 0 || row >= len(state.ai.items) {
		return 0
	}
	panel := &state.ai.panel
	if row < len(panel.rows) && panel.rows[row].valid {
		return panel.textLength(surface)
	}
	expanded := row < len(panel.rows) && panel.rows[row].expanded
	return len(aiItemSelectableText(&state.ai.items[row], part, expanded))
}

// aiHasSelectableText reports whether any conversation row (including
// off-screen rows) holds selectable text.
func (state *State) aiHasSelectableText() bool {
	for surface := range state.aiTextSurfaces() {
		if state.aiTextLength(surface) > 0 {
			return true
		}
	}
	return false
}

// aiTextSelectionText returns the selected text across the whole conversation,
// reading laid-out rows from their layout caches and off-screen rows directly
// from state.ai.items so Select All never omits unvisited messages.
func (state *State) aiTextSelectionText() (string, bool) {
	panel := &state.ai.panel
	if !panel.hasAITextSelection() {
		return "", false
	}
	text := panel.textSelect.Text(state.aiTextSurfaces(), "\n\n", func(surface int, part ui.TextRange) string {
		row, block := aiTextSurfaceRow(surface)
		if row < 0 || row >= len(state.ai.items) {
			return ""
		}
		if row < len(panel.rows) && panel.rows[row].valid {
			if layout := panel.rows[row].textLayout(block); layout != nil {
				return layout.SelectedText(part)
			}
			return ""
		}
		expanded := row < len(panel.rows) && panel.rows[row].expanded
		raw := aiItemSelectableText(&state.ai.items[row], block, expanded)
		start, end := aiPlainTextRange(raw, part)
		return raw[start:end]
	})
	return text, text != ""
}

// aiSelectAll selects all selectable conversation text across every row,
// including off-screen rows that have not been laid out yet.
func (state *State) aiSelectAll() bool {
	panel := &state.ai.panel
	panel.textSelect.SelectAll(state.aiTextSurfaces(), state.aiTextLength)
	return !panel.textSelect.Empty()
}

// aiSelectableHit returns a painted or laid-out selectable text hit identity,
// preferring preferredRow when it holds selectable text.
func (state *State) aiSelectableHit(preferredRow int) gfx.ID {
	panel := &state.ai.panel
	hitFor := func(row int) gfx.ID {
		if row < 0 || row >= len(panel.rows) || row >= aiMaxRowHits {
			return gfx.ID{}
		}
		for part := aiTextPart(0); part < aiTextPartCount; part++ {
			if layout := panel.rows[row].textLayout(part); layout != nil && layout.TextLen() > 0 {
				if part == aiTextOutput {
					return hitAIToolOutputText.At(row)
				}
				return hitAIAnswerText.At(row)
			}
		}
		return gfx.ID{}
	}
	if id := hitFor(preferredRow); !id.IsZero() {
		return id
	}
	for _, painted := range panel.paintedRows {
		if id := hitFor(painted.index); !id.IsZero() {
			return id
		}
	}
	for row := range panel.rows {
		if id := hitFor(row); !id.IsZero() {
			return id
		}
	}
	return gfx.ID{}
}

// aiCopyTextSelection writes the selected conversation text to the clipboard.
// With no selection it does nothing, and in particular never copies a whole row.
func (state *State) aiCopyTextSelection() {
	text, ok := state.aiTextSelectionText()
	if !ok {
		return
	}
	state.writeClipboardText(text, nil, state.aiCopyFailed)
}

// aiPanelEditor serves the single-line fields of the panel: the word that a
// critical action asks to be typed. The message box is a multi-line editor and
// is served by AIPanelInput.
func (state *State) aiPanelEditor(hit gfx.ID) *text.Editor {
	if hit == hitAIConfirm && len(state.ai.approvals) > 0 && state.ai.approvals[0].request.NeedsText {
		return &state.ai.confirm
	}
	if hit == hitAIHistorySearch && state.ai.panel.history {
		return &state.ai.panel.historySearch.input.editor
	}
	if hit == hitAIFindField && state.ai.panel.find.open {
		return &state.ai.panel.find.input.editor
	}
	if hit == hitAIModelPickerSearch && state.ai.panel.modelMenu {
		return &state.ai.panel.modelSearch
	}
	return nil
}

// AIPanelInput resolves the native editor of the assistant's message box. It
// edits the same text.Editor the panel paints, but takes Enter itself: Enter
// accepts the highlighted @ suggestion, or sends the message when no suggestion
// is open. Shift+Enter (app.TextInsertLineBreak) still inserts a line break.
func (state *State) AIPanelInput(context app.TextInputContext) *app.TextInput {
	if context.ID != hitAIInput || state.ai.panel.rect.Width <= 0 {
		return nil
	}
	panel := &state.ai.panel
	panel.input.Editor = nil
	panel.input.State = app.TextStateOf(&state.ai.input)
	if panel.input.OnEvent == nil {
		panel.input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
			return state.aiPanelText(event), nil
		}
	}
	return &panel.input
}

func (state *State) aiPanelText(event app.TextEvent) app.TextState {
	state.tabHover = windowTabHover{}
	ai := &state.ai
	if event.Kind == app.TextPasteNoText || event.Kind == app.TextPaste {
		// What a file manager copied is attached before anything else is done
		// with the paste: it also puts the files' names there as text.
		if state.aiPasteFiles() {
			result := app.TextStateOf(&ai.input)
			result.Redraw = true // the chips changed, not the editor
			return result
		}
	}
	if event.Kind == app.TextPasteNoText {
		// Nothing to insert: a picture on the clipboard is attached instead.
		state.aiPasteImage()
		result := app.TextStateOf(&ai.input)
		result.Redraw = true // the chips changed, not the editor
		return result
	}
	if (event.Kind == app.TextPaste || event.Kind == app.TextInsert) && isLongAIText(event.Text) && state.ai.panel.editRow == 0 {
		// Long text is attached as a file rather than dumped into the message box,
		// keeping the composer responsive and preventing renderer overflow.
		state.aiPasteText(event.Text)
		result := app.TextStateOf(&ai.input)
		result.Redraw = true
		return result
	}
	_, composing := ai.input.Composition()
	if event.Kind == app.TextCommandEvent && !composing && (event.Command == app.TextInsertNewline || event.Command == app.TextInsertTab) {
		if state.aiAcceptSelectedMention() {
			result := app.TextStateOf(&ai.input)
			result.Redraw = true
			return result
		}
		if event.Command == app.TextInsertNewline {
			if state.ai.settings.sendKey.sendsOnEnter() {
				state.aiPanelEnter()
				result := app.TextStateOf(&ai.input)
				result.Redraw = true // the conversation changed, not only the editor
				return result
			}
			// Ctrl+Enter sends here, so Enter reaches the editor as a new line.
			event.Apply(&ai.input)
			return app.TextStateOf(&ai.input)
		}
	}
	event.Apply(&ai.input)
	return app.TextStateOf(&ai.input)
}

// Read the selection before opening the panel can resize the terminal. A
// right click may name a different split from the one with keyboard focus.
func (state *State) addTerminalSelectionToAI(session *Session) {
	if state.elevated || session == nil || session.term == nil || !session.term.selection.selected {
		return
	}
	value := session.term.selection.visibleText(session.term)
	if strings.TrimSpace(value) == "" {
		return
	}
	state.setAIPanelOpen(true)
	if state.ai.panel.editRow != 0 {
		// Switching conversations would cancel a pending edit. Bring the
		// editor and its existing send/cancel controls back into view.
		state.ai.panel.focusInput = true
		return
	}
	state.aiSelectTerminalConversation(session)
	state.appendAISelection(value, strings.ContainsRune(value, '\n') || isLongAIText(value))
}

// addAISelection appends the selected text without replacing a draft selection,
// switching mode or changing which connection the user has chosen.
func (state *State) addAISelection(value string) {
	if state.elevated || strings.TrimSpace(value) == "" {
		return
	}
	state.setAIPanelOpen(true)
	state.appendAISelection(value, isLongAIText(value) && state.ai.panel.editRow == 0)
}

func (state *State) appendAISelection(value string, attach bool) {
	ai := &state.ai
	ai.panel.leaveHistory()
	ai.panel.focusInput = true
	if attach {
		state.aiPasteText(value)
		return
	}
	end := ai.input.RuneCount()
	ai.input.MoveTo(end, false)
	if end != 0 {
		value = "\n\n" + value
	}
	ai.input.Insert(value)
}

// aiAskAboutSelection prepares a question about the selected terminal output.
func (state *State) aiAskAboutSelection(session *Session) {
	if session.term == nil || !session.term.selection.selected {
		return
	}
	selection := session.term.selection
	quoted := strings.TrimSpace(selection.visibleText(session.term))
	if quoted == "" {
		return
	}
	const limit = 4000
	if len(quoted) > limit {
		cut := limit
		for cut > 0 && quoted[cut]&0xc0 == 0x80 {
			cut--
		}
		quoted = quoted[:cut] + "\n…"
	}
	state.setAIMode(agent.ModeAsk)
	state.openAIPanelWith(state.aiReferencePrompt(session, state.messages.AIPanel.PromptSelectionFn+"\n```\n"+quoted+"\n```\n"))
}

// aiExplainOutput puts the question about the terminal's recent output in the
// message box; Ask mode sends the screen's text along with it.
func (state *State) aiExplainOutput(session *Session) {
	state.setAIMode(agent.ModeAsk)
	state.openAIPanelWith(state.aiReferencePrompt(session, state.messages.AIPanel.PromptExplain))
}

// aiAskAboutSFTP opens and focuses the assistant composer with the full decoded
// path(s) of the selected entries in view (or the current directory when no row
// is selected), without sending the message or changing the Ask/Agent mode.
func (state *State) aiAskAboutSFTP(session *Session, view *sftpView) {
	if state.elevated || view == nil {
		return
	}
	prompt := formatAIFilePrompt(sftpAskAIPaths(view))
	if prompt == "" {
		return
	}
	if ref := state.sftpAIReferenceSession(session, view); ref != nil {
		prompt = state.aiReferencePrompt(ref, prompt)
	}
	if view.detached == nil && !state.sidePanelDetached(sidePanelFiles) && state.filesPanelShown() &&
		state.viewport.Width > 0 && !state.workspaceDockPlan(state.deck.ActiveWorkspace(), state.viewport).docked(sidePanelFiles) {
		// On a narrow window the files panel is a modal drawer whose focus trap
		// would contend with focus; dismiss it first.
		state.hideFilesPanel(session)
	}
	state.openAIPanelWith(prompt)
	fromDetached := state.moduleWindows.detachedInput || (view.detached != nil && view.detached.detached)
	if fromDetached && !state.sidePanelDetached(sidePanelAssistant) && state.options.Raise != nil {
		state.options.Raise()
	}
}

// sftpAskAIPaths returns the full decoded paths of the selected rows in view's
// active folder, falling back to the folder's own path when nothing is selected.
func sftpAskAIPaths(view *sftpView) []string {
	if view == nil {
		return nil
	}
	folder, local := view.active(), view.local
	if folder == nil {
		return nil
	}
	var paths []string
	for index := range folder.rows {
		row := folder.rows[index]
		if !row.selected {
			continue
		}
		location := joinSFTPPath(local, folder.path, row.entry.Name)
		if decoded := folder.displayFilename(location); decoded != "" {
			paths = append(paths, decoded)
		}
	}
	if len(paths) == 0 && folder.path != "" {
		if decoded := folder.displayFilename(folder.path); decoded != "" {
			paths = append(paths, decoded)
		}
	}
	return paths
}

func aiInlineCodePath(location string) string {
	if !strings.ContainsRune(location, '`') {
		return "`" + location + "`"
	}
	longest, run := 0, 0
	for _, r := range location {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(location, "`") || strings.HasSuffix(location, "`") ||
		strings.HasPrefix(location, " ") || strings.HasSuffix(location, " ") {
		return fence + " " + location + " " + fence
	}
	return fence + location + fence
}

func formatAIFilePrompt(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	if len(paths) == 1 {
		return aiInlineCodePath(paths[0]) + " "
	}
	var b strings.Builder
	for _, p := range paths {
		b.WriteString(aiInlineCodePath(p))
		b.WriteByte('\n')
	}
	return b.String()
}

// sftpAIReferenceSession resolves the live terminal session that an SFTP path
// belongs to for @mention tagging, returning nil for local panes of remote
// sessions, dual-pane local tabs, and standalone SFTP connections without a
// live terminal session.
func (state *State) sftpAIReferenceSession(session *Session, view *sftpView) *Session {
	if view == nil {
		return nil
	}
	if view.local && !view.localOnly {
		return nil
	}
	if view.paneTab != nil {
		if view.paneTab.sourceSessionID == 0 {
			return nil
		}
		ref, ok := state.sessionByIDPointer(view.paneTab.sourceSessionID)
		if !ok {
			return nil
		}
		return ref
	}
	if session == nil || session.ID == 0 {
		return nil
	}
	if ref, ok := state.sessionByIDPointer(session.ID); ok {
		return ref
	}
	return session
}

// A menu shortcut references its source without changing a locked target.
// Compare against aiPersistentTarget so a detached Files sidebar for session B
// still prefixes @B when the main window stays on session A.
func (state *State) aiReferencePrompt(session *Session, prompt string) string {
	if state.aiPersistentTarget().ID != sessionHandle(session.ID) {
		for _, name := range state.mentionNames(nil) {
			if name.session == session.ID {
				return "@" + name.name + " " + prompt
			}
		}
	}
	return prompt
}

// aiOpenLink opens the link behind hit number index of the last paint.
func (state *State) aiOpenLink(index int) {
	panel := &state.ai.panel
	for n := panel.linkRows - 1; n >= 0; n-- {
		entry := panel.linkTable[n]
		if index < entry.base || entry.row >= len(panel.rows) {
			continue
		}
		if dest := panel.rows[entry.row].md.Link(index - entry.base); dest != "" {
			state.openExternal(dest)
		}
		return
	}
}
