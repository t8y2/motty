package store

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSQLValuePreservesEmptyAndNilBlobs(t *testing.T) {
	cases := []struct {
		name      string
		in        SQLValue
		wantNil   bool
		wantBlob  []byte
		wantNoKey string
	}{
		{
			name:     "empty slice",
			in:       SQLValue{Kind: "blob", Blob: []byte{}},
			wantNil:  false,
			wantBlob: []byte{},
		},
		{
			name:     "empty string bytes",
			in:       SQLValue{Kind: "blob", Blob: []byte("")},
			wantNil:  false,
			wantBlob: []byte{},
		},
		{
			name:     "non-empty blob",
			in:       SQLValue{Kind: "blob", Blob: []byte(`["X-Tenant"]`)},
			wantNil:  false,
			wantBlob: []byte(`["X-Tenant"]`),
		},
		{
			name:    "nil blob stays nil",
			in:      SQLValue{Kind: "blob", Blob: nil},
			wantNil: true,
		},
		{
			name:      "null omits blob",
			in:        SQLValue{Kind: "null"},
			wantNil:   true,
			wantNoKey: `"blob"`,
		},
		{
			name:      "empty text omits blob",
			in:        SQLValue{Kind: "text", Text: ""},
			wantNil:   true,
			wantNoKey: `"blob"`,
		},
		{
			name:      "int omits blob",
			in:        SQLValue{Kind: "int", Int: 7},
			wantNil:   true,
			wantNoKey: `"blob"`,
		},
		{
			name:      "float omits blob",
			in:        SQLValue{Kind: "float", Float: 1.5},
			wantNil:   true,
			wantNoKey: `"blob"`,
		},
		{
			name:      "bool omits blob",
			in:        SQLValue{Kind: "bool", Bool: true},
			wantNil:   true,
			wantNoKey: `"blob"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.in)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if tc.wantNoKey != "" && strings.Contains(string(raw), tc.wantNoKey) {
				t.Fatalf("unexpected %s in JSON %s", tc.wantNoKey, raw)
			}
			var got SQLValue
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal %s: %v", raw, err)
			}
			if got.Kind != tc.in.Kind || got.Int != tc.in.Int || got.Float != tc.in.Float || got.Text != tc.in.Text || got.Bool != tc.in.Bool {
				t.Fatalf("round-trip mismatch: got %+v, want %+v (json=%s)", got, tc.in, raw)
			}
			if (got.Blob == nil) != tc.wantNil {
				t.Fatalf("blob nilness = %t, want %t (json=%s)", got.Blob == nil, tc.wantNil, raw)
			}
			if !bytes.Equal(got.Blob, tc.wantBlob) {
				t.Fatalf("blob = %q, want %q (json=%s)", got.Blob, tc.wantBlob, raw)
			}
		})
	}
}
