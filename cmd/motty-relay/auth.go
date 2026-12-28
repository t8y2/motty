package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/language"
	"motty/internal/ai/mcp"
)

// The relay's browser login. A deployment with MOTTY_PASSWORD serves the
// page only after the password is entered; the session cookie then authorizes
// the page's API calls and its WebSockets. Without a password, the relay requires
// a shared token on the API and WebSocket endpoints, even on loopback.
const (
	sessionCookie    = "motty_session"
	sessionTTL       = 7 * 24 * time.Hour
	loginBodyLimit   = 64 << 10
	captchaThreshold = 3
	captchaTTL       = 5 * time.Minute
)

type auth struct {
	password   string
	secure     bool
	local      bool
	publicHost string

	mu       sync.Mutex
	sessions map[string]time.Time
	attempts map[string]*loginAttempt
	captchas map[string]captchaEntry
}

type loginAttempt struct {
	failures int
	until    time.Time
	last     time.Time
}

type captchaEntry struct {
	answer  string
	svg     string
	expires time.Time
}

func newAuth(listen, password, token string) (*auth, error) {
	if password == "" && token == "" {
		return nil, errors.New("refusing to serve without credentials, even on loopback: set MOTTY_PASSWORD or supply -token/MOTTY_TOKEN")
	}
	return &auth{
		password:   password,
		local:      loopbackHost(listen),
		publicHost: os.Getenv("MOTTY_PUBLIC_HOST"),
		secure:     envOr("MOTTY_SECURE_COOKIES", "MOTTY_RELAY_SECURE_COOKIES") == "1",
		sessions:   map[string]time.Time{},
		attempts:   map[string]*loginAttempt{},
		captchas:   map[string]captchaEntry{},
	}, nil
}

