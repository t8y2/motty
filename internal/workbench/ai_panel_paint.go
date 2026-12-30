package workbench

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

// Metrics of the panel, in logical pixels.
const (
	aiPad          = float32(14)       // the margin around everything in the column
	aiGap          = float32(10)       // between two messages
	aiAnswerAction = float32(26)       // the last answer's copy and usage row
	aiTitleRow     = infoBarHeight - 1 // with the divider under it, as tall as the terminal's info bar beside it, whose last pixel is its line
	aiButton       = float32(28)
	aiMaxLines     = 4096 // the most lines one message is laid out in
)

// aiTextMetrics are the panel's text sizes at the interface text size in
// effect. The panel is window text, not a terminal grid: its body is the
// window's body size and its smaller runs the window's caption size, so the
// size the user chooses reaches the panel like every other page. The line
// heights keep the panel's own leading over each size.
type aiTextMetrics struct {
	body, bodyLine         float32
	title, titleLine       float32
	small, smallLine       float32
	mono, monoLine         float32
	approval, approvalLine float32
}

// aiSizes is the panel's text at the current metrics; applyMetrics rebuilds
// it together with the metrics it was derived from.
var aiSizes = aiTextMetricsAt(metrics)

func aiTextMetricsAt(m gfx.Metrics) aiTextMetrics {
	return aiTextMetrics{
		body: m.FontSizeM, bodyLine: m.FontSizeM + 6,
		title: m.FontSizeM + 1, titleLine: m.FontSizeM + 10,
		small: m.FontSizeS, smallLine: m.FontSizeS + 5,
		mono: m.FontSizeS, monoLine: m.FontSizeS + 7,
		approval: m.FontSizeS, approvalLine: m.FontSizeS + 3,
	}
}

// aiPanelPart names the assistant's container in the workbench page. The page
// declares one Part-named, window-filling box for the panel, and the panel's
// body, menus and text live under it: their identities are the page's, so the
// page routes its controls, menus and wheel, while the identities this package
// names by hand (aiPanelHits) keep their own place.
const aiPanelPart = "ai-panel"

// aiPanelScope is where the workbench page names the assistant's elements.
func aiPanelScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(aiPanelPart))
}

// aiPanelPageScratch is what the panel's declaration measures before declaring
// its body, so the body's view reads the values instead of measuring them again.
type aiPanelPageScratch struct {
	boxHeight, composerBarHeight, editFooterHeight float32
	showSetup                                      bool
	setupLabel, setupSummary                       string
}

// aiRowView is the measured form of one message: its wrapped lines and the height
// they add up to. It is rebuilt only when what it was built from changed, so
// repainting a long conversation measures nothing. Nothing in it says where
// anything goes: the row is declared with flex at the position the sum of the
// heights above it gives.
type aiRowView struct {
	targetLabel string
	// What the layout was built from.
	valid    bool
	built    bool // expanded when built
	kind     aiItemKind
	status   aiToolStatus
	width    float32
	cell     float32
	size     float32 // the body size the lines were laid out at
	title    string
	textData *byte
	textLen  int
	resData  *byte
	resLen   int
	argData  *byte
	argLen   int
	attData  *aiAttachmentRef
	attLen   int

	expanded bool // the reasoning or output is open
	// touched says the user opened or closed the row. A thought nobody has
	// touched is open while the model writes it and folds once it moves on.
	touched bool
	actions bool // the last assistant message reserves room for copy and usage
	// userHot is a user message and its action strip, where its edit button
	// shows while the pointer rests there.
	userHot gfx.Rect

	top      float32 // below the top of the list, set by every paint
	height   float32
	textRect gfx.Rect // the painted Markdown body, for pointer selection
	// lines are the wrapped lines of a user message, a reasoning or a notice; of a
	// tool card the first commandLines are its command, the rest its output.
	lines        []string
	commandLines int
	// An assistant message is Markdown: parsed once, laid out by Viva.
	doc markdown.Document
	md  components.MarkdownView
	// User messages and tool cards use plain-text source maps for the same
	// selection contract. Their slots are transient geometry of the last paint.
	plain       [aiTextPartCount]aiPlainTextView
	textSlots   [aiTextPartCount]ui.Box
	textSlotSet [aiTextPartCount]bool

	detail  string // the command or path a tool card shows
	excerpt string // the first line of a tool's output
	// What the card's copy buttons put on the clipboard: the command whole, and
	// the output as it came, of which the card shows only the start.
	copyCommand string
	copyOutput  string
}

func (v *aiRowView) current(item *aiItem, width, cell float32, title string) bool {
	return v.valid && v.kind == item.kind && v.status == item.status && v.width == width && v.cell == cell &&
		v.size == aiSizes.body &&
		v.targetLabel == item.targetLabel &&
		v.built == v.expanded && v.title == title &&
		v.textData == unsafe.StringData(item.text) && v.textLen == len(item.text) &&
		v.resData == unsafe.StringData(item.result) && v.resLen == len(item.result) &&
		v.argData == unsafe.StringData(item.call.Arguments) && v.argLen == len(item.call.Arguments) &&
		v.attData == unsafe.SliceData(item.attachments) && v.attLen == len(item.attachments)
}

// runeCells is how many terminal cells a rune takes: two for the wide scripts.
func runeCells(r rune) int {
	switch {
	case r < 0x1100:
		return 1
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE6F, r >= 0xFF00 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6, r >= 0x1F300 && r <= 0x1FAFF, r >= 0x20000 && r <= 0x3FFFD:
		return 2
	}
	return 1
}

// monoBreak is where to cut s so that at most cols cells remain in the first part.
func monoBreak(s string, cols int) (end int, done bool) {
	used := 0
	for index, r := range s {
		width := runeCells(r)
		if used+width > cols && used > 0 {
			return index, false
		}
		used += width
	}
	return len(s), true
}

// aiMonoWrap lays value out in lines of at most cols cells, appending them to dst.
// It stops after maxLines and reports whether text was left out.
func aiMonoWrap(dst []string, value string, cols, maxLines int) ([]string, bool) {
	count := 0
	for {
		line, rest, more := strings.Cut(value, "\n")
		line = strings.TrimSuffix(line, "\r")
		for start := 0; ; {
			if count == maxLines {
				return dst, true
			}
			end, done := monoBreak(line[start:], cols)
			dst = append(dst, line[start:start+end])
			count++
			start += end
			if done {
				break
			}
		}
		if !more {
			return dst, false
		}
		value = rest
	}
}

// aiWrap appends value, wrapped as body text of the given size, to the lines of
// view and returns how many lines that made.
func (state *State) aiWrap(canvas *gfx.Canvas, view *aiRowView, value string, size, width float32) int {
	panel := &state.ai.panel
	panel.wrapped = canvas.WrapLines(panel.wrapped[:0], value, size, gfx.WeightRegular, width, aiMaxLines)
	view.lines = append(view.lines, panel.wrapped...)
	return len(panel.wrapped)
}

// aiToolDetail is what a tool card shows under its name: the command, the
// path, or the raw arguments, cut to what the card has room for.
func aiToolDetail(item *aiItem) string { return aiToolDetailCut(item, aiDetailArgs) }

// aiToolDetailCut is aiToolDetail with a caller's own cut: zero takes the
// arguments whole, which is what the card's copy button does, a card having no
// room being no reason to copy less than the call was given.
func aiToolDetailCut(item *aiItem, cut int) string {
	arguments := item.call.Arguments
	if arguments == "" || arguments == "{}" {
		return ""
	}
	// The steps of a desktop_act read as the user approved them.
	if item.call.Name == tools.NameDesktopAct {
		if args, err := tools.DecodeDesktopAct([]byte(arguments)); err == nil {
			return gate.DesktopActSummary(args.Actions)
		}
	}
	var parsed struct {
		Command string `json:"command"`
		Path    string `json:"path"`
		Query   string `json:"query"`
		URL     string `json:"url"`
	}
	if json.Unmarshal([]byte(arguments), &parsed) == nil {
		switch {
		case parsed.Command != "":
			return parsed.Command
		case parsed.Path != "":
			return parsed.Path
		case (item.call.Name == tools.NameWebSearch || item.call.Name == tools.NameSettingsSearch) && parsed.Query != "":
			return parsed.Query
		case item.call.Name == tools.NameWebFetch && parsed.URL != "":
			return parsed.URL
		}
	}
	if cut > 0 && len(arguments) > cut {
		end := cut
		for end > 0 && !utf8.RuneStart(arguments[end]) {
			end--
		}
		return arguments[:end] + "…"
	}
	return arguments
}

// aiToolCopyTexts is what a tool card's copy buttons put on the clipboard: the
// command it ran and the output it got, each on its own and both as they came,
// without the words, the status or the ellipses of the card around them.
func aiToolCopyTexts(item *aiItem) (command, output string) {
	if item == nil {
		return "", ""
	}
	return aiToolDetailCut(item, 0), item.result
}

// aiExcerpt is the first line with text in it, cut to a short length.
func aiExcerpt(result string) string {
	for _, line := range strings.SplitN(result, "\n", 40) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > 56 {
			return string(runes[:56]) + "…"
		}
		return line
	}
	return ""
}

// aiToolTitle is the localized name of a tool.
func aiToolTitle(m i18n.AIPanelMessages, name string) string {
	switch name {
	case tools.NameHostQuery:
		return m.ToolHostsQuery
	case tools.NameHostEdit:
		return m.ToolHostsEdit
	case tools.NameSettingsSearch:
		return m.ToolSettingsSearch
	case tools.NameSettingsSet:
		return m.ToolSettingsSet
	case tools.NameNoteQuery:
		return m.ToolNotesQuery
	case tools.NameNoteEdit:
		return m.ToolNotesEdit
	case tools.NameWebSearch:
		return m.ToolWebSearch
	case tools.NameWebFetch:
		return m.ToolWebFetch
	case tools.NameListSessions:
		return m.ToolListSessions
	case tools.NameTerminalRead:
		return m.ToolTerminalRead
	case tools.NameTerminalExec:
		return m.ToolTerminalExec
	case tools.NameTerminalExecMany:
		return m.ToolTerminalExecMany
	case tools.NameSFTPList:
		return m.ToolSFTPList
	case tools.NameSFTPRead:
		return m.ToolSFTPRead
	case tools.NameSFTPWrite:
		return m.ToolSFTPWrite
	case tools.NameSFTPRemove:
		return m.ToolSFTPRemove
	case tools.NameUploadSelected:
		return m.Upload
	case tools.NameDesktopScreenshot:
		return m.ToolDesktopShot
	case tools.NameDesktopAct:
		return m.ToolDesktopAct
	}
	return name
}

