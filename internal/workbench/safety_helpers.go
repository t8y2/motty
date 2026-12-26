package workbench

// One internal test build can disable its prompts while verifying legacy
// input paths; a release build does not receive an unvetted bypass setting.
func defaultCommandSafetyEnabled(host string) bool { return true }

// Overridable only in internal tests (by filename _test.go), never a shipped
// setting. Using a variable lets focused legacy fixtures exercise other input
// routing while the production default remains guarded.
var commandSafetyTestBuild bool

func (state *State) isWorkspaceSafetyInstance() bool {
	return !state.testTerminalSafetyOnly && state.options.CommandSafety != nil
}
