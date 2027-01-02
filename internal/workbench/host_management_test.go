package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestHostListKeepsTagsWhenShowingStatus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Tags = "LiteLLM, Nginx, OpenBao"
	state.hosts[1].Notes = "deployment notes"
	state.syncVisible()
	for _, hideStatus := range []bool{true, false} {
		state.hostFields.hideStatus = hideStatus
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 2000, Height: 900})
		var labels []string
		for _, text := range canvas.Texts() {
			labels = append(labels, text.Value)
		}
		for _, want := range []string{"SSH", "LiteLLM", "Nginx", "OpenBao", "deployment notes"} {
			if !slices.Contains(labels, want) {
				t.Fatalf("hideStatus=%v: missing %q in %q", hideStatus, want, labels)
			}
		}
		if slices.Contains(labels, state.messages.HostStateIdle) == hideStatus {
			t.Fatalf("hideStatus=%v: unexpected connection status visibility", hideStatus)
		}
	}
}

func TestHostListMasksNotesInPlaceUnderPrivacyMode(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.hosts[1].Notes = "deployment notes"
	state.syncVisible()
	state.hostPrivacy = hostPrivacyState{enabled: true, maskName: true, maskAddress: true, maskUser: true, maskNotes: true}
	var canvas gfx.Canvas
	size := gfx.Size{Width: 2000, Height: 900}
	labels := func() []string {
		canvas.Reset()
		state.Paint(&canvas, size)
		canvas.RunAfterPaint()
		var texts []string
		for _, text := range canvas.Texts() {
			texts = append(texts, text.Value)
		}
		return texts
	}
	texts := labels()
	for _, want := range []string{state.messages.Tools.HostFieldName, state.messages.Tools.HostFieldNotes} {
		if !slices.Contains(texts, want) {
			t.Fatalf("missing column header %q in %q", want, texts)
		}
	}
	if slices.Contains(texts, state.messages.Tools.FilesColumnName) {
		t.Fatalf("host list reused the file column header: %q", texts)
	}
	if slices.Contains(texts, "deployment notes") {
		t.Fatalf("privacy mode left notes readable: %q", texts)
	}
	state.hostPrivacy.maskNotes = false
	if texts = labels(); !slices.Contains(texts, "deployment notes") {
		t.Fatalf("unmasked notes stayed hidden: %q", texts)
	}
}

func TestHostListKeepsNotesInNarrowWindow(t *testing.T) {
	var c hostListColumns
	c.layout(880, 110, hostListFields{}, true)
	if c.widths[hostColNotes] == 0 || c.widths[hostColName] < 110+170+hostColumnGap-0.01 {
		t.Fatalf("narrow row lost notes or crowded another column: %+v", c.widths)
	}
}

func TestHostColumnNameHeaderStaysAlignedWithNestedGroups(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	headerX := func() float32 {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 900})
		for _, item := range canvas.Texts() {
			if item.Value == state.messages.Tools.HostFieldName {
				return item.Bounds.X
			}
		}
		t.Fatalf("missing %q column header", state.messages.Tools.HostFieldName)
		return 0
	}
	baseX := headerX()
	state.hosts[0].Group = "a/b/c"
	state.hostDataChanged()
	nestedX := headerX()
	if nestedX != baseX {
		t.Fatalf("name column header shifted from x=%v to x=%v after nesting host (delta=%v)", baseX, nestedX, nestedX-baseX)
	}
	if i := state.hostGroupIndex("a"); i >= 0 {
		state.hostGroups[i].Expanded = false
		state.syncVisible()
		if collapsedX := headerX(); collapsedX != baseX {
			t.Fatalf("name column header shifted from x=%v to x=%v after collapsing group", baseX, collapsedX)
		}
	}
}

func TestHostColumnDragWhileCompressed(t *testing.T) {
	preferred := hostColumnWidths{0, 300, 68, 190, 198, 124, 110}
	c := hostListColumns{chosen: preferred}
	c.layout(880, 110, hostListFields{}, true)
	before := c.widths
	c.resize(4, 10, false)
	c.layout(880, 110, hostListFields{}, true)
	if delta := c.widths[hostColTags] - before[hostColTags]; delta < 9.99 || delta > 10.01 {
		t.Fatalf("drag moved tags by %v instead of 10", delta)
	}
	c.layout(2000, 110, hostListFields{}, true)
	for _, k := range []int{hostColAddress, hostColProtocol, hostColStatus} {
		if c.widths[k] != preferred[k] || c.chosen[k] != preferred[k] {
			t.Fatalf("drag changed untouched field %d: %v -> %v", k, preferred, c.chosen)
		}
	}
}

func TestHostColumnFitMovesOnlySelectedDivider(t *testing.T) {
	for _, tc := range []struct {
		divider int
		delta   float32
	}{{0, -500}, {4, 40}, {4, -40}} {
		c := hostListColumns{chosen: hostColumnWidths{0, 300, 68, 190, 198, 124, 110}}
		c.layout(2000, 110, hostListFields{}, true)
		before, saved := c.widths, c.chosen
		c.resize(tc.divider, tc.delta, true)
		c.layout(2000, 110, hostListFields{}, true)
		var shift float32
		for i, k := range c.visible[:c.count] {
			shift += c.widths[k] - before[k]
			if i == tc.divider {
				if shift != tc.delta {
					t.Fatalf("divider %d moved %v, want %v", k, shift, tc.delta)
				}
			} else if shift != 0 || c.chosen[k] != saved[k] {
				t.Fatalf("fitting %d changed divider or preference %d: widths %v, saved %v", tc.divider, k, c.widths, c.chosen)
			}
		}
	}
}

func TestHostColumnDragFitAndRestore(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Tags = "LiteLLM, Nginx, OpenBao, PostgreSQL, Redis"
	state.hosts[0].Notes = "deployment notes"
	state.syncVisible()
	var canvas gfx.Canvas
	size := gfx.Size{Width: 2000, Height: 900}
	paint := func() { canvas.Reset(); state.Paint(&canvas, size); canvas.RunAfterPaint() }
	paint()
	c := &state.hostList.columns
	initial := c.widths
	id := c.handlers.Parts().At(4)
	hit, ok := hitByID(&canvas, id)
	if !ok || hit.Role != gfx.RoleSeparator {
		t.Fatalf("missing tag divider: %+v", hit)
	}
	x, y := hit.Bounds.X+(hit.Bounds.Width-1)/2, hit.Bounds.Y+5
	// Deliver move and release before repainting, as on a quick drag.
	send := func(kind gfx.PointerEventKind, at float32, clicks int) {
		t.Helper()
		e := gfx.PointerEvent{Kind: kind, Target: id, X: at, Y: y, Viewport: size, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Captured: kind != gfx.PointerDown}
		if !windowPointerRoutes(state, e).Handled {
			t.Fatalf("unhandled event %v", kind)
		}
		if kind != gfx.PointerMove {
			paint()
		}
	}
	send(gfx.PointerDown, x, 1)
	send(gfx.PointerMove, x+30, 1)
	send(gfx.PointerUp, x+30, 1)
	if c.widths[hostColTags] != initial[hostColTags]+30 || c.widths[hostColNotes] != initial[hostColNotes]-30 {
		t.Fatalf("drag %v -> %v", initial, c.widths)
	}
	wantX := x + 30 + hostColumnGap/2
	for _, label := range []string{state.messages.Tools.HostFieldNotes, "deployment notes"} {
		if !slices.ContainsFunc(canvas.Texts(), func(text gfx.Text) bool {
			return text.Value == label && text.Bounds.X == wantX
		}) {
			t.Fatalf("missing %q at notes column x=%v after drag", label, wantX)
		}
	}
	send(gfx.PointerDown, x+30, 2)
	if !slices.ContainsFunc(canvas.Texts(), func(text gfx.Text) bool { return text.Value == "Redis" }) {
		t.Fatalf("double click did not fit tags: %v", c.widths)
	}
	fitted := c.widths
	saved := state.snapshot()
	if saved.HostColumnFits[hostColTags] != fitted[hostColTags] || saved.HostColumnWidths[hostColNotes] != initial[hostColNotes]-30 || saved.HostColumnFits[hostColNotes] != 0 {
		t.Fatalf("unexpected saved widths after fit: manual %v, fitted %v", saved.HostColumnWidths, saved.HostColumnFits)
	}
	if got, want := c.dividers[4].X, x+fitted[hostColTags]-initial[hostColTags]; got < want-0.01 || got > want+0.01 {
		t.Fatalf("tag divider at %v after fit, want %v", got, want)
	}
	state.resetHostColumnWidths()
	paint()
	if c.widths != initial {
		t.Fatalf("reset: %v", c.widths)
	}
	state.restore(saved)
	size.Width = 700
	paint()
	state.hostFields.hideTags = true
	size.Width = 2000
	paint()
	if c.widths[hostColTags] != 0 {
		t.Fatal("hidden tags took space")
	}
	state.hostFields.hideTags = false
	paint()
	if c.widths != fitted {
		t.Fatalf("restored %v, want %v", c.widths, fitted)
	}
}

