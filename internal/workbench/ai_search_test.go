package workbench

import (
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
)

func TestAIHistorySearchFindsOlderMessagesAndLiveConversations(t *testing.T) {
	s, _ := panelState(t, nil)
	s.setAIPanelOpen(true)
	db, err := s.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	old, err := db.CreateConversation("old", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendMessage(old.ID, store.StoredMessage{Role: string(llm.RoleAssistant), Text: "**超时** at 10%_done"}); err != nil {
		t.Fatal(err)
	}
	for range aiMaxHistory {
		if _, err := db.CreateConversation("recent", ""); err != nil {
			t.Fatal(err)
		}
	}
	live := &aiConversation{convTitle: "Live", items: []aiItem{{kind: aiAssistant, text: "unsaved reply"}}}
	s.ai.background = append(s.ai.background, live)
	s.ai.input.Insert("draft")
	s.toggleAIHistory()
	p := &s.ai.panel
	paintAt(s, panelWide)
	filter := func(query string) {
		t.Helper()
		p.historySearch.input.field.SetText(query)
		paintAt(s, panelWide)
		pumpUntil(t, s, "filter "+query, func() bool { return p.historySearch.cancel == nil })
	}
	// Change the query before the window drains the previous search.
	p.historySearch.input.field.SetText("recent")
	paintAt(s, panelWide)
	filter("UNSAVED")
	if rows := s.ai.conversations; len(rows) != 1 || rows[0].live != live {
		t.Fatalf("live results: %v", rows)
	}
	filter("missing")
	if len(s.ai.conversations) != 0 {
		t.Fatal("no matches should not show recent conversations")
	}
	filter("10%_DONE")
	if rows := s.ai.conversations; len(rows) != 1 || rows[0].id() != old.ID {
		t.Fatalf("body match outside recent history: %v", rows)
	}
	s.aiPanelClick(hitAIHistoryOpen.At(0))
	paintAt(s, panelWide)
	if p.history || s.ai.conv != old.ID || len(p.find.matches) != 1 || s.ai.input.String() != "draft" {
		t.Fatal("opening a filtered message did not reveal its match and preserve the draft")
	}
}

func TestAIHistorySearchMatchesSavedAndLiveCyrillicCaseInsensitively(t *testing.T) {
	s, _ := panelState(t, nil)
	s.setAIPanelOpen(true)
	db, err := s.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	savedTitle, err := db.CreateConversation("Проверка ASCII Ё", "")
	if err != nil {
		t.Fatal(err)
	}
	savedBody, err := db.CreateConversation("saved body", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendMessage(savedBody.ID, store.StoredMessage{Role: string(llm.RoleAssistant), Text: "Проверка ASCII Ё"}); err != nil {
		t.Fatal(err)
	}
	for range aiMaxHistory {
		if _, err := db.CreateConversation("recent filler", ""); err != nil {
			t.Fatal(err)
		}
	}
	liveTitle := &aiConversation{convTitle: "Проверка ASCII Ё"}
	liveBody := &aiConversation{convTitle: "live body", items: []aiItem{{kind: aiAssistant, text: "Проверка ASCII Ё"}}}
	s.ai.background = append(s.ai.background, liveTitle, liveBody)

	s.toggleAIHistory()
	p := &s.ai.panel
	paintAt(s, panelWide)

	for _, q := range []string{"Проверка", "проверка", "Ё", "ё", "ascii"} {
		p.historySearch.input.field.SetText(q)
		paintAt(s, panelWide)
		pumpUntil(t, s, "filter "+q, func() bool { return p.historySearch.cancel == nil })
		var gotTitle, gotBody, gotLiveTitle, gotLiveBody bool
		for _, row := range s.ai.conversations {
			switch {
			case row.live == liveTitle:
				gotLiveTitle = true
			case row.live == liveBody:
				gotLiveBody = true
			case row.id() == savedTitle.ID:
				gotTitle = true
			case row.id() == savedBody.ID:
				gotBody = true
			}
		}
		if !gotTitle || !gotBody || !gotLiveTitle || !gotLiveBody || len(s.ai.conversations) != 4 {
			t.Fatalf("%q: got %d rows (savedTitle=%v savedBody=%v liveTitle=%v liveBody=%v)",
				q, len(s.ai.conversations), gotTitle, gotBody, gotLiveTitle, gotLiveBody)
		}
	}
}

func TestAIFindNavigatesRenderedTextAndLongReplies(t *testing.T) {
	s, _ := panelState(t, nil)
	s.setAIPanelOpen(true)
	s.ai.input.Insert("draft")
	s.ai.appendItem(aiItem{kind: aiUser, text: "超时?"})
	for range 32 {
		s.ai.appendItem(aiItem{kind: aiAssistant, text: "[link](https://example.org/超时)"})
	}
	s.ai.appendItem(aiItem{kind: aiAssistant, text: strings.Repeat("line\n\n", 100) + "**超时**"})
	p := &s.ai.panel
	paint := func() {
		for range 4 {
			paintAt(s, panelWide)
		}
	}
	paint()
	result := s.Shortcut(gfx.KeyEvent{Target: hitAIInput, Text: "f", Modifiers: keymap.Primary})
	if !result.Handled || s.sessions[0].term.find.open {
		t.Fatal("assistant find leaked to the terminal")
	}
	paint()
	editor := s.aiPanelEditor(hitAIFindField)
	if editor == nil {
		t.Fatal("no assistant find field")
	}
	editor.Insert("超时")
	paint()
	if len(p.find.matches) != 2 || p.textFirst != 0 {
		t.Fatalf("expected a visible question and one rendered reply match, got %v first=%d", p.find.matches, p.textFirst)
	}
	clickAIPanelPage(t, s, hitAIFindNext)
	paint()
	last := len(s.ai.items) - 1
	rect, ok := p.rows[last].md.CaretAt(strings.LastIndex(p.rows[last].md.PlainText(), "超时"))
	if !ok || rect.Y < p.list.Y || rect.Bottom() > p.list.Bottom() {
		t.Fatalf("match in tall answer not visible: %+v in %+v", rect, p.list)
	}
	s.ai.items[last].text += " and 超时"
	paint()
	if len(p.find.matches) != 3 || p.find.current != 1 {
		t.Fatal("stream update lost the active result")
	}
	s.aiPanelKey(gfx.KeyEvent{Target: hitAIFindField, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	paint()
	if p.textFirst != 0 || p.find.current != 0 || p.hasAITextSelection() {
		t.Fatal("previous result must show the question without changing selection")
	}
	s.aiPanelKey(gfx.KeyEvent{Target: hitAIFindField, Key: gfx.KeyEscape})
	if p.find.open || s.ai.input.String() != "draft" || len(s.ai.items) != last+1 {
		t.Fatal("search consumed the draft or sent a question")
	}
}

func TestAIFindInDetachedAssistant(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		s, _, _ := newModuleWindowTestState(t, application)
		s.setAIPanelOpen(true)
		s.ai.appendItem(aiItem{kind: aiUser, text: "needle"})
		if !s.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("assistant did not detach")
		}
		w := s.moduleWindows.panels[sidePanelAssistant]
		view, err := headless.Open(w.config(420, 680, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		button, ok := detachedHitByID(view, hitAIFind)
		if !ok {
			t.Fatal("no find action in detached titlebar")
		}
		b := button.Bounds
		if err := view.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := view.Type("NEEDLE"); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if len(s.ai.panel.find.matches) != 1 || s.ai.input.String() != "" {
			t.Fatal("detached search did not receive typing")
		}
	})
}
