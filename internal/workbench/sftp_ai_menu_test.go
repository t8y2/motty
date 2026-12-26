package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/charset"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func TestSFTPAskAIPathsAndFormatting(t *testing.T) {
	t.Run("remote single, directory, multi, blank and backtick", func(t *testing.T) {
		view := &sftpView{
			local: false,
			sftpFolder: sftpFolder{
				path: "/etc/nginx",
				rows: []*sftpRow{
					{entry: sftpclient.Entry{Name: "conf.d", Mode: os.ModeDir | 0o755}},
					{entry: sftpclient.Entry{Name: "nginx.conf", Mode: 0o644}},
					{entry: sftpclient.Entry{Name: "my `weird` file.conf", Mode: 0o644}},
				},
			},
		}

		// No selection -> falls back to current directory path.
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != "`/etc/nginx` " {
			t.Fatalf("blank selection prompt = %q, want %q", got, "`/etc/nginx` ")
		}

		// Single file.
		view.sftpFolder.rows[1].selected = true
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != "`/etc/nginx/nginx.conf` " {
			t.Fatalf("single file prompt = %q, want %q", got, "`/etc/nginx/nginx.conf` ")
		}

		// Single directory.
		view.sftpFolder.rows[1].selected = false
		view.sftpFolder.rows[0].selected = true
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != "`/etc/nginx/conf.d` " {
			t.Fatalf("single dir prompt = %q, want %q", got, "`/etc/nginx/conf.d` ")
		}

		// Multi-selection (folder + file + filename with backticks).
		view.sftpFolder.rows[1].selected = true
		view.sftpFolder.rows[2].selected = true
		wantMulti := "`/etc/nginx/conf.d`\n`/etc/nginx/nginx.conf`\n``/etc/nginx/my `weird` file.conf``\n"
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != wantMulti {
			t.Fatalf("multi selection prompt = %q, want %q", got, wantMulti)
		}

		// Empty folder path and no selection -> empty prompt.
		empty := &sftpView{}
		if got := formatAIFilePrompt(sftpAskAIPaths(empty)); got != "" {
			t.Fatalf("empty view prompt = %q, want empty", got)
		}
	})

	t.Run("remote GBK filename decoding", func(t *testing.T) {
		rawDir, err := charset.EncodeFilename("/srv/配置", "GBK")
		if err != nil {
			t.Fatalf("EncodeFilename dir: %v", err)
		}
		rawName, err := charset.EncodeFilename("日志 2026.log", "GBK")
		if err != nil {
			t.Fatalf("EncodeFilename name: %v", err)
		}
		view := &sftpView{
			local: false,
			sftpFolder: sftpFolder{
				path:             rawDir,
				filenameEncoding: "GBK",
				rows: []*sftpRow{
					{entry: sftpclient.Entry{Name: rawName, Mode: 0o644}, selected: true},
				},
			},
		}
		want := "`/srv/配置/日志 2026.log` "
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != want {
			t.Fatalf("GBK decoded prompt = %q, want %q", got, want)
		}
	})

	t.Run("local path uses native filepath join", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "My Docs")
		view := &sftpView{
			local: true,
			lfolder: sftpFolder{
				path: dir,
				rows: []*sftpRow{
					{entry: sftpclient.Entry{Name: "report 2026.txt", Mode: 0o644}, selected: true},
				},
			},
		}
		want := "`" + filepath.Join(dir, "report 2026.txt") + "` "
		if got := formatAIFilePrompt(sftpAskAIPaths(view)); got != want {
			t.Fatalf("local prompt = %q, want %q", got, want)
		}
	})
}

func TestSFTPMenuAskAISidebarHeadless(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	// Start in Agent mode with no model configured and history open to verify
	// Ask AI preserves mode, stays enabled without a model, and exits history.
	state.setAIMode(agent.ModeAgent)
	state.ai.panel.history = true
	state.setAIPanelOpen(false)

	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	clickAskAI := func() {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		askHit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuAskAI)
		if !ok || askHit.Disabled {
			t.Fatalf("expected enabled painted Ask AI menu row, got ok=%v disabled=%v", ok, askHit.Disabled)
		}
		if err := driver.Click(askHit.Bounds.X+askHit.Bounds.Width/2, askHit.Bounds.Y+askHit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Single file right-click.
	view.sftpFolder.clearSelection()
	notesTarget := clickSFTPRow(t, state, view, "notes.txt")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: notesTarget})
	clickAskAI()

	if !state.aiPanelVisible() {
		t.Fatal("AI panel did not open after clicking Ask AI on a file")
	}
	if state.ai.panel.history {
		t.Fatal("AI panel stayed in history view after clicking Ask AI")
	}
	if state.ai.mode != agent.ModeAgent {
		t.Fatalf("AI mode = %v, want preserved %v", state.ai.mode, agent.ModeAgent)
	}
	if state.ai.run != nil || len(state.ai.items) != 0 {
		t.Fatalf("Ask AI must not auto-send: run=%v items=%d", state.ai.run != nil, len(state.ai.items))
	}
	if got := state.ai.input.String(); got != "`/home/test/notes.txt` " {
		t.Fatalf("AI input after single file = %q, want %q", got, "`/home/test/notes.txt` ")
	}
	if gotFocus := driver.Snapshot().Focused; gotFocus != hitAIInput {
		t.Fatalf("headless focus = %v, want %v (hitAIInput)", gotFocus, hitAIInput)
	}

	// 2. Single folder right-click (reset input first).
	state.ai.input = text.Editor{}
	view.sftpFolder.clearSelection()
	docsTarget := clickSFTPRow(t, state, view, "docs")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: docsTarget})
	clickAskAI()
	if got := state.ai.input.String(); got != "`/home/test/docs` " {
		t.Fatalf("AI input after single folder = %q, want %q", got, "`/home/test/docs` ")
	}

	// 3. Multi-selection (folder + file).
	state.ai.input = text.Editor{}
	view.sftpFolder.clearSelection()
	docsTarget = clickSFTPRow(t, state, view, "docs")
	clickSFTPRow(t, state, view, "notes.txt")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: docsTarget})
	clickAskAI()
	wantMulti := "`/home/test/docs`\n`/home/test/notes.txt`\n"
	if got := state.ai.input.String(); got != wantMulti {
		t.Fatalf("AI input after multi-selection = %q, want %q", got, wantMulti)
	}
	if state.ai.run != nil || len(state.ai.items) != 0 {
		t.Fatal("multi-selection Ask AI must not auto-send")
	}

	// 4. Blank-area right-click carries current directory path.
	state.ai.input = text.Editor{}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitSFTPListBackground})
	clickAskAI()
	if got := state.ai.input.String(); got != "`/home/test` " {
		t.Fatalf("AI input after blank-area click = %q, want %q", got, "`/home/test` ")
	}
}

