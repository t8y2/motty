//go:build darwin || windows || linux

package main

import (
	"errors"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/assets"
	"motty/internal/buildinfo"
	"motty/internal/datadir"
	"motty/internal/diag"
	"motty/internal/selfupdate"
	"motty/internal/vault"
	"motty/internal/workbench"
)

// tray is the application's status-area presence: an icon, and the menu that
// lists every session. It is nil on a desktop that has no status area, and the
// windows then close as they always did.
type tray struct {
	list *workbench.Tray
	item *app.StatusItem
	icon app.WindowIcon
}

// recentLog keeps what the program logged, for the diagnostics report.
var recentLog = diag.NewLog(400, 64<<10)

// elevatedRun is set when this process is the elevated copy of the program (see
// workbench.ElevatedTerminalFlag), whose first terminal runs elevatedShell. That
// copy opens terminals and nothing else: it keeps off the profile's files, the
// assistant's endpoint, the status area, updates and the shortcuts, which belong to
// the user's own copy. It is set once, before any window.
var (
	elevatedRun   bool
	elevatedShell string
)

// terminalSymbolFontFamily is the family of the icon font this process
// registered, or "" when the platform could not take it. Every terminal face
// puts it last, for the private-use glyphs no installed font draws.
var terminalSymbolFontFamily string

// deliver is wiring only, until Motty's posts move to Delivery.Post and
// PostLatest: the result says whether an update was accepted and is not
// handled yet.
func deliver(application *app.Application) func(func()) {
	return func(fn func()) { application.Delivery().Post(fn) }
}

