package workbench

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

const (
	archiveMissingTool = "MOTTY_ARCHIVE_MISSING_TOOL:"
	archiveExists      = "MOTTY_ARCHIVE_DESTINATION_EXISTS"
)

type archiveResult struct {
	sequence          uint64
	directory, target string
	sources           []string
	compress          bool
	local             bool
	output            []byte
	err               error
}

// A pack owns its inputs and output while the user browses. Keep its progress
// separate from the navigation and transfer statuses of both panes.
type sftpCompression struct {
	source    string
	local     bool
	started   time.Time
	processed atomic.Int64
	canceling bool
	directory string // normalized, with a trailing slash
	reserved  map[string]bool
}

func newSFTPCompression(source string, local bool, dir string, sources []string, target string) *sftpCompression {
	pack := &sftpCompression{
		source: source, local: local, started: time.Now(),
		directory: strings.TrimRight(compressionPathKey(local, dir), "/") + "/",
		reserved:  make(map[string]bool, len(sources)+1),
	}
	for _, name := range sources {
		pack.reserved[compressionPathKey(local, name)] = true
	}
	pack.reserved[compressionPathKey(local, target)] = true
	return pack
}

func compressionPathKey(local bool, location string) string {
	key := directoryTreePathKey(local, location)
	if local {
		return filepath.ToSlash(key)
	}
	return key
}

func (pack *sftpCompression) protects(local bool, directory, name string) bool {
	if pack == nil || pack.local != local {
		return false
	}
	key := compressionPathKey(local, joinSFTPPath(local, directory, name))
	if strings.HasPrefix(pack.directory, strings.TrimRight(key, "/")+"/") {
		return true // moving an ancestor would move the whole selection
	}
	relative, inside := strings.CutPrefix(key, pack.directory)
	first, _, _ := strings.Cut(relative, "/")
	return inside && pack.reserved[first]
}

func (view *sftpView) compressionProtectsSelection(local bool) bool {
	if view.compression == nil || view.compression.local != local {
		return false
	}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	for index := range folder.rows {
		row := folder.rows[index]
		if row.selected && view.compression.protects(local, folder.path, row.entry.Name) {
			return true
		}
	}
	return false
}

func (view *sftpView) archiveBlocksAction(action gfx.ID, protected bool) bool {
	switch action {
	case hitSFTPExtract, hitSFTPCompress:
		return view.extracting
	case hitSFTPRename, hitSFTPDelete, hitSFTPMove, hitSFTPChmod, hitSFTPChown, hitSFTPCutFiles:
		return protected
	}
	return false
}

func (pack *sftpCompression) blocksMove(local bool, from string, entries []sftpclient.Entry, to string) bool {
	if pack == nil || pack.local != local {
		return false
	}
	for _, entry := range entries {
		if pack.protects(local, from, entry.Name) || pack.protects(local, to, entry.Name) {
			return true
		}
	}
	return false
}

func (state *State) declareSFTPCompression(view *sftpView) {
	pack := view.compression
	if pack == nil {
		return
	}
	m, theme := state.messages, state.Theme()
	var progress string
	if n := pack.processed.Load(); pack.local || n > 0 {
		progress = fmt.Sprintf(m.Tools.CompressProcessedFmt, formatBytes(n))
	} else {
		progress = fmt.Sprintf(m.ConnElapsedFmt, clockText(int64(time.Since(pack.started)/time.Second)))
	}
	ui.Spinner().Size(16, 16).Shrink(0)
	ui.Text(fmt.Sprintf(m.Tools.CompressRunningFmt, pack.source)).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
	ui.Text(progress).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Shrink(0)
	if ui.Button(m.Cancel).XSmall().Ghost().Shrink(0).Hit(hitSFTPCompressionCancel, m.Cancel).Disabled(pack.canceling).Clicked() {
		pack.canceling = true
		view.cancelExtract()
	}
	ui.Canvas().RequestFrameIn(time.Second / 4)
}

func (state *State) pumpSFTPArchive(session *Session, view *sftpView) {
	if view.archiveResults == nil {
		return
	}
	select {
	case result := <-view.archiveResults:
		view.archiveResults = nil
		state.finishSFTPArchive(session.ID, view, result.sequence, result.directory, result.sources, result.target, result.compress, result.output, result.err, result.local)
	default:
	}
}

func archiveToolCheck(tool string) string {
	return "if ! command -v " + shellQuote(tool) + " >/dev/null 2>&1; then printf '%s\\n' " +
		shellQuote(archiveMissingTool+tool) + "; exit 127; fi; "
}

func archiveDestinationCheck(destination string) string {
	quoted := shellQuote(destination)
	return "if [ -e " + quoted + " ] || [ -L " + quoted + " ]; then printf '%s\\n' " +
		shellQuote(archiveExists) + "; exit 17; fi; "
}

