package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"

	"github.com/vivaui/viva/app"
)

var (
	hitAIHistoryExportAll = tree.ID(aiPanelHits, "ai-history-export-all")
	hitAIHistoryExport    = tree.Sub(aiPanelHits, tree.Name("ai-history-export"))
)

type aiExportFormat string

const (
	aiExportMarkdown aiExportFormat = "md"
	aiExportJSON     aiExportFormat = "json"
)

func (state *State) openAIHistoryExport(id int64, title string) {
	if state.ai.store == nil || state.modal != modalNone {
		return
	}
	m := state.messages.AIPanel
	dialogTitle := m.HistoryExport
	if id == 0 {
		dialogTitle = m.HistoryExportAllTitle
	}
	state.openForm(formDialog{
		title: dialogTitle, description: title, submit: m.HistoryExportMarkdown,
		backLabel:  m.HistoryExportJSON,
		checkLabel: m.HistoryExportOutput, checkDescription: m.HistoryExportOutputHint,
		back: func(s *State, form *formDialog) {
			s.saveAIHistoryExport(id, title, dialogTitle, aiExportJSON, form.checked)
		},
		run: func(s *State, form *formDialog) string {
			s.saveAIHistoryExport(id, title, dialogTitle, aiExportMarkdown, form.checked)
			return ""
		},
	})
	if state.moduleWindows.detachedOwner != nil && state.options.Raise != nil {
		state.options.Raise()
	}
}

func (state *State) saveAIHistoryExport(id int64, title, dialogTitle string, format aiExportFormat, includeOutput bool) {
	st := state.ai.store
	if st == nil {
		return
	}
	extension, formatName := string(format), "Markdown"
	if format == aiExportJSON {
		formatName = "JSON"
	}
	now := state.wallNow()
	name := "motty-ai-history-" + now.Format("20060102-150405") + "." + extension
	if id != 0 {
		runes := []rune(title)
		name = exportFileName(string(runes[:min(48, len(runes))]), "ai-chat", extension, now)
	}
	options := app.SaveFileOptions{
		Title: dialogTitle, SuggestedName: name, DefaultExtension: extension,
		Filters: []app.FileFilter{{Name: formatName, Pattern: "*." + extension}},
	}
	state.saveGeneratedFile(options, func(w io.Writer) error {
		return writeAIHistoryExport(w, st, id, format, includeOutput)
	}, func(name string, err error) {
		switch {
		case errors.Is(err, store.ErrNotFound):
			state.showActionFailure(dialogTitle, err, state.messages.AIPanel.HistoryExportMissing)
		case err != nil:
			state.showFileSaveFailure(dialogTitle, err)
		case name != "":
			state.showActionInfo(state.messages.AIPanel.HistoryExportSaved, filepath.Base(name))
		}
	})
}

