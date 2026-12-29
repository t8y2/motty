//go:build darwin || windows || linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/singleinstance"
	"github.com/vivaui/viva/gfx"
	"motty/internal/buildinfo"
	"motty/internal/i18n"
	"motty/internal/workbench"
)

// applicationID is the bundle identifier of viva.toml, which also names the login
// entry and the claim of the one running copy.
const applicationID = "dev.motty.app"

// instanceID is the claim's name. A data directory of its own (a test run, a
// second profile) is a copy of its own, so it gets its own claim.
func instanceID(dataDir string) string {
	if dataDir == "" {
		return applicationID
	}
	sum := sha256.Sum256([]byte(dataDir))
	return applicationID + "." + hex.EncodeToString(sum[:4])
}

// claimInstanceID names the claim for a data directory. Equivalent spellings
// of one directory must meet, so the path is made absolute and its existing
// symbolic links resolved. A directory that does not exist yet keeps its
// cleaned absolute path as its identity.
func claimInstanceID(dataDir string) (string, error) {
	if dataDir == "" && !buildinfo.Development {
		return applicationID, nil
	}
	if dataDir == "" {
		var err error
		dataDir, err = defaultDataDir()
		if err != nil {
			return "", err
		}
	}
	canonical, err := canonicalPath(dataDir)
	if err != nil {
		return "", err
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	defaultCanonical, err := canonicalPath(filepath.Join(configDir, "motty"))
	if err != nil {
		return "", err
	}
	if canonical == defaultCanonical {
		return applicationID, nil
	}
	return instanceID(canonical), nil
}

func defaultDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, buildinfo.DataName), nil
}

func canonicalPath(path string) (string, error) {
	return canonicalPathWith(path, filepath.EvalSymlinks)
}

// canonicalPathWith is canonicalPath with the symlink resolver passed in, so a
// test can reproduce the Windows classification of a path below a file.
func canonicalPathWith(path string, evalSymlinks func(string) (string, error)) (string, error) {
	absolute, err := absolutePath(path)
	if err != nil {
		return "", err
	}

	var missing []string
	current := absolute
	for {
		resolved, err := evalSymlinks(current)
		if err == nil {
			// Walking up past a missing tail must stop on a directory: on
			// Windows a path below a file reports ErrNotExist rather than
			// ENOTDIR, so without this check a file would anchor a claim.
			if len(missing) > 0 {
				info, statErr := os.Stat(resolved)
				if statErr != nil {
					return "", statErr
				}
				if !info.IsDir() {
					return "", fmt.Errorf("%s is not a directory", resolved)
				}
			}
			resolved, err = canonicalExistingCase(resolved)
			if err != nil {
				return "", err
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = appendPathPart(resolved, missing[index])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent, part, ok := splitLastPathPart(current)
		if !ok || part == "." || part == ".." {
			return "", err
		}
		missing = append(missing, part)
		current = parent
	}
}

// absolutePath anchors a relative path without cleaning it first. Cleaning
// symlink/../other before resolving the link would change the directory it
// names.
func absolutePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if volume := filepath.VolumeName(path); volume != "" {
		return "", fmt.Errorf("relative path with volume %q is ambiguous", volume)
	}
	return cwd + string(os.PathSeparator) + path, nil
}

// canonicalExistingCase returns the on-disk spelling of an existing path.
// EvalSymlinks resolves links but keeps the case the caller supplied, which
// would let Data and DATA get different claims on a case-insensitive volume.
func canonicalExistingCase(path string) (string, error) {
	volume := canonicalVolume(filepath.VolumeName(path))
	current := volume
	if current == "" {
		current = string(os.PathSeparator)
	} else if !os.IsPathSeparator(current[len(current)-1]) {
		current += string(os.PathSeparator)
	}
	for _, part := range pathParts(path[len(volume):]) {
		entries, err := os.ReadDir(current)
		if err != nil {
			return "", err
		}
		wanted, err := os.Stat(filepath.Join(current, part))
		if err != nil {
			return "", err
		}
		actual := ""
		for _, entry := range entries {
			if !strings.EqualFold(entry.Name(), part) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return "", err
			}
			if os.SameFile(info, wanted) {
				actual = entry.Name()
				break
			}
			// A link has an identity of its own: on Windows a junction is a
			// reparse point, and Lstat describes that point rather than the
			// directory it names. The path continues through the target, which
			// is what wanted already is, so the link matches when its target
			// does. Scoop installs every version behind such a junction.
			if target, statErr := os.Stat(filepath.Join(current, entry.Name())); statErr == nil && os.SameFile(target, wanted) {
				actual = entry.Name()
				break
			}
		}
		if actual == "" {
			return "", fmt.Errorf("cannot determine on-disk case for %s", filepath.Join(current, part))
		}
		current = filepath.Join(current, actual)
	}
	return current, nil
}