func TestHostColumnLayoutKeepsLegacyManualWidthsAndDropsFits(t *testing.T) {
	var saved savedState
	const legacy = `{"host_column_widths":[0,360,0,170,0,0],"host_column_fits":[271,110.21484,68,68,285.6504,0]}`
	if err := json.Unmarshal([]byte(legacy), &saved); err != nil {
		t.Fatal(err)
	}
	if want := (hostColumnWidths{hostColAddress: 360, hostColTags: 170}); saved.HostColumnWidths != want {
		t.Fatalf("legacy manual widths = %v, want %v", saved.HostColumnWidths, want)
	}
	if saved.HostColumnFits != (hostColumnFits{}) {
		t.Fatalf("legacy fit was replayed: %v", saved.HostColumnFits)
	}

	const current = `{"host_column_fits":[271,110.21484,68,68,285.6504,0,140]}`
	if err := json.Unmarshal([]byte(current), &saved); err != nil {
		t.Fatal(err)
	}
	if want := (hostColumnFits{271, 110.21484, 68, 68, 285.6504, 0, 140}); saved.HostColumnFits != want {
		t.Fatalf("current fits = %v, want %v", saved.HostColumnFits, want)
	}
	if err := json.Unmarshal([]byte(legacy), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.HostColumnFits != (hostColumnFits{}) {
		t.Fatalf("legacy fit retained the previous value: %v", saved.HostColumnFits)
	}
	if err := json.Unmarshal([]byte(`{"host_column_fits":[271,"wide"]}`), &saved); err == nil {
		t.Fatal("a malformed fit was accepted")
	}
}

func TestHostColumnDragPersistsAfterLegacyLayoutLoad(t *testing.T) {
	options := testOptions(t)
	store, err := configstore.Open(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	legacy := []configstore.Entry{
		{Kind: kindSetting, ID: "host_column_widths", Payload: []byte(`{"d":[0,360,0,170,0,0]}`)},
		{Kind: kindSetting, ID: "host_column_fits", Payload: []byte(`{"d":[271,110,68,68,285,0]}`)},
	}
	if _, err := store.Commit(configstore.Change{Put: legacy}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	columns := &state.hostList.columns
	columns.layout(1750, hostRowLeadWidth(state.Theme()), state.hostFields, false)
	divider := slices.Index(columns.visible[:columns.count], hostColAddress)
	if divider < 0 || divider+1 >= columns.count || columns.widths[hostColAddress] != 360 {
		t.Fatalf("unexpected restored address column: divider %d, widths %v", divider, columns.widths)
	}
	columns.resize(divider, 48, false)
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	restarted := newTestState(t, options)
	widths := restarted.hostList.columns.chosen
	if widths[hostColAddress] != 408 || widths[hostColTags] != 170 {
		t.Fatalf("manual widths after restarting = %v, want address 408 and tags 170", widths)
	}
}

func TestHostColumnSettingsFromNewerLayoutSurviveSave(t *testing.T) {
	options := testOptions(t)
	store, err := configstore.Open(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	future := []configstore.Entry{
		{Kind: kindSetting, ID: "host_column_widths", Payload: []byte(`{"d":[0,360,0,170,0,0,140,120]}`)},
		{Kind: kindSetting, ID: "host_column_fits", Payload: []byte(`{"d":[271,110,68,68,285,0,140,120]}`)},
	}
	if _, err := store.Commit(configstore.Change{Put: future}); err != nil {
		t.Fatal(err)
	}
	columnRecords := func() []configstore.Record {
		t.Helper()
		records, err := store.Records()
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(records, func(record configstore.Record) bool {
			return record.Kind != kindSetting || (record.ID != "host_column_widths" && record.ID != "host_column_fits")
		})
	}
	before := columnRecords()
	if kept, refused := holdableRecords(before); len(kept) != len(future) || refused != 0 {
		t.Fatalf("newer layouts in sync: kept %d, refused %d", len(kept), refused)
	}
	state := newTestState(t, options)
	if columns := state.hostList.columns; columns.chosen != (hostColumnWidths{}) || columns.fitted != (hostColumnWidths{}) {
		t.Fatalf("applied an unsupported layout: manual %v, fitted %v", columns.chosen, columns.fitted)
	}
	state.hostView = hostViewGrid
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	if after := columnRecords(); !reflect.DeepEqual(after, before) {
		t.Fatalf("saving an unrelated preference changed newer layouts: before %+v, after %+v", before, after)
	}
}

func TestHostListTruncatesTagWhenColumnIsNarrow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Tags = "SkyWalking-prod"
	state.hosts[0].Notes = "trace-node"
	state.hosts[1].Tags = "会员中心-prod, ops"
	state.hosts[2].Tags = "ops"
	state.hostList.columns.fitted[hostColTags] = 68
	state.syncVisible()

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.RunAfterPaint()

	if got := state.hostList.columns.widths[hostColTags]; got != 68 {
		t.Fatalf("tags column width = %v, want 68", got)
	}
	var notesX float32
	for _, item := range canvas.Texts() {
		if item.Value == "trace-node" {
			notesX = item.Bounds.X
			break
		}
	}
	if notesX == 0 {
		t.Fatal("missing notes column text for boundary check")
	}

	var asciiTruncated, cjkTruncated, shortWhole bool
	for _, item := range canvas.Texts() {
		if item.Value == "SkyWalking-prod" || item.Value == "会员中心-prod" {
			t.Fatalf("untruncated long tag %q unexpectedly fit in 68px column", item.Value)
		}
		switch {
		case strings.HasPrefix(item.Value, "Sky") && strings.HasSuffix(item.Value, "…"):
			if item.Bounds.Right() > notesX-hostColumnGap+0.5 {
				t.Fatalf("truncated tag %q overflowed gutter: right=%v notesX=%v", item.Value, item.Bounds.Right(), notesX)
			}
			asciiTruncated = true
		case strings.HasPrefix(item.Value, "会员") && strings.HasSuffix(item.Value, "…"):
			cjkTruncated = true
		case item.Value == "ops":
			shortWhole = true
		}
	}
	if !asciiTruncated || !cjkTruncated || !shortWhole {
		t.Fatalf("tag visibility mismatch: asciiTruncated=%v cjkTruncated=%v shortWhole=%v", asciiTruncated, cjkTruncated, shortWhole)
	}

	var shown [maxHostTags]string
	if count := state.fitHostTags(&canvas, Host{Tags: "SkyWalking-prod"}, 4, &shown); count != 0 {
		t.Fatalf("tiny width fitted %d tag(s) %q, want 0", count, shown[:count])
	}
	if count := state.fitHostTags(&canvas, Host{Tags: ""}, 60, &shown); count != 0 {
		t.Fatalf("empty tags fitted %d tag(s), want 0", count)
	}
}

func TestSelectedHostsConnectInOneClickToTemporaryWorkspace(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitHostCheckList.At(int(state.hosts[1].ID)))
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitConnectSelectedHosts); !ok || hit.Disabled {
		t.Fatalf("batch connect control = %+v found=%v", hit, ok)
	}
	state.Click(hitConnectSelectedHosts)
	workspaceID := state.deck.ActiveWorkspace()
	if state.modal != modalNone || state.activeSection != sectionTerminal || workspaceID == 0 ||
		len(state.deck.Panes(workspaceID, nil)) != 2 || len(world.configs) != 2 {
		t.Fatalf("batch connect left modal=%d section=%d workspace=%d panes=%d dials=%d",
			state.modal, state.activeSection, workspaceID, len(state.deck.Panes(workspaceID, nil)), len(world.configs))
	}
	want := DefaultWorkspaceLayout(2)
	if layout, ok := state.temporaryWorkspaceLayouts[workspaceID]; !ok || !layout.Equal(want) {
		t.Fatalf("temporary layout = %+v recorded=%v, want %+v", layout, ok, want)
	}
	if world.configs[0].Host != state.hosts[0].Address || world.configs[1].Host != state.hosts[1].Address {
		t.Fatalf("connected hosts = %q, %q; want catalog order", world.configs[0].Host, world.configs[1].Host)
	}
}

func TestSelectedHostsBeyondPaneLimitCannotOpenWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for index := len(state.hosts); index <= layoutcore.MaxPanes; index++ {
		host := testWorkspaceHost(fmt.Sprintf("extra-%d", index), fmt.Sprintf("extra-%d.example.com", index))
		host.ID = uint32(index + 1)
		state.hosts = append(state.hosts, host)
	}
	for _, host := range state.hosts {
		state.Click(hitHostCheckList.At(int(host.ID)))
	}
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitConnectSelectedHosts); !ok || !hit.Disabled {
		t.Fatalf("over-limit control = %+v found=%v", hit, ok)
	}
	beforeSection, beforeWorkspace := state.activeSection, state.deck.ActiveWorkspace()
	state.Click(hitConnectSelectedHosts)
	if state.activeSection != beforeSection || state.deck.ActiveWorkspace() != beforeWorkspace {
		t.Fatal("over-limit selection opened a workspace")
	}
}

