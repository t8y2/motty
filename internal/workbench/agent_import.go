package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// Importing hosts through an AI agent. Motty gives the person a prompt to hand
// to their agent; the agent turns whatever it can read (a spreadsheet, a wiki
// page, another client's export) into a plain host catalog, and the person
// copies that back. Only the plain catalog is accepted, which never carries
// passwords, so a secret cannot ride in on this path.

var (
	agentImportHits       = tree.Feature("agent-import")
	hitImportAgent        = tree.ID(agentImportHits, "import-agent")
	hitImportAgentCopy    = tree.ID(agentImportHits, "copy-prompt")
	hitImportAgentPaste   = tree.ID(agentImportHits, "import-clipboard")
	hitImportAgentFile    = tree.ID(agentImportHits, "choose-file")
	hitImportAgentClose   = tree.ID(agentImportHits, "close")
	hitImportAgentDismiss = tree.ID(agentImportHits, "dismiss")
)

// agentImportPrompt is the instruction handed to the agent. It is a protocol
// artifact, not interface text: the agent reads it, so it stays in one
// language and is not translated with the interface.
const agentImportPrompt = `Convert the server/connection list I give you (or that you can find in the files I point you to) into a Motty host catalog, and output ONLY one JSON document, with no commentary.

Rules:
- Include connection metadata only. NEVER read, include or output passwords, private keys, tokens or passphrases, even if they are present in the source.
- Skip entries that have no usable host address, and do not invent values.
- One object per host in "hosts"; keep the source's grouping in "group".

Schema:
{
  "format": "motty-host-catalog",
  "version": 1,
  "hosts": [
    {
      "label": "display name (required)",
      "address": "host name or IP (required)",
      "port": 22,
      "user": "login name",
      "group": "Group or Parent/Child",
      "tags": ["tag"],
      "notes": "free text",
      "protocol": "omit for SSH; or \"telnet\", \"vnc\", \"rdp\""
    }
  ]
}

Omit any field you do not know. Output the JSON only.`

// agentImportJSON pulls the catalog out of what an agent printed: the inside of
// a Markdown code fence when there is one, otherwise the outermost braces.
func agentImportJSON(text string) []byte {
	text = strings.TrimSpace(text)
	if open := strings.Index(text, "```"); open >= 0 {
		rest := text[open+3:]
		if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
			rest = rest[newline+1:] // the fence's language tag, such as json
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			rest = rest[:end]
		}
		text = rest
	}
	if first, last := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}'); first >= 0 && last > first {
		text = text[first : last+1]
	}
	return []byte(text)
}

func (state *State) clickImportAgent(id gfx.ID) {
	switch id {
	case hitImportAgentCopy:
		if err := state.options.SetClipboardText(agentImportPrompt); err != nil {
			state.showActionFailure(state.messages.Tools.ImportAgent, err, state.messages.ActionFeedback.ClipboardFailed)
			return
		}
		state.showActionInfo(state.messages.Tools.ImportAgent, state.messages.Tools.ImportAgentCopied)
	case hitImportAgentPaste:
		state.importAgentClipboard()
	case hitImportAgentFile:
		state.modal = modalNone
		state.importHostCatalog()
	case hitImportAgentClose, hitImportAgentDismiss:
		state.modal = modalNone
	}
}

// importAgentClipboard reads the catalog the agent printed from the clipboard.
// A clipboard that holds anything else keeps the dialog open with a warning, so
// the person can go back to the agent.
func (state *State) importAgentClipboard() {
	m := state.messages.Tools
	text, err := state.options.ClipboardText()
	if err != nil {
		state.showActionFailure(m.ImportAgent, err, state.messages.ActionFeedback.ClipboardFailed)
		return
	}
	document, err := parsePlainHostCatalog(agentImportJSON(text))
	if err != nil || len(document.Hosts) == 0 {
		state.showActionWarning(m.ImportAgent, m.ImportAgentInvalid)
		return
	}
	added, duplicates := state.commitPlainHostCatalog(document)
	if added == 0 && duplicates == 0 {
		state.showActionWarning(m.ImportAgent, m.ImportAgentNoValid)
		return
	}
	state.modal = modalNone
}

func (state *State) declareImportAgent(c ui.C) {
	if state.modal != modalImportAgent {
		return
	}
	m := state.messages.Tools
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.ImportAgent, Description: m.ImportAgentBody,
		Width: 480, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitImportAgentDismiss, CloseID: hitImportAgentClose,
	})
	dialog.Footer(func() {
		if ui.Button(c, m.ImportAgentFile).Link().Shrink(0).Clicked() {
			c.After(func() { state.clickImportAgent(hitImportAgentFile) })
		}
		ui.Spacer(c).Grow(1)
		if ui.Button(c, m.ImportAgentCopy).Secondary().Shrink(0).AutoFocus().Clicked() {
			c.After(func() { state.clickImportAgent(hitImportAgentCopy) })
		}
		if ui.Button(c, m.ImportAgentPaste).Shrink(0).Clicked() {
			c.After(func() { state.clickImportAgent(hitImportAgentPaste) })
		}
	})
	if dialog.Dismissed() {
		state.closeModal()
	}
}
