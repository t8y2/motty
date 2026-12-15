package workbench

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// TestDraggingARemoteRowOutPromisesItsContent is the feature the issue asks for:
// a remote row taken past the window becomes a promise whose content is
// produced when the target asks, not a download that started at the press.
func TestDraggingARemoteRowOutPromisesItsContent(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	file := dualHit(t, view, dualRow(t, w, false, "notes.txt"))
	view.Press(file.X+20, file.Y+10)
	view.Move(file.X+40, file.Y+10)
	view.Move(1400, 400)
	promises := view.Driver().DraggedPromises()
	if len(promises) != 1 || promises[0].Name != "notes.txt" || promises[0].Size != 11 || promises[0].Directory {
		t.Fatalf("the drag offered %+v, want notes.txt of 11 bytes", promises)
	}
	reader, err := promises[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(body) != "hello world" {
		t.Fatalf("the promised file read %q, %v", body, err)
	}
}

// TestDraggingARemoteFolderOutListsItsChildren checks the tree the target walks
// when a folder is dragged out.
func TestDraggingARemoteFolderOutListsItsChildren(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	folder := dualHit(t, view, dualRow(t, w, false, "docs"))
	view.Press(folder.X+20, folder.Y+10)
	view.Move(folder.X+40, folder.Y+10)
	view.Move(1400, 400)
	promises := view.Driver().DraggedPromises()
	if len(promises) != 1 || promises[0].Name != "docs" || !promises[0].Directory {
		t.Fatalf("the drag offered %+v, want the docs folder", promises)
	}
	children, err := promises[0].List()
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 1 || children[0].Name != "guide.md" || children[0].Size != 7 {
		t.Fatalf("the folder listed %+v, want guide.md", children)
	}
	reader, err := children[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(reader)
	reader.Close()
	if string(body) != "guide\n" {
		t.Fatalf("the child read %q", body)
	}
}

// TestDraggingALocalRowOutOffersItsPath keeps the local side of the transfer
// window on the same gesture: the file already exists, so no content is
// produced, and its real path is what the target copies.
func TestDraggingALocalRowOutOffersItsPath(t *testing.T) {
	_, w, _, host, localDir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	file := dualHit(t, view, dualRow(t, w, true, "中文上传.yml"))
	view.Press(file.X+20, file.Y+10)
	view.Move(file.X+40, file.Y+10)
	view.Move(1400, 400)
	paths, _ := view.Driver().DraggedFiles()
	want := filepath.Join(localDir, "中文上传.yml")
	if !slices.Equal(paths, []string{want}) {
		t.Fatalf("the drag offered %q, want %q", paths, want)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatalf("the path offered does not exist: %v", err)
	}
}

// TestDraggingAPanelRowOutOfTheWindowPromisesIt is the docked panel's half of
// the gesture: the panel owns the press through its DragState, so the move out
// of the window is what tells the page the drag left the application.
func TestDraggingAPanelRowOutOfTheWindowPromisesIt(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	promise := dragPanelRowOut(t, state, session, "notes.txt")
	if promise.Size != 11 {
		t.Fatalf("the panel promised %d bytes, want 11", promise.Size)
	}
	reader, err := promise.Open()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(reader)
	reader.Close()
	if string(body) != "hello world" {
		t.Fatalf("the promised file read %q", body)
	}
}

func dragPanelRowOut(t *testing.T, state *State, session *Session, name string) app.FilePromise {
	t.Helper()
	preview, err := headless.Open(state.WindowConfig(app.Config{
		Title: "File panel", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { preview.Close() })
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	folder := session.files.active()
	index := sftpFolderRowIndex(folder, name)
	if index < 0 {
		t.Fatalf("missing %s", name)
	}
	row, ok := findSnapshotHit(preview.Snapshot(), folder.listRowsScope.At(index))
	if !ok {
		t.Fatal("the row was not painted")
	}
	x, y := row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2
	if err := preview.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := preview.Move(x+10, y); err != nil {
		t.Fatal(err)
	}
	if !session.files.panelDrag.state.Dragging() {
		t.Fatal("the panel drag did not start")
	}
	if err := preview.Move(1400, 400); err != nil {
		t.Fatal(err)
	}
	promises := preview.Driver().DraggedPromises()
	if len(promises) != 1 || promises[0].Name != name {
		t.Fatalf("the panel drag offered %+v, want %s", promises, name)
	}
	return promises[0]
}

func TestDraggedFolderKeepsItsTransportWhenThePanelIsReopened(t *testing.T) {
	for _, resumeFirst := range []bool{false, true} {
		name := "new panel"
		if resumeFirst {
			name = "resumed panel"
		}
		t.Run(name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			resume := func() {
				t.Helper()
				waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.prefetching) == 0 })
				state.suspendIdleSFTP(session)
				if session.files == nil || session.files.worker != nil {
					t.Fatal("the panel did not suspend")
				}
				state.openSFTP(session)
				waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
			}
			if resumeFirst {
				resume()
			}
			promise := dragPanelRowOut(t, state, session, "docs")
			check := func() {
				t.Helper()
				children, err := promise.List()
				if err != nil || len(children) != 1 || children[0].Name != "guide.md" {
					t.Fatalf("the desktop read a different folder: %+v, %v", children, err)
				}
			}
			if resumeFirst {
				state.closeSFTP(session)
				check()
			} else {
				resume()
				dedicated := &fakeConn{sftp: separateConnectionRemote()}
				current := session.files.openFiles
				state.options.Dial = func(sshconn.Config) Connection { return dedicated }
				state.startFileConnection(session, session.files, "/home/test", false, "")
				dedicated.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
				waitSFTP(t, state, session, func(v *sftpView) bool {
					return v.dedicated != nil && v.dedicated.ready
				})
				remote, err := current()
				if err != nil {
					t.Fatal(err)
				}
				defer remote.Close()
				if remote != dedicated.sftp {
					t.Fatal("the reopened panel's opener did not follow its dedicated connection")
				}
				check()
			}
		})
	}
}

