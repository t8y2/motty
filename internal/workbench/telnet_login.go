package workbench

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// telnetLoginTimeout bounds how long a new Telnet tab may answer login
	// prompts with its saved account. It is checked on the workbench clock as
	// output arrives, so a quiet terminal schedules no timer.
	telnetLoginTimeout = 60 * time.Second
	// telnetLoginTail is how many trailing output bytes the detector keeps to
	// recognise a prompt split across reads.
	telnetLoginTail = 2048
	// telnetLoginLine bounds the prompt line slice the patterns look at.
	telnetLoginLine = 320
)

var (
	telnetLoginANSI           = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	telnetLoginLast           = regexp.MustCompile(`(?i)(?:^|[\s(\[])(?:last|previous)\s+login(?:\s*[:：>])?\s*$`)
	telnetLoginUserPrompt     = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:user\s*name|username|login|logon|account|userid|user\s*id|user|用户名|帐号|账号|登录|登入)(?:\s*[:：>]\s*|\s+)$`)
	telnetLoginPasswordPrompt = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:password|passwd|passcode|passphrase|pass\s*phrase|pin|密码|口令)(?:\s*[:：>]\s*|\s+)$`)
	telnetLoginContinuePrompt = regexp.MustCompile(`(?i)(?:(?:press|hit)\s+(?:[<\[(]?\s*)?(?:return|enter|any\s+key|space)\b(?:\s*[>\]\)])?\s*(?:to\s+)?(?:continue|get\s+started|start|begin)(?:\s+(?:session|login))?[\s.!:…]*$|(?:请)?按(?:回车键?|任意键|空格键?)(?:继续|开始)[\s。！：…]*$)`)
)

// telnetLogin keeps the prompt exchange of a Telnet login after the saved
// account was read. It answers each prompt at most once (continue, username,
// password), stops when the session reaches a command prompt or its window
// passes, and never sends again after its account was tried. The workbench
// owns it on the terminal's thread; it holds no timer or goroutine.
type telnetLogin struct {
	username     string
	password     string
	hasPassword  bool
	start        time.Duration
	tail         string
	sentWake     bool
	sentUsername bool
	sentPassword bool
	stopped      bool
}

// newTelnetLogin makes a detector for the account, or nil when neither a
// username nor a password exists to send. hasPassword is separate from the
// password value so a saved empty password still answers a password prompt.
func newTelnetLogin(username, password string, hasPassword bool, start time.Duration) *telnetLogin {
	username = strings.TrimSpace(username)
	if username == "" && !hasPassword {
		return nil
	}
	return &telnetLogin{username: username, password: password, hasPassword: hasPassword, start: start}
}

// stop marks the exchange over and drops what it held. The detector never
// sends anything after this.
func (login *telnetLogin) stop() {
	if login == nil {
		return
	}
	login.stopped = true
	login.password = ""
	login.tail = ""
}

// feed reads the output that just arrived and returns up to two lines to send
// (each without its Enter). A line is produced only once per prompt, and at
// most one wake, one username and one password are ever sent.
func (login *telnetLogin) feed(text string, now time.Duration) (lines [2]string, n int) {
	if login == nil || login.stopped {
		return lines, 0
	}
	if now-login.start > telnetLoginTimeout {
		login.stop()
		return lines, 0
	}
	login.tail = telnetLoginAppendTail(login.tail, text)
	plainLines := strings.Split(telnetLoginPlain(login.tail), "\n")
	last := telnetLoginClipLine(plainLines[len(plainLines)-1])

	continueLine := last
	if strings.TrimSpace(continueLine) == "" {
		for index := len(plainLines) - 2; index >= 0; index-- {
			line := telnetLoginClipLine(plainLines[index])
			if strings.TrimSpace(line) == "" {
				continue
			}
			continueLine = line
			break
		}
	}
	if telnetLoginContinuePrompt.MatchString(continueLine) {
		login.tail = ""
		if login.sentWake {
			return lines, 0
		}
		login.sentWake = true
		return lines, 1 // an empty line is the Enter that answers it
	}

	if telnetLoginPasswordPrompt.MatchString(last) {
		if !login.hasPassword {
			// No saved password can answer this prompt; leave it to the user.
			login.stop()
			return lines, 0
		}
		if !login.sentUsername && telnetLoginUsernameBeforePassword(plainLines) {
			login.sentUsername = true
			lines[n] = login.username
			n++
		}
		if !login.sentPassword {
			login.sentPassword = true
			lines[n] = login.password
			n++
		}
		login.stop()
		return lines, n
	}

	if telnetLoginCommandPrompt(last) {
		// The device is already at its command prompt: the login exchange is
		// over, and later prompts belong to programs the user runs.
		login.stop()
		return lines, 0
	}

	if !login.sentUsername && (login.username != "" || login.hasPassword) && telnetLoginIsUsername(last) {
		login.sentUsername = true
		lines[n] = login.username
		n++
		if !login.hasPassword {
			login.stop()
		} else {
			// The next prompt is read from new output, not the line already answered.
			login.tail = ""
		}
	}
	return lines, n
}

// telnetLoginPlain removes terminal escape sequences and turns CR into the
// line break CR LF uses, leaving a text the prompt patterns can read.
func telnetLoginPlain(raw string) string {
	text := telnetLoginANSI.ReplaceAllString(raw, "")
	return strings.ReplaceAll(text, "\r", "\n")
}

