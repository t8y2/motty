package workbench

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"motty/internal/knownhosts"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	sshknownhosts "golang.org/x/crypto/ssh/knownhosts"
)

func TestKnownHostsWorkspacePaintsEntriesAndInteractiveHits(t *testing.T) {
	options := freshOptions(t)
	entries := writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)

	if state.activeSection != sectionKnownHosts || len(state.knownHosts.rows) != len(entries) {
		t.Fatalf("section=%d rows=%d", state.activeSection, len(state.knownHosts.rows))
	}
	canvas, texts := paintedTexts(state)
	for _, id := range []gfx.ID{
		hitKnownHostsSearch, hitKnownHostsRefresh, hitKnownHostsDelete, hitKnownHostsRetrust,
		hitKnownHostsSelectAll, hitKnownHostRowList.At(0), hitKnownHostCheckList.At(0),
	} {
		if _, ok := hitByID(canvas, id); !ok {
			t.Errorf("missing hit %d", id)
		}
	}
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Role != gfx.RoleCheckbox || hit.Checked || hit.Mixed {
		t.Fatalf("initial select-all checkbox hit=%+v", hit)
	}
	if hit, _ := hitByID(canvas, hitKnownHosts); !hit.Selected {
		t.Fatal("Known Hosts navigation item is not selected")
	}
	if hit, _ := hitByID(canvas, hitKnownHostsDelete); !hit.Disabled {
		t.Fatal("Delete is enabled without a selection")
	}
	if hit, _ := hitByID(canvas, hitKnownHostRowList.At(0)); hit.Label != knownHostRowLabel(state.knownHosts.rows[0].cells) {
		t.Fatalf("row names only part of itself: %q", hit.Label)
	}

	if _, ok := hitByLabel(canvas, "Vertical scrollbar"); ok {
		t.Fatal("the known-hosts table added an in-page scrollbar")
	}
	for _, text := range []string{
		"@revoked", "|1|", ssh.KeyAlgoED25519, entries[0].Fingerprint[:20], "primary server", "compromised",
	} {
		if !contains(texts, text) {
			t.Errorf("workspace did not paint %q", text)
		}
	}

	for _, heading := range []string{
		state.messages.KnownHostsColumnLine, state.messages.KnownHostsColumnHosts, state.messages.KnownHostsColumnFlags,
		state.messages.KnownHostsColumnType, state.messages.KnownHostsColumnFingerprint, state.messages.KnownHostsColumnComment,
	} {
		if !slices.Contains(texts, heading) {
			t.Errorf("column heading %q was cut", heading)
		}
	}

	state.Click(hitKnownHostRowList.At(0))
	state.Click(hitKnownHostCheckList.At(1))
	if state.knownHosts.selected != 2 {
		t.Fatalf("selected=%d, want 2", state.knownHosts.selected)
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostCheckList.At(0)); !hit.Checked || hit.Role != gfx.RoleCheckbox {
		t.Fatalf("first checkbox hit=%+v", hit)
	}
	if hit, _ := hitByID(canvas, hitKnownHostsRetrust); hit.Disabled {
		t.Fatal("Re-trust stayed disabled with selected entries")
	}
}

func TestKnownHostsSearchAndKeyboardSelection(t *testing.T) {
	options := freshOptions(t)
	writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)

	editor := state.EditorFor(hitKnownHostsSearch)
	if editor == nil {
		t.Fatal("Known Hosts search has no text editor")
	}
	app.TextEvent{Kind: app.TextInsert, Text: "compromised"}.Apply(editor)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	if len(state.knownHosts.visible) != 1 {
		t.Fatalf("visible=%v", state.knownHosts.visible)
	}
	index := state.knownHosts.visible[0]
	result := state.Key(gfx.KeyEvent{Target: hitKnownHostRowList.At(index), Key: gfx.KeySpace})
	if !result.Handled || !state.knownHosts.rows[index].selected {
		t.Fatalf("space result=%+v selected=%v", result, state.knownHosts.rows[index].selected)
	}
	result = state.Key(gfx.KeyEvent{Target: hitKnownHostsSearch, Key: gfx.KeyEscape})
	if !result.Handled || state.knownHosts.search.RuneCount() != 0 || len(state.knownHosts.visible) != len(state.knownHosts.rows) {
		t.Fatalf("escape result=%+v search=%q visible=%d", result, state.knownHosts.search.String(), len(state.knownHosts.visible))
	}
}

