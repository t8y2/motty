//go:build !windows

package remotestats

// localWindowsRunner reports that this build cannot sample Windows natively:
// Windows APIs are only available in a Windows build.
func localWindowsRunner(runner Runner, seconds int, metrics Metrics) (Runner, bool) {
	return nil, false
}
