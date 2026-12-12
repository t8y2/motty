package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// hostsPanelFixture is a window on a terminal with two saved hosts in a group
// and one outside it, and the session manager open.
func hostsPanelFixture(t *testing.T) *State {
	t.Helper()
	state, _ := panelState(t, nil)
	state.hosts = []Host{
		{ID: 1, CatalogID: "a", Label: "alpha", Address: "alpha.invalid", Port: 22, User: "ops", Protocol: protocolSSH, Group: "prod"},
		{ID: 2, CatalogID: "b", Label: "beta", Address: "beta.invalid", Port: 22, User: "ops", Protocol: protocolSSH, Group: "prod"},
		{ID: 3, CatalogID: "c", Label: "gamma", Address: "gamma.invalid", Port: 22, User: "ops", Protocol: protocolSSH},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.refreshHostGroups()
	state.visible = nil
	state.Click(hitHostsPanel)
	state.Paint(&gfx.Canvas{}, panelWide)
	return state
}

func hostsPanelRowOf(state *State, label string) (int, bool) {
	for index, entry := range state.hostsPanel.rows {
		if entry.Kind == hostTreeHost && state.hosts[entry.HostIndex].Label == label {
			return index, true
		}
	}
	return 0, false
}

// The panel takes its room from the terminals and gives it back when closed, and
// a window too narrow to share does not show it at all.
func TestHostsPanelSharesTheContentAreaWithTheTerminals(t *testing.T) {
	state, _ := panelState(t, nil)
	closed := state.baseWorkspacePixelBounds(panelWide)
	state.Click(hitHostsPanel)
	open := state.baseWorkspacePixelBounds(panelWide)
	if !state.hostsPanel.open || open.X <= closed.X || open.Width >= closed.Width {
		t.Fatalf("open panel left the terminals %+v, was %+v", open, closed)
	}
	if got, want := open.X-closed.X, state.windowDockPlan(panelWide).at[sidePanelHosts].Divider.Right()-closed.X; got != want {
		t.Errorf("the terminals start %v in, the panel and its divider take %v", got, want)
	}
	if open.X+open.Width != closed.X+closed.Width {
		t.Errorf("the panel moved the terminals' far edge: %+v vs %+v", open, closed)
	}
	narrow := gfx.Size{Width: hostsPanelMinFrame - 1, Height: 900}
	if state.windowDockPlan(narrow).docked(sidePanelHosts) {
		t.Error("a window too narrow to share still shows the panel")
	}
	state.Click(hitHostsPanel)
	if again := state.baseWorkspacePixelBounds(panelWide); again != closed {
		t.Errorf("closing left the terminals %+v, want %+v", again, closed)
	}
}

// A double click on a host row opens that host in a tab of its own; a single
// click only selects it.
func TestHostsPanelConnectsAHostOnDoubleClick(t *testing.T) {
	state := hostsPanelFixture(t)
	row, ok := hostsPanelRowOf(state, "beta")
	if !ok {
		t.Fatalf("beta is not listed: %+v", state.hostsPanel.rows)
	}
	target := state.hostsPanel.tree.RowID(row)
	before := len(state.sessions)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: target, Viewport: panelWide})
	if len(state.sessions) != before {
		t.Fatal("a single click connected")
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: target, Viewport: panelWide})
	if len(state.sessions) != before+1 || state.sessions[len(state.sessions)-1].HostID != 2 {
		t.Fatalf("a double click on beta left %d sessions, want %d for host 2", len(state.sessions), before+1)
	}
}

// A triple click on a host row in the session manager opens that host once:
// the panel stays beside the new tab, so the third press lands on the same
// row, and it only selects it there instead of connecting again (#1921).
func TestHostsPanelTripleClickConnectsOnce(t *testing.T) {
	state := hostsPanelFixture(t)
	row, ok := hostsPanelRowOf(state, "beta")
	if !ok {
		t.Fatalf("beta is not listed: %+v", state.hostsPanel.rows)
	}
	target := state.hostsPanel.tree.RowID(row)
	before := len(state.sessions)
	for clicks := 1; clicks <= 3; clicks++ {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Target: target, Viewport: panelWide})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Target: target, Viewport: panelWide})
		state.Paint(&gfx.Canvas{}, panelWide)
	}
	if !state.hostsPanel.open {
		t.Fatal("connecting closed the panel")
	}
	if got := len(state.sessions); got != before+1 {
		t.Fatalf("a triple click on beta left %d sessions, want %d", got, before+1)
	}
	if session := state.sessions[len(state.sessions)-1]; session.HostID != 2 {
		t.Fatalf("the new session is for host %d, want 2", session.HostID)
	}
	if state.hostsPanel.selected != 2 {
		t.Fatalf("the third press left host %d selected, want 2", state.hostsPanel.selected)
	}
}

