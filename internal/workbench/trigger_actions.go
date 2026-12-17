package workbench

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui"
	"motty/internal/term"
	"motty/internal/trigger"
)

var hitTriggerAlertClose = tree.ID(triggerHits, "alert-close")

type triggerAlert struct{ Name, Body string }

func (state *State) triggerActionName(action trigger.Action) string {
	m := state.messages.Triggers
	switch action {
	case trigger.SendText:
		return m.SendText
	case trigger.PostNotification:
		return m.Notification
	case trigger.ShowAlert:
		return m.Alert
	case trigger.RingBell:
		return m.Bell
	case trigger.SetTitle:
		return m.Title
	case trigger.HighlightText:
		return m.HighlightText
	case trigger.HighlightLine:
		return m.HighlightLine
	case trigger.MakeHyperlink:
		return m.Hyperlink
	case trigger.InjectData:
		return m.Inject
	case trigger.RunCommand:
		return m.RunCommand
	case trigger.ReportDirectory:
		return m.Directory
	case trigger.StopProcessing:
		return m.Stop
	}
	return string(action)
}

func (state *State) triggerActionHint(action trigger.Action) string {
	m := state.messages.Triggers
	switch action {
	case trigger.SendText:
		return m.SendHint
	case trigger.PostNotification:
		return m.NotificationHint
	case trigger.ShowAlert:
		return m.AlertHint
	case trigger.RingBell:
		return m.BellHint
	case trigger.SetTitle:
		return m.TitleHint
	case trigger.HighlightText, trigger.HighlightLine:
		return m.ColorHint
	case trigger.MakeHyperlink:
		return m.LinkHint
	case trigger.InjectData:
		return m.InjectHint
	case trigger.RunCommand:
		return m.CommandHint
	case trigger.ReportDirectory:
		return m.DirectoryHint
	case trigger.StopProcessing:
		return m.StopHint
	}
	return ""
}

func (state *State) performTriggerAction(session *Session, match trigger.Match, parameter string) error {
	t := session.term
	payload, err := match.Expand(parameter)
	if err != nil {
		return err
	}
	value := string(payload)
	switch match.Rule.Kind() {
	case trigger.SendText:
		if len(payload) == 0 || !t.sendSecret(payload) {
			return errors.New("terminal refused input")
		}
	case trigger.PostNotification:
		return state.deliverTerminalNotification(session.ID, term.Notification{Title: match.Rule.Name, Body: value})
	case trigger.ShowAlert:
		if len(state.triggers.alerts) >= 16 {
			return errors.New("trigger alert queue is full")
		}
		state.triggers.alerts = append(state.triggers.alerts, triggerAlert{Name: match.Rule.Name, Body: value})
		state.showNextTriggerAlert()
	case trigger.RingBell:
		state.terminalBell(session.ID)
	case trigger.SetTitle:
		t.screen.SetTitle(value)
		t.triggerTitle = strings.TrimSpace(t.screen.Title())
	case trigger.HighlightText, trigger.HighlightLine, trigger.MakeHyperlink:
		decoration := term.Decoration{WholeLine: match.Rule.Kind() == trigger.HighlightLine}
		if match.Rule.Kind() == trigger.MakeHyperlink {
			if !trigger.ValidHyperlink(value) {
				return errors.New("invalid hyperlink")
			}
			decoration.Hyperlink = value
		} else {
			colors, err := trigger.ParseColors(match.Rule.Kind(), value)
			if err != nil {
				return err
			}
			convert := func(rgb *[3]uint8) *term.Color {
				if rgb == nil {
					return nil
				}
				color := term.RGB(rgb[0], rgb[1], rgb[2])
				return &color
			}
			decoration.Foreground, decoration.Background = convert(colors.Foreground), convert(colors.Background)
		}
		if len(match.Captures) < 2 || !t.screen.DecorateLogical(match.Logical, match.Line, match.Captures[0], match.Captures[1], decoration) {
			return errors.New("matched text is no longer retained")
		}
	case trigger.InjectData:
		// Feed the display directly. The remote-output observer is absent here,
		// so injected control sequences cannot recursively trigger more rules.
		t.writeScreen(payload)
	case trigger.RunCommand:
		return state.startTriggerCommand(match.Rule.Name, value)
	case trigger.ReportDirectory:
		if session.isLocal() {
			if !validLocalDirectory(value) {
				return errors.New("invalid local directory")
			}
		} else if !validSyncDirectory(value) {
			return errors.New("invalid remote directory")
		}
		// An explicit trigger can report a directory when shell integration is
		// unavailable. It supplies metadata without typing a cd command.
		t.reportedDirectory = term.Cwd{Host: session.endpoint.Host, Path: value}
		if session.isLocal() {
			session.localDirectory = value
		} else if session.hasServer() {
			session.startDirectory = value
		}
		state.terminalDirectoryDirty = true
		if !state.sftpFollowOff && session.canBrowseFiles() {
			t.followPath, t.followSeq = value, t.followSeq+1
		}
	default:
		return errors.New("unsupported trigger action")
	}
	return nil
}

func (state *State) showNextTriggerAlert() {
	if state.modal != modalNone || state.appAccessBlocked() || len(state.triggers.alerts) == 0 {
		return
	}
	state.triggers.alert = state.triggers.alerts[0]
	copy(state.triggers.alerts, state.triggers.alerts[1:])
	state.triggers.alerts[len(state.triggers.alerts)-1] = triggerAlert{}
	state.triggers.alerts = state.triggers.alerts[:len(state.triggers.alerts)-1]
	state.modal = modalTriggerAlert
}

func (state *State) declareTriggerAlert() {
	alert := state.triggers.alert
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 560, "", 160)
	dialog := ui.Dialog(ui.DialogSpec{Title: alert.Name, Width: 560, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitTriggerAlertClose, InitialFocusID: hitTriggerAlertClose})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().Children(func() {
			ui.Wrap(alert.Body).FontSize(metrics.FontSizeM).Color(state.pal.text).LineHeight(22)
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitTriggerAlertClose, Label: state.messages.RuleManagement.Close, Variant: components.ButtonPrimary})
	})
}

func (state *State) triggerActionFailed(rule *trigger.Rule, err error) {
	state.status = fmt.Sprintf(state.messages.Triggers.FailedFmt, rule.Name)
	if err != nil {
		state.status += " " + err.Error()
	}
}
