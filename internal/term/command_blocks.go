package term

import "slices"

// CommandBlockView is one command block resolved against the retained buffer.
// Start and End are retained-buffer indexes; End is exclusive. HiddenStart is
// where folding may begin, leaving the prompt and command visible. Foldable is
// false while the command runs and whenever a boundary is only part of a row
// or the completed rows no longer have the content that finished the block.
type CommandBlockView struct {
	ID          uint64
	Start       int
	HiddenStart int
	End         int
	Foldable    bool
	Finished    bool
}

type commandBlockState uint8

const (
	commandPrompt commandBlockState = iota
	commandRunning
)

type commandRowStamp struct {
	logical uint64
	id      uint64
	version uint32
}

type commandContext struct {
	state       commandBlockState
	prompt      uint64
	outputStart uint64
	topLevel    bool
	block       uint64
}

type commandBlock struct {
	id         uint64
	start      uint64
	output     uint64
	lastOutput uint64
	finished   bool
	foldable   bool
	reflow     uint64
	stamps     []commandRowStamp

	resolved       bool
	resolvedStart  int
	resolvedOutput int
	resolvedEnd    int
}

type commandBlockRecorder struct {
	enabled        bool
	nextID         uint64
	stack          []commandContext
	blocks         []commandBlock
	awaitingPrompt uint64 // completed block eligible only at the very next A

	revision        uint64
	cached          bool
	cacheBuffer     uint64
	cacheRevision   uint64
	resolvedBlocks  []CommandBlockView
	layoutCached    bool
	cacheBase       uint64
	cacheGeneration uint64
	cacheReflow     uint64
}

type commandMarkerKind uint8

const (
	commandMarkerPrompt commandMarkerKind = iota + 1
	commandMarkerStart
	commandMarkerDone
)

