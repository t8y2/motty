package workbench

import (
	"testing"

	"motty/internal/ai/store"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
)

func TestFilesPanelOpenStateSurvivesRestart(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	restored := New(state.options)
	t.Cleanup(restored.Close)
	workspace := restored.deck.ActiveWorkspace()
	if context, ok := restored.deck.Context(workspace); !ok || !context.Open {
		t.Fatalf("restored files panel = %+v, %v; want open", context, ok)
	}

	// A manual close is kept on the next start even when the default for new
	// workspaces asks for the panel.
	restored.sftpPanelAutoOpen = true
	restored.Click(hitSFTPClose)
	if context, _ := restored.deck.Context(workspace); context.Open {
		t.Fatal("closing the files panel left it open")
	}
	restored.Close()

	again := New(state.options)
	t.Cleanup(again.Close)
	if context, ok := again.deck.Context(again.deck.ActiveWorkspace()); !ok || context.Open {
		t.Fatalf("restored files panel = %+v, %v; want closed", context, ok)
	}
}

func TestFilesPanelAutoOpenAppliesToNewWorkspace(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.sftpPanelAutoOpen = true
	connect(t, state, world)
	context, ok := state.deck.Context(state.deck.ActiveWorkspace())
	if !ok || context.Kind != layoutcore.ContextSFTP || !context.Open {
		t.Fatalf("new workspace files panel = %+v, %v; want open SFTP", context, ok)
	}
}

func TestAssistantPanelOpenStateSurvivesRestart(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	workspace := state.deck.ActiveWorkspace()
	state.setAIPanelOpen(true)
	if !state.aiPanelVisible() {
		t.Fatal("opening the assistant panel left it hidden")
	}

	restored := New(state.options)
	t.Cleanup(restored.Close)
	restored.Resize(size)
	if !restored.ai.openWorkspaces[workspace] || !restored.aiPanelVisible() {
		t.Fatalf("restored assistant panel open workspaces = %v, visible %v", restored.ai.openWorkspaces, restored.aiPanelVisible())
	}

	restored.setAIPanelOpen(false)
	if restored.aiPanelVisible() {
		t.Fatal("closing the assistant panel left it visible")
	}
	restored.Close()

	again := New(state.options)
	t.Cleanup(again.Close)
	again.Resize(size)
	if again.ai.openWorkspaces[workspace] || again.aiPanelVisible() {
		t.Fatalf("restored assistant panel = %v, visible %v; want closed", again.ai.openWorkspaces, again.aiPanelVisible())
	}
}

func TestAssistantPanelSectionStateSurvivesRestart(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setActiveSection(sectionNotes)
	state.setAIPanelOpen(true)
	if !state.aiPanelVisible() {
		t.Fatal("opening the assistant panel beside a section left it hidden")
	}

	restored := New(state.options)
	t.Cleanup(restored.Close)
	if restored.activeSection != sectionNotes || !restored.aiPanelVisible() {
		t.Fatalf("restored section = %d, assistant visible %v; want notes with the panel open", restored.activeSection, restored.aiPanelVisible())
	}
}

func TestRestoredAssistantPanelReadsItsModel(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "wb", Name: "workbuddy", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("wb", "deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setAIPanelOpen(true)
	if !state.aiHasModel() {
		t.Fatal("opening the assistant panel did not pick the default model")
	}
	state.Close()

	restored := New(state.options)
	t.Cleanup(restored.Close)
	restored.Resize(size)
	if !restored.aiPanelVisible() {
		t.Fatal("the assistant panel did not come back open")
	}
	if !restored.aiHasModel() {
		t.Fatal("the restored assistant panel shows the setup card although a default model is configured")
	}
}

func TestRestoredAssistantPanelReadsModelAfterSettingsOpened(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "wb", Name: "workbuddy", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("wb", "deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setAIPanelOpen(true)
	state.openSettings()
	state.Close()

	restored := New(state.options)
	t.Cleanup(restored.Close)
	restored.Resize(size)
	if restored.activeSection != sectionSettings {
		t.Fatalf("restored section = %d, want settings", restored.activeSection)
	}
	restored.setActiveSection(sectionTerminal)
	if !restored.aiPanelVisible() {
		t.Fatal("the assistant panel did not come back open for the workspace")
	}
	if !restored.aiHasModel() {
		t.Fatal("the restored assistant panel shows the setup card after settings was open at exit")
	}
}

func TestRestoredAssistantPanelReadsModelFromOtherSection(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "wb", Name: "workbuddy", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("wb", "deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setAIPanelOpen(true)
	state.setActiveSection(sectionNotes)
	state.Close()

	restored := New(state.options)
	t.Cleanup(restored.Close)
	restored.Resize(size)
	if restored.activeSection != sectionNotes {
		t.Fatalf("restored section = %d, want notes", restored.activeSection)
	}
	restored.setActiveSection(sectionTerminal)
	if !restored.aiPanelVisible() {
		t.Fatal("the assistant panel did not come back open for the workspace")
	}
	if !restored.aiHasModel() {
		t.Fatal("the restored assistant panel shows the setup card after another section was open at exit")
	}
}

func TestAssistantPanelRestoredOpenSeesEveryPage(t *testing.T) {
	state := &State{}
	if state.assistantPanelOpenAnywhere() {
		t.Fatal("a window with no open panel counts as having one")
	}
	state.ai.openWorkspaces = map[layoutcore.WorkspaceID]bool{2: true}
	if !state.assistantPanelOpenAnywhere() {
		t.Fatal("an open panel in a workspace that is not in front was not seen")
	}
	state.ai.openWorkspaces = map[layoutcore.WorkspaceID]bool{2: false}
	state.ai.open = true
	if !state.assistantPanelOpenAnywhere() {
		t.Fatal("an open panel on a section page was not seen")
	}
	state.ai.open = false
	if state.assistantPanelOpenAnywhere() {
		t.Fatal("a closed panel counts as open")
	}
}
