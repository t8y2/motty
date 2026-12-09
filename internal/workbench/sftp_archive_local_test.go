package workbench

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

// writeLocalArchiveFixture lays out the folder a local pack is tested on:
//
//	a.txt
//	dir/b.txt
//	dir/inner/c.txt
func writeLocalArchiveFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"a.txt":           "alpha",
		"dir/b.txt":       "beta",
		"dir/inner/c.txt": "gamma",
	}
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func readLocalArchiveNames(t *testing.T, name string) []string {
	t.Helper()
	switch compressSuffix(name) {
	case ".zip":
		reader, err := zip.OpenReader(name)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		defer reader.Close()
		names := make([]string, 0, len(reader.File))
		for _, entry := range reader.File {
			names = append(names, entry.Name)
		}
		return names
	case ".tar.gz", ".tgz":
		file, err := os.Open(name)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		defer file.Close()
		compressed, err := gzip.NewReader(file)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		reader := tar.NewReader(compressed)
		names := make([]string, 0, 6)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				return names
			}
			if err != nil {
				t.Fatalf("read %s: %v", name, err)
			}
			names = append(names, header.Name)
		}
	}
	t.Fatalf("unexpected archive %s", name)
	return nil
}

// TestLocalCompressPacksTheSelectionFlat keeps the shape magicdragoon asked
// for: the archive's root is the selection itself, not a wrapper around it, so
// a file unpacks beside the name that was picked.
func TestLocalCompressPacksTheSelectionFlat(t *testing.T) {
	dir := writeLocalArchiveFixture(t)
	for _, target := range []string{"picked.zip", "picked.tar.gz"} {
		destination := filepath.Join(dir, target)
		if err := localCompress(context.Background(), dir, []string{"a.txt", "dir"}, destination, nil); err != nil {
			t.Fatalf("pack %s: %v", target, err)
		}
		names := readLocalArchiveNames(t, destination)
		want := []string{"a.txt", "dir/", "dir/b.txt", "dir/inner/", "dir/inner/c.txt"}
		if compressSuffix(target) == ".zip" {
			// zip keeps folders as names too; the trailing slash is optional for
			// a reader, and both spellings mean the same entry.
			want = []string{"a.txt", "dir/", "dir/b.txt", "dir/inner/", "dir/inner/c.txt"}
		}
		slices.Sort(names)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Fatalf("%s holds %v, want %v", target, names, want)
		}
	}
}

// TestLocalCompressKeepsAnExistingFile keeps the rule the server-side pack
// keeps with link(2): a pack never replaces what is already there.
func TestLocalCompressKeepsAnExistingFile(t *testing.T) {
	dir := writeLocalArchiveFixture(t)
	destination := filepath.Join(dir, "picked.tar.gz")
	if err := os.WriteFile(destination, []byte("keep me"), 0o644); err != nil {
		t.Fatalf("write the existing archive: %v", err)
	}
	if err := localCompress(context.Background(), dir, []string{"a.txt"}, destination, nil); err == nil {
		t.Fatal("packing over an existing file was accepted")
	}
	kept, err := os.ReadFile(destination)
	if err != nil || string(kept) != "keep me" {
		t.Fatalf("the existing file changed: %q, %v", kept, err)
	}
}

// TestLocalCompressLeavesASymbolicLinkOut covers a link inside a packed folder:
// following it would store another folder's bytes under this folder's names.
func TestLocalCompressLeavesASymbolicLinkOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	dir := writeLocalArchiveFixture(t)
	if err := os.Symlink(filepath.Join(dir, "a.txt"), filepath.Join(dir, "dir", "link.txt")); err != nil {
		t.Skipf("no symbolic link here: %v", err)
	}
	destination := filepath.Join(dir, "picked.tar.gz")
	if err := localCompress(context.Background(), dir, []string{"dir"}, destination, nil); err != nil {
		t.Fatalf("pack: %v", err)
	}
	if names := readLocalArchiveNames(t, destination); slices.Contains(names, "dir/link.txt") {
		t.Fatalf("the link was stored: %v", names)
	}
}