func aiToolIcon(name string) uint8 {
	switch name {
	case tools.NameTerminalExec, tools.NameTerminalExecMany, tools.NameTerminalRead:
		return iconTerminal
	case tools.NameListSessions, tools.NameHostQuery, tools.NameHostEdit:
		return iconHosts
	case tools.NameDesktopScreenshot, tools.NameDesktopAct:
		return iconDesktop
	case tools.NameSettingsSet:
		return iconSettings
	case tools.NameWebSearch, tools.NameSettingsSearch:
		return iconSearch
	case tools.NameWebFetch:
		return iconGlobe
	}
	return iconFile
}

// aiStatusText is the words and the color a tool's status is shown with.
func (state *State) aiStatusText(status aiToolStatus) (string, gfx.Color) {
	m, pal := state.messages.AIPanel, state.pal
	switch status {
	case aiToolWaiting:
		return m.StatusWaiting, pal.warning
	case aiToolDone:
		return m.StatusDone, pal.success
	case aiToolFailed:
		return m.StatusFailed, pal.danger
	case aiToolDenied:
		return m.StatusDenied, pal.muted
	}
	return m.StatusRunning, pal.muted
}

func (state *State) aiRiskText(level risk.Level) string {
	m := state.messages.AIPanel
	switch level {
	case risk.Medium:
		return m.RiskMedium
	case risk.High:
		return m.RiskHigh
	case risk.Critical:
		return m.RiskCritical
	}
	return m.RiskLow
}

// aiRiskColors are the badge's text color and its fill for a level.
func (state *State) aiRiskColors(level risk.Level) (foreground, fill gfx.Color) {
	pal := state.pal
	switch level {
	case risk.Medium:
		return pal.warning, withAlpha(pal.warning, 0.16)
	case risk.High:
		orange := gfx.Color{
			Red: (pal.warning.Red + pal.danger.Red) / 2, Green: (pal.warning.Green + pal.danger.Green) / 2,
			Blue: (pal.warning.Blue + pal.danger.Blue) / 2, Alpha: 1,
		}
		return orange, withAlpha(orange, 0.18)
	case risk.Critical:
		return pal.onAccent, pal.danger
	}
	return pal.success, withAlpha(pal.success, 0.16)
}

// The sizes the parts of a row are made of. A row's height is measured from
// these (aiBuild) and declared with the same numbers (declareAIRow), so the two
// agree; flex never has to be asked how tall a row is.
const (
	aiUserPadY = float32(8)  // inside a user bubble
	aiUserPadX = float32(10) //
	// aiUserWidth is the most of a row a question's bubble takes, the share a
	// chat bubble wraps at in Viva (ui.Bubble): the answer beside it keeps the
	// full row for its tables and code.
	aiUserWidth       = 0.8
	aiUserAction      = float32(26) // the edit action under a question
	aiNoticePadY      = float32(8)  // inside a notice
	aiNoticePadX      = float32(12) //
	aiReasonHeader    = float32(24) // the line that opens and closes a reasoning row
	aiReasonBody      = float32(10) // what an open reasoning row adds to its lines
	aiBoxPad          = float32(6)  // around the lines of a tool's command or output
	aiToolPadY        = float32(8)  // above and below the parts of a tool card
	aiToolPad         = float32(10) // at the sides of a tool card
	aiToolAfterHeader = float32(8)  // under the name line, before the target or command that follows it: the card edge's own padding, so the line sits centered
	aiToolAfterCmd    = float32(6)  // between a tool's command and its output strip
	aiToolAfterOut    = float32(4)  // under a tool's output
	aiToolAfterTarget = float32(4)  // under the connection a cross-connection call ran on
	aiToolHeader      = float32(22) // the name line and the output strip
	aiDetailArgs      = 300         // how much of a card's other arguments the card shows
	aiMaxDetail       = 6
	aiMaxOutput       = 16
	aiMaxOutBytes     = 8192
)

// The copy button of a tool's command or output: its size, the gap before it,
// and the room a box's wrapped lines leave for both beside them.
const (
	aiCopyButton = float32(20) // as the approval card's copy button
	aiCopyGap    = float32(6)  // between a box's lines and its copy button
	aiCopyColumn = aiCopyButton + aiCopyGap
)

// aiBuild measures one message for the given width: the lines it wraps to and its
// height.
func (state *State) aiBuild(canvas *gfx.Canvas, view *aiRowView, item *aiItem, width, cell, cellHeight float32, title string) {
	// A thought's state is settled by declareAIMessageRow before it is built.
	if view.kind != item.kind && item.kind != aiReasoning {
		view.expanded, view.touched = false, false
	}
	*view = aiRowView{
		targetLabel: item.targetLabel,
		valid:       true, built: view.expanded, kind: item.kind, status: item.status, width: width, cell: cell, size: aiSizes.body, title: title,
		textData: unsafe.StringData(item.text), textLen: len(item.text),
		resData: unsafe.StringData(item.result), resLen: len(item.result),
		argData: unsafe.StringData(item.call.Arguments), argLen: len(item.call.Arguments),
		attData: unsafe.SliceData(item.attachments), attLen: len(item.attachments),
		expanded: view.expanded, touched: view.touched, top: view.top, lines: view.lines[:0], doc: view.doc, md: view.md, plain: view.plain,
	}
	switch item.kind {
	case aiUser:
		inner := max(width*aiUserWidth-2*aiUserPadX, 40)
		view.plain[aiTextPrimary].layoutBody(canvas, item.text, aiSizes.body, aiSizes.bodyLine, inner, aiMaxLines)
		view.lines = view.plain[aiTextPrimary].appendLines(view.lines)
		view.height = 2*aiUserPadY + float32(len(view.lines))*aiSizes.bodyLine + aiUserAction
		if len(item.attachments) > 0 {
			view.detail = aiAttachmentNames(item.attachments)
			view.height += aiAttachedLine
		}
	case aiTargetChange:
		view.detail = fmt.Sprintf(state.messages.AIPanel.TargetSwitchedFmt, item.text)
		view.height = 30
	case aiAssistant:
		view.doc.Parse(item.text)
		// A streamed answer grows a few bytes at a time: laying out all of it
		// again for every delta costs the whole answer per frame, so the view
		// keeps what did not change. It lays the whole answer out when anything
		// but the text did.
		view.height = view.md.LayoutAppend(canvas, components.MarkdownStyle{
			Size: aiSizes.body, LineHeight: aiSizes.bodyLine, MonoFace: state.terminalFontFace, CodeInset: 28, Highlight: highlightCode,
			FillTables: true,
		}, &view.doc, width)
	case aiReasoning:
		view.height = aiReasonHeader
		if view.expanded {
			view.plain[aiTextPrimary].layoutBodyAppend(canvas, item.text, aiSizes.small, aiSizes.smallLine, max(width-14, 1), aiMaxLines)
			view.lines = view.plain[aiTextPrimary].appendLines(view.lines)
			view.height += aiReasonBody + float32(len(view.lines))*aiSizes.smallLine
		} else {
			view.plain[aiTextPrimary].reset("")
		}
	case aiNotice:
		view.plain[aiTextPrimary].layoutBody(canvas, item.text, aiSizes.small, aiSizes.smallLine, max(width-2*aiNoticePadX, 1), aiMaxLines)
		view.lines = view.plain[aiTextPrimary].appendLines(view.lines)
		view.height = 2*aiNoticePadY + float32(len(view.lines))*aiSizes.smallLine
	case aiTool:
		state.aiLayoutTool(view, item, width, cell, cellHeight)
	}
}

// aiBlockHeight is the height of a box around count lines of the terminal's
// font, at least as tall as the copy button in the box's first line.
func aiBlockHeight(count int, cellHeight, pad float32) float32 {
	return max(float32(count)*cellHeight, aiCopyButton) + 2*pad
}

// aiLayoutTool measures a tool card: header, the command, and the output.
func (state *State) aiLayoutTool(view *aiRowView, item *aiItem, width, cell, cellHeight float32) {
	view.detail = aiToolDetail(item)
	view.excerpt = aiExcerpt(item.result)
	command, output := &view.plain[aiTextPrimary], &view.plain[aiTextOutput]
	command.reset("")
	output.reset("")
	view.copyCommand, view.copyOutput = aiToolCopyTexts(item)
	// A box's lines leave the room its copy button takes beside them.
	cols := max(int((width-2*aiToolPad-2*aiBoxPad-aiCopyColumn)/cell), 8)
	height := 2*aiToolPadY + aiToolHeader
	if view.targetLabel != "" || view.detail != "" {
		height += aiToolAfterHeader
	}
	if view.targetLabel != "" {
		height += aiSizes.smallLine + aiToolAfterTarget
	}
	if view.detail != "" {
		command.layoutMono(view.detail, cols, aiMaxDetail, cell, cellHeight)
		view.lines = command.appendLines(view.lines)
		view.commandLines = len(view.lines)
		height += aiBlockHeight(view.commandLines, cellHeight, aiBoxPad) + aiToolAfterCmd
	}
	if item.result != "" {
		height += aiToolHeader
		if view.expanded {
			shown := item.result
			if len(shown) > aiMaxOutBytes {
				cut := aiMaxOutBytes
				for cut > 0 && !utf8.RuneStart(shown[cut]) {
					cut--
				}
				shown = shown[:cut]
			}
			more := output.layoutMono(shown, cols, aiMaxOutput, cell, cellHeight)
			if more || len(shown) < len(item.result) {
				output.appendSynthetic("…")
			}
			view.lines = output.appendLines(view.lines)
			height += aiBlockHeight(len(output.lines), cellHeight, aiBoxPad) + aiToolAfterOut
		}
	}
	view.height = height
}

// aiScrollbarTheme keeps the narrow thumb visible against the panel at rest,
// and gives hover and press a clear contrast increase.
func (state *State) aiScrollbarTheme() gfx.Theme {
	theme := state.Theme()
	theme.Border = state.pal.faint
	theme.MutedForeground = state.pal.text
	return theme
}

// aiScrollbarValue reports the active list's position, formatted only when the
// visible percentage changes so a streaming repaint does not allocate for it.
func (state *State) aiScrollbarValue(history bool, offset, maximum float32) string {
	bar := &state.ai.panel.scrollbar
	percent := 0
	if maximum > 0 {
		percent = min(max(int(offset*100/maximum+0.5), 0), 100)
	}
	if bar.value == "" || bar.valueHistory != history || bar.percent != percent {
		bar.value = strconv.Itoa(percent) + "%"
		bar.percent, bar.valueHistory = percent, history
	}
	return bar.value
}

