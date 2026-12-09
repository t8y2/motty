//go:build windows

package main

import (
	"log"
	"os"
	"os/exec"
	"runtime"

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
	kernelbase := winsys.NewLazySystemDLL("kernelbase.dll")
	for _, name := range []string{
		"SuspendThread",
		"GetThreadContext",
		"SetThreadContext",
		"ResumeThread",
	} {
		if code, ok := readProcBytes(kernelbase, name); ok && win32InlineHooked(runtime.GOARCH, code) {
			return true
		}
	}
	return false
}

func readProcBytes(dll *winsys.LazyDLL, name string) ([]byte, bool) {
	proc := dll.NewProc(name)
	if err := proc.Find(); err != nil {
		return nil, false
	}
	addr := proc.Addr()
	if addr == 0 {
		return nil, false
	}
	var buf [8]byte
	var read uintptr
	if err := winsys.ReadProcessMemory(winsys.CurrentProcess(), addr, &buf[0], uintptr(len(buf)), &read); err != nil {
		return nil, false
	}
	return buf[:read], true
}