// TestLocalSelectionCanCompress is the gate the local pane's menu asks: a local
// selection is packable, and one holding a link is not, as on the server.
func TestLocalSelectionCanCompress(t *testing.T) {
	state := &State{}
	folder := &sftpView{local: true}
	folder.lfolder.rows = []sftpRow{
		{entry: sftpclient.Entry{Name: "docs", Mode: os.ModeDir | 0o755}, selected: true},
		{entry: sftpclient.Entry{Name: "notes.txt", Mode: 0o644}, selected: true},
	}
	if !state.canCompressSFTP(nil, folder) {
		t.Fatal("a local selection cannot be packed")
	}
	folder.lfolder.rows[1].entry.Mode = os.ModeSymlink | 0o777
	if state.canCompressSFTP(nil, folder) {
		t.Fatal("a local selection holding a link can be packed")
	}
}

// TestLocalCompressFromTheMenuPacksTheSelection walks the path a user takes on
// this computer's panel: the menu offers compression, the dialog suggests the
// entry's name, and the archive lands in the folder the selection sits in.
func TestLocalCompressFromTheMenuPacksTheSelection(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := localFixture(t)
	view := openLocalPane(t, state, session, root)
	clickSFTPLocalRow(t, state, view, "report.txt")
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 300, Y: 200}}
	canvas, _ := paintedTexts(state)
	item, ok := menuHit(canvas, state, hitSFTPMenuCompress)
	if !ok || item.Disabled {
		t.Fatal("this computer's selection offers no compression")
	}
	chooseMenu(t, state, hitSFTPMenuCompress)
	if view.dialog != sftpDialogCompress {
		t.Fatalf("dialog = %v, want the compression dialog", view.dialog)
	}
	if got := view.dialogEditor.String(); got != "report.txt.tar.gz" {
		t.Fatalf("suggested name = %q", got)
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.extracting && !view.localBusy })
	archive := filepath.Join(root, "report.txt.tar.gz")
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("the archive did not land beside the selection: %v", err)
	}
	names := readLocalArchiveNames(t, archive)
	if !slices.Contains(names, "report.txt") {
		t.Fatalf("the archive holds %v", names)
	}
	// The panel shows what it just wrote, the way a server's listing does.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		for _, row := range view.lfolder.rows {
			if row.entry.Name == "report.txt.tar.gz" {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	listed := make([]string, 0, len(view.lfolder.rows))
	for _, row := range view.lfolder.rows {
		listed = append(listed, row.entry.Name)
	}
	t.Fatalf("the panel still lists %v after the archive landed", listed)
}

// TestLocalArchiveNameUsesTheFolderNotItsPath pins the name the dialog opens
// with for a selection: the folder's own name, not the whole "C:\Users\me\Docs"
// a slash-only base name would hand back, which the dialog then refuses as a
// path.
func TestLocalArchiveNameUsesTheFolderNotItsPath(t *testing.T) {
	dir := writeLocalArchiveFixture(t)
	view := &sftpView{local: true}
	entries := []sftpclient.Entry{{Name: "a.txt"}, {Name: "dir"}}
	base := view.archiveBaseName(dir, entries)
	if base != filepath.Base(dir) {
		t.Fatalf("a selection is named after %q, want the folder %q", base, filepath.Base(dir))
	}
	if strings.ContainsAny(base+".tar.gz", "/\\") {
		t.Fatalf("the suggested name is a path: %q", base)
	}
}

type localArchiveCloseFailure struct {
	bytes.Buffer
	err    error
	closed bool
}

func (file *localArchiveCloseFailure) Close() error {
	file.closed = true
	return file.err
}