// aiPanelBeginPaint forgets the geometry of the previous paint, so a panel that
// is not painted again stops catching the wheel, and makes sure the workbench
// page will declare it.
func (state *State) aiPanelBeginPaint() {
	panel := &state.ai.panel
	if scroll := panel.messageScroll; scroll != nil {
		// A wheel, drag or jump can change the offset between paints, including
		// just before a lane change remeasures the list.
		panel.messageOffset = scroll.Offset
	}
	panel.rect, panel.list, panel.listing = gfx.Rect{}, gfx.Rect{}, false
	panel.approvalPopupRect = gfx.Rect{}
	panel.scrollbar.geometry = components.MessageScrollerGeometry{}
	panel.messageScroll, panel.historyScroll, panel.emptyScroll = nil, nil, nil
	panel.approvalLay.bounds, panel.approvalLay.scroll = gfx.Rect{}, nil
	panel.paintedRows = panel.paintedRows[:0]
	panel.paintedHistory = panel.paintedHistory[:0]
	panel.copySlots = panel.copySlots[:0]
	panel.rowSlots = panel.rowSlots[:0]
	panel.declared = false
	panel.menusShown = false
	panel.copyCount = 0
	panel.answer = gfx.Rect{}
	panel.linkRows, panel.linkBase = 0, 0
}

// aiPanelMode is how the last paint placed the panel: a card beside a section, a
// column the panes made room for, or a drawer over the window.
type aiPanelMode uint8

const (
	aiPanelSection aiPanelMode = iota
	aiPanelDocked
	aiPanelDrawer
)

// declareAIPanel declares the assistant in the workbench page: one Part-named box
// over the window, holding the panel at the rect this window gives it and, above
// it, the open chip menus. The page names them, so pointer, key, wheel and text
// routing go through the page rather than a page of the panel's own.
func (state *State) declareAIPanel() {
	panel := &state.ai.panel
	if !state.aiPanelVisible() || state.sidePanelDetached(sidePanelAssistant) || panel.declared {
		return
	}
	panel.declared = true
	size := gfx.Size{Width: ui.PageBounds().Width, Height: ui.PageBounds().Height}
	if panel.overDraw == nil {
		panel.overDraw = state.paintAIPanelOver
	}
	ui.Part(aiPanelPart)
	ui.Key("panel")
	ui.Stack().Absolute().Inset(0).Children(func() {
		switch {
		case state.aiSection(size).ok:
			panel.mode = aiPanelSection
			state.declareAISectionPanel(size)
		case state.aiDocked(state.deck.ActiveWorkspace(), size):
			panel.mode = aiPanelDocked
			state.declareAIDockedPanel(size)
		default:
			panel.mode = aiPanelDrawer
			state.declareAIDrawer(size)
		}
	})
}

// declareAISectionPanel declares the card beside a section: the rounded card the
// section makes room for, and its body inside it.
func (state *State) declareAISectionPanel(size gfx.Size) {
	panel, pal := &state.ai.panel, state.pal
	section := state.aiSection(size)
	bounds := section.card
	panel.rect = bounds
	state.declareDockHandle(sidePanelAssistant, bounds, aiTitleRow)
	dockPanelBody(sidePanelAssistant, bounds).
		Background(state.wallpaperSurface(pal.workspace)).Border(1, pal.windowStroke).Radius(radius.surface).Children(func() {
		state.declareAIPanelBody()
	})
	state.declareDockDivider(sidePanelAssistant, state.messages.AIPanel.ResizePanel, section.gap, gfx.Point{}, false)
}

// declareAIDockedPanel declares the column beside the panes of a workspace, where
// the panes left it room.
func (state *State) declareAIDockedPanel(size gfx.Size) {
	panel := &state.ai.panel
	placement := state.workspaceDockPlan(state.deck.ActiveWorkspace(), size).at[sidePanelAssistant]
	bounds := placement.Panel
	panel.rect = bounds
	state.declareDockHandle(sidePanelAssistant, bounds, aiTitleRow)
	dockPanelBody(sidePanelAssistant, bounds).
		Background(state.wallpaperSurface(state.pal.workspace)).Children(func() {
		state.declareAIPanelBody()
	})
	state.declareDockPlacement(sidePanelAssistant, state.messages.AIPanel.ResizePanel, placement)
}

// Use the workspace viewport so the drawer never covers the native title bar.
func (state *State) declareAIDrawer(size gfx.Size) {
	panel := &state.ai.panel
	viewport := state.visibleWorkspacePixelBounds(size)
	side := state.panelDrawerSide(sidePanelAssistant)
	extent := state.panelDrawerExtent(sidePanelAssistant, state.aiPreferredWidth(size), size)
	var bounds, gap gfx.Rect
	switch side {
	case ui.DrawerLeft:
		extent = min(extent, viewport.Width)
		bounds = gfx.Rect{X: viewport.X, Y: viewport.Y, Width: extent, Height: viewport.Height}
		gap = gfx.Rect{X: bounds.Right() - 1, Y: bounds.Y, Width: 1, Height: bounds.Height}
	case ui.DrawerRight:
		extent = min(extent, viewport.Width)
		bounds = gfx.Rect{X: viewport.X + viewport.Width - extent, Y: viewport.Y, Width: extent, Height: viewport.Height}
		gap = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: 1, Height: bounds.Height}
	default:
		extent = min(extent, viewport.Height)
		bounds = gfx.Rect{X: viewport.X, Y: viewport.Y + viewport.Height - extent, Width: viewport.Width, Height: extent}
		gap = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: 1}
	}
	panel.rect = bounds
	// The page Drawer covers the window less its inset, so its scrim and dismiss
	// target stop at the visible workspace, as the old drawer's viewport did.
	inset := gfx.Insets{
		Top: viewport.Y, Left: viewport.X,
		Right:  size.Width - (viewport.X + viewport.Width),
		Bottom: size.Height - (viewport.Y + viewport.Height),
	}
	panel.drawerOpen = true
	drawerSize := bounds.Width
	if side == ui.DrawerBottom {
		drawerSize = bounds.Height
	}
	spec := ui.DrawerSpec{Side: side, Size: drawerSize, Inset: inset, NonModal: true}
	if ui.Drawer(&panel.drawerOpen, "", spec, func() {
		state.declareAIPanelBody()
		state.declareDockDivider(sidePanelAssistant, state.messages.AIPanel.ResizePanel, gap, gfx.Point{X: bounds.X, Y: bounds.Y}, false)
	}, nil) {
		state.after(state.closeAIPanel)
	}
}

// paintAIPanel paints what the declared panel needs outside the page: the
// file-drop hint. The drawer keeps it inside its own layer, where the page's
// over hook painted it; the docked and section panels paint it at the page's
// layer, after it, as the panel always has.
func (state *State) paintAIPanel(canvas *gfx.Canvas, size gfx.Size) {
	panel := &state.ai.panel
	if !state.aiPanelVisible() || !panel.declared {
		return
	}
	// Apply the intra-message offset after the page has recorded the List's
	// row scroll. Changing it in DrawOver lets a pending ListStart undo it.
	if panel.find.reveal && panel.messageScroll != nil {
		panel.revealAIFind(canvas, panel.body.messageContent.Rect())
	}
	if panel.resizeAnchor > 0 && panel.messageScroll != nil && !panel.history {
		anchor := panel.resizeAnchor - 1
		first, last := panel.messageList.Visible()
		if anchor >= first && anchor <= last {
			target := panel.messageList.RowOffset(anchor) + panel.resizeAnchorFrac*panel.messageList.RowHeightAt(anchor)
			panel.messageScroll.ScrollTo(max(target, 0))
			panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
			canvas.RequestFrame()
		}
	}
	switch panel.mode {
	case aiPanelDrawer:
		// Preserve the search field when narrowing turns the dock into a drawer.
		switch {
		case panel.history:
			canvas.RequestFocus(hitAIHistorySearch)
		case panel.find.open:
			canvas.RequestFocus(hitAIFindField)
		default:
			canvas.RequestFocus(hitAIInput)
		}
	case aiPanelDocked:
		state.paintPanelOuterEdge(canvas, sidePanelAssistant, state.ai.panel.rect)
		state.paintAIDrop(canvas)
	default:
		state.paintAIDrop(canvas)
	}
}

// aiMenuOpen reports whether one of the chip menus is showing. A menu whose
// models or levels are gone paints nothing, so it is not open then either.
func (state *State) aiMenuOpen() bool {
	panel := &state.ai.panel
	if panel.addMenu {
		return true
	}
	if panel.autoMenu {
		return true
	}
	if panel.modelMenu {
		if _, has := state.aiModelText(); has {
			return true
		}
	}
	return false
}

// Only a menu shown in this window owns its pointer and keys. A chip
// menu requested with no models or levels paints no popup.
func (state *State) aiMenuShown() bool {
	if state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput {
		return false
	}
	if state.ai.panel.selectionMenu || state.ai.panel.contextMenu.open {
		return !state.modalBlocksPanel()
	}
	return state.aiMenuOpen() && state.ai.panel.menusShown
}

// aiMenuWidth is the assistant chip menu's width: what its words need plus room
// for the mark and the padding, between 140 and 320 pixels.
func aiMenuWidth(text float32) float32 { return min(max(text+56, 140), 320) }

// aiMenuContextWidth is the least width a menu with description rows may have:
// the same 144 a context menu keeps, which the approval and reasoning menus were
// before they became page menus.
const aiMenuContextWidth = float32(144)

// paintAIPanelContent paints the parts the declaration left for the last pass,
// once the page has laid the body out: the bottom's
// field and buttons. The lists paint their own rows; their chrome is painted
// over them (paintAIMessageChrome, paintAIHistoryChrome).
func (state *State) paintAIPanelContent(d *ui.DrawContext) {
	canvas, panel := d.Canvas, &state.ai.panel
	// Keep the list slot's rectangle even when it is the empty state, which
	// declares no List: the wheel and the scrollbar read it between paints.
	panel.list = panel.body.list.Rect()
	panel.listing = panel.history
	// A row that is gone takes the selection that pointed into it, whether the
	// list paints rows at all: the empty state has no Draw to do it later.
	panel.textSelect.Clamp(state.aiTextSurfaces(), state.aiTextLength)
	if !panel.focusTarget.IsZero() {
		target := panel.focusTarget
		panel.focusTarget = gfx.ID{}
		if canvas != nil {
			canvas.RequestFocusOnce(target)
		}
	}
	state.paintAIBottom(canvas, &panel.body)
	if panel.focusInput {
		canvas.RequestFocusOnce(hitAIInput)
		panel.focusInput = false
	}
}

// paintAIPanelOver paints the hand-painted controls and then the chrome that
// must sit over them. Both belong on the page's DrawOver, after its children:
// the pinned question is declared inside a card whose own background is a
// child, so a control painted from Draw is under that background — only its
// label survives, and the button reads as bare text on the card.
func (state *State) paintAIPanelOver(d *ui.DrawContext) {
	state.paintAIPanelContent(d)
	state.paintAIPanelChrome(d)
}