// commandMarker observes only markers already accepted as belonging to the
// shell Motty started. It never changes the terminal's prompt or input state.
func (t *Terminal) commandMarker(kind commandMarkerKind) {
	if !t.commands.enabled {
		return
	}
	t.commands.changed()
	line, ok := t.CurrentLogical()
	recorder := &t.commands
	previous := recorder.awaitingPrompt
	recorder.awaitingPrompt = 0
	switch kind {
	case commandMarkerPrompt:
		if !ok || t.cx != 0 {
			recorder.discardPrompt()
			return
		}
		if previous != 0 && len(recorder.stack) == 0 && len(recorder.blocks) > 0 {
			block := &recorder.blocks[len(recorder.blocks)-1]
			if block.id == previous {
				t.completeCommandBacktrace(block, t.histCount+t.cy)
			}
		}
		if n := len(recorder.stack); n > 0 && recorder.stack[n-1].state == commandPrompt {
			recorder.stack[n-1].prompt = line
			return
		}
		recorder.stack = append(recorder.stack, commandContext{state: commandPrompt, prompt: line})
	case commandMarkerStart:
		if len(recorder.stack) == 0 && t.promptActive {
			// A resize can redraw the prompt without another A marker. C is
			// emitted immediately before the shell clears the prompt state, so
			// it can still recover the real input region here.
			if prompt, ok := t.LogicalAt(t.promptLine); ok {
				recorder.stack = append(recorder.stack, commandContext{state: commandPrompt, prompt: prompt})
			}
		}
		if !ok || t.cx != 0 || len(recorder.stack) == 0 {
			recorder.discardPrompt()
			return
		}
		top := &recorder.stack[len(recorder.stack)-1]
		if top.state != commandPrompt || line < top.prompt {
			return
		}
		if t.promptActive {
			if prompt, ok := t.LogicalAt(t.promptLine); ok {
				top.prompt = prompt
			}
		}
		top.state = commandRunning
		top.outputStart = line
		top.topLevel = len(recorder.stack) == 1
		if top.topLevel {
			recorder.nextID++
			top.block = recorder.nextID
			recorder.blocks = append(recorder.blocks, commandBlock{
				id: top.block, start: top.prompt, output: top.outputStart,
			})
		}
	case commandMarkerDone:
		if len(recorder.stack) == 0 {
			return
		}
		top := recorder.stack[len(recorder.stack)-1]
		recorder.stack = recorder.stack[:len(recorder.stack)-1]
		if top.state != commandRunning || !top.topLevel || !ok {
			return
		}
		index := -1
		for at := range recorder.blocks {
			if recorder.blocks[at].id == top.block {
				index = at
				break
			}
		}
		if index < 0 {
			return
		}
		block := &recorder.blocks[index]
		block.finished = true
		// The cursor's current row is the next prompt's row when output ended
		// with a newline, or a partial output row otherwise. It is deliberately
		// not part of the block: the shell is free to recycle and redraw it
		// after any resize without invalidating the finished command.
		last := t.histCount + t.cy - 1
		if last < 0 || last >= t.bufferLineCount() || t.bufferLine(last) == nil {
			block.finished = true
			block.foldable = false
			return
		}
		block.lastOutput = t.bufferLine(last).logical
		block.reflow = t.reflowEpoch
		start, output := block.resolvedStart, block.resolvedOutput
		if !block.resolved || start < 0 || output <= start || output > last || output >= t.bufferLineCount() ||
			t.bufferLine(start) == nil || t.bufferLine(output) == nil ||
			t.bufferLine(start).logical != block.start || t.bufferLine(output).logical != block.output {
			spans := t.commandLineSpans()
			startSpan, haveStart := spans[block.start]
			outputSpan, haveOutput := spans[block.output]
			if !haveStart || !haveOutput || outputSpan.first <= startSpan.first {
				block.finished = true
				block.foldable = false
				return
			}
			start, output = startSpan.first, outputSpan.first
		}
		end := last + 1
		for end < t.bufferLineCount() {
			line := t.bufferLine(end)
			if line == nil || line.logical != block.lastOutput {
				break
			}
			end++
		}
		block.resolved = start >= 0 && output > start && end > output
		if block.resolved {
			block.resolvedStart, block.resolvedOutput, block.resolvedEnd = start, output, end
		}
		block.foldable = block.resolved && t.captureCommandStampRange(block, start, output, end)
		if block.foldable {
			recorder.awaitingPrompt = block.id
		}
	}
}

// SetCommandBlocks enables or disables recording of completed shell command
// ranges. Disabling drops all retained metadata immediately; enabling starts
// with the next prompt rather than selecting part of a command already active.
func (t *Terminal) SetCommandBlocks(enabled bool) {
	if t.commands.enabled == enabled {
		return
	}
	t.commands.reset()
	t.commands.enabled = enabled
}

// AdoptCommandPrompt lets command recording begin at a prompt that was drawn
// before recording was enabled. The owner calls it after any resize caused by
// enabling the feature: adoption before that resize would retain the old
// physical prompt rows, which the shell is allowed to replace when it redraws.
func (t *Terminal) AdoptCommandPrompt() {
	if !t.commands.enabled || t.onAlt || !t.promptActive || len(t.commands.stack) != 0 {
		return
	}
	if line, ok := t.LogicalAt(t.promptLine); ok {
		t.commands.stack = append(t.commands.stack, commandContext{state: commandPrompt, prompt: line})
		t.commands.changed()
	}
}

func (recorder *commandBlockRecorder) discardPrompt() {
	if n := len(recorder.stack); n > 0 && recorder.stack[n-1].state == commandPrompt {
		recorder.stack = recorder.stack[:n-1]
	}
}

