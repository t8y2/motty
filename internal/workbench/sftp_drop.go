package workbench

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/zmodem"
)

// paintSFTPDropOverlay is presentation only: it declares no hits, so the file
// row under the pointer remains the target of the eventual system drop. label
// says what the drop will do.
func (state *State) paintSFTPDropOverlay(canvas *gfx.Canvas, bounds gfx.Rect, label string) {
	state.paintSFTPDropOverlayWithIcon(canvas, bounds, label, iconSFTPUpload)
}

func (state *State) paintSFTPDropOverlayWithIcon(canvas *gfx.Canvas, bounds gfx.Rect, label string, glyph uint8) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	canvas.PushLayer(popupLayer)
	defer canvas.PopLayer()
	canvas.Clip(bounds)
	defer canvas.Unclip()

	gray := gfx.RGB(128, 128, 128)
	// Quiet the list below the hint without turning the drop area into a solid
	// slab. Both surfaces and the icon stay neutral in either theme.
	canvas.Fill(bounds, withAlpha(state.pal.workspace, 0.92))
	canvas.Fill(bounds, withAlpha(gray, 0.08))
	const stroke, dash, gap = float32(1.5), float32(8), float32(6)
	// End both edges with a complete dash so the four square corners meet.
	dashes := func(length float32, paint func(float32, float32)) {
		count := max(int(math.Round(float64((length+gap)/(dash+gap)))), 1)
		part := min(dash, length)
		step := float32(0)
		if count > 1 {
			step = (length - part) / float32(count-1)
		}
		for index := 0; index < count; index++ {
			paint(float32(index)*step, part)
		}
	}
	dashes(bounds.Width, func(offset, length float32) {
		canvas.Fill(gfx.Rect{X: bounds.X + offset, Y: bounds.Y, Width: length, Height: stroke}, gray)
		canvas.Fill(gfx.Rect{X: bounds.X + offset, Y: bounds.Y + bounds.Height - stroke, Width: length, Height: stroke}, gray)
	})
	dashes(bounds.Height, func(offset, length float32) {
		canvas.Fill(gfx.Rect{X: bounds.X, Y: bounds.Y + offset, Width: stroke, Height: length}, gray)
		canvas.Fill(gfx.Rect{X: bounds.X + bounds.Width - stroke, Y: bounds.Y + offset, Width: stroke, Height: length}, gray)
	})

	textStyle := gfx.TextStyle{Size: 15, Weight: gfx.WeightMedium, Color: state.pal.text}
	icon := gfx.Rect{Width: 36, Height: 36}
	text := gfx.Rect{X: bounds.X + 12, Width: max(bounds.Width-24, 0), Height: 22}
	if bounds.Height < 100 {
		// A folder row has room for a single centered icon-and-label line.
		textStyle.Size = 13
		icon.Width, icon.Height = 16, 16
		width := min(canvas.TextWidthWeight(label, textStyle.Size, textStyle.Weight), max(bounds.Width-44, 0))
		icon.X = bounds.X + (bounds.Width-icon.Width-8-width)/2
		icon.Y = bounds.Y + (bounds.Height-icon.Height)/2
		text = gfx.Rect{X: icon.X + icon.Width + 8, Y: bounds.Y + (bounds.Height-20)/2, Width: width, Height: 20}
	} else {
		const groupHeight = float32(72)
		icon.X = bounds.X + (bounds.Width-icon.Width)/2
		icon.Y = bounds.Y + (bounds.Height-groupHeight)/2
		text.Y = icon.Y + icon.Height + 14
		label = elide(canvas, label, textStyle.Size, textStyle.Weight, text.Width)
	}
	paintIcon(canvas, glyph, icon, state.pal.muted)
	canvas.LabelCenter(label, text, textStyle)
}

// Files dragged in from the system are copied locally or uploaded: onto a
// folder row into that folder, anywhere else on the panel into the folder on
// show. Over the terminal of a server they are uploaded into the folder the
// shell is in. Over the terminal of a shell on this computer they are typed as
// paths, quoted, as other terminals do. Nowhere else takes them.