// paintAIPanelChrome paints what must come over the body's controls: the
// composer's resize grip, and, for the drawer, the file-drop hint, which
// belongs on the drawer's layer rather than the page's.
func (state *State) paintAIPanelChrome(d *ui.DrawContext) {
	canvas, panel := d.Canvas, &state.ai.panel
	if box := panel.composer; box.Width > 0 {
		// The box's top edge is what is dragged to make it taller.
		canvas.HitWithOptions(hitAIComposerGrip, gfx.Rect{X: box.X + 8, Y: box.Y - 3, Width: max(box.Width-16, 0), Height: 7}, state.messages.AIPanel.ResizeComposer,
			gfx.HitOptions{Role: gfx.RoleSlider, Cursor: gfx.PointerCursorResizeVertical, SkipFocus: true})
	}
	if panel.mode == aiPanelDrawer {
		state.paintAIDrop(canvas)
	}
}

const (
	aiSetupMinWidth = float32(110)
	aiSetupPadX     = float32(12)
	aiSetupPadY     = float32(10)
	aiSetupGap      = float32(12)
	aiSetupLineGap  = float32(8)
	aiSetupMargin   = float32(8)
)

func aiSetupSummaryBasis() float32 { return 10 * aiSizes.small }

// When the selected provider changes during an approval, the card and
// question can coexist. Reserve the card's wrapped height before dividing
// the remaining space between the question and composer. Only this case
// needs a measurement before layout. The button itself always sizes to fit.
func (s *aiPanelPageScratch) setupReservation(width float32) float32 {
	canvas := ui.Canvas()
	action := components.BeginButton(canvas, *ui.PageTheme(), gfx.ID{}, gfx.Rect{}).Small().SizeToFit(s.setupLabel)
	room := width - 2*(aiPad+aiSetupPadX+1) // border
	alongside := room - max(aiSetupMinWidth, action.BoundsWidth()) - aiSetupGap
	stacked := alongside < aiSetupSummaryBasis()
	if !stacked {
		room = alongside
	}
	var scratch [8]string
	lines := canvas.WrapLines(scratch[:0], s.setupSummary, aiSizes.small, gfx.WeightRegular, max(1, room), aiMaxLines)
	text := float32(len(lines)) * aiSizes.smallLine
	height := max(text, aiButtonHeight)
	if stacked {
		height = text + aiSetupLineGap + aiButtonHeight
	}
	return height + 2*(aiSetupPadY+1) + aiSetupMargin
}

// declareAIPanelBody declares the panel's chrome in the container the workbench
// page gave it: the title row, the setup card, the divider and the message list,
// with the bottom under them. The icon buttons and the list content are painted
// into the slots once the page is laid out. The title row's controls read their
// click here, in the page's declaration.
func (state *State) declareAIPanelBody() {
	ai, panel := &state.ai, &state.ai.panel
	m := state.messages.AIPanel
	pal := state.pal
	width := panel.rect.Width - 2*aiPad
	s := &panel.pageScratch
	_, hasModel := state.aiModelText()
	s.setupLabel, s.setupSummary = m.SetupModel, m.SetupSummary
	s.showSetup = !hasModel || ai.needLogin != ""
	if ai.needLogin != "" {
		s.setupLabel, s.setupSummary = state.messages.AISettings.CLIAuthLogin, state.messages.AISettings.CLIAuthSignedOut
	}
	if canvas := ui.Canvas(); canvas != nil {
		s.boxHeight = state.aiPrepareBottom(canvas, width)
	}
	if panel.composerDraw == nil {
		panel.composerDraw = state.paintAIComposerTextarea
	}
	if panel.messageRow == nil {
		panel.messageRow = state.declareAIMessageRow
		panel.historyRow = state.declareAIHistoryRow
		panel.messageChrome = state.paintAIMessageChrome
		panel.historyChrome = state.paintAIHistoryChrome
	}

	detached := state.sidePanelDetached(sidePanelAssistant)
	if !detached {
		panel.body = aiBody{}
	} else {
		// Preserve newChat / history boxes declared inside the unified detached titlebar.
		newChat, history := panel.body.newChat, panel.body.history
		panel.body = aiBody{newChat: newChat, history: history}
	}
	ui.Column().Fill().DrawOver(panel.overDraw).Children(func() {
		// The title row: shown only when docked in the main window. Detached AI
		// windows hoist the title and New/History controls into the single window titlebar.
		if !detached {
			ui.Row().Height(aiTitleRow).PadX(aiPad).Gap(4).Items(ui.Center).Children(func() {
				ui.Icon(lucideIcons[iconBot]).Color(pal.accent).MarginSides(0, 4, 0, 0)
				ui.Text(m.Title).FontSize(metrics.FontSizeM).Bold().Color(pal.text).LineHeight(22).Grow(1)
				state.declareAIFindButton(barToolSize)
				panel.body.newChat = state.declareIconButton(hitAINew, iconPlus, m.NewConversation, false, iconButtonQuiet).Size(barToolSize, barToolSize)
				panel.body.history = state.declareIconButton(hitAIHistory, iconHistory, m.HistoryTitle, false, historyStyle(panel.history)).Size(barToolSize, barToolSize)
				panel.body.close = state.declareIconButton(hitAIClose, iconClose, m.Close, false, iconButtonQuiet).Size(barToolSize, barToolSize)
			})
		}
		// The way to get a model; once there is one, the message box names it.
		if s.showSetup {
			topMargin := float32(0)
			if detached {
				topMargin = 8
			}
			// Keep a readable measure for the summary. When both no longer fit,
			// the action takes its own line at the trailing edge.
			ui.Flow().MarginSides(topMargin, aiPad, aiSetupMargin, aiPad).PadX(aiSetupPadX).PadY(aiSetupPadY).
				Gap(aiSetupGap).LineGap(aiSetupLineGap).Items(ui.Center).Justify(ui.End).
				Background(pal.surface).Border(1, pal.line).Radius(radius.control).Children(func() {
				ui.Wrap(s.setupSummary).FontSize(aiSizes.small).Weight(gfx.WeightRegular).Color(pal.muted).LineHeight(aiSizes.smallLine).Basis(aiSetupSummaryBasis()).Grow(1)
				ui.Button(s.setupLabel).Small().Hit(hitAISetup, s.setupLabel).MinWidth(aiSetupMinWidth).Height(aiButtonHeight).Shrink(0)
			})
		}
		if !detached || s.showSetup {
			ui.Divider().Background(pal.line)
		}
		// With nothing to show, the list's room is the page's own empty state;
		// the history and the conversation are page Lists, so their rows, their
		// wheel and their keys belong to the page.
		if panel.history || len(state.ai.items) > 0 {
			panel.body.list = ui.Column().Grow(1).Shrink(1).Children(func() {
				if panel.history {
					state.declareAIHistory()
				} else {
					state.declareAIMessages()
				}
			})
		} else {
			panel.navLane, panel.navFullRows = 0, nil
			panel.body.list = state.declareAIEmpty()
			if len(ai.approvals) > 0 {
				panel.body.list.Shrink(1)
			}
		}
		state.routeBanner()
		state.declareAIBottom(&panel.body, s.boxHeight)
	})
	state.declareAIMenu()
	// The title row's controls are painted by hand into their slots; the page
	// reads their click while it declares them, so an event-pass paint delivers
	// it there rather than through the window's central dispatcher. The action
	// runs after the paint, as the central dispatcher did.
	if canvas := ui.Canvas(); canvas != nil && !state.modalBlocksPanel() {
		switch {
		case canvas.Clicked(hitAIClose):
			state.after(state.closeAIPanel)
		case canvas.Clicked(hitAIFind):
			state.after(state.openAISearch)
		case canvas.Clicked(hitAIFindClose):
			state.after(state.closeAIFind)
		case canvas.Clicked(hitAIFindNext):
			state.after(func() { state.stepAIFind(1) })
		case canvas.Clicked(hitAIFindPrevious):
			state.after(func() { state.stepAIFind(-1) })
		case canvas.Clicked(hitAIHistory):
			state.after(state.toggleAIHistory)
		case canvas.Clicked(hitAINew):
			state.after(state.aiNewConversation)
		}
	}
}

// aiModelText is the line naming the model that answers, and whether there is one.
func (state *State) aiModelText() (string, bool) {
	ai, panel := &state.ai, &state.ai.panel
	if ai.modelName == "" {
		return "", false
	}
	for index := range ai.providers {
		provider := &ai.providers[index]
		if provider.ID != ai.modelProvider || !provider.Enabled {
			continue
		}
		if store.IsCLIKind(provider.Kind) {
			model := state.aiCurrentModel()
			if model == nil {
				model = &store.Model{Name: ai.modelName}
			}
			return provider.Name + " · " + state.aiModelLabel(true, *model), true
		}
		if panel.modelName != provider.Name || panel.modelID != ai.modelName {
			panel.modelName, panel.modelID = provider.Name, ai.modelName
			panel.modelText = provider.Name + " · " + ai.modelName
		}
		return panel.modelText, true
	}
	return "", false
}

func historyStyle(open bool) iconButtonStyle {
	if open {
		return iconButtonActive
	}
	return iconButtonQuiet
}

// aiCompactHeight is the panel height under which the empty state shrinks to its
// title.
const aiCompactHeight = float32(480)

// declareAIEmpty declares the panel before the first question: a third of the
// free room above the icon, the title, the hint and the examples, and two thirds
// below.
func (state *State) declareAIEmpty() ui.Box {
	pal := state.pal
	title, hint, texts := state.aiEmptyTexts()
	if state.ai.panel.rect.Height < aiCompactHeight {
		// A short panel, at the bottom, has no room for the icon, the hint and
		// the examples: the title says what the panel is for.
		return ui.Column().Grow(1).FillWidth().Items(ui.Center).Justify(ui.Center).PadX(aiPad).Clip().Children(func() {
			ui.Text(title).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.muted).TextCenter().Ellipsis()
		})
	}
	// A narrow panel or larger type can wrap the examples. Keep the
	// composer in place and let the examples scroll in the space left.
	area := ui.Scroll().Grow(1).Basis(0).FillWidth().PadX(aiPad).Scrollbars()
	state.ai.panel.emptyScroll = area.ScrollState()
	return area.Children(func() {
		ui.Spacer().MinHeight(8)
		ui.Column().Shrink(0).Children(func() {
			ui.Icon(lucideIcons[iconBot]).Size(26, 26).Color(pal.accent).Self(ui.Center)
			ui.Wrap(title).FontSize(aiSizes.title).Bold().Color(pal.text).LineHeight(aiSizes.titleLine).TextCenter().MarginSides(14, 0, 0, 0)
			ui.Wrap(hint).FontSize(aiSizes.small).Weight(gfx.WeightRegular).Color(pal.muted).LineHeight(aiSizes.smallLine).TextCenter().MarginSides(8, 12, 0, 12)
			ui.Column().Gap(6).MarginSides(16, 0, 6, 0).Children(func() {
				for index, example := range texts {
					state.declareAIExample(index, example)
				}
			})
		})
		ui.Spacer().Grow(2)
	})
}