func TestKnownHostsDeleteRequiresConfirmationAndRefreshes(t *testing.T) {
	options := freshOptions(t)
	writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)

	result := state.Key(gfx.KeyEvent{Target: hitKnownHostRowList.At(0), Key: gfx.KeySpace})
	if !result.Handled {
		t.Fatal("keyboard did not select the row")
	}
	result = state.Key(gfx.KeyEvent{Target: hitKnownHostRowList.At(0), Key: gfx.KeyDelete})
	if !result.Handled || state.knownHosts.action != knownHostsActionDelete {
		t.Fatalf("delete result=%+v action=%d", result, state.knownHosts.action)
	}
	if entries, err := knownhosts.New(options.KnownHostsPath).List(); err != nil || len(entries) != 3 {
		t.Fatalf("file changed before confirmation: entries=%d err=%v", len(entries), err)
	}

	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitKnownHostsDialogConfirm); !ok || !contains(texts, state.messages.KnownHostsDeleteTitle) {
		t.Fatal("delete confirmation is not headless-visible")
	}
	result = state.Key(gfx.KeyEvent{Target: hitKnownHostsDialogConfirm, Key: gfx.KeyEnter})
	if !result.Handled || state.knownHosts.action != knownHostsActionNone || len(state.knownHosts.rows) != 2 {
		t.Fatalf("confirm result=%+v action=%d rows=%d", result, state.knownHosts.action, len(state.knownHosts.rows))
	}
	if entries, err := knownhosts.New(options.KnownHostsPath).List(); err != nil || len(entries) != 2 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
}

func TestKnownHostsRetrustOnlyRemovesOldKeys(t *testing.T) {
	options := freshOptions(t)
	writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)
	state.Click(hitKnownHostRowList.At(1))
	state.Click(hitKnownHostsRetrust)

	if state.knownHosts.action != knownHostsActionRetrust || !strings.Contains(state.knownHosts.dialogDescription, "No replacement key will be trusted") {
		t.Fatalf("action=%d description=%q", state.knownHosts.action, state.knownHosts.dialogDescription)
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.KnownHostsVerifyWarning) {
		t.Fatal("re-trust confirmation does not show the verification warning")
	}
	state.Click(hitKnownHostsDialogConfirm)
	if len(state.sessions) != 0 || !strings.Contains(state.knownHosts.status, "next connection will verify") ||
		!strings.Contains(state.knownHosts.status, "no new key was trusted") {
		t.Fatalf("sessions=%d status=%q", len(state.sessions), state.knownHosts.status)
	}
	if entries, err := knownhosts.New(options.KnownHostsPath).List(); err != nil || len(entries) != 2 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
}

func TestKnownHostsDeleteErrorStaysInConfirmation(t *testing.T) {
	options := freshOptions(t)
	writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)
	state.Click(hitKnownHostRowList.At(0))
	state.Click(hitKnownHostsDelete)

	if err := os.Remove(options.KnownHostsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(options.KnownHostsPath, 0o700); err != nil {
		t.Fatal(err)
	}
	state.Click(hitKnownHostsDialogConfirm)
	if state.knownHosts.action != knownHostsActionDelete || state.knownHosts.dialogError == "" {
		t.Fatalf("action=%d error=%q", state.knownHosts.action, state.knownHosts.dialogError)
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.knownHosts.dialogError) {
		t.Fatal("delete error is not painted in the confirmation")
	}
	state.Click(hitKnownHostsDialogCancel)
	if state.knownHosts.action != knownHostsActionNone {
		t.Fatal("cancel did not close the failed confirmation")
	}
}