func TestHostsPanelKeyboardSelectionDoesNotChangeTheSession(t *testing.T) {
	state := hostsPanelFixture(t)
	panel := &state.hostsPanel
	active := state.activeSessionID
	sessionCount := len(state.sessions)
	index, ok := hostsPanelRowOf(state, "beta")
	if !ok {
		t.Fatal("beta is missing from the sidebar")
	}
	target := panel.tree.RowID(index)
	for _, modifier := range []gfx.Modifiers{gfx.ModifierControl, gfx.ModifierMeta} {
		if result := state.Key(gfx.KeyEvent{Target: target, Text: "a", Modifiers: modifier}); !result.Handled {
			t.Fatal("select all did not handle the keyboard shortcut")
		}
		selected := slices.Clone(panel.batch.ids)
		slices.Sort(selected)
		if !slices.Equal(selected, []uint32{1, 2, 3}) {
			t.Fatalf("select all chose %v", selected)
		}
		if result := state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape}); !result.Handled || len(panel.batch.ids) != 0 {
			t.Fatal("Escape did not clear the sidebar selection")
		}
	}
	if state.activeSessionID != active || len(state.sessions) != sessionCount || state.modal != modalNone {
		t.Fatal("selecting changed the active connection")
	}
}

func TestHostsPanelGroupSelectionIncludesCollapsedDescendantsAndRespectsNewFilters(t *testing.T) {
	state := hostsPanelFixture(t)
	state.toggleHostGroup(state.hostGroupIndex("prod"))
	state.rebuildHostsPanelRows()
	if _, visible := hostsPanelRowOf(state, "beta"); visible {
		t.Fatal("test requires a collapsed group")
	}
	state.selectHostsPanelGroup("prod")
	state.rebuildHostsPanelRows()
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{1, 2}) {
		t.Fatalf("group action selected %v", got)
	}
	state.hostsPanel.search.SetText("alpha")
	state.rebuildHostsPanelRows()
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{1}) {
		t.Fatalf("filter left hidden targets selected: %v", got)
	}
}

func TestHostsPanelGroupSelectionRespectsActiveSearchAndProtocolFilters(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hosts = []Host{
		{ID: 1, CatalogID: "a", Label: "alpha", Address: "alpha.invalid", Port: 22, User: "ops", Protocol: protocolSSH, Group: "prod"},
		{ID: 2, CatalogID: "b", Label: "beta", Address: "beta.invalid", Port: 3389, User: "ops", Protocol: protocolRDP, Group: "prod"},
		{ID: 3, CatalogID: "c", Label: "db-ssh", Address: "db-ssh.invalid", Port: 22, User: "ops", Protocol: protocolSSH, Group: "prod/db"},
		{ID: 4, CatalogID: "d", Label: "db-rdp", Address: "db-rdp.invalid", Port: 3389, User: "ops", Protocol: protocolRDP, Group: "prod/db"},
		{ID: 5, CatalogID: "e", Label: "gamma", Address: "gamma.invalid", Port: 22, User: "ops", Protocol: protocolSSH},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostGroups = append(state.hostGroups, hostGroup{Name: "empty", Explicit: true, Expanded: true})
	state.refreshHostGroups()

	// Pre-existing protocol filter with a collapsed subgroup: selects matching SSH descendants
	// (subgroups first in panel tree order) and excludes filtered-out RDP hosts.
	state.hostsPanel.kind = connectionSSH
	state.rebuildHostsPanelRows()
	if idx := state.hostGroupIndex("prod/db"); idx >= 0 {
		state.toggleHostsPanelGroup(idx)
		state.rebuildHostsPanelRows()
	}
	if _, visible := hostsPanelRowOf(state, "db-ssh"); visible {
		t.Fatal("expected prod/db subgroup to be collapsed under active protocol filter")
	}
	state.selectHostsPanelGroup("prod")
	state.rebuildHostsPanelRows()
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{3, 1}) {
		t.Fatalf("group selection under SSH filter chose %v, want [3 1]", got)
	}

	// Pre-existing text search: selects only matching hosts in the group and excludes non-matching hosts.
	state.hostsPanel.kind = connectionAll
	state.hostsPanel.search.SetText("alpha")
	state.rebuildHostsPanelRows()
	state.selectHostsPanelGroup("prod")
	state.rebuildHostsPanelRows()
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{1}) {
		t.Fatalf("group selection under text search chose %v, want [1]", got)
	}

	// Group selection on a collapsed group followed by a protocol filter change
	// prunes non-matching protocols while preserving matching collapsed descendants.
	state.hostsPanel.search.SetText("")
	state.hostsPanel.kind = connectionAll
	state.rebuildHostsPanelRows()
	state.toggleHostGroup(state.hostGroupIndex("prod"))
	state.toggleHostGroup(state.hostGroupIndex("prod/db"))
	state.rebuildHostsPanelRows()
	state.selectHostsPanelGroup("prod")
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{3, 4, 1, 2}) {
		t.Fatalf("unfiltered collapsed group selection chose %v, want [3 4 1 2]", got)
	}
	state.hostsPanel.kind = connectionSSH
	state.rebuildHostsPanelRows()
	if got := state.hostsPanel.batch.ids; !slices.Equal(got, []uint32{3, 1}) {
		t.Fatalf("switching to SSH filter on collapsed group kept %v, want [3 1]", got)
	}

	// Explicit group with zero matching hosts disables SelectDescendants and clears batch selection.
	if state.hostsPanelGroupHasMatches("empty") {
		t.Fatal("empty explicit group unexpectedly reported matching hosts")
	}
	state.openHostGroupActions("empty", gfx.Point{X: 40, Y: 40})
	state.groupActions.fromPanel = true
	canvas, _ := paintAt(state, panelWide)
	item, ok := menuHit(canvas, state, hitGroupSelectDescendants)
	if !ok || !item.Disabled {
		t.Fatalf("SelectDescendants on empty group: ok=%v disabled=%v, want present and disabled", ok, item.Disabled)
	}
	state.selectHostsPanelGroup("empty")
	if len(state.hostsPanel.batch.ids) != 0 || state.hostsPanel.batch.includesHidden {
		t.Fatalf("selecting empty group left batch=%+v, want empty", state.hostsPanel.batch)
	}
}

