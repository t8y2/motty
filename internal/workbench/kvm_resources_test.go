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
