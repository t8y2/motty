package muxsession

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseTmux(t *testing.T) {
	output := "work space\t3\t1\t1796026816\tzsh\napi\t1\t0\t1796026900\tlogs\nbroken line\n\t1\t0\t1\tx\n"
	sessions, err := ParseList(Tmux, []byte(output))
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %+v, want the two readable ones", sessions)
	}
	first := sessions[0]
	if first.Name != "work space" || first.Windows != 3 || !first.Attached || first.Active != "zsh" || first.Created.IsZero() {
		t.Fatalf("first = %+v", first)
	}
	if sessions[1].Attached {
		t.Fatalf("a session with no clients attached reads as attached: %+v", sessions[1])
	}
}

func TestParseZellij(t *testing.T) {
	output := "dev [Created 2h 3m 5s ago]\n" +
		"\x1b[32;1mold\x1b[m [Created 3days 1h ago] (EXITED - attach to resurrect)\n" +
		"mine [Created 1m ago] (current)\n" +
		"No active zellij sessions found.\n"
	sessions, err := ParseList(Zellij, []byte(output))
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if sessions[0].Name != "dev" || sessions[0].Age != "2h 3m 5s" || sessions[0].Exited {
		t.Fatalf("dev = %+v", sessions[0])
	}
	if sessions[1].Name != "old" || !sessions[1].Exited {
		t.Fatalf("old = %+v", sessions[1])
	}
	if !sessions[2].Attached {
		t.Fatalf("mine = %+v", sessions[2])
	}
	// Older Zellij prints bare names.
	bare, _ := ParseList(Zellij, []byte("alpha\nbeta\n"))
	if len(bare) != 2 || bare[1].Name != "beta" {
		t.Fatalf("bare = %+v", bare)
	}
}

func TestParseHerdr(t *testing.T) {
	for name, output := range map[string]string{
		"array":   `[{"name":"default","running":true},{"name":"bench","running":false}]`,
		"wrapped": `{"sessions":[{"name":"default","state":"running"},{"name":"bench","state":"stopped"}]}`,
		"result":  `{"result":{"sessions":[{"name":"default","status":"Running"},{"name":"bench","status":"stopped"}]}}`,
	} {
		sessions, err := ParseList(Herdr, []byte(output))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(sessions) != 2 || sessions[0].Exited || !sessions[1].Exited || sessions[1].Name != "bench" {
			t.Fatalf("%s: sessions = %+v", name, sessions)
		}
	}
	if sessions, err := ParseList(Herdr, nil); err != nil || len(sessions) != 0 {
		t.Fatalf("empty output = %v, %v", sessions, err)
	}
	if _, err := ParseList(Herdr, []byte("not json")); err == nil {
		t.Fatal("unreadable output was accepted")
	}
}

func TestParseMissingProgram(t *testing.T) {
	for _, kind := range Kinds {
		if _, err := ParseList(kind, []byte(missingMarker+"\n")); !errors.Is(err, ErrNotInstalled) {
			t.Fatalf("%v: err = %v", kind, err)
		}
	}
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"work", "my session", "项目", "a-b_c"} {
		if !ValidName(name) {
			t.Errorf("%q rejected", name)
		}
	}
	for _, name := range []string{"", "-x", " pad", "tab\tname", "line\nbreak", strings.Repeat("a", MaxNameBytes+1)} {
		if ValidName(name) {
			t.Errorf("%q accepted", name)
		}
	}
	if Tmux.ValidNameFor("a.b") || Tmux.ValidNameFor("a:b") || !Zellij.ValidNameFor("a.b") {
		t.Error("only tmux reads . and : in a name specially")
	}
}