func TestRepeatedDragDirectoryListingResolvesThePromisedPath(t *testing.T) {
	remote := linkPromiseFixture(t)
	remote.links["/alias"] = "/home/test/conf.d"
	promise := remoteDirectoryPromise(func() (sftpclient.Remote, error) { return remote, nil }, "alias", "/alias", nil, func(err error) { t.Error(err) })
	listed := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := promise.List()
			listed <- err
		}()
	}
	for range 2 {
		if err := <-listed; err != nil {
			t.Fatal(err)
		}
	}
	remote.links["/alias"] = "/usr/local/openresty/nginx/conf/nested"
	children, err := promise.List()
	if err != nil || len(children) != 1 || children[0].Name != "inner.conf" {
		t.Fatalf("a second listing followed a stale path: %+v, %v", children, err)
	}
}

// TestOwnWindowAtKnowsTheProcessWindows keeps an OS drag from starting merely
// because the pointer is over another Motty window with no drop target: the
// panes own that gesture.
func TestOwnWindowAtKnowsTheProcessWindows(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	visible := true
	frame := gfx.Rect{X: 100, Y: 100, Width: 800, Height: 600}
	state.SetWindow(func() (gfx.Rect, bool) { return frame, true }, func() bool { return visible })
	if !state.ownWindowAt(gfx.Point{X: 200, Y: 200}, nil) {
		t.Fatal("a point inside the window is not the process's")
	}
	if state.ownWindowAt(gfx.Point{X: 1000, Y: 200}, nil) {
		t.Fatal("a point outside every window is the process's")
	}
	visible = false
	if state.ownWindowAt(gfx.Point{X: 200, Y: 200}, nil) {
		t.Fatal("a hidden window took a drag")
	}
}