// declareAIExample declares one prompt of the empty panel as a row a click
// fills in.
func (state *State) declareAIExample(index int, example string) {
	pal, id := state.pal, hitAIExamples.At(index)
	background := pal.surface
	if canvas := ui.Canvas(); canvas != nil {
		switch {
		case canvas.Pressed() == id:
			background = pal.surfaceHot
		case canvas.Hovered() == id:
			background = pal.surfaceSoft
		}
	}
	ui.Row().MinHeight(36).PadSides(6, 10, 6, 12).Gap(8).Items(ui.Center).Background(background).Radius(radius.control).
		HitWith(id, example, gfx.HitOptions{Role: gfx.RoleButton}).Children(func() {
		ui.Wrap(example).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiSizes.smallLine).Grow(1)
		ui.Icon(lucideIcons[iconChevronRight]).Size(14, 14).Color(pal.muted).Shrink(0)
	})
}

// aiEmptyTexts are the words of the empty panel: about the terminal when there
// is one to look at, and about getting one when there is not.
func (state *State) aiEmptyTexts() (title, hint string, examples [aiExamples]string) {
	m := state.messages.AIPanel
	if _, err := state.aiTargetSession(); err != nil {
		return m.IdleTitle, m.IdleHint, [aiExamples]string{m.IdleExample1, m.IdleExample2, m.IdleExample3}
	}
	return m.EmptyTitle, m.EmptyHint, [aiExamples]string{m.Example1, m.Example2, m.Example3}
}

// declareAIHistory keeps the search field outside the scrolling list.
func (state *State) declareAIHistory() {
	ai, panel, pal := &state.ai, &state.ai.panel, state.pal
	m := state.messages.AIPanel
	state.declareAIHistorySearch()
	if len(ai.conversations) == 0 {
		panel.maxTop = 0
		ui.Column().Grow(1).PadSides(24, aiPad, 0, aiPad).Children(func() {
			label := m.HistoryEmpty
			if panel.historySearch.cancel != nil {
				label = state.messages.Tools.FilesSearchSearching
			} else if panel.historySearch.query != "" {
				label = state.messages.TerminalFindNoMatches
			}
			ui.Text(label).FontSize(aiSizes.small).Color(pal.muted).LineHeight(22).TextCenter()
		})
		return
	}
	list := ui.List(&panel.historyList, len(ai.conversations), panel.historyRow).
		Fill().Label(m.HistoryTitle)
	list.DrawOver(panel.historyChrome)
	panel.historyScroll = list.ScrollState()
}

// declareAIHistoryRow declares one saved conversation as a List row. The row's
// own identity is the List's; the row actions stay the panel's
// because one action dispatcher answers them.
func (state *State) declareAIHistoryRow(row ui.ListRow) {
	ai, panel, pal := &state.ai, &state.ai.panel, state.pal
	m := state.messages.AIPanel
	index := row.Index
	conversation := &ai.conversations[index]
	openID, deleteID := hitAIHistoryOpen.At(index), hitAIHistoryDelete.At(index)
	renameID, exportID := hitAIHistoryRename.At(index), hitAIHistoryExport.At(index)
	var background gfx.Color
	if canvas := ui.Canvas(); canvas != nil {
		switch {
		case canvas.Pressed() == openID:
			background = pal.surfaceHot
		case canvas.Hovered() == openID || canvas.Hovered() == deleteID || canvas.Hovered() == renameID || canvas.Hovered() == exportID:
			background = pal.surfaceSoft
		case conversation.live == ai.selected || conversation.id() != 0 && conversation.id() == ai.conv:
			background = pal.accentSoft
		}
	}
	row.Element.PadSides(0, 6, 2, 6).Children(func() {
		ui.Row().Fill().PadSides(0, 4, 0, 10).Gap(10).Items(ui.Center).Background(background).Radius(radius.control).
			HitWith(openID, conversation.Title, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.HistoryOpen}).Children(func() {
			ui.Column().Grow(1).Children(func() {
				ui.Text(conversation.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20).Ellipsis()
				if c := conversation.live; c.busy() {
					label, _ := state.aiRunLabel(c, c.runStats())
					ui.Text(label).FontSize(metrics.FontSizeS).Color(pal.accent).LineHeight(16).Ellipsis()
				} else if index < len(panel.historyDates) {
					ui.Text(panel.historyDates[index]).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(16)
				}
			})
			state.declareIconButton(renameID, iconPencil, m.HistoryRename, conversation.id() == 0, iconButtonQuiet).Size(aiButton, aiButton)
			state.declareIconButton(exportID, iconFileDown, m.HistoryExport, conversation.id() == 0, iconButtonQuiet).Size(aiButton, aiButton)
			state.declareIconButton(deleteID, iconTrash, m.HistoryDelete, conversation.live.busy(), iconButtonQuiet).Size(aiButton, aiButton)
		})
	})
}

// paintAIHistoryChrome paints the List's custom scrollbar and the icon buttons
// of its visible rows, once the page has laid them out.
func (state *State) paintAIHistoryChrome(d *ui.DrawContext) {
	canvas, panel := d.Canvas, &state.ai.panel
	m := state.messages.AIPanel
	panel.list, panel.listing = d.Rect, true
	panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	scroll := panel.historyScroll
	if scroll == nil {
		return
	}
	panel.maxTop, panel.historyTop = scroll.Max(), scroll.Offset
	scroller := components.BeginMessageScroller(canvas, state.aiScrollbarTheme(), d.Rect, scroll.Content, scroll.Offset).
		Scrollbar(hitAIHistoryBar, m.HistoryScrollbarLabel, state.aiScrollbarValue(true, scroll.Offset, scroll.Max()))
	panel.scrollbar.geometry = scroller.EndContent()
	state.dragAIScrollbar(canvas, scroll, hitAIHistoryBar, panel.scrollbar.geometry, true)
}

// intersectRect is the part of a that lies inside b.
func intersectRect(a, b gfx.Rect) gfx.Rect {
	left, top := max(a.X, b.X), max(a.Y, b.Y)
	right, bottom := min(a.X+a.Width, b.X+b.Width), min(a.Y+a.Height, b.Y+b.Height)
	if right <= left || bottom <= top {
		return gfx.Rect{}
	}
	return gfx.Rect{X: left, Y: top, Width: right - left, Height: bottom - top}
}

// aiPaintedRow is what one conversation row left for the paint that follows its
// layout: the slots whose content is drawn rather than declared, and the copy
// buttons the Markdown view placed.
type aiPaintedRow struct {
	index       int
	view        *aiRowView
	body        ui.Box
	plain       [aiTextPartCount]ui.Box
	plainSet    [aiTextPartCount]bool
	copiesStart int
	copiesLen   int
}

// aiPaintedHistoryRow is the rename and delete slots of one history row.
type aiPaintedHistoryRow struct {
	rename, remove ui.Box
}

// declareAIMessages declares the conversation as a page List: Viva measures each
// row as it is declared, estimates the ones below the fold, and keeps only the
// rows it can show. The panel still owns what a row cannot declare: the status
// line at the end, the run following its newest row, and where the reader is
// after the history replaced the conversation.
func (state *State) declareAIMessages() {
	ai, panel := &state.ai, &state.ai.panel
	m := state.messages.AIPanel
	prevRowWidth := panel.rowWidth
	lane := panel.navLane
	panel.rowWidth = max(panel.rect.Width-2*aiPad-lane, 0)
	panel.statusLabel = ""
	if canvas := ui.Canvas(); canvas != nil {
		panel.cell, panel.cellHeight = canvas.MonoCellSize(aiSizes.mono, state.terminalFontFace)
		status, usage := state.aiRunStatusText()
		if status != "" {
			panel.statusLines = canvas.WrapLines(panel.statusLines[:0], status, aiSizes.small, gfx.WeightRegular, max(panel.rowWidth-20, 1), 4)
			panel.usageLines = panel.usageLines[:0]
			if usage != "" {
				panel.usageLines = canvas.WrapLines(panel.usageLines, usage, aiSizes.small, gfx.WeightRegular, max(panel.rowWidth-20, 1), 8)
			}
			panel.statusLabel = status
			if usage != "" {
				panel.statusLabel += "\n" + usage
			}
		} else {
			panel.statusLines, panel.usageLines = panel.statusLines[:0], panel.usageLines[:0]
		}
	}
	for len(panel.rows) < len(ai.items) {
		panel.rows = append(panel.rows, aiRowView{})
	}
	panel.rows = panel.rows[:len(ai.items)]
	state.aiSettleThoughts()
	panel.paintedRows = panel.paintedRows[:0]
	panel.copySlots = panel.copySlots[:0]
	panel.rowSlots = panel.rowSlots[:0]
	count := len(ai.items)
	if panel.statusLabel != "" {
		count++
	}
	if widthDelta := panel.rowWidth - prevRowWidth; prevRowWidth > 0 && panel.rowWidth > 0 && (widthDelta > 0.5 || widthDelta < -0.5) && count > 0 {
		// Stale row heights measured at the previous width skew the list's total
		// height and anchor calculations; clear them while preserving the reader's
		// place (the live end when following, or the visible row and intra-row
		// progress when scrolled up).
		if panel.scrollToEnd || (panel.messageList.AtEnd() && !panel.followSuppressed) {
			panel.messageList = ui.ListState{}
			panel.messageList.ScrollToEnd()
			panel.scrollToEnd = true
			panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
		} else if !panel.restoreMessage {
			anchor, frac := -1, float32(0)
			if panel.resizeAnchor > 0 && panel.resizeAnchor-1 < count {
				anchor, frac = panel.resizeAnchor-1, panel.resizeAnchorFrac
			} else {
				first, last := panel.messageList.Visible()
				if first <= last {
					// The last visible range can still describe an older offset.
					// Find the anchor in the full list's measured/estimated offsets.
					anchor = min(sort.Search(count, func(i int) bool {
						return panel.messageList.RowOffset(i+1) > panel.messageOffset+0.5
					}), count-1)
					rowTop := panel.messageList.RowOffset(anchor)
					rowHeight := panel.messageList.RowHeightAt(anchor)
					if into := panel.messageOffset - rowTop; into > 0 && rowHeight > 0 {
						frac = min(into/rowHeight, 1)
					}
				}
			}
			panel.messageList = ui.ListState{}
			if anchor >= 0 && anchor < count {
				panel.messageList.ScrollTo(anchor, ui.ListStart)
				if frac > 0 {
					panel.resizeAnchor, panel.resizeAnchorFrac = anchor+1, frac
				} else {
					panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
				}
			} else {
				panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
			}
		}
	}
	if panel.find.open {
		if canvas := ui.Canvas(); canvas != nil && prevRowWidth != panel.rowWidth && panel.find.query != nil && canvas.Focused() == hitAIFindField {
			panel.find.reveal = true
		}
		state.declareAIFind()
	}
	ui.Row().Fill().DrawOver(panel.messageChrome).Children(func() {
		panel.messageList.Passive = true
		list := ui.List(&panel.messageList, count, panel.messageRow).Grow(1).MinWidth(0).FillHeight()
		scroll := list.ScrollState()
		cursor := gfx.PointerCursorDefault
		switch {
		case scroll.ContentDragging():
			cursor = gfx.PointerCursorGrabbing
		case scroll.Max() > 0:
			cursor = gfx.PointerCursorGrab
		}
		list.HitWith(hitAIMessageViewport, m.ListLabel, gfx.HitOptions{Role: gfx.RoleGroup, Cursor: cursor}).
			Focus(ui.Look{}.Ring(metrics.FocusRing(), state.pal.focus))
		panel.body.messageContent = list
		switch {
		case panel.scrollToEnd:
			scroll.ScrollToEnd()
			list.Follow(true)
			panel.scrollToEnd, panel.followSuppressed, panel.restoreMessage = false, false, false
			panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
		case panel.restoreMessage:
			// The history replaced the conversation and the List lost its state; put
			// the reader back where they were and hold the follow off until they
			// reach the end themselves.
			list.Follow(false)
			scroll.ScrollTo(panel.restoreOffset)
			panel.restoreMessage, panel.followSuppressed = false, true
			panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
		case panel.followSuppressed || scroll.Dragging():
			list.Follow(false)
		default:
			list.Follow(true)
		}
		if lane > 0 {
			panel.body.navigation = ui.Slot().Width(lane).Shrink(0).FillHeight()
		}
		panel.messageScroll = scroll
	})
}

