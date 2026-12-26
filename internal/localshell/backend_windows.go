//go:build windows

package localshell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"motty/internal/buildinfo"
	"motty/internal/termsize"
)

// createProcessFn is windows.CreateProcess, replaceable in tests to exercise
// Windows policy errors such as ERROR_ACCESS_DISABLED_BY_POLICY.
var createProcessFn = windows.CreateProcess

// setConsoleCtrlHandler is kernel32!SetConsoleCtrlHandler. x/sys does not wrap
// it; here it clears an inherited Ctrl+C-ignore state and guards a brief
// console query with a handler of our own.
var setConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// restoreCtrlC clears a Ctrl+C-ignored state inherited from whatever started the
// program. A process created with CREATE_NEW_PROCESS_GROUP, or by one that
// ignores Ctrl+C, carries that state into every child, and a console program
// hosted by a pseudo console then never receives the user's interrupt. This
// program has no console of its own where the state could mean anything, so
// clearing it before the console host starts keeps local shells behaving as
// they do in a terminal started from the desktop. A later auto-update
// restart is one way to inherit the state (issue 804).
func restoreCtrlC() error {
	if r, _, err := setConsoleCtrlHandler.Call(0, 0); r == 0 { // NULL, FALSE
		return fmt.Errorf("localshell: restoring Ctrl+C: %w", err)
	}
	return nil
}

