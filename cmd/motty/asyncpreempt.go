//go:build darwin || windows || linux

package main

import (
	"encoding/binary"
	"strings"
)

const asyncPreemptOffSetting = "asyncpreemptoff=1"

// hasGodebugKey reports whether env already sets key in GODEBUG (for example
// "asyncpreemptoff"), matching the variable name case-insensitively as Windows
// does. Respecting any existing setting keeps an explicit user choice and stops
// a relaunched process from relaunching again.
func hasGodebugKey(env []string, key string) bool {
	value, ok := lastEnvValue(env, "GODEBUG")
	if !ok {
		return false
	}
	for field := range strings.SplitSeq(value, ",") {
		name, _, hasEq := strings.Cut(field, "=")
		if hasEq && name == key {
			return true
		}
	}
	return false
}

// withAsyncPreemptOff returns a copy of env with asyncpreemptoff=1 added to
// GODEBUG, preserving any existing GODEBUG settings.
func withAsyncPreemptOff(env []string) []string {
	out := make([]string, 0, len(env)+1)
	found := false
	lastIdx := -1
	for i, entry := range env {
		name, _, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(name, "GODEBUG") {
			lastIdx = i
		}
	}
	for i, entry := range env {
		name, value, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(name, "GODEBUG") {
			if i != lastIdx {
				continue
			}
			found = true
			if value == "" {
				out = append(out, "GODEBUG="+asyncPreemptOffSetting)
			} else {
				out = append(out, "GODEBUG="+value+","+asyncPreemptOffSetting)
			}
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "GODEBUG="+asyncPreemptOffSetting)
	}
	return out
}

func lastEnvValue(env []string, key string) (string, bool) {
	var value string
	found := false
	for _, entry := range env {
		name, val, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(name, key) {
			value = val
			found = true
		}
	}
	return value, found
}

// ntSyscallHooked reports whether the leading bytes of a Windows ntdll.dll
// Nt* syscall stub have been patched away from the canonical syscall prologue.
// On amd64 every native stub begins with `mov r10, rcx; mov eax, <id>`
// (4C 8B D1 B8); on arm64 it begins with `svc #<id>; ret`.
func ntSyscallHooked(goarch string, code []byte) bool {
	switch goarch {
	case "amd64":
		if len(code) < 4 {
			return false
		}
		return code[0] != 0x4c || code[1] != 0x8b || code[2] != 0xd1 || code[3] != 0xb8
	case "arm64":
		if len(code) < 8 {
			return false
		}
		insn0 := binary.LittleEndian.Uint32(code[0:4])
		insn1 := binary.LittleEndian.Uint32(code[4:8])
		// svc #imm16 has fixed bits 0xD4000001 with mask 0xFFE0001F; ret is 0xD65F03C0.
		return (insn0&0xffe0001f) != 0xd4000001 || insn1 != 0xd65f03c0
	default:
		return false
	}
}

// win32InlineHooked reports whether the leading bytes of a kernelbase.dll
// Win32 wrapper begin with an unconditional relative jump (0xE9 or 0xEB), which
// normal kernelbase.dll prologues do not use but user-mode inline hooks do.
func win32InlineHooked(goarch string, code []byte) bool {
	if goarch != "amd64" || len(code) < 1 {
		return false
	}
	return code[0] == 0xe9 || code[0] == 0xeb
}