func (state *State) aiMessageRowLabels(index int, item *aiItem) (string, bool) {
	m := state.messages.AIPanel
	title := ""
	switch item.kind {
	case aiReasoning:
		title = m.Thinking
	case aiTool:
		title = aiToolTitle(m, item.call.Name)
	}
	lastAnswer := index == len(state.ai.items)-1 && item.kind == aiAssistant
	return title, lastAnswer
}

// aiSettleThoughts opens the thought the model is writing and folds the ones it
// has moved on from, unless the user opened or closed them. It runs for every
// row before the list, so the list, the navigation lane and Select All all see
// the same state. Two thoughts keep their state, and keep it from then on, as
// though the user had chosen it: one the list laid out last time but did not
// show, since the list keeps the height it measured for a row until it shows it
// again and folding it there would make the messages jump when it comes back;
// and one the user is selecting text in, which folding would take away.
func (state *State) aiSettleThoughts() {
	ai, panel := &state.ai, &state.ai.panel
	first, last := panel.messageList.Visible()
	for index := range panel.rows {
		item, view := &ai.items[index], &panel.rows[index]
		if item.kind != aiReasoning {
			continue
		}
		want := state.aiThinking(index)
		if view.kind != aiReasoning || !view.valid {
			view.expanded, view.touched = want, false
			continue
		}
		if view.touched || want == view.expanded {
			continue
		}
		hidden := first <= last && (index < first || index > last)
		if hidden || panel.selectsIn(index) {
			view.touched = true
			continue
		}
		view.expanded = want
	}
}

// selectsIn reports whether an end of the text selection, or of one being
// dragged, lies in the row.
func (panel *aiPanel) selectsIn(row int) bool {
	if panel.textSelect.Empty() && !panel.textSelect.Dragging() {
		return false
	}
	for _, point := range [2]ui.TextPoint{panel.textSelect.Anchor, panel.textSelect.Focus} {
		if pointRow, _ := aiTextSurfaceRow(point.Surface); pointRow == row {
			return true
		}
	}
	return false
}

// ensureAIMessageRow reports whether a row's selectable text or layout was rebuilt.
func (state *State) ensureAIMessageRow(index int) bool {
	ai, panel := &state.ai, &state.ai.panel
	item, view := &ai.items[index], &panel.rows[index]
	title, lastAnswer := state.aiMessageRowLabels(index, item)
	if !view.current(item, panel.rowWidth, panel.cell, title) || view.actions != lastAnswer {
		ends := panel.selectionEnds(index)
		state.aiBuild(ui.Canvas(), view, item, panel.rowWidth, panel.cell, panel.cellHeight, title)
		view.actions = lastAnswer
		if lastAnswer {
			view.height += aiAnswerAction
		}
		panel.keepSelectionEnds(index, ends)
		return true
	}
	return false
}

// declareAIMessageRow declares one message into the room the List gave it. Its
// height is measured by the page from what it declares; only the Markdown body
// keeps the height its own layout measured, because it is painted into a slot.
func (state *State) declareAIMessageRow(row ui.ListRow) {
	if row.Index >= len(state.ai.items) {
		state.declareAIRunStatusRow(row)
		return
	}
	panel := &state.ai.panel
	index := row.Index
	state.ensureAIMessageRow(index)
	item, view := &state.ai.items[index], &panel.rows[index]
	topGap := float32(0)
	if index == 0 {
		topGap = aiGap
	}
	root := row.Element.PadSides(topGap, aiPad, aiGap, aiPad)
	start := len(panel.copySlots)
	body := state.declareAIRow(root, aiRowFrame{}, index, view, item)
	painted := aiPaintedRow{index: index, view: view, body: body,
		copiesStart: start, copiesLen: len(panel.copySlots) - start}
	for part := range aiTextPartCount {
		if view.textSlotSet[part] {
			painted.plain[part], painted.plainSet[part] = view.textSlots[part], true
		}
	}
	panel.paintedRows = append(panel.paintedRows, painted)
	panel.rowSlots = append(panel.rowSlots, row.Element)
}

// declareAIRunStatusRow declares the run's status after the last message, as the
// conversation's last row so it scrolls with it.
func (state *State) declareAIRunStatusRow(row ui.ListRow) {
	panel, pal := &state.ai.panel, state.pal
	topGap := float32(0)
	if row.Index == 0 {
		topGap = aiGap
	}
	f := aiRowFrame{}
	row.Element.PadSides(topGap, aiPad, aiGap, aiPad).Children(func() {
		ui.Column().Fill().Gap(4).HitWith(hitAIRunStatus, panel.statusLabel, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true}).Children(func() {
			ui.Row().Gap(8).Children(func() {
				state.declareAIRunStatusMark()
				ui.Column().Grow(1).Children(func() {
					aiTextLines(f, panel.statusLines, aiSizes.small, aiSizes.smallLine, pal.muted)
				})
			})
			if len(panel.usageLines) > 0 {
				ui.Column().Children(func() {
					aiTextLines(f, panel.usageLines, aiSizes.small, aiSizes.smallLine, pal.muted)
				})
			}
		})
	})
}

// declareAIRunStatusMark declares the run's mark before its status: a spinner
// while it runs, else the completed or failed icon.
func (state *State) declareAIRunStatusMark() {
	if state.aiRunActive() {
		ui.Spinner().Size(12, 12).Shrink(0).MarginSides(2, 0, 0, 0)
		return
	}
	icon := iconCircleCheck
	if state.ai.lastRun != nil && state.ai.lastRun.phase != aiRunCompleted {
		icon = iconBot
	}
	ui.Icon(lucideIcons[icon]).Size(12, 12).Color(state.pal.muted).Shrink(0).MarginSides(2, 0, 0, 0)
}

// paintAIMessageChrome paints what the conversation's List cannot: the
// plain-text selections over its rows and the Markdown bodies in their slots.
func (state *State) paintAIMessageChrome(d *ui.DrawContext) {
	canvas, panel, ai := d.Canvas, &state.ai.panel, &state.ai

	panel.list, panel.listing = d.Rect, false
	scroll := panel.messageScroll
	if scroll != nil {
		panel.maxScroll = scroll.Max()
		panel.messageOffset = scroll.Offset
		if scroll.AtEnd() {
			panel.followSuppressed = false
		}
	}
	// Code buttons and links are numbered in view order. A new page can
	// reuse a focused ID for different code or a different run of links.
	firstLinkRow := panel.linkTable[0].row
	copyIndex, onCopy := canvas.Focused().In(hitAICopies)
	var focusedCode string
	if onCopy {
		focusedCode = panel.copyTargets[copyIndex]
	}
	panel.textFirst, panel.textLast = panel.messageList.Visible()
	if len(ai.items) == 0 || panel.textFirst > len(ai.items)-1 {
		panel.textFirst, panel.textLast = -1, -1
	} else {
		panel.textLast = min(panel.textLast, len(ai.items)-1)
	}
	for index := range panel.paintedRows {
		painted := &panel.paintedRows[index]
		for part := range aiTextPartCount {
			if painted.plainSet[part] {
				painted.view.plain[part].canvas = canvas
				painted.view.plain[part].rect = painted.plain[part].Rect()
			}
		}
	}
	// This DrawOver hook belongs to the full message-and-navigation wrapper,
	// not to the List. Restore the List clip for hand-painted bodies and hits;
	// a tall answer scrolled under the title must not intercept its buttons.
	content := panel.body.messageContent.Rect()
	canvas.Clip(content)
	if _, finding := panel.find.active(); finding || !panel.textSelect.Empty() {
		for index := range panel.paintedRows {
			painted := &panel.paintedRows[index]
			for part := range aiTextPartCount {
				if !painted.plainSet[part] {
					continue
				}
				surface := aiTextSurface(painted.index, part)
				if match := panel.find.highlight(surface); match.Anchor != match.Focus {
					painted.view.plain[part].paintSelection(canvas, match, withAlpha(state.pal.warning, 0.42))
				}
				if selected := panel.textSelect.In(surface); selected.Anchor != selected.Focus {
					painted.view.plain[part].paintSelection(canvas, selected, withAlpha(state.pal.text, 0.25))
				}
			}
		}
	}
	hoveredUser := -1
	for index := range panel.paintedRows {
		painted := &panel.paintedRows[index]
		switch {
		case painted.view.kind == aiAssistant:
			copies := panel.copySlots[painted.copiesStart : painted.copiesStart+painted.copiesLen]
			state.paintAIAssistant(canvas, painted.body.Rect(), content, painted.view, painted.index, copies)
		case painted.view.kind == aiUser:
			if state.paintAIUserActions(canvas, painted.body.Rect(), content, painted.view, painted.index) {
				hoveredUser = painted.index
			}
		}
	}
	panel.userHover = hoveredUser
	canvas.Unclip()
	if scroll != nil {
		m := state.messages.AIPanel
		scroller := components.BeginMessageScroller(canvas, state.aiScrollbarTheme(), d.Rect, scroll.Content, scroll.Offset).
			Scrollbar(hitAIMessageBar, m.ScrollbarLabel, state.aiScrollbarValue(false, scroll.Offset, scroll.Max())).
			Buttons(gfx.ID{}, "", hitAIToEnd, m.ScrollToEnd)
		panel.scrollbar.geometry = scroller.EndContent()
		state.dragAIScrollbar(canvas, scroll, hitAIMessageBar, panel.scrollbar.geometry, false)
		if scroll.Max() > 0 {
			reused := onCopy && panel.copyTargets[copyIndex] != focusedCode ||
				canvas.Focused().Scope() == hitAILinks && panel.linkTable[0].row != firstLinkRow
			state.keepAIMessageFocus(canvas, reused)
		}
		state.paintAIMessageNavigation(canvas, d.Rect, panel.scrollbar.geometry)
		// Only the unreserved width can decide whether a lane is needed. The
		// visible list may wrap more with the lane and is not a valid probe.
		state.updateAIMessageNavigationLane(canvas, d.Rect)
	} else {
		panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
		panel.navHovering, panel.navKeyboardSet = false, false
		panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
		panel.navTouchIndex, panel.navTouchSet = -1, false
	}
}