func TestSFTPMenuAskAIPreservesDraftWithMidCaretAndSelection(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.ai.input = *text.NewEditor("请帮我排查这个配置问题")
	// Select a middle span so any naive Insert would overwrite the draft.
	state.ai.input.SetSelection(text.Range{Start: 2, End: 6})

	clickSFTPRow(t, state, view, "notes.txt")
	state.chooseSFTPMenu(hitSFTPMenuAskAI)

	want := "请帮我排查这个配置问题\n\n`/home/test/notes.txt` "
	if got := state.ai.input.String(); got != want {
		t.Fatalf("AI input with mid-selection draft = %q, want %q", got, want)
	}

	// When existing draft already ends with a single newline (e.g. multi-select),
	// a follow-up insert separates cleanly without triple newlines.
	state.ai.input = *text.NewEditor("`/home/test/docs`\n`/home/test/notes.txt`\n")
	state.ai.input.MoveTo(3, false)
	view.sftpFolder.clearSelection()
	clickSFTPRow(t, state, view, "docs")
	state.chooseSFTPMenu(hitSFTPMenuAskAI)

	wantSecond := "`/home/test/docs`\n`/home/test/notes.txt`\n\n`/home/test/docs` "
	if got := state.ai.input.String(); got != wantSecond {
		t.Fatalf("AI input after newline-terminated draft = %q, want %q", got, wantSecond)
	}
}

func TestSFTPMenuAskAIRemoteVsLocalMentionIsolation(t *testing.T) {
	state, sessionB, _, _ := openTestSFTP(t)
	viewB := sessionB.files
	sessionB.Title = "prod-beta"
	sessionB.Mention = "prod-beta"

	// Add a second live session A and lock AI target to A.
	state.openLocalTerminal()
	sessionA, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || sessionA.ID == sessionB.ID {
		t.Fatalf("failed to create distinct second session")
	}
	sessionA.Title = "local-alpha"
	sessionA.Mention = "local-alpha"
	state.ai.targetSet = true
	state.ai.target = state.aiSessionInfo(sessionA)

	// Switch active session back to B while target remains locked to A.
	state.activeSessionID = sessionB.ID

	// 1. Remote file in session B -> prepends @prod-beta without changing locked target.
	viewB.sftpFolder.clearSelection()
	clickSFTPRow(t, state, viewB, "notes.txt")
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	wantRemote := "@prod-beta `/home/test/notes.txt` "
	if got := state.ai.input.String(); got != wantRemote {
		t.Fatalf("remote cross-session prompt = %q, want %q", got, wantRemote)
	}
	if state.aiTarget().ID != sessionHandle(sessionA.ID) {
		t.Fatalf("locked AI target changed to %q, want %q", state.aiTarget().ID, sessionHandle(sessionA.ID))
	}

	// 2. Toggle session B's side panel to Local pane -> local file must NOT carry @prod-beta.
	state.ai.input = text.Editor{}
	dir := localFixture(t)
	openLocalPane(t, state, sessionB, dir)
	waitLocalRows(t, state, viewB, 3)
	clickSFTPLocalRow(t, state, viewB, "report.txt")
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	wantLocal := "`" + filepath.Join(dir, "report.txt") + "` "
	if got := state.ai.input.String(); got != wantLocal {
		t.Fatalf("SSH local-pane prompt = %q, want %q (must not carry remote @mention)", got, wantLocal)
	}

	// 3. Local-only terminal session C (with target still locked to A) -> carries @local-gamma.
	state.openLocalTerminal()
	state.ai.input = text.Editor{}
	state.ai.targetSet = true
	state.ai.target = state.aiSessionInfo(sessionA)
	sessionC, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("failed to open local-only session C")
	}
	sessionC.Title = "local-gamma"
	sessionC.Mention = "local-gamma"
	sessionC.files = &sftpView{
		local:     true,
		localOnly: true,
		lfolder: sftpFolder{
			path: dir,
			rows: []*sftpRow{
				{entry: sftpclient.Entry{Name: "report.txt", Mode: 0o644}, selected: true},
			},
		},
	}
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	wantLocalOnly := "@local-gamma `" + filepath.Join(dir, "report.txt") + "` "
	if got := state.ai.input.String(); got != wantLocalOnly {
		t.Fatalf("local-only session prompt = %q, want %q", got, wantLocalOnly)
	}
}

