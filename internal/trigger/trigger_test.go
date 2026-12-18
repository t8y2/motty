package trigger

import (
	"strings"
	"testing"
	"time"
)

func compiled(t *testing.T, pattern string) *Rule {
	t.Helper()
	r := &Rule{ID: "test", Name: "test", Pattern: pattern, Enabled: true}
	if err := r.Compile(); err != nil {
		t.Fatal(err)
	}
	return r
}

func all(*Rule) bool { return true }

func TestInstantWaitsForMatchAndFiresOnlyOncePerLogicalLine(t *testing.T) {
	r := compiled(t, `Password: ?$`)
	r.Instant = true
	var w Watcher
	var matches []Match
	for _, line := range []string{"Pass", "Password:", "Password: ", "Password: "} {
		w.Observe(line, 1, false, 0, []*Rule{r}, all)
		w.Drain(0, func(m Match) { matches = append(matches, m) })
	}
	w.Observe("Password: ", 1, true, 0, []*Rule{r}, all)
	w.Drain(0, func(m Match) { matches = append(matches, m) })
	if len(matches) != 1 {
		t.Fatalf("got %d matches for one prompt", len(matches))
	}
	w.Observe("Password: ", 2, false, 0, []*Rule{r}, all)
	w.Drain(0, func(m Match) { matches = append(matches, m) })
	if len(matches) != 2 {
		t.Fatalf("new prompt did not fire: %d", len(matches))
	}
}

func TestCompletedLinesDelayOnceAndScope(t *testing.T) {
	r := compiled(t, `^Last login:`)
	r.DelayMS, r.Once, r.Scope = 1000, true, []string{"Production"}
	var w Watcher
	usable := func(r *Rule) bool { return r.AppliesTo("app-1", "production") }
	w.Observe("Last login: today", 1, false, 0, []*Rule{r}, usable)
	if _, pending := w.Wait(0); pending {
		t.Fatal("non-instant trigger fired on partial output")
	}
	w.Observe("Last login: today", 1, true, 0, []*Rule{r}, func(*Rule) bool { return false })
	if _, pending := w.Wait(0); pending {
		t.Fatal("out of scope trigger fired")
	}
	w.Observe("Last login: today", 1, true, 0, []*Rule{r}, usable)
	if wait, pending := w.Wait(300 * time.Millisecond); !pending || wait != 700*time.Millisecond {
		t.Fatalf("wait = %v, %v", wait, pending)
	}
	w.Drain(999*time.Millisecond, func(Match) { t.Fatal("sent too early") })
	count := 0
	w.Drain(time.Second, func(Match) { count++ })
	w.Observe("Last login: again", 2, true, time.Second, []*Rule{r}, usable)
	w.Drain(3*time.Second, func(Match) { count++ })
	if count != 1 {
		t.Fatalf("once trigger sent %d times", count)
	}
	if _, pending := w.Wait(3 * time.Second); pending {
		t.Fatal("completed queue still asks for frames")
	}
}

func TestParameterEscapesAndCapturesAreLiteral(t *testing.T) {
	r := compiled(t, `^host=(\S+)(?: (.*))?$`)
	line := `host=app\n`
	m := Match{Rule: r, Line: line, Captures: r.re.FindStringSubmatchIndex(line)}
	got, err := m.Expand(`ssh \1\r\0|\2|\9|\a\b\e\n\r\t\x1b\xAF\\\q`)
	want := "ssh app\\n\rhost=app\\n|||\a\b\x1b\n\r\t\x1b\xaf\\\\q"
	if err != nil || string(got) != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	r.Enter = true
	got, err = m.Expand("cd /tmp\r\nls\nwhoami")
	if err != nil || string(got) != "cd /tmp\rls\rwhoami\r" {
		t.Fatalf("multiline = %q, %v", got, err)
	}
}

func TestTriggerBoundsAndInvalidPatterns(t *testing.T) {
	for _, pattern := range []string{"", "[", strings.Repeat("x", MaxPattern+1)} {
		r := &Rule{Pattern: pattern}
		if err := r.Compile(); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	r := compiled(t, "match")
	r.DelayMS = 60001
	if err := r.Compile(); err == nil {
		t.Fatal("accepted excessive delay")
	}
	r.DelayMS = 0
	if err := r.Compile(); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	for id := uint64(1); id <= MaxPending+100; id++ {
		w.Observe("match", id, true, 0, []*Rule{r}, all)
	}
	count := 0
	w.Drain(0, func(Match) { count++ })
	if count != MaxPending {
		t.Fatalf("queue = %d", count)
	}
	w.Observe("match", 999, true, 0, []*Rule{r}, all)
	w.ClearPending()
	if _, pending := w.Wait(0); pending {
		t.Fatal("cleared queue still pending")
	}
}

func TestCompletedLineMatchesEveryOccurrenceAndAllowsEmptyMatches(t *testing.T) {
	r := compiled(t, `host=(\w+)`)
	var w Watcher
	w.Observe("host=app host=db", 1, true, 0, []*Rule{r}, all)
	var got []string
	w.Drain(0, func(m Match) {
		payload, err := m.Expand(`ssh \1`)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, string(payload))
	})
	if len(got) != 2 || got[0] != "ssh app" || got[1] != "ssh db" {
		t.Fatalf("sends = %q", got)
	}
	r = compiled(t, `^$`)
	w.Observe("", 2, true, 0, []*Rule{r}, all)
	count := 0
	w.Drain(0, func(Match) { count++ })
	if count != 1 {
		t.Fatalf("blank line matches = %d", count)
	}
}
