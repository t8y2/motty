package workbench

import (
	"strconv"
	"testing"
	"time"

	"motty/internal/cmdhistory"
	"motty/internal/pathcomp"
)

func TestCommandHistoryBeforePathArgument(t *testing.T) {
	for _, command := range []string{"cd", "cat", "less"} {
		t.Run(command, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			state.history.on = true
			want := command + " /tmp/example"
			state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: want}}, "": nil}
			echoShellWithSuggestion(shell, "", "")
			advance(100 * time.Millisecond)
			check := func(prefix string) {
				t.Helper()
				for _, row := range state.completion.list.candidates {
					if row.Text == want && prefix+row.Insert == want {
						return
					}
				}
				t.Fatalf("missing history completion for %q after typing %q", want, prefix)
			}
			if command == "cd" {
				typeTerminalText(state, "c")
				state.Wake()
				check("c")
				typeTerminalText(state, "d")
			} else {
				typeTerminalText(state, command)
			}
			state.Wake()
			check(command)
			// A directory can fill every slot. Its arrival must not evict
			// the matching command, even when the list is rebuilt.
			session.term.folderIntegrationSeen = true
			session.term.promptReturned = true
			session.startDirectory = "/tmp"
			pc := state.pathCompletionFor(session)
			entries := make([]pathcomp.Entry, pathcomp.MaxCandidates)
			for i := range entries {
				entries[i] = pathcomp.Entry{Name: "dir" + strconv.Itoa(i), Dir: true}
			}
			pc.cache["/tmp"] = &pathListing{entries: entries, fetched: true, epoch: session.term.inputGuard.epoch}
			state.completionRebuild(session)
			check(command)
			typeTerminalText(state, " ")
			state.Wake()
			rows := state.completion.list.candidates
			if len(rows) != len(entries) || rows[0].Insert != "dir0/" {
				t.Fatal("expected the directory listing after the space")
			}
			for _, row := range rows {
				if row.Text == want {
					t.Fatal("unexpected history row in path argument")
				}
			}
		})
	}
}
