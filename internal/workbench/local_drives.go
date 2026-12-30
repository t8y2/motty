package workbench

const driveLetterCount = 26

// A set of Windows drive letters, with bit zero for A as in GetLogicalDrives.
// The host file stores only the selected letters, in alphabetical order.
type driveLetters uint32

func parseDriveLetters(s string) driveLetters {
	var drives driveLetters
	for i := range len(s) {
		if s[i] < 'A' || s[i] > 'Z' || i > 0 && s[i] <= s[i-1] {
			return 0
		}
		drives |= 1 << (s[i] - 'A')
	}
	return drives
}

func (drives driveLetters) letters() string {
	var letters [driveLetterCount]byte
	n := 0
	for i := range driveLetterCount {
		if drives&(1<<i) != 0 {
			letters[n] = 'A' + byte(i)
			n++
		}
	}
	return string(letters[:n])
}
