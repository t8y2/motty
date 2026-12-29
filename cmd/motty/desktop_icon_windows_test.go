package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/vivaui/viva/app"
	win32 "golang.org/x/sys/windows"
	"motty/internal/workbench"
)

func TestDesktopIconPersistsEveryWindowsSizeAndChangesResource(t *testing.T) {
	dir := t.TempDir()
	icon := workbench.AppIcon()
	first, err := writeDesktopIcon(dir, icon)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if count := binary.LittleEndian.Uint16(data[4:6]); count != 14 {
		t.Fatalf("ICO has %d resolutions, want 14", count)
	}
	info, _ := os.Stat(first)
	if same, err := writeDesktopIcon(dir, icon); err != nil || same != first {
		t.Fatalf("reuse: %s, %v", same, err)
	}
	after, _ := os.Stat(first)
	if !after.ModTime().Equal(info.ModTime()) {
		t.Fatal("unchanged icon was rewritten")
	}
	icon.RGBA = bytes.Clone(icon.RGBA)
	icon.RGBA[0] ^= 255
	second, err := writeDesktopIcon(dir, icon)
	if err != nil || second == first {
		t.Fatalf("changed artwork reused shell cache key: %s %v", second, err)
	}
	if _, err := writeDesktopIcon(dir, app.WindowIcon{Size: 512}); err == nil {
		t.Fatal("invalid pixels accepted")
	}
}

func TestDesktopShortcutIconPathMatches(t *testing.T) {
	// The paths need not exist. None of them should be opened.
	const resource = `C:\Motty\icons\logo.ico`
	for _, tc := range []struct {
		path string
		want bool
	}{
		{resource, true},
		{`c:/motty/icons/./LOGO.ico`, true},
		{`C:\Motty\icons\other.ico`, false},
		{`D:\Motty\icons\logo.ico`, false},
		{`\\server.invalid\share\logo.ico`, false},
		{"", false},
	} {
		if got := shortcutIconPathMatches(tc.path, resource); got != tc.want {
			t.Errorf("shortcutIconPathMatches(%q, %q) = %v, want %v", tc.path, resource, got, tc.want)
		}
	}
}

