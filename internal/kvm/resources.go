package kvm

import "unicode/utf8"

// MaxNoteRunes bounds the short annotation shown in the KVM list.
const MaxNoteRunes = 30

// ValidNote keeps the list note short enough to display without overwhelming
// the table. Line breaks remain valid in the underlying description field.
func ValidNote(s string) bool {
	return ValidDescription(s) && utf8.RuneCountInString(s) <= MaxNoteRunes
}

// AdjustCPU grows or shrinks both the current and maximum vCPU count and keeps
// the XML topology consistent with the requested total. Existing socket and
// thread counts are preserved when they divide the new total; otherwise the
// vCPUs are represented as one socket with one thread.
func AdjustCPU(c Config, s Settings, cpus int) (Settings, error) {
	if cpus < 1 || cpus > 65535 {
		return Settings{}, ErrCPURange
	}
	s.VCPU, s.MaxVCPU = cpus, cpus
	if c.Source == Proxmox {
		s.Sockets, s.Cores, s.Threads = 1, cpus, 1
	} else if c.Settings.Sockets == 0 {
		s.Sockets, s.Cores, s.Threads = 0, 0, 0
	} else {
		factor := max(1, c.factor)
		sockets, threads := c.Settings.Sockets, c.Settings.Threads
		if sockets > 0 && threads > 0 && sockets*threads*factor > 0 && cpus%(sockets*threads*factor) == 0 {
			s.Sockets, s.Cores, s.Threads = sockets, cpus/(sockets*threads*factor), threads
		} else if cpus%factor == 0 {
			s.Sockets, s.Cores, s.Threads = 1, cpus/factor, 1
		} else {
			return Settings{}, ErrCPUTopology
		}
	}
	if !c.ValidCPU(s) {
		return Settings{}, ErrCPUTopology
	}
	return s, nil
}

// AdjustMemory sets the configured memory (MiB) for both current and maximum
// memory. Callers editing only CPU must leave both memory fields untouched.
func AdjustMemory(c Config, s Settings, memoryMiB uint64) (Settings, error) {
	if memoryMiB < 1 || memoryMiB >= 1<<34 {
		return Settings{}, ErrMemoryRange
	}
	return AdjustMemoryKiB(c, s, memoryMiB*1024)
}

func AdjustMemoryKiB(c Config, s Settings, kib uint64) (Settings, error) {
	if kib < 1 || kib >= 1<<54 {
		return Settings{}, ErrMemoryRange
	}
	s.MemoryKiB, s.MaxMemoryKiB = kib, kib
	if !c.ValidMemory(s) {
		return Settings{}, ErrMemoryRange
	}
	return s, nil
}
