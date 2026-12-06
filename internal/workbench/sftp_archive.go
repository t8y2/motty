package workbench

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/text"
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
	output            []byte
	err               error
}

func (state *State) pumpSFTPArchive(session *Session, view *sftpView) {
	if view.archiveResults == nil {
		return
	}
	select {
	case result := <-view.archiveResults:
		view.archiveResults = nil
		state.finishSFTPArchive(session.ID, view, result.sequence, result.directory, result.sources, result.target, result.compress, result.output, result.err)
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

// canCompressSFTP reports whether the panel's selection can be packed on the
// server: one or more entries in the folder on show.
func (state *State) canCompressSFTP(session *Session, view *sftpView) bool {
	return !view.local && session.host.System != sshconn.SystemWindows && sftpSelectionCompressible(view.active())
}

// sftpSelectionCompressible reports whether the selected rows are entries both
// archive tools pack the same way. A symbolic link is left out: tar would store
// the link while zip follows it, so the same name would mean different bytes.
func sftpSelectionCompressible(folder *sftpFolder) bool {
	count := 0
	for index := range folder.rows {
		row := &folder.rows[index]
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
func (state *State) archiveSourceName(view *sftpView, sources []string) string {
	if len(sources) == 1 {
		return view.active().displayFilename(sources[0])
	}
	return fmt.Sprintf(state.messages.SFTPItemsFmt, len(sources))
}

// archiveSourcePath is archiveSourceName with its folder for the one entry; a
// whole selection has no single path, so its count names it.
func (state *State) archiveSourcePath(view *sftpView, directory string, sources []string) string {
	if len(sources) == 1 {
		return view.active().displayFilename(path.Join(directory, sources[0]))
	}
	return fmt.Sprintf(state.messages.SFTPItemsFmt, len(sources))
}

// archiveBaseName names a new archive: the one entry's name, or the folder the
// selection is in when several entries go together.
func archiveBaseName(directory string, entries []sftpclient.Entry) string {
	if len(entries) > 1 {
		if base := path.Base(directory); base != "/" && base != "." && base != "" {
			return base
		}
	}
	return entries[0].Name
}

func (state *State) openSFTPCompressDialog(view *sftpView) {
	session, ok := state.sftpSession(view)
	if !ok || !state.canCompressSFTP(session, view) {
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
	// A tree row's menu keeps the folder's own path and selection, so the
	// archive goes beside the row's parent, not beside the panel's folder.
	view.archiveDirectory = view.menuEntryDirectory(view.local, view.path)
	view.dialogError = ""
	view.dialogEditor.Insert(view.displayFilename(archiveBaseName(view.archiveDirectory, entries)) + ".tar.gz")
	view.dialog = sftpDialogCompress
}

func (state *State) submitSFTPCompress(view *sftpView) bool {
	session, ok := state.sftpSession(view)
	if !ok || session.conn == nil {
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
	remoteName, err := view.remoteFilename(name)
	if err != nil {
		view.dialogError = state.sftpNameEncodingError(view, name)
		return false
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
	view.busy, view.extracting = true, true
	view.operation = sftpclient.OperationList
	view.errorText, view.refreshStatus = "", ""
	source := state.archiveSourceName(view, sources)
	view.status = fmt.Sprintf(state.messages.Tools.ExtractRunningFmt, source)
	if compress {
		view.status = fmt.Sprintf(state.messages.Tools.CompressRunningFmt, source)
	}
	view.archiveSequence++
	sequence, connection := view.archiveSequence, view.fileConnection(session)
	results, notify := make(chan archiveResult, 1), state.notifyForView(session, view)
	view.archiveResults = results
	ctx, cancel := context.WithTimeout(context.Background(), extractTimeout)
	view.cancelExtract = cancel
	go func() {
		defer cancel()
		output, err := connection.RunCommand(ctx, command, maxExtractOutput)
		results <- archiveResult{sequence: sequence, directory: directory, sources: sources, target: target, compress: compress, output: output, err: err}
		notify()
	}()
}

func (state *State) finishSFTPArchive(sessionID uint32, view *sftpView, sequence uint64, directory string, sources []string, target string, compress bool, output []byte, err error) {
	session, ok := state.sftpSession(view)
	if !ok || session.ID != sessionID || session.files != view || !view.extracting || view.archiveSequence != sequence {
		return
	}
	m := state.messages.Tools
	view.extracting, view.busy, view.cancelExtract = false, false, nil
	view.errorText = ""
	if err != nil {
		view.setItemCountStatus(state.messages.SFTPItemsFmt, len(view.active().rows))
		title, format := m.ExtractFailedTitle, m.ExtractFailedFmt
		if compress {
			title, format = m.CompressFailedTitle, m.CompressFailedFmt
		}
		if errors.Is(err, context.Canceled) {
			state.fileOpenNotice(view.detached, state.messages.SFTPCanceled, fmt.Sprintf(m.ArchiveCanceledFmt, state.archiveSourcePath(view, directory, sources)), components.ToastInfo)
			return
		}
		reason := strings.TrimSpace(string(output))
		switch {
		case strings.Contains(reason, archiveMissingTool):
			_, tool, _ := strings.Cut(reason, archiveMissingTool)
			tool, _, _ = strings.Cut(tool, "\n")
			reason = fmt.Sprintf(m.ArchiveToolMissingFmt, strings.TrimSpace(tool))
		case strings.Contains(reason, archiveExists):
			reason = fmt.Sprintf(m.ArchiveDestinationExistsFmt, view.displayFilename(path.Join(directory, target)))
		case reason == "":
			reason = err.Error()
		}
		state.fileOpenPathReason(view.detached, title, format, state.archiveSourcePath(view, directory, sources), firstLines(reason, 3), components.ToastError)
		return
	}
	view.forgetListings()
	source := state.archiveSourceName(view, sources)
	view.refreshStatus = fmt.Sprintf(m.ExtractDoneFmt, source, view.displayFilename(target))
	if compress {
		view.refreshStatus = fmt.Sprintf(m.CompressDoneFmt, source, view.displayFilename(target))
	}
	if view.path == directory {
		state.listSFTP(view, directory)
	} else {
		view.status = view.refreshStatus
		view.refreshStatus = ""
	}
}