func TestSelectedHostsDoesNotSilentlyDropNonSSHHosts(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := testWorkspaceHost("desktop", "127.0.0.1")
	host.ID = uint32(len(state.hosts) + 1)
	host.Protocol = protocolVNC
	state.hosts = append(state.hosts, host)
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	state.Click(hitHostCheckList.At(int(host.ID)))
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitConnectSelectedHosts); !ok || !hit.Disabled {
		t.Fatalf("mixed selection control = %+v found=%v", hit, ok)
	}
	beforeSection, beforeWorkspace := state.activeSection, state.deck.ActiveWorkspace()
	state.Click(hitConnectSelectedHosts)
	if state.activeSection != beforeSection || state.deck.ActiveWorkspace() != beforeWorkspace {
		t.Fatal("mixed selection opened a partial SSH workspace")
	}
}

func fillNewHost(state *State, label, address, user, password string) {
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	typeInto(state, hitDialogLabel, label)
	typeInto(state, hitDialogAddress, address)
	typeInto(state, hitDialogUser, user)
	typeInto(state, hitDialogPassword, password)
}

func TestNewHostPasswordIsSecureAndSavedInTheVault(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	fillNewHost(state, "Edge", "edge.example.com", "ops", "correct horse")

	canvas, texts := paintedTexts(state)
	secureField := false
	for _, hit := range canvas.Hits() {
		if hit.ID == hitDialogPassword && hit.Role == gfx.RoleTextField {
			secureField = hit.Secure && hit.Value == ""
		}
	}
	if !secureField {
		t.Fatal("password input was not secure or exposed its value")
	}
	if contains(texts, "correct horse") {
		t.Fatal("the host dialog painted the password")
	}

	state.Click(hitDialogSubmit)
	if state.modal != modalNone || len(state.hosts) != 4 {
		t.Fatalf("new host was not saved: modal=%d hosts=%d error=%q", state.modal, len(state.hosts), state.dialogError)
	}
	if value, found, err := state.secrets.vault.Get(hostSecretName(state.hosts[len(state.hosts)-1].CatalogID, hostPasswordPart)); err != nil || !found || value != "correct horse" {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
}

func TestHostConfigurationFailureKeepsTheDialogAndRollsBackItsSecrets(t *testing.T) {
	state := newTestState(t, testOptions(t))
	previousSelection := state.hosts[1].ID
	state.selectedHostID = previousSelection
	fillNewHost(state, "Edge", "edge.example.com", "ops", "correct horse")
	beforeSecrets, err := state.secrets.vault.Names()
	if err != nil {
		t.Fatal(err)
	}

	state.saveBlocked = true

	state.Click(hitDialogSubmit)

	if state.modal != modalNewHost {
		t.Fatalf("the failed add closed its dialog: modal=%d", state.modal)
	}
	if len(state.hosts) != len(sampleHosts) {
		t.Fatalf("the failed add remained in the host list: %d hosts", len(state.hosts))
	}
	if state.selectedHostID != previousSelection {
		t.Fatalf("the failed add changed the selected host: %d, want %d", state.selectedHostID, previousSelection)
	}
	if !strings.HasPrefix(state.dialogError, strings.SplitN(state.messages.HostSaveFailedFmt, "%v", 2)[0]) {
		t.Fatalf("failure was not shown in the dialog: %q", state.dialogError)
	}
	if state.editor.password.String() != "correct horse" {
		t.Fatal("the failed add discarded the password the user still needs to retry")
	}
	afterSecrets, err := state.secrets.vault.Names()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterSecrets, beforeSecrets) {
		t.Fatalf("failed host save left a secret behind: before=%v after=%v", beforeSecrets, afterSecrets)
	}
	if strings.HasPrefix(state.status, state.messages.StatusHostAdded) {
		t.Fatalf("the failed add reported success: %q", state.status)
	}
}

func TestPasswordHostConflictReloadsAfterTheVaultLockIsReleased(t *testing.T) {
	options := testOptions(t)
	first := newTestState(t, options)
	second := newTestState(t, options)

	fillNewHost(first, "Concurrent", "concurrent.example.com", "ops", "")
	first.Click(hitDialogSubmit)
	if first.modal != modalNone {
		t.Fatalf("the first window did not save its host: %q", first.dialogError)
	}

	fillNewHost(second, "Pending", "pending.example.com", "ops", "correct horse")
	beforeSecrets, err := second.secrets.vault.Names()
	if err != nil {
		t.Fatal(err)
	}
	second.Click(hitDialogSubmit)

	if second.modal != modalNewHost {
		t.Fatalf("the conflicted add closed its dialog: modal=%d error=%q", second.modal, second.dialogError)
	}
	if !slices.ContainsFunc(second.hosts, func(host Host) bool {
		return host.Label == "Concurrent" && host.Address == "concurrent.example.com"
	}) {
		t.Fatal("the conflicted window did not reload the host saved by the other window")
	}
	if slices.ContainsFunc(second.hosts, func(host Host) bool {
		return host.Label == "Pending" && host.Address == "pending.example.com"
	}) {
		t.Fatal("the conflicted host remained in the in-memory list")
	}
	if second.editor.password.String() != "correct horse" {
		t.Fatal("the conflicted add discarded its pending password")
	}
	afterSecrets, err := second.secrets.vault.Names()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterSecrets, beforeSecrets) {
		t.Fatalf("the conflicted add left a secret behind: before=%v after=%v", beforeSecrets, afterSecrets)
	}
}

func TestAddedHostSurvivesRestart(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	fillNewHost(state, "Edge", "edge.example.com", "ops", "correct horse")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("the host dialog did not close: %q", state.dialogError)
	}
	state.Close()

	again := newTestState(t, options)
	found := false
	for _, host := range again.hosts {
		if host.Label == "Edge" && host.Address == "edge.example.com" && host.User == "ops" {
			if value, ok, err := again.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart)); err != nil || !ok || value != "correct horse" {
				t.Fatalf("saved password = %q found=%v err=%v", value, ok, err)
			}
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the added host was not present after reopening the configuration")
	}
}

func TestAddedHostSurvivesRestartFromThePreviousInstalledFormat(t *testing.T) {
	options := testOptions(t)
	if err := os.Remove(options.StatePath); err != nil {
		t.Fatal(err)
	}
	entries, local, _, err := splitState(savedState{Hosts: sampleHosts}, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(options.StatePath, configFormat-1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
	closeErr := store.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}

	state := newTestState(t, options)
	fillNewHost(state, "Installed", "installed.example.com", "ops", "")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("the host dialog did not close: %q", state.dialogError)
	}
	state.Close()

	again := newTestState(t, options)
	if !slices.ContainsFunc(again.hosts, func(host Host) bool {
		return host.Label == "Installed" && host.Address == "installed.example.com" && host.User == "ops"
	}) {
		t.Fatal("the host added after opening the previous installed format was not present after restart")
	}
}

func TestHostPasswordIsKeptUnderTheHostForEveryProtocol(t *testing.T) {
	tests := []struct {
		name     string
		protocol hostProtocol
		user     string
	}{
		{name: "SSH", protocol: protocolSSH, user: "ops"},
		{name: "VNC", protocol: protocolVNC},
		{name: "RDP", protocol: protocolRDP, user: "CORP\\alice"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.editor.setProtocol(test.protocol)
			state.editor.label.Insert(test.name)
			state.editor.address.Insert("host.example.com")
			state.editor.user.Insert(test.user)
			state.editor.password.Insert("secret")
			state.Click(hitDialogSubmit)

			if state.modal != modalNone {
				t.Fatalf("submit error = %q", state.dialogError)
			}
			name := hostSecretName(state.hosts[len(state.hosts)-1].CatalogID, hostPasswordPart)
			if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "secret" {
				t.Fatalf("%s = %q found=%v err=%v", name, value, found, err)
			}
		})
	}
}

