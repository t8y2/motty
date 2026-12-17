package trigger

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestImportITerm2SendTextAndRejectUnsupportedConditions(t *testing.T) {
	data := []byte(`[
		{"regex":"Password: $","action":"SendTextTrigger","parameter":"answer\\r","partial":true,"disabled":true},
		{"regex":"ready","action":"SendTextTrigger","parameter":"go\\r","job":"claude"},
		{"regex":"ready","action":"SendTextTrigger","parameter":"go\\r","matchType":3},
		{"regex":"ready","action":"CoprocessTrigger","parameter":"whoami"},
		{"regex":"(?<=ready)go","action":"SendTextTrigger","parameter":"go"},
		{"regex":"ready","action":"SendTextTrigger","parameter":123},
		{"regex":".*","action":"SendTextTrigger","parameter":"ok"}
	]`)
	rules, skipped, err := ParseFile(data)
	if err != nil || skipped != 5 || len(rules) != 2 {
		t.Fatalf("import = %v, skipped %d, err %v", rules, skipped, err)
	}
	if rules[0].Rule.Enabled || !rules[0].Rule.Instant || rules[0].Rule.Pattern != "Password: $" {
		t.Fatalf("first rule = %+v", rules[0].Rule)
	}
	if rules[0].Text != `answer\r` || rules[0].Rule.Enter {
		t.Fatalf("text = %q, enter %v", rules[0].Text, rules[0].Rule.Enter)
	}
	if single, n, err := ParseFile([]byte(`{"regex":"ready","action":"SendTextTrigger","parameter":"ok"}`)); err != nil || n != 0 || len(single) != 1 {
		t.Fatalf("single rule = %v, %d, %v", single, n, err)
	}
	for _, data := range []string{`null`, `"text"`, `{`, `[`} {
		if _, _, err := ParseFile([]byte(data)); err == nil {
			t.Errorf("accepted malformed root %q", data)
		}
	}
}

func TestITermExportAndNativeRoundTripPreserveWireText(t *testing.T) {
	r := compiled(t, `(app)`)
	r.Enter, r.Once, r.Instant, r.DelayMS, r.Scope = true, true, true, 350, []string{"production"}
	for _, text := range []string{"cd /tmp\nls", `ssh \1\r`, `echo C:\path\`, "echo \\\nnext", strings.Repeat("x", MaxText)} {
		t.Run(text[:min(len(text), 20)], func(t *testing.T) {
			exported := ExportRule(r, text)
			data, err := json.Marshal([]FileRule{exported})
			if err != nil {
				t.Fatal(err)
			}
			imported, skipped, err := ParseFile(data)
			if err != nil || skipped != 0 || len(imported) != 1 {
				t.Fatalf("round trip = %v, %d, %v", imported, skipped, err)
			}
			if imported[0].Text != text || !imported[0].Rule.Enter || !imported[0].Rule.Once || imported[0].Rule.DelayMS != r.DelayMS {
				t.Fatal("editor configuration did not round trip")
			}
			match := Match{Rule: r, Line: "app", Captures: r.re.FindStringSubmatchIndex("app")}
			want, err := match.Expand(text)
			if err != nil {
				t.Fatal(err)
			}
			other := *r
			other.Enter = false
			match.Rule = &other
			// The exported parameter can grow to encode raw newlines. The tested
			// cases fit the same bound, apart from the maximum-size editor text.
			if len(exported.Parameter) <= MaxText {
				got, err := match.Expand(exported.Parameter)
				if err != nil || string(got) != string(want) {
					t.Fatalf("iTerm parameter sends %q, %v; want %q", got, err, want)
				}
			}
		})
	}
}