func TestSFTPMenuAskAIFocusAcrossAllPresentationModes(t *testing.T) {
	t.Run("drawer mode on narrow window", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		view := session.files
		state.setAIPanelOpen(false)
		driver := modalEventDriverSize(t, state, 680, 700)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		clickSFTPRow(t, state, view, "notes.txt")
		state.chooseSFTPMenu(hitSFTPMenuAskAI)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if state.ai.panel.mode != aiPanelDrawer {
			t.Fatalf("panel mode = %v, want aiPanelDrawer", state.ai.panel.mode)
		}
		if got := driver.Snapshot().Focused; got != hitAIInput {
			t.Fatalf("drawer focus = %v, want %v", got, hitAIInput)
		}
	})

	t.Run("detached assistant window", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
			state, _, _ := newModuleWindowTestState(t, application)
			state.setAIPanelOpen(true)
			if !state.detachSidePanelAt(sidePanelAssistant, nil) {
				t.Fatal("failed to detach assistant panel")
			}
			win := state.moduleWindows.panels[sidePanelAssistant]
			if win == nil || win.closed {
				t.Fatal("detached assistant window not recorded")
			}
			view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatalf("headless.Open detached assistant: %v", err)
			}
			defer view.Close()
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}

			// Trigger Ask AI while detached assistant is already open.
			sftp := &sftpView{
				local: false,
				sftpFolder: sftpFolder{
					path: "/var/log",
					rows: []*sftpRow{
						{entry: sftpclient.Entry{Name: "syslog", Mode: 0o644}, selected: true},
					},
				},
			}
			state.aiAskAboutSFTP(nil, sftp)
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
			if got := state.ai.input.String(); got != "`/var/log/syslog` " {
				t.Fatalf("detached AI input = %q, want %q", got, "`/var/log/syslog` ")
			}
			if got := view.Snapshot().Focused; got != hitAIInput {
				t.Fatalf("detached assistant focus = %v, want %v", got, hitAIInput)
			}
		})
	})

	t.Run("detached assistant dismisses narrow modal files drawer", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
			state, _, _ := newModuleWindowTestState(t, application)
			state.openLocalTerminal()
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("failed to open local terminal session")
			}
			dir := localFixture(t)
			session.files = &sftpView{
				local:     true,
				localOnly: true,
				lfolder: sftpFolder{
					path: dir,
					rows: []*sftpRow{
						{entry: sftpclient.Entry{Name: "report.txt", Mode: 0o644}, selected: true},
					},
				},
			}
			state.showFilesPanel(session)
			state.setAIPanelOpen(true)
			if !state.detachSidePanelAt(sidePanelAssistant, nil) {
				t.Fatal("failed to detach assistant panel")
			}
			win := state.moduleWindows.panels[sidePanelAssistant]
			if win == nil || win.closed {
				t.Fatal("detached assistant window not recorded")
			}
			detachedView, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatalf("headless.Open detached assistant: %v", err)
			}
			defer detachedView.Close()
			if err := detachedView.Frame(); err != nil {
				t.Fatal(err)
			}

			// Narrow main window forces sidePanelFiles into a modal drawer.
			mainDriver := modalEventDriverSize(t, state, 680, 700)
			if err := mainDriver.Paint(); err != nil {
				t.Fatal(err)
			}
			if !state.filesPanelShown() || state.workspaceDockPlan(state.deck.ActiveWorkspace(), state.viewport).docked(sidePanelFiles) {
				t.Fatal("expected files panel to be open as a narrow modal drawer")
			}

			state.aiAskAboutSFTP(session, session.files)
			if err := mainDriver.Paint(); err != nil {
				t.Fatal(err)
			}
			if err := detachedView.Frame(); err != nil {
				t.Fatal(err)
			}
			if state.filesPanelShown() {
				t.Fatal("narrow modal files drawer must be dismissed when Ask AI opens detached assistant")
			}
			want := "`" + filepath.Join(dir, "report.txt") + "` "
			if !strings.HasSuffix(state.ai.input.String(), want) {
				t.Fatalf("detached assistant input = %q, want suffix %q", state.ai.input.String(), want)
			}
			if got := detachedView.Snapshot().Focused; got != hitAIInput {
				t.Fatalf("detached assistant focus = %v, want %v", got, hitAIInput)
			}
		})
	})
}

