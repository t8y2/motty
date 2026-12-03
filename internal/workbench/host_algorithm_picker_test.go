//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestHostAlgorithmPickerEditsTheOrderedCustomList(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.openHostDialog()
	state.editor.label.Insert("Switch")
	state.editor.address.Insert("switch.example.com")
	view := hostFilterContextView(t, state, gfx.Size{Width: 1200, Height: 2400})
	clickFormHit(t, view, hitDialogAdvanced)
	if snapshotHasLabel(view.Snapshot().Hits, "Encryption", gfx.RoleButton) {
		t.Fatal("the default SSH policy exposed custom choices")
	}
	clickFormLabel(t, view, gfx.RoleRadio, state.messages.Tools.AlgoCustom)
	clickFormHit(t, view, hitDialogAlgorithms)
	if err := view.Type("aes256-ctr, hmac-sha2-256 aes128-ctr"); err != nil {
		t.Fatal(err)
	}
	clickFormLabel(t, view, gfx.RoleButton, "Encryption")
	find := func(name string) gfx.Hit {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.Role == gfx.RoleCheckbox && hit.Label == name {
				return hit
			}
		}
		t.Fatalf("missing algorithm checkbox %q", name)
		return gfx.Hit{}
	}
	if !find("aes256-ctr").Checked || !find("aes128-ctr").Checked || find("aes192-ctr").Checked {
		t.Fatal("checkboxes did not reflect the typed algorithms")
	}
	clickFormHit(t, view, find("aes192-ctr").ID)
	focusFormHit(t, state, view, find("aes128-ctr").ID)
	if err := view.Keys("Space"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if find("aes128-ctr").Checked {
		t.Fatal("Space did not clear the selected algorithm")
	}
	clickFormHit(t, view, hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("algorithm selection was not saved: %q", state.dialogError)
	}
	for _, h := range state.hosts {
		if h.Label == "Switch" {
			if h.Algo == nil || h.Algo.list != "aes256-ctr, hmac-sha2-256, aes192-ctr" {
				t.Fatalf("saved SSH policy lost its order or another category: %+v", h.Algo)
			}
			return
		}
	}
	t.Fatal("new host missing")
}

func TestHostAlgorithmPickerCanInspectAnExistingPolicyOnAShortWindow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	host := &state.hosts[0]
	const list = "aes256-ctr,ssh-ed25519   aes128-ctr"
	if !host.applyAlgo("custom", list) {
		t.Fatal("invalid fixture policy")
	}
	id := host.ID
	state.openEditHostID(id)
	state.editor.advancedOpen = true
	view := hostFilterContextView(t, state, gfx.Size{Width: 960, Height: 600})
	footer := hostFilterContextHit(t, view, hitDialogSubmit).Bounds
	group := state.messages.Tools.AlgoHostKeys
	focusFormLabel(t, state, view, group)
	clickFormLabel(t, view, gfx.RoleButton, group)
	names := sshconn.CompatibleAlgorithms().HostKeys
	focusFormLabel(t, state, view, names[len(names)-1])
	hit := hostFilterContextHit(t, view, view.Snapshot().Focused)
	if hit.Role != gfx.RoleCheckbox || hit.Bounds.Y+hit.Bounds.Height > footer.Y {
		t.Fatalf("last algorithm was clipped: %+v", hit)
	}
	focusFormLabel(t, state, view, group)
	clickFormLabel(t, view, gfx.RoleButton, group)
	if hostFilterContextHit(t, view, hitDialogSubmit).Bounds != footer {
		t.Fatal("opening an algorithm group moved the footer")
	}
	clickFormHit(t, view, hitDialogSubmit)
	got, ok := state.hostByID(id)
	if state.modal != modalNone || !ok || got.Algo == nil || got.Algo.list != list {
		t.Fatalf("viewing the picker changed the saved policy: %+v, error %q", got.Algo, state.dialogError)
	}
}

func TestHostAlgorithmPickerLeavesUnknownTypedNamesForValidation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.openHostDialog()
	state.editor.label.Insert("Switch")
	state.editor.address.Insert("switch.example.com")
	state.editor.advancedOpen = true
	state.editor.algoMode = algoCustom
	state.editor.algorithms.Insert("aes256-ctr, unsupported-name, aes256-ctr")
	view := hostFilterContextView(t, state, gfx.Size{Width: 1200, Height: 2400})
	clickFormLabel(t, view, gfx.RoleButton, state.messages.Tools.AlgoCiphers)
	clickFormLabel(t, view, gfx.RoleCheckbox, "aes256-ctr")
	clickFormLabel(t, view, gfx.RoleCheckbox, "aes192-ctr")
	if got := state.editor.algorithms.String(); got != "unsupported-name, aes192-ctr" {
		t.Fatalf("toggling normalized away an unknown name or left a duplicate: %q", got)
	}
	clickFormHit(t, view, hitDialogSubmit)
	if state.modal != modalNewHost || !strings.Contains(state.dialogError, "unsupported-name") {
		t.Fatalf("the invalid policy was not rejected: %q", state.dialogError)
	}
}