// commandOutputOnErasedRows finds a running command whose output boundary is
// in the blank tail that a screen clear will leave behind. A program that
// starts by clearing the main display writes its first frame at row zero.
// An output boundary already preserved in scrollback still includes that
// earlier output and stays where it is.
func (t *Terminal) commandOutputOnErasedRows(lastRetainedRow int) *commandBlock {
	blocks := t.commands.blocks
	if len(blocks) == 0 {
		return nil
	}
	block := &blocks[len(blocks)-1]
	if block.finished || block.output == t.RetainedLogical(t.histCount-1) {
		return nil
	}
	for row, line := range t.scr.lines {
		if line.logical == block.output {
			if row > lastRetainedRow {
				return block
			}
			break
		}
	}
	return nil
}

func (t *Terminal) commandLineIndex(logical uint64) int {
	for index := 0; index < t.bufferLineCount(); index++ {
		if t.bufferLine(index) != nil && t.bufferLine(index).logical == logical {
			return index
		}
	}
	return -1
}

// captureCommandStampRange records every physical row that makes up the
// finished block. A width reflow legitimately replaces those rows, so callers
// recapture after a reflow. An ordinary rewrite leaves the logical line in
// place but changes its row identity or version and makes the block unsuitable
// to fold.
func (t *Terminal) captureCommandStampRange(block *commandBlock, start, output, end int) bool {
	if start < 0 || output <= start || block.lastOutput == 0 || end <= output {
		return false
	}
	block.stamps = t.appendCommandStamps(block.stamps[:0], start, end)
	block.reflow = t.reflowEpoch
	return len(block.stamps) > output-start && block.stamps[len(block.stamps)-1].logical == block.lastOutput
}

func (t *Terminal) appendCommandStamps(stamps []commandRowStamp, start, end int) []commandRowStamp {
	for index := start; index < end; index++ {
		line := t.bufferLine(index)
		if line == nil || t.images != nil && t.images.hasLine(line.id) {
			return nil
		}
		stamps = append(stamps, commandRowStamp{logical: line.logical, id: line.id, version: line.version})
	}
	return stamps
}

func (recorder *commandBlockRecorder) reset() {
	recorder.awaitingPrompt = 0
	recorder.stack = recorder.stack[:0]
	recorder.blocks = recorder.blocks[:0]
	recorder.layoutCached = false
	recorder.changed()
}

func (recorder *commandBlockRecorder) changed() {
	recorder.revision++
	recorder.cached = false
}

type commandLineSpan struct {
	first, last int // retained-buffer indexes, last exclusive
}

// commandLineSpans indexes each logical line once. The recorder resolves every
// block against this snapshot instead of searching from the start of retained
// history for each boundary of every block.
func (t *Terminal) commandLineSpans() map[uint64]commandLineSpan {
	spans := make(map[uint64]commandLineSpan, len(t.commands.blocks)*2)
	for index := 0; index < t.bufferLineCount(); index++ {
		line := t.bufferLine(index)
		if line == nil || line.logical == 0 {
			continue
		}
		span, ok := spans[line.logical]
		if !ok {
			spans[line.logical] = commandLineSpan{first: index, last: index + 1}
			continue
		}
		if span.last == index {
			span.last++
			spans[line.logical] = span
		}
	}
	return spans
}

func (t *Terminal) validateCommandBlockIn(block *commandBlock, spans map[uint64]commandLineSpan) bool {
	if !block.functional() {
		return false
	}
	start, haveStart := spans[block.start]
	output, haveOutput := spans[block.output]
	last, haveLast := spans[block.lastOutput]
	if !haveStart || !haveOutput || !haveLast || output.first <= start.first || last.last <= output.first {
		return false
	}
	if block.reflow != t.reflowEpoch {
		return t.captureCommandStampRange(block, start.first, output.first, last.last)
	}
	if len(block.stamps) <= output.first-start.first {
		return false
	}
	at := start.first
	for _, want := range block.stamps {
		if at >= t.bufferLineCount() {
			return false
		}
		line := t.bufferLine(at)
		if line == nil || line.id != want.id || line.version != want.version || line.logical != want.logical {
			return false
		}
		at++
	}
	return at == last.last
}