// A name reaches the remote shell inside two layers of quoting. Whatever it
// contains must arrive as one argument, never as shell syntax.
func TestCommandsQuoteNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands run on a POSIX remote shell")
	}
	bin := t.TempDir()
	for _, program := range []string{"tmux", "zellij", "herdr"} {
		body := "#!/bin/sh\nprintf '<%s>' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, program), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	name := `it's "$(touch pwned)"; x`
	for _, test := range []struct {
		kind    Kind
		command string
		want    string
	}{
		{Tmux, Tmux.AttachCommand(name), "<attach-session><-t><=" + name + ">"},
		{Tmux, Tmux.NewCommand(name), "<new-session><-A><-s><" + name + ">"},
		{Tmux, Tmux.EndCommand(Session{Name: name}), "<kill-session><-t><=" + name + ">"},
		{Tmux, Tmux.RenameCommand(name, name), "<rename-session><-t><=" + name + "><" + name + ">"},
		{Zellij, Zellij.AttachCommand(name), "<attach><" + name + ">"},
		{Zellij, Zellij.NewCommand(name), "<attach><--create><" + name + ">"},
		{Zellij, Zellij.EndCommand(Session{Name: name, Exited: true}), "<delete-session><" + name + ">"},
		{Zellij, Zellij.RenameCommand(name, name), "<--session><" + name + "><action><rename-session><" + name + ">"},
		{Herdr, Herdr.AttachCommand(name), "<session><attach><" + name + ">"},
		{Herdr, Herdr.NewCommand(name), "<--session><" + name + ">"},
		{Herdr, Herdr.EndCommand(Session{Name: name}), "<session><stop><" + name + ">"},
	} {
		dir := t.TempDir()
		cmd := exec.Command("sh", "-c", test.command)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", test.command, err, out)
		}
		if string(out) != test.want {
			t.Errorf("%v: arguments = %q, want %q", test.kind, out, test.want)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%v: the name ran as shell syntax: %v", test.kind, entries)
		}
	}
}

// Older tmux versions (< 2.1, such as tmux 1.8 on RHEL/CentOS 7) do not
// support the '=' exact-match target prefix and fail with "session not found: =<name>".
func TestTmuxTargetMatchesVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands run on a POSIX remote shell")
	}
	for _, tc := range []struct {
		version   string
		wantExact bool
	}{
		{"tmux 0.9", false},
		{"tmux 1.6", false},
		{"tmux 1.8", false},
		{"tmux 1.9a", false},
		{"tmux 2.0", false},
		{"tmux 2.0a", false},
		{"tmux 2.1", true},
		{"tmux 2.9a", true},
		{"tmux 3.0a", true},
		{"tmux 3.4", true},
		{"tmux next-3.6", true},
		{"tmux master", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			bin := t.TempDir()
			body := "#!/bin/sh\nif [ \"$1\" = \"-V\" ]; then\n  printf '%s\\n' " + quote(tc.version) + "\n  exit 0\nfi\nprintf '<%s>' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"1", `it's "$(touch pwned)"; x`} {
				target := name
				if tc.wantExact {
					target = "=" + name
				}
				for _, sub := range []struct {
					label   string
					command string
					want    string
				}{
					{"attach", Tmux.AttachCommand(name), "<attach-session><-t><" + target + ">"},
					{"end", Tmux.EndCommand(Session{Name: name}), "<kill-session><-t><" + target + ">"},
					{"rename", Tmux.RenameCommand(name, "next"), "<rename-session><-t><" + target + "><next>"},
				} {
					dir := t.TempDir()
					cmd := exec.Command("sh", "-c", sub.command)
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
					out, err := cmd.CombinedOutput()
					if err != nil {
						t.Fatalf("%s (%s): %v\n%s", sub.label, name, err, out)
					}
					if string(out) != sub.want {
						t.Errorf("%s (%s): arguments = %q, want %q", sub.label, name, out, sub.want)
					}
					if entries, _ := os.ReadDir(dir); len(entries) != 0 {
						t.Errorf("%s (%s): the name ran as shell syntax: %v", sub.label, name, entries)
					}
				}
			}
		})
	}
}

func TestSessionCapabilities(t *testing.T) {
	if !Tmux.CanRename(Session{}) || Herdr.CanRename(Session{}) || Zellij.CanRename(Session{Exited: true}) || !Zellij.CanRename(Session{}) {
		t.Fatal("rename capabilities do not match the programs")
	}
	if !strings.Contains(Zellij.EndCommand(Session{Name: "a", Exited: true}), "delete-session") ||
		!strings.Contains(Herdr.EndCommand(Session{Name: "a"}), "session stop") {
		t.Fatal("ending a session does not distinguish a running one from an ended one")
	}
}