func TestKnownHostsPaginationKeepsEveryEntryReachable(t *testing.T) {
	options := freshOptions(t)
	key := workbenchKnownHostKey(t)
	var data strings.Builder
	for index := range defaultKnownHostsPageSize + 2 {
		data.WriteString(sshknownhosts.Line([]string{fmt.Sprintf("host-%02d.example.com", index)}, key))
		data.WriteByte('\n')
	}
	if err := os.WriteFile(options.KnownHostsPath, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	state.Click(hitKnownHosts)
	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitKnownHostsNext); !ok {
		t.Fatal("first page has no Next hit")
	}
	if _, ok := hitByID(canvas, hitKnownHostRowList.At(defaultKnownHostsPageSize)); ok {
		t.Fatal("second-page row was painted on the first page")
	}
	if contains(texts, fmt.Sprintf("host-%02d.example.com", defaultKnownHostsPageSize)) {
		t.Fatal("second-page host text was painted on the first page")
	}

	if !contains(texts, state.knownHosts.pageText) {
		t.Fatalf("pagination text %q was not painted", state.knownHosts.pageText)
	}

	state.knownHosts.list.Select(2)
	state.Click(hitKnownHostsNext)
	if got := state.knownHosts.list.Selected(); got != -1 {
		t.Fatalf("paging did not clear list selection: got %d, want -1", got)
	}
	canvas, texts = paintedTexts(state)
	if !contains(texts, fmt.Sprintf("host-%02d.example.com", defaultKnownHostsPageSize)) {
		t.Fatal("last entry is not reachable on the second page")
	}
	if _, ok := hitByID(canvas, hitKnownHostRowList.At(defaultKnownHostsPageSize)); !ok {
		t.Fatal("second page first row has no hit")
	}
	if _, ok := hitByID(canvas, hitKnownHostsPrevious); !ok {
		t.Fatal("second page has no Previous hit")
	}

	state.knownHosts.list.Select(0)
	state.setKnownHostsPageSize(30)
	if got := state.knownHosts.list.Selected(); got != -1 {
		t.Fatalf("changing page size did not clear list selection: got %d, want -1", got)
	}
	canvas, texts = paintedTexts(state)
	if _, ok := hitByID(canvas, hitKnownHostsNext); ok {
		t.Fatal("pagination should be hidden when page size covers all rows")
	}
	if !contains(texts, fmt.Sprintf("host-%02d.example.com", defaultKnownHostsPageSize+1)) {
		t.Fatal("last entry is not visible after increasing page size to 30")
	}

	state.knownHosts.list.Select(3)
	state.refreshKnownHosts(true)
	if got := state.knownHosts.list.Selected(); got != -1 {
		t.Fatalf("refresh did not clear list selection: got %d, want -1", got)
	}
	state.knownHosts.list.Select(1)
	if editor := state.EditorFor(hitKnownHostsSearch); editor != nil {
		app.TextEvent{Kind: app.TextInsert, Text: "host-00"}.Apply(editor)
		state.syncKnownHostsVisible()
		if got := state.knownHosts.list.Selected(); got != -1 {
			t.Fatalf("filtering did not clear list selection: got %d, want -1", got)
		}
	}
}

