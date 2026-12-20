package workbench

import "golang.org/x/sys/windows"

var getClipboardSequenceNumber = windows.NewLazySystemDLL("user32.dll").NewProc("GetClipboardSequenceNumber")

func systemClipboardSequence() uint32 {
	number, _, _ := getClipboardSequenceNumber.Call()
	return uint32(number)
}
