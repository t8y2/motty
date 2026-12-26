package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoginLanguageFollowsBrowserPreferences(t *testing.T) {
	login, err := newAuth("127.0.0.1:0", "test-password", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header, lang, submit, message string
	}{
		{"de, ru-RU, en;q=0.8", "ru", "Войти", "Неверный пароль"},
		{"zh-CN;q=0.3, ru;q=0.8", "ru", "Войти", "Неверный пароль"},
		{"en-US, ru;q=0.5", "en", "Sign in", "Wrong password"},
		{"zh-TW, ru;q=0.5", "zh-CN", "登录", "密码错误"},
		{"de, ru;q=0", "en", "Sign in", "Wrong password"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.Header.Set("Accept-Language", tc.header)
		response := httptest.NewRecorder()
		login.renderLogin(response, req, http.StatusUnauthorized, "wrong", "/full.html")
		body := response.Body.String()
		for _, want := range []string{`<html lang="` + tc.lang + `">`, tc.submit, tc.message} {
			if !strings.Contains(body, want) {
				t.Errorf("Accept-Language %q: missing %q", tc.header, want)
			}
		}
	}
}