// canonicalVolume makes a Windows drive or UNC server/share compare without
// regard to case. Unix has no volume component, so this is a no-op there.
func canonicalVolume(volume string) string {
	if volume == "" {
		return ""
	}
	return strings.ToLower(volume)
}

func pathParts(path string) []string {
	var parts []string
	for start := 0; start < len(path); {
		for start < len(path) && os.IsPathSeparator(path[start]) {
			start++
		}
		end := start
		for end < len(path) && !os.IsPathSeparator(path[end]) {
			end++
		}
		if end > start {
			parts = append(parts, path[start:end])
		}
		start = end
	}
	return parts
}

func splitLastPathPart(path string) (parent, part string, ok bool) {
	end := len(path)
	for end > 0 && os.IsPathSeparator(path[end-1]) {
		end--
	}
	volume := filepath.VolumeName(path)
	if end <= len(volume) {
		return "", "", false
	}
	start := end - 1
	for start >= len(volume) && !os.IsPathSeparator(path[start]) {
		start--
	}
	if start < len(volume) {
		return "", "", false
	}
	part = path[start+1 : end]
	parent = path[:start]
	if parent == "" {
		parent = string(os.PathSeparator)
	} else if parent == volume {
		parent += string(os.PathSeparator)
	}
	return parent, part, true
}

func appendPathPart(path, part string) string {
	if len(path) > 0 && os.IsPathSeparator(path[len(path)-1]) {
		return path + part
	}
	return path + string(os.PathSeparator) + part
}

// elevatedClaimSuffix names the claim of the elevated copy of the program (see
// workbench.ElevatedTerminalFlag). That copy is another program instance with its own
// windows, and must neither hand its launch to the user's copy nor take theirs:
// the user's copy would open it as a window of its own rights.
const elevatedClaimSuffix = ".elevated"

// claimLaunch decides whether this process may open shared storage. A failed
// claim must stop an ordinary launch; while a copy already owns the directory,
// its launch is delivered there and this process exits.
func claimLaunch(dataDir string, args []string, onLaunch func([]string)) (primary bool, claim *singleinstance.Instance, err error) {
	return claimLaunchAs(dataDir, false, args, onLaunch)
}

// claimLaunchAs is claimLaunch for the user's copy, or for the elevated one.
func claimLaunchAs(dataDir string, elevated bool, args []string, onLaunch func([]string)) (primary bool, claim *singleinstance.Instance, err error) {
	id, err := claimInstanceID(dataDir)
	if err != nil {
		return false, nil, fmt.Errorf("single instance: %w", err)
	}
	if elevated {
		id += elevatedClaimSuffix
	}
	claim, primary, err = singleinstance.SingleInstanceWithOptions(id, args, func(launch singleinstance.Launch) {
		if !acceptForwardedLaunch(launch.Args, app.Elevated(), launch.Elevated) {
			log.Printf("motty: ignored a local terminal launch from a lower-privileged process")
			return
		}
		onLaunch(launch.Args)
	}, singleinstance.Options{AllowForeground: handoffAllowsForeground(args, elevated)})
	if err != nil {
		return false, nil, fmt.Errorf("single instance: %w", err)
	}
	return primary, claim, nil
}

// acceptForwardedLaunch says whether this copy may carry out a launch handed
// over by another process. A copy running with administrator rights must not
// open a local shell on request from a process with fewer rights: anything the
// user runs could otherwise ask an elevated window to start an elevated shell.
// An elevated requester (an elevated terminal, or every process on a computer
// with User Account Control off) is the user acting with the same rights.
func acceptForwardedLaunch(args []string, processElevated, peerElevated bool) bool {
	if !processElevated || peerElevated {
		return true
	}
	if _, local := workbench.ParseLocalTerminalLaunch(args); local {
		return false
	}
	if _, local := workbench.ParseDirectoryLaunch(args); local {
		return false
	}
	return true
}

