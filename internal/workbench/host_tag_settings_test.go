package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

func hostTagNames(state *State) []string {
	var names []string
	for _, entry := range state.hostTagInventory() {
		names = append(names, entry.name)
	}
	return names
}

func pickerTagNames(state *State) []string {
	state.openEditHostID(state.hosts[0].ID)
	var names []string
	for _, choice := range state.hostTagPicker().control.Choices() {
		names = append(names, choice.Value)
	}
	state.closeModal()
	return names
}

func TestHostTagInventoryCountsEachTagOnceAcrossCase(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.customHostTags = []string{"staging", "web"}
	state.hosts[0].Tags = "A1, 开发, db"
	host := state.hosts[0]
	host.ID, host.Tags = host.ID+1000, "a1, Web, staging"
	state.hosts = append(state.hosts, host)
	entries := state.hostTagInventory()
	want := []hostTagEntry{
		{name: "开发", hosts: 1, builtin: "dev"}, {name: "测试", builtin: "test"}, {name: "生产", builtin: "prod"},
		{name: "staging", hosts: 1, custom: true}, {name: "web", hosts: 1, custom: true},
		{name: "A1", hosts: 2}, {name: "db", hosts: 1},
	}
	if !slices.Equal(entries, want) {
		t.Fatalf("inventory = %v, want %v", entries, want)
	}
}

// Deleting a tag takes it off every host and out of the host form's
// suggestions, and a deleted built-in suggestion stays gone after a restart;
// there is no restore row, its name is simply added again if wanted.
func TestDeletingAHostTagThroughSettings(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[0].Tags = "A1, keep, 开发"
	state.save()
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	state.Click(hitHostTagManage)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3000})
	a1 := slices.Index(hostTagNames(state), "A1")
	if a1 < 0 || !hasHit(&canvas, hitHostTagDeleteList.At(a1)) {
		t.Fatalf("the tag has no delete button: %v", hostTagNames(state))
	}
	state.Click(hitHostTagDeleteList.At(a1))
	if state.modal != modalDeleteRule {
		t.Fatalf("modal = %v, want the confirmation", state.modal)
	}
	state.Click(hitRuleDeleteConfirm)
	if state.hosts[0].Tags != "keep, 开发" {
		t.Fatalf("tags = %q", state.hosts[0].Tags)
	}
	state.Click(hitHostTagDeleteList.At(slices.Index(hostTagNames(state), "开发")))
	state.Click(hitRuleDeleteConfirm)
	state.Click(hitHostTagDeleteList.At(slices.Index(hostTagNames(state), "测试")))
	state.Click(hitRuleDeleteConfirm)
	if state.hosts[0].Tags != "keep" || !slices.Equal(state.hiddenHostTags, []string{"dev", "test"}) {
		t.Fatalf("tags = %q, hidden = %v", state.hosts[0].Tags, state.hiddenHostTags)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"生产", "keep"}) {
		t.Fatalf("after a restart the host form suggests %v", got)
	}
	// A deleted suggestion's name can be added back as a tag of the user's own.
	restarted := newTestState(t, options)
	if message := restarted.addHostTag("开发"); message != "" {
		t.Fatal(message)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"生产", "开发", "keep"}) {
		t.Fatalf("after adding it back the host form suggests %v", got)
	}
}

func TestCancellingATagDeleteKeepsIt(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Tags = "A1"
	state.Click(hitHostTagDeleteList.At(slices.Index(hostTagNames(state), "A1")))
	state.Click(hitRuleDeleteCancel)
	if state.hosts[0].Tags != "A1" || len(state.hiddenHostTags) != 0 {
		t.Fatalf("tags = %q, hidden = %v", state.hosts[0].Tags, state.hiddenHostTags)
	}
}

func TestRenamingAHostTagMergesAndValidates(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[0].Tags = "A1, B2, 开发"
	state.Click(hitHostTagRenameList.At(slices.Index(hostTagNames(state), "A1")))
	if state.modal != modalForm || state.form.value(0) != "A1" {
		t.Fatalf("modal = %v, field = %q", state.modal, state.form.value(0))
	}
	state.form.set(0, "a,b")
	if message := state.form.run(state, &state.form); message != state.messages.ErrHostTagsInvalid {
		t.Fatalf("an invalid name was taken: %q", message)
	}
	// Renaming onto a tag the host has merges the two.
	state.form.set(0, " b2 ")
	if message := state.form.run(state, &state.form); message != "" {
		t.Fatalf("form refused: %q", message)
	}
	if state.hosts[0].Tags != "b2, 开发" {
		t.Fatalf("tags = %q", state.hosts[0].Tags)
	}
	// A renamed built-in suggestion is not offered under its old name, and
	// stays a suggestion under the new one.
	if message := state.renameHostTag("开发", "dev"); message != "" {
		t.Fatal(message)
	}
	if state.hosts[0].Tags != "b2, dev" || !slices.Equal(state.hiddenHostTags, []string{"dev"}) {
		t.Fatalf("tags = %q, hidden = %v", state.hosts[0].Tags, state.hiddenHostTags)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"测试", "生产", "dev", "b2"}) {
		t.Fatalf("after a restart the host form suggests %v", got)
	}
}