func TestNewSSHHostDefaultsToRootWhenUsernameSettingIsBlank(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.defaultSSHUsername = ""
	state.openHostDialog()
	if got, want := state.hostSSHUserHint(), fmt.Sprintf(state.messages.FieldUserDefaultFmt, defaultSSHHostUser); got != want {
		t.Fatalf("hint with blank default = %q, want %q", got, want)
	}
	state.editor.label.Insert("Rooted")
	state.editor.address.Insert("rooted.example.com")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("submit error = %q", state.dialogError)
	}
	if host := state.hosts[len(state.hosts)-1]; host.User != defaultSSHHostUser {
		t.Fatalf("new SSH host user = %q, want %q", host.User, defaultSSHHostUser)
	}

	configured := newTestState(t, testOptions(t))
	configured.defaultSSHUsername = "ops"
	configured.openHostDialog()
	if got, want := configured.hostSSHUserHint(), fmt.Sprintf(configured.messages.FieldUserDefaultFmt, "ops"); got != want {
		t.Fatalf("hint with configured default = %q, want %q", got, want)
	}
	configured.editor.label.Insert("Configured")
	configured.editor.address.Insert("configured.example.com")
	configured.Click(hitDialogSubmit)
	if configured.modal != modalNone {
		t.Fatalf("submit error = %q", configured.dialogError)
	}
	if host := configured.hosts[len(configured.hosts)-1]; host.User != "ops" {
		t.Fatalf("new SSH host user with configured default = %q, want \"ops\"", host.User)
	}
}

func TestSerialHostDoesNotOfferAPassword(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolSerial)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogPassword); ok {
		t.Fatal("serial host painted a password field")
	}
}

func TestSwitchingToSSHWithAdvancedOpenDoesNotPaintStaleBoxes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolSSH)
	state.editor.terminal = terminalMosh
	state.editor.advancedOpen = true
	size := gfx.Size{Width: 900, Height: 1200}
	paintAt(state, size)

	// The split connection-type sidebar switches the mosh session back to SSH in
	// one click while Advanced is open.
	driver := modalEventDriverSize(t, state, int(size.Width), int(size.Height))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionSSH)))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.terminal != terminalSSH {
		t.Fatalf("terminal = %v, want terminalSSH", state.editor.terminal)
	}
	canvas, texts := paintAt(state, size)
	if _, ok := hitByID(canvas, hitDialogForwardX11); !ok || !contains(texts, state.messages.Tools.AdvancedSession) {
		t.Fatal("the SSH advanced rows were not painted after changing type")
	}
}

func TestEditHostKeepsOrReplacesItsSavedPassword(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if err := state.secrets.vault.Set(prodPasswordName, "source secret"); err != nil {
		t.Fatal(err)
	}
	clickHostAction(state, hitEditHost)
	state.Click(hitDialogSubmit)
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "source secret" {
		t.Fatalf("blank edit changed password = %q found=%v err=%v", value, found, err)
	}

	clickHostAction(state, hitEditHost)
	state.editor.password = text.Editor{}
	typeInto(state, hitDialogPassword, "replacement")
	state.Click(hitDialogSubmit)
	if value, found, err := state.secrets.vault.Get(prodPasswordName); err != nil || !found || value != "replacement" {
		t.Fatalf("edited password = %q found=%v err=%v", value, found, err)
	}
}

func TestHostPasswordFitsEveryHostDialogInAShortWindow(t *testing.T) {
	tests := []struct {
		name     string
		protocol hostProtocol
		last     []gfx.ID
	}{
		{name: "SSH", protocol: protocolSSH, last: []gfx.ID{hitDialogAdvanced}},
		{name: "VNC", protocol: protocolVNC, last: []gfx.ID{hitDialogClipboard}},
		{name: "RDP", protocol: protocolRDP, last: []gfx.ID{hitDialogReconnectOnResize, hitDialogEffectWindowDrag, hitDialogEffectCursorShadow}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.editor.setProtocol(test.protocol)
			canvas, _ := paintAt(state, gfx.Size{Width: 900, Height: 600})
			initial := canvas
			state.editor.form.scrollTo(100000)
			canvas, _ = paintAt(state, gfx.Size{Width: 900, Height: 600})
			submit, ok := hitByLabel(canvas, state.messages.AddHost)
			if !ok {
				t.Fatal("submit button was not painted")
			}
			viewport := state.editor.form.viewport
			if viewport.Height <= 0 {
				t.Fatal("host form viewport was not laid out")
			}
			bottom := viewport.Y + viewport.Height
			for _, id := range test.last {
				control, ok := hitByID(canvas, id)
				if !ok {
					t.Fatalf("last control %d was not painted", id)
				}
				if end := control.Bounds.Y + control.Bounds.Height; end > bottom {
					t.Fatalf("last control %d ends at %.0f below the scrolled viewport ending at %.0f", id, end, bottom)
				}
			}
			password := false
			for _, hit := range initial.Hits() {
				if hit.ID == hitDialogPassword && hit.Role == gfx.RoleTextField {
					password = hit.Secure && hit.Bounds.Y+hit.Bounds.Height <= submit.Bounds.Y
				}
			}
			if !password {
				t.Fatal("secure password input was absent or reached the footer")
			}
		})
	}
}

func TestHostPasswordSaveErrorsKeepTheDialogOpen(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		if err := state.secrets.vault.LegacyForTests("a master password"); err != nil {
			t.Fatal(err)
		}
		state.secrets.declined = true
		state.secrets.vault.DropKeyForTests()
		fillNewHost(state, "Edge", "edge.example.com", "ops", "secret")
		state.Click(hitDialogSubmit)
		want := fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.messages.VaultNeedsConversion)
		if state.modal != modalNewHost || state.dialogError != want || len(state.hosts) != 3 {
			t.Fatalf("locked submit: modal=%d error=%q hosts=%d", state.modal, state.dialogError, len(state.hosts))
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		_, options := newWorld(t)
		options.Keystore = &memKeys{unavailable: true}
		state := newTestState(t, options)
		fillNewHost(state, "Edge", "edge.example.com", "ops", "secret")
		state.Click(hitDialogSubmit)
		want := fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.messages.VaultUnavailable)
		if state.modal != modalNewHost || state.dialogError != want || len(state.hosts) != 3 {
			t.Fatalf("unavailable submit: modal=%d error=%q hosts=%d", state.modal, state.dialogError, len(state.hosts))
		}
	})
}

func TestChangingProtocolDoesNotLeaveThePasswordBehind(t *testing.T) {
	tests := []struct {
		name     string
		protocol hostProtocol
		port     string
	}{
		{name: "VNC", protocol: protocolVNC, port: "5900"},
		{name: "Telnet", protocol: protocolTelnet, port: "23"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			if err := state.secrets.vault.Set(prodPasswordName, "source secret"); err != nil {
				t.Fatal(err)
			}
			clickHostAction(state, hitEditHost)
			state.editor.setProtocol(test.protocol)
			state.Click(hitDialogSubmit)

			if state.modal != modalNone || state.hosts[0].Protocol != test.protocol {
				t.Fatalf("edit was not saved: modal=%d error=%q", state.modal, state.dialogError)
			}
			if value, found, _ := state.secrets.vault.Get(prodPasswordName); found {
				t.Fatalf("the SSH password stayed behind as %q", value)
			}
		})
	}
}

func TestChangingProtocolDropsAPasswordTypedForTheOtherOne(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	typeInto(state, hitDialogPassword, "ssh secret")
	state.editor.setProtocol(protocolTelnet)
	state.editor.setProtocol(protocolSSH)
	if state.editor.password.String() != "" {
		t.Fatal("a password typed before switching protocol survived the switch")
	}
}

func TestPasswordFieldIsNotPartOfTheHostConfiguration(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	fillNewHost(state, "Edge", "edge.example.com", "ops", "correct horse")
	state.Click(hitDialogSubmit)
	host := state.hosts[len(state.hosts)-1]
	if strings.Contains(fmt.Sprintf("%+v", host), "correct horse") {
		t.Fatalf("host configuration exposed the password: %+v", host)
	}
	restarted := newTestState(t, options)
	if restored := restarted.hosts[len(restarted.hosts)-1]; strings.Contains(fmt.Sprintf("%+v", restored), "correct horse") {
		t.Fatalf("persisted host configuration exposed the password: %+v", restored)
	}
}

