package workbench

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
)

// Two small actions on a terminal's text: keeping what it shows, with its
// scrollback, as a text file, and looking the selection up on the web.

// saveTerminalOutput writes the terminal's retained text (scrollback and screen)
// to a file the user chooses.
func (state *State) saveTerminalOutput(session *Session) {
	m := state.messages.Tools
	// The dialog may outlive the history it is saving.
	truncated := session.term.screen.RetainedTextTruncated()
	var data []byte
	if state.outputSaveTime && state.terminalGutter.times() {
		data = session.term.screen.AppendRetainedTextWithTimestamps(nil, state.terminalGutterMillis && state.terminalGutter.times())
	} else {
		data = session.term.screen.AppendRetainedText(nil)
	}
	if len(data) == 0 {
		state.showActionInfo(m.OutputSaveTitle, m.OutputEmpty)
		return
	}
	data = append(data, '\n')
	state.saveFileContent(app.SaveFileOptions{
		Title:            m.OutputSaveTitle,
		SuggestedName:    terminalOutputName(session.Title, time.Now()),
		DefaultExtension: "txt",
		Filters:          []app.FileFilter{{Name: state.noteText("Text", "文本", "Текст"), Pattern: "*.txt"}},
	}, data, func(name string, err error) {
		if err != nil {
			state.showFileSaveFailure(m.OutputSaveTitle, err)
			return
		}
		if name == "" {
			return
		}
		if truncated {
			state.warnTruncatedOutput(state.messages.Tools.OutputSaveTitle)
		}
		state.status = fmt.Sprintf(m.OutputSavedFmt, name)
	})
}

func (state *State) warnTruncatedOutput(title string) {
	m := &state.messages
	state.showActionWarning(title, fmt.Sprintf(m.Tools.OutputTruncatedFmt, m.ScrollbackUnlimited))
}

func terminalOutputName(title string, at time.Time) string {
	return exportFileName(title, "output", "txt", at)
}

// searchSelection opens a web search for the selected text, as one line.
func (state *State) searchSelection(session *Session) {
	selection := session.term.selection
	if !selection.selected {
		return
	}
	query := strings.Join(strings.Fields(selection.visibleText(session.term)), " ")
	if len(query) > maxSearchQuery {
		query = strings.ToValidUTF8(query[:maxSearchQuery], "")
	}
	if query == "" {
		return
	}
	state.openExternal("https://www.bing.com/search?q=" + url.QueryEscape(query))
}
