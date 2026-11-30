package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/text"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

func TestSFTPGBKFilenameRetainsTheServerPath(t *testing.T) {
	const directory = "/home/test"
	const rawFolder = "\xd6\xd0\xce\xc4bak"
	const rawFile = "\xb2\xe2\xca\xd4.txt"
	const rawRenamed = "\xca\xd4\xbc\xfe.txt"
	const content = "contents of the GBK-named file"
	for _, encoding := range []string{"GBK", "GB18030"} {
		t.Run(encoding, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			session.host.Encoding = encoding
			view := session.files
			target := directory + "/" + rawFolder
			remote.mu.Lock()
			remote.entries[directory] = []os.FileInfo{
				workbenchFileInfo{name: rawFolder, mode: os.ModeDir | 0o755},
			}
			remote.entries[target] = []os.FileInfo{
				workbenchFileInfo{name: rawFile, mode: 0o644, size: int64(len(content))},
			}
			remote.files[target+"/"+rawFile] = []byte(content)
			remote.mu.Unlock()
			state.listSFTP(view, directory)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 1 })
			if row := &view.rows[0]; row.filenameLabel() != "中文bak" || row.entry.Name != rawFolder {
				t.Fatalf("folder label = %q, server name = %q", row.filenameLabel(), row.entry.Name)
			}
			clickSFTPRow(t, state, view, rawFolder)
			state.openSelectedSFTP(view)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == target })
			if got := view.pathInput().String(); got != directory+"/中文bak" {
				t.Fatalf("path field = %q", got)
			}
			if got := view.crumbs[len(view.crumbs)-1].label; got != "中文bak" {
				t.Fatalf("breadcrumb = %q", got)
			}
			clickSFTPRow(t, state, view, rawFile)
			local := filepath.Join(t.TempDir(), "测试.txt")
			state.sftpDownloadDirectory = ""
			state.options.SaveFile = func(options app.SaveFileOptions) (string, error) {
				if options.SuggestedName != "测试.txt" {
					t.Errorf("suggested filename = %q", options.SuggestedName)
				}
				return local, nil
			}
			state.downloadSFTP(view)
			waitSFTP(t, state, session, func(v *sftpView) bool {
				return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
			})
			got, err := os.ReadFile(local)
			if err != nil || string(got) != content {
				t.Fatalf("download = %q, %v", got, err)
			}
			if !state.beginSFTPRename(view) || view.rename.editor.String() != "测试.txt" {
				t.Fatal("rename editor did not show the decoded filename")
			}
			view.rename.editor = *text.NewEditor("试件.txt")
			if !state.submitSFTPRename(view, view.rename) {
				t.Fatal("rename was not queued")
			}
			waitSFTP(t, state, session, func(v *sftpView) bool {
				return !v.busy && sftpRowIndexOrNegative(v, rawRenamed) >= 0
			})
			remote.mu.Lock()
			got = append([]byte(nil), remote.files[target+"/"+rawRenamed]...)
			remote.mu.Unlock()
			if string(got) != content {
				t.Fatalf("renamed raw path has %q", got)
			}
			state.listSFTP(view, directory)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == directory })
			field := view.pathInput()
			*field = *text.NewEditor(directory + "/中文bak")
			state.submitSFTPPath(view)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == target })
		})
	}
}

