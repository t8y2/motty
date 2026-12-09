//go:build darwin || windows || linux

package main

import (
	"encoding/binary"
	"slices"
	"testing"
)

func TestHasGodebugKey(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want bool
	}{
		{name: "unset", env: []string{"PATH=/usr/bin"}, want: false},
		{name: "other keys", env: []string{"GODEBUG=gctrace=1,schedtrace=1000"}, want: false},
		{name: "set to 1", env: []string{"GODEBUG=asyncpreemptoff=1"}, want: true},
		{name: "set to 0 respects explicit override", env: []string{"GODEBUG=gctrace=1,asyncpreemptoff=0"}, want: true},
		{name: "case insensitive env name", env: []string{"GoDebug=asyncpreemptoff=1"}, want: true},
		{name: "later entry wins", env: []string{"GODEBUG=asyncpreemptoff=1", "godebug=gctrace=1"}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hasGodebugKey(test.env, "asyncpreemptoff"); got != test.want {
				t.Fatalf("hasGodebugKey(%v) = %v, want %v", test.env, got, test.want)
			}
		})
	}
}

func TestWithAsyncPreemptOff(t *testing.T) {
	t.Run("adds GODEBUG when absent", func(t *testing.T) {
		got := withAsyncPreemptOff([]string{"FOO=bar"})
		want := []string{"FOO=bar", "GODEBUG=asyncpreemptoff=1"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("appends to existing GODEBUG", func(t *testing.T) {
		got := withAsyncPreemptOff([]string{"FOO=bar", "godebug=gctrace=1"})
		want := []string{"FOO=bar", "GODEBUG=gctrace=1,asyncpreemptoff=1"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("replaces empty GODEBUG", func(t *testing.T) {
		got := withAsyncPreemptOff([]string{"GODEBUG="})
		want := []string{"GODEBUG=asyncpreemptoff=1"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("deduplicates case-variant GODEBUG entries", func(t *testing.T) {
		got := withAsyncPreemptOff([]string{"godebug=old=1", "GODEBUG=new=1"})
		want := []string{"GODEBUG=new=1,asyncpreemptoff=1"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}

func TestNtSyscallHooked(t *testing.T) {
	// Clean Windows amd64 Nt* stub: mov r10, rcx; mov eax, 0x52
	cleanAMD64 := []byte{0x4c, 0x8b, 0xd1, 0xb8, 0x52, 0x00, 0x00, 0x00}
	if ntSyscallHooked("amd64", cleanAMD64) {
		t.Fatal("clean amd64 ntdll stub reported as hooked")
	}
	// Inline jmp rel32 hook
	hookedAMD64 := []byte{0xe9, 0x11, 0x22, 0x33, 0x44, 0x00, 0x00, 0x00}
	if !ntSyscallHooked("amd64", hookedAMD64) {
		t.Fatal("hooked amd64 ntdll stub not detected")
	}

	// Clean Windows arm64 Nt* stub: svc #0x52; ret
	cleanARM64 := make([]byte, 8)
	binary.LittleEndian.PutUint32(cleanARM64[0:4], 0xd4000001|(0x52<<5))
	binary.LittleEndian.PutUint32(cleanARM64[4:8], 0xd65f03c0)
	if ntSyscallHooked("arm64", cleanARM64) {
		t.Fatal("clean arm64 ntdll stub reported as hooked")
	}
	// Inline branch hook on arm64 (b <offset>)
	hookedARM64 := make([]byte, 8)
	binary.LittleEndian.PutUint32(hookedARM64[0:4], 0x14000100)
	binary.LittleEndian.PutUint32(hookedARM64[4:8], 0xd65f03c0)
	if !ntSyscallHooked("arm64", hookedARM64) {
		t.Fatal("hooked arm64 ntdll stub not detected")
	}
}

func TestWin32WrapperHooked(t *testing.T) {
	const (
		kernel32Base   uint64 = 0x7ffb_1000_0000
		kernelbaseBase uint64 = 0x7ffb_2000_0000
		edrBase        uint64 = 0x7ffb_3582_0000
	)
	trusted := func(addr uint64) bool {
		return (addr >= kernel32Base && addr < kernel32Base+0x10000) ||
			(addr >= kernelbaseBase && addr < kernelbaseBase+0x10000)
	}
	makeMem := func(regions map[uint64][]byte) memReader {
		return func(addr uint64, buf []byte) int {
			for base, data := range regions {
				if addr >= base && addr < base+uint64(len(data)) {
					return copy(buf, data[addr-base:])
				}
			}
			return 0
		}
	}
	putU64 := func(v uint64) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint64(b, v)
		return b
	}

	t.Run("amd64 normal kernelbase prologue", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		mem := makeMem(map[uint64][]byte{
			entry: {0x48, 0x83, 0xec, 0x28, 0x48, 0x89, 0x5c, 0x24, 0x08},
		})
		if win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("normal kernelbase prologue reported as hooked")
		}
	})

	t.Run("amd64 legitimate kernel32 to kernelbase FF 25 IAT thunk", func(t *testing.T) {
		k32Entry := kernel32Base + 0x1000
		iatSlot := kernel32Base + 0x5000
		kbEntry := kernelbaseBase + 0x2000
		stub := []byte{0x48, 0xff, 0x25, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(stub[3:7], uint32(int32(iatSlot-(k32Entry+7))))
		mem := makeMem(map[uint64][]byte{
			k32Entry: stub,
			iatSlot:  putU64(kbEntry),
			kbEntry:  {0x48, 0x83, 0xec, 0x28},
		})
		if win32WrapperHooked("amd64", k32Entry, mem, trusted) {
			t.Fatal("legitimate kernel32 -> kernelbase IAT thunk reported as hooked")
		}
	})

	t.Run("amd64 FF 25 00 00 00 00 absolute indirect inline hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		hook := append([]byte{0xff, 0x25, 0x00, 0x00, 0x00, 0x00}, putU64(edrBase+0x1234)...)
		mem := makeMem(map[uint64][]byte{entry: hook})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("FF 25 00 00 00 00 absolute indirect hook not detected")
		}
	})

	t.Run("amd64 FF 25 rip-relative indirect hook via pointer table", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		ptrSlot := kernelbaseBase + 0x1040
		hook := []byte{0xff, 0x25, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(hook[2:6], uint32(int32(ptrSlot-(entry+6))))
		mem := makeMem(map[uint64][]byte{
			entry:   hook,
			ptrSlot: putU64(edrBase + 0x5678),
		})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("FF 25 rip-relative indirect hook not detected")
		}
	})

	t.Run("amd64 hooked kernel32 IAT thunk", func(t *testing.T) {
		k32Entry := kernel32Base + 0x1000
		iatSlot := kernel32Base + 0x5000
		stub := []byte{0x48, 0xff, 0x25, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(stub[3:7], uint32(int32(iatSlot-(k32Entry+7))))
		mem := makeMem(map[uint64][]byte{
			k32Entry: stub,
			iatSlot:  putU64(edrBase + 0x2000),
		})
		if !win32WrapperHooked("amd64", k32Entry, mem, trusted) {
			t.Fatal("hooked kernel32 IAT thunk not detected")
		}
	})

	t.Run("amd64 kernel32 thunk forwarding to FF 25 hooked kernelbase", func(t *testing.T) {
		k32Entry := kernel32Base + 0x1000
		iatSlot := kernel32Base + 0x5000
		kbEntry := kernelbaseBase + 0x2000
		stub := []byte{0x48, 0xff, 0x25, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(stub[3:7], uint32(int32(iatSlot-(k32Entry+7))))
		kbHook := append([]byte{0xff, 0x25, 0x00, 0x00, 0x00, 0x00}, putU64(edrBase+0x3000)...)
		mem := makeMem(map[uint64][]byte{
			k32Entry: stub,
			iatSlot:  putU64(kbEntry),
			kbEntry:  kbHook,
		})
		if !win32WrapperHooked("amd64", k32Entry, mem, trusted) {
			t.Fatal("kernel32 thunk into hooked kernelbase not detected")
		}
	})

	t.Run("amd64 E9 rel32 inline hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		trampoline := kernelbaseBase + 0x20000 // outside trusted image range
		hook := []byte{0xe9, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(hook[1:5], uint32(int32(trampoline-(entry+5))))
		mem := makeMem(map[uint64][]byte{entry: hook})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("E9 rel32 inline hook not detected")
		}
	})

	t.Run("amd64 EB F9 hotpatch into E9 hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1005
		pre := entry - 5
		trampoline := kernelbaseBase + 0x20000
		region := make([]byte, 7)
		region[0] = 0xe9
		binary.LittleEndian.PutUint32(region[1:5], uint32(int32(trampoline-(pre+5))))
		region[5] = 0xeb
		region[6] = 0xf9 // -7 -> entry + 2 - 7 = pre
		mem := makeMem(map[uint64][]byte{pre: region})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("EB F9 hotpatch hook not detected")
		}
	})

	t.Run("amd64 mov rax imm64 jmp rax hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		hook := append([]byte{0x48, 0xb8}, putU64(edrBase+0x900)...)
		hook = append(hook, 0xff, 0xe0)
		mem := makeMem(map[uint64][]byte{entry: hook})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("mov rax; jmp rax hook not detected")
		}
	})

	t.Run("amd64 push+ret hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		target := edrBase + 0x420
		hook := []byte{0x68, 0, 0, 0, 0, 0xc7, 0x44, 0x24, 0x04, 0, 0, 0, 0, 0xc3}
		binary.LittleEndian.PutUint32(hook[1:5], uint32(target))
		binary.LittleEndian.PutUint32(hook[9:13], uint32(target>>32))
		mem := makeMem(map[uint64][]byte{entry: hook})
		if !win32WrapperHooked("amd64", entry, mem, trusted) {
			t.Fatal("push+ret hook not detected")
		}
	})

	t.Run("arm64 ldr+br inline hook", func(t *testing.T) {
		entry := kernelbaseBase + 0x1000
		hook := make([]byte, 16)
		// ldr x16, #8; br x16; .quad edrBase+0x100
		binary.LittleEndian.PutUint32(hook[0:4], 0x58000000|(2<<5)|16)
		binary.LittleEndian.PutUint32(hook[4:8], 0xd61f0000|(16<<5))
		binary.LittleEndian.PutUint64(hook[8:16], edrBase+0x100)
		mem := makeMem(map[uint64][]byte{entry: hook})
		if !win32WrapperHooked("arm64", entry, mem, trusted) {
			t.Fatal("arm64 ldr+br hook not detected")
		}
	})

	t.Run("arm64 legitimate adrp+ldr+br IAT thunk", func(t *testing.T) {
		k32Entry := kernel32Base + 0x1000
		iatSlot := kernel32Base + 0x3010
		kbEntry := kernelbaseBase + 0x2000
		// adrp x16, +2 pages (0x2000); ldr x16, [x16, #0x10]; br x16
		imm21 := uint32(2)
		adrp := uint32(0x90000000) | ((imm21 & 3) << 29) | (((imm21 >> 2) & 0x7ffff) << 5) | 16
		ldr := uint32(0xf9400000) | ((0x10 / 8) << 10) | (16 << 5) | 16
		br := uint32(0xd61f0000) | (16 << 5)
		stub := make([]byte, 12)
		binary.LittleEndian.PutUint32(stub[0:4], adrp)
		binary.LittleEndian.PutUint32(stub[4:8], ldr)
		binary.LittleEndian.PutUint32(stub[8:12], br)
		kbPrologue := make([]byte, 8)
		binary.LittleEndian.PutUint32(kbPrologue[0:4], 0xa9bf7bfd) // stp x29, x30, [sp, #-16]!
		binary.LittleEndian.PutUint32(kbPrologue[4:8], 0x910003fd) // mov x29, sp
		mem := makeMem(map[uint64][]byte{
			k32Entry: stub,
			iatSlot:  putU64(kbEntry),
			kbEntry:  kbPrologue,
		})
		if win32WrapperHooked("arm64", k32Entry, mem, trusted) {
			t.Fatal("legitimate arm64 adrp+ldr+br IAT thunk reported as hooked")
		}
	})
}