func TestSFTPMenuAskAIFocusInputDoesNotLeakAcrossReopen(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.setAIPanelOpen(false)

	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// Arm focusInput via Ask AI, then close the panel before any paint consumes it.
	clickSFTPRow(t, state, view, "notes.txt")
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	if !state.ai.panel.focusInput {
		t.Fatal("expected openAIPanelWith to arm focusInput")
	}
	state.setAIPanelOpen(false)
	if state.ai.panel.focusInput {
		t.Fatal("setAIPanelOpen(false) must clear pending focusInput")
	}

	// Reopening via ordinary toggleAIPanel must not steal focus to hitAIInput.
	state.toggleAIPanel()
	if state.ai.panel.focusInput {
		t.Fatal("ordinary toggleAIPanel open must leave focusInput false")
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got == hitAIInput {
		t.Fatalf("ordinary toggleAIPanel unexpectedly stole focus to hitAIInput (%v)", got)
	}

	// Also ensure an ordinary setAIPanelOpen(true) clears a stale focusInput
	// even when the panel is already open.
	state.ai.panel.focusInput = true
	state.setAIPanelOpen(true)
	if state.ai.panel.focusInput {
		t.Fatal("setAIPanelOpen(true) must clear stale focusInput")
	}
}

func TestSFTPWorkspaceMenuAskAIAndDetachedRaise(t *testing.T) {
	state, source, w, localTab, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
	source.Title = "prod-web"
	source.Mention = "prod-web"
	state.setActiveSection(sectionSFTP)
	state.setAIPanelOpen(false)

	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// 1. Borrowed remote tab in sectionSFTP: windowMenuRows includes hitSFTPMenuAskAI,
	// clicking it opens section AI card, prepends @prod-web, and focuses hitAIInput.
	w.setActiveSide(1)
	idx := rowIndexOnSide(t, w, 1, "notes.txt")
	remoteTab.folder().selectRow(idx, 0)
	w.markSideSelectionChanged(1)
	rows := w.windowMenuRows()
	foundAsk := false
	for i := range rows.count {
		if entry := rows.entry(i); !entry.separator && entry.item.ID == hitSFTPMenuAskAI {
			if entry.item.Disabled {
				t.Fatal("hitSFTPMenuAskAI should not be disabled in dual-pane workspace")
			}
			foundAsk = true
			break
		}
	}
	if !foundAsk {
		t.Fatal("dual-pane windowMenuRows missing hitSFTPMenuAskAI")
	}

	w.clickFileMenuAction(hitSFTPMenuAskAI)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.aiPanelVisible() {
		t.Fatal("AI panel did not open from dual-pane SFTP workspace")
	}
	if state.ai.panel.mode != aiPanelSection {
		t.Fatalf("AI panel mode on sectionSFTP = %v, want aiPanelSection", state.ai.panel.mode)
	}
	wantBorrowed := "@prod-web `/home/test/notes.txt` "
	if got := state.ai.input.String(); got != wantBorrowed {
		t.Fatalf("borrowed remote tab prompt = %q, want %q", got, wantBorrowed)
	}
	if got := driver.Snapshot().Focused; got != hitAIInput {
		t.Fatalf("sectionSFTP AI focus = %v, want %v", got, hitAIInput)
	}
	if state.ai.run != nil || len(state.ai.items) != 0 {
		t.Fatal("dual-pane Ask AI must not auto-send")
	}

	// 2. Local tab in dual-pane workspace: clean local path, no @mention.
	state.ai.input = text.Editor{}
	w.setActiveSide(0)
	localIdx := rowIndexOnSide(t, w, 0, "local.yml")
	localTab.folder().selectRow(localIdx, 0)
	w.markSideSelectionChanged(0)
	w.clickFileMenuAction(hitSFTPMenuAskAI)
	wantLocal := "`" + filepath.Join(localDir, "local.yml") + "` "
	if got := state.ai.input.String(); got != wantLocal {
		t.Fatalf("dual-pane local tab prompt = %q, want %q", got, wantLocal)
	}

	// 3. Standalone remote tab (sourceSessionID == 0, opened from Host Picker): no @mention.
	remoteB := &workbenchSFTPRemote{
		cwd: "/srv/b",
		entries: map[string][]os.FileInfo{
			"/srv/b": {workbenchFileInfo{name: "app.yaml", size: 12, mode: 0o644}},
		},
		files: map[string][]byte{},
	}
	fakeB := &fakeConn{sftp: remoteB}
	fakeB.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	hostB := Host{ID: 303, CatalogID: "h-standalone", Label: "standalone-b", Protocol: protocolSSH, Address: "10.0.0.33", Port: 22, User: "root"}
	state.hosts = append(state.hosts, hostB)
	state.options.Dial = func(sshconn.Config) Connection { return fakeB }
	tabB := w.openRemoteTabFromHost(1, hostB, "", false)
	waitSFTPWorkspace(t, state, func() bool {
		return tabB.view.worker != nil && !tabB.view.busy && len(tabB.folder().rows) == 1
	})
	state.ai.input = text.Editor{}
	w.setActiveSide(1)
	tabB.folder().selectRow(0, 0)
	w.clickFileMenuAction(hitSFTPMenuAskAI)
	if got := state.ai.input.String(); got != "`/srv/b/app.yaml` " {
		t.Fatalf("standalone remote tab prompt = %q, want %q", got, "`/srv/b/app.yaml` ")
	}
	if strings.Contains(state.ai.input.String(), "@") {
		t.Fatalf("standalone remote tab unexpectedly added @mention: %q", state.ai.input.String())
	}
	tabB.view.worker.Close()

	// 4. Detached SFTP workspace window raises main window when AI is docked in main.
	t.Run("detached SFTP workspace raises main window", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
			dState, _, _ := newModuleWindowTestState(t, application)
			raised := 0
			dState.options.Raise = func() { raised++ }
			if !dState.detachSFTPWorkspaceAt(nil) {
				t.Fatal("failed to detach SFTP workspace")
			}
			dw := dState.sftpWorkspace
			dLocalTab := dw.visibleTabOn(0)
			if dLocalTab == nil || !dLocalTab.isLocal() {
				t.Fatal("detached SFTP workspace missing local tab on side 0")
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "detached.txt"), []byte("ok"), 0o600); err != nil {
				t.Fatal(err)
			}
			dw.navigateTab(dLocalTab, dir)
			waitSFTPWorkspace(t, dState, func() bool {
				return dLocalTab.pendingLocal == "" && dLocalTab.folder().path == dir && len(dLocalTab.folder().rows) == 1
			})
			dw.setActiveSide(0)
			dLocalTab.folder().selectRow(0, 0)
			dw.clickFileMenuAction(hitSFTPMenuAskAI)
			if raised != 1 {
				t.Fatalf("main window Raise count from detached SFTP window = %d, want 1", raised)
			}
			want := "`" + filepath.Join(dir, "detached.txt") + "` "
			if got := dState.ai.input.String(); got != want {
				t.Fatalf("detached SFTP workspace prompt = %q, want %q", got, want)
			}
			if !dState.aiPanelVisible() {
				t.Fatal("detached SFTP workspace did not open docked AI panel")
			}
		})
	})
}

