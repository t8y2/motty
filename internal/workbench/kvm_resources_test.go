package workbench

import (
	"errors"
	"strings"
	"testing"

	"motty/internal/kvm"
)

const kvmResourceDomain = `<domain><name>guest</name><uuid>11111111-2222-3333-4444-555555555555</uuid>
<memory unit="MiB">8192</memory><currentMemory unit="MiB">4096</currentMemory><vcpu>4</vcpu>
<cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`

func resourceBaseline(t *testing.T) kvm.Config {
	t.Helper()
	runner := &kvmStubRunner{outputs: []string{kvmResourceDomain}}
	c, err := kvm.Inspect(t.Context(), runner, kvm.VM{ID: "11111111-2222-3333-4444-555555555555", Name: "guest", State: "shut off", Source: kvm.Libvirt})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestKVMListSettingsOnlyChangesEditedFields(t *testing.T) {
	base := resourceBaseline(t)
	s, changed, err := kvmListSettings(base, "4", "8192", "", "8", "8192", "")
	if err != nil || !changed || s.VCPU != 8 || s.MaxVCPU != 8 || s.MemoryKiB != 4096*1024 || s.MaxMemoryKiB != 8192*1024 {
		t.Fatalf("cpu only: %+v changed=%t err=%v", s, changed, err)
	}
	s, changed, err = kvmListSettings(base, "4", "8192", "", "4", "1024", "")
	if err != nil || !changed || s.VCPU != 4 || s.Cores != 4 || s.MemoryKiB != 1024*1024 || s.MaxMemoryKiB != 1024*1024 {
		t.Fatalf("memory only: %+v changed=%t err=%v", s, changed, err)
	}
	s, changed, err = kvmListSettings(base, "4", "8192", "", "4", "8192", "")
	if err != nil || changed || s != base.Settings {
		t.Fatalf("no changes: %+v changed=%t err=%v", s, changed, err)
	}
}

func TestKVMListSettingsValidation(t *testing.T) {
	base := resourceBaseline(t)
	for _, tc := range []struct {
		cpu, mem string
		want     error
	}{
		{"", "8192", kvm.ErrCPURequired},
		{"abc", "8192", kvm.ErrCPUInteger},
		{"2.5", "8192", kvm.ErrCPUInteger},
		{"0", "8192", kvm.ErrCPURange},
		{"70000", "8192", kvm.ErrCPURange},
		{"4", "", kvm.ErrMemoryRequired},
		{"4", "abc", kvm.ErrMemoryNumber},
		{"4", "0", kvm.ErrMemoryRange},
		{"4", "-1", kvm.ErrMemoryRange},
	} {
		_, changed, err := kvmListSettings(base, "4", "8192", "", tc.cpu, tc.mem, "")
		if changed || !errors.Is(err, tc.want) {
			t.Errorf("cpu=%q mem=%q: changed=%t err=%v want %v", tc.cpu, tc.mem, changed, err, tc.want)
		}
	}
}

func TestKVMListDirtyDiscard(t *testing.T) {
	base := resourceBaseline(t)
	w := &kvmWindow{info: map[string]kvmRowInfo{kvmRowKey(base.VM): {baseline: base}}}
	r := w.listResources(base.VM)
	if r.originalCPU != "4" || r.originalMemory != "8192" || r.dirty() {
		t.Fatalf("initial: %+v", r)
	}
	r.cpu.SetText("8")
	if !r.dirty() || !r.cpuChanged() || r.memoryChanged() {
		t.Fatal("cpu edit not detected")
	}
	r.discard()
	if r.dirty() || r.cpu.Text() != "4" || r.memory.Text() != "8192" {
		t.Fatalf("discard: cpu=%q memory=%q", r.cpu.Text(), r.memory.Text())
	}
	r.memory.SetText("2048")
	if !r.memoryChanged() || r.cpuChanged() {
		t.Fatal("memory edit not detected")
	}
	r.note.SetText("备注")
	if !r.noteChanged() || !r.dirty() {
		t.Fatal("note edit not detected")
	}
	r.note.SetText(strings.Repeat("多", kvm.MaxNoteRunes+1))
	if !errors.Is(r.validate(), kvm.ErrNoteTooLong) {
		t.Fatalf("overlong note validation: %v", r.validate())
	}
	r.discard()
	if r.dirty() || r.note.Text() != "" || r.note.Invalid {
		t.Fatalf("discard note: %q invalid=%t", r.note.Text(), r.note.Invalid)
	}
}

func TestKVMRefreshPreservesDirtyEdits(t *testing.T) {
	base := resourceBaseline(t)
	other := kvm.VM{ID: "22222222-3333-4444-5555-666666666666", Name: "other", State: "running", Source: kvm.Libvirt, VCPU: 2, MaxMemoryKiB: 2 * 1024 * 1024}
	otherBase := kvm.Config{VM: other, Settings: kvm.Settings{
		Name: "other", VCPU: 2, MaxVCPU: 2, MemoryKiB: 2 * 1024 * 1024, MaxMemoryKiB: 2 * 1024 * 1024,
	}}
	w := &kvmWindow{
		rows: []kvm.VM{base.VM, other},
		info: map[string]kvmRowInfo{
			kvmRowKey(base.VM): {baseline: base},
			kvmRowKey(other):   {baseline: otherBase},
		},
	}
	draft := w.listResources(base.VM)
	draft.cpu.SetText("8")
	clean := w.listResources(other)
	selected := other
	w.selected = &selected
	w.list.Select(1)

	refreshedBase := base
	refreshedBase.Settings.VCPU, refreshedBase.Settings.MaxVCPU, refreshedBase.Settings.Cores = 2, 2, 2
	refreshedBase.VM.VCPU = 2
	refreshedOther := otherBase
	refreshedOther.Settings.VCPU, refreshedOther.Settings.MaxVCPU, refreshedOther.Settings.Cores = 4, 4, 4
	refreshedOther.VM.VCPU = 4
	w.applyRefresh([]kvm.VM{refreshedBase.VM, refreshedOther.VM}, map[string]kvmRowInfo{
		kvmRowKey(base.VM): {baseline: refreshedBase},
		kvmRowKey(other):   {baseline: refreshedOther},
	})
	if got := w.listResources(base.VM); got != draft || got.cpu.Text() != "8" || !got.dirty() {
		t.Fatalf("draft was not preserved: got=%p want=%p cpu=%q dirty=%t", got, draft, got.cpu.Text(), got.dirty())
	}
	if got := w.info[kvmRowKey(base.VM)].baseline.Settings.VCPU; got != 4 {
		t.Fatalf("dirty draft baseline changed to %d, want original 4", got)
	}
	if got := w.listResources(other); got == clean || got.originalCPU != "4" || got.dirty() {
		t.Fatalf("clean row was not refreshed: %+v originalCPU=%q dirty=%t", got, got.originalCPU, got.dirty())
	}
	if w.list.Selected() != 1 {
		t.Fatalf("selected row changed to %d", w.list.Selected())
	}
	w.applyRefresh([]kvm.VM{other}, map[string]kvmRowInfo{kvmRowKey(other): {baseline: refreshedOther}})
	if _, ok := w.resources[kvmRowKey(base.VM)]; ok {
		t.Fatal("draft for removed guest was kept")
	}
}

func TestKVMApplySavedPreservesOtherDraftsAndWritesMissingBaseline(t *testing.T) {
	base := resourceBaseline(t)
	other := kvm.VM{ID: "22222222-3333-4444-5555-666666666666", Name: "other", State: "shut off", Source: kvm.Libvirt, VCPU: 2, MaxMemoryKiB: 2 * 1024 * 1024}
	otherBase := kvm.Config{VM: other, Settings: kvm.Settings{
		Name: "other", VCPU: 2, MaxVCPU: 2, MemoryKiB: 2 * 1024 * 1024, MaxMemoryKiB: 2 * 1024 * 1024,
	}}
	w := &kvmWindow{
		rows: []kvm.VM{base.VM, other},
		info: map[string]kvmRowInfo{kvmRowKey(other): {baseline: otherBase}},
	}
	saved := base
	var err error
	saved.Settings, err = kvm.AdjustCPU(base, base.Settings, 8)
	if err != nil {
		t.Fatal(err)
	}
	saved.Settings.Description = "saved note"
	saved.VM.VCPU = 8
	otherDraft := w.listResources(other)
	otherDraft.memory.SetText("4096")

	w.applySaved(saved)
	info, ok := w.info[kvmRowKey(saved.VM)]
	if !ok || info.baseline.Settings.VCPU != 8 || info.baseline.Settings.Description != "saved note" {
		t.Fatalf("saved baseline missing: ok=%t info=%+v", ok, info)
	}
	r := w.listResources(saved.VM)
	if r.cpu.Text() != "8" || r.note.Text() != "saved note" || r.dirty() || w.vmNote(saved.VM) != "saved note" {
		t.Fatalf("saved row not refreshed: cpu=%q note=%q dirty=%t display=%q", r.cpu.Text(), r.note.Text(), r.dirty(), w.vmNote(saved.VM))
	}
	if got := w.listResources(other); got != otherDraft || !got.dirty() || got.memory.Text() != "4096" {
		t.Fatalf("other draft was lost: got=%p want=%p memory=%q dirty=%t", got, otherDraft, got.memory.Text(), got.dirty())
	}
}

func TestKVMListSettingsNote(t *testing.T) {
	base := resourceBaseline(t)
	note := "012345678901234567890123456789"
	s, changed, err := kvmListSettings(base, "4", "8192", "", "4", "8192", note)
	if err != nil || !changed || s.Description != note {
		t.Fatalf("30 chars: %+v changed=%t err=%v", s, changed, err)
	}
	_, changed, err = kvmListSettings(base, "4", "8192", "", "4", "8192", note+"x")
	if changed || !errors.Is(err, kvm.ErrNoteTooLong) {
		t.Fatalf("31 chars: changed=%t err=%v", changed, err)
	}
	chinese := "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十"
	if _, changed, err = kvmListSettings(base, "4", "8192", "", "4", "8192", chinese); err != nil || !changed {
		t.Fatalf("30 Chinese characters: changed=%t err=%v", changed, err)
	}
	if _, changed, err = kvmListSettings(base, "4", "8192", "", "4", "8192", chinese+"多"); !errors.Is(err, kvm.ErrNoteTooLong) {
		t.Fatalf("31 Chinese characters: changed=%t err=%v", changed, err)
	}
	overlong := strings.Repeat("x", kvm.MaxNoteRunes+1)
	baseOverlong := base
	baseOverlong.Settings.Description = overlong
	s, changed, err = kvmListSettings(baseOverlong, "4", "8192", overlong, "8", "8192", overlong)
	if err != nil || !changed || s.Description != overlong || s.VCPU != 8 {
		t.Fatalf("unchanged overlong description: %+v changed=%t err=%v", s, changed, err)
	}
	if _, changed, err = kvmListSettings(base, "4", "8192", overlong, "4", "8192", overlong+"y"); !errors.Is(err, kvm.ErrNoteTooLong) {
		t.Fatalf("edited overlong description: changed=%t err=%v", changed, err)
	}
}