// Non-interactive SSH sessions often start in the C locale. Info-ZIP may
// otherwise discard Unicode characters while converting archive member names.
func archiveUTF8Locale() string {
	return "if command -v locale >/dev/null 2>&1; then " +
		"for archive_locale in C.UTF-8 C.utf8 en_US.UTF-8 en_US.utf8; do " +
		"case \"$(LC_ALL=\"$archive_locale\" locale charmap 2>/dev/null)\" in " +
		"UTF-8|UTF8) export LC_ALL=\"$archive_locale\"; break;; esac; done; fi; "
}

// compressSuffix returns the recognized output suffix, including its dot.
// Extraction also supports formats that Motty cannot create.
func compressSuffix(name string) string {
	lower := strings.ToLower(name)
	for _, suffix := range [...]string{".tar.gz", ".tgz", ".zip"} {
		if strings.HasSuffix(lower, suffix) {
			return suffix
		}
	}
	return ""
}

// compressCommand runs entirely on the server. Its private staging directory
// lives beside the final archive; linking the finished file publishes it
// without ever replacing an existing file, directory or dangling symlink. Every
// name is packed as the list shows it, from directory, so one entry and a
// whole selection are the same command.
func compressCommand(directory string, names []string, destination string) string {
	if len(names) == 0 {
		return ""
	}
	var tools, pack, payload string
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, shellQuote(name))
	}
	entries := strings.Join(quoted, " ")
	switch compressSuffix(destination) {
	case ".zip":
		tools, payload = archiveToolCheck("zip")+archiveUTF8Locale(), "archive.zip"
		pack = "zip -qr \"$stage/" + payload + "\" -- " + entries
	case ".tar.gz", ".tgz":
		tools, payload = archiveToolCheck("tar")+archiveToolCheck("gzip"), "archive.tar.gz"
		pack = "tar -czf \"$stage/" + payload + "\" -- " + entries
	default:
		return ""
	}
	parent := path.Dir(destination)
	return "( " + tools + archiveToolCheck("mktemp") + archiveToolCheck("ln") +
		archiveDestinationCheck(destination) + "stage=$(mktemp -d -- " +
		shellQuote(path.Join(parent, ".motty-compress.XXXXXXXX")) + ") || exit; " +
		"trap 'rm -rf -- \"$stage\"' 0; " +
		"cd -- " + shellQuote(directory) + " || exit; " + pack + " || exit; " +
		"if ! ln -- \"$stage/" + payload + "\" " + shellQuote(destination) + "; then " +
		archiveDestinationCheck(destination) + "exit 1; fi ) 2>&1"
}

// canCompressSFTP reports whether the panel's selection can be packed: on the
// server with its own zip or tar, or on this machine with the formats Motty
// writes itself. The selection becomes one archive, so a link in it is refused
// before a dialog offers a result that would mean different bytes.
func (state *State) canCompressSFTP(session *Session, view *sftpView) bool {
	if view.local {
		return sftpSelectionCompressible(view.active())
	}
	// The pack runs as a host command, and a container's paths mean something
	// else there: packing inside a container is not offered until it can run in
	// the container itself.
	if view.container {
		return false
	}
	return session.host.System != sshconn.SystemWindows && sftpSelectionCompressible(view.active())
}

// sftpSelectionCompressible reports whether the selected rows are entries both
// archive tools pack the same way. A symbolic link is left out: tar would store
// the link while zip follows it, so the same name would mean different bytes.
func sftpSelectionCompressible(folder *sftpFolder) bool {
	count := 0
	for index := range folder.rows {
		row := folder.rows[index]
		if !row.selected {
			continue
		}
		if row.entry.IsLink() {
			return false
		}
		count++
	}
	return count > 0
}

// archiveDialogSources are the entries an open archive dialog acts on: the
// selection's entries, else the one entry a dialog was opened with.
func (view *sftpView) archiveDialogSources() []string {
	entries := view.dialogEntries
	if len(entries) == 0 && view.dialogEntry.Name != "" {
		entries = []sftpclient.Entry{view.dialogEntry}
	}
	sources := make([]string, 0, len(entries))
	for _, entry := range entries {
		sources = append(sources, entry.Name)
	}
	return sources
}

// archiveSourceName names what an archive operation works on for the messages
// that report it: the entry's own name, or how many entries there are.
func (state *State) archiveSourceName(folder *sftpFolder, sources []string) string {
	if len(sources) == 1 {
		return folder.displayFilename(sources[0])
	}
	return fmt.Sprintf(state.messages.SFTPItemsFmt, len(sources))
}

