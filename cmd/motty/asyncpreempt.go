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

type memReader func(addr uint64, buf []byte) int
type trustedAddr func(addr uint64) bool

// win32WrapperHooked reports whether a Windows Win32 API entry point at addr
// redirects execution outside the trusted system DLLs (ntdll, kernelbase,
// kernel32). Following unconditional direct and indirect jumps (including
// x64 E9/EB, FF 25 / 48 FF 25, mov+jmp, push+ret, and arm64 B, LDR+BR,
// ADRP+LDR+BR) distinguishes legitimate kernel32 -> kernelbase IAT thunks and
// hotpatch stubs from third-party hooks that leave ntdll syscall stubs intact.
func win32WrapperHooked(goarch string, addr uint64, read memReader, trusted trustedAddr) bool {
	if addr == 0 || !trusted(addr) {
		return true
	}
	const maxHops = 4
	cur := addr
	for range maxHops {
		var code [16]byte
		n := read(cur, code[:])
		if n == 0 {
			return false
		}
		target, jumped := decodeJumpTarget(goarch, cur, code[:n], read)
		if !jumped {
			return false
		}
		if target == 0 || !trusted(target) || target == cur {
			return true
		}
		cur = target
	}
	return true
}

func decodeJumpTarget(goarch string, addr uint64, code []byte, read memReader) (uint64, bool) {
	switch goarch {
	case "amd64":
		return decodeAMD64JumpTarget(addr, code, read)
	case "arm64":
		return decodeARM64JumpTarget(addr, code, read)
	default:
		return 0, false
	}
}

func decodeAMD64JumpTarget(addr uint64, code []byte, read memReader) (uint64, bool) {
	if len(code) < 2 {
		return 0, false
	}
	switch {
	case code[0] == 0xeb:
		// jmp rel8 (e.g. hotpatch short jump EB F9 -> addr-5)
		rel := int64(int8(code[1]))
		return uint64(int64(addr) + 2 + rel), true
	case code[0] == 0xe9 && len(code) >= 5:
		// jmp rel32
		rel := int64(int32(binary.LittleEndian.Uint32(code[1:5])))
		return uint64(int64(addr) + 5 + rel), true
	case code[0] == 0xff && code[1] == 0x25 && len(code) >= 6:
		// jmp qword ptr [rip + disp32] (including 14-byte FF 25 00 00 00 00 <abs64>)
		disp := int64(int32(binary.LittleEndian.Uint32(code[2:6])))
		return readUint64(read, uint64(int64(addr)+6+disp))
	case code[0] == 0x48 && code[1] == 0xff && code[2] == 0x25 && len(code) >= 7:
		// rex.W jmp qword ptr [rip + disp32]
		disp := int64(int32(binary.LittleEndian.Uint32(code[3:7])))
		return readUint64(read, uint64(int64(addr)+7+disp))
	case code[0] == 0x48 && code[1] >= 0xb8 && code[1] <= 0xbf &&
		len(code) >= 12 && code[10] == 0xff && code[11] == 0xe0+(code[1]-0xb8):
		// mov rax..rdi, imm64; jmp rax..rdi
		return binary.LittleEndian.Uint64(code[2:10]), true
	case code[0] == 0x49 && code[1] >= 0xb8 && code[1] <= 0xbf &&
		len(code) >= 13 && code[10] == 0x41 && code[11] == 0xff && code[12] == 0xe0+(code[1]-0xb8):
		// mov r8..r15, imm64; jmp r8..r15
		return binary.LittleEndian.Uint64(code[2:10]), true
	case code[0] == 0x68 && len(code) >= 14 &&
		code[5] == 0xc7 && code[6] == 0x44 && code[7] == 0x24 && code[8] == 0x04 && code[13] == 0xc3:
		// push lo32; mov dword ptr [rsp+4], hi32; ret
		lo := uint64(binary.LittleEndian.Uint32(code[1:5]))
		hi := uint64(binary.LittleEndian.Uint32(code[9:13]))
		return (hi << 32) | lo, true
	default:
		return 0, false
	}
}

func decodeARM64JumpTarget(addr uint64, code []byte, read memReader) (uint64, bool) {
	if len(code) < 4 {
		return 0, false
	}
	insn0 := binary.LittleEndian.Uint32(code[0:4])
	if (insn0 & 0xfc000000) == 0x14000000 {
		// b <imm26>
		imm := int64(int32(insn0<<6) >> 6)
		return uint64(int64(addr) + (imm << 2)), true
	}
	if len(code) >= 8 {
		insn1 := binary.LittleEndian.Uint32(code[4:8])
		if (insn0&0xff000000) == 0x58000000 && (insn1&0xfffffc1f) == 0xd61f0000 {
			// ldr xt, #imm19; br xt
			rt := insn0 & 0x1f
			rn := (insn1 >> 5) & 0x1f
			if rt == rn {
				imm19 := int64(int32(insn0<<8) >> 13)
				return readUint64(read, uint64(int64(addr)+(imm19<<2)))
			}
		}
		if len(code) >= 12 {
			insn2 := binary.LittleEndian.Uint32(code[8:12])
			if (insn0&0x9f000000) == 0x90000000 &&
				(insn1&0xffc00000) == 0xf9400000 &&
				(insn2&0xfffffc1f) == 0xd61f0000 {
				// adrp xd, #page; ldr xd, [xd, #uimm12*8]; br xd
				rd := insn0 & 0x1f
				rn := (insn1 >> 5) & 0x1f
				rd2 := insn1 & 0x1f
				rn2 := (insn2 >> 5) & 0x1f
				if rd == rn && rd2 == rn2 {
					immlo := (insn0 >> 29) & 0x3
					immhi := (insn0 >> 5) & 0x7ffff
					imm21 := int64(int32(((immhi<<2)|immlo)<<11) >> 11)
					page := int64(addr&^0xfff) + (imm21 << 12)
					off := int64(((insn1 >> 10) & 0xfff) << 3)
					return readUint64(read, uint64(page+off))
				}
			}
		}
	}
	return 0, false
}

func readUint64(read memReader, addr uint64) (uint64, bool) {
	var ptr [8]byte
	if read(addr, ptr[:]) < 8 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(ptr[:]), true
}