func TestSFTPMenuAskAIHiddenWhenElevated(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.elevated = true
	state.setAIPanelOpen(false)
	state.ai.input = *text.NewEditor("untouched")

	// Hidden on blank-area menu and on selection menu.
	if sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuAskAI] {
		t.Fatal("elevated mode should hide hitSFTPMenuAskAI on blank menu")
	}
	clickSFTPRow(t, state, view, "notes.txt")
	if sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuAskAI] {
		t.Fatal("elevated mode should hide hitSFTPMenuAskAI on selection menu")
	}

	// Direct calls must also be no-ops in elevated mode.
	state.aiAskAboutSFTP(session, view)
	state.openAIPanelWith("should not appear")
	if state.aiPanelVisible() {
		t.Fatal("elevated mode must not open AI panel")
	}
	if got := state.ai.input.String(); got != "untouched" {
		t.Fatalf("elevated mode mutated AI input to %q, want %q", got, "untouched")
	}
}

func TestSFTPMenuAskAILiteralPathsKeepRequestReferencesClean(t *testing.T) {
	model := &scriptedModel{
		turn: func(int, llm.Request) []llm.Event { return textTurn("ok") },
	}
	state, _ := assistantTestSession(t, model)
	primaryID := state.sessions[0].ID
	state.sessions[0].Title = "primary"
	state.sessions[0].Mention = "primary"

	addNamedTerminal := func(name, screenLine string) uint32 {
		t.Helper()
		state.openLocalTerminal()
		s, ok := state.sessionByIDPointer(state.activeSessionID)
		if !ok {
			t.Fatalf("failed to open terminal %q", name)
		}
		s.Title = name
		s.Mention = name
		if old := s.term.shell; old != nil {
			old.Close()
		}
		s.term.shell = &fakeShell{}
		s.term.live = true
		s.term.ended = false
		s.term.screen.Write([]byte(screenLine + "\r\n"))
		return s.ID
	}
	prodID := addNamedTerminal("prod", "SECRET_PROD_TERMINAL_OUTPUT")
	dbID := addNamedTerminal("db", "SECRET_DB_TERMINAL_OUTPUT")
	stagingID := addNamedTerminal("staging", "STAGING_TERMINAL_OUTPUT")

	primary, ok := state.sessionByIDPointer(primaryID)
	if !ok {
		t.Fatal("primary session disappeared")
	}

	// Register a note matching @note:ops so we also verify note paths stay literal.
	state.notes.list = append(state.notes.list, savedNote{ID: "note-ops-1", Title: "ops", Body: "SECRET_OPS_NOTE_BODY"})

	// Keep the primary session active and unlocked.
	state.activeSessionID = primary.ID
	state.activeSection = sectionTerminal

	// 1. Single path containing /@prod/ and /@note:ops/ -> zero spurious references.
	primary.files = &sftpView{
		local: false,
		sftpFolder: sftpFolder{
			path: "/srv/@prod/@note:ops",
			rows: []*sftpRow{
				{entry: sftpclient.Entry{Name: "nginx.conf", Mode: 0o644}, selected: true},
			},
		},
	}
	state.ai.input = text.Editor{}
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	singleDraft := state.ai.input.String()
	if singleDraft != "`/srv/@prod/@note:ops/nginx.conf` " {
		t.Fatalf("single path draft = %q, want %q", singleDraft, "`/srv/@prod/@note:ops/nginx.conf` ")
	}
	if refs := state.aiRequestReferences(singleDraft); len(refs) != 0 {
		t.Fatalf("single path attached unrelated session references: %+v", refs)
	}
	if noteRefs := state.aiNoteReferences(singleDraft); len(noteRefs) != 0 {
		t.Fatalf("single path attached unrelated note references: %+v", noteRefs)
	}

	// Sending the single-path draft must not attach prod's terminal output or note body.
	state.ai.mode = agent.ModeAsk
	state.aiSend()
	pumpUntil(t, state, "single path request finishes", func() bool { return state.ai.run == nil })
	model.mu.Lock()
	if len(model.requests) != 1 {
		model.mu.Unlock()
		t.Fatalf("sent requests = %d, want 1", len(model.requests))
	}
	req0 := model.requests[0]
	model.mu.Unlock()
	for _, msg := range req0.Messages {
		if strings.Contains(msg.Text, "SECRET_PROD_TERMINAL_OUTPUT") {
			t.Fatalf("single path request leaked @prod terminal output: %q", msg.Text)
		}
		if strings.Contains(msg.Text, "SECRET_OPS_NOTE_BODY") {
			t.Fatalf("single path request leaked @note:ops content: %q", msg.Text)
		}
	}

	// 2. Multiple paths containing /@prod/, /@db/, and backticks around @prod,
	// combined with an intentional external @staging mention -> ONLY staging resolves.
	primary.files = &sftpView{
		local: false,
		sftpFolder: sftpFolder{
			path: "/srv",
			rows: []*sftpRow{
				{entry: sftpclient.Entry{Name: "@prod/nginx.conf", Mode: 0o644}, selected: true},
				{entry: sftpclient.Entry{Name: "@db/my.cnf", Mode: 0o644}, selected: true},
				{entry: sftpclient.Entry{Name: "`@prod`/override.conf", Mode: 0o644}, selected: true},
			},
		},
	}
	state.ai.input = text.Editor{}
	state.ai.targetSet = false
	state.chooseSFTPMenu(hitSFTPMenuAskAI)
	state.ai.input.Insert("compare with @staging")
	multiDraft := state.ai.input.String()

	refs := state.aiRequestReferences(multiDraft)
	if len(refs) != 1 || refs[0].ID != sessionHandle(stagingID) {
		t.Fatalf("multi path references = %+v, want only staging (%s) and never prod (%s)/db (%s)",
			refs, sessionHandle(stagingID), sessionHandle(prodID), sessionHandle(dbID))
	}

	state.aiSend()
	pumpUntil(t, state, "multi path request finishes", func() bool { return state.ai.run == nil })
	model.mu.Lock()
	if len(model.requests) != 2 {
		model.mu.Unlock()
		t.Fatalf("sent requests = %d, want 2", len(model.requests))
	}
	req1 := model.requests[1]
	model.mu.Unlock()
	lastUser := ""
	for _, msg := range req1.Messages {
		if msg.Role == llm.RoleUser {
			lastUser = msg.Text
		}
	}
	if !strings.Contains(lastUser, "STAGING_TERMINAL_OUTPUT") {
		t.Fatalf("intentional external @staging mention was not attached: %q", lastUser)
	}
	if strings.Contains(lastUser, "SECRET_PROD_TERMINAL_OUTPUT") || strings.Contains(lastUser, "SECRET_DB_TERMINAL_OUTPUT") {
		t.Fatalf("multi path request leaked unrelated terminal output: %q", lastUser)
	}

	// 3. Fenced code blocks containing inline backticks of the same length on an
	// interior line must only close on a standalone closing fence line (or EOF).
	names := state.mentionNames(nil)
	if got := findMentions("```\ncode ``` here\n@prod\n```\n@staging", names); len(got) != 1 || got[0] != stagingID {
		t.Fatalf("closed fence with inline backticks mentions = %v, want [%d]", got, stagingID)
	}
	if got := findMentions("```\ncode ``` here\n@prod\n", names); len(got) != 0 {
		t.Fatalf("unclosed fence with inline backticks mentions = %v, want empty", got)
	}
	if got := findMentions("````/srv/```@prod```/a```` @staging", names); len(got) != 1 || got[0] != stagingID {
		t.Fatalf("inline 4-backtick path mentions = %v, want [%d]", got, stagingID)
	}
}

