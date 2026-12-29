//go:build darwin || windows || linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/buildinfo"
	"motty/internal/vault"
	"motty/internal/workbench"
)

func TestLaunchArgumentsDropWhatTheSystemAdds(t *testing.T) {
	rest, background := launchArguments([]string{"-psn_0_12345", "--background", "ssh://h/", "user@h"})
	if !background || !reflect.DeepEqual(rest, []string{"ssh://h/", "user@h"}) {
		t.Fatalf("rest %q background %v", rest, background)
	}
	if rest, background := launchArguments(nil); background || len(rest) != 0 {
		t.Fatalf("rest %q background %v", rest, background)
	}
}

func TestHandoffKeepsLocalDirectoryRelativeToCaller(t *testing.T) {
	caller := t.TempDir()
	t.Chdir(caller)
	args := handoffArguments([]string{"--reuse-window", "--dir", "项目 A"}, false)
	t.Chdir(t.TempDir()) // The running copy started in a different directory.
	want := filepath.Join(caller, "项目 A")
	request, ok := workbench.ParseLocalTerminalLaunch(args)
	if !ok || request.Directory != want || !request.ReuseWindow {
		t.Fatalf("forwarded directory = %q, want %q", request.Directory, want)
	}
}

func TestHandoffResolvesBareDirectoryRelativeToCaller(t *testing.T) {
	caller := t.TempDir()
	sub := filepath.Join(caller, "项目 B")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(caller)
	args := handoffArguments([]string{"项目 B"}, false)
	t.Chdir(t.TempDir()) // 模拟已运行副本的工作目录不同
	request, ok := workbench.ParseLocalTerminalLaunch(args)
	if !ok || request.Directory != sub || request.ReuseWindow {
		t.Fatalf("forwarded bare directory = %+v, %v; want dir=%q reuse=false", request, ok, sub)
	}
}

