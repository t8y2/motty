package workbench

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"motty/internal/kvm"
)

func parseKVMCPU(text string) (int, error) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return 0, kvm.ErrCPURequired
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, kvm.ErrCPUInteger
	}
	if n < 1 || n > 65535 {
		return 0, kvm.ErrCPURange
	}
	return n, nil
}

func parseKVMMemoryKiB(text string) (uint64, error) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return 0, kvm.ErrMemoryRequired
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, kvm.ErrMemoryNumber
	}
	if value <= 0 || value >= float64(uint64(1)<<34) {
		return 0, kvm.ErrMemoryRange
	}
	kib := value * 1024
	if kib < 1 || kib != math.Trunc(kib) || kib > float64(uint64(1)<<54) {
		return 0, kvm.ErrMemoryRange
	}
	return uint64(kib), nil
}

// kvmListSettings applies only the fields whose text changed from the values
// loaded at the start of editing. A CPU-only save therefore leaves libvirt's
// currentMemory and maximum memory untouched.
func kvmListSettings(base kvm.Config, originalCPU, originalMemory, originalNote, cpuText, memoryText, noteText string) (kvm.Settings, bool, error) {
	settings, changed := base.Settings, false
	if strings.TrimSpace(cpuText) != strings.TrimSpace(originalCPU) {
		cpus, err := parseKVMCPU(cpuText)
		if err != nil {
			return settings, false, err
		}
		settings, err = kvm.AdjustCPU(base, settings, cpus)
		if err != nil {
			return settings, false, err
		}
		changed = true
	}
	if strings.TrimSpace(memoryText) != strings.TrimSpace(originalMemory) {
		kib, err := parseKVMMemoryKiB(memoryText)
		if err != nil {
			return settings, false, err
		}
		settings, err = kvm.AdjustMemoryKiB(base, settings, kib)
		if err != nil {
			return settings, false, err
		}
		changed = true
	}
	if noteText != originalNote {
		if !kvm.ValidNote(noteText) {
			if utf8.RuneCountInString(noteText) > kvm.MaxNoteRunes {
				return settings, false, kvm.ErrNoteTooLong
			}
			return settings, false, kvm.ErrInvalidNotes
		}
		settings.Description = noteText
		changed = true
	}
	return settings, changed, nil
}

func (r *kvmListResources) cpuChanged() bool {
	return strings.TrimSpace(r.cpu.Text()) != strings.TrimSpace(r.originalCPU)
}

func (r *kvmListResources) memoryChanged() bool {
	return strings.TrimSpace(r.memory.Text()) != strings.TrimSpace(r.originalMemory)
}

func (r *kvmListResources) noteChanged() bool {
	return r.note.Text() != r.originalNote
}

func (r *kvmListResources) dirty() bool {
	return r.cpuChanged() || r.memoryChanged() || r.noteChanged()
}

func (r *kvmListResources) discard() {
	r.cpu.SetText(r.originalCPU)
	r.memory.SetText(r.originalMemory)
	r.note.SetText(r.originalNote)
	r.cpu.Invalid, r.memory.Invalid, r.note.Invalid = false, false, false
}

func (r *kvmListResources) validate() error {
	if r.cpuChanged() {
		if _, err := parseKVMCPU(r.cpu.Text()); err != nil {
			return err
		}
	}
	if r.memoryChanged() {
		if _, err := parseKVMMemoryKiB(r.memory.Text()); err != nil {
			return err
		}
	}
	if r.noteChanged() && !kvm.ValidNote(r.note.Text()) {
		if utf8.RuneCountInString(r.note.Text()) > kvm.MaxNoteRunes {
			return kvm.ErrNoteTooLong
		}
		return kvm.ErrInvalidNotes
	}
	return nil
}

func (r *kvmListResources) syncInvalid() {
	r.cpu.Invalid = r.cpuChanged() && func() bool {
		_, err := parseKVMCPU(r.cpu.Text())
		return err != nil
	}()
	r.memory.Invalid = r.memoryChanged() && func() bool {
		_, err := parseKVMMemoryKiB(r.memory.Text())
		return err != nil
	}()
	r.note.Invalid = r.noteChanged() && !kvm.ValidNote(r.note.Text())
}