func TestHostsPanelBatchActionsUseOnlyTheSidebarSelection(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostSelections = []uint32{3}
	state.hostsPanel.batch.ids = []uint32{1, 2}
	state.chooseHostsPanelAction(hitHostsPanelConnect)
	if state.modal != modalWorkspaceDraft || !state.workspaceDraft.selected["a"] ||
		!state.workspaceDraft.selected["b"] || state.workspaceDraft.selected["c"] {
		t.Fatalf("workspace took the wrong selection: %v", state.workspaceDraft.selected)
	}
	state.closeModal()
	state.hostsPanel.batch.ids = []uint32{2, 3}
	state.chooseHostsPanelAction(hitHostMenuDelete)
	if state.modal != modalDeleteHost || !state.hostsPanel.batchDelete || !slices.Equal(state.hostActionIDs, []uint32{2, 3}) {
		t.Fatalf("delete confirmation has modal %v, targets %v", state.modal, state.hostActionIDs)
	}
	canvas, _ := paintAt(state, panelWide)
	if !canvasHasText(canvas, "beta") || !canvasHasText(canvas, "gamma") {
		t.Fatal("delete confirmation did not render the captured host names")
	}
}

func TestHostsPanelBatchEditChangesOnlyCheckedFieldsAndSkipsIncompatibleHosts(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hosts[1].Protocol = protocolRDP
	state.hosts[1].finish()
	state.openHostsPanelBatchEdit([]uint32{1, 2})
	canvas, _ := paintAt(state, panelWide)
	if _, ok := hitByID(canvas, hitFormFieldCheck.At(batchLoginCommand)); !ok {
		t.Fatal("missing the checkbox for the login command")
	}
	state.Click(hitFormFieldCheck.At(batchLoginCommand))
	if !state.form.selectedFields[batchLoginCommand] {
		t.Fatal("clicking the field checkbox did not select it")
	}
	form := &state.form
	form.set(batchUser, "do-not-use")
	form.set(batchLoginCommand, "status")
	if problem := state.applyHostsPanelBatchEdit([]uint32{1, 2}, form); problem != "" {
		t.Fatal(problem)
	}
	first, _ := state.hostByID(1)
	second, _ := state.hostByID(2)
	if first.LoginCommand != "status" || first.User != "ops" || second.LoginCommand != "" || second.User != "ops" {
		t.Fatalf("unexpected edit: first command=%q user=%q, second command=%q user=%q",
			first.LoginCommand, first.User, second.LoginCommand, second.User)
	}
	if !strings.Contains(state.status, "beta") {
		t.Fatalf("failure feedback did not name beta: %s", state.status)
	}
}

