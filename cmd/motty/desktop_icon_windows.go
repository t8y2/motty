package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/tools/winpkg"
	win32 "golang.org/x/sys/windows"
	"motty/internal/buildinfo"
	"motty/internal/datadir"
)

var desktopIcons struct {
	sync.Mutex
	paths map[[32]byte]string
}

var (
	errShortcutUpdateCanceled = errors.New("shortcut update canceled")
	shortcutRetryDelays       = []time.Duration{
		25 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		800 * time.Millisecond,
		800 * time.Millisecond,
	}
	shortcutFlushTimeout  = 5 * time.Second
	desktopShortcutSync   = desktopShortcutUpdater{run: applyDesktopShortcuts}
	desktopShortcutNotify = desktopShortcutNotifier{send: sendDesktopShortcutNotify}
)

// desktopShortcutNotifier delivers SHChangeNotify(SHCNF_FLUSH) off the
// shortcut writer goroutine so a slow shell component cannot block newer
// shortcut writes or exhaust the shutdown flush timeout. Pending notifications
// are coalesced by path so only one goroutine runs at a time.
type desktopShortcutNotifier struct {
	mu      sync.Mutex
	running bool
	pending map[string]struct{}
	order   []string
	send    func(event, flags uintptr, path string)
}

func (n *desktopShortcutNotifier) enqueue(path string) {
	n.mu.Lock()
	if n.pending == nil {
		n.pending = make(map[string]struct{})
	}
	if _, exists := n.pending[path]; !exists {
		n.pending[path] = struct{}{}
		n.order = append(n.order, path)
	}
	start := !n.running
	if start {
		n.running = true
	}
	n.mu.Unlock()
	if start {
		go n.loop()
	}
}

func (n *desktopShortcutNotifier) loop() {
	for {
		n.mu.Lock()
		if len(n.order) == 0 {
			n.order = nil
			n.running = false
			n.mu.Unlock()
			return
		}
		path := n.order[0]
		n.order = n.order[1:]
		delete(n.pending, path)
		sendFn := n.send
		n.mu.Unlock()

		if sendFn != nil {
			sendFn(shcneUpdateItem, shcnfPathW|shcnfFlush, path)
		}
	}
}

func (n *desktopShortcutNotifier) setSend(fn func(event, flags uintptr, path string)) func(event, flags uintptr, path string) {
	n.mu.Lock()
	prev := n.send
	n.send = fn
	n.mu.Unlock()
	return prev
}

func (n *desktopShortcutNotifier) waitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		n.mu.Lock()
		idle := !n.running && len(n.order) == 0
		n.mu.Unlock()
		if idle {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

const (
	maxDesktopIconPad = 64
	shcneUpdateItem   = 0x2000
	shcnfPathW        = 0x0005
	shcnfFlush        = 0x1000
)

type desktopShortcutJob struct {
	executable string
	resource   string
	id         string
	roots      []shortcutRoot
}

func (a desktopShortcutJob) equal(b desktopShortcutJob) bool {
	return a.executable == b.executable &&
		a.resource == b.resource &&
		a.id == b.id &&
		slices.Equal(a.roots, b.roots)
}

// desktopShortcutUpdater serializes shortcut writes off the UI thread and
// coalesces rapid color switches so only the latest selection needs to win.
type desktopShortcutUpdater struct {
	mu         sync.Mutex
	running    bool
	desired    desktopShortcutJob
	desiredSeq uint64
	applied    desktopShortcutJob
	hasApplied bool
	cancel     chan struct{}
	idle       chan struct{}
	run        func(desktopShortcutJob, <-chan struct{}) error
}

func (u *desktopShortcutUpdater) submit(job desktopShortcutJob) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.hasApplied && !u.running && u.applied.equal(job) {
		return
	}
	if u.running && u.desired.equal(job) {
		return
	}
	u.desired = job
	u.desiredSeq++
	if u.cancel != nil {
		close(u.cancel)
		u.cancel = nil
	}
	if !u.running {
		u.running = true
		u.idle = make(chan struct{})
		go u.loop()
	}
}