// The listing tells a program that has no sessions from one that failed or was
// cut short, for each program's own way of saying it has none.
func TestListCommandTellsAnEmptyListFromAFailedOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands run on a POSIX remote shell")
	}
	tmuxLine := "work\t1\t0\t1796026816\tzsh"
	for _, test := range []struct {
		name     string
		kind     Kind
		script   string
		sessions int
		complete bool
		problem  string
	}{
		{"tmux sessions", Tmux, "printf '" + tmuxLine + "\\n'", 1, true, ""},
		{"tmux without a server", Tmux, "echo 'no server running on /tmp/tmux-1000/default' >&2; exit 1", 0, true, ""},
		{"tmux without a socket", Tmux, "echo 'error connecting to /tmp/tmux-1000/default (No such file or directory)' >&2; exit 1", 0, true, ""},
		{"tmux socket it may not open", Tmux, "echo 'error connecting to /tmp/tmux-1000/default (Permission denied)' >&2; exit 1", 0, false, "error connecting to /tmp/tmux-1000/default (Permission denied)"},
		{"tmux killed while listing", Tmux, "printf '" + tmuxLine + "\\n'; kill -9 $$", 1, false, "exit status 137"},
		{"zellij sessions", Zellij, "echo dev", 1, true, ""},
		{"zellij with no sessions", Zellij, "echo 'No active zellij sessions found.' >&2; exit 1", 0, true, ""},
		{"zellij that prints no sessions on its output", Zellij, "echo 'No active zellij sessions found.'; exit 1", 0, true, ""},
		{"zellij without --no-formatting", Zellij, "case \"$*\" in *--no-formatting*) echo \"error: unexpected argument '--no-formatting' found\" >&2; exit 2;; esac; echo dev", 1, true, ""},
		{"zellij before clap 4 without --no-formatting", Zellij, "case \"$*\" in *--no-formatting*) echo \"error: Found argument '--no-formatting' which wasn't expected, or isn't valid in this context\" >&2; exit 1;; esac; echo dev", 1, true, ""},
		{"zellij that lists and then fails", Zellij, "echo dev; echo 'Error: a session could not be read' >&2; exit 1", 1, false, "Error: a session could not be read"},
		{"zellij failing", Zellij, "echo 'Error occurred: Permission denied' >&2; exit 1", 0, false, "Error occurred: Permission denied"},
		{"herdr with no sessions", Herdr, "echo '[]'", 0, true, ""},
		{"herdr failing", Herdr, "echo 'herdr: server not reachable' >&2; exit 1", 0, false, "herdr: server not reachable"},
	} {
		bin := t.TempDir()
		body := "#!/bin/sh\n" + test.script + "\n"
		if err := os.WriteFile(filepath.Join(bin, test.kind.Program()), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", test.kind.ListCommand())
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: the listing failed itself: %v", test.name, err)
		}
		listing, err := ReadList(test.kind, out)
		if err != nil {
			t.Fatalf("%s: %v (output %q)", test.name, err, out)
		}
		if len(listing.Sessions) != test.sessions || listing.Complete != test.complete || listing.Problem != test.problem {
			t.Fatalf("%s: listing = %+v, want %d sessions complete=%v problem=%q (output %q)",
				test.name, listing, test.sessions, test.complete, test.problem, out)
		}
	}
}

// A listing whose status line never came was cut short: it is not complete,
// whatever it holds.
func TestReadListWithoutItsStatusIsIncomplete(t *testing.T) {
	listing, err := ReadList(Tmux, []byte("work\t1\t0\t1796026816\tzsh\n"))
	if err != nil || listing.Complete || len(listing.Sessions) != 1 {
		t.Fatalf("listing = %+v, %v", listing, err)
	}
	if _, err := ReadList(Tmux, []byte("motty:missing\n")); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("missing program = %v", err)
	}
}