func (t *Terminal) validateResolvedCommandStamp(block *commandBlock) bool {
	if !block.resolved || block.resolvedStart < 0 || block.resolvedOutput <= block.resolvedStart || len(block.stamps) == 0 {
		return false
	}
	at := block.resolvedStart
	for _, want := range block.stamps {
		if at >= t.bufferLineCount() {
			return false
		}
		line := t.bufferLine(at)
		if line == nil || line.id != want.id || line.version != want.version || line.logical != want.logical {
			return false
		}
		at++
	}
	if block.stamps[len(block.stamps)-1].logical != block.lastOutput {
		return false
	}
	end := at
	for end < t.bufferLineCount() {
		line := t.bufferLine(end)
		if line == nil || line.logical != block.lastOutput {
			break
		}
		end++
	}
	block.resolvedEnd = end
	return true
}

// resolveCommandBlocksIncremental reuses each block's retained positions while
// the retained base, reflow and buffer generation still name the same rows.
// Appending output or typing at the live prompt then checks only recorded rows.
// A moved or rewritten block falls back to the indexed resolver.
func (t *Terminal) resolveCommandBlocksIncremental(recorder *commandBlockRecorder) ([]CommandBlockView, bool) {
	views := recorder.resolvedBlocks[:0]
	for index := range recorder.blocks {
		block := &recorder.blocks[index]
		if block.finished {
			if !block.foldable || !t.validateResolvedCommandStamp(block) {
				return nil, false
			}
		} else {
			if !block.resolved {
				start := t.commandLineIndex(block.start)
				output := t.commandLineIndex(block.output)
				if start < 0 || output <= start {
					return nil, false
				}
				block.resolved = true
				block.resolvedStart, block.resolvedOutput = start, output
			}
			if block.resolvedStart < 0 || block.resolvedOutput <= block.resolvedStart ||
				block.resolvedStart >= t.bufferLineCount() || block.resolvedOutput >= t.bufferLineCount() {
				return nil, false
			}
			startLine, outputLine := t.bufferLine(block.resolvedStart), t.bufferLine(block.resolvedOutput)
			if startLine == nil || outputLine == nil || startLine.logical != block.start || outputLine.logical != block.output {
				return nil, false
			}
			block.resolvedEnd = t.histCount + t.cy + 1
		}
		if block.resolvedEnd <= block.resolvedOutput {
			return nil, false
		}
		views = append(views, CommandBlockView{
			ID:          block.id,
			Start:       block.resolvedStart,
			HiddenStart: block.resolvedOutput,
			End:         block.resolvedEnd,
			Foldable:    block.foldable,
			Finished:    block.finished,
		})
	}
	return views, true
}

func (block *commandBlock) functional() bool {
	return block != nil && block.id != 0 && block.finished
}

// CommandBlocks returns the valid command ranges in retained-buffer order.
// Resolving them is read-only: stale records are removed from the returned
// set, while the buffer and the viewport are never changed.
func (t *Terminal) CommandBlocks() []CommandBlockView {
	return slices.Clone(t.commandBlocks())
}

// CommandBlockList is a read-only view valid until the next terminal change.
// Layout uses it synchronously. Call CommandBlocks for a lasting snapshot.
type CommandBlockList struct {
	blocks []CommandBlockView
}

func (l CommandBlockList) Len() int                  { return len(l.blocks) }
func (l CommandBlockList) At(i int) CommandBlockView { return l.blocks[i] }

func (t *Terminal) CommandBlockList() CommandBlockList {
	return CommandBlockList{t.commandBlocks()}
}

