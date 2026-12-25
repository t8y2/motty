package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLoginPreservesLiteralPasswordQuotes(t *testing.T) {
	// Compose list syntax can pass the quotes in MOTTY_PASSWORD='sample'
	// through to the relay. They are valid password characters.
	t.Setenv("MOTTY_PASSWORD", "'sample'")
	login := newAuth(envOr("MOTTY_PASSWORD", "MOTTY_RELAY_PASSWORD"))
	for _, tc := range []struct {
		password string
		status   int
	}{
		{"sample", http.StatusUnauthorized},
		{"'sample'", http.StatusSeeOther},
	} {
		form := url.Values{"password": {tc.password}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		login.login(w, req)
		if w.Code != tc.status {
			t.Errorf("login with %q: got %d, want %d", tc.password, w.Code, tc.status)
		}
	}
}
