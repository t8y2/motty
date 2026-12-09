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

func TestWin32InlineHooked(t *testing.T) {
	// Normal kernelbase.dll prologue: sub rsp, 0x28
	if win32InlineHooked("amd64", []byte{0x48, 0x83, 0xec, 0x28}) {
		t.Fatal("normal kernelbase prologue reported as hooked")
	}
	if !win32InlineHooked("amd64", []byte{0xe9, 0x10, 0x20, 0x30, 0x40}) {
		t.Fatal("jmp rel32 inline hook not detected")
	}
	if !win32InlineHooked("amd64", []byte{0xeb, 0x08}) {
		t.Fatal("jmp rel8 inline hook not detected")
	}
}
