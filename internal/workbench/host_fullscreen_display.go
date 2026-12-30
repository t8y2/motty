package workbench

import (
	"fmt"

	"github.com/vivaui/viva/ui"
)

type fullscreenDisplayChoice struct {
	id                    string
	all                   bool
	number, width, height int
}

// Take one snapshot per editor so a display change cannot reorder an open
// dropdown. Entering fullscreen resolves the saved ID against the live desktop.
func (state *State) showFullscreenDisplayChoice() bool {
	editor := &state.editor
	form := &editor.form
	if form.fullscreenDisplays == nil {
		form.fullscreenDisplays = []fullscreenDisplayChoice{{}, {all: true}}
		if list := state.winChrome.monitors; list != nil {
			monitors, err := list()
			if err == nil && len(monitors) > 1 {
				for i, monitor := range monitors {
					if monitor.ID != "" {
						form.fullscreenDisplays = append(form.fullscreenDisplays, fullscreenDisplayChoice{
							id: monitor.ID, number: i + 1, width: monitor.Width, height: monitor.Height,
						})
					}
				}
			}
		}
	}
	return len(form.fullscreenDisplays) > 2 || editor.fullscreenMonitor != ""
}

func (state *State) declareFullscreenDisplayChoice(body *hostVNCRowsBody) {
	editor, m := &state.editor, state.messages.Desktop
	choices := editor.form.fullscreenDisplays
	body.fullscreenDisplayChoice = fullscreenDisplayChoice{id: editor.fullscreenMonitor, all: editor.allMonitors}
	for _, choice := range choices {
		if choice.id == editor.fullscreenMonitor && choice.all == editor.allMonitors {
			body.fullscreenDisplayChoice = choice
			break
		}
	}
	label := func(choice fullscreenDisplayChoice) string {
		switch {
		case choice.all:
			return m.FullscreenAllDisplays
		case choice.id == "":
			return m.FullscreenCurrentDisplay
		default:
			return fmt.Sprintf("%s (%d × %d)", fmt.Sprintf(m.DisplayFmt, choice.number), choice.width, choice.height)
		}
	}
	ui.FormField(&body.fullscreenDisplayField, m.FullscreenDisplay).FillWidth().Height(hostFormRowHeight).Children(func() {
		body.fullscreenDisplay = ui.Select(&body.fullscreenDisplayChoice, choices, label, ui.WithID(hitDialogFullscreenDisplay)).
			Label(m.FullscreenDisplay).Placeholder(m.FullscreenDisconnectedDisplay)
		if body.fullscreenDisplay.Changed() {
			editor.allMonitors = body.fullscreenDisplayChoice.all
			editor.fullscreenMonitor = body.fullscreenDisplayChoice.id
			state.dialogError = ""
		}
	})
}