func (u *desktopShortcutUpdater) loop() {
	for {
		u.mu.Lock()
		job := u.desired
		seq := u.desiredSeq
		if u.hasApplied && u.applied.equal(job) {
			u.finishLocked()
			u.mu.Unlock()
			return
		}
		// Invalidate before writing: a later failure may happen after a partial
		// update, so the previously applied shortcut state can no longer be trusted.
		u.hasApplied = false
		cancel := make(chan struct{})
		u.cancel = cancel
		runFn := u.run
		u.mu.Unlock()

		err := runFn(job, cancel)

		u.mu.Lock()
		if u.cancel == cancel {
			u.cancel = nil
		}
		superseded := seq != u.desiredSeq
		if err == nil {
			u.applied = job
			u.hasApplied = true
		} else if !errors.Is(err, errShortcutUpdateCanceled) {
			log.Printf("motty: desktop shortcuts: %v", err)
		}
		if !superseded {
			u.finishLocked()
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()
	}
}

func (u *desktopShortcutUpdater) finishLocked() {
	u.running = false
	if u.idle != nil {
		close(u.idle)
		u.idle = nil
	}
}

// wait blocks until any pending shortcut sync finishes or timeout elapses.
func (u *desktopShortcutUpdater) wait(timeout time.Duration) bool {
	u.mu.Lock()
	if !u.running || u.idle == nil {
		u.mu.Unlock()
		return true
	}
	done := u.idle
	u.mu.Unlock()
	if timeout <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func flushDesktopShortcuts() {
	deadline := time.Now().Add(shortcutFlushTimeout)
	if !desktopShortcutSync.wait(time.Until(deadline)) {
		log.Printf("motty: desktop shortcuts: timed out waiting for final sync on shutdown")
		return
	}
	if remaining := time.Until(deadline); remaining > 0 {
		if !desktopShortcutNotify.waitIdle(remaining) {
			log.Printf("motty: desktop shortcuts: timed out waiting for shell icon refresh on shutdown")
		}
	}
}

func applyDesktopShortcuts(job desktopShortcutJob, cancel <-chan struct{}) error {
	executable := job.executable
	if executable == "" {
		var err error
		executable, err = os.Executable()
		if err != nil {
			return err
		}
	}
	roots := job.roots
	if roots == nil {
		roots = desktopShortcutRoots()
	}
	return updateDesktopShortcutsCancelable(executable, job.resource, job.id, roots, cancel)
}

func desktopTaskbarRelaunchName() string {
	// Explorer starts the executable outside this process's environment.
	// A custom data directory or elevated shell needs its own launch context.
	if os.Getenv(datadir.Variable) != "" || elevatedRun {
		return ""
	}
	return buildinfo.ProductName
}

func desktopWindowClass() string {
	id, err := claimInstanceID(datadir.Current().Dir)
	if err != nil {
		log.Printf("motty: desktop identity: %v", err)
		id = applicationID
	}
	if elevatedRun {
		// Its own taskbar button, apart from the user's windows.
		id += elevatedClaimSuffix
	}
	return id
}

// The shell needs a file that outlives the process. Content-addressed resources
// prevent Explorer from reusing a cached green icon when the choice changes.
// Neither the installed executable nor the installer's icon is rewritten.
func desktopWindowIcon(icon app.WindowIcon) app.WindowIcon {
	if os.Getenv("VIVA_HEADLESS") != "" || elevatedRun {
		// The resources and shortcuts are files of the user's profile and Start
		// menu, which an elevated copy does not write.
		return icon
	}
	desktopIcons.Lock()
	digest := sha256.Sum256(icon.RGBA)
	path := desktopIcons.paths[digest]
	if path == "" {
		dir := datadir.Current().Dir
		if dir == "" {
			var err error
			dir, err = defaultDataDir()
			if err != nil {
				desktopIcons.Unlock()
				log.Printf("motty: desktop icon directory: %v", err)
				return icon
			}
		}
		var err error
		path, err = writeDesktopIcon(filepath.Join(dir, "icons"), icon)
		if err != nil {
			desktopIcons.Unlock()
			log.Printf("motty: desktop icon resource: %v", err)
			return icon
		}
		if desktopIcons.paths == nil {
			desktopIcons.paths = make(map[[32]byte]string)
		}
		desktopIcons.paths[digest] = path
	}
	desktopIcons.Unlock()
	icon.ResourcePath = path
	// Profiles and portable/dev copies must not take over the installed copy's
	// shortcuts. Their own window/taskbar still receives its resource and AppID.
	if os.Getenv(datadir.Variable) == "" && !datadir.Current().Portable && !buildinfo.Development {
		desktopShortcutSync.submit(desktopShortcutJob{
			resource: path,
			id:       desktopWindowClass(),
		})
	}
	return icon
}

func writeDesktopIcon(dir string, icon app.WindowIcon) (string, error) {
	if icon.Size < 1 || icon.Size > 1024 || len(icon.RGBA) != icon.Size*icon.Size*4 {
		return "", fmt.Errorf("invalid desktop icon pixels")
	}
	source := &image.NRGBA{Pix: icon.RGBA, Stride: icon.Size * 4, Rect: image.Rect(0, 0, icon.Size, icon.Size)}
	data, _, err := winpkg.EncodeICO(source)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	prefix := fmt.Sprintf("logo-%x", digest[:12])
	name, reuse, err := chooseDesktopIconName(dir, prefix, data)
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	if reuse {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".logo-*.ico")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func isDesktopIconVariant(name, prefix string) bool {
	if name == prefix+".ico" {
		return true
	}
	rest, ok := strings.CutPrefix(name, prefix+"-")
	if !ok {
		return false
	}
	pad, ok := strings.CutSuffix(rest, ".ico")
	return ok && pad != "" && strings.Trim(pad, "x") == ""
}

// Explorer keys a .lnk file's cached icon by (path, fileSize, floor(mtime, 2s)).
// Assigning a distinct filename length per icon resource gives each color its
// own .lnk file size so rapid switches within the same 2-second bucket cannot
// collide on a stale shell cache entry.
func chooseDesktopIconName(dir, prefix string, data []byte) (string, bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	var matching []string
	usedLengths := make(map[int]bool, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "logo-") || !strings.HasSuffix(name, ".ico") {
			continue
		}
		if isDesktopIconVariant(name, prefix) {
			if previous, err := os.ReadFile(filepath.Join(dir, name)); err == nil && bytes.Equal(previous, data) {
				matching = append(matching, name)
				continue
			}
		}
		usedLengths[len(name)] = true
	}
	for _, name := range matching {
		if !usedLengths[len(name)] {
			return name, true, nil
		}
	}
	name := prefix + ".ico"
	for pad := 1; usedLengths[len(name)] && pad <= maxDesktopIconPad; pad++ {
		name = prefix + "-" + strings.Repeat("x", pad) + ".ico"
	}
	if usedLengths[len(name)] && len(matching) > 0 {
		return matching[0], true, nil
	}
	if slices.Contains(matching, name) {
		return name, true, nil
	}
	return name, false, nil
}

type shortcutRoot struct {
	path      string
	recursive bool
}

func desktopShortcutRoots() []shortcutRoot {
	var roots []shortcutRoot
	for _, folder := range []*win32.KNOWNFOLDERID{
		win32.FOLDERID_Desktop, win32.FOLDERID_Programs, win32.FOLDERID_Startup,
	} {
		if path, err := win32.KnownFolderPath(folder, 0); err == nil {
			roots = append(roots, shortcutRoot{path, folder == win32.FOLDERID_Programs})
		}
	}
	if roaming, err := win32.KnownFolderPath(win32.FOLDERID_RoamingAppData, 0); err == nil {
		roots = append(roots, shortcutRoot{filepath.Join(roaming, "Microsoft", "Internet Explorer", "Quick Launch", "User Pinned", "TaskBar"), false})
	}
	return roots
}

var (
	iconOle              = win32.NewLazySystemDLL("ole32.dll")
	iconShell            = win32.NewLazySystemDLL("shell32.dll")
	iconCoInit           = iconOle.NewProc("CoInitializeEx")
	iconCoUninit         = iconOle.NewProc("CoUninitialize")
	iconCoCreate         = iconOle.NewProc("CoCreateInstance")
	iconPropVariantClear = iconOle.NewProc("PropVariantClear")
	iconNotify           = iconShell.NewProc("SHChangeNotify")
	clsidShellLink       = win32.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLink         = win32.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile       = win32.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIconProperties    = win32.GUID{Data1: 0x886d8eeb, Data2: 0x8cf2, Data3: 0x4446, Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}
	appUserModelIDKey    = struct {
		Format win32.GUID
		ID     uint32
	}{
		win32.GUID{Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39, Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}}, 5,
	}
)

type hresultError uint32

func (e hresultError) Error() string {
	return fmt.Sprintf("shell HRESULT %#x", uint32(e))
}

func isRetryableShortcutError(err error) bool {
	var hr hresultError
	if !errors.As(err, &hr) {
		return false
	}
	switch uint32(hr) {
	case 0x80030020, // STG_E_SHAREVIOLATION
		0x80030021, // STG_E_LOCKVIOLATION
		0x80070020, // HRESULT_FROM_WIN32(ERROR_SHARING_VIOLATION)
		0x80070021, // HRESULT_FROM_WIN32(ERROR_LOCK_VIOLATION)
		0x800704c8: // HRESULT_FROM_WIN32(ERROR_USER_MAPPED_FILE)
		return true
	}
	return false
}

type shortcutPropVariant struct {
	Kind     uint16
	Reserved [3]uint16
	Text     *uint16
	Tail     uintptr
}

//go:uintptrescapes
func iconCOM(object uintptr, method int, args ...uintptr) error {
	// The address came from COM, not a Go allocation. Preserve its pointer bits
	// without converting an integer into a Go heap pointer under checkptr.
	address := *(*unsafe.Pointer)(unsafe.Pointer(&object))
	table := *(*unsafe.Pointer)(address)
	function := *(*uintptr)(unsafe.Add(table, uintptr(method)*unsafe.Sizeof(object)))
	result, _, _ := syscall.SyscallN(function, append([]uintptr{object}, args...)...)
	if int32(result) < 0 {
		return hresultError(uint32(result))
	}
	return nil
}

func iconQuery(object uintptr, iid *win32.GUID) (uintptr, error) {
	var result uintptr
	err := iconCOM(object, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)))
	return result, err
}