// aiMessageScrollFocus reports whether the focused hit belongs to the transcript.
func aiMessageScrollFocus(id gfx.ID) bool {
	switch id.Scope() {
	case hitAICopies, hitAILinks, hitAIEdit, hitAIRows, hitAIToolCommandCopy, hitAIToolOutputCopy:
		return true
	default:
		_, _, onText := aiTextTarget(id)
		return onText || id == hitAIMessageViewport || id == hitAICopyAnswer || id == hitAIRunStatus
	}
}

// A focused message or its controls can scroll out of the list. Give another
// visible text block the scroll and copy keys, or focus the stable viewport.
func (state *State) keepAIMessageFocus(canvas *gfx.Canvas, reused bool) {
	focused := canvas.Focused()
	if focused == hitAIMessageViewport || !aiMessageScrollFocus(focused) {
		return
	}
	if state.modalBlocksPanel() || state.aiMenuShown() || !canvas.FocusOnce().IsZero() || canvas.FocusRelease() == focused {
		return
	}
	if _, ok := canvas.HitBounds(focused); ok && !reused {
		return
	}
	hits := canvas.Hits()
	for i := len(hits) - 1; i >= 0; i-- {
		hit := &hits[i]
		if _, _, onText := aiTextTarget(hit.ID); onText && !hit.Offscreen {
			canvas.RequestFocusOnce(hit.ID)
			return
		}
	}
	canvas.RequestFocusOnce(hitAIMessageViewport)
}

// aiThinking reports whether row index is a thought the model is still writing:
// the last row of a conversation that has a request running.
func (state *State) aiThinking(index int) bool {
	ai := &state.ai
	return ai.run != nil && index == len(ai.items)-1 && ai.items[index].kind == aiReasoning
}

// aiRowFrame declares the containers and leaves of one conversation row from the
// page's context. Naming them here keeps the row painters readable and makes a
// row independent of a hand-painted frame.
type aiRowFrame struct{}

func (f aiRowFrame) Column() ui.Box            { return ui.Column() }
func (f aiRowFrame) Icon(icon gfx.Icon) ui.Box { return ui.Icon(icon) }
func (f aiRowFrame) Row() ui.Box               { return ui.Row() }
func (f aiRowFrame) Slot() ui.Box              { return ui.Slot() }
func (f aiRowFrame) Spacer() ui.Box            { return ui.Spacer() }
func (f aiRowFrame) Stack() ui.Box             { return ui.Stack() }
func (f aiRowFrame) Text(value string) ui.Box  { return ui.Text(value) }

// aiTextLines declares wrapped lines of body text, one element each.
func aiTextLines(f aiRowFrame, lines []string, size, lineHeight float32, color gfx.Color) {
	for _, line := range lines {
		f.Text(line).FontSize(size).Weight(gfx.WeightRegular).Color(color).LineHeight(lineHeight)
	}
}

// aiMonoLines declares lines in the terminal's font.
func (state *State) aiMonoLines(f aiRowFrame, lines []string, color gfx.Color) {
	for _, line := range lines {
		f.Text(line).FontSize(aiSizes.mono).MonoFace(state.terminalFontFace).Color(color)
	}
}

// declareAIToolCopy declares a tool box's copy button beside the lines it
// copies: the command the card ran, or the output it got. A button that worked
// shows a check for a moment, as the card's own copy button does.
func (state *State) declareAIToolCopy(scope gfx.Scope, index int, value, hint string) {
	panel := &state.ai.panel
	icon := iconCopy
	if panel.copied == value {
		if left := aiCopiedFor - (state.now() - panel.copiedAt); left > 0 {
			icon = iconCheck
			if canvas := ui.Canvas(); canvas != nil {
				canvas.RequestFrameIn(left)
			}
		}
	}
	state.declareIconButton(scope.At(index), icon, hint, false, iconButtonQuiet).Size(aiCopyButton, aiCopyButton)
}