// startBackend runs the shell on a ConPTY: Windows' pseudo-console, which turns
// a console program's screen into the same escape-sequence stream a Unix pty
// carries, so the terminal view needs no Windows special case.
func startBackend(config Config) (backend, error) {
	if err := restoreCtrlC(); err != nil {
		return backend{}, err
	}
	environment := userEnvironment()
	candidates := launchCandidates(config)
	var firstErr error
	for i, program := range candidates {
		attempt := config
		if i > 0 {
			attempt.Shell = program
			attempt.Args = ArgsFor(program)
			attempt.UserArgs = nil
		}
		b, err := startWindowsBackend(attempt, program, slices.Clone(environment))
		if err == nil {
			b.program = program
			return b, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if !isLaunchRestricted(err) {
			return backend{}, err
		}
	}
	return backend{}, firstErr
}

// launchCandidates lists the shell executables startBackend tries in order.
// When Config.Shell is empty, the platform's default shells are tried in order
// (PowerShell 7, Windows PowerShell, CMD) so a policy-restricted PowerShell
// falls back to CMD. When Config.Shell is set, only explicit FallbackShells
// follow it.
func launchCandidates(config Config) []string {
	if config.Shell == "" {
		return defaultShells()
	}
	candidates := appendUniqueShell(nil, config.Shell)
	for _, fallback := range config.FallbackShells {
		candidates = appendUniqueShell(candidates, fallback)
	}
	return candidates
}

// isLaunchRestricted reports whether Windows refused to start an executable
// because of a system policy (AppLocker / Software Restriction Policies) or
// file access restriction (issue #1992).
func isLaunchRestricted(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DISABLED_BY_POLICY) ||
		errors.Is(err, windows.ERROR_ACCESS_DISABLED_NO_SAFER_UI_BY_POLICY) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func appendUniqueShell(list []string, program string) []string {
	program = strings.TrimSpace(program)
	if program == "" {
		return list
	}
	cleaned := filepath.Clean(program)
	for _, existing := range list {
		if strings.EqualFold(filepath.Clean(existing), cleaned) {
			return list
		}
	}
	return append(list, program)
}

func startWindowsBackend(config Config, program string, environment []string) (backend, error) {
	wsl := false
	if distro, ok := WSLDistro(program); ok {
		wsl = true
		config.Integrated = config.DirectoryToken != "" && config.WSLScript != ""
		var err error
		if program, config, err = prepareWSL(config, distro, environmentValue(environment, "WSLENV")); err != nil {
			return backend{}, err
		}
	} else {
		config = integrateWindowsShell(config, program, environmentValue(environment, "PROMPT"))
	}

	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return backend{}, fmt.Errorf("localshell: input pipe: %w", err)
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		windows.CloseHandle(inRead)
		windows.CloseHandle(inWrite)
		return backend{}, fmt.Errorf("localshell: output pipe: %w", err)
	}
	size := windows.Coord{X: int16(max(config.Cols, 1)), Y: int16(max(config.Rows, 1))}
	console, consoleBackend, err := createPseudoConsole(size, inRead, outWrite)
	if err != nil {
		for _, handle := range []windows.Handle{inRead, inWrite, outRead, outWrite} {
			windows.CloseHandle(handle)
		}
		if errors.Is(err, ErrPseudoConsoleUnsupported) {
			return backend{}, err
		}
		return backend{}, fmt.Errorf("localshell: pseudo console: %w", err)
	}
	// The console holds its own references to its ends of the pipes.
	windows.CloseHandle(inRead)
	windows.CloseHandle(outWrite)

	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		consoleBackend.close(console)
		windows.CloseHandle(inWrite)
		windows.CloseHandle(outRead)
		return backend{}, err
	}
	fail := func(err error) (backend, error) {
		attributes.Delete()
		consoleBackend.close(console)
		windows.CloseHandle(inWrite)
		windows.CloseHandle(outRead)
		return backend{}, err
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return fail(err)
	}
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.StartupInfo.Cb = uint32(unsafe.Sizeof(startup))
	// Say that the standard handles are none. Left alone, a shell started from a
	// process whose own handles are redirected (a program run from a pipe or a
	// log file, as every test is) inherits them and talks to those instead of
	// the pseudo console, which then shows nothing.
	startup.StartupInfo.Flags |= windows.STARTF_USESTDHANDLES

	var line string
	if isBatchProgram(program) {
		line = batchCommandLine(commandInterpreter(environment), program, config.Args, config.UserArgs)
	} else {
		line = windows.ComposeCommandLine(slices.Concat([]string{program}, config.Args, config.UserArgs))
	}
	commandLine, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return fail(err)
	}
	dir := config.Dir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	var directory *uint16
	if dir != "" {
		if directory, err = windows.UTF16PtrFromString(dir); err != nil {
			return fail(err)
		}
	}
	for _, entry := range append([]string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=" + buildinfo.TerminalProgram,
		"TERM_PROGRAM_VERSION=" + buildinfo.Version,
		"FORCE_HYPERLINK=1",
	}, config.Env...) {
		key, _, _ := strings.Cut(entry, "=")
		// Windows environment names are case-insensitive. An overridden PROMPT
		// must replace the inherited entry, rather than create ambiguous twins.
		filtered := environment[:0]
		for _, inherited := range environment {
			name, _, _ := strings.Cut(inherited, "=")
			if !strings.EqualFold(name, key) {
				filtered = append(filtered, inherited)
			}
		}
		environment = append(filtered, entry)
	}
	block, err := environmentBlock(environment)
	if err != nil {
		return fail(err)
	}
	var process windows.ProcessInformation
	if err := createProcessFn(nil, commandLine, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
		&block[0], directory, &startup.StartupInfo, &process); err != nil {
		return fail(fmt.Errorf("localshell: start %s: %w", program, err))
	}
	windows.CloseHandle(process.Thread)
	attributes.Delete()
	// The shell's pid and start time say which process "the shell" is for as
	// long as it runs. The handle itself is closed by wait.
	shellPID, shellCreated := process.ProcessId, processStart(process.Process)

	output := os.NewFile(uintptr(outRead), "conpty-out")
	input := os.NewFile(uintptr(inWrite), "conpty-in")
	var reader io.Reader = output
	var closeReader func()
	if needsLegacyPSReadLineColorFix(consoleBackend.passthrough, program, windowsBuildNumberFn()) {
		filter := newPSReadLineColorFilter(output, func() bool {
			args, ok := windowsForeground(shellPID, shellCreated)
			if !ok || len(args) == 0 {
				return true
			}
			return isWindowsPowerShell(args[0])
		})
		reader = filter
		closeReader = filter.Close
	}
	var consoleMu sync.Mutex
	consoleClosed := false
	closeConsole := func() {
		consoleMu.Lock()
		if consoleClosed {
			consoleMu.Unlock()
			return
		}
		// Wait for any in-flight resize before releasing the console, then
		// prevent queued resizes from using its handle while it closes.
		consoleClosed = true
		consoleMu.Unlock()
		consoleBackend.close(console)
	}
	return backend{
		io:         &consoleIO{reader: reader, closeReader: closeReader, output: output, input: input, closeConsole: closeConsole},
		integrated: config.Integrated,
		isolatedScreenReflow: func() bool {
			// WSL runs its own Linux terminal and line editor; only a native
			// console program leaves input in ConPTY's cooked mode.
			return !wsl && consoleInputCooked(shellPID, shellCreated)
		},
		foreground: func() ([]string, bool) { return windowsForeground(shellPID, shellCreated) },
		// ConPTY sizes its console in cells only: Windows' console API has no
		// pixel size to carry, so the size's pixel fields stop here.
		resize: func(size termsize.Size) {
			consoleMu.Lock()
			defer consoleMu.Unlock()
			if !consoleClosed {
				_ = consoleBackend.resize(console, windows.Coord{X: int16(size.Cols), Y: int16(size.Rows)})
			}
		},
		wait: func() (int, error) {
			defer windows.CloseHandle(process.Process)
			if event, err := windows.WaitForSingleObject(process.Process, windows.INFINITE); err != nil || event != windows.WAIT_OBJECT_0 {
				return 0, errors.New("localshell: waiting for the shell failed")
			}
			// The console keeps its output pipe open after the program is gone;
			// closing it is what gives the reader its end of file. It can block
			// until the output is drained, so it runs beside the reader.
			go closeConsole()
			var code uint32
			if err := windows.GetExitCodeProcess(process.Process, &code); err != nil {
				return 0, err
			}
			if code == 1 || code == 0xC000013A { // terminated by Close, or by Ctrl+C
				return 0, nil
			}
			return int(code), nil
		},
		hangup: func() { _ = windows.TerminateProcess(process.Process, 1) },
		kill:   func() { _ = windows.TerminateProcess(process.Process, 1) },
	}, nil
}

