package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestRelayWebSocketOrigin(t *testing.T) {
	server, wsURL := forwardTestServer(t)
	for _, tc := range []struct {
		name    string
		origins []string
	}{
		{"different host", []string{"http://other.example"}},
		{"different port", []string{"http://127.0.0.1"}},
		{"different scheme", []string{"https" + strings.TrimPrefix(server.URL, "http")}},
		{"opaque origin", []string{"null"}},
		{"missing origin", nil},
		{"empty origin", []string{""}},
		{"duplicate origin", []string{server.URL, "http://other.example"}},
		{"path in origin", []string{server.URL + "/path"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkUpgrade(t, wsURL, http.Header{"Origin": tc.origins}, http.StatusForbidden)
		})
	}
	headers := http.Header{"Origin": {server.URL}}
	withoutToken, _, _ := strings.Cut(wsURL, "?")
	checkUpgrade(t, withoutToken, headers, http.StatusForbidden)
	checkUpgrade(t, withoutToken+"?token=wrong", headers, http.StatusForbidden)
	checkUpgrade(t, wsURL, headers, http.StatusSwitchingProtocols)
}

func checkUpgrade(t *testing.T, address string, headers http.Header, want int) {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(address, headers)
	if conn != nil {
		defer conn.Close()
	}
	if resp == nil {
		t.Fatalf("no handshake response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want || (err == nil) != (want == http.StatusSwitchingProtocols) {
		t.Fatalf("handshake status %d, want %d (error %v)", resp.StatusCode, want, err)
	}
}

func TestRelayWebSocketLogin(t *testing.T) {
	t.Setenv("MOTTY_PUBLIC_HOST", "")
	t.Setenv("MOTTY_SECURE_COOKIES", "0")
	login, err := newAuth("127.0.0.1:0", "test-password", "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(login.wrap(forwardHandler(login.upgrader(), "")))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/forward"
	headers := http.Header{"Origin": {server.URL}}
	checkUpgrade(t, wsURL, headers, http.StatusUnauthorized)

	req := httptest.NewRequest(http.MethodPost, server.URL+"/login", strings.NewReader("password=test-password"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", server.URL)
	resp := httptest.NewRecorder()
	login.wrap(http.HandlerFunc(login.login)).ServeHTTP(resp, req)
	cookies := resp.Result().Cookies()
	if resp.Code != http.StatusSeeOther || len(cookies) != 1 {
		t.Fatalf("login status %d, got %d cookies", resp.Code, len(cookies))
	}
	headers.Set("Cookie", cookies[0].Name+"="+cookies[0].Value)
	checkUpgrade(t, wsURL, headers, http.StatusSwitchingProtocols)
	headers.Set("Origin", "http://other.example")
	checkUpgrade(t, wsURL, headers, http.StatusForbidden)
}

func TestRelayRequiresCredentials(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:8090", "localhost:8090", "[::1]:8090", ":8090", "0.0.0.0:8090"} {
		if _, err := newAuth(listen, "", ""); err == nil {
			t.Errorf("accepted %s without a password or token", listen)
		}
	}
}

func TestRelayLoopbackHost(t *testing.T) {
	t.Setenv("MOTTY_SECURE_COOKIES", "0")
	t.Setenv("MOTTY_PUBLIC_HOST", "")
	checkRelayHTTP(t, "127.0.0.1:8090", "", 204)
	checkRelayHTTP(t, "localhost:8090", "http://localhost:8090", 204)
	checkRelayHTTP(t, "[::1]:8090", "http://[::1]:8090", 204)
	checkRelayHTTP(t, "other.example:8090", "http://other.example:8090", 403)
	checkRelayHTTP(t, "other.example:8090", "", 403)
	checkRelayHTTP(t, "localhost:8090", "http://other.example:8090", 403)
	checkRelayHTTP(t, "localhost:8090", "null", 403)
}

func TestRelayProxyHostAndScheme(t *testing.T) {
	t.Setenv("MOTTY_SECURE_COOKIES", "1")
	t.Setenv("MOTTY_PUBLIC_HOST", "relay.example:8443")
	checkRelayHTTP(t, "relay.example:8443", "https://relay.example:8443", 204)
	checkRelayHTTP(t, "relay.example:8443", "http://relay.example:8443", 403)
	checkRelayHTTP(t, "relay.example", "https://relay.example", 403)
	checkRelayHTTP(t, "other.example:8443", "https://other.example:8443", 403)
	checkRelayHTTP(t, "localhost:8090", "", 403)
}

func checkRelayHTTP(t *testing.T, host, origin string, want int) {
	t.Helper()
	login, err := newAuth("127.0.0.1:8090", "", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	handler := login.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/state/commit?token=test-token", nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("X-Forwarded-Host", "relay.example:8443")
	req.Header.Set("X-Forwarded-Proto", "http")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != want {
		t.Errorf("Host %q, Origin %q: status %d, want %d", host, origin, resp.Code, want)
	}
}

func TestLoginPreservesLiteralPasswordQuotes(t *testing.T) {
	// Compose list syntax can pass the quotes in MOTTY_PASSWORD='sample'
	// through to the relay. They are valid password characters.
	t.Setenv("MOTTY_PASSWORD", "'sample'")
	login, err := newAuth("127.0.0.1:0", envOr("MOTTY_PASSWORD", "MOTTY_RELAY_PASSWORD"), "")
	if err != nil {
		t.Fatal(err)
	}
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