// #1853: on a GBK host the panel shows GBK names decoded and leaves UTF-8
// names alone, and what Motty writes there (a new folder, an upload, a folder
// upload's contents) lands under the GBK bytes, so it lists as the name typed
// and not as a second, garbled entry.
func TestSFTPGBKHostWritesNamesInItsEncoding(t *testing.T) {
	const directory = "/home/test"
	const rawReport = "\xb1\xa8\xb8\xe6.txt"                     // 报告.txt
	const rawFolder = "\xd0\xc2\xbd\xa8\xce\xc4\xbc\xfe\xbc\xd0" // 新建文件夹
	state, session, _, remote := openTestSFTP(t)
	session.host.Encoding = "GBK"
	view := session.files
	remote.mu.Lock()
	remote.entries[directory] = []os.FileInfo{
		workbenchFileInfo{name: rawReport, mode: 0o644, size: 3},
		workbenchFileInfo{name: "已有.txt", mode: 0o644, size: 3},
	}
	remote.files[directory+"/"+rawReport] = []byte("gbk")
	remote.files[directory+"/已有.txt"] = []byte("utf")
	remote.mu.Unlock()
	state.listSFTP(view, directory)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 2 })
	labels := map[string]string{}
	for index := range view.rows {
		labels[view.rows[index].entry.Name] = view.rows[index].filenameLabel()
	}
	if labels[rawReport] != "报告.txt" || labels["已有.txt"] != "已有.txt" {
		t.Fatalf("labels = %q", labels)
	}

	// A UTF-8 name on this host downloads under its own name.
	clickSFTPRow(t, state, view, "已有.txt")
	downloads := t.TempDir()
	state.sftpDownloadDirectory = ""
	state.options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		if options.SuggestedName != "已有.txt" {
			t.Errorf("suggested name = %q", options.SuggestedName)
		}
		return filepath.Join(downloads, options.SuggestedName), nil
	}
	state.downloadSFTP(view)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
	})

	state.openSFTPDialog(view, sftpDialogCreateDirectory)
	view.dialogEditor.Insert("新建文件夹")
	state.submitSFTPDialog(view)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && sftpRowIndexOrNegative(v, rawFolder) >= 0 })

	// A file uploaded from this computer, and the names below an uploaded
	// folder, are written in GBK.
	source := t.TempDir()
	report := filepath.Join(source, "报告2.txt")
	if err := os.WriteFile(report, []byte("up"), 0o600); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(source, "资料")
	if err := os.MkdirAll(filepath.Join(tree, "子目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "子目录", "说明.md"), []byte("doc"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.queueSFTPUpload(view, report, false)
	state.queueSFTPUpload(view, tree, true)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		done := 0
		for _, transfer := range v.transfers {
			if transfer.State == sftpclient.TransferCompleted {
				done++
			}
		}
		return done == 3
	})
	gbk := func(text string) string {
		encoded, err := charset.EncodeFilename(text, "GBK")
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	remote.mu.Lock()
	uploaded := string(remote.files[directory+"/"+gbk("报告2.txt")])
	nested := string(remote.files[directory+"/"+gbk("资料/子目录/说明.md")])
	remote.mu.Unlock()
	if uploaded != "up" || nested != "doc" {
		t.Fatalf("uploads under GBK names = %q, %q", uploaded, nested)
	}

	// A name GBK cannot hold is refused, not written under a substitute.
	state.openSFTPDialog(view, sftpDialogCreateDirectory)
	view.dialogEditor.Insert("表情😀")
	state.submitSFTPDialog(view)
	if view.dialog != sftpDialogCreateDirectory || view.dialogError == "" {
		t.Fatalf("an unencodable name was accepted: dialog=%v error=%q", view.dialog, view.dialogError)
	}
}

// A folder download from a GBK host makes this computer's names from the
// decoded ones, so the copy reads the same as the server's listing.
func TestSFTPGBKFolderDownloadUsesDecodedLocalNames(t *testing.T) {
	const directory = "/home/test"
	const rawFolder = "\xd6\xd0\xce\xc4"   // 中文
	const rawFile = "\xb2\xe2\xca\xd4.txt" // 测试.txt
	state, session, _, remote := openTestSFTP(t)
	session.host.Encoding = "GBK"
	view := session.files
	remote.mu.Lock()
	remote.entries[directory] = []os.FileInfo{workbenchFileInfo{name: rawFolder, mode: os.ModeDir | 0o755}}
	remote.entries[directory+"/"+rawFolder] = []os.FileInfo{workbenchFileInfo{name: rawFile, mode: 0o644, size: 4}}
	remote.files[directory+"/"+rawFolder+"/"+rawFile] = []byte("data")
	remote.mu.Unlock()
	state.listSFTP(view, directory)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 1 })
	clickSFTPRow(t, state, view, rawFolder)
	local := t.TempDir()
	state.sftpDownloadDirectory = local
	state.downloadSFTP(view)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
	})
	got, err := os.ReadFile(filepath.Join(local, "中文", "测试.txt"))
	if err != nil || string(got) != "data" {
		t.Fatalf("decoded local copy = %q, %v", got, err)
	}
}
