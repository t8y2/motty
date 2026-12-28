package term

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func programStatusOSC(body string) string {
	return "\x1b]7501;" + body + "\x1b\\"
}

func programText(value string) string {
	return base64.RawStdEncoding.EncodeToString([]byte(value))
}

func TestProgramStatusReportsQueryAndCallback(t *testing.T) {
	terminal := New(40, 8, 0)
	var replies []string
	terminal.SetReply(func(reply []byte) {
		replies = append(replies, string(append([]byte(nil), reply...)))
	})
	var shown []ProgramStatus
	calls := 0
	terminal.SetProgramStatus(func(status ProgramStatus, present bool) {
		calls++
		if !present {
			t.Fatal("status disappeared while a record was present")
		}
		shown = append(shown, status)
	})

	terminal.Write([]byte(programStatusOSC("?")))
	terminal.Write([]byte("\x1b]7501;?\x07"))
	if len(replies) != 2 || replies[0] != programStatusQueryReply || replies[1] != programStatusQueryReply {
		t.Fatalf("query replies = %q", replies)
	}

	report := "state=working:progress=42:app=cargo:title=" + programText("Build wheel") + ":msg=" + programText("Compiling core")
	terminal.Write([]byte(programStatusOSC(report)))
	want := ProgramStatus{
		State: ProgramWorking, Progress: 42, HasProgress: true, App: "cargo",
		Title: "Build wheel", Message: "Compiling core",
	}
	status, ok := terminal.ProgramStatus()
	if !ok || status != want {
		t.Fatalf("ProgramStatus = %+v, %v, want %+v", status, ok, want)
	}
	if calls != 1 || len(shown) != 1 || shown[0] != want {
		t.Fatalf("callback calls %d, shown %+v", calls, shown)
	}

	// An identical report changes no display; a changed one does.
	terminal.Write([]byte(programStatusOSC(report)))
	if calls != 1 {
		t.Fatalf("identical report called back again: %d", calls)
	}
	terminal.Write([]byte(programStatusOSC(strings.Replace(report, "progress=42", "progress=43", 1))))
	if calls != 2 || shown[1].Progress != 43 {
		t.Fatalf("changed report did not update: %+v", shown)
	}

	// Unknown states never become idle or replace the stored record.
	terminal.Write([]byte(programStatusOSC("state=busy:progress=90:app=nope")))
	if status, ok := terminal.ProgramStatus(); !ok || status.Progress != 43 {
		t.Fatalf("invalid report changed status: %+v, %v", status, ok)
	}
	if calls != 2 {
		t.Fatalf("invalid report called back: %d", calls)
	}
}