func TestKnownHostsSelectAllTriStateAndKeyboard(t *testing.T) {
	options := freshOptions(t)
	writeKnownHostsFixture(t, options.KnownHostsPath)
	state := newTestState(t, options)
	state.Click(hitKnownHosts)

	// Select all on the current page.
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != 3 {
		t.Fatalf("selected=%d, want 3", state.knownHosts.selected)
	}
	canvas, _ := paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); !hit.Checked || hit.Mixed {
		t.Fatalf("select-all after full check = %+v, want Checked=true Mixed=false", hit)
	}
	if hit, _ := hitByID(canvas, hitKnownHostsDelete); hit.Disabled {
		t.Fatal("Delete remained disabled after select-all")
	}

	// Uncheck one row -> indeterminate (Mixed) state.
	state.Click(hitKnownHostCheckList.At(1))
	if state.knownHosts.selected != 2 {
		t.Fatalf("selected=%d, want 2", state.knownHosts.selected)
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Checked || !hit.Mixed {
		t.Fatalf("select-all when partially selected = %+v, want Checked=false Mixed=true", hit)
	}

	// Clicking select-all while mixed completes selection of the current page.
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != 3 {
		t.Fatalf("selected=%d, want 3 after clicking mixed select-all", state.knownHosts.selected)
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); !hit.Checked || hit.Mixed {
		t.Fatalf("select-all after completing mixed = %+v, want Checked=true Mixed=false", hit)
	}

	// Clicking select-all when fully checked clears the current page.
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != 0 {
		t.Fatalf("selected=%d, want 0 after unchecking all", state.knownHosts.selected)
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Checked || hit.Mixed {
		t.Fatalf("select-all after clearing = %+v, want Checked=false Mixed=false", hit)
	}

	// Keyboard Space and Enter toggle select-all when focused.
	if result := state.Key(gfx.KeyEvent{Target: hitKnownHostsSelectAll, Key: gfx.KeySpace}); !result.Handled || state.knownHosts.selected != 3 {
		t.Fatalf("space on select-all result=%+v selected=%d, want 3", result, state.knownHosts.selected)
	}
	if result := state.Key(gfx.KeyEvent{Target: hitKnownHostsSelectAll, Key: gfx.KeyEnter}); !result.Handled || state.knownHosts.selected != 0 {
		t.Fatalf("enter on select-all result=%+v selected=%d, want 0", result, state.knownHosts.selected)
	}
}

func TestKnownHostsSelectAllPaginationAndFilterScope(t *testing.T) {
	options := freshOptions(t)
	key := workbenchKnownHostKey(t)
	var data strings.Builder
	totalEntries := defaultKnownHostsPageSize + 3
	for index := range totalEntries {
		data.WriteString(sshknownhosts.Line([]string{fmt.Sprintf("host-%02d.example.com", index)}, key))
		data.WriteByte('\n')
	}
	if err := os.WriteFile(options.KnownHostsPath, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	state.Click(hitKnownHosts)

	// Select all on page 1: only the first page is selected.
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != defaultKnownHostsPageSize {
		t.Fatalf("page 1 selected=%d, want %d", state.knownHosts.selected, defaultKnownHostsPageSize)
	}
	for index := range totalEntries {
		want := index < defaultKnownHostsPageSize
		if state.knownHosts.rows[index].selected != want {
			t.Fatalf("row %d selected=%v, want %v", index, state.knownHosts.rows[index].selected, want)
		}
	}

	// Move to page 2: header reflects page 2 (unchecked) while page 1 selections remain.
	state.Click(hitKnownHostsNext)
	canvas, _ := paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Checked || hit.Mixed {
		t.Fatalf("page 2 initial select-all = %+v, want Checked=false Mixed=false", hit)
	}
	if state.knownHosts.selected != defaultKnownHostsPageSize {
		t.Fatalf("global selected after paging=%d, want %d", state.knownHosts.selected, defaultKnownHostsPageSize)
	}

	// Check one row on page 2 -> mixed state on page 2.
	state.Click(hitKnownHostCheckList.At(defaultKnownHostsPageSize))
	if state.knownHosts.selected != defaultKnownHostsPageSize+1 {
		t.Fatalf("selected=%d, want %d", state.knownHosts.selected, defaultKnownHostsPageSize+1)
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Checked || !hit.Mixed {
		t.Fatalf("page 2 mixed select-all = %+v, want Checked=false Mixed=true", hit)
	}

	// Select all on page 2, then uncheck all on page 2: page 1 remains selected.
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != totalEntries {
		t.Fatalf("selected=%d, want %d", state.knownHosts.selected, totalEntries)
	}
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != defaultKnownHostsPageSize {
		t.Fatalf("selected after clearing page 2=%d, want %d", state.knownHosts.selected, defaultKnownHostsPageSize)
	}
	for index := range defaultKnownHostsPageSize {
		if !state.knownHosts.rows[index].selected {
			t.Fatalf("page 1 row %d lost selection after clearing page 2", index)
		}
	}

	// Filter to a subset matching only page 2 entries (host-15..host-17) and select all.
	editor := state.EditorFor(hitKnownHostsSearch)
	if editor == nil {
		t.Fatal("Known Hosts search has no text editor")
	}
	app.TextEvent{Kind: app.TextInsert, Text: "host-1"}.Apply(editor)
	state.syncKnownHostsVisible()
	// Matches: host-10..host-14 (already selected on page 1) + host-15..host-17 (unselected).
	if len(state.knownHosts.visible) != 8 {
		t.Fatalf("filtered visible=%d, want 8", len(state.knownHosts.visible))
	}
	canvas, _ = paintedTexts(state)
	if hit, _ := hitByID(canvas, hitKnownHostsSelectAll); hit.Checked || !hit.Mixed {
		t.Fatalf("filtered select-all = %+v, want Checked=false Mixed=true", hit)
	}
	state.Click(hitKnownHostsSelectAll)
	if state.knownHosts.selected != totalEntries {
		t.Fatalf("selected after filtered select-all=%d, want %d", state.knownHosts.selected, totalEntries)
	}
}

func writeKnownHostsFixture(t testing.TB, path string) []knownhosts.Entry {
	t.Helper()
	key := workbenchKnownHostKey(t)
	encoded := base64.StdEncoding.EncodeToString(key.Marshal())
	hashed := sshknownhosts.HashHostname("hidden.example.com")
	data := strings.Join([]string{
		sshknownhosts.Line([]string{"plain.example.com"}, key) + " primary server",
		"@revoked old.example.com " + key.Type() + " " + encoded + " compromised",
		hashed + " " + key.Type() + " " + encoded + " private endpoint",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := knownhosts.New(path).List()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func workbenchKnownHostKey(t testing.TB) ssh.PublicKey {
	t.Helper()
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{41}, ed25519.SeedSize))
	key, err := ssh.NewPublicKey(private.Public())
	if err != nil {
		t.Fatal(err)
	}
	return key
}
