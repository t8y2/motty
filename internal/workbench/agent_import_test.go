package workbench

import (
	"strings"
	"testing"
)

func TestAgentImportReadsTheCatalogOutOfWhatAnAgentPrinted(t *testing.T) {
	catalog := `{"format":"motty-host-catalog","version":1,"hosts":[{"label":"web","address":"web.example.com","group":"Prod"}]}`
	for name, text := range map[string]string{
		"bare":   catalog,
		"fenced": "Here you go:\n```json\n" + catalog + "\n```\nDone.",
		"prose":  "Sure! " + catalog + " Let me know.",
	} {
		document, err := parsePlainHostCatalog(agentImportJSON(text))
		if err != nil || len(document.Hosts) != 1 || document.Hosts[0].Label != "web" {
			t.Fatalf("%s: document=%+v err=%v", name, document, err)
		}
	}
}

func TestAgentImportPromptNamesTheFormatItReads(t *testing.T) {
	if !strings.Contains(agentImportPrompt, hostCatalogFormat) {
		t.Fatalf("the prompt does not name the format %q", hostCatalogFormat)
	}
}

func TestAgentImportFromTheImportMenu(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	m := state.messages.Tools
	state.Click(hitImportMenu)
	clickPageMenuRow(t, state, m.ImportAgent)
	if state.modal != modalImportAgent {
		t.Fatalf("choosing the row left modal=%d", state.modal)
	}
	if _, texts := paintedTexts(state); !contains(texts, m.ImportAgentBody) {
		t.Fatalf("the dialog is not painted: %q", texts)
	}

	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	state.Click(hitImportAgentCopy)
	if copied != agentImportPrompt || state.modal != modalImportAgent {
		t.Fatalf("copy: clipboard=%q modal=%d", copied, state.modal)
	}

	// Something that is not a host list keeps the dialog open to go back to the agent.
	state.options.ClipboardText = func() (string, error) { return "not a catalog", nil }
	state.Click(hitImportAgentPaste)
	if len(state.hosts) != 0 || state.modal != modalImportAgent {
		t.Fatalf("invalid clipboard: hosts=%d modal=%d", len(state.hosts), state.modal)
	}

	state.options.ClipboardText = func() (string, error) {
		return "```json\n" + `{"format":"motty-host-catalog","version":1,"hosts":[{"label":"web","address":"web.example.com"},{"label":"db","address":"db.example.com","port":2222}]}` + "\n```", nil
	}
	state.Click(hitImportAgentPaste)
	if len(state.hosts) != 2 || state.modal != modalNone {
		t.Fatalf("import: hosts=%d modal=%d", len(state.hosts), state.modal)
	}
}
