package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/store"
)

func postAISQL(t *testing.T, service *aiSQLService, req store.SQLRequest) store.SQLResult {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/ai/sql", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	service.serveOne(rec, httpReq, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var reply store.SQLResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("unmarshal reply %s: %v", rec.Body.String(), err)
	}
	return reply
}

func TestAISQLSavesProviderHeadersOverJSON(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "ai.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	service := newAISQLService(s.Executor())
	const insertSQL = `INSERT INTO providers(id,name,kind,base_url,models_url,proxy_url,api_key,has_key,has_proxy_password,enabled,cli_path,auth_style,api_format,headers,has_header_values) VALUES(?,?,?,?,?,?,'',?,?,?,?,?,?,?,?)`

	providerArgs := func(id string, headers store.SQLValue) []store.SQLValue {
		return []store.SQLValue{
			{Kind: "text", Text: id},
			{Kind: "text", Text: "Gateway"},
			{Kind: "text", Text: store.KindOpenAI},
			{Kind: "text", Text: "https://api.example.com/v1"},
			{Kind: "text", Text: ""},
			{Kind: "text", Text: ""},
			{Kind: "int", Int: 0},
			{Kind: "int", Int: 0},
			{Kind: "int", Int: 1},
			{Kind: "text", Text: ""},
			{Kind: "text", Text: ""},
			{Kind: "text", Text: ""},
			headers,
			{Kind: "int", Int: 0},
		}
	}

	reply := postAISQL(t, service, store.SQLRequest{
		Op:   "exec",
		SQL:  insertSQL,
		Args: providerArgs("empty-headers", store.SQLValue{Kind: "blob", Blob: []byte("")}),
	})
	if reply.Error != "" {
		t.Fatalf("save provider with empty headers failed: %s", reply.Error)
	}

	reply = postAISQL(t, service, store.SQLRequest{
		Op:   "exec",
		SQL:  insertSQL,
		Args: providerArgs("with-headers", store.SQLValue{Kind: "blob", Blob: []byte(`["X-Tenant"]`)}),
	})
	if reply.Error != "" {
		t.Fatalf("save provider with headers failed: %s", reply.Error)
	}

	for _, tc := range []struct {
		name string
		val  store.SQLValue
	}{
		{name: "sql null", val: store.SQLValue{Kind: "null"}},
		{name: "typed nil blob", val: store.SQLValue{Kind: "blob", Blob: nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := postAISQL(t, service, store.SQLRequest{
				Op:   "exec",
				SQL:  insertSQL,
				Args: providerArgs("null-"+tc.name, tc.val),
			})
			if !strings.Contains(reply.Error, "NOT NULL constraint failed: providers.headers") {
				t.Fatalf("expected NOT NULL constraint error for %s, got %q", tc.name, reply.Error)
			}
		})
	}

	providers, err := s.Providers()
	if err != nil {
		t.Fatalf("list providers: %v", err)
	}
	if len(providers) != 2 {
		t.Fatalf("got %d providers, want 2: %+v", len(providers), providers)
	}
	for _, p := range providers {
		switch p.ID {
		case "empty-headers":
			if len(p.Headers) != 0 || p.HasHeaderValues {
				t.Fatalf("empty-headers provider mismatch: %+v", p)
			}
		case "with-headers":
			if len(p.Headers) != 1 || p.Headers[0].Name != "X-Tenant" {
				t.Fatalf("with-headers provider mismatch: %+v", p)
			}
		default:
			t.Fatalf("unexpected provider id %q", p.ID)
		}
	}

	// Verify the stored empty and populated headers rows are readable over JSON.
	// modernc.org/sqlite scans zero-length blobs into a nil []byte when scanning
	// into any, so check kind and length here; web_wire_test.go covers non-nil
	// empty []byte preservation across JSON directly.
	queryReply := postAISQL(t, service, store.SQLRequest{
		Op:  "query",
		SQL: "SELECT id, headers FROM providers ORDER BY id",
	})
	if queryReply.Error != "" {
		t.Fatalf("query providers failed: %s", queryReply.Error)
	}
	if len(queryReply.Rows) != 2 || len(queryReply.Rows[0]) != 2 || len(queryReply.Rows[1]) != 2 {
		t.Fatalf("unexpected rows: %+v", queryReply.Rows)
	}
	emptyCell := queryReply.Rows[0][1]
	if emptyCell.Kind != "blob" || len(emptyCell.Blob) != 0 {
		t.Fatalf("empty-headers cell = %+v, want empty blob", emptyCell)
	}
	populatedCell := queryReply.Rows[1][1]
	if populatedCell.Kind != "blob" || string(populatedCell.Blob) != `["X-Tenant"]` {
		t.Fatalf("with-headers cell = %+v, want [\"X-Tenant\"] blob", populatedCell)
	}
}