func TestHostSixelChoiceShowsExplicitOverrideAcrossGlobalChanges(t *testing.T) {
	state := newTestState(t, testOptions(t))
	original := state.hosts[0]
	updated := original
	updated.SixelMode = hostSixelOff
	if err := state.saveEditedHost(updated, original, true); err != nil {
		t.Fatal(err)
	}

	size := gfx.Size{Width: 1400, Height: 1500}
	openAtSixel := func() *gfx.Canvas {
		t.Helper()
		state.openEditHostID(original.ID)
		form := &state.editor.form
		for {
			canvas, _ := paintAt(state, size)
			for _, hit := range canvas.Hits() {
				if hit.Role == gfx.RoleRadio && hit.Label == state.messages.HostSixelDefault {
					return canvas
				}
			}
			before := form.offset
			form.scrollBy(form.viewport.Height / 2)
			if form.offset <= before {
				t.Fatal("Sixel choices missing after scrolling through the host form")
			}
		}
	}
	for _, compatible := range []bool{false, true} {
		state.setTerminalSixelCompatMode(compatible)
		canvas := openAtSixel()
		for _, label := range []string{state.messages.HostSixelDefault, state.messages.HostSixelOn, state.messages.HostSixelOff} {
			found := false
			for _, hit := range canvas.Hits() {
				if hit.Role != gfx.RoleRadio || hit.Label != label {
					continue
				}
				found = true
				if hit.Selected != (label == state.messages.HostSixelOff) {
					t.Fatalf("global compatibility = %v, choice %q selected = %v", compatible, label, hit.Selected)
				}
				break
			}
			if !found {
				t.Fatalf("global compatibility = %v, no choice %q", compatible, label)
			}
		}
		state.Click(hitDialogCancel)
	}
	canvas := openAtSixel()
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleRadio && hit.Label == state.messages.HostSixelDefault {
			clickInEventPass(t, state, size, hit.ID)
			break
		}
	}
	if state.editor.sixelMode != hostSixelDefault {
		t.Fatal("selecting the global value did not clear the explicit override")
	}
	state.Click(hitDialogSubmit)
	if state.hosts[0].SixelMode != hostSixelDefault {
		t.Fatal("the cleared override was not saved")
	}
}

func TestEditHostReusesDialogAndPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	clickHostAction(state, hitEditHost)
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogEdit || state.hostDialogID != state.hosts[0].ID {
		t.Fatalf("edit dialog state = modal %d mode %d id %d", state.modal, state.hostDialogMode, state.hostDialogID)
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.EditHostTitle) {
		t.Fatalf("edit dialog did not reuse the host form: %v", texts)
	}
	state.editor.label = text.Editor{}
	state.editor.address = text.Editor{}
	state.editor.group = text.Editor{}
	typeInto(state, hitDialogLabel, "Primary")
	typeInto(state, hitDialogAddress, "primary.example.com")
	typeInto(state, hitDialogGroup, "Critical")
	state.Click(hitDialogSubmit)

	updated := state.hosts[0]
	if updated.ID != 1 || updated.Label != "Primary" || updated.Address != "primary.example.com" || updated.Group != "Critical" {
		t.Fatalf("updated host = %+v", updated)
	}
	if state.status != state.messages.HostUpdated+updated.Label {
		t.Fatalf("status = %q", state.status)
	}
	typeSearch(state, "Critical")
	if len(state.visible) != 1 || state.hosts[state.visible[0]].ID != updated.ID {
		t.Fatalf("edited host was not searchable: visible=%v", state.visible)
	}
	restarted := newTestState(t, options)
	if len(restarted.hosts) != 3 || restarted.hosts[0].Label != "Primary" || restarted.hosts[0].Address != "primary.example.com" || restarted.hosts[0].Group != "Critical" {
		t.Fatalf("restored hosts = %+v", restarted.hosts)
	}
}

func TestEditHostPreservesCustomTabTitle(t *testing.T) {
	state := newTestState(t, testOptions(t))
	previous := state.hosts[0]
	openHost(state)
	if len(state.sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(state.sessions))
	}
	state.applyTabRename(state.deck.ActiveWorkspace(), "maintenance")

	updated := previous
	updated.Label = "Primary"
	if err := state.saveEditedHost(updated, previous, true); err != nil {
		t.Fatal(err)
	}

	session := &state.sessions[0]
	if session.Title != "maintenance" || !session.customTitle {
		t.Fatalf("session title = %q, custom = %t, want maintenance and custom", session.Title, session.customTitle)
	}
	if got := activeTab(state).Title; got != "maintenance" {
		t.Fatalf("tab title = %q, want maintenance", got)
	}
	if state.hosts[0].Label != updated.Label || session.host.Label != updated.Label {
		t.Fatalf("host labels = %q, %q, want %q", state.hosts[0].Label, session.host.Label, updated.Label)
	}
}

func TestEditHostUpdatesSessionForwardAndProxyReferences(t *testing.T) {
	state := newTestState(t, testOptions(t))
	previous := state.hosts[0]
	state.sessions = append(state.sessions, Session{ID: 1, HostID: previous.ID, Title: previous.Label, host: previous})
	state.forwards = append(state.forwards, forwardRecord{
		ID: 1, Label: "Web", HostLabel: previous.Label, HostAddress: previous.Address,
		HostUser: previous.User, HostPort: previous.Port,
	})
	state.proxies = append(state.proxies, proxyRecord{ID: 1, TargetID: previous.ID, JumpID: state.hosts[1].ID})

	clickHostAction(state, hitEditHost)
	state.editor.label = text.Editor{}
	state.editor.address = text.Editor{}
	typeInto(state, hitDialogLabel, "Primary")
	typeInto(state, hitDialogAddress, "primary.example.com")
	state.Click(hitDialogSubmit)

	updated := state.hosts[0]
	if !reflect.DeepEqual(state.sessions[0].host, updated) || state.sessions[0].Title != updated.Label || !strings.Contains(state.sessions[0].Address, updated.Address) {
		t.Fatalf("session reference = %+v", state.sessions[0])
	}
	forward := state.forwards[0]
	if forward.HostLabel != updated.Label || forward.HostAddress != updated.Address || forward.HostUser != updated.User || forward.HostPort != updated.Port {
		t.Fatalf("forward reference = %+v", forward)
	}
	if state.proxies[0].TargetID != updated.ID {
		t.Fatalf("proxy reference changed identity: %+v", state.proxies[0])
	}
}

// A copy keeps the destination and takes a new name: that is how a second
// target behind one bastion host is added, so it saves as it stands and is its
// own host. Giving the copy back the original's name is the accidental repeat.
func TestCopyHostSavesAsADistinctHostAtTheSameDestination(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	original := state.hosts[0]
	clickHostAction(state, hitCopyHost)
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogCopy || state.editor.value(fieldLabel) != "Production Copy" {
		t.Fatalf("copy dialog mode=%d label=%q", state.hostDialogMode, state.editor.value(fieldLabel))
	}
	state.editor.label = text.Editor{}
	typeInto(state, hitDialogLabel, original.Label)
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.ErrAddressTaken || len(state.hosts) != 3 {
		t.Fatalf("a copy with the original's name silently saved: modal=%d error=%q hosts=%d", state.modal, state.dialogError, len(state.hosts))
	}
	state.editor.label = text.Editor{}
	typeInto(state, hitDialogLabel, "Production Copy")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || len(state.hosts) != 4 {
		t.Fatalf("copy not saved: modal=%d error=%q hosts=%d", state.modal, state.dialogError, len(state.hosts))
	}
	copied := state.hosts[3]
	if copied.Label != "Production Copy" || !sameEndpoint(copied, original) || copied.CatalogID == original.CatalogID {
		t.Fatalf("copy = %+v, original = %+v", copied, original)
	}
	restarted := newTestState(t, options)
	if len(restarted.hosts) != 4 || restarted.hosts[3].CatalogID != copied.CatalogID || restarted.hosts[0].CatalogID != original.CatalogID {
		t.Fatalf("hosts at one destination were not persisted apart: %+v", restarted.hosts)
	}
}

func TestCopyHostPreservesItsJumpRoute(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	original := state.hosts[0]
	jump := state.hosts[1]
	route := proxyRecord{ID: 1, TargetID: original.ID, JumpID: jump.ID, Stopped: true, ViaShell: true, Relay: "ncat %h %p"}
	state.proxies = []proxyRecord{route}
	state.nextProxyID = 2
	state.refreshProxies()

	state.Click(hitHostCheckList.At(int(original.ID)))
	clickHostAction(state, hitCopyHost)
	state.Click(hitDialogSubmit)

	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("copy failed: modal=%d error=%q", state.modal, state.dialogError)
	}
	if len(state.hosts) != 4 || len(state.proxies) != 2 {
		t.Fatalf("copy left hosts=%d routes=%d", len(state.hosts), len(state.proxies))
	}
	copied := state.hosts[len(state.hosts)-1]
	originalRoute, originalOK := state.proxyRouteForTarget(original.ID)
	copiedRoute, copiedOK := state.proxyRouteForTarget(copied.ID)
	if !originalOK || !copiedOK || originalRoute.ID == copiedRoute.ID {
		t.Fatalf("copy routes original=%+v copied=%+v", originalRoute, copiedRoute)
	}
	if copiedRoute.JumpID != jump.ID || !copiedRoute.Stopped || !copiedRoute.ViaShell || copiedRoute.Relay != route.Relay {
		t.Fatalf("copied route = %+v, want jump=%d stopped=%v shell=%v relay=%q", copiedRoute, jump.ID, route.Stopped, route.ViaShell, route.Relay)
	}
	if state.nextProxyID != copiedRoute.ID+1 {
		t.Fatalf("next proxy id = %d, want %d", state.nextProxyID, copiedRoute.ID+1)
	}

	restarted := newTestState(t, options)
	reloadedOriginal, originalOK := restarted.proxyRouteForTarget(original.ID)
	reloadedCopy, copiedOK := restarted.proxyRouteForTarget(copied.ID)
	if !originalOK || !copiedOK || reloadedOriginal.JumpID != jump.ID || reloadedCopy.JumpID != jump.ID {
		t.Fatalf("routes did not persist: original=%+v (%v) copied=%+v (%v)", reloadedOriginal, originalOK, reloadedCopy, copiedOK)
	}
	if !reloadedCopy.Stopped || !reloadedCopy.ViaShell || reloadedCopy.Relay != route.Relay {
		t.Fatalf("route settings did not persist: %+v", reloadedCopy)
	}
}