// handoffAllowsForeground lets the running copy bring its window forward when
// the launch is interactive. A login start (--background) must stay hidden, and
// the elevated terminal copy keeps its own foreground rules.
func handoffAllowsForeground(args []string, elevated bool) bool {
	return !elevated && !slices.Contains(args, "--background")
}

// headlessClaim permits a headless test run to skip the desktop claim only when
// it names a data directory other than the user's. HOME isolation alone is not
// enough: it does not isolate the system keychain.
func headlessClaim(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("headless runs need an explicit MOTTY_DATA_DIR test directory")
	}
	requested, err := canonicalPath(dataDir)
	if err != nil {
		return fmt.Errorf("headless test data directory: %w", err)
	}
	defaultDir, err := defaultDataDir()
	if err != nil {
		return fmt.Errorf("headless test data directory: %w", err)
	}
	defaultCanonical, err := canonicalPath(defaultDir)
	if err != nil {
		return fmt.Errorf("headless test data directory: %w", err)
	}
	if requested == defaultCanonical {
		return errors.New("headless runs cannot use the default MOTTY_DATA_DIR")
	}
	return nil
}

// explainSecondaryLaunch names the build that did not start. Release builds
// keep their existing quiet handoff; a development run must not look started.
// The stable final line is the launcher's machine-readable result.
func explainSecondaryLaunch(w io.Writer) {
	if !buildinfo.Development {
		return
	}
	fmt.Fprintln(w, secondaryLaunchText(launchLanguage(), buildinfo.ProductName))
	fmt.Fprintln(w, "motty: secondary launch handed off")
}

// launchLanguage uses the same explicit language override as the workbench.
// The system locale is the fallback because a secondary launch exits before it
// may read the saved language.
func launchLanguage() i18n.Language {
	return workbench.PreferredLanguage(preferredLanguages())
}

func secondaryLaunchText(language i18n.Language, product string) string {
	switch language {
	case i18n.Russian:
		return fmt.Sprintf("%s: запрос передан уже запущенному приложению. Эта сборка для разработки не запустилась. Закройте приложение и повторите попытку.", product)
	case i18n.Chinese:
		return fmt.Sprintf("%s：启动请求已转交给正在运行的副本；本次开发构建未启动。请退出正在运行的副本后重试。", product)
	case i18n.TraditionalChinese:
		return fmt.Sprintf("%s：啟動要求已轉交給正在執行的副本；本次開發建置未啟動。請結束正在執行的副本後重試。", product)
	}
	return fmt.Sprintf("%s: launch handed to the running copy; this development build did not start. Quit the running copy and try again.", product)
}

// reportStarted is the line the development launcher waits for. It is separate
// from launch so a test can prove a failed window is never reported as ready.
func reportStarted(err error) {
	if err == nil {
		log.Printf("motty: started pid=%d", os.Getpid())
	}
}

// handoffArguments is what a second launch tells the running copy: the
// arguments, and that it was started in the background (at login), which must
// not bring the window to the front.
func handoffArguments(args []string, background bool) []string {
	if !background {
		if request, ok := workbench.ParseLocalTerminalLaunch(args); ok {
			return request.Arguments()
		}
		if request, ok := workbench.ParseDirectoryLaunch(args); ok {
			return request.Arguments()
		}
		if markdown, dirs, ok := workbench.SplitFileLaunchBatch(args); ok && len(markdown) > 0 && len(dirs) > 0 {
			return append(markdown, dirs...)
		}
		return args
	}
	return append(slices.Clone(args), "--background")
}

// launchArguments drops what the system adds to a command line and reports
// whether the program was started in the background (at login).
func launchArguments(args []string) (rest []string, background bool) {
	for _, arg := range args {
		switch {
		case arg == "--background":
			background = true
		case strings.HasPrefix(arg, "-psn_"): // an old macOS launch serial number
		default:
			rest = append(rest, arg)
		}
	}
	// A login launch must not open a local shell in a hidden window, whether
	// this process owns the first window or forwards to an existing one.
	if background {
		if _, local := workbench.ParseLocalTerminalLaunch(rest); local {
			return nil, true
		}
		if _, local := workbench.ParseDirectoryLaunch(rest); local {
			return nil, true
		}
	}
	return rest, background
}