func TestProgramStatusParsingRulesAndLimits(t *testing.T) {
	setup := func(t *testing.T) *Terminal {
		t.Helper()
		terminal := New(40, 8, 0)
		terminal.Write([]byte(programStatusOSC("state=idle:app=rootapp")))
		return terminal
	}
	expectState := func(t *testing.T, terminal *Terminal, want ProgramStatus) {
		t.Helper()
		got, ok := terminal.ProgramStatus()
		if !ok || got != want {
			t.Fatalf("status = %+v, %v, want %+v", got, ok, want)
		}
	}

	t.Run("malformed pairs skipped and duplicates take last", func(t *testing.T) {
		terminal := New(40, 8, 0)
		body := "state=done:state=working:progress=x:kind=permission:app=/bad:unknown=abc:" +
			"title=!!:msg=" + programText("first") + ":msg=" + programText("second")
		terminal.Write([]byte(programStatusOSC(body)))
		expectState(t, terminal, ProgramStatus{State: ProgramWorking, Message: "second"})
	})

	t.Run("kind and progress only apply to their states", func(t *testing.T) {
		terminal := New(40, 8, 0)
		terminal.Write([]byte(programStatusOSC("state=blocked:kind=question:progress=0:app=claude-code")))
		expectState(t, terminal, ProgramStatus{State: ProgramBlocked, Kind: ProgramKindQuestion, Progress: 0, HasProgress: true, App: "claude-code"})
		terminal.Write([]byte(programStatusOSC("state=blocked:kind=auth:progress=100")))
		expectState(t, terminal, ProgramStatus{State: ProgramBlocked, Kind: ProgramKindAuth, Progress: 100, HasProgress: true})
		terminal.Write([]byte(programStatusOSC("state=working:kind=auth:progress=101")))
		expectState(t, terminal, ProgramStatus{State: ProgramWorking})
	})

	t.Run("whitespace around keys and values is removed", func(t *testing.T) {
		terminal := New(40, 8, 0)
		terminal.Write([]byte(programStatusOSC(" state = done : app = tool : title = " + programText("ok") + " ")))
		expectState(t, terminal, ProgramStatus{State: ProgramDone, App: "tool", Title: "ok"})
	})

	t.Run("text validation discards the whole report", func(t *testing.T) {
		for _, field := range []struct{ key, value string }{
			{"title", "AAAAA"},
			{"title", programText("bad\nline")},
			{"title", base64.RawStdEncoding.EncodeToString([]byte{0xff, 0xfe})},
			{"title", strings.Repeat("YQ", 128) + "=="},
			{"msg", programText(strings.Repeat("a", 2049))},
			{"msg", strings.Repeat("a", maxProgramStatusMsgEnc+1)},
		} {
			terminal := setup(t)
			terminal.Write([]byte(programStatusOSC("state=working:" + field.key + "=" + field.value)))
			got, ok := terminal.ProgramStatus()
			if !ok || got.State != ProgramIdle || got.App != "rootapp" {
				t.Fatalf("%s=%q: status = %+v, %v", field.key, field.value, got, ok)
			}
		}
	})

	t.Run("limit checks apply to overwritten pairs too", func(t *testing.T) {
		tooLongTitle := strings.Repeat("a", maxProgramStatusTitleEnc+1)
		cases := []string{
			"state=working:title=" + tooLongTitle + ":title=" + programText("ok"),
			"state=working:app=123456789012345678901234567890123:app=ok",
			"state=working:" + strings.Repeat("a", 17) + "=value",
		}
		for _, body := range cases {
			terminal := setup(t)
			terminal.Write([]byte(programStatusOSC(body)))
			got, ok := terminal.ProgramStatus()
			if !ok || got.State != ProgramIdle || got.App != "rootapp" {
				t.Fatalf("body %q: status = %+v, %v", body[:min(len(body), 80)], got, ok)
			}
		}
	})

	t.Run("invalid ids never fall back to the root record", func(t *testing.T) {
		id128 := strings.Repeat("a", 32) + "/" + strings.Repeat("b", 32) + "/" + strings.Repeat("c", 32) + "/" + strings.Repeat("d", 29)
		if len(id128) != maxProgramStatusID || !validProgramID([]byte(id128)) {
			t.Fatalf("test id length %d is not the valid boundary", len(id128))
		}
		for _, id := range []string{
			"", "a//b", "/a", "a/", "a@b",
			strings.Repeat("a", 33),
			"a/b/c/d/e/f/g/h/i",
			id128 + "e",
		} {
			terminal := setup(t)
			terminal.Write([]byte(programStatusOSC("id=" + id + ":state=working")))
			got, ok := terminal.ProgramStatus()
			if !ok || got.State != ProgramIdle || got.ID != "" || got.App != "rootapp" {
				t.Fatalf("id %q (%d bytes): status = %+v, %v", id[:min(len(id), 16)], len(id), got, ok)
			}
		}
		terminal := setup(t)
		terminal.Write([]byte(programStatusOSC("id=a@b:state=working")))
		expectState(t, terminal, ProgramStatus{State: ProgramIdle, App: "rootapp"})
	})

	t.Run("length boundaries", func(t *testing.T) {
		title256 := base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("a", 192)))
		if len(title256) != maxProgramStatusTitleEnc {
			t.Fatalf("title fixture %d bytes", len(title256))
		}
		terminal := setup(t)
		terminal.Write([]byte(programStatusOSC("state=done:app=" + strings.Repeat("x", 32) + ":title=" + title256)))
		got, ok := terminal.ProgramStatus()
		if !ok || got.State != ProgramDone || len(got.Title) != maxProgramStatusTitle || len(got.App) != maxProgramStatusApp {
			t.Fatalf("boundary report rejected: %+v, %v", got, ok)
		}

		// The whole sequence limit includes framing, but the parser holds more:
		// 4087 body bytes fit under 4096 with ESC ] 7501 ; and ST; one more is
		// refused even though the parser delivered it.
		fit := "state=done:x=" + strings.Repeat("a", maxProgramStatusReport-len("state=done:x="))
		if len(fit) != maxProgramStatusReport {
			t.Fatalf("fit body length %d", len(fit))
		}
		terminal = New(40, 8, 0)
		terminal.Write([]byte(programStatusOSC(fit)))
		if _, ok := terminal.ProgramStatus(); !ok {
			t.Fatal("largest legal report was refused")
		}
		terminal = setup(t)
		terminal.Write([]byte(programStatusOSC(fit + "a")))
		got, ok = terminal.ProgramStatus()
		if !ok || got.State != ProgramIdle || got.App != "rootapp" {
			t.Fatalf("oversized report changed status: %+v, %v", got, ok)
		}
	})

	t.Run("invalid clear reports do not clear", func(t *testing.T) {
		terminal := setup(t)
		terminal.Write([]byte(programStatusOSC("state=clear:title=AAAAA")))
		expectState(t, terminal, ProgramStatus{State: ProgramIdle, App: "rootapp"})
	})
}