// archiveSourcePath is archiveSourceName with its folder for the one entry; a
// whole selection has no single path, so its count names it.
func (state *State) archiveSourcePath(folder *sftpFolder, local bool, directory string, sources []string) string {
	if len(sources) == 1 {
		return folder.displayFilename(archiveLocation(local, directory, sources[0]))
	}
	return fmt.Sprintf(state.messages.SFTPItemsFmt, len(sources))
}

// archiveBaseName names a new archive: the one entry's name, or the folder the
// selection is in when several entries go together. This computer's folders are
// read with its own separator, because path.Base would hand back the whole
// "C:\Users\me\Docs" and the name would then be refused as a path.
func (view *sftpView) archiveBaseName(directory string, entries []sftpclient.Entry) string {
	if len(entries) > 1 {
		base := path.Base(directory)
		if view.local {
			base = filepath.Base(directory)
		}
		if base != "/" && base != "\\" && base != "." && base != "" && base != string(filepath.Separator) {
			return base
		}
	}
	return entries[0].Name
}

// archiveLocation joins an archive's folder and name the way the panel shows
// paths: server paths use slashes, this machine's follow its own separator.
func archiveLocation(local bool, directory, name string) string {
	if local {
		return filepath.Join(directory, name)
	}
	return path.Join(directory, name)
}

func (state *State) openSFTPCompressDialog(view *sftpView) {
	// The pack runs on the host, so a container view has nothing to offer.
	if view == nil || view.container {
		return
	}
	state.openSFTPCompressDialogNow(view)
}

func (state *State) openSFTPCompressDialogNow(view *sftpView) {
	session, ok := state.sftpSession(view)
	if !ok || view.extracting || view.local && view.localBusy || !state.canCompressSFTP(session, view) {
		return
	}
	entries := make([]sftpclient.Entry, 0, selectedSFTPCount(view))
	for _, row := range selectedSFTPRows(view) {
		entries = append(entries, row.entry)
	}
	if len(entries) == 0 {
		return
	}
	view.dialogEditor, view.dialogEditor2 = text.Editor{}, text.Editor{}
	view.dialogEntry, view.dialogEntries = entries[0], entries
	// This computer's panel keeps its folder in the local listing; a server's
	// path is the view's own.
	view.archiveDirectory = view.active().path
	view.dialogError = ""
	view.dialogEditor.Insert(view.displayFilename(view.archiveBaseName(view.active().path, entries)) + ".tar.gz")
	view.dialog = sftpDialogCompress
}

func (state *State) submitSFTPCompress(view *sftpView) bool {
	session, ok := state.sftpSession(view)
	if !ok || (!view.local && session.conn == nil) {
		return false
	}
	name := strings.TrimSpace(view.dialogEditor.String())
	directory := view.archiveDirectory
	if directory == "" {
		directory = view.path
	}
	if name == "" || strings.ContainsAny(name, "/\\\x00\r\n") {
		view.dialogError = state.messages.Tools.CompressErrorName
		return false
	}
	sources := view.archiveDialogSources()
	if len(sources) == 0 {
		view.dialogError = state.messages.Tools.CompressErrorName
		return false
	}
	remoteName := name
	if !view.local {
		var err error
		remoteName, err = view.remoteFilename(name)
		if err != nil {
			view.dialogError = state.sftpNameEncodingError(view, name)
			return false
		}
	}
	if view.local {
		if compressSuffix(remoteName) == "" {
			view.dialogError = state.messages.Tools.CompressErrorName
			return false
		}
		state.startSFTPArchiveLocal(session, view, directory, sources, remoteName)
		return true
	}
	command := compressCommand(directory, sources, path.Join(directory, remoteName))
	if command == "" {
		view.dialogError = state.messages.Tools.CompressErrorName
		return false
	}
	state.startSFTPArchive(session, view, directory, sources, remoteName, command, true)
	return true
}

func (state *State) startSFTPArchive(session *Session, view *sftpView, directory string, sources []string, target, command string, compress bool) {
	state.closeSFTPDialog(view)
	view.extracting = true
	source := state.archiveSourceName(view.active(), sources)
	if compress {
		view.compression = newSFTPCompression(source, false, directory, sources, target)
	} else {
		view.busy = true
		view.operation = sftpclient.OperationList
		view.errorText, view.refreshStatus = "", sftpStatus{}
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.Tools.ExtractRunningFmt, source)}
	}
	view.archiveSequence++
	sequence, commands := view.archiveSequence, state.sftpCommands(session, view)
	results, notify := make(chan archiveResult, 1), state.notifyForView(session, view)
	view.archiveResults = results
	ctx, cancel := context.WithTimeout(context.Background(), extractTimeout)
	view.cancelExtract = cancel
	pack := view.compression
	go func() {
		defer cancel()
		var output []byte
		var err error
		if compress {
			output, err = runSFTPRemoteCompression(ctx, commands, target, command, pack.processed.Store)
		} else {
			output, err = commands.RunCommand(ctx, command, maxExtractOutput)
		}
		results <- archiveResult{sequence: sequence, directory: directory, sources: sources, target: target, compress: compress, output: output, err: err}
		notify()
	}()
}

