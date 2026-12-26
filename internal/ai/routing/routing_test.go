package routing

import (
	"slices"
	"testing"
	"time"
)

func TestPlan(t *testing.T) {
	a, b, c := Model{"1", "A"}, Model{"1", "B"}, Model{"2", "C"}
	p := Default()
	p.Advanced = true
	p.Backup = []Model{c}
	p.Rules = []Rule{{Source: Model{ID: "1"}, Status: "429,500-599", Regex: true, Text: "quota.*exceeded", Targets: []Model{b}, Minutes: 5}, {Code: "quota", Whole: true, Targets: []Model{c}, Stop: true}}
	f := Failure{HTTP: 429, Message: "quota exceeded", Code: "quota"}
	if v, _, _, _ := p.Plan(a, f); len(v) > 0 {
		t.Fatal("off")
	}
	p.Fail = Auto
	v, w, n, _ := p.Plan(a, f)
	if w || n != 5 || !slices.Equal(v, []Model{b, c}) {
		t.Fatal(v)
	}
	f.HTTP = 401
	if v, w, _, _ := p.Plan(a, f); !w || len(v) != 1 {
		t.Fatal(v)
	}
	p.Sources = Filter{1, []Model{a}}
	if p.Sources.Allows(a) || !p.Sources.Allows(b) {
		t.Fatal("exclude")
	}
	p.Sources = Filter{2, []Model{{ID: "1"}}}
	if !p.Sources.Allows(a) || p.Sources.Allows(c) {
		t.Fatal("include")
	}
}
func TestOvernight(t *testing.T) {
	v := Slot{Start: "23:00", End: "07:00"}
	v.Days[time.Monday] = true
	a := time.Date(2026, 1, 5, 23, 0, 0, 0, time.UTC)
	if v.Period(a) == "" || v.Period(a) != v.Period(a.Add(7*time.Hour)) || v.Period(a.Add(8*time.Hour)) != "" || v.Period(a) == v.Period(a.AddDate(0, 0, 7)) {
		t.Fatal(v)
	}
}

func TestEditableConditions(t *testing.T) {
	f := Failure{HTTP: 429, Code: "rate_limit", Message: "quota exceeded"}
	legacy := Rule{Status: "429, 500-599", Text: "quota", Code: "rate_limit"}
	r := Rule{Conditions: legacy.Predicates()}
	if !r.Matches(Model{}, f) || !legacy.Matches(Model{}, f) {
		t.Fatal("lost legacy condition")
	}
	r.Conditions = append(r.Conditions, Condition{"message", "regex", "^other"})
	if r.Matches(Model{}, f) {
		t.Fatal("all matched")
	}
	r.Any = true
	if !r.Matches(Model{}, f) {
		t.Fatal("any failed")
	}
	for _, c := range []Condition{{"http", "is", "-500"}, {"http", "is", "600"}, {"message", "regex", "["}, {"message", "contains", ""}} {
		if c.Valid() {
			t.Errorf("accepted %#v", c)
		}
	}
}