func TestCopyHostPreviewsAndTestsTheRouteItWillSave(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprintf("stopped=%t", stopped), func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			source, jump, outer := state.hosts[0], state.hosts[1], state.hosts[2]
			state.proxies = []proxyRecord{
				{ID: 1, TargetID: source.ID, JumpID: jump.ID, Stopped: stopped, ViaShell: true, Relay: "ncat %h %p"},
				{ID: 2, TargetID: jump.ID, JumpID: outer.ID},
			}
			state.nextProxyID = 3
			state.refreshProxies()
			state.openCopyHostID(source.ID)
			state.editor.address = text.Editor{}
			state.editor.address.Insert("copy.example.org")
			want := fmt.Sprintf(state.messages.Tools.HostJumpDescriptionFmt, jump.Label)
			if state.hostJumpDescription() != want || state.hostJumpConfigureEnabled() {
				t.Fatalf("copy must preview %q without editing the original route", want)
			}

			state.Click(hitDialogTest)
			if len(world.configs) != 1 || world.configs[0].Host != "copy.example.org" {
				t.Fatalf("test did not dial the draft endpoint: %s", state.hostTest.message)
			}
			if state.hostTest.draft.ID != 0 || state.hostTest.draft.CatalogID != "" {
				t.Fatal("test borrowed a saved host identity")
			}
			if state.nextProxyID != 3 || len(state.proxies) != 2 || len(state.hosts) != 3 {
				t.Fatal("testing a copy changed the catalog")
			}
			tested := world.configs[0]
			if stopped {
				if len(tested.ProxyJumps) != 0 || len(tested.Relays) != 0 {
					t.Fatal("a stopped route was used for the test")
				}
			} else {
				if len(tested.ProxyJumps) != 2 || tested.ProxyJumps[0].Host != outer.Address || tested.ProxyJumps[1].Host != jump.Address {
					t.Fatalf("test jumps = %v", tested.ProxyJumps)
				}
				target := sshconn.Endpoint{Host: tested.Host, User: tested.User, Port: tested.Port}
				if tested.Relays[target].Command != "ncat %h %p" {
					t.Fatal("missing shell relay for the draft endpoint")
				}
			}
			state.Click(hitDialogSubmit)
			if state.modal != modalNone || len(state.hosts) != 4 {
				t.Fatalf("copy failed: %s", state.dialogError)
			}
			state.openHostSession(state.hosts[3])
			if len(world.configs) != 2 || !slices.Equal(tested.ProxyJumps, world.configs[1].ProxyJumps) ||
				!reflect.DeepEqual(tested.Relays, world.configs[1].Relays) {
				t.Fatal("test and saved host used different routes")
			}
		})
	}
}

func TestCopyHostDesktopRouteOwnsTheTunnelSwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	source := addStreamHost(state, Host{Label: "Desktop", Address: "desktop.example.org", Protocol: protocolRDP})
	jump := state.hosts[0]
	state.proxies = []proxyRecord{{ID: 1, TargetID: source.ID, JumpID: jump.ID}}
	state.refreshProxies()
	state.openCopyHostID(source.ID)
	if !state.desktopRouteConfigured() || state.hostJumpDescription() != fmt.Sprintf(state.messages.Tools.HostJumpDescriptionFmt, jump.Label) {
		t.Fatal("desktop copy did not preview the inherited route")
	}
	state.Click(hitDialogViaSSH)
	if state.editor.viaSSH {
		t.Fatal("a routed desktop copy enabled the same-machine tunnel")
	}
	state.editor.setProtocol(protocolFTP)
	if _, ok := state.hostCopyRoute(state.editor.host(0)); ok {
		t.Fatal("switching to FTP kept a jump route")
	}
	state.editor.setProtocol(protocolVNC)
	state.proxies = nil
	state.refreshProxies()
	state.Click(hitDialogViaSSH)
	if state.desktopRouteConfigured() || !state.editor.viaSSH {
		t.Fatal("a desktop without a route cannot enable its own tunnel")
	}
}

func TestCopyHostPreservesJumpRouteAcrossCopyEntryPoints(t *testing.T) {
	tests := []struct {
		name  string
		copy  func(*testing.T, *State, Host, string)
		group string
	}{
		{
			name: "clipboard paste",
			copy: func(t *testing.T, state *State, host Host, group string) {
				t.Helper()
				if state.copyHostsToClipboard([]uint32{host.ID}) != 1 || !state.pasteHostsInto(group) {
					t.Fatalf("paste failed: %q", state.dialogError)
				}
			},
			group: "Copied",
		},
		{
			name: "copy to group",
			copy: func(t *testing.T, state *State, host Host, group string) {
				t.Helper()
				if !state.copyHostsToGroup([]uint32{host.ID}, group) {
					t.Fatalf("copy to group failed: %q", state.dialogError)
				}
			},
			group: "Copied",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			original := state.hosts[0]
			jump := state.hosts[1]
			state.proxies = []proxyRecord{{ID: 1, TargetID: original.ID, JumpID: jump.ID}}
			state.nextProxyID = 2
			state.refreshProxies()
			tc.copy(t, state, original, tc.group)
			if len(state.hosts) != 4 || len(state.proxies) != 2 {
				t.Fatalf("hosts=%d routes=%d", len(state.hosts), len(state.proxies))
			}
			copied := state.hosts[len(state.hosts)-1]
			route, ok := state.proxyRouteForTarget(copied.ID)
			if !ok || route.JumpID != jump.ID || route.ID == 1 {
				t.Fatalf("copy route = %+v (found=%v)", route, ok)
			}
		})
	}
}

func TestCopyHostRouteRollsBackWhenSaveFails(t *testing.T) {
	state := newTestState(t, testOptions(t))
	original := state.hosts[0]
	jump := state.hosts[1]
	state.proxies = []proxyRecord{{ID: 7, TargetID: original.ID, JumpID: jump.ID}}
	state.nextProxyID = 8
	state.refreshProxies()
	previousHosts, previousRoutes := len(state.hosts), len(state.proxies)
	state.saveBlocked = true

	state.Click(hitHostCheckList.At(int(original.ID)))
	clickHostAction(state, hitCopyHost)
	previousSelection := state.selectedHostID
	state.Click(hitDialogSubmit)

	if state.modal != modalNewHost || len(state.hosts) != previousHosts || len(state.proxies) != previousRoutes {
		t.Fatalf("failed copy changed state: modal=%d hosts=%d routes=%d", state.modal, len(state.hosts), len(state.proxies))
	}
	if state.nextProxyID != 8 || state.selectedHostID != previousSelection {
		t.Fatalf("failed copy left nextProxyID=%d selection=%d, want 8 and %d", state.nextProxyID, state.selectedHostID, previousSelection)
	}
	if _, ok := state.proxyRouteForTarget(state.hosts[previousHosts-1].ID); ok {
		t.Fatal("failed copy left a route for the discarded host")
	}
}

func TestHostCheckboxMultiSelectAndBatchMoveGroup(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	result := state.Key(gfx.KeyEvent{Target: hitHostList.At(int(state.hosts[1].ID)), Key: gfx.KeySpace})
	if !result.Handled || len(state.hostSelections) != 2 || state.hostSelectionText != "2 selected" {
		t.Fatalf("selection = %v text=%q result=%+v", state.hostSelections, state.hostSelectionText, result)
	}
	canvas, _ := paintedTexts(state)
	if edit, ok := hitByID(canvas, hitEditHost); !ok || edit.Disabled {
		t.Fatalf("edit with a multi-selection = %+v, found=%v", edit, ok)
	}
	clickHostAction(state, hitMoveHostGroup)
	if !state.hostGroupMenu {
		t.Fatal("group dropdown did not open")
	}
	state.Click(hitHostGroupNew)
	if state.modal != modalMoveHostGroup || state.EditorFor(hitMoveGroupField) == nil {
		t.Fatal("new group field did not open")
	}
	typeInto(state, hitMoveGroupField, "Critical")
	result = state.Key(gfx.KeyEvent{Target: hitMoveGroupField, Key: gfx.KeyEnter})
	if !result.Handled || state.modal != modalNone || state.hosts[0].Group != "Critical" || state.hosts[1].Group != "Critical" || state.hosts[2].Group != "Network" {
		t.Fatalf("batch group result=%+v hosts=%+v", result, state.hosts)
	}
	restarted := newTestState(t, options)
	if restarted.hosts[0].Group != "Critical" || restarted.hosts[1].Group != "Critical" || restarted.hosts[2].Group != "Network" {
		t.Fatalf("groups after restart = %+v", restarted.hosts)
	}
}

