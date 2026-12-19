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

// tmux in a non-UTF-8 locale replaces the tabs in its -F output and every
// non-ASCII character with '_', so a listing run without tmux's UTF-8 mode
// would report no sessions. The list command must ask for UTF-8 mode.
func TestTmuxListKeepsTabsWithoutAUTF8Locale(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands run on a POSIX remote shell")
	}
	bin := t.TempDir()
	body := "#!/bin/sh\n" +
		"utf8=0\n" +
		"for a in \"$@\"; do [ \"$a\" = -u ] && utf8=1; done\n" +
		"if [ \"$utf8\" = 1 ]; then\n" +
		"  printf '项目\\t2\\t1\\t1796026816\\tzsh\\n'\n" +
		"else\n" +
		"  printf '__\\t2\\t1\\t1796026816\\tzsh\\n' | tr '\\t' '_'\n" +
		"fi\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", Tmux.ListCommand())
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LC_ALL=C", "LANG=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	listing, err := ReadList(Tmux, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Sessions) != 1 || listing.Sessions[0].Name != "项目" || listing.Sessions[0].Windows != 2 {
		t.Fatalf("listing = %+v\noutput = %s", listing, out)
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
