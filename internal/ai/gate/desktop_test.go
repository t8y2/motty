package gate

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// desktopBackend is a backend with one remote desktop that records what it was
// asked to do.
type desktopBackend struct {
	*fakeBackend
	shots, acts atomic.Int32
}

func (b *desktopBackend) DesktopScreenshot(_ context.Context, args tools.DesktopScreenshotArgs) (DesktopCapture, error) {
	b.shots.Add(1)
	return DesktopCapture{Image: Image{MediaType: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}}, Protocol: "VNC",
		Width: 1920, Height: 1080, ImageWidth: 1280, ImageHeight: 720, Region: args.Region}, nil
}

func (b *desktopBackend) DesktopAct(_ context.Context, args tools.DesktopActArgs) (DesktopActResult, error) {
	b.acts.Add(1)
	return DesktopActResult{Completed: len(args.Actions)}, nil
}

// askCounter is an approver that says yes and counts the questions.
func askCounter(asked *atomic.Int32) Approver {
	return func(context.Context, Request) (bool, string, error) {
		asked.Add(1)
		return true, "", nil
	}
}

func TestTheScreenOfADesktopIsSentOnlyAfterTheUserAgrees(t *testing.T) {
	ctx := context.Background()
	backend := &desktopBackend{fakeBackend: &fakeBackend{}}
	var asked atomic.Int32
	g := Gate{Backend: backend, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low}, Mode: ModeAsk, Approver: askCounter(&asked), Consent: NewConsent()}
	for range 2 {
		result := g.Run(ctx, tools.NameDesktopScreenshot, []byte(`{"session":"1"}`))
		if result.IsError || len(result.Images) != 1 || !strings.Contains(result.Text, "1920x1080") {
			t.Fatalf("screenshot = %+v", result)
		}
	}
	if asked.Load() != 1 || backend.shots.Load() != 2 {
		t.Fatalf("asked %d times for %d screenshots; want one question for the desktop", asked.Load(), backend.shots.Load())
	}
	// Another desktop is another question.
	g.Run(ctx, tools.NameDesktopScreenshot, []byte(`{"session":"2"}`))
	if asked.Load() != 2 {
		t.Fatal("agreeing for one desktop let another one's screen out")
	}

	declined := Gate{Backend: backend, Mode: ModeAsk, Consent: NewConsent(), Approver: func(context.Context, Request) (bool, string, error) { return false, "", nil }}
	if result := declined.Run(ctx, tools.NameDesktopScreenshot, []byte(`{}`)); !result.Denied || len(result.Images) != 0 {
		t.Fatalf("declined screenshot = %+v", result)
	}
}

func TestWorkingADesktopFollowsTheModeAndAsksAboutSystemChords(t *testing.T) {
	ctx := context.Background()
	click := []byte(`{"actions":[{"type":"click","x":10,"y":10}]}`)
	lock := []byte(`{"actions":[{"type":"key","key":"Win+L"}]}`)

	backend := &desktopBackend{fakeBackend: &fakeBackend{}}
	if result := (Gate{Backend: backend, Mode: ModeObserve}).Run(ctx, tools.NameDesktopAct, click); !result.Denied || backend.acts.Load() != 0 {
		t.Fatalf("read-only mode worked the desktop: %+v", result)
	}

	var asked atomic.Int32
	auto := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Mode: ModeAuto, Approver: askCounter(&asked)}
	if result := auto.Run(ctx, tools.NameDesktopAct, click); result.IsError || asked.Load() != 0 {
		t.Fatalf("auto mode asked about a click: %+v (asked %d)", result, asked.Load())
	}
	// A scope that runs high actions unasked still asks about a chord whose
	// effect the steps do not show.
	high := Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Scope: NewScope(risk.High), Mode: ModeAuto, Approver: askCounter(&asked)}
	if result := high.Run(ctx, tools.NameDesktopAct, lock); result.IsError || asked.Load() != 1 {
		t.Fatalf("a system chord ran unasked: %+v (asked %d)", result, asked.Load())
	}
	full := Gate{Backend: backend, Mode: ModeAllowAll, Approver: askCounter(&asked)}
	if result := full.Run(ctx, tools.NameDesktopAct, lock); result.IsError || asked.Load() != 1 {
		t.Fatalf("full access asked: %+v (asked %d)", result, asked.Load())
	}
}