func loopbackHost(addr string) bool {
	host := (&url.URL{Host: addr}).Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// A browser can send matching Host and Origin for a DNS name that resolves
// to loopback. Only accept local names there unless a proxy host is pinned.
func (a *auth) allowedHost(host string) bool {
	if a.publicHost != "" {
		return strings.EqualFold(host, a.publicHost)
	}
	return host != "" && (!a.local || loopbackHost(host))
}

// Compare the complete serialized origin, including the port. A TLS proxy
// preserves Host and sets secure mode in the relay configuration.
func (a *auth) sameOrigin(r *http.Request) bool {
	scheme := "http://"
	if a.secure || r.TLS != nil {
		scheme = "https://"
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && r.Host != "" && strings.EqualFold(origins[0], scheme+r.Host)
}

func (a *auth) enabled() bool { return a.password != "" }

// wrap authenticates every request except the login page and its assets, and
// the health check. A page request is sent to the login page; an API or
// WebSocket call that is not authenticated gets 401 and the page reports it.
func (a *auth) wrap(next http.Handler) http.Handler {
	return a.routes(next, nil)
}

// Only the exact MCP endpoint uses bearer authentication in place of
// browser credentials. Never forward that exception to the general mux.
func (a *auth) routes(next, agents http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Normal HTTP requests can omit Origin. The WebSocket upgrader
		// requires it even when the caller has a valid session or token.
		if !a.allowedHost(r.Host) || (len(r.Header.Values("Origin")) != 0 && !a.sameOrigin(r)) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == mcp.Path && agents != nil {
			if len(r.Header.Values("Origin")) != 0 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			agents.ServeHTTP(w, r)
			return
		}
		if !a.enabled() || strings.HasPrefix(r.URL.Path, "/login") || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		if a.authenticated(w, r) {
			next.ServeHTTP(w, r)
			return
		}
		if wantsHTML(r) {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func wantsHTML(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// authenticated reports whether the request carries a live session. A live one
// slides forward, so a page kept open does not log out mid-session.
func (a *auth) authenticated(w http.ResponseWriter, r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return false
	}
	now := time.Now()
	a.mu.Lock()
	expiry, ok := a.sessions[cookie.Value]
	if ok && now.Before(expiry) {
		a.sessions[cookie.Value] = now.Add(sessionTTL)
	}
	a.mu.Unlock()
	if !ok || !now.Before(expiry) {
		return false
	}
	if w != nil {
		http.SetCookie(w, a.cookie(cookie.Value, r))
	}
	return true
}

func (a *auth) cookie(value string, r *http.Request) *http.Cookie {
	secure := a.secure || r.TLS != nil
	return &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: int(sessionTTL / time.Second),
	}
}

func (a *auth) loginPage(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if a.authenticated(w, r) {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	a.renderLogin(w, r, http.StatusOK, "", next)
}

func (a *auth) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, loginBodyLimit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad login", http.StatusBadRequest)
		return
	}
	next := safeNext(r.PostForm.Get("next"))
	client := clientIP(r)
	if wait := a.blocked(client); wait > 0 {
		a.renderLogin(w, r, http.StatusTooManyRequests, "tooMany", next)
		return
	}
	// After a few failures the login asks for a code as well. The code is
	// checked first: a bot that cannot read it never reaches the password
	// comparison. A wrong code counts as a failure like a wrong password.
	if a.needsCaptcha(client) && !a.checkCaptcha(r.PostForm.Get("captcha_id"), r.PostForm.Get("captcha")) {
		a.failed(client)
		time.Sleep(400 * time.Millisecond)
		a.renderLogin(w, r, http.StatusUnauthorized, "wrongCaptcha", next)
		return
	}
	given := r.PostForm.Get("password")
	if subtle.ConstantTimeCompare([]byte(given), []byte(a.password)) != 1 {
		a.failed(client)
		// A short pause makes the page feel deliberate and slows guessing.
		time.Sleep(400 * time.Millisecond)
		a.renderLogin(w, r, http.StatusUnauthorized, "wrong", next)
		return
	}
	a.succeeded(client)
	value := randomSessionID()
	a.mu.Lock()
	a.sessions[value] = time.Now().Add(sessionTTL)
	a.pruneLocked()
	a.mu.Unlock()
	http.SetCookie(w, a.cookie(value, r))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *auth) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// needsCaptcha reports whether the client has failed enough times that the
// login should ask for a code.
func (a *auth) needsCaptcha(client string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[client]
	return attempt != nil && attempt.failures >= captchaThreshold
}

// newCaptcha makes a code, keeps its answer and picture, and returns the id the
// form carries.
func (a *auth) newCaptcha() string {
	digits := make([]byte, 4)
	for index := range digits {
		digits[index] = '0' + byte(randomDigit())
	}
	id := randomSessionID()[:24]
	entry := captchaEntry{answer: string(digits), svg: renderCaptchaSVG(string(digits)), expires: time.Now().Add(captchaTTL)}
	a.mu.Lock()
	a.captchas[id] = entry
	a.pruneLocked()
	a.mu.Unlock()
	return id
}

// checkCaptcha verifies and consumes one code.
func (a *auth) checkCaptcha(id, given string) bool {
	a.mu.Lock()
	entry, found := a.captchas[id]
	delete(a.captchas, id)
	a.mu.Unlock()
	if !found || time.Now().After(entry.expires) {
		return false
	}
	given = strings.TrimSpace(given)
	return subtle.ConstantTimeCompare([]byte(given), []byte(entry.answer)) == 1
}

func (a *auth) captchaImage(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	entry, found := a.captchas[r.URL.Query().Get("id")]
	a.mu.Unlock()
	if !found || time.Now().After(entry.expires) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(entry.svg))
}

func (a *auth) blocked(client string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[client]
	if attempt == nil {
		return 0
	}
	if wait := time.Until(attempt.until); wait > 0 {
		return wait
	}
	return 0
}

func (a *auth) failed(client string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[client]
	if attempt == nil {
		attempt = &loginAttempt{}
		a.attempts[client] = attempt
	}
	attempt.failures++
	attempt.last = time.Now()
	if attempt.failures >= 5 {
		delay := time.Minute * time.Duration(attempt.failures-4)
		if delay > 15*time.Minute {
			delay = 15 * time.Minute
		}
		attempt.until = time.Now().Add(delay)
	}
}

func (a *auth) succeeded(client string) {
	a.mu.Lock()
	delete(a.attempts, client)
	a.mu.Unlock()
}

// pruneLocked drops expired sessions, attempt counters and codes so a
// long-lived relay does not accumulate them.
func (a *auth) pruneLocked() {
	now := time.Now()
	for id, expiry := range a.sessions {
		if now.After(expiry) {
			delete(a.sessions, id)
		}
	}
	for client, attempt := range a.attempts {
		// A counter is kept while it still guards the client (recent failures
		// and any lockout) and forgotten a day after the last attempt.
		if now.After(attempt.until) && now.Sub(attempt.last) > 24*time.Hour {
			delete(a.attempts, client)
		}
	}
	for id, entry := range a.captchas {
		if now.After(entry.expires) {
			delete(a.captchas, id)
		}
	}
}

func randomSessionID() string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		// crypto/rand cannot fail on the platforms the relay runs on; a value
		// nobody can guess is still required, so a short read is fatal.
		panic("relay: no randomness for a session: " + err.Error())
	}
	return hex.EncodeToString(raw)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// safeNext keeps the post-login redirect on this relay.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") ||
		strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/full.html"
	}
	return next
}

