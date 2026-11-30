package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/text"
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