// pointInContext reports whether a window point is on the side panel.
func (state *State) pointInContext(x, y float32) bool {
	return state.contextRect.Width > 0 && pointInRect(x, y, state.contextRect)
}

// dropPanel returns the visible file panel when its current side can take files.
func (state *State) dropPanel(x, y float32) *sftpView {
	if state.modalBlocksPanel() || !state.pointInContext(x, y) {
		return nil
	}
	session := state.contextSession()
	if session == nil || session.files == nil {
		return nil
	}
	view := session.files
	if view.dialog != sftpDialogNone || view.active().path == "" {
		return nil
	}
	if view.local {
		if view.localBusy || view.lfolder.searching() || view.lfolder.navigation.id != 0 {
			return nil
		}
	} else if session.conn == nil || view.worker == nil {
		return nil
	}
	return view
}

// dropFolderRow is the row of a folder under the pointer, or -1.
func (state *State) dropFolderRow(view *sftpView, target gfx.ID) int {
	// The panel is part of the workbench page, so the drop target is already the
	// row's window identity.
	folder := view.active()
	index, listRow := folder.listRow(target)
	if !listRow {
		if target.Scope() != hitSFTPEntryList {
			return -1
		}
		index = folder.first + item(target)
	}
	if folder.searching() || index < 0 || index >= len(folder.rows) || !folder.rows[index].entry.IsDir() {
		return -1
	}
	return index
}

// terminalPathDrop is a terminal a file dragged from a file window would type
// its path into: the pane it fills and the session the path belongs to.
type terminalPathDrop struct {
	session uint32
	bounds  gfx.Rect
}

// terminalDrop is a terminal that files dragged over it would be uploaded
// from: the pane it fills and the folder on the server they would go into.
type terminalDrop struct {
	session   uint32
	bounds    gfx.Rect
	directory string // empty when only the shell knows where it is
	rz, sftp  bool
	// desktop marks a remote desktop's picture: what is dropped on it is offered
	// to the remote clipboard, not uploaded.
	desktop bool
}

// FileDrop receives files dragged from the system over the window.
func (state *State) FileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if state.appAccessBlocked() {
		return gfx.EventResult{Handled: true}
	}
	if state.modal == modalFileProperties {
		return gfx.EventResult{Handled: true}
	}
	if event.Phase == gfx.FileDropLeave {
		repaint := state.clearDrop() || state.aiDropHover(false)
		if w := state.activeSFTPWindow(); w != nil && w.drag.active {
			w.cancelDrag()
			repaint = true
		}
		return gfx.EventResult{Repaint: repaint}
	}
	// The assistant panel is a place of its own, over the page beside it: files
	// dropped on it are attached to the next question.
	if state.aiDropsOnPanel(event.X, event.Y) {
		repaint := state.clearDrop()
		if event.Phase == gfx.FileDropOver {
			return gfx.EventResult{Handled: true, Repaint: state.aiDropHover(true) || repaint}
		}
		state.aiDropHover(false)
		state.aiAttachPaths(event.Paths)
		return gfx.EventResult{Handled: len(event.Paths) > 0, Repaint: true}
	}
	left := state.aiDropHover(false)
	if state.fileTabVerticalRailAt(event.X, event.Y) {
		repaint := left || state.clearDrop()
		if w := state.activeSFTPWindow(); w != nil && w.drag.active {
			w.cancelDrag()
			repaint = true
		}
		return gfx.EventResult{Handled: true, Repaint: repaint}
	}
	result := state.fileDropOnPage(event)
	result.Repaint = result.Repaint || left
	return result
}

