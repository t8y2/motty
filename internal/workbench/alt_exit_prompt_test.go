package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/term"
)

func TestAltScreenExitKeyClearsPromptDirtyForCompletionAndExec(t *testing.T) {
	t.Run("integrated bare gt prompt restores completion after top q", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/project\r\n> ")
		session := &w.state.sessions[0]
		w.state.activeSection = sectionTerminal
		w.state.activeSessionID = session.ID
		w.term.inputGuard.environment = term.InputEnvironment{Charset: "utf8"}

		// Sanity: before top, completion works through inputGuard despite "> ".
		typeTerminalText(w.state, "g")
		w.shell.say("g")
		w.state.Wake()
		if !w.state.completionEligible(session) {
			t.Fatalf("before top: completionEligible = false (ready=%v dirty=%v guard=%v)",
				w.term.promptReady, w.term.promptDirty, w.term.inputGuard.active)
		}

		// Run top -> OSC 133;C -> enter AltScreen -> press q -> leave AltScreen -> OSC 133;D/A/B.
		w.state.typed(session, []byte("top\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?1049hTOP SCREEN")
		w.state.Wake()
		w.tick(100 * time.Millisecond)

		w.state.typed(session, []byte("q"))
		w.shell.say("\x1b[?1049l")
		w.state.Wake()
		w.finishToPrompt()

		if w.term.promptDirty || !w.term.promptReady || !w.term.inputGuard.active {
			t.Fatalf("after top q: dirty=%v ready=%v guard=%v; want false, true, true",
				w.term.promptDirty, w.term.promptReady, w.term.inputGuard.active)
		}

		w.tick(100 * time.Millisecond)
		typeTerminalText(w.state, "g")
		w.shell.say("g")
		w.state.Wake()
		if !w.state.completionEligible(session) {
			t.Fatalf("after top q: completionEligible = false (ready=%v dirty=%v guard=%v)",
				w.term.promptReady, w.term.promptDirty, w.term.inputGuard.active)
		}
	})

	t.Run("unintegrated ssh allows terminal_exec after top q", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		session := &state.sessions[0]
		tr := session.term
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr.integrated = false
		tr.commandReporting = false
		tr.folderIntegrationSeen = false
		tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0

		shell.say("[root@host ~]# ")
		state.Wake()
		now += 100 * time.Millisecond

		state.typed(session, []byte("top\r"))
		shell.say("\x1b[?1049hTOP SCREEN")
		state.Wake()
		now += 100 * time.Millisecond

		state.typed(session, []byte("q"))
		shell.say("\x1b[?1049l\r\n[root@host ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		if tr.promptDirty || tr.execPendingText {
			t.Fatalf("after top q on unintegrated ssh: dirty=%v pendingText=%v; want false, false",
				tr.promptDirty, tr.execPendingText)
		}
		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after top q = %v, %v; want sent", exec, err)
		}
	})

	t.Run("tmux detach chord clears promptDirty and execPendingText", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/project\r\n> ")
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?1049hTMUX")
		w.state.Wake()

		w.state.typed(session, []byte{0x02})
		w.state.typed(session, []byte("d"))
		w.shell.say("\x1b[?1049l")
		w.state.Wake()
		w.finishToPrompt()

		if w.term.promptDirty || w.term.execPendingText || !w.term.promptReady || !w.term.inputGuard.active {
			t.Fatalf("after tmux detach: dirty=%v pendingText=%v ready=%v guard=%v; want false, false, true, true",
				w.term.promptDirty, w.term.execPendingText, w.term.promptReady, w.term.inputGuard.active)
		}
	})

	t.Run("typeahead after q in alt screen stays dirty and pending", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		session := &state.sessions[0]
		tr := session.term
		tr.integrated = false
		tr.commandReporting = false
		tr.folderIntegrationSeen = false
		tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0

		shell.say("[root@host ~]# ")
		state.Wake()
		state.typed(session, []byte("top\r"))
		shell.say("\x1b[?1049hTOP SCREEN")
		state.Wake()

		state.typed(session, []byte("q"))
		state.typed(session, []byte("ls"))
		shell.say("\x1b[?1049l[root@host ~]# ")
		state.Wake()

		if !tr.promptDirty || !tr.execPendingText {
			t.Fatalf("with typeahead after q: dirty=%v pendingText=%v; want true, true",
				tr.promptDirty, tr.execPendingText)
		}
		if _, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "unfinished input") {
			t.Fatalf("beginExec with typeahead after q = %v; want unfinished input error", err)
		}
	})

	t.Run("ctrl-d inside alt screen without leaving stays dirty and pending", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "user@host:~$ ")
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("less file\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?1049hLESS")
		w.state.Wake()

		w.state.typed(session, []byte{0x04})
		if !w.term.promptDirty || !w.term.execPendingText {
			t.Fatalf("while still in alt screen after Ctrl-D: dirty=%v pendingText=%v; want true, true",
				w.term.promptDirty, w.term.execPendingText)
		}
	})

	t.Run("same-chunk alt screen exit and prompt restores inputGuard", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/project\r\n> ")
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("top\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?1049hTOP SCREEN")
		w.state.Wake()

		w.state.typed(session, []byte("q"))
		w.shell.say("\x1b[?1049l\x1b]133;D;0;motty=" + w.term.folderToken + "\x07" +
			folderSyncMarker(session, "A") + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()

		if w.term.promptDirty || w.term.execPendingText || !w.term.promptReady || !w.term.inputGuard.active {
			t.Fatalf("same-chunk exit+prompt: dirty=%v pendingText=%v ready=%v guard=%v; want false, false, true, true",
				w.term.promptDirty, w.term.execPendingText, w.term.promptReady, w.term.inputGuard.active)
		}
	})

	t.Run("typeahead sent before alt screen stays dirty and pending", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		session := &state.sessions[0]
		tr := session.term
		tr.integrated = false
		tr.commandReporting = false
		tr.folderIntegrationSeen = false
		tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0

		shell.say("[root@host ~]# ")
		state.Wake()
		state.typed(session, []byte("sleep 1; top\r"))
		state.typed(session, []byte("ls"))
		shell.say("\x1b[?1049hTOP SCREEN")
		state.Wake()

		state.typed(session, []byte("q"))
		shell.say("\x1b[?1049l\r\n[root@host ~]# ")
		state.Wake()

		if !tr.promptDirty || !tr.execPendingText {
			t.Fatalf("with typeahead before alt screen: dirty=%v pendingText=%v; want true, true",
				tr.promptDirty, tr.execPendingText)
		}
	})

	t.Run("procps top on main screen restores completion after q", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/project\r\n> ")
		session := &w.state.sessions[0]
		w.state.activeSection = sectionTerminal
		w.state.activeSessionID = session.ID
		w.term.inputGuard.environment = term.InputEnvironment{Charset: "utf8"}

		w.state.typed(session, []byte("top\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?1h\x1b=\x1b[?25l\x1b[Htop - 07:04:00")
		w.state.Wake()
		w.tick(100 * time.Millisecond)

		w.state.typed(session, []byte("q"))
		w.shell.say("\x1b[?1l\x1b>\x1b[24;1H\r\n\x1b[?12l\x1b[?25h\x1b[K")
		w.state.Wake()
		w.finishToPrompt()

		if w.term.promptDirty || !w.term.promptReady || !w.term.inputGuard.active {
			t.Fatalf("after procps top q: dirty=%v ready=%v guard=%v; want false, true, true",
				w.term.promptDirty, w.term.promptReady, w.term.inputGuard.active)
		}
		w.tick(100 * time.Millisecond)
		typeTerminalText(w.state, "g")
		w.shell.say("g")
		w.state.Wake()
		if !w.state.completionEligible(session) {
			t.Fatalf("after procps top q: completionEligible = false (ready=%v dirty=%v guard=%v)",
				w.term.promptReady, w.term.promptDirty, w.term.inputGuard.active)
		}
	})

	t.Run("procps top on unintegrated ssh allows terminal_exec after q", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		session := &state.sessions[0]
		tr := session.term
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr.integrated = false
		tr.commandReporting = false
		tr.folderIntegrationSeen = false
		tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0

		shell.say("[root@host ~]# ")
		state.Wake()
		state.typed(session, []byte("top\r"))
		shell.say("\x1b[?1h\x1b=\x1b[?25l\x1b[Htop - 07:04:00")
		state.Wake()

		state.typed(session, []byte("q"))
		shell.say("\x1b[?1l\x1b>\x1b[24;1H\r\n\x1b[?12l\x1b[?25h\x1b[K[root@host ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		if tr.promptDirty || tr.execPendingText {
			t.Fatalf("after procps top q on unintegrated ssh: dirty=%v pendingText=%v; want false, false",
				tr.promptDirty, tr.execPendingText)
		}
		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after procps top q = %v, %v; want sent", exec, err)
		}
	})

	t.Run("integrated busybox top restores inputGuard on next key after quiet", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/project\r\n> ")
		session := &w.state.sessions[0]
		w.state.activeSection = sectionTerminal
		w.state.activeSessionID = session.ID
		w.term.inputGuard.environment = term.InputEnvironment{Charset: "utf8"}

		w.state.typed(session, []byte("top\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[HMem: 100K used")
		w.state.Wake()
		w.state.typed(session, []byte("q"))
		w.shell.say("\r\n")
		w.state.Wake()
		w.finishToPrompt()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		typeTerminalText(w.state, "g")
		w.shell.say("g")
		w.state.Wake()
		if !w.term.inputGuard.active || !w.state.completionEligible(session) {
			t.Fatalf("after busybox top q + quiet: guard=%v eligible=%v; want true, true",
				w.term.inputGuard.active, w.state.completionEligible(session))
		}
	})

	t.Run("cursor show hide redraw split across reads keeps input pending until exit prompt", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		session := &state.sessions[0]
		tr := session.term
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr.integrated = false
		tr.commandReporting = false
		tr.folderIntegrationSeen = false
		tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0

		shell.say("[root@host ~]# ")
		state.Wake()
		state.typed(session, []byte("top\r"))
		shell.say("\x1b[?1h\x1b=\x1b[?25l\x1b[Htop - 07:04:00")
		state.Wake()

		state.typed(session, []byte("q"))

		// Read 1: lone cursor-show redraw while AppCursorKeys/AppKeypad stay on.
		shell.say("\x1b[?25h")
		state.Wake()
		if !tr.promptDirty || !tr.execPendingText {
			t.Fatalf("after lone cursor-show redraw: dirty=%v pendingText=%v; want true, true",
				tr.promptDirty, tr.execPendingText)
		}
		if _, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "unfinished input") {
			t.Fatalf("beginExec after lone cursor-show redraw = %v; want unfinished input error", err)
		}

		// Read 2: cursor hidden again as top keeps redrawing.
		shell.say("\x1b[?25l\x1b[Htop - 07:04:01")
		state.Wake()
		if !tr.promptDirty || !tr.execPendingText {
			t.Fatalf("after cursor-hide redraw: dirty=%v pendingText=%v; want true, true",
				tr.promptDirty, tr.execPendingText)
		}
		if _, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "unfinished input") {
			t.Fatalf("beginExec after cursor-hide redraw = %v; want unfinished input error", err)
		}

		// Read 3: app keys disabled and cursor shown, but prompt has not returned yet.
		shell.say("\x1b[?1l\x1b>\x1b[24;1H\r\n\x1b[?12l\x1b[?25h\x1b[K")
		state.Wake()
		if !tr.promptDirty || !tr.execPendingText {
			t.Fatalf("after exit before prompt returned: dirty=%v pendingText=%v; want true, true",
				tr.promptDirty, tr.execPendingText)
		}
		if _, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "unfinished input") {
			t.Fatalf("beginExec before prompt returned = %v; want unfinished input error", err)
		}

		// Read 4: clean shell prompt returns.
		shell.say("[root@host ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond
		if tr.promptDirty || tr.execPendingText {
			t.Fatalf("after clean prompt returned: dirty=%v pendingText=%v; want false, false",
				tr.promptDirty, tr.execPendingText)
		}
		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo ok"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after clean prompt returned = %v, %v; want sent", exec, err)
		}
	})

	t.Run("typeahead during sleep with hidden cursor spinner stays dirty", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "user@host:~$ ")
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("build\r"))
		w.shell.say(folderSyncMarker(session, "C") + "\x1b[?25lbuilding...")
		w.state.Wake()
		w.state.typed(session, []byte("q"))
		w.shell.say("\x1b[?25h\r\n")
		w.state.Wake()
		w.finishToPrompt()

		if !w.term.promptDirty || w.term.promptReady || w.term.inputGuard.active {
			t.Fatalf("after spinner without app cursor/keypad: dirty=%v ready=%v guard=%v; want true, false, false",
				w.term.promptDirty, w.term.promptReady, w.term.inputGuard.active)
		}
	})
}

// Without OSC 133 the recorder must start the next line at the shell prompt,
// even when top ran on the main screen and never switched buffers (#4360).
func TestCompletionAfterMainScreenExitWithoutIntegration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		split bool
	}{
		{"q during redraw", 0, false},
		{"q after quiet, prompt in next read", 100 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session := &state.sessions[0]
			advance(100 * time.Millisecond)
			state.typed(session, []byte("top\r"))
			shell.say("top\r\n\x1b[?1h\x1b=\x1b[?25l\x1b[Htop - 07:04:00")
			state.Wake()
			advance(tc.delay)
			state.typed(session, []byte("q"))
			exit := "\x1b[?1l\x1b>\x1b[24;1H\r\n\x1b[?25h\x1b[K"
			if tc.split {
				shell.say(exit)
				state.Wake()
				exit = ""
			}
			shell.say(exit + "[root@host ~]# ")
			state.Wake()
			advance(100 * time.Millisecond)

			typeTerminalText(state, "g")
			if state.completionEligible(session) {
				t.Fatal("completion allowed before the shell echoed the prefix")
			}
			shell.say("g")
			state.Wake()
			if !state.completionEligible(session) {
				t.Fatal("no completion for the first echoed prefix after top exited")
			}
		})
	}
}
