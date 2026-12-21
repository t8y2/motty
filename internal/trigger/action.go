package trigger

// Action names are stable configuration values, independent of UI language.
type Action string

const (
	SendText         Action = "send_text"
	PostNotification Action = "notification"
	ShowAlert        Action = "alert"
	RingBell         Action = "bell"
	SetTitle         Action = "title"
	HighlightText    Action = "highlight_text"
	HighlightLine    Action = "highlight_line"
	MakeHyperlink    Action = "hyperlink"
	InjectData       Action = "inject_data"
	RunCommand       Action = "run_command"
	ReportDirectory  Action = "directory"
	StopProcessing   Action = "stop"
)

func Actions() []Action {
	return []Action{SendText, PostNotification, ShowAlert, RingBell, SetTitle, HighlightText,
		HighlightLine, MakeHyperlink, InjectData, RunCommand, ReportDirectory, StopProcessing}
}

func (a Action) Valid() bool {
	for _, candidate := range Actions() {
		if a == candidate {
			return true
		}
	}
	return false
}

func (a Action) NeedsParameter() bool { return a != RingBell && a != StopProcessing }

func (a Action) ITermClass() string {
	switch a {
	case SendText:
		return "SendTextTrigger"
	case PostNotification:
		return "iTermUserNotificationTrigger"
	case ShowAlert:
		return "AlertTrigger"
	case RingBell:
		return "BellTrigger"
	case SetTitle:
		return "iTermSetTitleTrigger"
	case HighlightText:
		return "HighlightTrigger"
	case HighlightLine:
		return "iTermHighlightLineTrigger"
	case MakeHyperlink:
		return "iTermHyperlinkTrigger"
	case InjectData:
		return "iTermInjectTrigger"
	case RunCommand:
		return "ScriptTrigger"
	case ReportDirectory:
		return "SetDirectoryTrigger"
	case StopProcessing:
		return "StopTrigger"
	}
	return ""
}

func ActionFromITerm(class string) Action {
	for _, action := range Actions() {
		if action.ITermClass() == class {
			return action
		}
	}
	return ""
}

// Kind preserves pre-action configurations, which always sent text.
func (r *Rule) Kind() Action {
	if r.Action == "" {
		return SendText
	}
	return r.Action
}