func TestHostGroupDropdownMovesToExistingOrNoGroup(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	clickHostAction(state, hitMoveHostGroup)
	index := -1
	for at, group := range state.hostGroups {
		if group.Name == "Network" {
			index = at
		}
	}
	if index < 0 {
		t.Fatalf("groups = %v", state.hostGroups)
	}
	state.Click(hostMoveGroupChoice(t, state, "Network"))
	if state.hosts[0].Group != "Network" {
		t.Fatalf("existing group move = %q", state.hosts[0].Group)
	}
	clickHostAction(state, hitMoveHostGroup)
	state.Click(hitHostGroupNone)
	if state.hosts[0].Group != "" {
		t.Fatalf("no-group move = %q", state.hosts[0].Group)
	}
}

func TestDeleteHostsConfirmsAndPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitHostCheckList.At(int(state.hosts[1].ID)))
	state.Click(hitHostCheckList.At(int(state.hosts[2].ID)))
	result := state.Key(gfx.KeyEvent{Target: hitHostList.At(int(state.hosts[2].ID)), Key: gfx.KeyDelete})
	if !result.Handled {
		t.Fatal("Delete did not open confirmation from the keyboard")
	}
	if state.modal != modalDeleteHost || len(state.hosts) != 3 {
		t.Fatalf("delete did not wait for confirmation: modal=%d hosts=%d", state.modal, len(state.hosts))
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if canvas.InitialFocus() != hitHostDeleteCancel {
		t.Fatalf("delete initial focus = %d", canvas.InitialFocus())
	}
	result = state.Key(gfx.KeyEvent{Target: hitHostDeleteConfirm, Key: gfx.KeyEnter})
	if !result.Handled || len(state.hosts) != 1 || state.hosts[0].Label != "Production" || state.modal != modalNone {
		t.Fatalf("delete result=%+v hosts=%+v modal=%d", result, state.hosts, state.modal)
	}
	if restarted := newTestState(t, options); len(restarted.hosts) != 1 || restarted.hosts[0].Label != "Production" {
		t.Fatalf("delete was not persisted: %+v", restarted.hosts)
	}
}

// A jump route joins two catalog hosts: deleting either end takes the route
// with it, instead of leaving the host undeletable.
func TestDeletingAHostRemovesTheJumpRoutesItJoins(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delete int
	}{
		{name: "target", delete: 0},
		{name: "jump", delete: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := testOptions(t)
			state := newTestState(t, options)
			route := proxyRecord{ID: 9, TargetID: state.hosts[0].ID, JumpID: state.hosts[1].ID}
			state.proxies = []proxyRecord{route}
			state.selectedProxyID = route.ID
			state.selectedBastionJumpID = route.JumpID
			state.proxyChecked = map[uint32]bool{route.ID: true}
			doomed := state.hosts[tc.delete]

			state.Click(hitHostCheckList.At(int(doomed.ID)))
			clickHostAction(state, hitDeleteHost)
			if state.modal != modalDeleteHost {
				t.Fatalf("delete modal = %d", state.modal)
			}
			if want := fmt.Sprintf(state.messages.DeleteHostRoutesFmt, 1, 1); state.hostDialogText != want {
				t.Fatalf("confirmation = %q, want %q", state.hostDialogText, want)
			}
			result := state.Key(gfx.KeyEvent{Target: hitHostDeleteConfirm, Key: gfx.KeyEnter})
			if !result.Handled || state.modal != modalNone || len(state.hosts) != 2 {
				t.Fatalf("delete result=%+v hosts=%+v modal=%d", result, state.hosts, state.modal)
			}
			if len(state.proxies) != 0 {
				t.Fatalf("routes survived the host deletion: %+v", state.proxies)
			}
			if state.selectedProxyID != 0 || state.selectedBastionJumpID != 0 || state.proxyChecked[route.ID] {
				t.Fatalf("route state survived: selected=%d hub=%d checked=%v",
					state.selectedProxyID, state.selectedBastionJumpID, state.proxyChecked)
			}
			if restarted := newTestState(t, options); len(restarted.proxies) != 0 {
				t.Fatalf("routes survived a restart: %+v", restarted.proxies)
			}
		})
	}
}

func TestDeleteHostRejectsEveryReferenceKind(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*State, Host)
		want  func(*State) string
	}{
		{
			name: "forward",
			setup: func(state *State, host Host) {
				state.forwards = append(state.forwards, forwardRecord{HostAddress: host.Address, HostUser: host.User, HostPort: host.Port})
			},
			want: func(state *State) string { return state.messages.HostDeleteBlockedForwardFmt },
		},
		{
			name: "session",
			setup: func(state *State, host Host) {
				state.sessions = append(state.sessions, Session{ID: 1, HostID: host.ID, host: host, restored: true})
			},
			want: func(state *State) string { return state.messages.HostDeleteBlockedSessionFmt },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			host := state.hosts[0]
			test.setup(state, host)
			clickHostAction(state, hitDeleteHost)
			if state.modal != modalNone || len(state.hosts) != 3 || !strings.Contains(state.status, host.Label) {
				t.Fatalf("blocked delete modal=%d hosts=%d status=%q", state.modal, len(state.hosts), state.status)
			}
			prefix := strings.Split(test.want(state), "%s")[0]
			if !strings.HasPrefix(state.status, prefix) {
				t.Fatalf("status %q does not use %q", state.status, test.want(state))
			}
		})
	}
}

// Pressing empty space closes the group menu: the framework paints the menu
// but leaves the backdrop that catches that press to the application.
func TestHostGroupMenuHasABackdropThatClosesIt(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	clickHostAction(state, hitMoveHostGroup)
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitHostGroupDismiss); !ok || hit.Bounds.Width < 1000 {
		t.Fatalf("the open group menu has no window-wide backdrop: %+v, %v", hit, ok)
	}
	state.Click(hitHostGroupDismiss)
	if state.hostGroupMenu {
		t.Fatal("pressing the backdrop left the group menu open")
	}
}

func TestHostGroupDropdownHasNoBlankRowForTheUngroupedBucket(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Group = ""
	state.hostDataChanged()
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	clickHostAction(state, hitMoveHostGroup)
	canvas, texts := paintedTexts(state)
	named := 0
	for _, group := range state.hostGroups {
		if group.Name != "" {
			named++
		}
	}
	items := 0
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == "" {
			t.Fatalf("a blank menu item: %+v", hit)
		}
		if hit.ID.Scope() == hitHostGroupItemList {
			items++
		}
	}
	if items != named || !contains(texts, state.messages.MoveGroupNone) || !contains(texts, state.messages.MoveGroupNew) {
		t.Fatalf("menu items for groups = %d, named groups = %d, texts = %v", items, named, texts)
	}
}

// clickHostAction presses one of the actions on the hosts page the way a user
// does: on a host they picked first, as no host is picked until they do.
func clickHostAction(state *State, id gfx.ID) {
	if state.selectedHostID == 0 && len(state.hostSelections) == 0 {
		state.Click(hitHostList.At(int(state.hosts[0].ID)))
	}
	state.Click(id)
}

// The group menu opens under the Move group button, wherever the actions row
// puts it.
func TestTheGroupMenuOpensUnderItsButton(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	state.Click(hitMoveHostGroup)
	canvas, _ := paintedTexts(state)
	button, ok := hitByID(canvas, hitMoveHostGroup)
	if !ok {
		t.Fatal("the Move group button is not painted")
	}
	none, ok := hitByID(canvas, hitHostGroupNone)
	if !ok {
		t.Fatal("the group menu is not painted")
	}
	if none.Bounds.X < button.Bounds.X-1 || none.Bounds.X > button.Bounds.X+button.Bounds.Width || none.Bounds.Y < button.Bounds.Y+button.Bounds.Height {
		t.Fatalf("the menu starts at %+v but its button is at %+v", none.Bounds, button.Bounds)
	}
}

