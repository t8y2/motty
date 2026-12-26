package workbench

import (
	"errors"
	"testing"

	"motty/internal/kvm"
)

func TestKVMValidationMessages(t *testing.T) {
	state, _, _, _ := liveSession(t)
	w := &kvmWindow{owner: state}
	m := state.messages.KVM
	for _, tc := range []struct {
		err  error
		want string
	}{
		{kvm.ErrCPURequired, m.CPURequired},
		{kvm.ErrCPUInteger, m.CPUInteger},
		{kvm.ErrCPURange, m.CPURange},
		{kvm.ErrCPUTopology, m.CPUTopology},
		{kvm.ErrMemoryRequired, m.MemoryRequired},
		{kvm.ErrMemoryNumber, m.MemoryNumber},
		{kvm.ErrMemoryRange, m.MemoryRange},
		{kvm.ErrInvalidCPU, m.BadCPU},
		{kvm.ErrInvalidMemory, m.BadMemory},
		{kvm.ErrInvalidName, m.BadName},
		{kvm.ErrInvalid, m.InvalidConfiguration},
	} {
		w.err = tc.err
		if got := w.failure(); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestKVMListResourceInvalidState(t *testing.T) {
	base := resourceBaseline(t)
	w := &kvmWindow{info: map[string]kvmRowInfo{kvmRowKey(base.VM): {baseline: base}}}
	r := w.listResources(base.VM)
	r.cpu.SetText("")
	r.memory.SetText("0")
	if !errors.Is(r.validate(), kvm.ErrCPURequired) {
		t.Fatalf("cpu validate: %v", r.validate())
	}
	r.syncInvalid()
	if !r.cpu.Invalid || !r.memory.Invalid {
		t.Fatalf("invalid flags: cpu=%t memory=%t", r.cpu.Invalid, r.memory.Invalid)
	}
	r.discard()
	r.syncInvalid()
	if r.cpu.Invalid || r.memory.Invalid || r.dirty() {
		t.Fatalf("discard left state: cpu=%t memory=%t dirty=%t", r.cpu.Invalid, r.memory.Invalid, r.dirty())
	}
}