func (t *Terminal) commandBlocks() []CommandBlockView {
	if t == nil || t.onAlt || len(t.commands.blocks) == 0 {
		return nil
	}
	recorder := &t.commands
	buffer := t.BufferVersion()
	if recorder.cached && recorder.cacheBuffer == buffer && recorder.cacheRevision == recorder.revision {
		return recorder.resolvedBlocks
	}
	base, haveBase := t.RetainedFrom()
	generation, reflow := t.BufferGeneration(), t.ReflowEpoch()
	if recorder.layoutCached && haveBase && recorder.cacheBase == base &&
		recorder.cacheGeneration == generation && recorder.cacheReflow == reflow {
		if views, ok := t.resolveCommandBlocksIncremental(recorder); ok {
			slices.SortFunc(views, func(a, b CommandBlockView) int {
				if a.Start < b.Start {
					return -1
				}
				if a.Start > b.Start {
					return 1
				}
				return 0
			})
			recorder.resolvedBlocks = views
			recorder.cacheBuffer = buffer
			recorder.cacheRevision = recorder.revision
			recorder.cached = true
			return views
		}
	}
	spans := t.commandLineSpans()
	kept := recorder.blocks[:0]
	views := recorder.resolvedBlocks[:0]
	for index := range recorder.blocks {
		block := &recorder.blocks[index]
		if block.finished && !t.validateCommandBlockIn(block, spans) {
			continue
		}
		start, haveStart := spans[block.start]
		output, haveOutput := spans[block.output]
		if !haveStart || !haveOutput || output.first <= start.first {
			continue
		}
		block.resolved = true
		block.resolvedStart, block.resolvedOutput = start.first, output.first
		end := output.first
		if block.finished {
			last, ok := spans[block.lastOutput]
			if !ok {
				continue
			}
			end = last.last
		} else {
			end = t.histCount + t.cy + 1
		}
		if end <= output.first {
			continue
		}
		block.resolvedEnd = end
		kept = append(kept, *block)
		views = append(views, CommandBlockView{
			ID:          block.id,
			Start:       start.first,
			HiddenStart: output.first,
			End:         end,
			Foldable:    block.foldable,
			Finished:    block.finished,
		})
	}
	recorder.blocks = kept
	slices.SortFunc(views, func(a, b CommandBlockView) int {
		if a.Start < b.Start {
			return -1
		}
		if a.Start > b.Start {
			return 1
		}
		return 0
	})
	recorder.resolvedBlocks = views
	recorder.cacheBuffer = buffer
	recorder.cacheRevision = recorder.revision
	recorder.cached = true
	recorder.layoutCached = haveBase
	recorder.cacheBase = base
	recorder.cacheGeneration = generation
	recorder.cacheReflow = reflow
	return views
}

// RecordPromptBlock decorates an echoed command between two observed prompts.
// It never synthesizes a shell marker or changes prompt ownership. The prompt
// must still be at the original buffer point, with an echo past that point.
// Omit ambiguous ranges (trimmed, redrawn or running under trusted markers).
func (t *Terminal) RecordPromptBlock(prompt Point, logical uint64) bool {
	r := &t.commands
	if !r.enabled || len(r.stack) != 0 || t.onAlt || t.pend || t.promptActive || logical == 0 {
		return false
	}
	if current, ok := t.LogicalAt(prompt.Line); !ok || current != logical {
		return false
	}
	start := int(prompt.Line - t.lineBase())
	end := t.histCount + t.cy
	if start+1 >= end || t.RetainedLogical(start-1) == logical || t.RetainedLogical(end-1) == t.RetainedLogical(end) {
		return false
	}
	output := start + 1
	for output < end && t.RetainedLogical(output) == logical {
		output++
	}
	if output >= end || t.bufferLine(start).used <= prompt.Column {
		return false
	}
	block := commandBlock{
		id: r.nextID + 1, start: logical, output: t.RetainedLogical(output), lastOutput: t.RetainedLogical(end - 1),
		finished: true, resolved: true, resolvedStart: start, resolvedOutput: output, resolvedEnd: end,
	}
	if !t.captureCommandStampRange(&block, start, output, end) {
		return false
	}
	block.foldable = true
	r.nextID++
	r.blocks = append(r.blocks, block)
	r.changed()
	return true
}