// Group chips: once a group exists the list can be narrowed to one of them, the
// headers are only there while every group is listed, and the narrowing lets go
// of what it hides.
func TestGroupChipsNarrowTheListToOneGroup(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostFilterAll); !ok {
		t.Fatal("hosts in named groups have no chip row")
	}
	headers := func() int {
		count := 0
		for _, row := range state.hostTreeRows {
			if row.Kind == hostTreeGroup {
				count++
			}
		}
		return count
	}
	if headers() != 2 || len(state.hostTreeRows) != 5 {
		t.Fatalf("all groups: %d headers, %d rows", headers(), len(state.hostTreeRows))
	}
	state.Click(hitHostCheckList.At(int(state.hosts[0].ID)))
	index := state.hostGroupIndex("Network")
	state.Click(hitHostFilterList.At(index))
	if headers() != 0 || len(state.hostTreeRows) != 1 || len(state.hostSelections) != 0 {
		t.Fatalf("one group: %d headers, %d rows, %d checked", headers(), len(state.hostTreeRows), len(state.hostSelections))
	}
	state.Click(hitHostFilterAll)
	if headers() != 2 || len(state.hostTreeRows) != 5 {
		t.Fatalf("back to all: %d headers, %d rows", headers(), len(state.hostTreeRows))
	}
}

func TestWithoutNamedGroupsThereAreNoChipsAndNoHeader(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for index := range state.hosts {
		state.hosts[index].Group = ""
	}
	state.hostDataChanged()
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostFilterAll); ok {
		t.Fatal("a chip row is painted with nothing to choose")
	}
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeGroup {
			t.Fatal("a header is listed over the only group")
		}
	}
	if len(state.hostTreeRows) != len(state.hosts) {
		t.Fatalf("%d rows for %d hosts", len(state.hostTreeRows), len(state.hosts))
	}
}

func TestAHostMovedOutOfTheShownGroupDoesNotVanish(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitHostFilterList.At(state.hostGroupIndex("Network")))
	state.Click(hitHostCheckList.At(int(state.hosts[2].ID)))
	state.Click(hitMoveHostGroup)
	state.Click(hostMoveGroupChoice(t, state, "Servers"))
	if state.hostFilterOn {
		t.Fatal("the list still shows only the group the host left")
	}
	if len(state.hostTreeRows) == 0 {
		t.Fatal("nothing is listed")
	}
}

// A host's system is what its server said about itself. Moving the host to
// another address makes that answer the old server's, so the automatic icon
// must not keep badging the new endpoint as the old system until it answers.
// An edit that leaves the destination alone keeps what the server reported.
func TestMovingAHostToAnotherAddressForgetsTheSystemItReported(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	host := state.hosts[0]
	host.System = sshconn.SystemLinux
	state.hosts[0] = host

	state.openEditHostID(host.ID)
	typeInto(state, hitDialogLabel, " renamed")
	state.Click(hitDialogSubmit)
	renamed, ok := state.hostByID(host.ID)
	if !ok || renamed.System != sshconn.SystemLinux {
		t.Fatalf("renaming the host forgot the system its server reported: %+v", renamed)
	}

	state.openEditHostID(host.ID)
	state.editor.address = text.Editor{}
	typeInto(state, hitDialogAddress, "192.168.1.2")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("the edit did not save: %q", state.dialogError)
	}
	moved, _ := state.hostByID(host.ID)
	if moved.System != sshconn.SystemUnknown {
		t.Fatalf("a host moved to another address kept the old server's system: %v", moved.System)
	}

	state.selectedHostID = host.ID
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.System = sshconn.SystemWindows
	})
	state.Wake()
	if answered, _ := state.hostByID(host.ID); answered.System != sshconn.SystemWindows {
		t.Fatalf("the new server's answer did not reach the badge: %v", answered.System)
	}
}

// Deleting the last host in a folder keeps the folder by default: the
// checkbox that would take it is there, unchecked.
func TestDeletingTheLastHostKeepsItsGroupByDefault(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[2].Group = "Team/Prod"
	state.hostDataChanged()
	host := state.hosts[2]
	state.Click(hitHostCheckList.At(int(host.ID)))
	clickHostAction(state, hitDeleteHost)
	if state.modal != modalDeleteHost {
		t.Fatalf("delete dialog did not open: modal=%d", state.modal)
	}
	canvas, _ := paintedTexts(state)
	choice, ok := hitByID(canvas, hitHostDeleteEmptyGroups)
	if !ok || choice.Role != gfx.RoleCheckbox || choice.Checked {
		t.Fatalf("empty-group choice = %+v found=%v", choice, ok)
	}
	state.Key(gfx.KeyEvent{Target: hitHostDeleteConfirm, Key: gfx.KeyEnter})
	if len(state.hosts) != 2 || state.hostGroupIndex("Team/Prod") < 0 || state.hostGroupIndex("Team") < 0 {
		t.Fatalf("default deletion lost the folder: hosts=%d groups=%+v", len(state.hosts), state.hostGroups)
	}
	restarted := newTestState(t, options)
	for _, path := range []string{"Team/Prod", "Team"} {
		if restarted.hostGroupIndex(path) < 0 {
			t.Fatalf("folder %q disappeared at restart", path)
		}
	}
}

// The delete dialog's choice removes the folders the deletion empties, with
// their subtrees, and leaves folders that were already empty alone.
func TestDeleteHostsCanAlsoDeleteEmptiedGroups(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	if !state.createHostRootGroup("Keep") {
		t.Fatalf("could not create the empty folder: %q", state.dialogError)
	}
	state.hosts[2].Group = "Team/Prod"
	state.hostDataChanged()
	host := state.hosts[2]
	state.Click(hitHostCheckList.At(int(host.ID)))
	clickHostAction(state, hitDeleteHost)
	state.Click(hitHostDeleteEmptyGroups)
	canvas, _ := paintedTexts(state)
	if choice, ok := hitByID(canvas, hitHostDeleteEmptyGroups); !ok || !choice.Checked {
		t.Fatalf("empty-group choice was not checked: %+v found=%v", choice, ok)
	}
	state.Key(gfx.KeyEvent{Target: hitHostDeleteConfirm, Key: gfx.KeyEnter})
	if len(state.hosts) != 2 {
		t.Fatalf("hosts left = %+v", state.hosts)
	}
	for _, path := range []string{"Team/Prod", "Team"} {
		if state.hostGroupIndex(path) >= 0 {
			t.Fatalf("emptied folder %q survived the chosen deletion: %+v", path, state.hostGroups)
		}
	}
	if state.hostGroupIndex("Keep") < 0 {
		t.Fatal("an already empty folder was removed")
	}
	restarted := newTestState(t, options)
	if restarted.hostGroupIndex("Team/Prod") >= 0 || restarted.hostGroupIndex("Team") >= 0 || restarted.hostGroupIndex("Keep") < 0 {
		t.Fatalf("folders after restart = %+v", restarted.hostGroups)
	}
}

// A folder that keeps a host is not emptied, so the delete dialog offers no
// choice for it.
func TestEmptyGroupChoiceIsNotOfferedWhenTheGroupKeepsAHost(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[1].Group = "Team/Prod"
	state.hosts[2].Group = "Team/Prod"
	state.hostDataChanged()
	host := state.hosts[2]
	state.Click(hitHostCheckList.At(int(host.ID)))
	clickHostAction(state, hitDeleteHost)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostDeleteEmptyGroups); ok {
		t.Fatal("the empty-group choice was offered while another host remains in the folder")
	}
	state.Key(gfx.KeyEvent{Target: hitHostDeleteConfirm, Key: gfx.KeyEnter})
	if state.hostGroupIndex("Team/Prod") < 0 || len(state.hosts) != 2 || state.hosts[1].Group != "Team/Prod" {
		t.Fatalf("folder or remaining host changed: hosts=%+v groups=%+v", state.hosts, state.hostGroups)
	}
}

func TestHostListAccountColumnAndNarrowFallback(t *testing.T) {
	state := newTestState(t, testOptions(t))
	const account = "user-test"
	state.hosts[0].User = account
	state.syncVisible()
	var canvas gfx.Canvas
	check := func(width float32, column, visible bool) {
		t.Helper()
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: width, Height: 820})
		canvas.RunAfterPaint()
		var count int
		var header, cell float32
		for _, text := range canvas.Texts() {
			if text.Value == state.messages.FieldUser {
				header = text.Bounds.X
			}
			if text.Value == account {
				count++
				cell = text.Bounds.X
			}
		}
		if (header != 0) != column || visible && (count != 1 || column && cell != header) || !visible && count != 0 {
			t.Fatalf("width %v account column x=%v, cell x=%v, occurrences %d", width, header, cell, count)
		}
	}
	check(1600, true, true)
	check(700, false, true)
	state.hostPrivacy = hostPrivacyState{enabled: true, maskUser: true}
	check(1600, true, false)
	check(700, false, false)
	state.hostPrivacy.enabled = false
	state.hostFields.hideUser = true
	state.hostFields = hostListFieldsFromHidden(state.hostFields.hidden())
	check(1600, false, false)
	check(700, false, false)
}