// Use a dedicated COM apartment. No Resolve call: inspecting a link must never
// launch a target, contact a share, or show a shell dialog.
func updateDesktopShortcuts(executable, resource, id string, roots []shortcutRoot) error {
	return updateDesktopShortcutsCancelable(executable, resource, id, roots, nil)
}

func updateDesktopShortcutsCancelable(executable, resource, id string, roots []shortcutRoot, cancel <-chan struct{}) error {
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		status, _, _ := iconCoInit.Call(0, 2 /* COINIT_APARTMENTTHREADED */)
		if int32(status) < 0 {
			result <- fmt.Errorf("initialize shell COM: %#x", uint32(status))
			return
		}
		defer iconCoUninit.Call()
		var firstErr error
		for _, root := range roots {
			walkErr := filepath.WalkDir(root.path, func(path string, entry fs.DirEntry, err error) error {
				if shortcutCanceled(cancel) {
					return errShortcutUpdateCanceled
				}
				if err == nil && entry.IsDir() && path != root.path && !root.recursive {
					return filepath.SkipDir
				}
				if err != nil || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.EqualFold(filepath.Ext(path), ".lnk") {
					return nil
				}
				if err := updateDesktopShortcut(path, executable, resource, id, cancel); err != nil {
					if errors.Is(err, errShortcutUpdateCanceled) {
						return err
					}
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", path, err)
					}
				}
				return nil
			})
			if errors.Is(walkErr, errShortcutUpdateCanceled) {
				result <- errShortcutUpdateCanceled
				return
			}
		}
		result <- firstErr
	}()
	return <-result
}

