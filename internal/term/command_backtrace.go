package term

import (
	"regexp"
	"strconv"
)

// glibc backtrace_symbols_fd prints module(symbol+offset) [address].
// Only an empty symbol makes the offset relative to the module itself.
var nativeFrame = regexp.MustCompile(`^([^()[:space:]]+)\(([^()]*)\+0x([[:xdigit:]]+)\) \[0x([[:xdigit:]]+)\]$`)

func sameBacktraceImage(first, last []string) bool {
	if first[1] != last[1] || first[2] != "" || last[2] != "" {
		return false
	}
	base := func(frame []string) uint64 {
		offset, e1 := strconv.ParseUint(frame[3], 16, 64)
		pc, e2 := strconv.ParseUint(frame[4], 16, 64)
		if e1 != nil || e2 != nil || pc <= offset {
			return 0
		}
		return pc - offset
	}
	start := base(first)
	return start != 0 && start == base(last)
}

// On SIGINT a wrapper can exit while its child is still printing a trace.
// D still finishes the command immediately. At A, accept only a contiguous
// continuation through libc's startup frame and the original executable's
// entry point. Prompt hooks can print unrelated notices in this same gap.
func (t *Terminal) completeCommandBacktrace(block *commandBlock, prompt int) {
	end := block.resolvedEnd
	if !block.resolved || end >= prompt || block.reflow != t.reflowEpoch || t.RetainedLogical(end-1) != block.lastOutput {
		return
	}
	limit := t.backtraceEnd(block.resolvedOutput, end, prompt)
	if limit == end {
		return
	}
	// Retain the original stamps so a rewrite invalidates the block as usual.
	if stamps := t.appendCommandStamps(block.stamps, end, limit); stamps != nil {
		block.stamps = stamps
		block.lastOutput = t.RetainedLogical(limit - 1)
		block.resolvedEnd = limit
	}
}

func (t *Terminal) backtraceEnd(output, end, prompt int) int {
	// Bound work on untrusted output, including soft-wrapped frames.
	const maxRows = 128
	var first []string
	blank := false
	for i := end - 1; i >= output && i >= end-maxRows; i-- {
		text, _, ok := t.logicalLineText(i, 1024, false)
		if !ok {
			return end
		}
		if text == "" && !blank {
			// The shell may echo a newline on interrupt.
			blank = true
			continue
		}
		frame := nativeFrame.FindStringSubmatch(text)
		if frame == nil {
			break
		}
		if frame[2] == "__libc_start_main" {
			return end
		}
		first = frame
		for i > output && t.bufferLine(i-1).wrapped {
			i--
		}
	}
	if first == nil || first[2] != "" {
		return end
	}
	startup := false
	limit := min(prompt, end+maxRows)
	for i := end; i < limit; i++ {
		text, _, ok := t.logicalLineText(i, 1024, false)
		if !ok {
			return end
		}
		frame := nativeFrame.FindStringSubmatch(text)
		if frame == nil || frame[0] == first[0] {
			return end
		}
		for i+1 < limit && t.bufferLine(i).wrapped {
			i++
		}
		if startup {
			if sameBacktraceImage(first, frame) && !t.bufferLine(i).wrapped {
				return i + 1
			}
			return end
		}
		startup = frame[2] == "__libc_start_main"
	}
	return end
}
