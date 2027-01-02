package workbench

import (
	"path"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/charset"
	"motty/internal/sftpclient"
)

func TestTransferCenterDecodesGBKRemoteNamesAndPaths(t *testing.T) {
	rawDir, err := charset.EncodeFilename("/中文目录", "GBK")
	if err != nil {
		t.Fatalf("encode dir: %v", err)
	}
	rawFile, err := charset.EncodeFilename("测试Oracle报告.docx", "GBK")
	if err != nil {
		t.Fatalf("encode file: %v", err)
	}
	rawSource := path.Join(rawDir, rawFile)
	localDir := t.TempDir()
	localDest := filepath.Join(localDir, "测试Oracle报告.docx")
	localUpload := filepath.Join(localDir, "照片.jpg")

	state, session, _, _ := openTestSFTP(t)
	view := session.files
	view.filenameEncoding = "GBK"
	view.transferServer = "gbk-ftp"
	view.transferAddress = "127.0.0.1:21"

	view.transfers = []sftpclient.TransferSnapshot{{
		ID:          1,
		Operation:   sftpclient.OperationDownload,
		Source:      rawSource,
		Destination: localDest,
		Recursive:   true,
		State:       sftpclient.TransferCompleted,
		FilesTotal:  1,
		FilesDone:   1,
	}}
	state.syncQueuedTransfersWithOrigin(view, nil, nil, nil)
	if len(state.transfers.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(state.transfers.entries))
	}
	entry := &state.transfers.entries[0]

	if entry.title != "测试Oracle报告.docx" {
		t.Fatalf("entry.title = %q, want %q", entry.title, "测试Oracle报告.docx")
	}
	if !strings.HasPrefix(entry.rowName, "测试Oracle报告.docx") {
		t.Fatalf("entry.rowName = %q, want decoded filename prefix", entry.rowName)
	}
	if entry.searchTitle != strings.ToLower("测试Oracle报告.docx") {
		t.Fatalf("entry.searchTitle = %q, want %q", entry.searchTitle, strings.ToLower("测试Oracle报告.docx"))
	}
	if got := entry.displaySourcePath(rawSource); got != "/中文目录/测试Oracle报告.docx" {
		t.Fatalf("displaySourcePath = %q, want %q", got, "/中文目录/测试Oracle报告.docx")
	}
	if got := entry.displayDestinationPath(localDest); got != localDest {
		t.Fatalf("displayDestinationPath changed local path: %q", got)
	}

	// Detached history survives closing the owning view.
	entry.owner = nil
	state.describeTransfer(entry)
	if entry.title != "测试Oracle报告.docx" {
		t.Fatalf("detached entry.title = %q, want %q", entry.title, "测试Oracle报告.docx")
	}

	// Detached transfer dock route formats decode remote paths while preserving local paths.
	dockWin := &sftpWindow{owner: state}
	if got := dockWin.dockEntryDetailRoute(entry); !strings.Contains(got, "/中文目录/测试Oracle报告.docx") || !strings.Contains(got, localDest) {
		t.Fatalf("download dockEntryDetailRoute = %q", got)
	}

	// Upload keeps local UTF-8 source unchanged and decodes remote GBK destination.
	upload := transferEntry{
		server:           "gbk-ftp",
		address:          "127.0.0.1:21",
		filenameEncoding: "GBK",
		snapshot: sftpclient.TransferSnapshot{
			Operation:   sftpclient.OperationUpload,
			Source:      localUpload,
			Destination: rawSource,
		},
	}
	state.describeTransfer(&upload)
	if upload.title != "照片.jpg" {
		t.Fatalf("upload.title = %q, want %q", upload.title, "照片.jpg")
	}
	if got := dockWin.dockEntryShortRoute(&upload); !strings.Contains(got, "/中文目录") {
		t.Fatalf("upload dockEntryShortRoute = %q, want decoded remote dir", got)
	}
	if got := dockWin.dockEntryDetailRoute(&upload); !strings.Contains(got, localUpload) || !strings.Contains(got, "/中文目录/测试Oracle报告.docx") {
		t.Fatalf("upload dockEntryDetailRoute = %q", got)
	}

	// Remote copy decodes each endpoint with its own encoding.
	rawSJIS, err := charset.EncodeFilename("日本語.txt", "Shift_JIS")
	if err != nil {
		t.Fatalf("encode Shift_JIS: %v", err)
	}
	copyEntry := transferEntry{
		server:                 "dest",
		sourceServer:           "src",
		filenameEncoding:       "Shift_JIS",
		sourceFilenameEncoding: "GBK",
		snapshot: sftpclient.TransferSnapshot{
			Operation:   sftpclient.OperationRemoteCopy,
			Source:      rawSource,
			Destination: "/" + rawSJIS,
		},
	}
	state.describeTransfer(&copyEntry)
	if copyEntry.title != "测试Oracle报告.docx" {
		t.Fatalf("copyEntry.title = %q, want %q", copyEntry.title, "测试Oracle报告.docx")
	}
	if got := copyEntry.displayDestinationPath(copyEntry.snapshot.Destination); got != "/日本語.txt" {
		t.Fatalf("copyEntry destination = %q, want %q", got, "/日本語.txt")
	}

	// Valid UTF-8 and undecodable bytes stay unchanged (no guessing).
	if got := entry.displaySourcePath("/UTF8中文.txt"); got != "/UTF8中文.txt" {
		t.Fatalf("valid UTF-8 modified: %q", got)
	}
	rawBad := "/\xff\xfe"
	if got := entry.displaySourcePath(rawBad); got != rawBad {
		t.Fatalf("undecodable bytes modified: %q", got)
	}

	// Batch download reports capture filename encoding independently of the live view.
	reqs := []sftpDownloadRequest{
		{view: view, remoteDir: rawDir, entry: sftpclient.Entry{Name: rawFile}, localPath: localDest},
		{view: view, remoteDir: rawDir, entry: sftpclient.Entry{Name: rawFile}, localPath: localDest + ".2"},
	}
	report := state.transfers.downloads.start(reqs)
	if report == nil || report.filenameEncoding != "GBK" {
		t.Fatalf("downloadReport.filenameEncoding = %+v, want GBK", report)
	}
}