func TestHandoffMultipleDirectoriesPreservesAllPaths(t *testing.T) {
	caller := t.TempDir()
	first := filepath.Join(caller, "dir-a")
	second := filepath.Join(caller, "dir-b")
	if err := os.MkdirAll(first, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(caller)
	args := handoffArguments([]string{"dir-a", "dir-b"}, false)
	t.Chdir(t.TempDir())
	request, ok := workbench.ParseLocalTerminalLaunch(args)
	if !ok || request.Directory != first || !reflect.DeepEqual(request.ExtraDirectories, []string{second}) || request.ReuseWindow {
		t.Fatalf("forwarded multi-dir = %+v, %v; want dir=%q extra=%q reuse=false", request, ok, first, []string{second})
	}
}

func TestEphemeralLocalStartupPlacementDoesNotClaimWindow1(t *testing.T) {
	dir := t.TempDir()
	newWinReq := &workbench.LocalTerminalLaunch{Directory: dir, ReuseWindow: false}
	reuseReq := &workbench.LocalTerminalLaunch{Directory: dir, ReuseWindow: true}

	if !isEphemeralLocalStartup(false, newWinReq) {
		t.Fatal("expected non-reuse local launch to be ephemeral")
	}
	if isEphemeralLocalStartup(false, reuseReq) {
		t.Fatal("expected --reuse-window local launch not to be ephemeral")
	}
	if isEphemeralLocalStartup(true, newWinReq) {
		t.Fatal("expected elevated run not to use ephemeral local startup")
	}

	ephemeralPlace := initialWindowPlacement(3, true, false, true, newWinReq)
	if !ephemeralPlace.blank || !ephemeralPlace.ephemeralTerminalOnly || ephemeralPlace.rememberFrame || !ephemeralPlace.initGlobalShortcut || ephemeralPlace.windowID != 3 || ephemeralPlace.localTerminal != newWinReq {
		t.Fatalf("ephemeral startup placement = %+v, want blank ephemeral window 3 without rememberFrame", ephemeralPlace)
	}

	regularPlace := initialWindowPlacement(1, true, false, false, reuseReq)
	if regularPlace.blank || regularPlace.ephemeralTerminalOnly || !regularPlace.rememberFrame || !regularPlace.initGlobalShortcut || regularPlace.windowID != 1 || regularPlace.localTerminal != reuseReq {
		t.Fatalf("regular startup placement = %+v, want regular window 1 with rememberFrame", regularPlace)
	}
}

func TestPendingOpenFileDirectoryLaunchesAsEphemeralFirstWindow(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "alpha")
	dirB := filepath.Join(root, "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(root, "readme.md")
	if err := os.WriteFile(doc, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("single folder from OnOpenFile becomes ephemeral firstLocal", func(t *testing.T) {
		var set windowSet
		set.launch([]string{dirA})
		req, ok := set.takePendingDirectoryLaunch()
		if !ok || req == nil || req.Directory != dirA || len(req.ExtraDirectories) != 0 || req.ReuseWindow {
			t.Fatalf("takePendingDirectoryLaunch = %+v, %v; want dir=%q reuse=false", req, ok, dirA)
		}
		if set.hasPending() {
			t.Fatal("pending directory launch must be consumed so windows.add does not open a second window")
		}
		if !isEphemeralLocalStartup(false, req) {
			t.Fatal("expected OnOpenFile directory launch to trigger ephemeral cold start")
		}
	})

	t.Run("multiple folders from OnOpenFile merge into one ephemeral window", func(t *testing.T) {
		var set windowSet
		set.launch([]string{dirA})
		set.launch([]string{dirB})
		req, ok := set.takePendingDirectoryLaunch()
		if !ok || req == nil || req.Directory != dirA || !reflect.DeepEqual(req.ExtraDirectories, []string{dirB}) || req.ReuseWindow {
			t.Fatalf("takePendingDirectoryLaunch = %+v, %v; want dir=%q extra=%q reuse=false", req, ok, dirA, []string{dirB})
		}
		if set.hasPending() {
			t.Fatal("expected pending queue to be empty after consuming directories")
		}
	})

	t.Run("mixed file and folder leaves pending intact", func(t *testing.T) {
		var set windowSet
		set.launch([]string{dirA})
		set.launch([]string{doc})
		req, ok := set.takePendingDirectoryLaunch()
		if ok || req != nil {
			t.Fatalf("takePendingDirectoryLaunch = %+v, %v; want nil, false for mixed launch", req, ok)
		}
		if !set.hasPending() {
			t.Fatal("mixed pending launches must remain queued for the first regular window")
		}
	})
}

type recordingQuitWindow struct {
	fakeQuitWindow
	launches [][]string
}

func (w *recordingQuitWindow) Launch(args []string) {
	w.launches = append(w.launches, append([]string(nil), args...))
}

func TestWarmOpenFilesBatchStaysGroupedAndSeparateActionsStaySeparate(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "alpha")
	dirB := filepath.Join(root, "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	win := &recordingQuitWindow{}
	set := windowSet{states: []quitWindow{win}}

	// One Finder / `open -a` batch with two directories reaches the window as one launch.
	set.launch([]string{dirA, dirB})
	// Two independent open actions reach the window as two separate launches.
	set.launch([]string{dirA})
	set.launch([]string{dirB})

	want := [][]string{
		{dirA, dirB},
		{dirA},
		{dirB},
	}
	if !reflect.DeepEqual(win.launches, want) {
		t.Fatalf("launches = %q, want %q", win.launches, want)
	}
}

func TestMarkdownLaunchRoutesToRegularWindowWhenEphemeralIsLast(t *testing.T) {
	root := t.TempDir()
	doc := filepath.Join(root, "notes.md")
	if err := os.WriteFile(doc, []byte("# notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("routes to existing regular window instead of last ephemeral terminal", func(t *testing.T) {
		regular := &recordingQuitWindow{}
		ephemeral := &recordingQuitWindow{fakeQuitWindow: fakeQuitWindow{noNotes: true}}
		openedNew := 0
		set := windowSet{
			states: []quitWindow{regular, ephemeral},
			openNotesWindow: func() error {
				openedNew++
				return nil
			},
		}

		set.launch([]string{doc})

		if openedNew != 0 {
			t.Fatalf("opened %d new windows, want 0 when a regular window exists", openedNew)
		}
		if len(ephemeral.launches) != 0 {
			t.Fatalf("ephemeral terminal received markdown launch: %q", ephemeral.launches)
		}
		if want := [][]string{{doc}}; !reflect.DeepEqual(regular.launches, want) {
			t.Fatalf("regular window launches = %q, want %q", regular.launches, want)
		}
	})

	t.Run("opens a new regular window when only ephemeral terminals exist", func(t *testing.T) {
		ephemeral := &recordingQuitWindow{fakeQuitWindow: fakeQuitWindow{noNotes: true}}
		var created *recordingQuitWindow
		var set windowSet
		set.states = []quitWindow{ephemeral}
		set.setOpenNotesWindow(func() error {
			created = &recordingQuitWindow{}
			set.add(created)
			return nil
		})

		set.launch([]string{doc})

		if created == nil {
			t.Fatal("expected a new regular window to be opened for Markdown")
		}
		if len(ephemeral.launches) != 0 {
			t.Fatalf("ephemeral terminal received markdown launch: %q", ephemeral.launches)
		}
		if want := [][]string{{doc}}; !reflect.DeepEqual(created.launches, want) {
			t.Fatalf("new regular window launches = %q, want %q", created.launches, want)
		}
	})
}

func TestMixedDirectoryAndMarkdownBatchDispatchesByType(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "alpha")
	dirB := filepath.Join(root, "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(root, "readme.md")
	if err := os.WriteFile(doc, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("warm mixed batch with ephemeral last sends markdown to regular and dirs together", func(t *testing.T) {
		regular := &recordingQuitWindow{}
		ephemeral := &recordingQuitWindow{fakeQuitWindow: fakeQuitWindow{noNotes: true}}
		set := windowSet{states: []quitWindow{regular, ephemeral}}

		set.launch([]string{dirA, doc, dirB})

		if want := [][]string{{doc}}; !reflect.DeepEqual(regular.launches, want) {
			t.Fatalf("regular launches = %q, want %q", regular.launches, want)
		}
		if want := [][]string{{dirA, dirB}}; !reflect.DeepEqual(ephemeral.launches, want) {
			t.Fatalf("ephemeral launches = %q, want %q", ephemeral.launches, want)
		}
	})

	t.Run("warm mixed batch with only ephemeral opens regular window without losing pending notes to new ephemeral window", func(t *testing.T) {
		ephemeral := &recordingQuitWindow{fakeQuitWindow: fakeQuitWindow{noNotes: true}}
		var set windowSet
		set.states = []quitWindow{ephemeral}
		openTriggered := 0
		set.setOpenNotesWindow(func() error {
			openTriggered++
			return nil
		})

		set.launch([]string{dirA, doc, dirB})

		if openTriggered != 1 {
			t.Fatalf("openNotesWindow called %d times, want 1", openTriggered)
		}
		if want := [][]string{{dirA, dirB}}; !reflect.DeepEqual(ephemeral.launches, want) {
			t.Fatalf("ephemeral launches = %q, want %q", ephemeral.launches, want)
		}
		// Another ephemeral window joining first must not steal pending Markdown documents.
		extraEphemeral := &recordingQuitWindow{fakeQuitWindow: fakeQuitWindow{noNotes: true}}
		set.add(extraEphemeral)
		if len(extraEphemeral.launches) != 0 {
			t.Fatalf("new ephemeral window stole pending markdown launches: %q", extraEphemeral.launches)
		}
		// Once the new regular window joins, it receives the pending Markdown batch.
		regular := &recordingQuitWindow{}
		set.add(regular)
		if want := [][]string{{doc}}; !reflect.DeepEqual(regular.launches, want) {
			t.Fatalf("new regular window launches = %q, want %q", regular.launches, want)
		}
	})

	t.Run("cold mixed batch splits into pending markdown and directory batches", func(t *testing.T) {
		var set windowSet
		set.launch([]string{dirA, doc, dirB})
		if req, ok := set.takePendingDirectoryLaunch(); ok || req != nil {
			t.Fatalf("mixed cold batch must not be treated as pure-directory launch: %+v, %v", req, ok)
		}
		first := &recordingQuitWindow{}
		set.add(first)
		want := [][]string{{doc}, {dirA, dirB}}
		if !reflect.DeepEqual(first.launches, want) {
			t.Fatalf("cold mixed launches = %q, want %q", first.launches, want)
		}
	})
}

func TestHandoffKeepsLocalLaunchCommandAsOneArgument(t *testing.T) {
	command := `echo "hello world" && printf '%s' "$HOME"`
	args := handoffArguments([]string{"--reuse-window", "--dir", "项目 A", "--command", command}, false)
	request, ok := workbench.ParseLocalTerminalLaunch(args)
	if !ok || request.Command != command || !request.ReuseWindow {
		t.Fatalf("forwarded command launch = %+v, %v; want command %q", request, ok, command)
	}
}

func TestBackgroundLocalLaunchIsIgnoredOnStartupAndHandoff(t *testing.T) {
	for _, args := range [][]string{
		{"--background", "--dir", "project"},
		{"--local-shell=pwsh", "--reuse-window", "--background", "--dir", "project"},
		{"--background", "--command", "echo hello"},
	} {
		initial, background := launchArguments(args)
		if !background || len(initial) != 0 {
			t.Errorf("%q on startup: background %v, requests %q", args, background, initial)
		}
		if got := handoffArguments(initial, background); !reflect.DeepEqual(got, []string{"--background"}) {
			t.Errorf("%q on handoff: got %q, want only --background", args, got)
		}
	}
}

func TestOnlyReuseWindowRaisesTheInitialLocalWindow(t *testing.T) {
	dir := t.TempDir()
	for _, test := range []struct {
		args []string
		want bool
	}{
		{[]string{"--dir", dir}, false},
		{[]string{"--reuse-window", "--dir", dir}, true},
		{[]string{"--background", "--reuse-window", "--dir", dir}, false},
	} {
		args, background := launchArguments(test.args)
		place := placement{}
		if request, ok := workbench.ParseLocalTerminalLaunch(args); ok {
			place.localTerminal = &request
		}
		if got := place.raiseForLocalLaunch(background); got != test.want {
			t.Errorf("%q: raise = %v, want %v", test.args, got, test.want)
		}
	}
}

func TestADataDirectoryIsACopyOfItsOwn(t *testing.T) {
	if instanceID("") != applicationID || instanceID("/a") == instanceID("/b") || instanceID("/a") == applicationID {
		t.Fatalf("ids %q %q %q", instanceID(""), instanceID("/a"), instanceID("/b"))
	}
}

func TestClaimIdentityCanonicalizesDataDirectories(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "new", "nested")
	absoluteMissing, err := claimInstanceID(missing)
	if err != nil {
		t.Fatal(err)
	}
	relativeMissing, err := claimInstanceID(relativePathFrom(t, dir, missing))
	if err != nil {
		t.Fatal(err)
	}
	if relativeMissing != absoluteMissing {
		t.Fatal("the relative path was not anchored to the working directory")
	}

	if got, err := claimInstanceID(""); err != nil || (got == applicationID) == buildinfo.Development {
		t.Fatalf("default id %q, %v", got, err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Setenv("HOME", dir)
	}
	defaultDir, err := defaultDataDir()
	if err != nil {
		t.Fatal(err)
	}
	implicit, err := claimInstanceID("")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := claimInstanceID(defaultDir); err != nil || got != implicit {
		t.Fatalf("explicit default id %q, %v", got, err)
	}
	explicit, err := claimInstanceID(filepath.Join(dir, "new", "nested"))
	if err != nil {
		t.Fatal(err)
	}
	if explicit != absoluteMissing {
		t.Fatalf("explicit new directory id %q, want %q", explicit, absoluteMissing)
	}

	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	realID, err := claimInstanceID(real)
	if err != nil {
		t.Fatal(err)
	}
	linkID, err := claimInstanceID(link)
	if err != nil {
		t.Fatal(err)
	}
	if realID != linkID {
		t.Fatalf("a symbolic link has another claim: %q != %q", linkID, realID)
	}

	deep := filepath.Join(real, "deep")
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(real, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	deepLink := filepath.Join(dir, "deep-link")
	if err := os.Symlink(deep, deepLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	throughSuffixPath := deepLink + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "other"
	throughSuffix, err := canonicalPath(throughSuffixPath)
	if err != nil {
		t.Fatal(err)
	}
	wantThroughSuffix, err := canonicalPath(other)
	if err != nil {
		t.Fatal(err)
	}
	if throughSuffix != wantThroughSuffix {
		t.Fatalf("a symlink before .. resolved to %q, want %q", throughSuffix, wantThroughSuffix)
	}
	missingThroughSuffixPath := deepLink + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "missing"
	missingThroughSuffix, err := canonicalPath(missingThroughSuffixPath)
	if err != nil {
		t.Fatal(err)
	}
	realCanonical, err := canonicalPath(real)
	if err != nil {
		t.Fatal(err)
	}
	wantMissing := filepath.Join(realCanonical, "missing")
	if missingThroughSuffix != wantMissing {
		t.Fatalf("a missing suffix resolved to %q, want %q", missingThroughSuffix, wantMissing)
	}
}

func TestClaimIdentityCanonicalizesCaseAliases(t *testing.T) {
	dir := t.TempDir()
	actual := filepath.Join(dir, "Data")
	if err := os.Mkdir(actual, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "DATA")
	actualInfo, err := os.Stat(actual)
	if err != nil {
		t.Fatal(err)
	}
	aliasInfo, err := os.Stat(alias)
	if err != nil || !os.SameFile(actualInfo, aliasInfo) {
		t.Skip("the test volume distinguishes names by case")
	}
	actualID, err := claimInstanceID(actual)
	if err != nil {
		t.Fatal(err)
	}
	aliasID, err := claimInstanceID(alias)
	if err != nil {
		t.Fatal(err)
	}
	if aliasID != actualID {
		t.Fatalf("a case alias has another claim: %q != %q", aliasID, actualID)
	}
}

// TestClaimIdentityFollowsALinkedPath covers what a Scoop install looks like:
// the version directory sits behind a junction (a symlink off Windows) and the
// data folder is reached through it. Lstat describes the link itself, so a walk
// that only compared that with the directory it names reported no on-disk case
// and the app refused to start.
func TestClaimIdentityFollowsALinkedPath(t *testing.T) {
	dir := t.TempDir()
	version := filepath.Join(dir, "0.3.0")
	if err := os.MkdirAll(filepath.Join(version, "motty-data"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "current")
	if runtime.GOOS == "windows" {
		// A junction, as Scoop makes it, needs no privilege.
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, version).CombinedOutput(); err != nil {
			t.Skipf("cannot make a junction: %v: %s", err, out)
		}
	} else if err := os.Symlink(version, link); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}

	// The volume is normalized to lower case on Windows, so the whole path is
	// compared without regard to case; the component names keep their spelling.
	if spelled, err := canonicalExistingCase(link); err != nil {
		t.Fatalf("a link component has no on-disk case: %v", err)
	} else if !strings.EqualFold(spelled, link) || filepath.Base(spelled) != filepath.Base(link) {
		t.Fatalf("canonicalExistingCase(%q) = %q", link, spelled)
	}

	dataDir := filepath.Join(link, "motty-data")
	first, err := claimInstanceID(dataDir)
	if err != nil {
		t.Fatalf("a data folder through a link has no claim: %v", err)
	}
	again, err := claimInstanceID(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatalf("the same path claimed %q and then %q", first, again)
	}
	if first == applicationID {
		t.Fatal("a linked data folder used the default claim")
	}
}

func TestClaimIdentityNormalizesVolumeCase(t *testing.T) {
	if got, want := canonicalVolume(`\\Server\Share`), `\\server\share`; got != want {
		t.Fatalf("UNC volume = %q, want %q", got, want)
	}
	if got, want := canonicalVolume(`C:`), `c:`; got != want {
		t.Fatalf("drive volume = %q, want %q", got, want)
	}
}

func TestClaimIdentityRejectsAPathItCannotResolve(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(parent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := claimInstanceID(filepath.Join(parent, "child")); err == nil {
		t.Fatal("a path below a file got a claim")
	}
}

func TestHeadlessNeedsAnExplicitNonDefaultDataDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Setenv("HOME", dir)
	}
	if err := headlessClaim(""); err == nil {
		t.Fatal("headless accepted no data directory")
	}
	defaultDir, err := defaultDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(defaultDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := headlessClaim(defaultDir); err == nil {
		t.Fatal("headless accepted the default data directory")
	}
	caseAlias := filepath.Join(filepath.Dir(defaultDir), strings.ToUpper(filepath.Base(defaultDir)))
	defaultInfo, defaultErr := os.Stat(defaultDir)
	aliasInfo, aliasErr := os.Stat(caseAlias)
	if defaultErr == nil && aliasErr == nil && os.SameFile(defaultInfo, aliasInfo) && caseAlias != defaultDir {
		if err := headlessClaim(caseAlias); err == nil {
			t.Fatal("headless accepted a case alias of the default data directory")
		}
	}
	testDir := filepath.Join(dir, "headless-test")
	if err := os.Mkdir(testDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := headlessClaim(testDir); err != nil {
		t.Fatalf("headless rejected a test directory: %v", err)
	}
}

// The window records the windows write and the ones the launcher reads must be
// the same file, including when the data directory is the platform default. An
// empty path reads nothing and quietly opens one window per launch.
func TestStateDatabasePathFallsBackToTheDefaultDataDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Setenv("HOME", dir)
	}
	t.Setenv("MOTTY_DATA_DIR", "")
	explicit := filepath.Join(dir, "explicit")
	t.Setenv("MOTTY_DATA_DIR", explicit)
	if got := stateDatabasePath(); got != filepath.Join(explicit, "config.db") {
		t.Fatalf("explicit data directory: got %q", got)
	}
	t.Setenv("MOTTY_DATA_DIR", "")
	defaultDir, err := defaultDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if got := stateDatabasePath(); got != filepath.Join(defaultDir, "config.db") {
		t.Fatalf("default data directory: got %q, want %q", got, filepath.Join(defaultDir, "config.db"))
	}
}

func relativePathFrom(t *testing.T, base, target string) string {
	t.Helper()
	current, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(current); err != nil {
			t.Fatal(err)
		}
	})
	relative, err := filepath.Rel(base, target)
	if err != nil {
		t.Fatal(err)
	}
	return relative
}

func TestBuildIdentityDoesNotChangeSharedDataNames(t *testing.T) {
	if buildinfo.ProductName == "" || applicationID != "dev.motty.app" || vault.KeyService != "motty vault" {
		t.Fatalf("product=%q application=%q vault=%q", buildinfo.ProductName, applicationID, vault.KeyService)
	}
}

// Windows reports a path below a file as missing rather than as a bad
// directory, so the walk up a missing tail has to stop on a directory whatever
// the resolver says.
func TestCanonicalPathRejectsAFileAnchoringAMissingTail(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(file, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(file, "child")
	// What Windows returns for the child, leaving the file itself resolvable.
	asWindows := func(path string) (string, error) {
		if path == child {
			return "", &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}
		}
		return filepath.EvalSymlinks(path)
	}
	if _, err := canonicalPathWith(child, asWindows); err == nil {
		t.Fatal("a path below a file was canonicalized")
	}
	if _, err := canonicalPathWith(child, filepath.EvalSymlinks); err == nil {
		t.Fatal("a path below a file was canonicalized by the resolver")
	}
}

func TestOnlyInteractiveHandoffsMayBringAWindowForward(t *testing.T) {
	for _, test := range []struct {
		args     []string
		elevated bool
		want     bool
	}{
		{nil, false, true},
		{[]string{"--reuse-window"}, false, true},
		{[]string{"--local-shell", "--dir=C:/proj"}, false, true},
		{[]string{"--background"}, false, false},
		{[]string{"--reuse-window", "--background"}, false, false},
		{[]string{"ssh://host"}, true, false},
	} {
		if got := handoffAllowsForeground(test.args, test.elevated); got != test.want {
			t.Errorf("handoffAllowsForeground(%q, %v) = %v, want %v", test.args, test.elevated, got, test.want)
		}
	}
}

func TestAnElevatedCopyRefusesLocalShellsFromLowerRights(t *testing.T) {
	local := []string{"--local-shell", "--dir=" + t.TempDir()}
	command := []string{"--command", "echo hello"}
	bareDir := []string{t.TempDir()}
	for _, test := range []struct {
		name                          string
		args                          []string
		processElevated, peerElevated bool
		want                          bool
	}{
		{"ordinary copy accepts", local, false, false, true},
		{"elevated copy accepts elevated peer", local, true, true, true},
		{"elevated copy refuses lower peer", local, true, false, false},
		{"elevated copy refuses lower peer command", command, true, false, false},
		{"elevated copy refuses lower peer directory", bareDir, true, false, false},
		{"elevated copy opens links from lower peer", []string{"ssh://host"}, true, false, true},
		{"elevated copy forwards login start", []string{"--background"}, true, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := acceptForwardedLaunch(test.args, test.processElevated, test.peerElevated); got != test.want {
				t.Fatalf("acceptForwardedLaunch(%q, %v, %v) = %v, want %v", test.args, test.processElevated, test.peerElevated, got, test.want)
			}
		})
	}
}

func TestPendingSizedLinkSizesTheFirstWindow(t *testing.T) {
	var set windowSet
	set.launch([]string{"rdp://alice@bastion.example:3389?shell=user+OTP%3A123456&size=1600x900"})
	if size, ok := set.pendingLaunchSize(); !ok || size != (gfx.Size{Width: 1600, Height: 900}) {
		t.Fatalf("pending launch size = %v, %v; want 1600x900", size, ok)
	}
	var fixed windowSet
	fixed.launch([]string{"rdp://alice@win.example.com?resolution=1920x1080"})
	if size, ok := fixed.pendingLaunchSize(); ok {
		t.Fatalf("a fixed-resolution link asked for window size %v", size)
	}
}