// linkPromiseFixture is a remote whose conf.d is the layout the drag-out bug
// was reported on: nginx configs linked into a folder, next to a real file, plus
// a link that points back at its folder and one that points nowhere.
func linkPromiseFixture(t *testing.T) *workbenchSFTPRemote {
	t.Helper()
	return &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test/conf.d": {
				workbenchFileInfo{name: "site.conf", mode: os.ModeSymlink | 0o777},
				workbenchFileInfo{name: "nested", mode: os.ModeSymlink | 0o777},
				workbenchFileInfo{name: "loop", mode: os.ModeSymlink | 0o777},
				workbenchFileInfo{name: "gone.conf", mode: os.ModeSymlink | 0o777},
				workbenchFileInfo{name: "local.conf", size: 6, mode: 0o644},
			},
			"/usr/local/openresty/nginx/conf": {
				workbenchFileInfo{name: "site.conf", size: 8, mode: 0o644},
			},
			"/usr/local/openresty/nginx/conf/nested": {
				workbenchFileInfo{name: "inner.conf", size: 5, mode: 0o644},
			},
		},
		files: map[string][]byte{
			"/usr/local/openresty/nginx/conf/site.conf":         []byte("upstream"),
			"/usr/local/openresty/nginx/conf/nested/inner.conf": []byte("inner"),
			"/home/test/conf.d/local.conf":                      []byte("local\n"),
		},
		links: map[string]string{
			"/home/test/conf.d/site.conf": "/usr/local/openresty/nginx/conf/site.conf",
			"/home/test/conf.d/nested":    "/usr/local/openresty/nginx/conf/nested",
			"/home/test/conf.d/loop":      "/home/test/conf.d",
			"/home/test/conf.d/gone.conf": "/nope",
		},
	}
}

// TestDraggingARemoteFolderFollowsItsLinks is the reported regression: a folder
// whose configs are symbolic links used to arrive empty because every link was
// dropped. The links now bring the content they name, a link back at an ancestor
// is not walked, and a dangling one is left out.
func TestDraggingARemoteFolderFollowsItsLinks(t *testing.T) {
	remote := linkPromiseFixture(t)
	openFiles := func() (sftpclient.Remote, error) { return remote, nil }
	var failures []error
	promises := remotePromises(openFiles, "/home/test", []sftpclient.Entry{
		{Name: "conf.d", Mode: os.ModeDir | 0o755},
	}, func(err error) { failures = append(failures, err) })
	if len(promises) != 1 || !promises[0].Directory {
		t.Fatalf("the folder was promised as %+v", promises)
	}
	children, err := promises[0].List()
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Fatalf("the listing reported %v", failures)
	}
	byName := make(map[string]app.FilePromise, len(children))
	for _, child := range children {
		byName[child.Name] = child
	}
	if len(byName) != 3 {
		t.Fatalf("the folder listed %+v, want site.conf, nested and local.conf", children)
	}
	// The linked file brings the target's bytes, not the link text's length.
	site := byName["site.conf"]
	if site.Name == "" || site.Directory || site.Size != int64(len("upstream")) {
		t.Fatalf("the linked file was promised as %+v", site)
	}
	reader, err := site.Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(body) != "upstream" {
		t.Fatalf("the linked file read %q, %v", body, err)
	}
	// A link to a folder is walked as the folder.
	nested := byName["nested"]
	if !nested.Directory {
		t.Fatalf("the linked folder was promised as %+v", nested)
	}
	inner, err := nested.List()
	if err != nil || len(inner) != 1 || inner[0].Name != "inner.conf" {
		t.Fatalf("the linked folder listed %+v, %v", inner, err)
	}
}

// TestDraggingALinkedRowOutPromisesWhatItNames keeps a link that is itself a
// dragged row on the same rule: the target's content, not an empty promise.
func TestDraggingALinkedRowOutPromisesWhatItNames(t *testing.T) {
	remote := linkPromiseFixture(t)
	openFiles := func() (sftpclient.Remote, error) { return remote, nil }
	promises := remotePromises(openFiles, "/home/test", []sftpclient.Entry{
		{Name: "conf.d-link", Mode: os.ModeSymlink | 0o777, LinkTarget: "/home/test/conf.d", LinkDir: true},
		{Name: "site", Mode: os.ModeSymlink | 0o777, LinkTarget: "/usr/local/openresty/nginx/conf/site.conf"},
	}, func(error) {})
	if len(promises) != 2 || !promises[0].Directory || promises[1].Directory {
		t.Fatalf("the links were promised as %+v", promises)
	}
	children, err := promises[0].List()
	if err != nil || len(children) != 3 {
		t.Fatalf("the linked folder listed %+v, %v", children, err)
	}
	reader, err := promises[1].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(body) != "upstream" {
		t.Fatalf("the linked file read %q, %v", body, err)
	}
}
