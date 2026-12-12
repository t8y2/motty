//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func openPathCommandsView(t *testing.T, state *State) *headless.Session {
	t.Helper()
	view, err := headless.Open(app.Config{
		Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(c.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		view.Close()
		t.Fatal(err)
	}
	if problems := headless.CheckLayout(view.Snapshot()); len(problems) > 0 {
		view.Close()
		t.Fatalf("layout problems: %v", problems)
	}
	return view
}

func hostByCatalog(state *State, id string) *Host {
	for index := range state.hosts {
		if state.hosts[index].CatalogID == id {
			return &state.hosts[index]
		}
	}
	return nil
}

// The Folder Favorites tab renders the folders the star menu offers (and not the
// named transfer profiles), and its editor writes a local folder to
// sftpLocalBookmarks and a remote one per host to sftpBookmarks.
func TestPathCommandsFavoritesTabAddEditDelete(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	state.pathCommands.tab = pathTabFavorites
	state.hosts = append(state.hosts,
		Host{Label: "s1", CatalogID: "c1"},
		Host{Label: "s2", CatalogID: "c2"},
	)
	// Seed: a local favorite, a remote favorite on c1, and a transfer profile
	// (which is not a folder favorite and must stay out of the table).
	state.sftpLocalBookmarks = append(state.sftpLocalBookmarks, "/Users/me/proj")
	state.sftpBookmarks = append(state.sftpBookmarks,
		sftpBookmark{host: "c1", path: "/var/www"},
		sftpBookmark{host: "c1", name: "Deploy", local: "/tmp/src", path: "/srv/app"},
	)

	view := openPathCommandsView(t, state)
	defer view.Close()

	texts := strings.Join(view.Texts(), "\n")
	if !strings.Contains(texts, "/Users/me/proj") || !strings.Contains(texts, "/var/www") {
		t.Fatalf("favorites tab did not paint the seeded folders: %v", view.Texts())
	}
	if strings.Contains(texts, "/srv/app") {
		t.Fatalf("favorites tab painted a transfer profile: %v", view.Texts())
	}

	// Add a second local folder.
	state.openPathFavoriteEdit(pathTabRow{})
	state.pathCommands.favoriteEdit.local = true
	state.pathCommands.favoriteEdit.pathEd.Insert("/Users/me/dev")
	state.savePathFavorite()
	if !slices.Contains(state.sftpLocalBookmarks, "/Users/me/dev") {
		t.Fatalf("local favorite not stored: %v", state.sftpLocalBookmarks)
	}

	// Add a new remote folder on c2.
	state.openPathFavoriteEdit(pathTabRow{})
	state.pathCommands.favoriteEdit.local = false
	state.pathCommands.favoriteEdit.pathEd.Insert("/opt/site")
	state.pathCommands.favoriteEdit.scope = []string{"c2"}
	state.savePathFavorite()
	if !slices.Contains(state.sftpBookmarks, sftpBookmark{host: "c2", path: "/opt/site"}) {
		t.Fatalf("remote favorite not stored: %v", state.sftpBookmarks)
	}

	// Move /var/www from c1 to c2, keeping the profile.
	state.openPathFavoriteEdit(pathTabRow{path: "/var/www", scope: []string{"c1"}})
	state.pathCommands.favoriteEdit.scope = []string{"c2"}
	state.savePathFavorite()
	if slices.Contains(state.sftpBookmarks, sftpBookmark{host: "c1", path: "/var/www"}) {
		t.Fatalf("old host kept the moved folder: %v", state.sftpBookmarks)
	}
	if !slices.Contains(state.sftpBookmarks, sftpBookmark{host: "c2", path: "/var/www"}) {
		t.Fatalf("new host did not get the folder: %v", state.sftpBookmarks)
	}
	if !slices.Contains(state.sftpBookmarks, sftpBookmark{host: "c1", name: "Deploy", local: "/tmp/src", path: "/srv/app"}) {
		t.Fatalf("transfer profile was disturbed: %v", state.sftpBookmarks)
	}
	scoped := false
	for _, row := range state.pathFavoriteRows(nil) {
		if !row.local && row.path == "/var/www" && slices.Contains(row.scope, "c2") {
			scoped = true
		}
	}
	if !scoped {
		t.Fatal("a saved per-host folder lost its server in the table row")
	}

	// Empty scope keeps one global folder (shared), not a copy per host.
	state.openPathFavoriteEdit(pathTabRow{})
	state.pathCommands.favoriteEdit.local = false
	state.pathCommands.favoriteEdit.pathEd.Insert("/global/site")
	state.pathCommands.favoriteEdit.scope = nil
	state.savePathFavorite()
	copies := 0
	for _, bookmark := range state.sftpBookmarks {
		if bookmark.path == "/global/site" {
			copies++
		}
	}
	if copies != 1 || !slices.Contains(state.sftpBookmarks, sftpBookmark{path: "/global/site", shared: true}) {
		t.Fatalf("global folder was not kept once: %v", state.sftpBookmarks)
	}

	// A server still sitting in the combobox at save time counts as chosen.
	state.openPathFavoriteEdit(pathTabRow{})
	state.pathCommands.favoriteEdit.local = false
	state.pathCommands.favoriteEdit.pathEd.Insert("/pending/site")
	state.pathCommands.favoriteEdit.scope = nil
	state.pathCommands.favoriteEdit.addChoice = "c1"
	state.savePathFavorite()
	if !slices.Contains(state.sftpBookmarks, sftpBookmark{host: "c1", path: "/pending/site"}) {
		t.Fatalf("pending server choice was not saved: %v", state.sftpBookmarks)
	}

	// Delete the local folder.
	state.deletePathFavorites([]pathTabRow{{local: true, path: "/Users/me/dev"}})
	if slices.Contains(state.sftpLocalBookmarks, "/Users/me/dev") {
		t.Fatalf("local favorite not deleted: %v", state.sftpLocalBookmarks)
	}
}

// The Log Paths tab aggregates every host's RemoteLogPaths, and its editor writes
// the path back to the chosen hosts, moving it off the ones it was taken from.
func TestPathCommandsLogsTabAddEditDelete(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	state.pathCommands.tab = pathTabLogPaths
	base := len(state.hosts)
	state.hosts = append(state.hosts,
		Host{Label: "s1", CatalogID: "c1"},
		Host{Label: "s2", CatalogID: "c2"},
	)
	state.hosts[base].RemoteLogPaths = []remoteLogPath{{Name: "Boot", Path: "/var/log/boot.log"}}

	view := openPathCommandsView(t, state)
	defer view.Close()

	if texts := strings.Join(view.Texts(), "\n"); !strings.Contains(texts, "/var/log/boot.log") {
		t.Fatalf("logs tab did not paint the seeded path: %v", view.Texts())
	}

	// Add a path to c1.
	state.openPathLogEdit(pathTabRow{})
	state.pathCommands.logEdit.nameEd.Insert("App")
	state.pathCommands.logEdit.pathEd.Insert("/var/log/app.log")
	state.pathCommands.logEdit.scope = []string{"c1"}
	state.savePathLog()
	entry := remoteLogPath{Name: "App", Path: "/var/log/app.log"}
	if host := hostByCatalog(state, "c1"); host == nil || !slices.Contains(host.RemoteLogPaths, entry) {
		t.Fatalf("log path not written to c1: %+v", host)
	}

	// Empty scope keeps one global path, not a copy on every host.
	state.openPathLogEdit(pathTabRow{})
	state.pathCommands.logEdit.nameEd.Insert("Global")
	state.pathCommands.logEdit.pathEd.Insert("/var/log/global.log")
	state.pathCommands.logEdit.scope = nil
	state.savePathLog()
	globalEntry := remoteLogPath{Name: "Global", Path: "/var/log/global.log"}
	if !slices.Contains(state.globalLogPaths, globalEntry) {
		t.Fatalf("global log path not stored once: %v", state.globalLogPaths)
	}
	for _, id := range []string{"c1", "c2"} {
		if host := hostByCatalog(state, id); host != nil && slices.Contains(host.RemoteLogPaths, globalEntry) {
			t.Fatalf("global log path was copied to %s: %+v", id, host.RemoteLogPaths)
		}
	}

	// A server still sitting in the combobox at save time counts as chosen.
	state.openPathLogEdit(pathTabRow{})
	state.pathCommands.logEdit.nameEd.Insert("Pending")
	state.pathCommands.logEdit.pathEd.Insert("/var/log/pending.log")
	state.pathCommands.logEdit.scope = nil
	state.pathCommands.logEdit.addChoice = "c1"
	state.savePathLog()
	pending := remoteLogPath{Name: "Pending", Path: "/var/log/pending.log"}
	if host := hostByCatalog(state, "c1"); host == nil || !slices.Contains(host.RemoteLogPaths, pending) {
		t.Fatalf("pending server choice was not saved: %+v", host)
	}

	// The row it paints must show that server, not an empty (global) scope.
	scoped := false
	for _, row := range state.pathLogRows(nil) {
		if row.path == "/var/log/app.log" && slices.Contains(row.scope, "c1") {
			scoped = true
		}
	}
	if !scoped {
		t.Fatal("a saved per-host log path lost its server in the table row")
	}

	// Move it from c1 to c2.
	state.openPathLogEdit(pathTabRow{name: "App", path: "/var/log/app.log", scope: []string{"c1"}})
	state.pathCommands.logEdit.scope = []string{"c2"}
	state.savePathLog()
	if host := hostByCatalog(state, "c1"); host != nil && slices.Contains(host.RemoteLogPaths, entry) {
		t.Fatalf("old host kept the moved log path: %+v", host.RemoteLogPaths)
	}
	if host := hostByCatalog(state, "c2"); host == nil || !slices.Contains(host.RemoteLogPaths, entry) {
		t.Fatalf("new host did not get the log path: %+v", host)
	}

	// Delete it from every host.
	state.deletePathLogs([]pathTabRow{{name: "App", path: "/var/log/app.log"}})
	for _, id := range []string{"c1", "c2"} {
		if host := hostByCatalog(state, id); host != nil && slices.Contains(host.RemoteLogPaths, entry) {
			t.Fatalf("log path survived delete on %s: %+v", id, host.RemoteLogPaths)
		}
	}
}

// A failed move to a full server leaves the old path where it was: the edit is
// one commit across the old and new hosts, not a removal followed by an add.
func TestPathCommandsLogEditKeepsTheOldPathWhenTheTargetIsFull(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	state.pathCommands.tab = pathTabLogPaths
	base := len(state.hosts)
	state.hosts = append(state.hosts,
		Host{Label: "s1", CatalogID: "c1"},
		Host{Label: "s2", CatalogID: "c2"},
	)
	old := remoteLogPath{Name: "Boot", Path: "/var/log/boot.log"}
	state.hosts[base].RemoteLogPaths = []remoteLogPath{old}
	full := make([]remoteLogPath, maxRemoteLogPaths)
	for index := range full {
		full[index] = remoteLogPath{Name: fmt.Sprintf("f%d", index), Path: fmt.Sprintf("/var/log/f%d.log", index)}
	}
	state.hosts[base+1].RemoteLogPaths = full

	state.openPathLogEdit(pathTabRow{name: old.Name, path: old.Path, scope: []string{"c1"}})
	state.pathCommands.logEdit.scope = []string{"c2"}
	state.savePathLog()

	if state.modal != modalPathLogEdit || state.pathCommands.logEdit.error != state.messages.Tools.PathLogsLimit {
		t.Fatalf("save = modal %d error %q", state.modal, state.pathCommands.logEdit.error)
	}
	if host := hostByCatalog(state, "c1"); host == nil || !slices.Contains(host.RemoteLogPaths, old) {
		t.Fatalf("the failed edit removed the old path: %+v", host)
	}
	if host := hostByCatalog(state, "c2"); host == nil || len(host.RemoteLogPaths) != maxRemoteLogPaths {
		t.Fatalf("the full target changed: %+v", host)
	}
}

// The scope filter lists servers, not a row's joined label, and keeps every row
// that carries a chosen server however many servers it also names.
func TestPathCommandScopeFilterByServer(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	state.hosts = append(state.hosts,
		Host{Label: "s1", CatalogID: "c1"},
		Host{Label: "s2", CatalogID: "c2"},
	)
	addTestSnippets(state,
		snippet{Name: "multi", Command: "echo multi", Scope: []string{"c1", "c2"}},
		snippet{Name: "one", Command: "echo one", Scope: []string{"c1"}},
	)
	state.openPathCommandFilter(2)
	values := state.pathCommands.filterVals
	if !slices.Contains(values, "s1") || !slices.Contains(values, "s2") {
		t.Fatalf("scope filter did not list the servers: %v", values)
	}
	for _, value := range values {
		if strings.Contains(value, ",") {
			t.Fatalf("scope filter listed a joined label: %v", values)
		}
	}

	// Choosing s1 keeps both rows: the multi-server one carries it too.
	state.pathCommands.scopeFilter = map[string]bool{"s1": true}
	state.rebuildPathCommandOrder()
	if got := len(state.pathCommands.rows.order); got != 2 {
		t.Fatalf("filtering by s1 kept %d rows, want 2", got)
	}
	// Choosing s2 leaves only the multi-server row.
	state.pathCommands.scopeFilter = map[string]bool{"s2": true}
	state.rebuildPathCommandOrder()
	if got := len(state.pathCommands.rows.order); got != 1 {
		t.Fatalf("filtering by s2 kept %d rows, want 1", got)
	}
}

// A group typed into the field is saved with the snippet.
func TestPathCommandGroupTypedSaves(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	addTestSnippets(state, snippet{Name: "alpha", Command: "echo a"})
	state.openPathCommandEdit(0)
	edit := &state.pathCommands.edit
	edit.groupEd = text.Editor{}
	edit.groupEd.Insert("Ops/Sub")
	state.savePathCommandEdit()
	if got := state.snippets.list[0].Group; got != "Ops/Sub" {
		t.Fatalf("group = %q, want Ops/Sub", got)
	}
}

// The group field offers every group: a command's nested group brings its parent,
// and a group made on its own (with no command) is offered too.
func TestPathCommandGroupChoicesIncludeParentsAndEmpty(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	addTestSnippets(state, snippet{Name: "alpha", Command: "echo a", Group: "Ops/Prod"})
	state.snippets.customGroups = append(state.snippets.customGroups, "Spare")
	got := state.pathCommandGroupChoices()
	for _, want := range []string{"Ops", "Ops/Prod", "Spare"} {
		if !slices.Contains(got, want) {
			t.Fatalf("group choices %v missing %q", got, want)
		}
	}
}