// declareAIRow declares one message's contents in the row the List gave it. Its
// height is what its parts add up to, which is what aiBuild measured; the List
// measures the declaration itself, so a row that came out otherwise would only
// disagree with the estimate for frames it was not showing. An assistant message
// is painted by its Markdown view; the box returned is the room that view is
// painted in, and the copy buttons of its code blocks are declared over it.
func (state *State) declareAIRow(root ui.Box, f aiRowFrame, index int, view *aiRowView, item *aiItem) ui.Box {
	pal, m := state.pal, state.messages.AIPanel
	var body ui.Box
	view.textSlotSet = [aiTextPartCount]bool{}
	switch item.kind {
	case aiUser:
		// The question sits at the end of its row, as in every chat, and takes
		// only the room its words need (Justify: the List row is a Row). The
		// strip under the bubble reserves the room its hover action paints in,
		// so revealing it changes nothing else.
		root.Justify(ui.End).Children(func() {
			f.Column().MaxWidth(view.width).Children(func() {
				bubble := f.Column().PadSides(aiUserPadY, aiUserPadX, aiUserPadY, aiUserPadX).Background(pal.accentSoft).Radius(radius.popup).Children(func() {
					text := f.Column().Children(func() {
						aiTextLines(f, view.lines, aiSizes.body, aiSizes.bodyLine, pal.text)
					})
					view.textSlots[aiTextPrimary] = text
					view.textSlotSet[aiTextPrimary] = true
					if index < aiMaxRowHits {
						text.HitWith(hitAIAnswerText.At(index), item.text, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
					}
					if len(item.attachments) > 0 {
						// What the question was sent with, under its words.
						f.Row().Height(aiAttachedLine).Gap(5).Items(ui.Center).Children(func() {
							f.Icon(lucideIcons[iconPaperclip]).Size(12, 12).Color(pal.muted).Shrink(0)
							f.Text(view.detail).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Ellipsis().Shrink(1)
						})
					}
				})
				body = bubble
				f.Slot().Height(aiUserAction)
			})
		})
	case aiTargetChange:
		root.Items(ui.Center).Children(func() {
			f.Row().Height(view.height).Fill().Gap(10).Items(ui.Center).Children(func() {
				f.Column().Grow(1).Height(1).Background(pal.line)
				f.Text(view.detail).FontSize(aiSizes.small).Color(pal.faint).LineHeight(aiSizes.smallLine).MaxWidth(max(view.width-48, 0)).Ellipsis()
				f.Column().Grow(1).Height(1).Background(pal.line)
			})
		})
	case aiAssistant:
		root.Children(func() {
			f.Column().Height(view.height).FillWidth().Children(func() {
				f.Stack().Fill().Children(func() {
					body = f.Slot().Fill()
					// Each code block's copy button sits in its top right corner; where the
					// blocks are is the Markdown view's, once it has laid the message out.
					for _, block := range view.md.Codes() {
						area := block.Bounds
						f.Row().Size(area.Width, area.Height).MarginSides(area.Y, 0, 0, area.X).PadSides(3, 4, 0, 0).Children(func() {
							f.Spacer()
							panel := &state.ai.panel
							panel.copySlots = append(panel.copySlots, aiCopySlot{slot: f.Slot().Size(22, 22), code: block.Text})
						})
					}
				})
			})
		})
	case aiReasoning:
		root.Children(func() {
			// The header and the thought stack in a column: the row the List
			// hands out is itself a Row, and without the column the header sits
			// beside the thought instead of above it.
			f.Column().Children(func() {
				header := f.Row().Height(aiReasonHeader).PadX(4).Gap(6).Items(ui.Center).Radius(radius.item).Children(func() {
					icon := iconChevronRight
					if view.expanded {
						icon = iconChevronDown
					}
					if state.aiThinking(index) {
						ui.Spinner().Size(12, 12)
					} else {
						f.Icon(lucideIcons[icon]).Size(12, 12).Color(pal.muted)
					}
					f.Text(view.title).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(18)
				})
				if index < aiMaxRowHits {
					header.Hover(ui.Look{}.Background(pal.surfaceSoft)).HitWith(hitAIRows.At(index), view.title, gfx.HitOptions{Role: gfx.RoleButton, Expanded: view.expanded})
				}
				if view.expanded {
					// The thread down the left side, and the thought beside it.
					f.Row().MarginSides(2, 0, 0, 0).Children(func() {
						f.Column().Width(1).MarginSides(0, 0, 4, 7).Background(pal.line)
						text := f.Column().Grow(1).MarginSides(2, 0, 6, 6).Children(func() {
							aiTextLines(f, view.lines, aiSizes.small, aiSizes.smallLine, pal.muted)
						})
						view.textSlots[aiTextPrimary] = text
						view.textSlotSet[aiTextPrimary] = true
						if index < aiMaxRowHits {
							text.HitWith(hitAIAnswerText.At(index), item.text, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
						}
					})
				}
			})
		})
	case aiNotice:
		root.Children(func() {
			f.Column().PadSides(aiNoticePadY, aiNoticePadX, aiNoticePadY, aiNoticePadX).Background(withAlpha(pal.danger, 0.12)).Radius(radius.control).Children(func() {
				text := f.Column().Children(func() {
					aiTextLines(f, view.lines, aiSizes.small, aiSizes.smallLine, pal.danger)
				})
				view.textSlots[aiTextPrimary] = text
				view.textSlotSet[aiTextPrimary] = true
				if index < aiMaxRowHits {
					text.HitWith(hitAIAnswerText.At(index), item.text, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
				}
			})
		})
	case aiTool:
		border := pal.line
		if item.status == aiToolWaiting {
			border = pal.warning
		}
		statusText, statusColor := state.aiStatusText(item.status)
		root.Children(func() {
			// The tool card uses the conversation width, not its longest line.
			f.Column().FillWidth().Border(1, border).PadSides(aiToolPadY-1, aiToolPad-1, aiToolPadY-1, aiToolPad-1).Background(pal.surface).Radius(radius.control).Children(func() {
				// The name and the risk at the left, the status at the right.
				afterHeader := float32(0)
				if view.targetLabel != "" || view.detail != "" {
					afterHeader = aiToolAfterHeader
				}
				f.Row().Height(aiToolHeader).MarginSides(0, 0, afterHeader, 0).Items(ui.Center).Children(func() {
					f.Icon(lucideIcons[aiToolIcon(item.call.Name)]).Size(14, 14).Color(pal.muted).MarginSides(0, 8, 0, 0)
					f.Text(view.title).FontSize(aiSizes.small).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20).Ellipsis()
					if item.call.Name == tools.NameTerminalExec || item.call.Name == tools.NameTerminalExecMany {
						foreground, fill := state.aiRiskColors(item.risk)
						f.Row().Height(16).PadX(6).Center().Shrink(0).MarginSides(0, 0, 0, 8).Background(fill).Radius(radius.control).Children(func() {
							f.Text(state.aiRiskText(item.risk)).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(14)
						})
					}
					f.Spacer().MinWidth(8)
					f.Row().Shrink(0).Items(ui.Center).Children(func() {
						switch item.status {
						case aiToolDone:
							f.Icon(lucideIcons[iconCircleCheck]).Size(13, 13).Color(statusColor).MarginSides(0, 4, 0, 0)
						case aiToolFailed, aiToolDenied:
							f.Icon(lucideIcons[iconAlert]).Size(13, 13).Color(statusColor).MarginSides(0, 4, 0, 0)
						default:
							if item.status == aiToolRunning {
								ui.Spinner().Size(13, 13).MarginSides(0, 5, 0, 0)
							} else {
								f.Column().Size(7, 7).Background(statusColor).Radius(3.5).MarginSides(0, 5, 0, 0)
							}
						}
						f.Text(statusText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(statusColor).LineHeight(aiToolHeader)
					})
				})
				// A call the risk policy ran on another connection says which
				// one, whether or not it was approved to do so.
				if view.targetLabel != "" {
					f.Text(m.Target+": "+view.targetLabel).FontSize(aiSizes.small).Weight(gfx.WeightRegular).Color(pal.muted).
						LineHeight(aiSizes.smallLine).Ellipsis().MarginSides(0, 0, aiToolAfterTarget, 0)
				}
				if view.commandLines > 0 {
					f.Row().Gap(aiCopyGap).Pad(aiBoxPad).MarginSides(0, 0, aiToolAfterCmd, 0).Background(pal.terminal).Radius(radius.item).Children(func() {
						text := f.Column().Grow(1).Children(func() {
							state.aiMonoLines(f, view.lines[:view.commandLines], pal.text)
						})
						view.textSlots[aiTextPrimary] = text
						view.textSlotSet[aiTextPrimary] = true
						if index < aiMaxRowHits {
							text.HitWith(hitAIAnswerText.At(index), view.detail, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
							state.declareAIToolCopy(hitAIToolCommandCopy, index, view.copyCommand, m.CopyCommand)
						}
					})
				}
				if item.result == "" {
					return
				}
				// One line of the output, or all that is kept of it.
				label, icon := m.ShowOutput, iconChevronRight
				if view.expanded {
					label, icon = m.HideOutput, iconChevronDown
				}
				strip := f.Row().Height(aiToolHeader).MarginSides(0, -4, 0, -4).PadX(4).Gap(6).Items(ui.Center).Radius(radius.item).Children(func() {
					f.Icon(lucideIcons[icon]).Size(12, 12).Color(pal.muted)
					f.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(16).Shrink(0).MarginSides(0, 4, 0, 0)
					if !view.expanded && view.excerpt != "" {
						f.Text(view.excerpt).FontSize(metrics.FontSizeS).MonoFace(state.terminalFontFace).Color(pal.faint).Ellipsis().Shrink(1)
					}
				})
				if index < aiMaxRowHits {
					strip.Hover(ui.Look{}.Background(pal.surfaceSoft)).HitWith(hitAIRows.At(index), view.title, gfx.HitOptions{
						Role: gfx.RoleButton, Expanded: view.expanded, Value: statusText, Hint: label,
					})
				}
				if view.expanded {
					f.Row().Gap(aiCopyGap).Pad(aiBoxPad).MarginSides(0, 0, aiToolAfterOut, 0).Background(pal.terminal).Radius(radius.item).Children(func() {
						text := f.Column().Grow(1).Children(func() {
							state.aiMonoLines(f, view.lines[view.commandLines:], pal.muted)
						})
						view.textSlots[aiTextOutput] = text
						view.textSlotSet[aiTextOutput] = true
						if index < aiMaxRowHits {
							text.HitWith(hitAIToolOutputText.At(index), view.plain[aiTextOutput].source, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
							state.declareAIToolCopy(hitAIToolOutputCopy, index, view.copyOutput, m.CopyOutput)
						}
					})
				}
			})
		})
	}
	if item.kind == aiUser || item.kind == aiAssistant || item.kind == aiReasoning && state.aiThinking(index) || item.kind == aiTool && item.status == aiToolRunning {
		return body
	}
	return ui.Box{}
}

// paintAIAssistant paints an assistant message, which is Markdown, in the room
// the row gave it, then the copy buttons of its code blocks over it.
func (state *State) paintAIAssistant(canvas *gfx.Canvas, bounds, list gfx.Rect, view *aiRowView, index int, copies []aiCopySlot) {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	look := components.MarkdownLookFor(state.Theme())
	blue := pal.ansi[4] // the accent is nearly white; a link has to stand out from the text
	look.Text, look.Muted, look.Link = pal.text, pal.muted, gfx.RGB(blue[0], blue[1], blue[2])
	look.CodeFill, look.InlineCodeFill, look.Line, look.Radius = pal.terminal, pal.surfaceSoft, pal.line, radius.control
	// MarkdownLookFor tints a selection with theme.Primary at 50%, and this
	// palette's accent is its text colour: on the dark palette that is a grey
	// band the selected text barely stands out from. Use the terminal's
	// selection recipe instead, so both places look the same.
	look.Selection = withAlpha(pal.text, 0.25)
	ansi := func(index int) gfx.Color { return gfx.RGB(pal.ansi[index][0], pal.ansi[index][1], pal.ansi[index][2]) }
	look.Code = [components.MarkdownCodeClasses]gfx.Color{
		components.CodeComment: pal.faint, components.CodeString: ansi(2), components.CodeNumber: ansi(3),
		components.CodeKeyword: ansi(5), components.CodeFunction: ansi(4), components.CodeVariable: ansi(6),
		components.CodeFlag: ansi(6), components.CodeKey: ansi(4), components.CodeAdded: ansi(2), components.CodeRemoved: ansi(1),
	}
	if view.md.LinkCount() > 0 && panel.linkRows < len(panel.linkTable) {
		panel.linkTable[panel.linkRows] = aiLinkRow{base: panel.linkBase, row: index}
		panel.linkRows++
	}
	text := gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: min(bounds.Height, view.md.Height())}
	view.textRect = text
	if index < aiMaxRowHits {
		canvas.HitWithOptions(hitAIAnswerText.At(index), text, m.AnswerText, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true})
	}
	selection := panel.selectionFor(index)
	if selection.Anchor == selection.Focus {
		selection = panel.find.highlight(aiTextSurface(index, aiTextPrimary))
		look.Selection = withAlpha(pal.warning, 0.42)
	}
	view.md.Paint(canvas, components.MarkdownPaint{
		Look: look, X: bounds.X, Y: bounds.Y, Clip: list, Links: hitAILinks, Base: panel.linkBase,
		Selection: selection,
	})
	panel.linkBase += view.md.LinkCount()
	for _, copy := range copies {
		button := copy.slot.Rect()
		if visible := intersectRect(button, list); visible.Height < button.Height {
			continue
		}
		if panel.copyCount >= aiMaxCopyBlocks {
			break
		}
		id := hitAICopies.At(panel.copyCount)
		panel.copyTargets[panel.copyCount] = copy.code
		panel.copyCount++
		icon := iconCopy
		if panel.copied == copy.code {
			// The check says it was copied for a moment, then the button is itself again.
			if left := aiCopiedFor - (state.now() - panel.copiedAt); left > 0 {
				icon = iconCheck
				canvas.RequestFrameIn(left)
			}
		}
		state.paintIconButton(canvas, id, icon, button, m.CopyCode, false, iconButtonQuiet, pal.terminal)
	}
	if view.actions {
		state.paintAIAnswerActions(canvas, bounds, list, index)
	}
}

func (state *State) paintAIAnswerActions(canvas *gfx.Canvas, bounds, list gfx.Rect, index int) {
	panel, pal := &state.ai.panel, state.pal
	m := state.messages.AIPanel
	panel.answer = bounds
	panel.answerOver = pointInRect(panel.pointer.X, panel.pointer.Y, bounds)
	action := gfx.Rect{X: bounds.X, Y: bounds.Y + bounds.Height - aiAnswerAction, Width: bounds.Width, Height: aiAnswerAction}
	if visible := intersectRect(action, list); visible.Height < action.Height {
		return
	}
	if !pointInRect(panel.pointer.X, panel.pointer.Y, bounds) {
		return
	}
	item := &state.ai.items[index]
	button := gfx.Rect{X: action.X, Y: action.Y + 3, Width: 20, Height: 20}
	icon := iconCopy
	if panel.copied == item.text {
		if left := aiCopiedFor - (state.now() - panel.copiedAt); left > 0 {
			icon = iconCheck
			canvas.RequestFrameIn(left)
		}
	}
	state.paintIconButton(canvas, hitAICopyAnswer, icon, button, m.CopyAnswer, false, iconButtonQuiet, pal.workspace)
}

// paintAIUserActions paints the edit button under a user message while the
// pointer is over the bubble or the strip beneath it. The strip is always
// reserved, so the button appears without moving the conversation.
func (state *State) paintAIUserActions(canvas *gfx.Canvas, bounds, list gfx.Rect, view *aiRowView, index int) bool {
	panel, pal := &state.ai.panel, state.pal
	m := state.messages.AIPanel
	view.userHot = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: bounds.Height + aiUserAction}
	if bounds.Width <= 0 || bounds.Height <= 0 || !state.aiCanEdit() || !pointInRect(panel.pointer.X, panel.pointer.Y, view.userHot) {
		return false
	}
	button := gfx.Rect{
		X:      bounds.X + bounds.Width - aiCopyButton,
		Y:      bounds.Y + bounds.Height + 3,
		Width:  aiCopyButton,
		Height: aiCopyButton,
	}
	if visible := intersectRect(button, list); visible.Width < button.Width || visible.Height < button.Height {
		return false
	}
	state.paintIconButton(canvas, hitAIEdit.At(index), iconPencil, button, m.EditMessage, false, iconButtonQuiet, pal.workspace)
	return true
}

// aiCopySlot is where the copy button of a code block goes, once its row has
// been laid out.
type aiCopySlot struct {
	slot ui.Box
	code string
}