func shortcutCanceled(cancel <-chan struct{}) bool {
	if cancel == nil {
		return false
	}
	select {
	case <-cancel:
		return true
	default:
		return false
	}
}

func waitShortcutRetry(delay time.Duration, cancel <-chan struct{}) bool {
	if cancel == nil {
		time.Sleep(delay)
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-cancel:
		return false
	case <-timer.C:
		return true
	}
}

func updateDesktopShortcut(path, executable, resource, id string, cancel <-chan struct{}) error {
	for attempt := 0; ; attempt++ {
		if shortcutCanceled(cancel) {
			return errShortcutUpdateCanceled
		}
		err := updateDesktopShortcutAttempt(path, executable, resource, id)
		if err == nil || !isRetryableShortcutError(err) || attempt >= len(shortcutRetryDelays) {
			return err
		}
		if !waitShortcutRetry(shortcutRetryDelays[attempt], cancel) {
			return errShortcutUpdateCanceled
		}
	}
}

func sameShortcutFile(a, b string) bool {
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

func shortcutHasIconLocation(link uintptr, resource string) bool {
	var text [32768]uint16
	var index int32
	if err := iconCOM(link, 16 /* GetIconLocation */, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), uintptr(unsafe.Pointer(&index))); err != nil {
		return false
	}
	if index != 0 {
		return false
	}
	return shortcutIconPathMatches(win32.UTF16ToString(text[:]), resource)
}

// Only compare paths. Even a shortcut to our executable can name an icon on
// a network share. A different spelling can safely be rewritten to our path.
func shortcutIconPathMatches(current, resource string) bool {
	return current != "" && strings.EqualFold(filepath.Clean(current), filepath.Clean(resource))
}

func shortcutHasAppID(store uintptr, id string) bool {
	var value shortcutPropVariant
	if err := iconCOM(store, 5 /* GetValue */, uintptr(unsafe.Pointer(&appUserModelIDKey)), uintptr(unsafe.Pointer(&value))); err != nil {
		return false
	}
	defer iconPropVariantClear.Call(uintptr(unsafe.Pointer(&value)))
	return value.Kind == 31 && value.Text != nil && win32.UTF16PtrToString(value.Text) == id
}

