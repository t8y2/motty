package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/llm"
)

// A tool card copies what it ran and what came back, each on its own: the
// command as it was given, and the output with its own line breaks. Neither
// carries a word the card wraps around them.
func TestToolCardCopyTextsTakeTheCommandAndTheOutput(t *testing.T) {
	long := strings.Repeat("x", aiDetailArgs+100)
	tools := []struct {
		name    string
		item    aiItem
		command string
		output  string
	}{
		{
			name: "a command and its output",
			item: aiItem{kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_exec", Arguments: `{"command":"cd /dev && pwd"}`},
				status: aiToolDone, result: "/dev\n[exit status 0]"},
			command: "cd /dev && pwd",
			output:  "/dev\n[exit status 0]",
		},
		{
			name: "a command in several lines",
			item: aiItem{kind: aiTool, call: llm.ToolCall{ID: "2", Name: "terminal_exec_many", Arguments: `{"command":"cd /dev\npwd\nls -la"}`},
				status: aiToolDone},
			command: "cd /dev\npwd\nls -la",
			output:  "",
		},
		{
			name:   "an output without a command",
			item:   aiItem{kind: aiTool, call: llm.ToolCall{ID: "3", Name: "terminal_read"}, status: aiToolDone, result: "one\ntwo\n"},
			output: "one\ntwo\n",
		},
		{
			name: "arguments the card cuts are copied whole",
			item: aiItem{kind: aiTool, call: llm.ToolCall{ID: "4", Name: "notes_query", Arguments: long}, status: aiToolDone},
			// Not JSON, so the card shows the arguments themselves, cut for the
			// screen; the copy takes them as the call was given.
			command: long,
		},
	}
	for _, tool := range tools {
		t.Run(tool.name, func(t *testing.T) {
			command, output := aiToolCopyTexts(&tool.item)
			if command != tool.command {
				t.Fatalf("command copied as %q, want %q", command, tool.command)
			}
			if output != tool.output {
				t.Fatalf("output copied as %q, want %q", output, tool.output)
			}
			if tool.command != "" && tool.output != "" && strings.Contains(output, command) {
				t.Fatalf("the output copied carries the command: %q", output)
			}
		})
	}
	if command, output := aiToolCopyTexts(nil); command != "" || output != "" {
		t.Fatalf("no tool copied %q and %q", command, output)
	}
}

// The copy buttons of a tool card put the command and the output on the
// clipboard from the window, each from its own box, and the pressed one shows
// its check.
func TestHeadlessToolCardCopiesCommandAndOutput(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	command := "cd /dev && pwd"
	output := "/dev\n[exit status 0]"
	state.ai.items = []aiItem{{
		kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_exec", Arguments: `{"command":"` + command + `"}`},
		status: aiToolDone, result: output,
	}}
	state.setAIPanelOpen(true)
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	view := openWorkbenchHeadless(t, state)

	// The copy button takes its own room beside the lines, so neither runs under
	// the other, and the row is still as tall as it was measured: the List reads
	// the estimate of the rows it has not shown.
	for _, open := range []bool{false, true} {
		if open {
			clickRectCenter(t, view, sessionHit(t, view, hitAIRows.At(0)).Bounds)
		}
		commandCopy := sessionHit(t, view, hitAIToolCommandCopy.At(0)).Bounds
		text := sessionHit(t, view, hitAIAnswerText.At(0)).Bounds
		if commandCopy.X < text.X+text.Width {
			t.Fatalf("open=%v: the command's copy button %v covers its lines %v", open, commandCopy, text)
		}
		if measured, built := state.ai.panel.messageList.RowHeightAt(0), state.ai.panel.rows[0].height+2*aiGap; measured != built {
			t.Fatalf("open=%v: the List measured the row %v, it was built %v", open, measured, built)
		}
	}
	if outputCopy, text := sessionHit(t, view, hitAIToolOutputCopy.At(0)).Bounds, sessionHit(t, view, hitAIToolOutputText.At(0)).Bounds; outputCopy.X < text.X+text.Width {
		t.Fatalf("the output's copy button %v covers its lines %v", outputCopy, text)
	}

	clickRectCenter(t, view, sessionHit(t, view, hitAIToolCommandCopy.At(0)).Bounds)
	if copied != command {
		t.Fatalf("the command button copied %q, want %q", copied, command)
	}
	if state.ai.panel.copied != command {
		t.Fatalf("the command button does not show its check: copied=%q", state.ai.panel.copied)
	}

	clickRectCenter(t, view, sessionHit(t, view, hitAIToolOutputCopy.At(0)).Bounds)
	if copied != output {
		t.Fatalf("the output button copied %q, want %q", copied, output)
	}

	// A clipboard that refuses leaves the button as it was and says so, as the
	// card's own copy button does.
	state.options.SetClipboardText = func(string) error { return errors.New("no clipboard") }
	clickRectCenter(t, view, sessionHit(t, view, hitAIToolCommandCopy.At(0)).Bounds)
	if state.ai.notice != "no clipboard" {
		t.Fatalf("a failed copy said %q, want the clipboard's own words", state.ai.notice)
	}
	if state.ai.panel.copied != output {
		t.Fatalf("a failed copy took the check from the output button: copied=%q", state.ai.panel.copied)
	}
}

// sessionHit is the place a control was painted at in a headless window,
// failing when it was not.
func sessionHit(t *testing.T, view *headless.Session, id gfx.ID) gfx.Hit {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
			return hit
		}
	}
	t.Fatalf("hit %v is not painted", id)
	return gfx.Hit{}
}