type aiExportConversation struct {
	Title     string            `json:"title"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
	Messages  []aiExportMessage `json:"messages"`
}

type aiExportMessage struct {
	Role          string    `json:"role"`
	SavedAt       time.Time `json:"saved_at"`
	Text          string    `json:"text,omitempty"`
	Tool          string    `json:"tool,omitempty"`
	CallID        string    `json:"call_id,omitempty"`
	Command       string    `json:"command,omitempty"`
	OutputOmitted bool      `json:"output_omitted,omitempty"`
}

// exportAIConversation projects the saved rows onto the transcript. In
// particular, the prompt sent to the provider can contain context the user
// never typed, and a tool's saved arguments can contain private metadata.
func exportAIConversation(c store.Conversation, rows []store.StoredMessage, includeOutput bool) aiExportConversation {
	exported := aiExportConversation{
		Title: c.Title, CreatedAt: c.Created.UTC(), UpdatedAt: c.Updated.UTC(),
		Messages: make([]aiExportMessage, 0, len(rows)),
	}
	calls := make(map[string]string)
	for _, row := range rows {
		savedAt := row.Created.UTC()
		switch llm.Role(row.Role) {
		case llm.RoleUser:
			exported.Messages = append(exported.Messages, aiExportMessage{
				Role: row.Role, SavedAt: savedAt, Text: stripContext(row.Text),
			})
		case llm.RoleAssistant:
			if row.Text != "" {
				exported.Messages = append(exported.Messages, aiExportMessage{
					Role: row.Role, SavedAt: savedAt, Text: row.Text,
				})
			}
			for _, call := range fromStored(row).ToolCalls {
				if call.ID != "" {
					calls[call.ID] = call.Name
				}
				exported.Messages = append(exported.Messages, aiExportMessage{
					Role: "tool_call", SavedAt: savedAt, Tool: call.Name, CallID: call.ID,
					Command: aiExportCommand(call),
				})
			}
		case llm.RoleTool:
			callID := fromStored(row).ToolCallID
			tool := calls[callID]
			delete(calls, callID)
			message := aiExportMessage{Role: "tool_result", SavedAt: savedAt, Tool: tool, CallID: callID}
			if includeOutput || tool != "" && !strings.HasPrefix(tool, "terminal_") && tool != tools.NameToolOutputRead {
				message.Text = row.Text
			} else {
				// Older or incomplete records may be missing the original call.
				// Treat an unidentified result as potentially terminal output.
				message.OutputOmitted = row.Text != ""
			}
			exported.Messages = append(exported.Messages, message)
		}
	}
	return exported
}

func aiExportCommand(call llm.ToolCall) string {
	switch call.Name {
	case tools.NameTerminalExec, tools.NameTerminalExecMany, tools.NameTerminalSudoExec, tools.NameTerminalStart:
		var args struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) == nil {
			return args.Command
		}
	}
	return ""
}

func writeAIHistoryExport(w io.Writer, st *store.Store, id int64, format aiExportFormat, includeOutput bool) error {
	if format == aiExportMarkdown {
		if _, err := io.WriteString(w, "# AI conversation history\n\nMessage timestamps are saved times (UTC).\n"); err != nil {
			return err
		}
		return st.VisitConversationHistory(id, func(c store.Conversation, rows []store.StoredMessage) error {
			return writeAIHistoryMarkdown(w, exportAIConversation(c, rows, includeOutput))
		})
	}

	if _, err := io.WriteString(w, "{\n  \"version\": 1,\n  \"conversations\": ["); err != nil {
		return err
	}
	separator := "\n"
	err := st.VisitConversationHistory(id, func(c store.Conversation, rows []store.StoredMessage) error {
		data, err := json.MarshalIndent(exportAIConversation(c, rows, includeOutput), "    ", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s    %s", separator, data)
		separator = ",\n"
		return err
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n  ]\n}\n")
	return err
}

var aiExportMarkdownEscapes = strings.NewReplacer(
	"\\", "\\\\", "#", "\\#", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]",
	"<", "\\<", ">", "\\>", "&", "\\&", "`", "\\`", "~", "\\~", "!", "\\!", "\n", " ", "\r", " ",
)

func writeAIHistoryMarkdown(w io.Writer, c aiExportConversation) error {
	if _, err := fmt.Fprintf(w, "\n## %s\n", aiExportMarkdownEscapes.Replace(c.Title)); err != nil {
		return err
	}
	for _, message := range c.Messages {
		label := "User"
		switch message.Role {
		case string(llm.RoleAssistant):
			label = "Assistant"
		case "tool_call":
			label = "Tool call"
		case "tool_result":
			label = "Tool result"
		}
		if message.Tool != "" {
			label += " · " + aiExportMarkdownEscapes.Replace(message.Tool)
		}
		if _, err := fmt.Fprintf(w, "\n### %s · %s\n\n", label, message.SavedAt.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		switch {
		case message.Command != "":
			if err := writeAIExportCode(w, message.Command); err != nil {
				return err
			}
		case message.OutputOmitted:
			if _, err := io.WriteString(w, "_Output omitted._\n"); err != nil {
				return err
			}
		case message.Text != "" && message.Role == "tool_result":
			if err := writeAIExportCode(w, message.Text); err != nil {
				return err
			}
		case message.Text != "":
			if _, err := fmt.Fprintln(w, message.Text); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeAIExportCode(w io.Writer, value string) error {
	// A fence must be longer than any run of tildes in the literal content.
	fenceLength, run := 3, 0
	for i := 0; i < len(value); i++ {
		if value[i] == '~' {
			run++
			fenceLength = max(fenceLength, run+1)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("~", fenceLength)
	if !strings.HasSuffix(value, "\n") {
		value += "\n"
	}
	_, err := fmt.Fprintf(w, "%s\n%s%s\n", fence, value, fence)
	return err
}
