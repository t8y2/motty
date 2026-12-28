package workbench

// writeClipboardText starts the write inside the input gesture. Only an
// accepted write may clear the selection or show a success indicator.
// Browsers report access errors in a common notice; desktop actions keep
// their own failure feedback (by default the status line).
func (state *State) writeClipboardText(value string, copied func(), desktopFailure func(error)) {
	if write := state.options.SetClipboardTextAsync; write != nil {
		finish := func(err error) {
			if err != nil {
				state.showActionFailure(state.messages.MenuCopy, err, state.messages.ActionFeedback.WebClipboardFailed)
				return
			}
			if copied != nil {
				copied()
				state.invalidateWindow()
			}
		}
		if err := write(value, finish); err != nil {
			finish(err)
		}
		return
	}
	if err := state.options.SetClipboardText(value); err != nil {
		if desktopFailure != nil {
			desktopFailure(err)
		} else {
			state.status = err.Error()
		}
		return
	}
	if copied != nil {
		copied()
	}
}