func TestProgramStatusUrgencyInheritanceAndClear(t *testing.T) {
	terminal := New(40, 8, 0)
	terminal.Write([]byte(programStatusOSC("state=idle:app=shell")))
	terminal.Write([]byte(programStatusOSC("id=build:state=working:progress=10:app=cargo")))
	terminal.Write([]byte(programStatusOSC("id=build/test:state=done:title=" + programText("tests"))))
	terminal.Write([]byte(programStatusOSC("id=review:state=blocked:kind=permission")))

	got, ok := terminal.ProgramStatus()
	if !ok || got.State != ProgramBlocked || got.ID != "review" || got.Kind != ProgramKindPermission || got.App != "shell" {
		t.Fatalf("most urgent = %+v, %v", got, ok)
	}

	// An ancestor's app reaches descendants, and a child's own app wins.
	terminal.Write([]byte(programStatusOSC("id=review/line:state=done:app=lint")))
	terminal.Write([]byte(programStatusOSC("id=review:state=clear")))
	terminal.Write([]byte(programStatusOSC("id=build/test:state=error")))
	got, ok = terminal.ProgramStatus()
	if !ok || got.State != ProgramError || got.ID != "build/test" || got.App != "cargo" {
		t.Fatalf("after clear and update = %+v, %v", got, ok)
	}
	if _, exists := terminal.programStatus.records["review/line"]; exists {
		t.Fatal("clearing a parent left its child record")
	}
	if _, exists := terminal.programStatus.records["build"]; !exists {
		t.Fatal("clearing a sibling removed an ancestor")
	}

	// Equal urgency is broken by the most recently changed record.
	terminal.Write([]byte(programStatusOSC("id=build:state=error")))
	got, _ = terminal.ProgramStatus()
	if got.ID != "build" {
		t.Fatalf("tie selected %q, want most recently changed build", got.ID)
	}

	terminal.Write([]byte(programStatusOSC("state=clear")))
	if _, ok := terminal.ProgramStatus(); ok {
		t.Fatal("clear without an id left records behind")
	}
}

func TestProgramStatusCapacityEvictsLeastRecentlyReported(t *testing.T) {
	terminal := New(40, 8, 0)
	for i := 0; i < maxProgramStatusRecords; i++ {
		id := fmt.Sprintf("r%03d", i)
		terminal.Write([]byte(programStatusOSC("id=" + id + ":state=done")))
	}
	if len(terminal.programStatus.records) != maxProgramStatusRecords {
		t.Fatalf("records = %d", len(terminal.programStatus.records))
	}
	// Refreshing an existing record with an identical report moves it out of
	// eviction order without changing the display.
	terminal.Write([]byte(programStatusOSC("id=r000:state=done")))
	terminal.Write([]byte(programStatusOSC("id=extra:state=done")))
	if len(terminal.programStatus.records) != maxProgramStatusRecords {
		t.Fatalf("records after overflow = %d", len(terminal.programStatus.records))
	}
	if _, ok := terminal.programStatus.records["r001"]; ok {
		t.Fatal("least recently reported record survived overflow")
	}
	if _, ok := terminal.programStatus.records["r000"]; !ok {
		t.Fatal("refreshed record was evicted")
	}
	if _, ok := terminal.programStatus.records["extra"]; !ok {
		t.Fatal("new record was not stored")
	}
}