func TestSFTPMenuAskAIPreservedDraftBacktickKeepsRequestReferencesClean(t *testing.T) {
	model := &scriptedModel{
		turn: func(int, llm.Request) []llm.Event { return textTurn("ok") },
	}
	state, _ := assistantTestSession(t, model)
	primaryID := state.sessions[0].ID
	state.sessions[0].Title = "primary"
	state.sessions[0].Mention = "primary"
	addNamedTerminal := func(name, output string) uint32 {
		t.Helper()
		state.openLocalTerminal()
		s, ok := state.sessionByIDPointer(state.activeSessionID)
		if !ok {
			t.Fatalf("failed to open terminal %q", name)
		}
		s.Title, s.Mention = name, name
		if old := s.term.shell; old != nil {
			old.Close()
		}
		s.term.shell = &fakeShell{}
		s.term.live, s.term.ended = true, false
		s.term.screen.Write([]byte(output + "\r\n"))
		return s.ID
	}
	prodID := addNamedTerminal("prod", "SECRET_PROD_TERMINAL_OUTPUT")
	stagingID := addNamedTerminal("staging", "STAGING_TERMINAL_OUTPUT")
	primary, ok := state.sessionByIDPointer(primaryID)
	if !ok {
		t.Fatal("primary session disappeared")
	}
	state.activeSessionID = primary.ID
	state.activeSection = sectionTerminal
	state.ai.mode = agent.ModeAsk
	state.notes.list = append(state.notes.list, savedNote{ID: "note-ops-1", Title: "ops", Body: "SECRET_OPS_NOTE_BODY"})
	paths := []sftpRow{
		{entry: sftpclient.Entry{Name: "@prod/nginx.conf", Mode: 0o644}},
		{entry: sftpclient.Entry{Name: "@note:ops/config", Mode: 0o644}},
		{entry: sftpclient.Entry{Name: "@prod/other.conf", Mode: 0o644}},
	}
	for _, tc := range []struct {
		name, draft, generated string
		count                  int
		external               bool
	}{
		{name: "single path", draft: "保留草稿 `", generated: "`/srv/@prod/nginx.conf` ", count: 1},
		{name: "single path and intentional mention", draft: "保留草稿 `", generated: "`/srv/@prod/nginx.conf` ", count: 1, external: true},
		{name: "multiple paths", draft: "保留草稿 `", generated: "`/srv/@prod/nginx.conf`\n`/srv/@note:ops/config`\n`/srv/@prod/other.conf`\n", count: 3},
		{name: "multiple paths and intentional mention", draft: "保留草稿 `", generated: "`/srv/@prod/nginx.conf`\n`/srv/@note:ops/config`\n`/srv/@prod/other.conf`\n", count: 3, external: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary.files = &sftpView{
				local: false,
				sftpFolder: sftpFolder{
					path: "/srv",
					rows: projectSFTPRows(nil, append([]sftpRow(nil), paths...)),
				},
			}
			for i := 0; i < tc.count; i++ {
				primary.files.sftpFolder.rows[i].selected = true
			}
			state.ai.input = *text.NewEditor(tc.draft)
			state.ai.input.MoveTo(1, false)
			state.chooseSFTPMenu(hitSFTPMenuAskAI)
			if tc.external {
				state.ai.input.Insert("@staging")
			}
			draft := state.ai.input.String()
			want := tc.draft + "\n\n" + tc.generated
			if tc.external {
				want += "@staging"
			}
			if draft != want {
				t.Fatalf("draft = %q, want %q", draft, want)
			}
			var wantIDs []uint32
			if tc.external {
				wantIDs = []uint32{stagingID}
			}
			if got := findMentions(draft, state.mentionNames(nil)); len(got) != len(wantIDs) || len(got) != 0 && got[0] != wantIDs[0] {
				t.Fatalf("mentions = %v, want %v (prod %d)", got, wantIDs, prodID)
			}
			refs := state.aiRequestReferences(draft)
			if len(refs) != len(wantIDs) || len(refs) != 0 && refs[0].ID != sessionHandle(wantIDs[0]) {
				t.Fatalf("request references = %+v, want IDs %v (prod %d)", refs, wantIDs, prodID)
			}
			if refs := state.aiNoteReferences(draft); len(refs) != 0 {
				t.Fatalf("path attached note references: %+v", refs)
			}
			model.mu.Lock()
			before := len(model.requests)
			model.mu.Unlock()
			if !state.aiSend() {
				t.Fatal("failed to send draft")
			}
			pumpUntil(t, state, "preserved draft request finishes", func() bool { return state.ai.run == nil })
			model.mu.Lock()
			count := len(model.requests)
			if count != before+1 {
				model.mu.Unlock()
				t.Fatalf("sent requests = %d, want %d", count, before+1)
			}
			req := model.requests[before]
			model.mu.Unlock()
			var sent string
			for _, msg := range req.Messages {
				if msg.Role == llm.RoleUser {
					sent = msg.Text
				}
			}
			for _, secret := range []string{"SECRET_PROD_TERMINAL_OUTPUT", "SECRET_OPS_NOTE_BODY"} {
				if strings.Contains(sent, secret) {
					t.Fatalf("request leaked %q: %q", secret, sent)
				}
			}
			if got := strings.Contains(sent, "STAGING_TERMINAL_OUTPUT"); got != tc.external {
				t.Fatalf("request attached intentional staging = %v, want %v: %q", got, tc.external, sent)
			}
		})
	}
}

