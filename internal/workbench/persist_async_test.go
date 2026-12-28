package workbench

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// asyncWindow is a window the application drives: its saves are written on a
// goroutine, and what the writer finishes reaches it through a post the test
// drains, as the application's loop does.
func asyncWindow(t *testing.T) (*State, string) {
	t.Helper()
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	state := newTestState(t, options)
	posted := make(chan func(), 1024)
	state.SetPost(func(fn func()) { posted <- fn })
	t.Cleanup(func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	})
	return state, options.StatePath
}

func addHostLabelled(state *State, label string) {
	host := Host{ID: state.nextHostID, Label: label, Address: "h.example.com", User: "me", Port: 22}
	state.nextHostID++
	host.finish()
	state.hosts = append(state.hosts, host)
}

// A burst of changes is written, and the last one is what the store holds.
func TestQueuedSavesLeaveTheNewestStateInTheStore(t *testing.T) {
	state, path := asyncWindow(t)
	addHostLabelled(state, "first")
	for index := 0; index < 100; index++ {
		state.hosts[0].Label = "label " + strings.Repeat("x", index%9)
		state.terminalScrollback = 1000 + index
		state.save()
	}
	state.hosts[0].Label = "the last one"
	state.terminalScrollback = 4321
	state.save()
	state.settleSaves()

	saved, _, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Hosts) != 1 || saved.Hosts[0].Label != "the last one" || saved.TerminalScrollback != 4321 {
		t.Fatalf("the store holds %+v (scrollback %d), not the newest state", saved.Hosts, saved.TerminalScrollback)
	}
}

// A save that asks for its result is written after what was queued before it, so
// neither can overwrite the other.
func TestAResultSaveFollowsWhatWasQueued(t *testing.T) {
	state, path := asyncWindow(t)
	addHostLabelled(state, "queued")
	state.save()
	state.terminalScrollback = 777
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Hosts) != 1 || saved.Hosts[0].Label != "queued" || saved.TerminalScrollback != 777 {
		t.Fatalf("the store holds %+v (scrollback %d)", saved.Hosts, saved.TerminalScrollback)
	}
}

// Closing a window writes what it still has queued before the store closes.
func TestClosingAWindowWritesWhatIsQueued(t *testing.T) {
	state, path := asyncWindow(t)
	addHostLabelled(state, "kept on close")
	state.save()
	state.Close()
	saved, _, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Hosts) != 1 || saved.Hosts[0].Label != "kept on close" {
		t.Fatalf("the store holds %+v", saved.Hosts)
	}
}

// A write the store refuses is reported on the window thread, in the status line,
// like a save made there.
func TestAQueuedSaveThatFailsIsReported(t *testing.T) {
	state, _ := asyncWindow(t)
	addHostLabelled(state, strings.Repeat("x", 2<<20)) // past what one record may hold
	state.save()
	state.settleSaves()
	if !strings.Contains(state.status, "Could not save settings") {
		t.Fatalf("status = %q", state.status)
	}
}

// What the window changes while the writer encodes an earlier snapshot must not
// reach it: the race detector fails this when a snapshot shares memory with the
// live state.
func TestChangingTheWindowWhileASaveIsWrittenDoesNotShareMemory(t *testing.T) {
	state, _ := asyncWindow(t)
	addHostLabelled(state, "a")
	addHostLabelled(state, "b")
	for index := 0; index < 200; index++ {
		state.hosts[index%2].Label = "host " + strings.Repeat("y", index%7)
		state.recentConnections = map[string]time.Time{"a": time.Unix(int64(index), 0)}
		state.startupHosts = append(state.startupHosts[:0], strings.Repeat("s", index%4))
		state.save()
	}
	state.settleSaves()
}

// What the window thread pays for a save made in a window the application
// drives: the snapshot and the hand-off, not the write. BenchmarkSaveOneDeviceValue
// is the same change written before the save returns.
func BenchmarkSaveOneDeviceValueQueued(b *testing.B) {
	options := freshOptions(b)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	state := newTestState(b, options)
	posted := make(chan func(), 1<<16)
	state.SetPost(func(fn func()) {
		select {
		case posted <- fn:
		default:
		}
	})
	for index := 0; index < 300; index++ {
		addHostLabelled(state, "host "+strings.Repeat("x", index%7))
	}
	state.save()
	state.settleSaves()
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; b.Loop(); index++ {
		state.ai.panelWidth = 300 + float32(index%2)
		state.save()
	}
	b.StopTimer()
	state.settleSaves()
}

func TestQueuedSaveDoesNotCancelNewInlineEdit(t *testing.T) {
	s, _ := asyncWindow(t)
	s.snippets.inline.dirty = true
	s.snippets.inline.saveSeq++
	s.save()
	s.snippets.inline.saveSeq++
	s.settleSaves()
	if !s.snippets.inline.dirty {
		t.Fatal("newer edit marked as saved")
	}
	s.save()
	s.settleSaves()
	if s.snippets.inline.dirty {
		t.Fatal("committed edit is still dirty")
	}
}

func TestNavigationIncludesPendingHostAndLatestTab(t *testing.T) {
	_, o := newWorld(t)
	s := newTestState(t, o)
	s.SetPost(func(func()) {})
	s.Click(hitHostsLocalTerminal)
	s.openLocalTerminal()
	if len(s.sessions) != 2 {
		t.Fatal("expected two shells")
	}
	addHostLabelled(s, "one")
	s.save()
	s.hosts[len(s.hosts)-1].Label = "two"
	s.hostDataChanged()
	for i := range 11 {
		if !s.activateTab(i % 2) {
			t.Fatal(i)
		}
	}
	want := s.snapshot()
	s.settleSaves()
	if changes := changedSavedFields(*s.lastSaved(), want); len(changes) != 0 {
		t.Fatalf("missed %s", changes[0].name)
	}
	s.Close()
	saved, _, err := loadState(o.StatePath)
	if err != nil || saved.ActiveSession != want.ActiveSession || len(saved.Hosts) != len(want.Hosts) || saved.Hosts[len(saved.Hosts)-1].Label != "two" {
		t.Fatalf("restart: %v, session %d, %d hosts", err, saved.ActiveSession, len(saved.Hosts))
	}
}