func TestLocalArchiveReportsDestinationCloseFailure(t *testing.T) {
	dir := writeLocalArchiveFixture(t)
	closeErr := errors.New("destination close failed")
	for _, suffix := range []string{".zip", ".tar.gz"} {
		t.Run(suffix, func(t *testing.T) {
			file := &localArchiveCloseFailure{err: closeErr}
			err := writeLocalArchive(context.Background(), file, dir, []string{"a.txt"}, suffix, nil)
			if !file.closed || !errors.Is(err, closeErr) {
				t.Fatalf("destination close failure was lost: closed=%v err=%v", file.closed, err)
			}
			// A source error must survive a second failure while closing.
			file = &localArchiveCloseFailure{err: closeErr}
			err = writeLocalArchive(context.Background(), file, dir, []string{"missing"}, suffix, nil)
			if !errors.Is(err, os.ErrNotExist) || !errors.Is(err, closeErr) {
				t.Fatalf("source or destination error was lost: %v", err)
			}
		})
	}
}

func TestLocalCompressRemovesFailedAndCanceledArchives(t *testing.T) {
	dir := writeLocalArchiveFixture(t)
	for _, suffix := range []string{".zip", ".tar.gz"} {
		for _, canceled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/canceled=%v", suffix, canceled), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				sources, want := []string{"a.txt", "missing"}, os.ErrNotExist
				if canceled {
					cancel()
					sources, want = []string{"dir"}, context.Canceled
				}
				target := filepath.Join(dir, "failed"+suffix)
				if err := localCompress(ctx, dir, sources, target, nil); !errors.Is(err, want) {
					t.Fatalf("compression error = %v, want %v", err, want)
				}
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unfinished archive remains: %v", err)
				}
			})
		}
	}
}

func TestLocalCompressGuardsSourcesAndFinishesOnItsOriginalSide(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%v", existing), func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			root := localFixture(t)
			view := openLocalPane(t, state, session, root)
			clickSFTPLocalRow(t, state, view, "report.txt")
			target := filepath.Join(root, "picked.zip")
			if existing {
				if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			state.startSFTPArchiveLocal(session, view, root, []string{"report.txt"}, "picked.zip")
			if !state.sftpNavigationReady(view, true) || view.localBusy {
				t.Fatal("compression locked local browsing")
			}
			for _, action := range []gfx.ID{hitSFTPRename, hitSFTPDelete, hitSFTPChmod, hitSFTPCompress} {
				state.clickSFTPLocal(session, view, action)
				if view.rename != nil || view.dialog != sftpDialogNone {
					t.Fatal("a source mutation opened during compression", action)
				}
			}
			if state.moveLocalEntries(view, root, []sftpclient.Entry{{Name: "report.txt"}}, filepath.Join(root, "photos")) {
				t.Fatal("a source move started during compression")
			}
			remotePath := view.path
			view.local = false
			waitSFTP(t, state, session, func(view *sftpView) bool { return !view.extracting })
			if view.localBusy || view.local || view.path != remotePath {
				t.Fatal("completion did not release its own side")
			}
			if existing {
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "keep" {
					t.Fatalf("existing destination changed: %q, %v", data, err)
				}
			} else if sftpRowNameIndex(view.lfolder.rows, "picked.zip") < 0 {
				t.Fatal("completion did not refresh the original local pane")
			}
		})
	}
}

func TestLocalCompressionCanBrowseAwayAndKeepTheCurrentFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := localFixture(t)
	view := openLocalPane(t, state, session, root)
	state.startSFTPArchiveLocal(session, view, root, []string{"report.txt"}, "picked.zip")
	photos := filepath.Join(root, "photos")
	if err := state.navigateLocalDirectory(view, photos); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.extracting })
	if view.lfolder.path != photos || sftpRowNameIndex(view.lfolder.rows, "picked.zip") >= 0 {
		t.Fatalf("archive completion replaced the visited local folder: %q", view.lfolder.path)
	}
	if _, err := os.Stat(filepath.Join(root, "picked.zip")); err != nil {
		t.Fatal(err)
	}
}