// fileDropOnDetachedFilesPanel handles OS file drops inside a detached Files
// window without consulting main-window terminal, desktop or recording rects.
func (state *State) fileDropOnDetachedFilesPanel(event gfx.FileDropEvent) gfx.EventResult {
	if state.appAccessBlocked() {
		return gfx.EventResult{Handled: true}
	}
	if event.Phase == gfx.FileDropLeave {
		return gfx.EventResult{Repaint: state.clearDropPanels()}
	}
	if event.Phase == gfx.FileDropOver {
		if view := state.dropPanel(event.X, event.Y); view != nil {
			row := state.dropFolderRow(view, event.Target)
			changed := !view.dropping || view.dropRow != row
			view.dropping, view.dropRow = true, row
			others := state.clearDropExcept(view)
			return gfx.EventResult{Handled: true, Repaint: changed || others}
		}
		return gfx.EventResult{Repaint: state.clearDropPanels()}
	}
	repaint := state.clearDropPanels()
	if view := state.dropPanel(event.X, event.Y); view != nil {
		return state.applyFileDropToPanel(view, event)
	}
	return gfx.EventResult{Repaint: repaint}
}

func (state *State) applyFileDropToPanel(view *sftpView, event gfx.FileDropEvent) gfx.EventResult {
	folder := view.active()
	targetDir := folder.path
	if row := state.dropFolderRow(view, event.Target); row >= 0 {
		targetDir = joinSFTPPath(view.local, folder.path, folder.rows[row].entry.Name)
	}
	if view.local {
		if len(event.Paths) > 0 {
			state.copyLocalDrop(view, event.Paths, targetDir)
		}
		return gfx.EventResult{Handled: len(event.Paths) > 0, Repaint: true}
	}
	return state.queueDroppedFiles(view, event.Paths, targetDir)
}

// queueDroppedFiles queues the files of one drop into targetDir.
func (state *State) queueDroppedFiles(view *sftpView, paths []string, targetDir string) gfx.EventResult {
	queued := 0
	var batch []uint64
	var firstError string
	for _, local := range paths {
		info, err := os.Stat(local)
		if err != nil {
			if firstError == "" {
				firstError = state.formatSFTPError(err)
			}
			continue
		}
		if id := state.queueSFTPUploadTo(view, local, info.IsDir(), targetDir); id != 0 {
			queued++
			batch = append(batch, id)
		} else if firstError == "" {
			firstError = view.errorText
		}
	}
	view.recordUploadBatch(batch)
	if queued > 0 {
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.Tools.DropUploadingFmt, queued, targetDir)}
	}
	if firstError != "" {
		view.errorText = firstError
	}
	return gfx.EventResult{Handled: queued > 0, Repaint: true}
}