func openShortcut(path string, mode uintptr) (uintptr, uintptr, error) {
	var link uintptr
	status, _, _ := iconCoCreate.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1,
		uintptr(unsafe.Pointer(&iidShellLink)), uintptr(unsafe.Pointer(&link)))
	if int32(status) < 0 {
		return 0, 0, fmt.Errorf("create shell link: %#x", uint32(status))
	}
	persist, err := iconQuery(link, &iidPersistFile)
	if err != nil {
		iconCOM(link, 2)
		return 0, 0, err
	}
	encodedPath, err := win32.UTF16PtrFromString(path)
	if err != nil {
		iconCOM(persist, 2)
		iconCOM(link, 2)
		return 0, 0, err
	}
	if err := iconCOM(persist, 5 /* Load */, uintptr(unsafe.Pointer(encodedPath)), mode); err != nil {
		iconCOM(persist, 2)
		iconCOM(link, 2)
		return 0, 0, err
	}
	return link, persist, nil
}

func shortcutTargetsExecutable(link uintptr, executable string) bool {
	var target [32768]uint16
	if err := iconCOM(link, 3 /* GetPath */, uintptr(unsafe.Pointer(&target[0])), uintptr(len(target)), 0, 4 /* SLGP_RAWPATH */); err != nil {
		return false
	}
	targetPath := win32.UTF16ToString(target[:])
	// A shortcut to another volume cannot be this file. Avoid probing remote
	// targets and unrelated volumes while looking through the Start menu.
	if strings.HasPrefix(targetPath, `\\`) || !strings.EqualFold(filepath.VolumeName(targetPath), filepath.VolumeName(executable)) {
		return false
	}
	return sameShortcutFile(targetPath, executable)
}

func updateDesktopShortcutAttempt(path, executable, resource, id string) error {
	// Load read-only first so unrelated shortcuts are never opened for writing
	// and Explorer's concurrent read handles do not block target inspection.
	readLink, readPersist, err := openShortcut(path, 0 /* STGM_READ */)
	if err != nil {
		if isRetryableShortcutError(err) {
			return err
		}
		return nil // Unreadable/unrelated shell links are not ours to repair.
	}
	owned := shortcutTargetsExecutable(readLink, executable)
	upToDate := false
	if owned {
		if readStore, err := iconQuery(readLink, &iidIconProperties); err == nil {
			upToDate = shortcutHasIconLocation(readLink, resource) && shortcutHasAppID(readStore, id)
			iconCOM(readStore, 2)
		}
	}
	iconCOM(readPersist, 2)
	iconCOM(readLink, 2)
	if !owned || upToDate {
		return nil
	}

	updated, err := saveDesktopShortcut(path, executable, resource, id)
	if err != nil || !updated {
		return err
	}
	// Release all COM objects before notifying the shell, and deliver the
	// flushed notification on a separate coalesced goroutine so a slow shell
	// component cannot block newer shortcut writes or shutdown flushing.
	desktopShortcutNotify.enqueue(path)
	return nil
}

func saveDesktopShortcut(path, executable, resource, id string) (bool, error) {
	link, persist, err := openShortcut(path, 2 /* STGM_READWRITE */)
	if err != nil {
		return false, err
	}
	defer iconCOM(link, 2)
	defer iconCOM(persist, 2)
	if !shortcutTargetsExecutable(link, executable) {
		return false, nil
	}
	encodedResource, err := win32.UTF16PtrFromString(resource)
	if err != nil {
		return false, err
	}
	if err := iconCOM(link, 17 /* SetIconLocation */, uintptr(unsafe.Pointer(encodedResource)), 0); err != nil {
		return false, err
	}
	store, err := iconQuery(link, &iidIconProperties)
	if err != nil {
		return false, err
	}
	defer iconCOM(store, 2)
	encodedID, err := win32.UTF16PtrFromString(id)
	if err != nil {
		return false, err
	}
	value := shortcutPropVariant{Kind: 31, Text: encodedID}
	if err := iconCOM(store, 6 /* SetValue */, uintptr(unsafe.Pointer(&appUserModelIDKey)), uintptr(unsafe.Pointer(&value))); err != nil {
		return false, err
	}
	if err := iconCOM(store, 7 /* Commit */); err != nil {
		return false, err
	}
	encodedPath, err := win32.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	if err := iconCOM(persist, 6 /* Save */, uintptr(unsafe.Pointer(encodedPath)), 1); err != nil {
		return false, err
	}
	return true, nil
}

func sendDesktopShortcutNotify(event, flags uintptr, path string) {
	encodedPath, err := win32.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	iconNotify.Call(event, flags, uintptr(unsafe.Pointer(encodedPath)), 0)
}
