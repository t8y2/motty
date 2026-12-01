package workbench

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"motty/internal/localshell"
)

func TestInitialLocalLaunchWaitsForUnlockAndOpensOnlyRequestedTerminal(t *testing.T) {
	dir := realTempDir(t)
	options := testOptions(t)
	options.InitialLocalTerminal = &LocalTerminalLaunch{Directory: dir}
	state := newTestState(t, options)
	closeShells(t, state)
	state.terminalOnly, state.startupEnabled, state.startupLocal, state.restorePending = true, true, true, true
	state.appProtection.locked.Store(true)
	state.PrepareInitialLocalSessions()
	state.WindowShown()
	state.Wake()
	if len(state.sessions) != 0 {
		t.Fatal("opened a terminal before unlocking")
	}
	state.appProtection.locked.Store(false)
	state.Wake()
	state.WindowShown()
	state.Wake()
	if len(state.sessions) != 1 {
		t.Fatalf("got %d sessions after launch, want one", len(state.sessions))
	}
	s := &state.sessions[0]
	if conn, ok := s.conn.(*localConn); !ok || conn.dir != dir || s.ID != state.activeSessionID || s.host.localShell != "" {
		t.Fatalf("default local shell did not open in %q: %+v", dir, s.conn)
	}
}

func TestInitialLocalLaunchUsesNamedShellAndDirectoryPolicy(t *testing.T) {
	program := "sh"
	if runtime.GOOS == "windows" {
		program = "cmd.exe"
	}
	path, err := exec.LookPath(program)
	if err != nil {
		t.Skip("no local test shell")
	}
	remembered := realTempDir(t)
	for _, tt := range []struct {
		name, shell, directory, want string
		policy                       localStartPolicy
	}{
		{"menu name", "Installed shell", remembered, remembered, localStartHome},
		{"executable basename", program, filepath.Join(remembered, "missing"), remembered, localStartRemember},
		{"full path", path, "", "", localStartHome},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options := testOptions(t)
			options.InitialLocalTerminal = &LocalTerminalLaunch{Shell: tt.shell, Directory: tt.directory}
			state := newTestState(t, options)
			closeShells(t, state)
			state.localShellMenu = localShellSelect{loaded: true, choices: []localshell.Choice{{Name: "Installed shell", Path: path}}}
			state.localStart, state.lastLocalDirectory = tt.policy, remembered
			state.Wake()
			if len(state.sessions) != 1 {
				t.Fatalf("opened %d sessions", len(state.sessions))
			}
			s := &state.sessions[0]
			if conn := s.conn.(*localConn); s.host.localShell != path || conn.dir != tt.want {
				t.Fatalf("shell %q, folder %q; want %q in %q", s.host.localShell, conn.dir, path, tt.want)
			}
		})
	}
}

func TestInitialLocalLaunchRunsWhenStartupDialogIsDismissed(t *testing.T) {
	options := testOptions(t)
	options.InitialLocalTerminal = &LocalTerminalLaunch{Directory: realTempDir(t)}
	state := newTestState(t, options)
	closeShells(t, state)
	state.modal = modalOpenLink
	state.Wake()
	if len(state.sessions) != 0 {
		t.Fatal("opened a shell behind the dialog")
	}
	state.Click(hitLaunchCancel)
	if len(state.sessions) != 1 {
		t.Fatal("dismissing the dialog did not open the requested terminal")
	}
}

func TestInitialLocalLaunchKeepsRestoredTabsAndFocusesRequestedDirectory(t *testing.T) {
	saved, requested := realTempDir(t), realTempDir(t)
	options := savedLocalTabs(t, restoreConnectOff, localStartRemember, saved)
	options.InitialLocalTerminal = &LocalTerminalLaunch{Directory: requested}
	state := newTestState(t, options)
	closeShells(t, state)
	state.PrepareInitialLocalSessions()
	state.Wake()
	if len(state.sessions) != 2 || localDirOf(t, &state.sessions[0]) != saved ||
		localDirOf(t, &state.sessions[1]) != requested || state.activeSessionID != state.sessions[1].ID {
		t.Fatal("the requested terminal should open in front of the restored tab")
	}
}

func TestRunningLocalLaunchOpensAnotherWindowAfterDialogCloses(t *testing.T) {
	state, _, _ := launchState(t)
	var requests []LocalTerminalLaunch
	state.options.NewLocalTerminalWindow = func(request LocalTerminalLaunch) error {
		requests = append(requests, request)
		return nil
	}
	dir := realTempDir(t)
	state.modal = modalOpenLink
	state.Launch([]string{"--dir", dir})
	state.Wake()
	if len(requests) != 0 {
		t.Fatal("created a window behind a modal")
	}
	state.Click(hitLaunchCancel)
	if len(requests) != 1 || requests[0].Directory != dir || len(state.sessions) != 0 {
		t.Fatalf("requests = %+v, sessions in existing window = %d", requests, len(state.sessions))
	}
	state.elevated = true
	state.Launch([]string{"--dir", dir})
	state.Wake()
	if len(requests) != 1 {
		t.Fatal("routed a local launch through an elevated window")
	}
}
