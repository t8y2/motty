package workbench

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

func TestRussianLinkedNoteMessagesFollowWindow(t *testing.T) {
	state := &State{language: i18n.Russian}
	lib := noteLibrary{text: state.noteText}
	if got := noteLinkMessage(errLinkTooLarge, lib.localText); !strings.Contains(got, "1 МиБ") {
		t.Fatalf("linked note size warning = %q", got)
	}
	state.language = i18n.English
	if got := noteLinkMessage(errLinkTooLarge, lib.localText); !strings.Contains(got, "1 MiB") {
		t.Fatalf("linked note size warning after language change = %q", got)
	}
}

func TestRussianBastionProgress(t *testing.T) {
	state := &State{language: i18n.Russian}
	run := expectRun{plan: expectPlan{Steps: []expectStep{{}, {TOTP: true}}}, step: 1}
	for _, n := range []int{1, 2, 5, 11, 12, 13, 14, 21, 22, 25} {
		got := run.progressLabel(state.expectText(), time.Duration(n)*time.Second-time.Millisecond)
		if !strings.Contains(got, fmt.Sprintf("2/2 · Проверка запроса кода через %d с", n)) {
			t.Fatalf("TOTP countdown for %d seconds = %q", n, got)
		}
	}
}

func TestRussianPruneWarnings(t *testing.T) {
	state := &State{language: i18n.Russian, messages: i18n.For(i18n.Russian)}
	for target, detail := range map[remotetools.PruneTarget]string{
		remotetools.PruneStoppedContainers: "вне томов",
		remotetools.PruneUnusedImages:      "включая образы с тегами",
		remotetools.PruneUnusedVolumes:     "безвозвратно вместе с данными",
	} {
		if got := state.pruneConfirmDescription(target); !strings.Contains(got, detail) {
			t.Errorf("prune confirmation for %v omits %q: %q", target, detail, got)
		}
	}
	for _, opt := range state.pruneOptionCards() {
		if opt.target != remotetools.PruneUnusedVolumes {
			continue
		}
		title, hint := state.pruneCardText(opt)
		for _, label := range []string{title, opt.label} {
			if !strings.Contains(strings.ToLower(label), "неиспользуемые тома") {
				t.Errorf("volume prune scope unclear: %q", label)
			}
		}
		if !strings.Contains(hint, "именованные тома") || !strings.Contains(opt.desc, "именованные тома") || !strings.Contains(opt.desc, "версии") {
			t.Errorf("missing warning about named volumes across versions: %q / %q", hint, opt.desc)
		}
	}
	if got := state.remoteStatusLabel("other", "Server STATUS"); got != "Server STATUS" {
		t.Errorf("unknown server status rewritten as %q", got)
	}
}

func TestRussianRemoteLogFailurePreservesOutput(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.language, state.messages = i18n.Russian, i18n.For(i18n.Russian)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	const line = "No log file matches the pattern."
	view := &remoteLogView{buffer: &remoteLogBuffer{}, snapshot: remoteLogSnapshot{done: true, lines: []string{line}, err: errors.New("exit 1")}}
	if got, _, _, _ := state.remoteLogStatus(session, view); !strings.Contains(got, "шаблону") || view.snapshot.lines[0] != line {
		t.Fatalf("pre-stream status = %q, original = %q", got, view.snapshot.lines[0])
	}
	view.snapshot.ready = true
	if got, _, _, _ := state.remoteLogStatus(session, view); !strings.Contains(got, "exit 1") || strings.Contains(got, "шаблону") {
		t.Fatalf("log content treated as a status: %q", got)
	}
}

func TestRussianRoutingHistoryKeepsRuleNames(t *testing.T) {
	state := &State{language: i18n.Russian}
	const event = "manual fail timeout · auto fail timeout"
	if got := state.routeEventLabel(event); !strings.Contains(got, "Вручную") || !strings.HasSuffix(got, " · auto fail timeout") {
		t.Fatalf("routing event with a user-defined rule = %q", got)
	}
	state.language = i18n.English
	if got := state.routeEventLabel(event); got != event {
		t.Fatalf("original event = %q", got)
	}
}

func TestRussianSFTPApprovalDirectionAndReplacement(t *testing.T) {
	args := tools.TransferArgs{LocalPath: "C:/Temp/файл 100%.txt", RemotePath: "/tmp/Remote: data", Existing: "replace"}
	got := desktopSFTPApproval(i18n.Russian, args, true)
	for _, part := range []string{"Отправить", "На компьютере: " + args.LocalPath, "На сервере: " + args.RemotePath, "будет заменён"} {
		if !strings.Contains(got, part) {
			t.Fatalf("upload approval missing %q in %q", part, got)
		}
	}
	args.Existing = "fail"
	got = desktopSFTPApproval(i18n.Russian, args, false)
	if !strings.Contains(got, "Скачать") || !strings.Contains(got, "не будут перезаписаны") {
		t.Fatalf("non-overwriting download approval = %q", got)
	}
}