// consoleIO is the two pipe ends of a pseudo console as one stream.
type consoleIO struct {
	reader        io.Reader
	closeReader   func()
	output, input *os.File
	closeConsole  func()
}

func (stream *consoleIO) Read(p []byte) (int, error)  { return stream.reader.Read(p) }
func (stream *consoleIO) Write(p []byte) (int, error) { return stream.input.Write(p) }

// Close ends the console first: it can wait for the output pipe to be drained,
// so it runs beside the closing of the pipes rather than before.
func (stream *consoleIO) Close() error {
	go stream.closeConsole()
	if stream.closeReader != nil {
		stream.closeReader()
	}
	_ = stream.input.Close()
	return stream.output.Close()
}

// defaultShells lists the platform default shells in preference order:
// PowerShell 7 (PATH or Store alias, issue #750), Windows PowerShell, then the
// command interpreter.
func defaultShells() []string {
	var shells []string
	if path, err := exec.LookPath("pwsh.exe"); err == nil {
		shells = appendUniqueShell(shells, path)
	}
	if store := storePowerShell(); store != "" {
		shells = appendUniqueShell(shells, store)
	}
	if path, err := exec.LookPath("powershell.exe"); err == nil {
		shells = appendUniqueShell(shells, path)
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		shells = appendUniqueShell(shells, comspec)
	}
	if path, err := exec.LookPath("cmd.exe"); err == nil {
		shells = appendUniqueShell(shells, path)
	}
	if len(shells) == 0 {
		shells = append(shells, "cmd.exe")
	}
	return shells
}

// defaultShell is PowerShell when it is installed, else the command interpreter.
// A Store package is not on PATH for a process that did not receive its alias
// directory, so it is checked by its own location before Windows PowerShell
// (issue #750).
func defaultShell() string {
	return defaultShells()[0]
}

// userEnvironment is the environment a program started from the desktop gets
// now: the system's and the user's variables as the registry holds them at
// this moment, which is also what a new tab gets in Windows Terminal. The
// environment this process inherited is a snapshot from its own start, so a
// folder an installer has since added to Path, or a variable set in System
// Properties, would not reach a new local shell until the application
// restarted (issue #1702). Rebuilding it for every shell is what lets a new
// tab see them; a shell already running keeps its own, as anywhere else.
// Should Windows not build the block, the inherited environment still works.
func userEnvironment() []string {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_IMPERSONATE, &token); err == nil {
		defer token.Close()
		if environment, err := token.Environ(false); err == nil {
			return environment
		}
	}
	return os.Environ()
}

// environmentValue is the value of name in environment, compared without case
// as Windows does, or empty when it is not set.
func environmentValue(environment []string, name string) string {
	for _, entry := range environment {
		if key, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

// environmentBlock is the UTF-16, double-NUL-terminated block CreateProcess takes.
func environmentBlock(environment []string) ([]uint16, error) {
	var block []uint16
	for _, entry := range environment {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, errors.New("localshell: environment entry contains NUL")
		}
		encoded, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		block = append(block, encoded...) // each entry already ends with its NUL
	}
	return append(block, 0), nil
}