func TestAIMarkdownMentionParagraphBoundaries(t *testing.T) {
	names := []mentionName{{name: "prod", session: 1}, {name: "staging", session: 2}}
	for _, tc := range []struct {
		message string
		want    []uint32
	}{
		{message: "`unmatched\n@prod", want: []uint32{1}},
		{message: "`unmatched\n\n`/srv/@prod/nginx.conf` @staging", want: []uint32{2}},
		{message: "`unmatched\n \t\n@prod `literal @staging`", want: []uint32{1}},
		{message: "`unmatched\r\n\t\r\n@prod", want: []uint32{1}},
		{message: "`unmatched\r\r@prod", want: []uint32{1}},
		{message: "`code\n@prod` @staging", want: []uint32{2}},
		{message: "``code\n@prod`` @staging", want: []uint32{2}},
		{message: "``code\n\n@prod`` @staging", want: []uint32{1, 2}},
		{message: "```\n\n@prod\n```\n@staging", want: []uint32{2}},
		{message: "```\n\n@prod", want: nil},
	} {
		t.Run(tc.message, func(t *testing.T) {
			got := findMentions(tc.message, names)
			if len(got) != len(tc.want) {
				t.Fatalf("mentions = %v, want %v", got, tc.want)
			}
			for i, id := range got {
				if id != tc.want[i] {
					t.Fatalf("mentions = %v, want %v", got, tc.want)
				}
			}
		})
	}
	// Note references share the same Markdown scanner as terminal mentions.
	if got := noteReferenceWords("`unmatched\n\n`/srv/@note:ops/config` @note:tag:external"); len(got) != 1 || got[0] != "note:tag:external" {
		t.Fatalf("note references = %v, want only external", got)
	}
	if got := noteReferenceWords("`unmatched\n\n@note:ops"); len(got) != 1 || got[0] != "note:ops" {
		t.Fatalf("note reference in next paragraph = %v, want note:ops", got)
	}
}