// fileDropOnPage is FileDrop for files that are not over the assistant: the file
// panel and the terminals.
func (state *State) fileDropOnPage(event gfx.FileDropEvent) gfx.EventResult {
	if result, handled := state.sftpTabFileDrop(event); handled {
		return result
	}
	switch event.Phase {
	case gfx.FileDropOver:
		if view := state.dropPanel(event.X, event.Y); view != nil {
			row := state.dropFolderRow(view, event.Target)
			changed := !view.dropping || view.dropRow != row
			view.dropping, view.dropRow = true, row
			others := state.clearDropExcept(view)
			terminal := state.clearTerminalDrop()
			return gfx.EventResult{Handled: true, Repaint: changed || others || terminal}
		}
		repaint := state.clearDropPanels()
		if session, bounds, ok := state.desktopDropAt(event.X, event.Y); ok {
			target := terminalDrop{session: session.ID, bounds: bounds, desktop: true}
			changed := state.terminalDrop != target
			state.terminalDrop = target
			return gfx.EventResult{Handled: true, Repaint: repaint || changed}
		}
		if upload, ok := state.terminalUploadAt(event.X, event.Y); ok {
			changed := state.terminalDrop != upload
			state.terminalDrop = upload
			return gfx.EventResult{Handled: true, Repaint: repaint || changed}
		}
		if state.clearTerminalDrop() {
			repaint = true
		}
		return gfx.EventResult{Handled: state.terminalTakesPaths(event.X, event.Y) ||
			state.interactiveOnlyTerminalAt(event.X, event.Y) != nil ||
			state.recordingDropArea(event.X, event.Y), Repaint: repaint}
	}
	repaint := state.clearDrop()
	if view := state.dropPanel(event.X, event.Y); view != nil {
		return state.applyFileDropToPanel(view, event)
	}
	if session, _, ok := state.desktopDropAt(event.X, event.Y); ok {
		paths := slices.Clone(event.Paths)
		state.dropDesktopFiles(session.desk, paths)
		return gfx.EventResult{Handled: len(paths) > 0, Repaint: true}
	}
	if upload, ok := state.terminalUploadAt(event.X, event.Y); ok {
		if upload.rz && state.uploadToTerminalWithRZ(upload, event.Paths) {
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if session := state.interactiveOnlyTerminalAt(event.X, event.Y); session != nil {
			state.fileOpenNotice(nil, session.Title, state.messages.SFTPErrInteractiveOnly, components.ToastError)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{Handled: state.uploadToTerminalFolder(upload, event.Paths), Repaint: true}
	}
	if session := state.interactiveOnlyTerminalAt(event.X, event.Y); session != nil {
		state.fileOpenNotice(nil, session.Title, state.messages.SFTPErrInteractiveOnly, components.ToastError)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.terminalTakesPaths(event.X, event.Y) {
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		session.sendTerminalPaths(true, event.Paths)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.recordingDropArea(event.X, event.Y) && len(event.Paths) == 1 {
		state.openRecording(event.Paths[0])
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{Repaint: repaint}
}

// paintTerminalDrop marks the terminal that files being dragged over it would
// be uploaded from, and where.
func (state *State) paintTerminalDrop(canvas *gfx.Canvas) {
	if drop := state.terminalDrop; drop.session != 0 {
		label := fmt.Sprintf(state.messages.Tools.DropTerminalUploadFmt, state.dropDirectoryLabel(drop))
		if drop.desktop {
			label = state.messages.Tools.DropDesktopFiles
			if session, ok := state.sessionByIDPointer(drop.session); ok && session.desk != nil {
				if _, ok := session.desk.session.(desktop.GuestFiles); ok {
					label = state.messages.Tools.DropGuestFiles
				}
			}
		} else if !drop.rz && !drop.sftp {
			label = state.dropFolderGuidance(drop)
			if drop.directory != "" {
				label = label + " (" + drop.directory + ")"
			}
		}
		state.paintSFTPDropOverlay(canvas, drop.bounds, label)
	}
	if drop := state.terminalPathDrop; drop.session != 0 {
		state.paintSFTPDropOverlayWithIcon(canvas, drop.bounds, state.messages.SFTPInsertPath, iconTerminal)
	}
}

// paneBoundsAt is the pane under a window point and where it sits, whether or
// not its session still exists.
func (state *State) paneBoundsAt(x, y float32) (gfx.Rect, bool) {
	_, bounds, ok := state.paneBoundsIndexAt(x, y)
	return bounds, ok
}

// paneBoundsIndexAt is the pane index under a window point and where it sits.
func (state *State) paneBoundsIndexAt(x, y float32) (int, gfx.Rect, bool) {
	if state.activeSection != sectionTerminal || state.modalBlocksPanel() || state.pointInContext(x, y) {
		return 0, gfx.Rect{}, false
	}
	state.refreshWorkspaceViews()
	frame := state.workspacePixelBounds(state.viewport)
	for index := range state.panes {
		bounds := pixelBounds(frame, state.panes[index].Bounds)
		if pointInRect(x, y, bounds) {
			return index, bounds, true
		}
	}
	return 0, gfx.Rect{}, false
}

// paneAt is the session under a window point, with the pane it fills.
func (state *State) paneAt(x, y float32) (*Session, gfx.Rect, bool) {
	index, bounds, ok := state.paneBoundsIndexAt(x, y)
	if !ok {
		return nil, gfx.Rect{}, false
	}
	session, ok := state.sessionByIDPointer(state.panes[index].SessionID)
	if !ok {
		return nil, gfx.Rect{}, false
	}
	return session, bounds, true
}

// interactiveOnlyTerminalAt is the remote terminal under a window point whose
// host is confined to its interactive session, so files dropped on it cannot be
// uploaded over SFTP.
func (state *State) interactiveOnlyTerminalAt(x, y float32) *Session {
	session, _, ok := state.terminalPaneAt(x, y)
	if !ok || session.isLocal() || !session.host.interactiveOnly() {
		return nil
	}
	return session
}

// terminalPaneAt is the terminal under a window point, with the pane it fills.
func (state *State) terminalPaneAt(x, y float32) (*Session, gfx.Rect, bool) {
	session, bounds, ok := state.paneAt(x, y)
	if !ok || session.term == nil || session.term.shell == nil {
		return nil, gfx.Rect{}, false
	}
	return session, bounds, true
}

func (state *State) dropDirectoryLabel(drop terminalDrop) string {
	if drop.directory == "" {
		return state.messages.Tools.DropShellFolder
	}
	return drop.directory
}

func (state *State) dropFolderGuidance(drop terminalDrop) string {
	if session, ok := state.sessionByIDPointer(drop.session); ok {
		if session.host.Protocol == protocolADB {
			return state.messages.SFTPPickFolderTitle
		}
		if session.shellRZ == sshconn.RZUnknown {
			switch {
			case state.sftpDropRZOff:
				return state.messages.Tools.DropEnableRZ
			case drop.rz:
				return state.messages.Tools.DropRZSelection
			default:
				return state.messages.Tools.DropNeedShellPrompt
			}
		}
	}
	return state.messages.Tools.DropChooseSFTPFolder
}

// interactiveOnlyRZ reports whether a session confined to its interactive
// shell (and not a network device console) may try rz for a terminal drop
// without a prior background probe: the probe is withheld by policy, and SFTP
// is unavailable on the same connection anyway.
func (session *Session) interactiveOnlyRZ() bool {
	if session == nil || session.isLocal() || !session.host.isSSH() || session.host.bootTerminal() {
		return false
	}
	if session.deviceConsole || session.host.DeviceConsole {
		return false
	}
	return session.interactiveOnly || session.host.InteractiveOnly
}

// A nested shell may be ready for rz without reporting any directories.
// Neither its parent's last report nor the file panel says where it is.
func (state *State) terminalUploadAt(x, y float32) (terminalDrop, bool) {
	session, bounds, ok := state.terminalPaneAt(x, y)
	if !ok || session.isLocal() || !session.canBrowseFiles() || session.conn == nil || session.phase != sshconn.PhaseConnected || session.containerCommand != "" {
		return terminalDrop{}, false
	}
	if session.host.interactiveOnly() {
		if !session.interactiveOnlyRZ() || state.sftpDropRZOff || !state.terminalDropShellReady(session, false) {
			return terminalDrop{}, false
		}
		return terminalDrop{session: session.ID, bounds: bounds, rz: true}, true
	}
	t := session.term
	drop := terminalDrop{session: session.ID, bounds: bounds}
	rzUnknown := session.shellRZ == sshconn.RZUnknown
	drop.rz = !state.sftpDropRZOff && (session.shellRZ == sshconn.RZAvailable || rzUnknown) && state.terminalDropShellReady(session, false)
	if t.directoryConfirmed && validSyncDirectory(t.reportedDirectory.Path) {
		drop.directory = t.reportedDirectory.Path
		// A manual child reports only folders, so a fresh parent prompt
		// restores the login account. A configured login command can give a
		// different user the same prompt markers as the SSH login.
		sharedLogin := t.injection.sharedToken && (hasLoginCommand(session.host.LoginCommand) || t.inheritedLogin)
		drop.sftp = !t.injection.childDirectory && !sharedLogin && !t.commandActive
	}
	if !drop.rz && !rzUnknown && t.reportedDirectory.Path == "" && session.files == nil {
		return terminalDrop{}, false
	}
	return drop, true
}

// probeShellRZ asks the host whether the shell can run rz, so files dropped on
// the terminal can be sent with it as the shell's own user. The answer runs on
// its own goroutine: the window keeps painting while the server answers.
func (state *State) probeShellRZ(session *Session) {
	if session == nil || session.isLocal() || session.conn == nil || session.containerCommand != "" {
		return
	}
	prober, ok := session.conn.(interface {
		ProbeRZ(context.Context) sshconn.RZAvailability
	})
	if !ok {
		return
	}
	id, conn := session.ID, session.conn
	session.shellRZ = sshconn.RZNotProbed
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		availability := prober.ProbeRZ(ctx)
		state.aiPost(func(state *State) {
			current, ok := state.sessionByIDPointer(id)
			if !ok || current.conn != conn || current.term == nil {
				return
			}
			current.shellRZ = availability
		})
	}()
}

// terminalDropShellReady reports whether the terminal can take a command
// line: it is a POSIX shell stopped at its own prompt, with no program or
// pending line owning the keys. armed lets the dropped job itself check for
// that prompt: its own hold and pending rz job are not a sign of other work.
func (state *State) terminalDropShellReady(session *Session, armed bool) bool {
	t := session.term
	if t == nil || t.shell == nil || t.ended || session.containerCommand != "" ||
		t.exec != nil || session.transfer.phase != transferNone ||
		(!armed && (t.transferHoldsInput || session.rzsz != nil)) ||
		t.injection.holding() || t.login.running || t.login.hasNext() ||
		t.pasteQueue.active || t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.POSIX && kind != shellkind.Unknown {
		return false
	}
	if (t.commandReporting || t.folderIntegrationSeen) && t.promptIdle() && !t.promptDirty {
		return true
	}
	// A gateway menu can take a selection key and open the target shell
	// without an Enter to submit a line, so promptDirty stays set. The
	// screen row proof below is about the current prompt: it may accept a
	// redrawn prompt only after the key, never the row the key was typed at.
	if t.promptDirty && !t.promptDrawnAfterInput() {
		return false
	}
	return t.execQuiet(false) && t.idleNestedShellPrompt(state.now())
}

// promptDrawnAfterInput reports whether the live cursor row has changed since
// the latest input was sent. A new shell prompt moves to another row or
// redraws its content; a key still waiting for the remote to act on leaves
// the row as it was.
func (t *terminal) promptDrawnAfterInput() bool {
	id, version := t.screen.LiveCursorStamp()
	return id != t.inputLineID || version != t.inputLineVersion
}

// uploadToTerminalWithRZ sends dropped files with rz in the terminal's shell,
// so they are written as the shell's current user wherever that user may be
// (after su, for instance). A folder, oversized file or failed start can
// still use SFTP if the login shell confirmed its destination.
func (state *State) uploadToTerminalWithRZ(upload terminalDrop, paths []string) bool {
	session, ok := state.sessionByIDPointer(upload.session)
	if !ok {
		return false
	}
	if len(paths) == 0 || len(paths) > maxSendFiles {
		return false
	}
	// Let rz inherit the live cwd. A cached path can belong to a suspended
	// parent shell, and cd would also change the user's working directory.
	command, err := rzszShellCommand(true, "", false)
	if err != nil {
		return false
	}
	files := make([]zmodem.SendFile, 0, len(paths))
	opened := make([]*os.File, 0, len(paths))
	abandon := func() bool {
		for _, file := range opened {
			file.Close()
		}
		return false
	}
	var total int64
	for _, local := range paths {
		info, err := os.Stat(local)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSendSize {
			return abandon()
		}
		file, err := os.Open(local)
		if err != nil {
			return abandon()
		}
		opened = append(opened, file)
		files = append(files, zmodem.SendFile{
			Name: filepath.Base(local), Size: info.Size(), ModTime: info.ModTime(), Mode: uint32(info.Mode().Perm()), Source: file,
		})
		total += info.Size()
	}
	job := &rzszJob{
		sessionID:     session.ID,
		upload:        true,
		drop:          true,
		dropDirectory: state.dropDirectoryLabel(upload),
		dropTotal:     len(paths),
		sources:       opened,
		engine:        newTerminalUploadSender(session, files),
		bytes:         total,
	}
	job.store(rzszSnapshot(session, job))
	return state.armRZSZ(session, job, command)
}

// uploadToTerminalFolder queues the dropped files into the folder the terminal's
// shell is in and reports whether any was queued. The transfers run on the
// session's file worker, made again if the panel was closed, and are followed in
// the transfer center like any other.
func (state *State) uploadToTerminalFolder(upload terminalDrop, paths []string) bool {
	session, ok := state.sessionByIDPointer(upload.session)
	if !ok {
		return false
	}
	if !upload.sftp {
		state.fileOpenNotice(nil, session.Title, state.dropFolderGuidance(upload), components.ToastWarning)
		return true
	}
	if session.files == nil || session.files.worker == nil {
		state.openSFTP(session)
	}
	view := session.files
	if view == nil || view.worker == nil {
		state.status = state.messages.SFTPUnavailable
		return false
	}
	// The terminal's folder is a path on the host. While the panel shows a
	// container, an upload there would reach the container's copy of that path.
	if view.container {
		state.fileOpenNotice(nil, session.Title, state.messages.SFTPWindow.ContainerTerminalDropUnsupported, components.ToastWarning)
		return false
	}
	// The person is at the terminal and will type next, so the transfer center
	// stays as it was rather than opening over the shell and taking the keyboard.
	transfersOpen := state.transfers.open
	batch := terminalUploadBatch{view: view, title: session.Title, directory: upload.directory, pending: map[uint64]struct{}{}}
	var uploadIDs []uint64
	for _, local := range paths {
		info, err := os.Stat(local)
		if err != nil {
			continue
		}
		if id := state.queueSFTPUploadTo(view, local, info.IsDir(), upload.directory); id != 0 {
			batch.pending[id] = struct{}{}
			uploadIDs = append(uploadIDs, id)
		}
	}
	view.recordUploadBatch(uploadIDs)
	state.transfers.open = transfersOpen
	batch.total = len(batch.pending)
	if batch.total == 0 {
		return false
	}
	state.terminalUploads = append(state.terminalUploads, batch)
	state.fileOpenNotice(nil, batch.title, fmt.Sprintf(state.messages.Tools.DropUploadingFmt, batch.total, batch.directory), components.ToastInfo)
	return true
}

// terminalUploadBatch is the files of one drop on a terminal, followed until
// every transfer has ended so that a single notice can say how it went: the
// transfer center stays shut, and nothing else would tell.
type terminalUploadBatch struct {
	view             *sftpView
	title, directory string
	pending          map[uint64]struct{}
	total, failed    int
	reason           string // why the first failed transfer failed
}

// settleTerminalUploads counts the transfers of view that have ended and, once a
// drop has none left running, tells how it went.
func (state *State) settleTerminalUploads(view *sftpView) {
	for index := 0; index < len(state.terminalUploads); {
		batch := &state.terminalUploads[index]
		if batch.view != view {
			index++
			continue
		}
		for id := range batch.pending {
			at := slices.IndexFunc(view.transfers, func(snapshot sftpclient.TransferSnapshot) bool { return snapshot.ID == id })
			if at < 0 {
				delete(batch.pending, id) // the worker has let it go; how it ended is not known
				continue
			}
			switch snapshot := view.transfers[at]; snapshot.State {
			case sftpclient.TransferCompleted:
				delete(batch.pending, id)
			case sftpclient.TransferFailed, sftpclient.TransferCanceled:
				if snapshot.Retryable && transferSnapshotConflict(snapshot) {
					continue
				}
				delete(batch.pending, id)
				if batch.failed++; batch.reason == "" {
					batch.reason = snapshot.Error
				}
			}
		}
		if len(batch.pending) > 0 {
			index++
			continue
		}
		done := *batch
		state.terminalUploads = slices.Delete(state.terminalUploads, index, index+1)
		m := state.messages.Tools
		if done.failed == 0 {
			state.fileOpenNotice(nil, done.title, fmt.Sprintf(m.DropTerminalDoneFmt, done.total, done.directory), components.ToastSuccess)
			continue
		}
		state.fileOpenNotice(nil, done.title, fmt.Sprintf(m.DropTerminalFailedFmt, done.failed, done.total, done.directory, done.reason), components.ToastError)
	}
}

// forgetTerminalUploads stops following the drops of a file view that is going
// away.
func (state *State) forgetTerminalUploads(view *sftpView) {
	state.terminalUploads = slices.DeleteFunc(state.terminalUploads, func(batch terminalUploadBatch) bool { return batch.view == view })
}

// terminalTakesPaths reports whether the point is on the terminal of a live
// shell on this computer, which can be handed paths to type.
func (state *State) terminalTakesPaths(x, y float32) bool {
	if state.activeSection != sectionTerminal || state.modalBlocksPanel() || state.pointInContext(x, y) {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.isLocal() && (session.containerCommand == "" || session.commandSeesHostFiles) && session.term != nil && session.term.shell != nil
}

// clearDrop ends a hover over the panel or a terminal and reports whether
// anything showed it.
func (state *State) clearDrop() bool {
	panels := state.clearDropPanels()
	terminal := state.clearTerminalDrop()
	return panels || terminal
}

// clearDropPanels ends a hover over the panel and reports whether anything
// showed it.
func (state *State) clearDropPanels() bool {
	changed := false
	for index := range state.sessions {
		if view := state.sessions[index].files; view != nil && view.dropping {
			view.dropping, view.dropRow = false, -1
			changed = true
		}
	}
	return changed
}

// clearTerminalDrop ends a hover over a terminal and reports whether anything
// showed it.
func (state *State) clearTerminalDrop() bool {
	changed := state.terminalDrop != terminalDrop{}
	state.terminalDrop = terminalDrop{}
	return changed
}

// clearTerminalPathDrop ends the highlight of a file window's drag over a
// terminal of this window and reports whether anything showed it.
func (state *State) clearTerminalPathDrop() bool {
	changed := state.terminalPathDrop != terminalPathDrop{}
	state.terminalPathDrop = terminalPathDrop{}
	return changed
}

// clearDropExcept clears the hover of every panel but view's.
func (state *State) clearDropExcept(keep *sftpView) bool {
	changed := false
	for index := range state.sessions {
		if view := state.sessions[index].files; view != nil && view != keep && view.dropping {
			view.dropping, view.dropRow = false, -1
			changed = true
		}
	}
	return changed
}

// quotedPaths makes paths safe to type into the local shell's command language.
// A shell in a WSL distribution takes the paths as that distribution names them, quoted
// for a POSIX shell; one that cannot be named there is typed as it is.
func quotedPaths(paths []string, distro string, kind shellkind.Kind) string {
	quoted := make([]string, len(paths))
	for index, p := range paths {
		switch {
		case distro != "":
			if linux, ok := localshell.WSLPath(p, distro); ok {
				p = linux
			}
			quoted[index] = shellQuote(p)
		case kind == shellkind.PowerShell:
			// Double quotes evaluate $() and variables. PowerShell also treats
			// typographic single quotes as delimiters, so double those too.
			quoted[index] = "'" + strings.NewReplacer(
				"'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019",
				"\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b",
			).Replace(p) + "'"
		case kind == shellkind.Cmd || kind != shellkind.POSIX && runtime.GOOS == "windows":
			quoted[index] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
		default:
			quoted[index] = shellQuote(p)
		}
	}
	return strings.Join(quoted, " ")
}

// wslDistro is the WSL distribution a local session's shell runs in.
func (session *Session) wslDistro() string {
	if conn, ok := session.conn.(*localConn); ok {
		distro, _ := localshell.WSLDistro(conn.shell)
		return distro
	}
	return ""
}