// Login precedes access to saved settings. Respect the browser's preference
// order and quality weights, matching only languages with a login page.
func loginLanguage(header string) string {
	tags, _, _ := language.ParseAcceptLanguage(header)
	for _, tag := range tags {
		base, _, _ := tag.Raw()
		switch base.String() {
		case "zh":
			return "zh-CN"
		case "ru":
			return "ru"
		case "en":
			return "en"
		}
	}
	return "en"
}

var loginText = map[string]map[string]string{
	"en": {
		"wrong": "Wrong password", "wrongCaptcha": "Incorrect code",
		"tooMany": "Too many attempts; try again later",
		"submit":  "Sign in", "placeholder": "Password", "captcha": "Code",
	},
	"zh-CN": {
		"wrong": "密码错误", "wrongCaptcha": "验证码错误",
		"tooMany": "尝试次数过多，请稍后再试",
		"submit":  "登录", "placeholder": "密码", "captcha": "验证码",
	},
	"ru": {
		"wrong": "Неверный пароль", "wrongCaptcha": "Неверный код",
		"tooMany": "Слишком много попыток. Попробуйте позже.",
		"submit":  "Войти", "placeholder": "Пароль", "captcha": "Код",
	},
}

// randomDigit draws one decimal digit: the code is short-lived and only has to
// be unguessable, so the operating system's random source is used.
func randomDigit() int {
	value, err := rand.Int(rand.Reader, big.NewInt(10))
	if err != nil {
		panic("relay: no randomness for a code: " + err.Error())
	}
	return int(value.Int64())
}

// digitGlyphs are the 5×7 cells of the ten digits, a dot-matrix font that needs
// no font files on the server.
var digitGlyphs = [10][7]string{
	{"01110", "10001", "10011", "10101", "11001", "10001", "01110"},
	{"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
	{"01110", "10001", "00001", "00010", "00100", "01000", "11111"},
	{"11111", "00010", "00100", "00010", "00001", "10001", "01110"},
	{"00010", "00110", "01010", "10010", "11111", "00010", "00010"},
	{"11111", "10000", "11110", "00001", "00001", "10001", "01110"},
	{"00110", "01000", "10000", "11110", "10001", "10001", "01110"},
	{"11111", "00001", "00010", "00100", "01000", "01000", "01000"},
	{"01110", "10001", "10001", "01110", "10001", "10001", "01110"},
	{"01110", "10001", "10001", "01111", "00001", "00010", "01100"},
}

// renderCaptchaSVG draws the digits as jittered dot-matrix cells with noise, so
// the page shows a picture rather than the code itself.
func renderCaptchaSVG(code string) string {
	var svg strings.Builder
	svg.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="148" height="48" viewBox="0 0 148 48">`)
	svg.WriteString(`<rect width="148" height="48" rx="6" fill="#e6edf3"/>`)
	colors := []string{"#1f2937", "#111827", "#334155", "#0f172a", "#1e293b"}
	for index := 0; index < len(code); index++ {
		glyph := digitGlyphs[int(code[index]-'0')]
		angle := randomDigit()%25 - 12
		left, top := 10+index*34, 6+randomDigit()%3
		svg.WriteString(fmt.Sprintf(`<g transform="translate(%d %d) rotate(%d 7.5 17.5)">`, left, top, angle))
		for row := 0; row < 7; row++ {
			for column := 0; column < 5; column++ {
				if glyph[row][column] != '1' {
					continue
				}
				x := column*3 + randomDigit()%2
				y := row*5 + randomDigit()%2
				svg.WriteString(fmt.Sprintf(`<rect x="%d" y="%d" width="3" height="3" rx="0.5" fill="%s"/>`,
					x, y, colors[randomDigit()%len(colors)]))
			}
		}
		svg.WriteString(`</g>`)
	}
	for line := 0; line < 2; line++ {
		svg.WriteString(fmt.Sprintf(`<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#64748b" stroke-width="1" opacity="0.5"/>`,
			randomDigit()*4, randomDigit()*4+8, 100+randomDigit()*4, randomDigit()*4+8))
	}
	svg.WriteString(`</svg>`)
	return svg.String()
}