func TestTypingACommandIsRatedAsTheCommand(t *testing.T) {
	args, err := tools.DecodeDesktopAct([]byte(`{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Enter"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if assessment, _ := DesktopActRisk(args.Actions); assessment.Level < risk.High {
		t.Fatalf("entering rm -rf / rated %v", assessment.Level)
	}
	plain, _ := tools.DecodeDesktopAct([]byte(`{"actions":[{"type":"type","text":"hello"},{"type":"key","key":"Enter"}]}`))
	if assessment, always := DesktopActRisk(plain.Actions); assessment.Level != risk.Medium || always {
		t.Fatalf("entering plain text rated %v (always %t)", assessment.Level, always)
	}
}

func TestSplitDesktopTypingIsRatedAsTheAssembledCommand(t *testing.T) {
	criticalCases := []struct {
		name string
		raw  string
	}{
		{"two type steps", `{"actions":[{"type":"type","text":"rm -rf "},{"type":"type","text":"/"},{"type":"key","key":"Enter"}]}`},
		{"wait before enter", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"wait","ms":50},{"type":"key","key":"Enter"}]}`},
		{"backspace edit", `{"actions":[{"type":"type","text":"rmx"},{"type":"key","key":"Backspace"},{"type":"type","text":" -rf /"},{"type":"key","key":"Enter"}]}`},
		{"carriage return submit", `{"actions":[{"type":"type","text":"echo ok\rrm -rf /\r"}]}`},
		{"ctrl-m submit", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Ctrl+m"}]}`},
		{"shift-enter submit", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Shift+Enter"}]}`},
		{"ctrl-enter submit", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Ctrl+Enter"}]}`},
		{"left arrow before enter", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Left"},{"type":"key","key":"Enter"}]}`},
		{"home insert at start", `{"actions":[{"type":"type","text":"m -rf /"},{"type":"key","key":"Home"},{"type":"type","text":"r"},{"type":"key","key":"Enter"}]}`},
		{"home insert with newline", `{"actions":[{"type":"type","text":"m -rf /"},{"type":"key","key":"Home"},{"type":"type","text":"r\n"}]}`},
		{"ctrl-a insert at start", `{"actions":[{"type":"type","text":"m -rf /"},{"type":"key","key":"Ctrl+a"},{"type":"type","text":"r"},{"type":"key","key":"Enter"}]}`},
		{"click before enter", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"click","x":500,"y":500},{"type":"key","key":"Enter"}]}`},
		{"unmodelled key before enter", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Up"},{"type":"key","key":"Enter"}]}`},
		{"ctrl-u before enter preserves risk for non-readline apps", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Ctrl+u"},{"type":"key","key":"Enter"}]}`},
		{"ctrl-k before enter preserves risk for non-readline apps", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Home"},{"type":"key","key":"Ctrl+k"},{"type":"key","key":"Enter"}]}`},
		{"ctrl-w before enter preserves risk for non-readline apps", `{"actions":[{"type":"type","text":"rm -rf /"},{"type":"key","key":"Ctrl+w"},{"type":"key","key":"Enter"}]}`},
		{"single keys", `{"actions":[{"type":"key","key":"r"},{"type":"key","key":"m"},{"type":"key","key":"Space"},{"type":"key","key":"-"},{"type":"key","key":"r"},{"type":"key","key":"f"},{"type":"key","key":"Space"},{"type":"key","key":"/"},{"type":"key","key":"Enter"}]}`},
	}
	for _, tc := range criticalCases {
		t.Run(tc.name, func(t *testing.T) {
			args, err := tools.DecodeDesktopAct([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if assessment, _ := DesktopActRisk(args.Actions); assessment.Level != risk.Critical {
				t.Fatalf("%s rated %v (%v), want Critical", tc.name, assessment.Level, assessment.Reasons)
			}
		})
	}
	// Click followed by more typing on unsubmitted text is uncertain and must
	// not downgrade below High on submission.
	clickEdit, err := tools.DecodeDesktopAct([]byte(`{"actions":[{"type":"type","text":"m -rf /"},{"type":"click","x":10,"y":10},{"type":"type","text":"r"},{"type":"key","key":"Enter"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if assessment, _ := DesktopActRisk(clickEdit.Actions); assessment.Level < risk.High {
		t.Fatalf("click-edit submit rated %v (%v), want >= High", assessment.Level, assessment.Reasons)
	}
	// Typing without submitting stays Medium.
	unsubmitted, err := tools.DecodeDesktopAct([]byte(`{"actions":[{"type":"type","text":"rm -rf /"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if assessment, always := DesktopActRisk(unsubmitted.Actions); assessment.Level != risk.Medium || always {
		t.Fatalf("unsubmitted typing rated %v (always %t), want Medium", assessment.Level, always)
	}
	// Benign form workflow and benign Ctrl+u edit stay Medium.
	for _, raw := range []string{
		`{"actions":[{"type":"type","text":"hello"},{"type":"key","key":"Enter"},{"type":"click","x":100,"y":200},{"type":"type","text":"world"},{"type":"key","key":"Enter"}]}`,
		`{"actions":[{"type":"type","text":"hello"},{"type":"key","key":"Ctrl+u"},{"type":"type","text":"ls"},{"type":"key","key":"Enter"}]}`,
	} {
		benignForm, err := tools.DecodeDesktopAct([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if assessment, always := DesktopActRisk(benignForm.Actions); assessment.Level != risk.Medium || always {
			t.Fatalf("benign workflow %s rated %v (always %t), want Medium", raw, assessment.Level, always)
		}
	}
}

func TestDesktopTypingPersistsAcrossCalls(t *testing.T) {
	ctx := context.Background()
	backend := &desktopBackend{fakeBackend: &fakeBackend{}}
	var seen []Request
	g := Gate{
		Backend: backend,
		Policy:  risk.Policy{Enabled: true, AutoUpTo: risk.Medium},
		Mode:    ModeAuto,
		Consent: NewConsent(),
		Approver: func(_ context.Context, r Request) (bool, string, error) {
			seen = append(seen, r)
			return false, "", nil
		},
	}

	// Call 1 types the first half of a critical command without pressing Enter.
	res1 := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"1","actions":[{"type":"type","text":"rm -rf "}]}`))
	if res1.IsError || res1.Denied || backend.acts.Load() != 1 || len(seen) != 0 {
		t.Fatalf("first call = %+v acts=%d seen=%d", res1, backend.acts.Load(), len(seen))
	}

	// Another desktop session has its own independent pending buffer.
	resOther := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"2","actions":[{"type":"type","text":"hello"},{"type":"key","key":"Enter"}]}`))
	if resOther.IsError || resOther.Denied || backend.acts.Load() != 2 || len(seen) != 0 {
		t.Fatalf("other session = %+v acts=%d seen=%d", resOther, backend.acts.Load(), len(seen))
	}

	// Call 2 completes and submits the command on session "1": must be rated Critical.
	res2 := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"1","actions":[{"type":"type","text":"/"},{"type":"key","key":"Enter"}]}`))
	if !res2.Denied || backend.acts.Load() != 2 || len(seen) != 1 || !seen[0].NeedsText || seen[0].Assessment.Level != risk.Critical {
		t.Fatalf("second call = %+v acts=%d seen=%+v", res2, backend.acts.Load(), seen)
	}

	// Navigation and clicks across calls must not discard pending text.
	if res := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"4","actions":[{"type":"type","text":"rm -rf /"}]}`)); res.IsError || res.Denied {
		t.Fatalf("session 4 type = %+v", res)
	}
	if res := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"4","actions":[{"type":"key","key":"Left"},{"type":"click","x":400,"y":400}]}`)); res.IsError || res.Denied {
		t.Fatalf("session 4 nav+click = %+v", res)
	}
	resNavClickSubmit := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"4","actions":[{"type":"key","key":"Enter"}]}`))
	if !resNavClickSubmit.Denied || len(seen) != 2 || !seen[1].NeedsText || seen[1].Assessment.Level != risk.Critical {
		t.Fatalf("session 4 submit after nav+click = %+v seen=%+v", resNavClickSubmit, seen)
	}

	// Pending buffer is bounded across repeated unsubmitted typing and flags High on submit.
	chunk := strings.Repeat("a", 1500)
	for range 7 {
		if res := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"3","actions":[{"type":"type","text":"`+chunk+`"}]}`)); res.IsError || res.Denied {
			t.Fatalf("chunk call = %+v", res)
		}
	}
	if got := len(g.Consent.pendingInput("3").text); got > maxDesktopPendingRunes {
		t.Fatalf("pending buffer grew to %d runes, want <= %d", got, maxDesktopPendingRunes)
	}
	resSubmit := g.Run(ctx, tools.NameDesktopAct, []byte(`{"session":"3","actions":[{"type":"key","key":"Enter"}]}`))
	if !resSubmit.Denied || len(seen) != 3 || seen[2].Assessment.Level < risk.High {
		t.Fatalf("overflowed submit = %+v seen=%+v", resSubmit, seen)
	}
}

func TestATerminalToolAimedAtADesktopNamesTheDesktopTools(t *testing.T) {
	backend := &desktopBackend{fakeBackend: &fakeBackend{}}
	target := SessionInfo{ID: "1", Desktop: "RDP", Ready: true}
	g := Gate{Backend: backend, Target: &target, Mode: ModeAllowAll}
	result := g.Run(context.Background(), tools.NameTerminalExec, []byte(`{"command":"ls"}`))
	if !result.IsError || !strings.Contains(result.Text, tools.NameDesktopScreenshot) || backend.execs.Load() != 0 {
		t.Fatalf("terminal_exec on a desktop = %+v", result)
	}
}

// A selector the model writes as tab:<number> or session:<id> names the same
// desktop as its bare ID does, so the tool is turned away before the user is
// asked to approve a command that can never run there.
func TestATerminalToolAimedAtADesktopIsRefusedBeforeApprovalWhateverTheSelector(t *testing.T) {
	for _, selector := range []string{"1", "session:1", "tab:1"} {
		t.Run(selector, func(t *testing.T) {
			backend := &desktopBackend{fakeBackend: &fakeBackend{}}
			target := SessionInfo{ID: "1", TabNumber: "1", Desktop: "RDP", Ready: true}
			asked := 0
			g := Gate{
				Backend: backend, Target: &target, TabNumberRouting: true, Policy: risk.Policy{Enabled: true},
				Approver: func(context.Context, Request) (bool, string, error) { asked++; return true, "", nil },
			}
			raw := []byte(`{"session":"` + selector + `","command":"ls"}`)
			result := g.Run(context.Background(), tools.NameTerminalExec, raw)
			if !result.IsError || !strings.Contains(result.Text, tools.NameDesktopScreenshot) {
				t.Fatalf("terminal_exec on a desktop by %q = %+v", selector, result)
			}
			if asked != 0 || backend.execs.Load() != 0 {
				t.Fatalf("by %q the user was asked %d times and %d commands ran", selector, asked, backend.execs.Load())
			}
		})
	}
}