func TestProgramStatusLifecycleAndResets(t *testing.T) {
	terminal := New(40, 8, 0)
	terminal.SetPromptToken("token")
	var events []string
	terminal.SetProgramStatus(func(status ProgramStatus, present bool) {
		if !present {
			events = append(events, "none")
			return
		}
		events = append(events, status.State.String())
	})
	feedRecord := func(body string) { terminal.Write([]byte(programStatusOSC(body))) }

	feedRecord("state=working:app=shell")
	feedRecord("id=child:state=blocked:kind=auth")
	// Alternate screen switches do not touch records.
	terminal.Write([]byte("\x1b[?1049h\x1b[?1049l"))
	if status, ok := terminal.ProgramStatus(); !ok || status.State != ProgramBlocked {
		t.Fatalf("alternate screen changed records: %+v, %v", status, ok)
	}
	// A soft reset keeps records.
	terminal.Write([]byte("\x1b[!p"))
	if status, ok := terminal.ProgramStatus(); !ok || status.State != ProgramBlocked {
		t.Fatalf("soft reset changed records: %+v, %v", status, ok)
	}

	// A new shell prompt drops transient states and keeps done/error records.
	feedRecord("id=finished:state=done")
	feedRecord("id=failed:state=error")
	terminal.Write([]byte("\x1b]133;A;motty=token\x07"))
	if _, ok := terminal.programStatus.records[""]; ok {
		t.Fatal("prompt kept the transient root record")
	}
	if _, ok := terminal.programStatus.records["child"]; ok {
		t.Fatal("prompt kept the blocked child record")
	}
	for _, id := range []string{"finished", "failed"} {
		if _, ok := terminal.programStatus.records[id]; !ok {
			t.Fatalf("prompt dropped %s record", id)
		}
	}
	// App inheritance falls back when the ancestor that carried the app is
	// dropped, while the record itself survives.
	feedRecord("state=working:app=shell")
	feedRecord("id=child:state=done")
	terminal.Write([]byte("\x1b]133;A;motty=token\x07"))
	if status, ok := terminal.ProgramStatus(); !ok || status.State != ProgramError || status.App != "" {
		t.Fatalf("after prompt status = %+v, %v", status, ok)
	}

	// Seeing the terminal clears done/error but leaves active states.
	terminal.MarkProgramStatusSeen()
	if len(terminal.programStatus.records) != 0 {
		t.Fatalf("seen left records: %+v", terminal.programStatus.records)
	}
	feedRecord("state=working")
	feedRecord("id=done:state=done")
	terminal.MarkProgramStatusSeen()
	if _, ok := terminal.programStatus.records["done"]; ok {
		t.Fatal("seen kept a done record")
	}
	if _, ok := terminal.programStatus.records[""]; !ok {
		t.Fatal("seen dropped working record")
	}
	// A nested shell prompt marker starts a new prompt too, even though the
	// session token refuses to trust its command markers.
	terminal.Write([]byte("\x1b]133;A;motty=foreign\x07"))
	if _, ok := terminal.programStatus.records[""]; ok {
		t.Fatal("nested shell prompt kept a working record")
	}

	// RIS removes every record.
	terminal.Write([]byte("\x1bc"))
	if _, ok := terminal.ProgramStatus(); ok {
		t.Fatal("hard reset kept program records")
	}
	if len(events) == 0 {
		t.Fatal("callbacks were never called")
	}
}

func TestProgramStatusCloneAndSplitInput(t *testing.T) {
	query := programStatusOSC("?")
	for cut := 0; cut <= len(query); cut++ {
		terminal := New(40, 8, 0)
		var replies []string
		terminal.SetReply(func(reply []byte) { replies = append(replies, string(reply)) })
		terminal.Write([]byte(query[:cut]))
		terminal.Write([]byte(query[cut:]))
		if len(replies) != 1 || replies[0] != programStatusQueryReply {
			t.Fatalf("query split %d: replies = %q", cut, replies)
		}
	}
	stream := programStatusOSC("id=a/b:state=blocked:kind=permission:app=tool:title=" + programText("Apply?") + ":msg=" + programText("Confirm"))
	for cut := 0; cut <= len(stream); cut++ {
		terminal := New(40, 8, 0)
		terminal.Write([]byte(stream[:cut]))
		terminal.Write([]byte(stream[cut:]))
		status, ok := terminal.ProgramStatus()
		if !ok || status.ID != "a/b" || status.State != ProgramBlocked || status.Kind != ProgramKindPermission || status.Title != "Apply?" || status.Message != "Confirm" {
			t.Fatalf("cut %d: %+v, %v", cut, status, ok)
		}
	}

	terminal := New(40, 8, 0)
	terminal.Write([]byte(programStatusOSC("id=a:state=working:app=tool")))
	callbacks := 0
	terminal.SetProgramStatus(func(ProgramStatus, bool) { callbacks++ })
	clone := terminal.Clone()
	terminal.Write([]byte(programStatusOSC("id=a:state=clear")))
	if status, ok := clone.ProgramStatus(); !ok || status.State != ProgramWorking {
		t.Fatalf("clone followed original: %+v, %v", status, ok)
	}
	clone.Write([]byte(programStatusOSC("id=b:state=done")))
	if _, ok := terminal.programStatus.records["b"]; ok {
		t.Fatal("original gained a record written to the clone")
	}
	if callbacks != 1 {
		t.Fatalf("original callback calls = %d, want 1 for its clear", callbacks)
	}
	clone.MarkProgramStatusSeen()
	if _, ok := clone.programStatus.records["a"]; !ok {
		t.Fatal("clone lost its working record when seen")
	}
}