// elevatedStarter is the workbench's way to open an elevated terminal: nil where
// the system has no consent prompt for it, and where this copy already runs with
// the rights, since every shell it starts has them.
func elevatedStarter() func([]string) error {
	if !app.Supports(app.CapabilityElevatedLaunch) || app.Elevated() {
		return nil
	}
	return func(args []string) error { return app.StartElevated(args...) }
}

// loginStart is the settings page's way to start the program at login.
func loginStart() *workbench.LoginStart {
	if elevatedRun {
		return nil // the login entry belongs to the user's own copy
	}
	return &workbench.LoginStart{
		Enabled: func() (bool, error) { return app.AutostartEnabled(applicationID) },
		Set: func(on bool) error {
			return app.SetAutostart(app.Autostart{ID: applicationID, Name: "Motty", Args: []string{"--background"}}, on)
		},
	}
}

// quitWindow is the part of a window the quit paths drive: what it is showing,
// whether it has unsaved documents, and the keep-windows setting. It is an
// interface so the decisions can be tested without opening a native window.
type quitWindow interface {
	Launch(args []string)
	CanShowNotes() bool
	ConfirmDocumentClose(allow func()) bool
	WindowVisible() bool
	AsksAboutWindowsOnExit() bool
	AskKeepWindowsOnExit(answer func(keep bool), cancelled func()) bool
	CancelKeepWindowsOnExit() bool
	KeepsWindowsOnExit() bool
	DiscardsWindowsOnExit() bool
}

// windowSet is the open windows, which a request from outside is handed to. A
// request that comes before any window exists (a launch by link) waits for the
// first one.
type windowSet struct {
	mu                 sync.Mutex
	states             []quitWindow
	pending            [][]string
	pendingNotes       [][]string
	openingNotesWindow bool
	openNotesWindow    func() error
	// quitting says the whole program is ending. keepWindows says whether the
	// records of the windows now closing stay, so the next launch reopens them.
	// A window the user closed while the program kept running drops its own
	// instead.
	quitting    bool
	keepWindows bool
	// asker is the window holding the open keep-windows question. askingKeepWindows
	// is set while that question is open, so a second quit request does not
	// replace it. The window that closes or hides while holding it cancels the
	// question, which clears both: otherwise every later quit would wait for an
	// answer that can no longer arrive.
	asker             quitWindow
	askingKeepWindows bool
}

var windows windowSet

// keepWindowRecordOnClose says whether the window that just closed keeps the
// record that reopens it. quitting means a quit command is ending the program
// and has already decided for every window.
func keepWindowRecordOnClose(quitting, keepOnQuit bool, remaining int, discards bool) bool {
	switch {
	case quitting:
		return keepOnQuit
	case remaining > 0:
		// A window the user closed while other windows are still up is one they
		// are done with, so its record goes.
		return false
	case discards:
		// Closing the last window ends the program without the quit command;
		// the user chose not to keep windows on that exit.
		return false
	}
	return true
}

// Quitting from any window or the status menu asks whether to keep the windows
// when the user chose that in Settings, then visits unsaved native documents.
// Asking first means a cancelled question aborts the whole quit, rather than
// leaving the documents closed after the answer. A canceled document close or
// question leaves the application running.
func (set *windowSet) quitWithDocuments(allow func()) {
	set.mu.Lock()
	states := append([]quitWindow(nil), set.states...)
	set.mu.Unlock()
	if len(states) == 0 {
		set.finishQuit(true, allow)
		return
	}
	state := visibleQuitWindow(states)
	answered := func(keep bool) { set.quitAfterDocuments(keep, allow) }
	if set.askKeepWindows(state, answered) {
		return
	}
	set.quitAfterDocuments(state.KeepsWindowsOnExit(), allow)
}

// quitAfterDocuments closes the unsaved documents and then the program. A
// document the user decides not to close leaves the program running. The keep
// choice already made is carried through the confirmation, so the question is
// asked only once.
func (set *windowSet) quitAfterDocuments(keep bool, allow func()) {
	set.mu.Lock()
	states := append([]quitWindow(nil), set.states...)
	set.mu.Unlock()
	for _, state := range states {
		if state.ConfirmDocumentClose(func() { set.quitAfterDocuments(keep, allow) }) {
			return
		}
	}
	set.finishQuit(keep, allow)
}