// telnetLoginAppendTail appends text and keeps only the trailing window,
// starting at a rune boundary so a split multibyte character never looks like
// prompt text.
func telnetLoginAppendTail(tail, text string) string {
	switch {
	case len(text) >= telnetLoginTail:
		tail = text[len(text)-telnetLoginTail:]
	case len(tail)+len(text) > telnetLoginTail:
		overflow := len(tail) + len(text) - telnetLoginTail
		tail = tail[overflow:] + text
	default:
		tail += text
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

// telnetLoginClipLine keeps the end of an overlong prompt line and starts at
// a rune boundary.
func telnetLoginClipLine(line string) string {
	if len(line) <= telnetLoginLine {
		return line
	}
	line = line[len(line)-telnetLoginLine:]
	for len(line) > 0 && !utf8.RuneStart(line[0]) {
		line = line[1:]
	}
	return line
}

func telnetLoginIsUsername(line string) bool {
	return !telnetLoginLast.MatchString(line) && telnetLoginUserPrompt.MatchString(line)
}

// telnetLoginUsernameBeforePassword reports whether the tail already shows a
// username prompt before its last password prompt, as a device that printed
// both at once or a redraw does.
func telnetLoginUsernameBeforePassword(lines []string) bool {
	passwordIndex := -1
	for index, line := range lines {
		if telnetLoginPasswordPrompt.MatchString(telnetLoginClipLine(line)) {
			passwordIndex = index
		}
	}
	if passwordIndex < 0 {
		return false
	}
	for _, line := range lines[:passwordIndex] {
		if telnetLoginIsUsername(telnetLoginClipLine(line)) {
			return true
		}
	}
	return false
}

// telnetLoginCommandPrompt reports whether the line is a shell or device
// prompt. Account questions and continue prompts are excluded so their colon
// or bracket is never mistaken for one.
func telnetLoginCommandPrompt(line string) bool {
	trimmed := strings.TrimRight(line, " \t")
	if trimmed == "" || len(trimmed) > 200 {
		return false
	}
	if telnetLoginLast.MatchString(trimmed) || telnetLoginUserPrompt.MatchString(trimmed) ||
		telnetLoginPasswordPrompt.MatchString(trimmed) || telnetLoginContinuePrompt.MatchString(trimmed) {
		return false
	}
	switch trimmed[len(trimmed)-1] {
	case '$', '#', '>':
		return true
	}
	return false
}

// newTelnetLogin reads the account a Telnet session signs in with. The login
// name is the host's stored account (never the system user fallback). A
// one-time link password is taken and cleared, never written anywhere; else
// the host's or shared identity's vault password is read only if its key is
// already open. A locked or empty vault leaves the prompt to the user.
func (state *State) newTelnetLogin(session *Session) *telnetLogin {
	if session == nil || session.host.Protocol != protocolTelnet {
		return nil
	}
	if session.promptCredentials {
		conn, ok := session.conn.(*streamConn)
		if !ok {
			return nil
		}
		conn.mu.Lock()
		login := conn.login
		conn.login = nil
		conn.mu.Unlock()
		if login != nil {
			login.start = state.now()
		}
		return login
	}
	username := strings.TrimSpace(state.storedLogin(session.host))
	password := ""
	hasPassword := false
	if link := session.host.linkPassword; link != "" {
		password = link
		session.host.linkPassword = ""
		hasPassword = true
	} else if name := state.passwordName(session); name != "" {
		if value, result := state.vaultSecret(name); result == vaultFound {
			password = value
			hasPassword = true
		}
	}
	return newTelnetLogin(username, password, hasPassword, state.now())
}

// noteTelnetLogin advances the session's Telnet login with output that was
// just written to its screen. The writes it makes go through the shell's own
// input path, bypassing user input so they do not cancel themselves, and are
// sent only once each.
func (state *State) noteTelnetLogin(session *Session, data []byte, hidden bool) {
	t := session.term
	if t == nil || hidden || t.telnetLogin == nil || session.host.Protocol != protocolTelnet || t.shell == nil || t.ended {
		return
	}
	if t.screen == nil || t.screen.Modes().AltScreen {
		t.cancelTelnetLogin()
		return
	}
	login := t.telnetLogin
	t.telnetLoginHandled = true
	lines, n := login.feed(string(data), state.now())
	for index := 0; index < n; index++ {
		payload := make([]byte, 0, len(lines[index])+1)
		payload = append(payload, lines[index]...)
		payload = append(payload, '\r')
		lines[index] = ""
		if !t.writeShellInput(payload) {
			clear(payload)
			for rest := index; rest < len(lines); rest++ {
				lines[rest] = ""
			}
			t.cancelTelnetLogin()
			return
		}
		t.inputSent = true
		t.commandView.prompt = promptCommand{}
		if t.injection.subshell.pending {
			t.injection.subshell.outputSeen = false
		}
		t.noteShellInput(payload)
		clear(payload)
	}
	for index := n; index < len(lines); index++ {
		lines[index] = ""
	}
	if login.stopped {
		t.telnetLogin = nil
	}
}

// cancelTelnetLogin drops an unfinished Telnet login exchange. It runs when the
// user or another input writer takes the terminal, when the shell ends or
// reconnects, and when a full-screen program takes the screen.
func (t *terminal) cancelTelnetLogin() {
	if t == nil || t.telnetLogin == nil {
		return
	}
	t.telnetLogin.stop()
	t.telnetLogin = nil
}