// A suggestion no host has is renamed like any other: the new name becomes a
// tag of the user's own, suggested to the host form until it is deleted.
func TestAnUnusedSuggestionIsRenamedToATagOfTheUsersOwn(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[0].Tags = ""
	var canvas gfx.Canvas
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	state.Click(hitHostTagManage)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3000})
	if hasHit(&canvas, hitHostTagAddHits) == false {
		t.Fatal("there is no way to add a tag")
	}
	enabled := false
	for _, hit := range canvas.Hits() {
		if hit.ID == hitHostTagRenameList.At(0) && !hit.Disabled {
			enabled = true
		}
	}
	if !enabled {
		t.Fatal("the unused suggestion cannot be renamed")
	}
	state.Click(hitHostTagRenameList.At(0))
	if state.modal != modalForm || state.form.value(0) != "开发" {
		t.Fatalf("modal = %v, field = %q", state.modal, state.form.value(0))
	}
	state.form.set(0, "预发")
	state.submitForm()
	if state.modal == modalForm || !slices.Equal(state.customHostTags, []string{"预发"}) || !slices.Equal(state.hiddenHostTags, []string{"dev"}) {
		t.Fatalf("modal = %v, error = %q, custom = %v, hidden = %v", state.modal, state.form.dialogError, state.customHostTags, state.hiddenHostTags)
	}
	restarted := newTestState(t, options)
	if got := pickerTagNames(restarted); !slices.Equal(got, []string{"测试", "生产", "预发"}) {
		t.Fatalf("after a restart the host form suggests %v", got)
	}
	restarted.deleteHostTag("预发")
	if len(restarted.customHostTags) != 0 || !slices.Equal(restarted.hiddenHostTags, []string{"dev"}) {
		t.Fatalf("custom = %v, hidden = %v", restarted.customHostTags, restarted.hiddenHostTags)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"测试", "生产"}) {
		t.Fatalf("after deleting it the host form suggests %v", got)
	}
}

// A tag added in Settings is suggested to the host form before any host has
// it, stays after a restart, and is gone once deleted.
func TestAddingAHostTagInSettings(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[0].Tags = "Web"
	state.Click(hitHostTagAddHits)
	if state.modal != modalForm {
		t.Fatalf("modal = %v, want the add form", state.modal)
	}
	state.form.set(0, "a,b")
	state.submitForm()
	if state.modal != modalForm || state.form.dialogError != state.messages.ErrHostTagsInvalid {
		t.Fatalf("modal = %v, error = %q, want the invalid-name error", state.modal, state.form.dialogError)
	}
	// A name a listed tag has, whatever its case, adds nothing.
	state.form.set(0, "开发")
	state.submitForm()
	if state.form.dialogError != state.messages.HostTags.ErrExists {
		t.Fatalf("a built-in name was taken: %q", state.form.dialogError)
	}
	state.form.set(0, " web ")
	state.submitForm()
	if state.form.dialogError != state.messages.HostTags.ErrExists {
		t.Fatalf("a host's tag name was taken: %q", state.form.dialogError)
	}
	state.form.set(0, " Staging ")
	state.submitForm()
	if state.modal == modalForm || !slices.Equal(state.customHostTags, []string{"Staging"}) {
		t.Fatalf("modal = %v, error = %q, custom = %v", state.modal, state.form.dialogError, state.customHostTags)
	}
	if got := hostTagNames(state); !slices.Equal(got, []string{"开发", "测试", "生产", "Staging", "Web"}) {
		t.Fatalf("the inventory lists %v", got)
	}
	restarted := newTestState(t, options)
	if !slices.Equal(restarted.customHostTags, []string{"Staging"}) {
		t.Fatalf("after a restart the custom tags are %v", restarted.customHostTags)
	}
	if got := pickerTagNames(restarted); !slices.Equal(got, []string{"开发", "测试", "生产", "Staging", "Web"}) {
		t.Fatalf("after a restart the host form suggests %v", got)
	}
	state.Click(hitHostTagDeleteList.At(slices.Index(hostTagNames(state), "Staging")))
	state.Click(hitRuleDeleteConfirm)
	if len(state.customHostTags) != 0 || state.hosts[0].Tags != "Web" {
		t.Fatalf("custom = %v, tags = %q", state.customHostTags, state.hosts[0].Tags)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"开发", "测试", "生产", "Web"}) {
		t.Fatalf("after deleting it the host form suggests %v", got)
	}
}

// Renaming a tag added in Settings keeps it a tag of the user's own, and a
// name another custom tag has merges the two.
func TestRenamingACustomHostTagKeepsIt(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.hosts[0].Tags = ""
	state.customHostTags = []string{"staging", "edge"}
	if message := state.renameHostTag("Staging", "预发"); message != "" {
		t.Fatal(message)
	}
	if !slices.Equal(state.customHostTags, []string{"预发", "edge"}) {
		t.Fatalf("custom = %v", state.customHostTags)
	}
	if message := state.renameHostTag("预发", "EDGE"); message != "" {
		t.Fatal(message)
	}
	if !slices.Equal(state.customHostTags, []string{"edge"}) {
		t.Fatalf("custom = %v", state.customHostTags)
	}
	if got := pickerTagNames(newTestState(t, options)); !slices.Equal(got, []string{"开发", "测试", "生产", "edge"}) {
		t.Fatalf("after a restart the host form suggests %v", got)
	}
}

func TestCustomHostTagsKeepOnlyValidNamesOnce(t *testing.T) {
	got := normalizeCustomHostTags([]string{" a ", "", "b,c", "A", " x\n", "db"})
	if !slices.Equal(got, []string{"a", "x", "db"}) {
		t.Fatalf("got %v", got)
	}
}

func TestHiddenHostTagsKeepOnlyKnownKeysInOrder(t *testing.T) {
	if got := normalizeHiddenHostTags([]string{"prod", "x", "dev", "prod"}); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Fatalf("got %v", got)
	}
}

// The built-in suggestions are named in the interface's Chinese, and one
// deleted in one language stays deleted in another.
func TestBuiltinHostTagsFollowTheLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Tags = ""
	state.hiddenHostTags = []string{"test"}
	state.language = i18n.TraditionalChinese
	if got := hostTagNames(state); !slices.Equal(got, []string{"開發", "生產"}) {
		t.Fatalf("got %v", got)
	}
}