// visibleQuitWindow is the window the quit decision belongs to: prefer a
// regular window that asks about or keeps windows over an ephemeral local
// terminal window, preferring visible windows within each tier.
func visibleQuitWindow(states []quitWindow) quitWindow {
	for _, state := range states {
		if state.WindowVisible() && state.AsksAboutWindowsOnExit() {
			return state
		}
	}
	for _, state := range states {
		if state.AsksAboutWindowsOnExit() {
			return state
		}
	}
	for _, state := range states {
		if state.WindowVisible() && state.KeepsWindowsOnExit() {
			return state
		}
	}
	for _, state := range states {
		if state.KeepsWindowsOnExit() {
			return state
		}
	}
	for _, state := range states {
		if state.WindowVisible() {
			return state
		}
	}
	return states[0]
}

// askKeepWindows opens the quit question and reports whether it took over. The
// guard lives here, so every path that asks shares it. answered runs with the
// user's choice; dismissing the question leaves the program running and clears
// the guard so a later quit can ask again.
func (set *windowSet) askKeepWindows(state quitWindow, answered func(keep bool)) bool {
	if !state.AsksAboutWindowsOnExit() {
		return false
	}
	set.mu.Lock()
	if set.askingKeepWindows {
		// The question is already up; another request must not replace it.
		set.mu.Unlock()
		return true
	}
	set.askingKeepWindows, set.asker = true, state
	set.mu.Unlock()
	if state.AskKeepWindowsOnExit(func(keep bool) {
		set.clearAsking(state)
		answered(keep)
	}, func() {
		set.clearAsking(state)
	}) {
		return true
	}
	set.clearAsking(state)
	return false
}

// cancelKeepWindows dismisses the question when the window holding it closes or
// hides, so the guard cannot stay set with no question on screen.
func (set *windowSet) cancelKeepWindows(state quitWindow) {
	set.mu.Lock()
	asking := set.askingKeepWindows && set.asker == state
	set.mu.Unlock()
	if !asking {
		return
	}
	if !state.CancelKeepWindowsOnExit() {
		set.clearAsking(state)
	}
}

// clearAsking releases the guard after the question closes on the given window.
func (set *windowSet) clearAsking(state quitWindow) {
	set.mu.Lock()
	defer set.mu.Unlock()
	if set.asker == state {
		set.asker, set.askingKeepWindows = nil, false
	}
}

// finishQuit records whether the windows now closing keep their records, then
// lets the application close them.
func (set *windowSet) finishQuit(keep bool, allow func()) {
	set.mu.Lock()
	set.quitting, set.keepWindows, set.askingKeepWindows, set.asker = true, keep, false, nil
	set.mu.Unlock()
	allow()
}

// closeLastWindow ends the program through the close button of its last
// window. It asks the same keep-windows question as the quit command, so both
// exits follow the setting.
func (set *windowSet) closeLastWindow(state quitWindow, allow func()) {
	if set.askKeepWindows(state, func(keep bool) { set.finishQuit(keep, allow) }) {
		return
	}
	set.finishQuit(!state.DiscardsWindowsOnExit(), allow)
}

// keepsWindowsOnQuit reports whether the windows closing with the program keep
// their records for the next launch.
func (set *windowSet) keepsWindowsOnQuit() bool {
	set.mu.Lock()
	defer set.mu.Unlock()
	return set.keepWindows
}

// isQuitting reports whether the program is ending rather than one window.
func (set *windowSet) isQuitting() bool {
	set.mu.Lock()
	defer set.mu.Unlock()
	return set.quitting
}

// count is how many windows are open. Zero means the one that just closed was
// the last, and the program is on its way out.
func (set *windowSet) count() int {
	set.mu.Lock()
	defer set.mu.Unlock()
	return len(set.states)
}

// pendingLaunchSize is the content size a launch waiting for the first window
// asks it to open at, when one of them is an RDP link carrying ?size=. A link
// the system delivers while the application starts (macOS) waits here until
// the first window exists, as a command-line launch does.
func (set *windowSet) pendingLaunchSize() (gfx.Size, bool) {
	set.mu.Lock()
	defer set.mu.Unlock()
	for _, args := range set.pending {
		if size, ok := workbench.LaunchWindowSize(args); ok {
			return size, true
		}
	}
	return gfx.Size{}, false
}

// hasPending reports whether launch requests arrived before the first window
// existed (such as macOS OnOpenURL or OnOpenFile events delivered at start).
func (set *windowSet) hasPending() bool {
	set.mu.Lock()
	defer set.mu.Unlock()
	return len(set.pending) > 0
}