func TestDesktopShortcutsChangeOnlyOwnedTargetsAndPreserveLaunch(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, _, _ := iconCoInit.Call(0, 2)
	if int32(status) < 0 {
		t.Fatalf("COM %#x", status)
	}
	defer iconCoUninit.Call()
	dir := t.TempDir()
	executable := filepath.Join(dir, "motty.exe")
	other := filepath.Join(dir, "unrelated.exe")
	for _, path := range []string{executable, other} {
		if err := os.WriteFile(path, []byte("not executed"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const args = `--background "路径 with spaces"`
	owned := filepath.Join(dir, "Renamed by user.lnk")
	unrelated := filepath.Join(dir, "Motty-looking but unrelated.lnk")
	createTestIconShortcut(t, owned, executable, args, dir)
	createTestIconShortcut(t, unrelated, other, "--other", dir)
	unrelatedBefore, _ := os.ReadFile(unrelated)
	resource, err := writeDesktopIcon(dir, workbench.AppIcon())
	if err != nil {
		t.Fatal(err)
	}
	if err := updateDesktopShortcuts(executable, resource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		t.Fatal(err)
	}
	unrelatedAfter, _ := os.ReadFile(unrelated)
	if !bytes.Equal(unrelatedBefore, unrelatedAfter) {
		t.Fatal("modified an unrelated shortcut")
	}
	link, persist := loadTestIconShortcut(t, owned)
	defer iconCOM(link, 2)
	defer iconCOM(persist, 2)
	var text [32768]uint16
	var index int32
	if err := iconCOM(link, 16, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), uintptr(unsafe.Pointer(&index))); err != nil {
		t.Fatal(err)
	}
	if got := win32.UTF16ToString(text[:]); !sameIconTestFile(got, resource) || index != 0 {
		t.Fatalf("shortcut icon = %q,%d, want %s,0", got, index, resource)
	}
	for method, want := range map[int]string{3: executable, 8: dir, 10: args} {
		text = [32768]uint16{}
		var err error
		if method == 3 {
			err = iconCOM(link, method, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), 0, 4)
		} else {
			err = iconCOM(link, method, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
		}
		got := win32.UTF16ToString(text[:])
		matches := got == want
		if method == 3 || method == 8 {
			matches = sameIconTestFile(got, want)
		}
		if err != nil || !matches {
			t.Fatalf("launch field %d = %q, want %q (%v)", method, win32.UTF16ToString(text[:]), want, err)
		}
	}
	store, err := iconQuery(link, &iidIconProperties)
	if err != nil {
		t.Fatal(err)
	}
	key := struct {
		Format win32.GUID
		ID     uint32
	}{
		win32.GUID{Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39, Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}}, 5,
	}
	var value struct {
		Kind     uint16
		Reserved [3]uint16
		Text     *uint16
		Tail     uintptr
	}
	if err := iconCOM(store, 5, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value))); err != nil {
		t.Fatal(err)
	}
	if value.Kind != 31 || win32.UTF16ToString(unsafe.Slice(value.Text, len("dev.motty.test")+1)) != "dev.motty.test" {
		t.Fatal("shortcut AppID does not match window grouping")
	}
	iconOle.NewProc("PropVariantClear").Call(uintptr(unsafe.Pointer(&value)))
	iconCOM(store, 2)
	// A second change must replace the location, rather than keep the first
	// path merely because this link already carries an explicit AppID.
	secondIcon := workbench.AppIcon()
	secondIcon.RGBA = bytes.Clone(secondIcon.RGBA)
	for i := 0; i < len(secondIcon.RGBA); i += 4 {
		secondIcon.RGBA[i+1], secondIcon.RGBA[i+2] = secondIcon.RGBA[i+2], secondIcon.RGBA[i+1]
	}
	secondResource, err := writeDesktopIcon(dir, secondIcon)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateDesktopShortcuts(executable, secondResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		t.Fatal(err)
	}
	secondLink, secondPersist := loadTestIconShortcut(t, owned)
	defer iconCOM(secondLink, 2)
	defer iconCOM(secondPersist, 2)
	if err := iconCOM(secondLink, 16, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), uintptr(unsafe.Pointer(&index))); err != nil {
		t.Fatal(err)
	}
	if got := win32.UTF16ToString(text[:]); !sameIconTestFile(got, secondResource) || sameIconTestFile(secondResource, resource) {
		t.Fatalf("second icon change was not persisted: %s", got)
	}
}

func sameIconTestFile(a, b string) bool {
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

func createTestIconShortcut(t *testing.T, path, target, args, dir string) {
	t.Helper()
	var link uintptr
	status, _, _ := iconCoCreate.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, uintptr(unsafe.Pointer(&iidShellLink)), uintptr(unsafe.Pointer(&link)))
	if int32(status) < 0 {
		t.Fatalf("create link %#x", status)
	}
	defer iconCOM(link, 2)
	for method, value := range map[int]string{20: target, 11: args, 9: dir} {
		encoded, err := win32.UTF16PtrFromString(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := iconCOM(link, method, uintptr(unsafe.Pointer(encoded))); err != nil {
			t.Fatal(err)
		}
	}
	persist, err := iconQuery(link, &iidPersistFile)
	if err != nil {
		t.Fatal(err)
	}
	defer iconCOM(persist, 2)
	encoded, _ := win32.UTF16PtrFromString(path)
	if err := iconCOM(persist, 6, uintptr(unsafe.Pointer(encoded)), 1); err != nil {
		t.Fatal(err)
	}
}

func loadTestIconShortcut(t *testing.T, path string) (uintptr, uintptr) {
	t.Helper()
	var link uintptr
	status, _, _ := iconCoCreate.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, uintptr(unsafe.Pointer(&iidShellLink)), uintptr(unsafe.Pointer(&link)))
	if int32(status) < 0 {
		t.Fatalf("create link %#x", status)
	}
	persist, err := iconQuery(link, &iidPersistFile)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := win32.UTF16PtrFromString(path)
	if err := iconCOM(persist, 5, uintptr(unsafe.Pointer(encoded)), 0); err != nil {
		t.Fatal(err)
	}
	return link, persist
}

