//go:build windows

package localshell

import (
	"sync"

	"golang.org/x/sys/windows"
)

var (
	consoleQueryMu       sync.Mutex
	consoleFree          = windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole")
	consoleAttach        = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	consoleIgnoreHandler = windows.NewCallback(func(uint32) uintptr { return 1 })
)

// consoleInputCooked reports whether pid's console currently has line input
// enabled. ConPTY's console host then owns line editing (and the viewport
// reflow its cooked editor addresses). A raw-input program such as PSReadLine
// or a full-screen application clears line input and redraws the screen itself.
//
// A console's input mode is only visible while attached to that console, so
// the query briefly attaches this process to pid's console. The query is
// serialized, and a temporary control handler swallows console control events
// (such as Ctrl+C from the attached shell) for the short interval.
func consoleInputCooked(pid uint32, created uint64) bool {
	if now, ended := processStarted(pid); ended || now == 0 || now != created {
		return false
	}
	consoleQueryMu.Lock()
	defer consoleQueryMu.Unlock()
	if r, _, _ := setConsoleCtrlHandler.Call(consoleIgnoreHandler, 1); r == 0 {
		return false
	}
	defer setConsoleCtrlHandler.Call(consoleIgnoreHandler, 0)
	consoleFree.Call()
	r, _, _ := consoleAttach.Call(uintptr(pid))
	if r == 0 {
		return false
	}
	defer consoleFree.Call()
	input, err := windows.CreateFile(windows.StringToUTF16Ptr("CONIN$"),
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(input)
	var mode uint32
	if err := windows.GetConsoleMode(input, &mode); err != nil {
		return false
	}
	return mode&windows.ENABLE_LINE_INPUT != 0
}