// takePendingDirectoryLaunch consumes pending launch requests that arrived
// before the first window (e.g. macOS Finder / `open -a Motty <dir>` via
// OnOpenFile) when every pending request is a local directory path, merging
// multiple directories into one new-window local terminal request. Mixed or
// non-directory launches are left untouched in set.pending.
func (set *windowSet) takePendingDirectoryLaunch() (*workbench.LocalTerminalLaunch, bool) {
	set.mu.Lock()
	defer set.mu.Unlock()
	if len(set.pending) == 0 {
		return nil, false
	}
	var dirs []string
	for _, args := range set.pending {
		req, ok := workbench.ParseDirectoryLaunch(args)
		if !ok {
			return nil, false
		}
		dirs = append(dirs, req.Directory)
		dirs = append(dirs, req.ExtraDirectories...)
	}
	if len(dirs) == 0 {
		return nil, false
	}
	set.pending = nil
	merged := &workbench.LocalTerminalLaunch{
		Directory:   dirs[0],
		ReuseWindow: false,
	}
	if len(dirs) > 1 {
		merged.ExtraDirectories = dirs[1:]
	}
	return merged, true
}

func (set *windowSet) setOpenNotesWindow(open func() error) {
	set.mu.Lock()
	set.openNotesWindow = open
	set.mu.Unlock()
}

// flushPendingNotesFallback delivers any pending Markdown requests that were
// not claimed by a regular window (for instance if opening a new window failed
// or the user's global preference is terminal-only) and clears the opening guard.
func (set *windowSet) flushPendingNotesFallback() {
	set.mu.Lock()
	set.openingNotesWindow = false
	notes := set.pendingNotes
	set.pendingNotes = nil
	var target quitWindow
	if len(set.states) > 0 {
		target = set.states[len(set.states)-1]
	}
	set.mu.Unlock()
	if target == nil {
		return
	}
	for _, args := range notes {
		target.Launch(args)
	}
}

// launch hands a request to an appropriate open window, or keeps it for the
// first. Mixed batches of Markdown files and directories are split by type so
// documents route to a regular workbench window (opening one if needed) while
// all directories in the batch stay grouped for one ephemeral terminal window.
func (set *windowSet) launch(args []string) {
	if markdown, dirs, ok := workbench.SplitFileLaunchBatch(args); ok && len(markdown) > 0 && len(dirs) > 0 {
		set.launch(markdown)
		set.launch(dirs)
		return
	}
	set.mu.Lock()
	if len(set.states) == 0 {
		set.pending = append(set.pending, args)
		set.mu.Unlock()
		return
	}
	if workbench.IsMarkdownLaunch(args) {
		for index := len(set.states) - 1; index >= 0; index-- {
			if set.states[index].CanShowNotes() {
				target := set.states[index]
				set.mu.Unlock()
				target.Launch(args)
				return
			}
		}
		if set.openNotesWindow != nil {
			set.pendingNotes = append(set.pendingNotes, append([]string(nil), args...))
			shouldOpen := !set.openingNotesWindow
			if shouldOpen {
				set.openingNotesWindow = true
			}
			opener := set.openNotesWindow
			set.mu.Unlock()
			if shouldOpen {
				if err := opener(); err != nil {
					log.Printf("motty: open regular window for notes: %v", err)
					set.flushPendingNotesFallback()
				}
			}
			return
		}
	}
	state := set.states[len(set.states)-1]
	set.mu.Unlock()
	state.Launch(args)
}

func (set *windowSet) add(state quitWindow) {
	set.mu.Lock()
	set.states = append(set.states, state)
	pending := set.pending
	set.pending = nil
	var notes [][]string
	if state.CanShowNotes() && len(set.pendingNotes) > 0 {
		notes = set.pendingNotes
		set.pendingNotes = nil
		set.openingNotesWindow = false
	}
	set.mu.Unlock()
	for _, args := range pending {
		state.Launch(args)
	}
	for _, args := range notes {
		state.Launch(args)
	}
}

func (set *windowSet) remove(state *workbench.State) {
	set.mu.Lock()
	defer set.mu.Unlock()
	for index, candidate := range set.states {
		if candidate == state {
			set.states = slices.Delete(set.states, index, index+1)
			return
		}
	}
}
