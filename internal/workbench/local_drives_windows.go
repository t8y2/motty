package workbench

import "golang.org/x/sys/windows"

func localDriveLetters() driveLetters {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return 0
	}
	return driveLetters(mask) & ((1 << driveLetterCount) - 1)
}