func main() {
	// AppKit requires the process's main thread for NSApplication, windows and
	// status items. Pin the main goroutine before any setup that can yield; by
	// the time app.RunApplication locks later, the scheduler may already have
	// moved main to another OS thread.
	runtime.LockOSThread()
	log.SetOutput(logOutput(os.Stderr, recentLog))
	logFrameworkEvents()
	// OpenSSH runs SSH_ASKPASS as a child of ssh-add or ssh-sk-helper. Such a
	// launch carries this marker and must answer the prompt, not claim the
	// single instance and open a window.
	if os.Getenv("MOTTY_FIDO_ASKPASS") == "1" {
		os.Exit(runFidoAskpass(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp-bridge" {
		os.Exit(runMCPBridge(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp-serve" {
		os.Exit(runMCPServe(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == selfupdate.Command {
		os.Exit(runApplyUpdate(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == selfupdate.DebCommand {
		os.Exit(runInstallDeb(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == selfupdate.RPMCommand {
		os.Exit(runInstallRPM(os.Args[2:]))
	}
	if os.Getenv("VIVA_HEADLESS") == "" && relaunchWithoutAsyncPreempt() {
		return
	}
	args, background := launchArguments(os.Args[1:])
	handoff := handoffArguments(args, background)
	if shell, ok := workbench.ParseElevatedTerminal(args); ok {
		// The window opens on this request by itself; passing it on would open a
		// second terminal. A later request to the running copy is still passed on.
		elevatedRun, elevatedShell, args, background = true, shell, nil, false
	}
	// A second launch hands what it was asked to open to the copy that runs, and
	// exits. A headless test run is its own world and never meets the real one.
	if os.Getenv("VIVA_HEADLESS") != "" {
		if err := headlessClaim(datadir.Current().Dir); err != nil {
			fatal(err)
		}
	} else {
		primary, claim, err := claimLaunchAs(datadir.Current().Dir, elevatedRun, handoff, func(more []string) {
			windows.launch(more)
		})
		if err != nil {
			fatal(err)
		} else if !primary {
			explainSecondaryLaunch(os.Stderr)
			return
		} else {
			defer claim.Close()
		}
	}
	// Only the copy that owns the data directory writes its files.
	startLogging()
	defer stopLogging()
	var firstLocal *workbench.LocalTerminalLaunch
	if request, ok := workbench.ParseLocalTerminalLaunch(args); ok {
		firstLocal = &request
	} else if request, ok := workbench.ParseDirectoryLaunch(args); ok {
		firstLocal = &request
	} else if len(args) > 0 {
		windows.launch(args)
	}
	// The hub is how an agent reaches the sessions of a window. An elevated window
	// is never offered to one: it would be an agent in an administrator's shell.
	hub := workbench.NewAIHub(aiDatabasePath(datadir.Current().Dir))
	// Security-key agents started for a connection are stopped on quit; a
	// connection normally does this itself, but a quit can outrun one.
	defer workbench.ShutdownSecurityKeyAgents()
	var hotkeys *globalToggle
	var unregisterIconFont func()
	err := app.RunApplication(func(application *app.Application) error {
		// The Dock tile appears with the first window; choose the icon before
		// that so a saved color is shown from the start instead of the green
		// packaged one.
		if runtime.GOOS == "darwin" && !elevatedRun {
			if iconErr := application.SetIcon(workbench.StartupIcon(stateDatabasePath())); iconErr != nil {
				log.Printf("motty: restore Dock icon: %v", iconErr)
			}
		}
		// A terminal prints icons from the Nerd Fonts private-use area, and no
		// system font is known to draw them: user prompts and file tools would
		// otherwise show boxes on a machine without a Nerd Font installed. The
		// font is icon-only and every terminal face puts it behind the chosen
		// one. Best effort: without it the terminal is what it was.
		if family, unregister, fontErr := app.RegisterFont(assets.SymbolsNerdFontMono); fontErr != nil {
			log.Printf("motty: icon font: %v", fontErr)
		} else {
			terminalSymbolFontFamily = family
			unregisterIconFont = unregister
		}
		application.OnQuitRequest(windows.quitWithDocuments)
		status := newTray(application)
		if !elevatedRun {
			hotkeys = newGlobalToggle(deliver(application), func() {
				if !status.hasStatusArea() {
					status.list.ShowHidden()
					hotkeys.ShowHidden()
				}
			})
		}
		// The icon is the user's choice in General settings; read it before the
		// first window so one turned off is never put up, even for a moment.
		trayIcon := !elevatedRun && !workbench.TrayIconHidden(stateDatabasePath())
		// The icon the desktop shows stands for the whole program, so the
		// windows report the work they are doing together, through one bar.
		// A fraction below zero is the end of the work.
		windowGroup.SetTransferProgress(func(_ int, fraction float32) {
			application.SetProgress(fraction)
		})
		firstWindow := true
		ephemeralFirst := false
		// openWindowAt opens the window filed under id. A new window takes the
		// next number, which is what the New Window command and a torn-off tab
		// do; a window restored at start keeps the number its record is under.
		var openWindowAt func(int) error
		openWindowAt = func(id int) error {
			// A window restored at start is numbered by its record; the counter
			// follows it, so the next new window takes a number no record has.
			windowIDs = max(windowIDs, id)
			// Only the first window starts out of sight and carries the crash
			// report. Every window opened at start keeps its own place.
			hidden := background
			background = false
			first := firstWindow
			firstWindow = false
			place := initialWindowPlacement(id, first, elevatedRun, first && ephemeralFirst, firstLocal)
			if first {
				size, sized := workbench.LaunchWindowSize(args)
				if !sized {
					size, sized = windows.pendingLaunchSize()
				}
				if sized {
					place.size = size
					place.sizedForLink = true
				}
			}
			return openWorkbenchWindow(application, status, hub, hotkeys, func() error {
				return openWindowAt(nextWindowID())
			}, hidden, place)
		}
		if !elevatedRun {
			if err := hub.Reconfigure(); err != nil {
				log.Printf("motty: external agent access: %v", err)
			}
			post := deliver(application)
			windows.setOpenNotesWindow(func() error {
				post(func() {
					if err := openWindowAt(nextWindowID()); err != nil {
						log.Printf("motty: open regular window for notes: %v", err)
					}
					windows.flushPendingNotesFallback()
				})
				return nil
			})
			// macOS hands links to the running program; elsewhere they are arguments.
			application.OnOpenURL(func(url string) { windows.launch([]string{url}) })
			// macOS hands registered document types to the running program,
			// preserving each system open batch. Windows and Linux start a
			// second process whose paths are carried here by single-instance handoff.
			application.OnOpenFiles(func(paths []string) { windows.launch(paths) })
		}
		// macOS delivers cold-start folder opens synchronously when OnOpenFile
		// is registered above; promote them to firstLocal before deciding
		// whether to restore saved workbench windows.
		if !elevatedRun && !background && firstLocal == nil {
			if req, ok := windows.takePendingDirectoryLaunch(); ok {
				firstLocal = req
			}
		}
		ephemeralFirst = isEphemeralLocalStartup(elevatedRun, firstLocal)
		if background && trayIcon {
			// Started at login: the first window opens hidden, so the icon can
			// go up first and closing it still leaves the application running.
			// Without an icon there is nothing to hide behind, so the window
			// opens in view instead.
			status.show(application)
		}
		// Every window the last run left open comes back with its own tabs and
		// its own place. A launch that was asked to open something, and one at
		// login, open a single window: autostart must not put a screenful of
		// hidden windows up.
		restored := 1
		if !elevatedRun {
			count, err := workbench.RestoreWindowCount(stateDatabasePath())
			if err != nil {
				log.Printf("motty: windows of the last run: %v", err)
			} else {
				restoreAll := !background && len(args) == 0 && firstLocal == nil && !windows.hasPending()
				restored = reserveStartupWindows(count, restoreAll)
			}
		}
		firstID := 1
		if ephemeralFirst {
			// Reserve all saved window slots first so an external local-terminal
			// cold start gets a fresh window ID and never overwrites window 1.
			firstID = nextWindowID()
		}
		err := openWindowAt(firstID)
		reportStarted(err)
		if err != nil {
			return err
		}
		if !ephemeralFirst {
			for id := 2; id <= restored; id++ {
				if openErr := openWindowAt(id); openErr != nil {
					log.Printf("motty: restore window %d: %v", id, openErr)
				}
			}
		}
		// A development copy is told apart on its Dock icon, where every window
		// shows it, rather than by renaming the product in the interface.
		if buildinfo.DockBadge != "" {
			application.SetDockBadge(buildinfo.DockBadge)
		}
		// Putting the icon in the status area costs about 60 ms, which would
		// otherwise be part of how long the window takes to appear.
		if trayIcon {
			status.show(application)
		}
		return nil
	})
	if unregisterIconFont != nil {
		unregisterIconFont()
	}
	if hotkeys != nil {
		hotkeys.Close()
	}
	hub.Close()
	// fatal exits without running deferred functions; stop the agents here as
	// well so a failed shutdown does not leave one running.
	workbench.ShutdownSecurityKeyAgents()
	if err != nil {
		fatal(err)
	}
	log.Print("motty: exiting normally")
}

func mainWindowTitle() string { return buildinfo.ProductName }

// newTray makes the status-area list without an icon: the icon is added once
// the first window is up, because making it delays the window (see show).
func newTray(application *app.Application) *tray {
	return &tray{list: workbench.NewTray(func() { windows.quitWithDocuments(application.Quit) }), icon: workbench.AppIcon()}
}

// statusTooltip returns the text to use for the status item. AppKit can leave
// its tooltip window on screen after the pointer leaves the item, so macOS uses
// no tooltip at all. Other platforms still show the product and version.
func statusTooltip(goos, tooltip string) string {
	if goos == "darwin" {
		return ""
	}
	return tooltip
}

// show puts the icon in the status area. Without one, a desktop with no
// StatusNotifier host, the application simply has no tray. It is safe to call
// more than once.
func (status *tray) show(application *app.Application) {
	if status == nil || status.item != nil {
		return
	}
	// The icon is named from the start on platforms that show the text: the shell
	// can display it before the first window wake updates it.
	tooltip, _ := status.list.Tooltip()
	item, err := application.AddStatusItem(app.StatusItemConfig{
		Icon:    status.icon.StatusIcon(64),
		Tooltip: statusTooltip(runtime.GOOS, tooltip),
		// The system's menu, built when it opens. Where a desktop reports a
		// primary press as an activation instead (a Linux tray), it brings the
		// window back.
		Menu: status.list.Menu,
		OnClick: func(click app.StatusClick) {
			if click.Button == gfx.PointerButtonPrimary {
				status.list.ShowWindow()
			}
		},
	})
	if err != nil {
		if !errors.Is(err, app.ErrNoStatusArea) {
			log.Printf("motty: no status icon: %v", err)
		}
		return
	}
	status.item = item
}

// hasStatusArea reports whether the application is in the status area, which is
// what lets it keep running when its last window closes.
func (status *tray) hasStatusArea() bool { return status != nil && status.item != nil }

func (status *tray) setIcon(icon app.WindowIcon) {
	if status == nil {
		return
	}
	if len(status.icon.RGBA) > 0 && len(icon.RGBA) > 0 && &status.icon.RGBA[0] == &icon.RGBA[0] {
		return
	}
	status.icon = icon
	if status.item != nil {
		if err := status.item.SetIcon(icon.StatusIcon(64)); err != nil {
			log.Printf("motty: update tray icon: %v", err)
		}
	}
}

// setVisible applies the General settings' choice of a status-area icon. It
// runs on the event-loop thread, from the settings click.
func (status *tray) setVisible(application *app.Application, visible bool) {
	if visible {
		status.show(application)
		return
	}
	status.hide()
}

// hide takes the icon out of the status area, bringing back any window hiding
// there first so none is left unreachable. Without an icon the application
// cannot stay behind a closed window, so closing one quits as usual.
func (status *tray) hide() {
	if status == nil || status.item == nil {
		return
	}
	status.list.ShowHidden()
	status.item.Remove()
	status.item = nil
}

// keystore is where the saved-passwords vault of the data directory keeps its
// key: the system's own store, which is nil here, except in a portable copy.
// That one travels between computers and must leave nothing behind on them, so
// its key is a file next to the vault, which goes where the data goes.
func keystore() vault.Keystore { return keystoreFor(datadir.Current().Dir) }

func keystoreFor(dir string) vault.Keystore {
	if location := datadir.Current(); location.Portable && dir == location.Dir {
		return vault.FileKeystore{Path: filepath.Join(dir, "vault.key")}
	}
	return nil
}

// languageVariable names the environment variable that stands in for the
// system's language ("en", "zh-CN"), so a script or a test run gets the same
// texts on every computer. A language the user chose in Settings still wins.
const languageVariable = "MOTTY_LANG"

// preferredLanguages is the language list the application starts from.
func preferredLanguages() []string {
	if tag := os.Getenv(languageVariable); tag != "" {
		return []string{tag}
	}
	return app.PreferredLanguages()
}

// knownHostsPath is where the known-hosts file lives for a data directory; the
// state file sits next to it. Empty means the platform's usual place.
func knownHostsPath(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "known_hosts")
}

// stateDatabasePath is the configuration store, which sits beside known_hosts in
// the data directory. It is opened by the windows and, at start, read once by
// the launcher to see how many windows the last run left.
func stateDatabasePath() string {
	dir := datadir.Current().Dir
	if dir == "" {
		// An empty directory means the platform's usual place, which is what the
		// windows resolve the store to as well: an empty path here would read no
		// window records at all and open a single window every time.
		var err error
		if dir, err = defaultDataDir(); err != nil {
			return ""
		}
	}
	return filepath.Join(dir, "config.db")
}

// aiDatabasePath is the assistant's database for a data directory; empty means
// the platform's usual place (next to the known-hosts file).
func aiDatabasePath(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ai.db")
}

// refresh brings the icon's tooltip up to date with the sessions that are open.
// It runs on the event-loop thread.
func (status *tray) refresh() {
	if !status.hasStatusArea() {
		return
	}
	if text, changed := status.list.Tooltip(); changed && runtime.GOOS != "darwin" {
		status.item.SetTooltip(text)
	}
}

// windowGroup is every workbench window, so that a tab can move between them.
var windowGroup = workbench.NewGroup()

// placement says how a window is opened when it is not the usual new window: a
// torn-off tab opens one where the pointer let go, empty but for the tab.
type placement struct {
	origin                *gfx.Point
	adopt                 func(*workbench.State)
	blank                 bool
	localTerminal         *workbench.LocalTerminalLaunch
	ephemeralTerminalOnly bool
	// size, when positive, is the content size the window opens at; the
	// default size and the restored frame are skipped.
	size gfx.Size
	// sizedForLink says this window was opened at the size its launch
	// argument's link asked for.
	sizedForLink bool
	// windowID is which window of this run it is. Zero takes the next number,
	// which is what a torn-off window and the New Window command want; a window
	// restored at start is given the number its record is filed under.
	windowID int
	// rememberFrame makes this window keep its own place and size. Every window
	// opened at start does; a torn-off one belongs to one session and does not.
	rememberFrame bool
	// initGlobalShortcut registers the saved system-wide toggle hotkey once
	// when the first window of a non-elevated run opens.
	initGlobalShortcut bool
}

func (place placement) raiseForLocalLaunch(background bool) bool {
	return !background && place.localTerminal != nil && place.localTerminal.ReuseWindow
}

// isEphemeralLocalStartup reports whether a cold start should open as an
// independent temporary local-terminal-only window rather than claiming window 1.
func isEphemeralLocalStartup(elevated bool, firstLocal *workbench.LocalTerminalLaunch) bool {
	return !elevated && firstLocal != nil && !firstLocal.ReuseWindow
}

// initialWindowPlacement builds the placement for a startup window. An external
// local-terminal cold start opens blank and ephemeral so it does not overwrite
// the primary window's frame or saved session record.
func initialWindowPlacement(id int, first, elevated, ephemeral bool, firstLocal *workbench.LocalTerminalLaunch) placement {
	if ephemeral {
		return placement{
			windowID:              id,
			blank:                 true,
			localTerminal:         firstLocal,
			ephemeralTerminalOnly: true,
			rememberFrame:         false,
			initGlobalShortcut:    first && !elevated,
		}
	}
	place := placement{
		windowID:           id,
		rememberFrame:      first && !elevated,
		initGlobalShortcut: first && !elevated,
	}
	if first {
		place.localTerminal = firstLocal
	}
	return place
}

// windowIDs numbers the windows of this run. The first is 1, and each window
// keeps its tabs and its place under that number, so two windows never write
// each other's. Windows are made on the event-loop thread, so a plain counter
// is enough.
var windowIDs int

// Even when a launch opens only the first window, a later --dir request
// needs a fresh number so it cannot write over a saved window's tabs.
func reserveStartupWindows(count int, restoreAll bool) int {
	windowIDs = max(windowIDs, count)
	if restoreAll {
		return count
	}
	return 1
}

// nextWindowID is the number for a window that was not given one.
func nextWindowID() int {
	windowIDs++
	return windowIDs
}

// placementWindowID is the number a window opens under. A placement without
// one takes the next number, so a torn-off window never shares the first
// window's number: its saved record and the tray entries named after it would
// collide with that window's own.
func placementWindowID(place placement) int {
	if place.windowID != 0 {
		return place.windowID
	}
	return nextWindowID()
}

func openWorkbenchWindow(application *app.Application, status *tray, hub *workbench.AIHub, hotkeys *globalToggle, newWindow func() error, background bool, place placement) error {
	importSource, sourceErr := developmentImportSource(datadir.Current().Dir)
	if sourceErr != nil {
		return sourceErr
	}
	windowID := placementWindowID(place)
	// Connection goroutines wake the window through this; it costs nothing
	// until a connection reports progress.
	var invalidator app.Invalidator
	invalidate := invalidator.Invalidate
	var state *workbench.State
	var mainWindow *app.Window
	// The close button and Command+W end up here. With a status-area icon and
	// the choice to stay there, closing the last window hides it: the
	// application keeps running and the icon brings the window back. Any other
	// window closes, asking first about the sessions it would end. Without a
	// status area, or with "closing quits" chosen, every window closes.
	requestClose := func(allow func()) {
		// A window that closes or hides while it holds the keep-windows question
		// dismisses it first; otherwise the question's guard would outlive it and
		// swallow every later quit.
		windows.cancelKeepWindows(state)
		// The window set is the count for a window without a status-area list;
		// both list every window, hidden ones included.
		windowCount := func() int {
			if status != nil {
				return status.list.WindowCount()
			}
			return windows.count()
		}
		if status.hasStatusArea() && state.HidesOnClose(windowCount()) {
			log.Print("motty: window hidden to the status area; the program keeps running")
			mainWindow.Hide()
			// A window that disappears into the status area is otherwise
			// indistinguishable from one that ended the program, so the first
			// time this happens the user is told the sessions are still there.
			state.NoteHiddenToTray()
			return
		}
		// Decided again when the question is answered: another window may have
		// closed while it was up, which leaves this close ending the program.
		closeWindow := func() {
			if windowCount() <= 1 {
				// The last window ends the program just as the quit command
				// does, so it makes the same decision about keeping the windows.
				windows.closeLastWindow(state, allow)
				return
			}
			allow()
		}
		if state.ConfirmClose(windowCount() <= 1, closeWindow) {
			invalidate()
			return
		}
		closeWindow()
	}
	// An elevated copy has no status-area icon to show or hide.
	var setTrayIcon func(visible bool)
	var setGlobalToggle func(app.GlobalShortcut, bool) error
	if !elevatedRun {
		setTrayIcon = func(visible bool) { status.setVisible(application, visible) }
		if hotkeys != nil {
			setGlobalToggle = hotkeys.Set
		}
	}
	// A forwarded command line may come from a process with fewer rights; the
	// single-instance handoff refuses local launches from one when this copy has
	// administrator rights. The elevated terminal copy opens no local windows.
	var newLocalWindow func(workbench.LocalTerminalLaunch) error
	if !elevatedRun {
		newLocalWindow = func(request workbench.LocalTerminalLaunch) error {
			return openWorkbenchWindow(application, status, hub, hotkeys, newWindow, false, placement{
				blank:                 true,
				localTerminal:         &request,
				ephemeralTerminalOnly: true,
				rememberFrame:         false,
			})
		}
	}
	openContentWindow := wrapContentWindowIcon(application.OpenContentWindow, desktopWindowClass, desktopWindowIcon)
	if hotkeys != nil {
		openContentWindow = hotkeys.WrapOpenContentWindow(openContentWindow, func() bool {
			return state != nil && state.ProfileLocked()
		})
	}
	state = workbench.New(workbench.Options{
		InitialLocalTerminal: place.localTerminal, NewLocalTerminalWindow: newLocalWindow,
		EphemeralTerminalOnly:     place.ephemeralTerminalOnly,
		DevelopmentSource:         importSource,
		TerminalTransparency:      app.Supports(app.CapabilityTransparentWindow),
		DynamicWindowTransparency: app.Supports(app.CapabilityDynamicWindowTransparency),
		WindowBlur:                app.Supports(app.CapabilityWindowBlur),
		WindowBlurRadius:          app.Supports(app.CapabilityWindowBlurRadius),
		WindowControls:            app.Supports(app.CapabilityWindowControls),
		D3D11Renderer:             runtime.GOOS == "windows",
		Invalidate:                invalidate, Invalidator: &invalidator, NewWindow: newWindow,
		Post:              deliver(application),
		PostAfter:         application.PostAfter,
		SetMenuBar:        application.SetMenuBar,
		OpenContentWindow: openContentWindow,
		Group:             windowGroup, Blank: place.blank, Log: recentLog,
		LogDir: logDirectory(), PreviousCrash: crashNoticeFor(place),
		WindowID:            windowID,
		RememberWindowFrame: place.rememberFrame,
		TearOff: func(origin gfx.Point, adopt func(*workbench.State)) error {
			return openWorkbenchWindow(application, status, hub, hotkeys, newWindow, false, placement{origin: &origin, adopt: adopt, blank: true})
		},
		OpenSizedWindow: func(size gfx.Size, adopt func(*workbench.State)) error {
			return openWorkbenchWindow(application, status, hub, hotkeys, newWindow, false, placement{size: size, adopt: adopt, blank: true})
		},
		SizedForLink: place.sizedForLink,
		OpenDragPreview: func(size gfx.Size, origin gfx.Point, paint func(*gfx.Canvas, gfx.Size)) (workbench.DragPreview, error) {
			preview, err := application.OpenDragPreview(app.DragPreviewConfig{
				Width: int(math.Ceil(float64(size.Width))), Height: int(math.Ceil(float64(size.Height))), Origin: origin, Paint: paint,
			})
			if err != nil {
				return nil, err
			}
			return preview, nil
		},
		CloseWindow:        func() { requestClose(func() { mainWindow.Close() }) },
		KnownHostsPath:     knownHostsPath(datadir.Current().Dir),
		Keystore:           keystore(),
		PreferredLanguages: preferredLanguages,
		TerminalSymbolFont: terminalSymbolFontFamily,
		Raise:              func() { mainWindow.Show() },
		StartAtLogin:       loginStart(),
		StartElevated:      elevatedStarter(),
		Elevated:           elevatedRun,
		StartShell:         elevatedShell,
		StatusArea:         status.hasStatusArea,
		SetAppIcon: func(icon app.WindowIcon) {
			icon = desktopWindowIcon(icon)
			if mainWindow != nil {
				if err := mainWindow.SetIcon(icon); err != nil {
					log.Printf("motty: update window icon: %v", err)
				}
			}
			status.setIcon(icon)
		},
		SetTrayIcon:             setTrayIcon,
		SetGlobalToggleShortcut: setGlobalToggle,
		GlobalShortcutPortal:    hotkeys.portal(),
		Updater:                 updater(),
		Quit:                    func() { windows.quitWithDocuments(application.Quit) },
		AISettingsChanged: func() {
			if elevatedRun {
				return
			}
			if err := hub.Reconfigure(); err != nil {
				log.Printf("motty: external agent access: %v", err)
			}
		},
	})
	if place.adopt != nil {
		place.adopt(state)
	}
	// Local shells need no native window or network callback to start. Prepare
	// them before the first paint so the initial frame can publish terminal text
	// input; remote sessions remain deferred until the window is ready to wake.
	state.PrepareInitialLocalSessions()
	width, height := 1400, 900
	origin := place.origin
	maximized := false
	switch {
	case place.size.Width >= 1 && place.size.Height >= 1:
		width, height = int(place.size.Width), int(place.size.Height)
	case place.rememberFrame:
		if frame, ok := state.RestoredWindowFrame(); ok {
			width, height = int(frame.Width), int(frame.Height)
			origin = &gfx.Point{X: frame.X, Y: frame.Y}
		}
		maximized = state.RestoredWindowMaximized()
	}
	window := state.WindowColor()
	width = max(width, workbench.MinimumWindowWidth)
	height = max(height, workbench.MinimumWindowHeight)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: float32(width), Height: float32(height)})

	var nativeInput app.TextInput
	resolveInput := func(context app.TextInputContext) *app.TextInput {
		if state.ProfileLocked() {
			if editor := state.EditorFor(context.ID); editor != nil {
				nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
				return &nativeInput
			}
			return nil
		}
		if context.Terminal {
			return state.TerminalInput(context)
		}
		if input := state.SFTPInput(context); input != nil {
			return input
		}
		if input := state.SFTPTabInput(context); input != nil {
			return input
		}
		if input := state.DocumentTabInput(context); input != nil {
			return input
		}
		if input := state.RemoteToolPanelInput(context); input != nil {
			return input
		}
		if input := state.RemoteToolsInput(context); input != nil {
			return input
		}
		if input := state.TerminalFindInput(context); input != nil {
			return input
		}
		if input := state.TerminalWordInput(context); input != nil {
			return input
		}
		// The assistant's message box is multi-line and takes Enter itself.
		if input := state.AIPanelInput(context); input != nil {
			return input
		}
		if input := state.NotesInput(context); input != nil {
			return input
		}
		editor := state.EditorFor(context.ID)
		if editor == nil {
			return nil
		}
		// Bounds, font size and color come from the field the component painted.
		nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
		return &nativeInput
	}

	var err error
	config := app.Config{
		Title:          state.WindowTitle(mainWindowTitle()),
		Class:          desktopWindowClass(),
		Icon:           desktopWindowIcon(state.WindowIcon()),
		Tree:           workbench.Tree(),
		Width:          width,
		Height:         height,
		MinWidth:       workbench.MinimumWindowWidth,
		MinHeight:      workbench.MinimumWindowHeight,
		Origin:         origin,
		Maximized:      maximized,
		WindowMode:     app.WindowCustomTitlebar,
		TitlebarHeight: workbench.TitlebarHeight,
		WindowControls: state.WindowControlsStyle,
		TextInput:      resolveInput,
		Invalidator:    &invalidator,
		OnWake: func() {
			state.Wake()
			status.refresh()
		},
		OnCloseRequest: requestClose,
		ClearColor: app.Color{
			Red:   float64(window.Red),
			Green: float64(window.Green),
			Blue:  float64(window.Blue),
			Alpha: float64(window.Alpha),
		},
		Paint:         state.Paint,
		OnPointer:     state.Pointer,
		OnKey:         state.Key,
		OnShortcut:    state.Shortcut,
		OnFileDrop:    state.FileDrop,
		OnScroll:      state.Scroll,
		OnResize:      state.Resize,
		OnFrameChange: state.NoteWindowFrame,
		OnMinimize:    state.SetWindowMinimized,
		OnShow:        state.WindowShown,
		OnActivate:    state.WindowActivated,
		OnMaximize:    state.SetWindowMaximized,
		OnFullscreen:  state.SetWindowFullscreen,
		OnClosed: func() {
			log.Print("motty: window closed")
			// A system close (Alt+F4) can land here without the close request
			// above, so release the question this window was holding before it
			// leaves the set.
			windows.cancelKeepWindows(state)
			windows.remove(state)
			hub.Remove(state)
			quitting := windows.isQuitting()
			remaining := windows.count()
			keepRecord := keepWindowRecordOnClose(quitting, windows.keepsWindowsOnQuit(), remaining, state.DiscardsWindowsOnExit())
			state.Close()
			if !keepRecord || state.IsEphemeralTerminalOnly() {
				state.DropWindowRecord()
			}
			if status != nil {
				status.list.Remove(state)
				status.refresh()
			}
		},
	}
	config.WindowBorderColor = state.WindowBorderColor
	// The workbench page routes the shell's own elements and the application
	// handlers keep the events it leaves; the workbench's Paint stays its own.
	mainWindow, err = hotkeys.OpenWindow(application.OpenWindow, state.WindowConfig(config), &canvas, background)
	if err == nil {
		state.SyncMenuBar()
		state.SetWindowTitleControl(mainWindowTitle(), mainWindow.SetTitle)
		state.SetWindow(mainWindow.Frame, func() bool { return !mainWindow.Hidden() && !mainWindow.Closed() })
		state.SetShortcutCapture(mainWindow.CaptureSystemShortcuts)
		state.SetFullscreenControl(mainWindow.SetFullscreen)
		state.SetMonitorControl(mainWindow.Monitors, mainWindow.SetFullscreenAllMonitors)
		if !elevatedRun {
			hub.Add(state, mainWindow.Show)
		}
		windows.add(state)
		// A first --reuse-window launch raises its window once the handle is ready.
		if place.raiseForLocalLaunch(background) {
			mainWindow.Show()
		}
		// The desktop sessions forward the local clipboard; watching it means
		// a change reaches them without the pointer moving first. It hangs on
		// the window's messages, so it starts once the window exists; where
		// the platform cannot watch, the pointer path in the workbench remains.
		if watchErr := app.OnClipboardChange(windowGroup.ClipboardChanged); watchErr != nil && !errors.Is(watchErr, app.ErrUnsupported) {
			log.Print("motty: the clipboard cannot be watched: ", watchErr)
		}
		if background && status.hasStatusArea() {
			// Started at login: sit in the status area until the user wants it.
			mainWindow.Hide()
		}
		if status != nil {
			status.list.Add(state, mainWindow)
			// The icon can be up before this window exists (a start at login), so
			// its tooltip is named now instead of at the next wake.
			status.refresh()
		}
		if hotkeys != nil && place.initGlobalShortcut {
			state.ApplyGlobalToggleShortcut()
		}
		// Wake once now that connections can reach the window: this is when
		// restored tabs are connected (see workbench.State.Wake).
		invalidator.Invalidate()
	}
	return err
}

// wrapContentWindowIcon gives standalone content windows the same desktop
// identity and Windows icon resource as the main workbench window so taskbar
// buttons follow the configured logo color.
func wrapContentWindowIcon(
	open func(app.Config, *gfx.Canvas) (*app.ContentWindow, error),
	windowClass func() string,
	resolveIcon func(app.WindowIcon) app.WindowIcon,
) func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
	if open == nil {
		return nil
	}
	return func(config app.Config, canvas *gfx.Canvas) (*app.ContentWindow, error) {
		if config.Class == "" && windowClass != nil {
			config.Class = windowClass()
		}
		if config.Icon.Size > 0 && len(config.Icon.RGBA) > 0 && resolveIcon != nil {
			config.Icon = resolveIcon(config.Icon)
		}
		return open(config, canvas)
	}
}

// updater replaces the program with a newer release, or is nil when there is
// nowhere to keep downloads.
func updater() workbench.Updater {
	if elevatedRun {
		return nil // a program that replaces itself does so from the user's copy
	}
	dir := updatesDir(datadir.Current().Dir)
	if dir == "" {
		return nil
	}
	return selfupdate.New(dir)
}
