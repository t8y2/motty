// Package routing evaluates ordered, local routing policies. It never receives credentials.
package routing

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Model struct{ ID, Name string }
type Mode int

const (
	Off Mode = iota
	Suggest
	Auto
)

type Filter struct {
	Kind int
	List []Model
}

func (f Filter) Allows(m Model) bool {
	hit := slices.ContainsFunc(f.List, func(x Model) bool { return x.ID == m.ID && (x.Name == "" || x.Name == m.Name) })
	return f.Kind == 0 || f.Kind == 1 && !hit || f.Kind == 2 && hit
}

type Failure struct {
	HTTP                   int
	Code, Message, Network string
}
type Rule struct {
	Conditions                        []Condition
	Disabled, Any, Regex, Whole, Stop bool
	Name                              string
	Source                            Model
	Status, Code, Text, Network       string
	Targets                           []Model
	Minutes                           int
}

// Condition describes a single editable predicate; consecutive rows may use the same field.
type Condition struct{ Field, Op, Value string }

func (r Rule) Predicates() []Condition {
	if len(r.Conditions) > 0 {
		return slices.Clone(r.Conditions)
	}
	// Preview 2 stored at most one predicate of each type.
	var out []Condition
	if r.Status != "" {
		out = append(out, Condition{"http", "is", r.Status})
	}
	if r.Code != "" {
		out = append(out, Condition{"code", "is", r.Code})
	}
	if r.Network != "" {
		out = append(out, Condition{"network", "is", r.Network})
	}
	if r.Text != "" {
		op := "contains"
		if r.Regex {
			op = "regex"
		}
		out = append(out, Condition{"message", op, r.Text})
	}
	return out
}
func (c Condition) Valid() bool {
	if strings.TrimSpace(c.Value) == "" {
		return false
	}
	switch c.Field {
	case "http":
		for _, part := range strings.Split(c.Value, ",") {
			a, b, pair := strings.Cut(strings.TrimSpace(part), "-")
			lo, e := strconv.Atoi(strings.TrimSpace(a))
			if e != nil || lo < 100 || lo > 599 {
				return false
			}
			if pair {
				hi, e := strconv.Atoi(strings.TrimSpace(b))
				if e != nil || hi < lo || hi > 599 {
					return false
				}
			}
		}
		return c.Op == "is"
	case "network":
		return c.Op == "is" && slices.Contains([]string{"timeout", "reset", "connect", "stream"}, c.Value)
	case "code", "message":
		if c.Op == "regex" {
			_, err := regexp.Compile(c.Value)
			return err == nil
		}
		return c.Op == "is" || c.Op == "contains"
	}
	return false
}
func (c Condition) match(e Failure) bool {
	if !c.Valid() {
		return false
	}
	if c.Field == "http" {
		for _, part := range strings.Split(c.Value, ",") {
			a, b, pair := strings.Cut(part, "-")
			lo, _ := strconv.Atoi(strings.TrimSpace(a))
			hi := lo
			if pair {
				hi, _ = strconv.Atoi(strings.TrimSpace(b))
			}
			if e.HTTP >= lo && e.HTTP <= hi {
				return true
			}
		}
		return false
	}
	value := e.Message
	if c.Field == "code" {
		value = e.Code
	} else if c.Field == "network" {
		value = e.Network
	}
	switch c.Op {
	case "regex":
		ok, _ := regexp.MatchString(c.Value, value)
		return ok
	case "contains":
		return strings.Contains(value, c.Value)
	}
	return value == c.Value
}
func (r Rule) Matches(m Model, e Failure) bool {
	if r.Disabled || r.Source.ID != "" && (r.Source.ID != m.ID || r.Source.Name != "" && r.Source.Name != m.Name) {
		return false
	}
	conditions := r.Predicates()
	for _, c := range conditions {
		if c.match(e) == r.Any {
			return r.Any
		}
	}
	return len(conditions) > 0 && !r.Any
}

type Slot struct {
	Disabled   bool
	Start, End string
	Days       [7]bool
	Target     Model
}

func (s Slot) Period(t time.Time) string {
	a, x := time.Parse("15:04", s.Start)
	b, y := time.Parse("15:04", s.End)
	if s.Disabled || x != nil || y != nil || a == b {
		return ""
	}
	now := t.Format("15:04")
	if s.Start < s.End {
		if now < s.Start || now >= s.End {
			return ""
		}
	} else if now < s.End {
		t = t.AddDate(0, 0, -1)
	} else if now < s.Start {
		return ""
	}
	if !s.Days[t.Weekday()] {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/%s/%s", t.Format("2006-01-02"), s.Start, s.End, s.Target.ID, s.Target.Name)
}

type Policy struct {
	Fail, Schedule                              Mode
	Sources, Timed                              Filter
	Advanced, Stop, Cool, Probe, Return, Log    bool
	Minutes, Interval, Delay, Max, Hourly, Days int
	Backup                                      []Model
	Rules                                       []Rule
	Slots                                       []Slot
}

func Default() Policy {
	return Policy{Cool: true, Log: true, Minutes: 10, Interval: 10, Delay: 5, Max: 2, Hourly: 3, Days: 7}
}
func (p Policy) Plan(m Model, e Failure) ([]Model, bool, int, string) {
	if p.Fail == Off || !p.Sources.Allows(m) {
		return nil, false, 0, ""
	}
	if p.Advanced {
		for i, r := range p.Rules {
			if r.Matches(m, e) {
				targets := slices.Clone(r.Targets)
				if !r.Stop {
					targets = append(targets, p.Backup...)
				}
				mins := r.Minutes
				if mins == 0 {
					mins = p.Minutes
				}
				return targets, r.Whole, mins, fmt.Sprintf("#%d %s", i+1, r.Name)
			}
		}
		if p.Stop {
			return nil, false, 0, ""
		}
	}
	return p.Backup, false, p.Minutes, ""
}