func openTestShortcutHandle(t *testing.T, path string, access, share uint32) win32.Handle {
	t.Helper()
	encoded, err := win32.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := win32.CreateFile(encoded, access, share, nil, win32.OPEN_EXISTING, win32.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func testColoredIcon(t *testing.T, shift byte) app.WindowIcon {
	t.Helper()
	icon := workbench.AppIcon()
	icon.RGBA = bytes.Clone(icon.RGBA)
	icon.RGBA[0] ^= shift
	return icon
}

func assertShortcutIcon(t *testing.T, shortcutPath, wantResource, wantID string) {
	t.Helper()
	link, persist := loadTestIconShortcut(t, shortcutPath)
	defer iconCOM(link, 2)
	defer iconCOM(persist, 2)
	var text [32768]uint16
	var index int32
	if err := iconCOM(link, 16, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), uintptr(unsafe.Pointer(&index))); err != nil {
		t.Fatal(err)
	}
	if got := win32.UTF16ToString(text[:]); !sameIconTestFile(got, wantResource) || index != 0 {
		t.Fatalf("shortcut icon = %q,%d, want %q,0", got, index, wantResource)
	}
	store, err := iconQuery(link, &iidIconProperties)
	if err != nil {
		t.Fatal(err)
	}
	defer iconCOM(store, 2)
	if !shortcutHasAppID(store, wantID) {
		t.Fatalf("shortcut AppID mismatch, want %q", wantID)
	}
}

func TestDesktopShortcutSharingViolationRetries(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, _, _ := iconCoInit.Call(0, 2)
	if int32(status) < 0 {
		t.Fatalf("COM %#x", status)
	}
	defer iconCoUninit.Call()
	dir := t.TempDir()
	executable := filepath.Join(dir, "motty.exe")
	other := filepath.Join(dir, "other.exe")
	for _, path := range []string{executable, other} {
		if err := os.WriteFile(path, []byte("not executed"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	owned := filepath.Join(dir, "Motty.lnk")
	unrelated := filepath.Join(dir, "Other.lnk")
	createTestIconShortcut(t, owned, executable, "", dir)
	createTestIconShortcut(t, unrelated, other, "", dir)
	unrelatedBefore, err := os.ReadFile(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	firstResource, err := writeDesktopIcon(dir, testColoredIcon(t, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := updateDesktopShortcuts(executable, firstResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		t.Fatal(err)
	}
	infoBeforeNoop, err := os.Stat(owned)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateDesktopShortcuts(executable, firstResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		t.Fatal(err)
	}
	infoAfterNoop, err := os.Stat(owned)
	if err != nil {
		t.Fatal(err)
	}
	if !infoAfterNoop.ModTime().Equal(infoBeforeNoop.ModTime()) {
		t.Fatal("unchanged shortcut was rewritten")
	}

	// Read-only share lock on unrelated shortcut must be ignored cleanly.
	unrelatedLock := openTestShortcutHandle(t, unrelated, win32.GENERIC_READ, win32.FILE_SHARE_READ)
	defer win32.CloseHandle(unrelatedLock)

	// Read-only share lock on owned shortcut simulates Explorer inspecting the
	// .lnk after the previous SHCNE_UPDATEITEM.
	secondResource, err := writeDesktopIcon(dir, testColoredIcon(t, 0x55))
	if err != nil {
		t.Fatal(err)
	}
	readLock := openTestShortcutHandle(t, owned, win32.GENERIC_READ, win32.FILE_SHARE_READ)
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(150 * time.Millisecond)
		_ = win32.CloseHandle(readLock)
	}()
	if err := updateDesktopShortcuts(executable, secondResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		<-released
		t.Fatalf("updateDesktopShortcuts failed under transient read lock: %v", err)
	}
	<-released
	assertShortcutIcon(t, owned, secondResource, "dev.motty.test")

	// Exclusive lock simulates a brief writer/scanner lock during Load.
	thirdResource, err := writeDesktopIcon(dir, testColoredIcon(t, 0xaa))
	if err != nil {
		t.Fatal(err)
	}
	exclusiveLock := openTestShortcutHandle(t, owned, win32.GENERIC_READ|win32.GENERIC_WRITE, 0)
	released = make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(150 * time.Millisecond)
		_ = win32.CloseHandle(exclusiveLock)
	}()
	if err := updateDesktopShortcuts(executable, thirdResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		<-released
		t.Fatalf("updateDesktopShortcuts failed under transient exclusive lock: %v", err)
	}
	<-released
	assertShortcutIcon(t, owned, thirdResource, "dev.motty.test")

	unrelatedAfter, err := os.ReadFile(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unrelatedBefore, unrelatedAfter) {
		t.Fatal("modified unrelated shortcut")
	}
}

func TestDesktopShortcutPersistentSharingViolationReturnsError(t *testing.T) {
	saved := shortcutRetryDelays
	shortcutRetryDelays = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { shortcutRetryDelays = saved })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, _, _ := iconCoInit.Call(0, 2)
	if int32(status) < 0 {
		t.Fatalf("COM %#x", status)
	}
	defer iconCoUninit.Call()
	dir := t.TempDir()
	executable := filepath.Join(dir, "motty.exe")
	if err := os.WriteFile(executable, []byte("not executed"), 0600); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(dir, "Motty.lnk")
	createTestIconShortcut(t, owned, executable, "", dir)
	firstResource, err := writeDesktopIcon(dir, testColoredIcon(t, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := updateDesktopShortcuts(executable, firstResource, "dev.motty.test", []shortcutRoot{{dir, false}}); err != nil {
		t.Fatal(err)
	}
	secondResource, err := writeDesktopIcon(dir, testColoredIcon(t, 0x33))
	if err != nil {
		t.Fatal(err)
	}
	lock := openTestShortcutHandle(t, owned, win32.GENERIC_READ, win32.FILE_SHARE_READ)
	defer win32.CloseHandle(lock)
	err = updateDesktopShortcuts(executable, secondResource, "dev.motty.test", []shortcutRoot{{dir, false}})
	if !isRetryableShortcutError(err) {
		t.Fatalf("persistent sharing violation returned %v, want retryable HRESULT", err)
	}
}

func waitUpdaterIdle(t *testing.T, u *desktopShortcutUpdater) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		running := u.running
		u.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("desktopShortcutUpdater did not become idle")
}

func TestDesktopShortcutUpdaterCoalescesAndRetriesFailures(t *testing.T) {
	started := make(chan string, 10)
	releaseCanceled := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var calls []string
	failNext := false
	ignoreCancel := false
	u := &desktopShortcutUpdater{
		run: func(job desktopShortcutJob, cancel <-chan struct{}) error {
			mu.Lock()
			calls = append(calls, job.resource)
			shouldFail := failNext
			failNext = false
			blockRelease := ignoreCancel
			mu.Unlock()
			started <- job.resource
			if job.resource == "red" {
				if blockRelease {
					<-release
					return nil
				}
				select {
				case <-cancel:
					// Keep the first job in flight until all replacements are queued.
					<-releaseCanceled
					return errShortcutUpdateCanceled
				case <-release:
					return nil
				}
			}
			if shouldFail {
				return errors.New("boom")
			}
			return nil
		},
	}

	// Rapid sequence cancels the in-flight first choice and jumps straight to the last.
	u.submit(desktopShortcutJob{resource: "red"})
	if got := <-started; got != "red" {
		t.Fatalf("first run = %q, want red", got)
	}
	u.submit(desktopShortcutJob{resource: "blue"})
	u.submit(desktopShortcutJob{resource: "violet"})
	u.submit(desktopShortcutJob{resource: "green"})
	close(releaseCanceled)
	waitUpdaterIdle(t, u)
	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 2 || gotCalls[0] != "red" || gotCalls[1] != "green" {
		t.Fatalf("calls = %v, want [red green]", gotCalls)
	}

	// A failed update must not mark the target as applied.
	mu.Lock()
	failNext = true
	calls = nil
	mu.Unlock()
	u.submit(desktopShortcutJob{resource: "orange"})
	waitUpdaterIdle(t, u)
	u.mu.Lock()
	if u.hasApplied {
		u.mu.Unlock()
		t.Fatal("failed update falsely marked shortcut as applied")
	}
	u.mu.Unlock()
	u.submit(desktopShortcutJob{resource: "orange"})
	waitUpdaterIdle(t, u)
	mu.Lock()
	gotCalls = append([]string(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 2 || gotCalls[0] != "orange" || gotCalls[1] != "orange" {
		t.Fatalf("retry calls = %v, want [orange orange]", gotCalls)
	}

	// Switching away and back while the original update completes skips a redundant write.
	started = make(chan string, 10)
	mu.Lock()
	calls = nil
	ignoreCancel = true
	mu.Unlock()
	u.submit(desktopShortcutJob{resource: "red"})
	if got := <-started; got != "red" {
		t.Fatalf("run = %q, want red", got)
	}
	u.submit(desktopShortcutJob{resource: "blue"})
	u.submit(desktopShortcutJob{resource: "red"})
	close(release)
	waitUpdaterIdle(t, u)
	mu.Lock()
	gotCalls = append([]string(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 1 || gotCalls[0] != "red" {
		t.Fatalf("red->blue->red calls = %v, want [red]", gotCalls)
	}
}

func TestDesktopShortcutUpdaterWaitDrainsAndTimesOut(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	u := &desktopShortcutUpdater{
		run: func(desktopShortcutJob, <-chan struct{}) error {
			close(started)
			<-release
			return nil
		},
	}

	if !u.wait(0) {
		t.Fatal("idle updater wait returned false")
	}
	u.submit(desktopShortcutJob{resource: "green"})
	<-started
	if u.wait(20 * time.Millisecond) {
		t.Fatal("blocked updater wait returned true before completion")
	}
	close(release)
	if !u.wait(time.Second) {
		t.Fatal("updater wait did not observe completion")
	}
}

func TestDesktopShortcutUpdaterConvergesRealShortcutUnderContention(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, _, _ := iconCoInit.Call(0, 2)
	if int32(status) < 0 {
		t.Fatalf("COM %#x", status)
	}
	defer iconCoUninit.Call()
	dir := t.TempDir()
	executable := filepath.Join(dir, "motty.exe")
	if err := os.WriteFile(executable, []byte("not executed"), 0600); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(dir, "Motty.lnk")
	createTestIconShortcut(t, owned, executable, "", dir)
	resources := make([]string, 6)
	for i := range resources {
		path, err := writeDesktopIcon(dir, testColoredIcon(t, byte(i*37)))
		if err != nil {
			t.Fatal(err)
		}
		resources[i] = path
	}
	u := &desktopShortcutUpdater{run: applyDesktopShortcuts}
	roots := []shortcutRoot{{dir, false}}

	// Hold overlapping read locks while firing rapid color switches.
	stopLock := make(chan struct{})
	lockDone := make(chan struct{})
	go func() {
		defer close(lockDone)
		for i := 0; i < 6; i++ {
			encoded, err := win32.UTF16PtrFromString(owned)
			if err != nil {
				return
			}
			h, err := win32.CreateFile(encoded, win32.GENERIC_READ, win32.FILE_SHARE_READ, nil, win32.OPEN_EXISTING, win32.FILE_ATTRIBUTE_NORMAL, 0)
			if err == nil {
				time.Sleep(45 * time.Millisecond)
				_ = win32.CloseHandle(h)
			}
			select {
			case <-stopLock:
				return
			default:
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()

	for _, resource := range resources {
		u.submit(desktopShortcutJob{
			executable: executable,
			resource:   resource,
			id:         "dev.motty.test",
			roots:      roots,
		})
		time.Sleep(15 * time.Millisecond)
	}
	close(stopLock)
	<-lockDone
	waitUpdaterIdle(t, u)
	assertShortcutIcon(t, owned, resources[len(resources)-1], "dev.motty.test")
}