// startSFTPArchiveLocal packs on this machine. The walk runs beside the panel,
// as a server-side pack does, so a large folder keeps the window responsive and
// the pack can be canceled.
func (state *State) startSFTPArchiveLocal(session *Session, view *sftpView, directory string, sources []string, target string) {
	state.closeSFTPDialog(view)
	view.extracting = true
	pack := newSFTPCompression(state.archiveSourceName(&view.lfolder, sources), true, directory, sources, target)
	view.compression = pack
	view.archiveSequence++
	sequence := view.archiveSequence
	results, notify := make(chan archiveResult, 1), state.notifyForView(session, view)
	view.archiveResults = results
	ctx, cancel := context.WithTimeout(context.Background(), extractTimeout)
	view.cancelExtract = cancel
	go func() {
		defer cancel()
		err := localCompress(ctx, directory, sources, filepath.Join(directory, target), func(n int64) { pack.processed.Add(n) })
		results <- archiveResult{sequence: sequence, directory: directory, sources: sources, target: target, compress: true, local: true, err: err}
		notify()
	}()
}

func (state *State) finishSFTPArchive(sessionID uint32, view *sftpView, sequence uint64, directory string, sources []string, target string, compress bool, output []byte, err error, local bool) {
	session, ok := state.sftpSession(view)
	if !ok || session.ID != sessionID || session.files != view || !view.extracting || view.archiveSequence != sequence {
		return
	}
	m := state.messages.Tools
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	view.extracting, view.compression, view.cancelExtract = false, nil, nil
	if !compress {
		view.busy, view.errorText = false, ""
	}
	// The local writer removes its partial archive on failure. A user who
	// browsed back to its folder may already have seen that entry.
	if local && folder.path == directory && folder.navigation.id == 0 && !view.busy && !view.localBusy && view.errorText == "" && !errors.Is(err, fs.ErrExist) {
		state.refreshLocalDirectory(view)
	}
	if err != nil {
		if !compress {
			view.setItemCountStatus(sftpItems, len(view.active().rows))
		}
		title, format := m.ExtractFailedTitle, m.ExtractFailedFmt
		if compress {
			title, format = m.CompressFailedTitle, m.CompressFailedFmt
		}
		if errors.Is(err, context.Canceled) {
			state.fileOpenNotice(view.detached, state.messages.SFTPCanceled, fmt.Sprintf(m.ArchiveCanceledFmt, state.archiveSourcePath(folder, local, directory, sources)), components.ToastInfo)
			return
		}
		reason := strings.TrimSpace(string(output))
		switch {
		case errors.Is(err, fs.ErrExist):
			reason = fmt.Sprintf(m.ArchiveDestinationExistsFmt, folder.displayFilename(archiveLocation(local, directory, target)))
		case strings.Contains(reason, archiveMissingTool):
			_, tool, _ := strings.Cut(reason, archiveMissingTool)
			tool, _, _ = strings.Cut(tool, "\n")
			reason = fmt.Sprintf(m.ArchiveToolMissingFmt, strings.TrimSpace(tool))
		case strings.Contains(reason, archiveExists):
			reason = fmt.Sprintf(m.ArchiveDestinationExistsFmt, folder.displayFilename(archiveLocation(local, directory, target)))
		case reason == "":
			reason = err.Error()
		}
		state.fileOpenPathReason(view.detached, title, format, state.archiveSourcePath(folder, local, directory, sources), firstLines(reason, 3), components.ToastError)
		return
	}
	source := state.archiveSourceName(folder, sources)
	if compress {
		done := fmt.Sprintf(m.CompressDoneFmt, source, folder.displayFilename(target))
		state.fileOpenNotice(view.detached, folder.displayFilename(target), done, components.ToastSuccess)
		if !local {
			view.forgetListing(directory)
			// A listing (including a joined prefetch) which observes the old
			// contents must still finish its navigation before we refresh it.
			if folder.navigation.id != 0 && folder.navigation.path == directory {
				view.refreshAfterListing = directory
			} else {
				delete(view.prefetching, directory)
				if folder.path == directory && folder.navigation.id == 0 && view.worker != nil {
					state.refreshSFTPDirectory(view, directory)
				}
			}
		}
		return
	}
	view.forgetListings()
	view.refreshStatus = sftpStatus{text: fmt.Sprintf(m.ExtractDoneFmt, source, folder.displayFilename(target))}
	if folder.path == directory {
		state.listSFTP(view, directory)
	} else {
		view.status = view.refreshStatus
		view.refreshStatus = sftpStatus{}
	}
}