func TestSFTPMenuAskAIDetachedFilesSidebarResolvesPersistentTarget(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		model := &scriptedModel{
			turn: func(int, llm.Request) []llm.Event { return textTurn("ok") },
		}
		state, _, _ := newModuleWindowTestState(t, application)
		state.post = nil
		state.options.Post = nil
		state.options.Invalidate = func() {}
		state.options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
		state.options.AIProvider = func(store.Provider) llm.Provider { return model }
		db, err := state.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveProvider(store.Provider{ID: "p", Name: "test", Kind: store.KindOpenAI, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.SetDefaultModel("p", "m"); err != nil {
			t.Fatal(err)
		}
		state.reloadAI()

		// Create session A (main window) and session B (detached Files sidebar).
		state.openLocalTerminal()
		sessionAID := state.activeSessionID
		state.openLocalTerminal()
		sessionBID := state.activeSessionID
		if sessionBID == sessionAID {
			t.Fatal("failed to open distinct session B")
		}
		sessionA, ok := state.sessionByIDPointer(sessionAID)
		if !ok {
			t.Fatal("session A not found")
		}
		sessionA.Title = "alpha"
		sessionA.Mention = "alpha"
		if old := sessionA.term.shell; old != nil {
			old.Close()
		}
		sessionA.term.shell = &fakeShell{}
		sessionA.term.live = true
		sessionA.term.ended = false
		sessionA.term.screen.Write([]byte("ALPHA_TERMINAL_OUTPUT\r\n"))

		sessionB, ok := state.sessionByIDPointer(sessionBID)
		if !ok {
			t.Fatal("session B not found")
		}
		sessionB.Title = "beta"
		sessionB.Mention = "beta"
		if old := sessionB.term.shell; old != nil {
			old.Close()
		}
		sessionB.term.shell = &fakeShell{}
		sessionB.term.live = true
		sessionB.term.ended = false
		sessionB.term.screen.Write([]byte("BETA_TERMINAL_OUTPUT\r\n"))
		sessionB.files = &sftpView{
			local: false,
			sftpFolder: sftpFolder{
				path: "/srv/@alpha",
				rows: []*sftpRow{
					{entry: sftpclient.Entry{Name: "hosts", Mode: 0o644}, selected: true},
				},
			},
		}

		// Detach session B's Files sidebar, then switch main window back to A
		// with NO locked assistant target.
		if !state.detachSidePanelForSessionAt(sidePanelFiles, sessionB.ID, nil) {
			t.Fatal("failed to detach Files sidebar for session B")
		}
		filesWin := state.detachedSessionPanel(sidePanelFiles, sessionB.ID)
		if filesWin == nil || filesWin.closed {
			t.Fatal("detached Files window for session B not recorded")
		}
		state.activeSection = sectionTerminal
		state.activeSessionID = sessionA.ID
		state.ai.targetSet = false
		state.ai.target = gate.SessionInfo{}

		// 1. Trigger Ask AI from B's detached Files sidebar while main window stays on A.
		// filesWin.click runs inside withDetachedContext(true, ...) which temporarily
		// swaps activeSessionID to B and reverts it back to A before returning.
		filesWin.click(hitSFTPMenuAskAI)

		if state.activeSessionID != sessionA.ID {
			t.Fatalf("main activeSessionID = %d after detached click, want A (%d)", state.activeSessionID, sessionA.ID)
		}
		wantDraft := "@beta `/srv/@alpha/hosts` "
		if got := state.ai.input.String(); got != wantDraft {
			t.Fatalf("detached Files sidebar prompt = %q, want %q", got, wantDraft)
		}
		if gotTarget := state.aiTarget().ID; gotTarget != sessionHandle(sessionA.ID) {
			t.Fatalf("persistent aiTarget after click = %q, want A (%s)", gotTarget, sessionHandle(sessionA.ID))
		}
		refs := state.aiRequestReferences(state.ai.input.String())
		if len(refs) != 1 || refs[0].ID != sessionHandle(sessionB.ID) {
			t.Fatalf("request references after detached Files Ask AI = %+v, want [B (%s)]", refs, sessionHandle(sessionB.ID))
		}

		// Verify actual request construction attaches B's terminal output (and not a duplicate).
		state.ai.mode = agent.ModeAsk
		state.aiSend()
		pumpUntil(t, state, "detached Files Ask AI request finishes", func() bool { return state.ai.run == nil })
		model.mu.Lock()
		if len(model.requests) != 1 {
			model.mu.Unlock()
			t.Fatalf("sent requests = %d, want 1", len(model.requests))
		}
		req := model.requests[0]
		model.mu.Unlock()
		sentText := ""
		for _, msg := range req.Messages {
			if msg.Role == llm.RoleUser {
				sentText = msg.Text
			}
		}
		if !strings.Contains(sentText, "BETA_TERMINAL_OUTPUT") {
			t.Fatalf("request built from detached Files sidebar did not attach B's context: %q", sentText)
		}

		// 2. Main window on non-terminal section (sectionHosts) with no locked target
		// must also retain @beta from B's detached Files sidebar.
		state.activeSection = sectionHosts
		state.activeSessionID = sessionA.ID
		state.ai.targetSet = false
		state.ai.target = gate.SessionInfo{}
		state.ai.input = text.Editor{}
		filesWin.click(hitSFTPMenuAskAI)
		if got := state.ai.input.String(); got != wantDraft {
			t.Fatalf("sectionHosts + detached Files sidebar prompt = %q, want %q", got, wantDraft)
		}
		if refs := state.aiRequestReferences(state.ai.input.String()); len(refs) != 1 || refs[0].ID != sessionHandle(sessionB.ID) {
			t.Fatalf("sectionHosts request references = %+v, want [B (%s)]", refs, sessionHandle(sessionB.ID))
		}

		// 3. Main window already on B with no locked target must NOT redundantly prefix @beta.
		state.activeSection = sectionTerminal
		state.activeSessionID = sessionB.ID
		state.ai.targetSet = false
		state.ai.target = gate.SessionInfo{}
		state.ai.input = text.Editor{}
		filesWin.click(hitSFTPMenuAskAI)
		wantNoPrefix := "`/srv/@alpha/hosts` "
		if got := state.ai.input.String(); got != wantNoPrefix {
			t.Fatalf("main on B + detached Files sidebar B prompt = %q, want %q", got, wantNoPrefix)
		}
	})
}