// The batch dialog is the one host form's choice for several hosts: a saved
// password and a key are picked from what is saved, not typed by name, and the
// tags offer the inventory. Its key row must not borrow the trust checkbox's
// label.
func TestHostsPanelBatchEditChoosesSavedPasswordsKeysAndTags(t *testing.T) {
	state := hostsPanelFixture(t)
	entry := addCredential(t, state, "Internal", "pw")
	state.identities = []identityRecord{{ID: 1, Path: "/keys/deploy", Name: "deploy", Fingerprint: "SHA256:deploy"}}
	state.modal, state.activeSection = modalNone, sectionHosts

	state.openHostsPanelBatchEdit([]uint32{1, 2})
	canvas, _ := paintAt(state, panelWide)
	for _, label := range []string{state.messages.Credentials.FieldSource, state.messages.FieldIdentity, state.messages.FieldTagsPlaceholder} {
		if !canvasHasText(canvas, label) {
			t.Fatalf("the batch dialog does not offer %q", label)
		}
	}
	if canvasHasText(canvas, state.messages.HostKeyTitle) {
		t.Fatal("the key row is labelled as the trust checkbox")
	}

	form := &state.form
	form.selectedFields[batchCredential] = true
	form.batch.credential = entry.ID
	if problem := state.applyHostsPanelBatchEdit([]uint32{1, 2}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{1, 2} {
		if host, _ := state.hostByID(id); host.Credential != entry.ID {
			t.Fatalf("host %d kept password source %q, want %q", id, host.Credential, entry.ID)
		}
	}

	state.openHostsPanelBatchEdit([]uint32{1, 2})
	form = &state.form
	form.selectedFields[batchKey] = true
	form.batch.identity = "SHA256:deploy"
	if problem := state.applyHostsPanelBatchEdit([]uint32{1, 2}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{1, 2} {
		if host, _ := state.hostByID(id); host.Auth != authPrivateKey || host.Identity != "SHA256:deploy" {
			t.Fatalf("host %d authentication = %d %q", id, host.Auth, host.Identity)
		}
	}

	state.openHostsPanelBatchEdit([]uint32{1, 2})
	form = &state.form
	form.selectedFields[batchTags] = true
	form.batch.tags.SetValues([]string{"production"})
	if problem := state.applyHostsPanelBatchEdit([]uint32{1, 2}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{1, 2} {
		if host, _ := state.hostByID(id); host.Tags != "production" {
			t.Fatalf("host %d tags = %q", id, host.Tags)
		}
	}

	// A list typed into the query but not confirmed with Enter is still saved.
	state.openHostsPanelBatchEdit([]uint32{1, 2})
	form = &state.form
	form.selectedFields[batchTags] = true
	form.batch.tags.Query.Insert("staging, canary")
	if problem := state.applyHostsPanelBatchEdit([]uint32{1, 2}, form); problem != "" {
		t.Fatal(problem)
	}
	for _, id := range []uint32{1, 2} {
		if host, _ := state.hostByID(id); host.Tags != "staging, canary" {
			t.Fatalf("host %d tags = %q", id, host.Tags)
		}
	}
}

func TestTheHostsPageEditsEveryCheckedHostTogether(t *testing.T) {
	state := hostsPanelFixture(t)
	state.activeSection = sectionHosts
	state.hostsPanel.open = false
	state.modal = modalNone
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	state.Click(hitHostCheckList.At(int(state.hosts[1].ID)))
	canvas, _ := paintAt(state, panelWide)
	hit, ok := hitByID(canvas, hitEditHost)
	if !ok || hit.Disabled {
		t.Fatalf("Edit with two hosts checked = %+v found=%v", hit, ok)
	}
	state.Click(hitEditHost)
	if state.modal != modalForm || !state.form.batchEdit || state.form.title != state.messages.HostsPanel.EditSelected {
		t.Fatalf("Edit opened modal %v (batch %v), want the batch dialog", state.modal, state.form.batchEdit)
	}
}

func TestHostsPanelBatchCopyAndMoveUseTheCapturedHosts(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostsPanel.batch.ids = []uint32{1, 2}
	state.chooseHostsPanelAction(hitHostMenuCopyTo)
	applied, err := state.applyHostGroup("Copies")
	if !state.hostGroupMenu || !applied || err != nil {
		t.Fatalf("copy failed: %v", state.status)
	}
	var copied int
	for _, host := range state.hosts {
		if host.Group == "Copies" {
			copied++
		}
	}
	if copied != 2 || len(state.hosts) != 5 {
		t.Fatalf("copied %d into the destination, total %d", copied, len(state.hosts))
	}
	state.moveHostsPanelBatch([]uint32{1, 2}, "Moved")
	for id, want := range map[uint32]string{1: "Moved", 2: "Moved", 3: ""} {
		if host, ok := state.hostByID(id); !ok || host.Group != want {
			t.Fatalf("host %d group=%q, want %q", id, host.Group, want)
		}
	}
}

func TestHostsPanelBatchMoveReportsSaveFailureAndKeepsHostsInPlace(t *testing.T) {
	state := hostsPanelFixture(t)
	state.saveBlocked = true

	state.moveHostsPanelBatch([]uint32{1, 2}, "Moved")

	for _, id := range []uint32{1, 2} {
		host, ok := state.hostByID(id)
		if !ok || host.Group != "prod" {
			t.Fatalf("host %d group=%q, want prod after failed save", id, host.Group)
		}
	}
	wantResult := fmt.Sprintf(state.messages.HostsPanel.BatchResultFmt, 0, 2)
	if !strings.Contains(state.status, wantResult) ||
		!strings.Contains(state.status, "configuration was written by a newer build") {
		t.Fatalf("failed move was not reported: %q", state.status)
	}
}

func TestHostsPanelBatchOpenMakesOneTabPerHost(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostsPanel.batch.ids = []uint32{1, 2}
	before := len(state.sessions)
	state.chooseHostsPanelAction(hitHostsPanelOpenTabs)
	if len(state.sessions) != before+2 {
		t.Fatalf("opened %d sessions, want 2", len(state.sessions)-before)
	}
	for i, id := range []uint32{1, 2} {
		if state.sessions[before+i].HostID != id {
			t.Fatalf("opened another host in tab %d: %+v", i, state.sessions[before+i].HostID)
		}
	}
}

// The panel filters by its own search box: what the hosts page's search says
// does not narrow it, and the panel's search does not narrow the page.
func TestHostsPanelSearchIsItsOwn(t *testing.T) {
	state := hostsPanelFixture(t)
	if _, ok := hostsPanelRowOf(state, "gamma"); !ok {
		t.Fatal("gamma is not listed before any search")
	}
	state.search.Insert("alpha")
	state.Paint(&gfx.Canvas{}, panelWide)
	if _, ok := hostsPanelRowOf(state, "gamma"); !ok {
		t.Error("the hosts page's search narrowed the panel")
	}
	state.search = text.Editor{}
	state.hostsPanel.search.SetText("gam")
	state.hostsPanel.stale = true
	state.Paint(&gfx.Canvas{}, panelWide)
	if _, ok := hostsPanelRowOf(state, "gamma"); !ok {
		t.Error("the panel's search lost the host it matches")
	}
	if _, ok := hostsPanelRowOf(state, "alpha"); ok {
		t.Error("the panel's search kept a host it does not match")
	}
	if len(state.visible) != len(state.hosts) {
		t.Errorf("the panel's search narrowed the hosts page: %d of %d", len(state.visible), len(state.hosts))
	}
}

// The panel's choice of open or closed and its width survive a restart.
func TestHostsPanelStateIsSaved(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostsPanel.width = 300
	saved := state.snapshot()
	if !saved.HostsPanelOpen || saved.HostsPanelWidth != 300 {
		t.Fatalf("saved %v at %v, want open at 300", saved.HostsPanelOpen, saved.HostsPanelWidth)
	}
}

// The mode switch grows each host row to a second line that spells the
// connection, and takes it back, so a row reads as the session it opens.
func TestHostsPanelDetailedModeRevealsTheConnection(t *testing.T) {
	state := hostsPanelFixture(t)
	row, ok := hostsPanelRowOf(state, "alpha")
	if !ok {
		t.Fatalf("alpha is not listed: %+v", state.hostsPanel.rows)
	}
	if got := state.hostsPanelNode(row).Height; got != hostsPanelHostRow {
		t.Fatalf("a compact host row is %v high, want %v", got, hostsPanelHostRow)
	}
	state.Click(hitHostsPanelDetailed)
	if !state.hostsPanel.detailed {
		t.Fatal("the mode switch did not turn the details on")
	}
	state.Paint(&gfx.Canvas{}, panelWide)
	if got := state.hostsPanelNode(row).Height; got != hostsPanelHostRowDetailed {
		t.Fatalf("a detailed host row is %v high, want %v", got, hostsPanelHostRowDetailed)
	}
	if label := state.hostsPanelLabel(row); !strings.Contains(label, "ops@alpha.invalid:22") {
		t.Fatalf("the row reads %q, want it to carry the connection", label)
	}
	if line := state.hostsPanelDetailLine(state.hosts[0]); line != "SSH ops@alpha.invalid:22" {
		t.Fatalf("the connection line is %q", line)
	}
	state.Click(hitHostsPanelDetailed)
	state.Paint(&gfx.Canvas{}, panelWide)
	if got := state.hostsPanelNode(row).Height; got != hostsPanelHostRow {
		t.Fatalf("switching back left the row %v high, want %v", got, hostsPanelHostRow)
	}
}

// The two modes share one geometry: the name keeps its place a padding below
// the row's top, and the connection fills the line under it, so the pair is
// centered in the row with the same padding below as above.
func TestHostsPanelRowsKeepOneGeometryInBothModes(t *testing.T) {
	state := hostsPanelFixture(t)
	row, ok := hostsPanelRowOf(state, "alpha")
	if !ok {
		t.Fatalf("alpha is not listed: %+v", state.hostsPanel.rows)
	}
	measure := func(mode string) (rowRect, nameRect, detailRect gfx.Rect, hasDetail bool) {
		t.Helper()
		canvas, _ := paintAt(state, panelWide)
		for _, hit := range canvas.Hits() {
			if hit.ID == state.hostsPanel.tree.RowID(row) {
				rowRect = hit.Bounds
			}
		}
		if rowRect.Height == 0 {
			t.Fatalf("%s mode: host alpha has no row", mode)
		}
		for _, text := range canvas.Texts() {
			switch text.Value {
			case "alpha":
				nameRect = text.Bounds
			case "SSH ops@alpha.invalid:22":
				detailRect, hasDetail = text.Bounds, true
			}
		}
		if nameRect.Height == 0 {
			t.Fatalf("%s mode: alpha's name is not painted", mode)
		}
		return rowRect, nameRect, detailRect, hasDetail
	}

	compact, name, _, hasDetail := measure("compact")
	if hasDetail {
		t.Fatal("the compact list painted a connection line")
	}
	if compact.Height != hostsPanelHostRow || name.Height != hostsPanelNameLine {
		t.Fatalf("compact row %v with a %v name, want %v and %v", compact.Height, name.Height, hostsPanelHostRow, hostsPanelNameLine)
	}
	if top, bottom := name.Y-compact.Y, compact.Y+compact.Height-(name.Y+name.Height); top != hostsPanelRowPad || bottom != hostsPanelRowPad {
		t.Fatalf("compact name is padded %v above and %v below, want %v and %v", top, bottom, hostsPanelRowPad, hostsPanelRowPad)
	}
	offset := name.Y - compact.Y

	state.Click(hitHostsPanelDetailed)
	detailed, name, detail, hasDetail := measure("detailed")
	if !hasDetail {
		t.Fatal("the detailed mode painted no connection line")
	}
	if detailed.Height != hostsPanelHostRowDetailed || detail.Height != hostsPanelDetailLine {
		t.Fatalf("detailed row %v with a %v connection, want %v and %v", detailed.Height, detail.Height, hostsPanelHostRowDetailed, hostsPanelDetailLine)
	}
	if detail.Y != name.Y+hostsPanelNameLine {
		t.Fatalf("the connection starts at %v, want %v under the name", detail.Y, name.Y+hostsPanelNameLine)
	}
	top, bottom := name.Y-detailed.Y, detailed.Y+detailed.Height-(detail.Y+detail.Height)
	if top != hostsPanelRowPad || bottom != hostsPanelRowPad {
		t.Fatalf("the two lines are padded %v above and %v below, want %v and %v", top, bottom, hostsPanelRowPad, hostsPanelRowPad)
	}
	if name.Y-detailed.Y != offset {
		t.Fatalf("the name sits %v into the row when detailed, %v when compact", name.Y-detailed.Y, offset)
	}
}

// The mode is this window's preference: it is written with the panel's layout
// and read back on the next start.
func TestHostsPanelDetailedModeSurvivesRestart(t *testing.T) {
	state := hostsPanelFixture(t)
	state.Click(hitHostsPanelDetailed)
	saved := state.snapshot()
	if !saved.HostsPanelDetailed {
		t.Fatal("the details mode was not saved")
	}
	restored, _ := panelState(t, nil)
	restored.restore(saved)
	if !restored.hostsPanel.detailed {
		t.Fatal("the details mode was not restored")
	}
}

// The connection line is a second copy of the account and the address, so it
// answers to the privacy switch: what is masked elsewhere is masked here, and
// the row read aloud leaves it out rather than spelling it.
func TestHostsPanelDetailedModeMasksPrivacyFields(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostsPanel.detailed = true
	state.hostPrivacy.enabled = true
	state.hostPrivacy.maskName = false
	host := state.hosts[0]
	line := func() string { return state.hostsPanelDetailLine(host) }
	state.hostPrivacy.maskUser, state.hostPrivacy.maskAddress = true, true
	if got := line(); strings.Contains(got, "ops") || strings.Contains(got, "alpha.invalid") {
		t.Fatalf("both fields hidden still showed %q", got)
	}
	state.hostPrivacy.maskUser, state.hostPrivacy.maskAddress = false, true
	if got := line(); strings.Contains(got, "alpha.invalid") || !strings.Contains(got, "ops@") {
		t.Fatalf("the hidden address showed as %q", got)
	}
	state.hostPrivacy.maskUser, state.hostPrivacy.maskAddress = true, false
	if got := line(); strings.Contains(got, "ops") || !strings.Contains(got, "alpha.invalid:22") {
		t.Fatalf("the hidden account showed as %q", got)
	}
	state.hostPrivacy.maskUser, state.hostPrivacy.maskAddress = false, false
	state.hostPrivacy.maskName = true
	row, ok := hostsPanelRowOf(state, "alpha")
	if !ok {
		t.Fatal("alpha is not listed")
	}
	if label := state.hostsPanelLabel(row); strings.Contains(label, "alpha.invalid") || strings.Contains(label, "ops") {
		t.Fatalf("the row reads %q with the name hidden", label)
	}
}

func TestHostsPanelDetailedModeMasksWSLFields(t *testing.T) {
	state := hostsPanelFixture(t)
	state.hostsPanel.detailed = true
	state.hostPrivacy.enabled = true
	state.hostPrivacy.maskName = false
	state.hosts[0].Protocol = protocolWSL
	state.hosts[0].User = "private-user"
	state.hosts[0].Address = "private-distro"
	row, ok := hostsPanelRowOf(state, "alpha")
	if !ok {
		t.Fatal("alpha is not listed")
	}
	for _, test := range []struct {
		name                 string
		hideUser, hideDistro bool
	}{
		{"neither", false, false},
		{"user", true, false},
		{"distro", false, true},
		{"both", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state.hostPrivacy.maskUser = test.hideUser
			state.hostPrivacy.maskAddress = test.hideDistro
			for _, text := range []string{
				state.hostsPanelDetailLine(state.hosts[0]),
				state.hostsPanelLabel(row),
			} {
				if strings.Contains(text, "private-user") == test.hideUser ||
					strings.Contains(text, "private-distro") == test.hideDistro {
					t.Fatalf("privacy user=%v distro=%v: %q", test.hideUser, test.hideDistro, text)
				}
			}
		})
	}
	state.hosts[0].User = ""
	state.hosts[0].Address = ""
	state.hostPrivacy.maskUser = true
	state.hostPrivacy.maskAddress = true
	if text := state.hostsPanelDetailLine(state.hosts[0]); strings.Contains(text, "@") ||
		(state.messages.WSL.DefaultDistribution != "" && strings.Contains(text, state.messages.WSL.DefaultDistribution)) {
		t.Fatalf("default distribution or absent user leaked in %q", text)
	}
}

// The panel offers expand-all and collapse-all beside its search box. Each acts
// on every group through the state the hosts page shares, and offers itself only
// while it would change something: a search holds the groups open on its own.
func TestHostsPanelExpandsAndCollapsesEveryGroup(t *testing.T) {
	state := hostsPanelFixture(t)
	offered := func(id gfx.ID) (found, disabled bool) {
		canvas, _ := paintedTexts(state)
		hit, found := hitByID(canvas, id)
		return found, hit.Disabled
	}
	state.setHostGroupsExpanded(true)
	if found, disabled := offered(hitHostsPanelExpand); !found || !disabled {
		t.Errorf("with every group open expand all: found=%v disabled=%v, want found and disabled", found, disabled)
	}
	if found, disabled := offered(hitHostsPanelCollapse); !found || disabled {
		t.Errorf("with every group open collapse all: found=%v disabled=%v, want enabled", found, disabled)
	}
	open := len(state.hostsPanel.rows)
	state.setHostGroupsExpanded(false)
	state.Paint(&gfx.Canvas{}, panelWide)
	if len(state.hostsPanel.rows) >= open {
		t.Errorf("collapsing left %d rows, was %d", len(state.hostsPanel.rows), open)
	}
	if found, disabled := offered(hitHostsPanelExpand); !found || disabled {
		t.Errorf("with every group closed expand all: found=%v disabled=%v, want enabled", found, disabled)
	}
	if _, disabled := offered(hitHostsPanelCollapse); !disabled {
		t.Error("with every group closed collapse all is still offered")
	}
	state.setHostGroupsExpanded(true)
	state.hostsPanel.search.SetText("alp")
	state.hostsPanel.stale = true
	if _, disabled := offered(hitHostsPanelCollapse); !disabled {
		t.Error("collapse all is offered while a search holds the groups open")
	}
}

// The panel's search box offers a clear button when text is present.
func TestHostsPanelSearchClearButton(t *testing.T) {
	state := hostsPanelFixture(t)
	clear := func() (gfx.Hit, bool) {
		canvas, _ := paintedTexts(state)
		return hitByLabelAny(canvas, state.messages.SearchClear)
	}
	if _, ok := clear(); ok {
		t.Fatal("clear button visible on empty search")
	}

	state.hostsPanel.search.SetText("gam")
	state.hostsPanel.stale = true
	state.Paint(&gfx.Canvas{}, panelWide)
	button, ok := clear()
	if !ok {
		t.Fatal("clear button missing when search has text")
	}

	clickInEventPass(t, state, panelWide, button.ID)
	if state.hostsPanel.search.Text() != "" {
		t.Fatalf("clear button left text: %q", state.hostsPanel.search.Text())
	}
	if _, ok := hostsPanelRowOf(state, "alpha"); !ok {
		t.Error("clearing panel search did not restore alpha")
	}
	if _, ok := hostsPanelRowOf(state, "gamma"); !ok {
		t.Error("clearing panel search did not keep gamma")
	}

	if _, ok := clear(); ok {
		t.Fatal("clear button still present after clearing")
	}
}

func TestHostsPanelConnectTwiceDoesNotLimitTabs(t *testing.T) {
	state := hostsPanelFixture(t)
	initial := len(state.sessions)
	host := state.hosts[0]
	// First connect from session manager opens a session.
	state.connectHostsPanelHost(host)
	if len(state.sessions) != initial+1 {
		t.Fatalf("first connect: sessions=%d, want %d", len(state.sessions), initial+1)
	}
	firstID := state.activeSessionID

	// Second connect from session manager: user double clicks the same host again
	state.connectHostsPanelHost(host)
	if len(state.sessions) != initial+2 {
		t.Fatalf("second connect: sessions=%d, want %d (tabs must not be limited)", len(state.sessions), initial+2)
	}
	if state.activeSessionID == firstID {
		t.Fatalf("second connect: active session=%d, want new session", state.activeSessionID)
	}
}

func TestHostsPanelConnectReusesWhenEnabled(t *testing.T) {
	state := hostsPanelFixture(t)
	state.startupReuse = true
	initial := len(state.sessions)
	host := state.hosts[0]
	state.connectHostsPanelHost(host)
	if len(state.sessions) != initial+1 {
		t.Fatalf("first connect: sessions=%d, want %d", len(state.sessions), initial+1)
	}
	firstID := state.activeSessionID

	// Second connect reuses the existing session when startupReuse is enabled.
	state.connectHostsPanelHost(host)
	if len(state.sessions) != initial+1 {
		t.Fatalf("second connect: sessions=%d, want %d (must reuse)", len(state.sessions), initial+1)
	}
	if state.activeSessionID != firstID {
		t.Fatalf("second connect: active session=%d, want %d", state.activeSessionID, firstID)
	}
}

func TestNormalizeHostGroupPathKeepsNormalPathsWithoutAllocating(t *testing.T) {
	for path, want := range map[string]string{
		"":                  "",
		"prod":              "prod",
		" prod ":            "prod",
		"prod/db":           "prod/db",
		"prod / db":         "prod/db",
		"/prod//db/":        "prod/db",
		"prod/db/replica-1": "prod/db/replica-1",
	} {
		if got := normalizeHostGroupPath(path); got != want {
			t.Errorf("normalizeHostGroupPath(%q) = %q, want %q", path, got, want)
		}
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = normalizeHostGroupPath("prod/db/replica-1") }); allocs != 0 {
		t.Fatalf("normalizing an already normal nested path allocated %v times", allocs)
	}
}
