//go:build windows

package main

import (
	"log"
	"os"
	"os/exec"
	"runtime"
	"unsafe"

	winsys "golang.org/x/sys/windows"
)

// relaunchWithoutAsyncPreempt works around a deadlock between Go's Windows
// asynchronous preemption (runtime.preemptM) and user-mode EDR/DLP hooks.
// runtime.preemptM suspends a target M with SuspendThread and then calls
// GetThreadContext, optionally SetThreadContext, and ResumeThread. When an
// injected DLL hooks one of those APIs and acquires an internal lock that the
// suspended thread happens to hold, preemptM blocks forever before resuming
// the target, leaving that thread suspended (SuspendCount=1) and stalling any
// other thread—including the UI thread—that later enters the same hook.
//
// When a hook is detected on the thread-control APIs used by preemptM and the
// caller has not explicitly configured asyncpreemptoff in GODEBUG, relaunch
// once with GODEBUG=asyncpreemptoff=1 so Go uses cooperative preemption only.
// Clean systems without hooks pay no relaunch cost.
func relaunchWithoutAsyncPreempt() bool {
	env := os.Environ()
	if hasGodebugKey(env, "asyncpreemptoff") {
		return false
	}
	if !preemptionAPIHooked() {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("motty: resolve executable for asyncpreemptoff relaunch: %v", err)
		return false
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = withAsyncPreemptOff(env)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		log.Printf("motty: relaunch with GODEBUG=%s: %v", asyncPreemptOffSetting, err)
		return false
	}
	return true
}

func preemptionAPIHooked() bool {
	ntdll := winsys.NewLazySystemDLL("ntdll.dll")
	kernelbase := winsys.NewLazySystemDLL("kernelbase.dll")
	kernel32 := winsys.NewLazySystemDLL("kernel32.dll")

	for _, name := range []string{
		"NtSuspendThread",
		"NtGetContextThread",
		"NtSetContextThread",
		"NtResumeThread",
	} {
		if code, ok := readProcBytes(ntdll, name); ok && ntSyscallHooked(runtime.GOARCH, code) {
			return true
		}
	}

	trustedMods := make(map[winsys.Handle]struct{}, 3)
	for _, dll := range []*winsys.LazyDLL{ntdll, kernelbase, kernel32} {
		if err := dll.Load(); err == nil {
			trustedMods[winsys.Handle(dll.Handle())] = struct{}{}
		}
	}
	getModHandleEx := kernel32.NewProc("GetModuleHandleExW")
	if err := getModHandleEx.Find(); err != nil {
		return false
	}
	trusted := func(addr uint64) bool {
		var mod winsys.Handle
		r1, _, _ := getModHandleEx.Call(
			winsys.GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS|winsys.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
			uintptr(addr),
			uintptr(unsafe.Pointer(&mod)),
		)
		if r1 == 0 {
			return false
		}
		_, ok := trustedMods[mod]
		return ok
	}

	checked := make(map[uint64]struct{}, 8)
	for _, dll := range []*winsys.LazyDLL{kernel32, kernelbase} {
		for _, name := range []string{
			"SuspendThread",
			"GetThreadContext",
			"SetThreadContext",
			"ResumeThread",
		} {
			proc := dll.NewProc(name)
			if err := proc.Find(); err != nil {
				continue
			}
			addr := uint64(proc.Addr())
			if addr == 0 {
				continue
			}
			if _, seen := checked[addr]; seen {
				continue
			}
			checked[addr] = struct{}{}
			if win32WrapperHooked(runtime.GOARCH, addr, readProcessBytes, trusted) {
				return true
			}
		}
	}
	return false
}

func readProcBytes(dll *winsys.LazyDLL, name string) ([]byte, bool) {
	proc := dll.NewProc(name)
	if err := proc.Find(); err != nil {
		return nil, false
	}
	addr := uint64(proc.Addr())
	if addr == 0 {
		return nil, false
	}
	var buf [8]byte
	n := readProcessBytes(addr, buf[:])
	if n == 0 {
		return nil, false
	}
	return buf[:n], true
}

func readProcessBytes(addr uint64, buf []byte) int {
	if addr == 0 || len(buf) == 0 {
		return 0
	}
	var read uintptr
	err := winsys.ReadProcessMemory(winsys.CurrentProcess(), uintptr(addr), &buf[0], uintptr(len(buf)), &read)
	if err != nil && read == 0 {
		return 0
	}
	return int(read)
}