var loginTemplate = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="{{.Language}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Motty</title>
<style>
  body { margin: 0; height: 100vh; display: flex; align-items: center; justify-content: center;
         background: #0d1117; color: #e6edf3; font: 14px system-ui, -apple-system, sans-serif; }
  form { width: 300px; padding: 28px; display: flex; flex-direction: column; gap: 12px;
         background: #161b22; border: 1px solid #30363d; border-radius: 10px; }
  .logo { width: 138px; height: 36px; margin: 0 0 4px; }
  input[type=password], input[type=text] { padding: 9px 10px; font: inherit; color: inherit;
         background: #0d1117; border: 1px solid #30363d; border-radius: 6px; }
  input[type=password]:focus, input[type=text]:focus { outline: none; border-color: #388bfd; }
  button { padding: 9px; font: inherit; color: #fff; background: #238636;
           border: 0; border-radius: 6px; cursor: pointer; }
  button:hover { background: #2ea043; }
  .captcha { display: flex; gap: 10px; align-items: center; }
  .captcha img { border-radius: 6px; }
  .captcha input { flex: 1; min-width: 0; }
  .error { color: #f85149; font-size: 13px; }
</style>
</head>
<body>
<form method="post" action="/login">
  <img class="logo" src="/login/logo.png" alt="Motty">
  <input type="password" name="password" placeholder="{{.Placeholder}}" autofocus required>
  {{if .HasCaptcha}}
  <div class="captcha">
    <img src="/login/captcha?id={{.CaptchaID}}" width="148" height="48" alt="">
    <input type="text" name="captcha" placeholder="{{.CaptchaPlaceholder}}" inputmode="numeric" autocomplete="off" required>
  </div>
  <input type="hidden" name="captcha_id" value="{{.CaptchaID}}">
  {{end}}
  <input type="hidden" name="next" value="{{.Next}}">
  {{if .Error}}<div class="error">{{.Error}}</div>{{end}}
  <button type="submit">{{.Submit}}</button>
</form>
</body>
</html>`))

func (a *auth) renderLogin(w http.ResponseWriter, r *http.Request, status int, messageKey, next string) {
	captchaID := ""
	if a.needsCaptcha(clientIP(r)) {
		captchaID = a.newCaptcha()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	lang := loginLanguage(r.Header.Get("Accept-Language"))
	text := loginText[lang]
	_ = loginTemplate.Execute(w, struct {
		Language, Placeholder, CaptchaPlaceholder, Submit, Error, Next, CaptchaID string
		HasCaptcha                                                                bool
	}{
		Language:           lang,
		Placeholder:        text["placeholder"],
		CaptchaPlaceholder: text["captcha"],
		Submit:             text["submit"],
		Error:              text[messageKey],
		Next:               next,
		CaptchaID:          captchaID,
		HasCaptcha:         captchaID != "",
	})
}
