package sessionimport

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

// WindTerm keeps its sessions in user.sessions under a profile's terminal
// folder. A saved login is session.autoLogin: a JSON object with session.user,
// PasswordEnabled and Password, or the same JSON encrypted with AES-256-CBC
// and stored as base64. The key is PBKDF2-HMAC-SHA3-512 over WindTerm's master
// password (empty when none is set) salted with the profile's
// application.fingerprint from user.config, 100000 rounds producing a 32-byte
// AES key followed by a 16-byte IV. Shared one-key logins live in
// onekeys.config beside the sessions and use the same encrypted payload.
// WindTerm has no verifier for the master password, so it is checked by
// decrypting a saved login.
const (
	windTermProfileConfigFile = "user.config"
	windTermOneKeysConfigFile = "onekeys.config"
	windTermPBKDF2Iterations  = 100_000
	windTermDerivedLength     = 48
	windTermAESKeyLength      = 32
	windTermAESIVLength       = 16
)

// ErrWindTermUnlock is returned when the master password does not decrypt any
// saved login. It never contains decrypted data.
var ErrWindTermUnlock = errors.New("could not unlock the WindTerm saved logins")

// windTermJSONString reads a WindTerm field that is normally a JSON string,
// such as session.autoLogin or a one-key account's auth. WindTerm may also
// write a plaintext JSON object there; anything else is remembered as invalid
// so one damaged session does not fail the whole file.
type windTermJSONString struct {
	value   string
	invalid bool
}

func (field *windTermJSONString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) == nil {
			field.value = strings.TrimSpace(text)
			return nil
		}
	}
	if trimmed[0] == '{' {
		field.value = string(trimmed)
		return nil
	}
	field.invalid = true
	return nil
}

// windTermSession is one entry of WindTerm's user.sessions, a JSON array it
// keeps under profiles/<profile>/terminal/. session.autoExecution is the
// command WindTerm types after authentication; its delay has no Motty
// counterpart because the command waits for the shell's prompt instead.
type windTermSession struct {
	Label         string             `json:"session.label"`
	Group         string             `json:"session.group"`
	Target        string             `json:"session.target"`
	Port          lenientInt         `json:"session.port"`
	Protocol      string             `json:"session.protocol"`
	User          string             `json:"session.user"`
	OneKey        string             `json:"session.oneKey"`
	Identity      string             `json:"session.identityFile"`
	IdentityWin   string             `json:"ssh.identityFilePath.windows"`
	IdentityMac   string             `json:"ssh.identityFilePath.macos"`
	IdentityLinux string             `json:"ssh.identityFilePath.linux"`
	IdentityPlain string             `json:"ssh.identityFilePath"`
	AutoExecution string             `json:"session.autoExecution"`
	AutoLogin     windTermJSONString `json:"session.autoLogin"`
}

// windTermOneKeyEntry is one reusable login in onekeys.config. Only SSH
// accounts and generic account entries are read.
type windTermOneKeyEntry struct {
	Name string             `json:"name"`
	Type string             `json:"type"`
	UUID string             `json:"uuid"`
	Auth windTermJSONString `json:"auth"`
}

// windTermLogin is the saved login payload carried by session.autoLogin or a
// one-key account's auth. The payload uses session.user for the login name;
// one-key files have used several aliases for the same two fields.
type windTermLogin struct {
	SessionUser     string          `json:"session.user"`
	Username        string          `json:"username"`
	User            string          `json:"user"`
	Login           string          `json:"login"`
	Account         string          `json:"account"`
	PasswordEnabled *bool           `json:"PasswordEnabled"`
	Password        string          `json:"Password"`
	Pass            string          `json:"pass"`
	Secret          string          `json:"secret"`
	PublicKey       json.RawMessage `json:"Public Key"`
}

func (login windTermLogin) user() string {
	for _, candidate := range []string{login.Username, login.User, login.SessionUser, login.Login, login.Account} {
		if value := strings.TrimSpace(candidate); value != "" {
			return value
		}
	}
	return ""
}

func (login windTermLogin) password() string {
	for _, candidate := range []string{login.Password, login.Pass, login.Secret} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

func (login windTermLogin) passwordEnabled() bool {
	return login.PasswordEnabled == nil || *login.PasswordEnabled
}

func (login windTermLogin) publicKey() (string, string) {
	raw := bytes.TrimSpace(login.PublicKey)
	if len(raw) == 0 || raw[0] != '{' {
		return "", ""
	}
	var key struct {
		WindowsPath string `json:"windows.path"`
		WindowsPass string `json:"windows.pass"`
		MacOSPath   string `json:"macos.path"`
		MacOSPass   string `json:"macos.pass"`
		LinuxPath   string `json:"linux.path"`
		LinuxPass   string `json:"linux.pass"`
	}
	if json.Unmarshal(raw, &key) != nil {
		return "", ""
	}
	path := windTermPlatformPath(key.WindowsPath, key.MacOSPath, key.LinuxPath)
	passphrase := ""
	for _, candidate := range []string{key.WindowsPass, key.MacOSPass, key.LinuxPass} {
		if candidate != "" {
			passphrase = candidate
			break
		}
	}
	return path, passphrase
}

type windTermProfile struct {
	fingerprint   string
	masterEnabled bool
}

// WindTermSessions is an opened WindTerm user.sessions file together with its
// profile's user.config and onekeys.config. Read imports the saved logins that
// need no master password (WindTerm encrypts with an empty password when its
// master password is off); Unlock imports them with the master password the
// user enters.
type WindTermSessions struct {
	name         string
	path         string
	profile      windTermProfile
	sessions     []windTermSession
	oneKeys      map[string]windTermOneKeyEntry
	hasEncrypted bool
	openWarnings []string
}

// OpenWindTermSessions reads a WindTerm user.sessions file and the profile
// files beside it without decrypting any saved login.
func OpenWindTermSessions(path string) (*WindTermSessions, error) {
	text, err := readFile(path)
	if err != nil {
		return nil, err
	}
	var rawSessions []json.RawMessage
	if err := json.Unmarshal([]byte(text), &rawSessions); err != nil {
		return nil, errors.New("not a WindTerm sessions file: it is not a JSON list of sessions")
	}
	source := &WindTermSessions{
		name:    filepath.Base(path),
		path:    path,
		profile: loadWindTermProfile(path),
	}
	for _, raw := range rawSessions {
		var session windTermSession
		if err := json.Unmarshal(raw, &session); err != nil {
			source.openWarnings = append(source.openWarnings, fmt.Sprintf("%s: a session entry is not readable JSON; skipped", source.name))
			continue
		}
		source.sessions = append(source.sessions, session)
	}
	source.oneKeys = loadWindTermOneKeys(path, source)
	for _, session := range source.sessions {
		if !windTermIsSSH(session.Protocol) {
			continue
		}
		if windTermFieldEncrypted(session.AutoLogin) {
			source.hasEncrypted = true
		}
		if uuid := strings.TrimSpace(session.OneKey); uuid != "" {
			if account, found := source.oneKeys[uuid]; found && windTermFieldEncrypted(account.Auth) {
				source.hasEncrypted = true
			}
		}
	}
	return source, nil
}

// RequiresUnlock reports whether the file holds saved logins encrypted with a
// master password the user has to enter. Without a fingerprint they cannot be
// decrypted at all, so asking for one would not help.
func (source *WindTermSessions) RequiresUnlock() bool {
	return source.profile.masterEnabled && source.hasEncrypted && source.profile.fingerprint != ""
}

// Read imports the sessions without a master password. When WindTerm's master
// password is off, the saved logins are encrypted with the empty password and
// are read here; with it on, hosts arrive without their encrypted logins.
func (source *WindTermSessions) Read() (Result, error) {
	var cipher *windTermCipher
	if source.hasEncrypted && source.profile.fingerprint != "" && !source.profile.masterEnabled {
		cipher = newWindTermCipher(nil, source.profile.fingerprint)
		defer cipher.clear()
	}
	result, _ := source.build(cipher)
	return result, nil
}

// Unlock decrypts the saved logins with WindTerm's master password and returns
// the sessions with their accounts and login passwords. The password and
// derived key are not kept on the source.
func (source *WindTermSessions) Unlock(master []byte) (Result, error) {
	if !source.RequiresUnlock() {
		return source.Read()
	}
	if len(master) == 0 {
		return Result{}, ErrWindTermUnlock
	}
	cipher := newWindTermCipher(master, source.profile.fingerprint)
	defer cipher.clear()
	result, decrypted := source.build(cipher)
	if decrypted == 0 {
		return Result{}, ErrWindTermUnlock
	}
	return result, nil
}

// ParseWindTerm reads a WindTerm user.sessions file. Saved logins that need a
// master password are left to OpenWindTermSessions and Unlock.
func ParseWindTerm(path string) (Result, error) {
	source, err := OpenWindTermSessions(path)
	if err != nil {
		return Result{}, err
	}
	return source.Read()
}

func loadWindTermProfile(sessionsPath string) windTermProfile {
	path := filepath.Join(filepath.Dir(filepath.Dir(sessionsPath)), windTermProfileConfigFile)
	text, err := readFile(path)
	if err != nil {
		return windTermProfile{}
	}
	var config struct {
		Fingerprint    string          `json:"application.fingerprint"`
		MasterPassword json.RawMessage `json:"application.masterPassword"`
		Application    *struct {
			Fingerprint    string          `json:"fingerprint"`
			MasterPassword json.RawMessage `json:"masterPassword"`
		} `json:"application"`
	}
	if json.Unmarshal([]byte(text), &config) != nil {
		return windTermProfile{}
	}
	profile := windTermProfile{fingerprint: config.Fingerprint, masterEnabled: windTermConfigFlag(config.MasterPassword)}
	if config.Application != nil {
		if profile.fingerprint == "" {
			profile.fingerprint = config.Application.Fingerprint
		}
		if len(config.MasterPassword) == 0 {
			profile.masterEnabled = windTermConfigFlag(config.Application.MasterPassword)
		}
	}
	return profile
}

func windTermConfigFlag(raw json.RawMessage) bool {
	var flag bool
	if json.Unmarshal(raw, &flag) == nil {
		return flag
	}
	var number float64
	if json.Unmarshal(raw, &number) == nil {
		return number == 1
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		return strings.EqualFold(text, "true") || text == "1"
	}
	return false
}

func windTermSiblingFile(dir, name string) string {
	candidate := filepath.Join(dir, name)
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return candidate
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), name) {
			return filepath.Join(dir, entry.Name())
		}
	}
	return ""
}

func loadWindTermOneKeys(sessionsPath string, source *WindTermSessions) map[string]windTermOneKeyEntry {
	oneKeys := map[string]windTermOneKeyEntry{}
	path := windTermSiblingFile(filepath.Dir(sessionsPath), windTermOneKeysConfigFile)
	if path == "" {
		return oneKeys
	}
	text, err := readFile(path)
	if err != nil {
		source.openWarnings = append(source.openWarnings, fmt.Sprintf("%s: %v", filepath.Base(path), err))
		return oneKeys
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal([]byte(text), &rawEntries); err != nil {
		source.openWarnings = append(source.openWarnings, fmt.Sprintf("%s: onekeys.config is not a JSON list of saved logins; it was not read", source.name))
		return oneKeys
	}
	for _, raw := range rawEntries {
		var entry windTermOneKeyEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			continue
		}
		uuid := strings.TrimSpace(entry.UUID)
		kind := strings.TrimSpace(entry.Type)
		if uuid == "" || kind != "" && !strings.EqualFold(kind, "SshOneKey") && !strings.EqualFold(kind, "AccountOneKey") {
			continue
		}
		if _, seen := oneKeys[uuid]; seen {
			continue
		}
		oneKeys[uuid] = entry
	}
	return oneKeys
}

func windTermIsSSH(protocol string) bool {
	switch strings.ToUpper(strings.TrimSpace(protocol)) {
	case "", "SSH":
		return true
	}
	return false
}

func windTermFieldEncrypted(field windTermJSONString) bool {
	if field.invalid || field.value == "" {
		return false
	}
	return !strings.HasPrefix(field.value, "{") && !strings.HasPrefix(field.value, "\"")
}

func windTermIdentityPath(session windTermSession) string {
	for _, candidate := range []string{session.Identity, windTermPlatformPath(session.IdentityWin, session.IdentityMac, session.IdentityLinux), session.IdentityPlain} {
		if value := strings.TrimSpace(candidate); value != "" {
			return value
		}
	}
	return ""
}

// windTermPlatformPath picks the key path of this system from the three
// WindTerm keeps, or the first one there is.
func windTermPlatformPath(windows, macOS, linux string) string {
	paths := []string{windows, macOS, linux}
	switch runtime.GOOS {
	case "darwin":
		paths = []string{macOS, windows, linux}
	case "linux":
		paths = []string{linux, windows, macOS}
	}
	for _, path := range paths {
		if path = strings.TrimSpace(path); path != "" {
			return path
		}
	}
	return ""
}

func (source *WindTermSessions) build(cipher *windTermCipher) (Result, int) {
	var result Result
	for _, warning := range source.openWarnings {
		result.warn("%s", warning)
	}
	shortened := false
	unreadable := 0
	decrypted := 0
	for _, session := range source.sessions {
		if session.Target == "" && session.Protocol == "" && session.Label == "" {
			continue
		}
		kind := SSH
		switch strings.ToUpper(strings.TrimSpace(session.Protocol)) {
		case "", "SSH":
		case "TELNET":
			kind = Telnet
		default:
			result.Skipped++
			continue
		}
		host, targetUser := session.Target, ""
		if at := strings.LastIndexByte(host, '@'); at >= 0 {
			host, targetUser = host[at+1:], host[:at]
		}
		user := session.User
		password := ""
		keyPath := windTermIdentityPath(session)
		plainSecret := false
		if kind == SSH {
			var (
				login     windTermLogin
				ok        bool
				plaintext bool
				encrypted bool
				linked    bool
			)
			if uuid := strings.TrimSpace(session.OneKey); uuid != "" {
				if account, found := source.oneKeys[uuid]; found {
					linked = true
					login, ok, plaintext, encrypted = windTermDecodeLogin(account.Auth, cipher)
					if account.Auth.invalid {
						ok = false
					}
				}
			}
			if !linked {
				login, ok, plaintext, encrypted = windTermDecodeLogin(session.AutoLogin, cipher)
			}
			if encrypted && ok {
				decrypted++
			}
			if !ok {
				unreadable++
			} else {
				if linked {
					if accountUser := login.user(); accountUser != "" {
						user = accountUser
					}
				} else if user == "" {
					user = login.user()
				}
				if linked || login.passwordEnabled() {
					password = login.password()
				}
				publicKeyPath, publicKeyPass := login.publicKey()
				if publicKeyPath != "" && keyPath == "" {
					keyPath = publicKeyPath
				}
				plainSecret = plaintext && (login.password() != "" || publicKeyPass != "")
			}
		} else {
			user, password = "", ""
		}
		if user == "" {
			user = targetUser
		}
		var settings *SSHSettings
		if kind == SSH && keyPath != "" {
			if key, ok := localKeyPath(keyPath); ok {
				settings = &SSHSettings{IdentityFiles: []string{key}, KeepDefaultIdentities: true}
			} else {
				result.Keys++
			}
		}
		group, cut := windTermGroup(session.Group)
		shortened = shortened || cut
		before := len(result.Entries)
		result.add(Entry{
			Name: session.Label, Group: group,
			Protocol: kind, Host: host, Port: int(session.Port), User: user, Password: password,
			SSHSettings: settings, Command: session.AutoExecution, Source: source.name,
		})
		if len(result.Entries) > before && plainSecret {
			result.PlainSecrets++
		}
	}
	if unreadable > 0 {
		result.warn("%s: %d saved logins could not be read", source.name, unreadable)
	}
	if shortened {
		result.warn("%s: folders nested more than %d levels deep were shortened", source.name, maxGroupDepth)
	}
	return result, decrypted
}

func windTermDecodeLogin(field windTermJSONString, cipher *windTermCipher) (windTermLogin, bool, bool, bool) {
	if field.invalid {
		return windTermLogin{}, false, false, false
	}
	value := field.value
	if value == "" {
		return windTermLogin{}, true, false, false
	}
	if strings.HasPrefix(value, "{") || strings.HasPrefix(value, "\"") {
		data := []byte(value)
		if value[0] == '"' {
			var inner string
			if json.Unmarshal(data, &inner) != nil {
				return windTermLogin{}, false, false, false
			}
			data = []byte(inner)
		}
		login, ok := parseWindTermLogin(data)
		return login, ok, ok, false
	}
	if cipher == nil {
		return windTermLogin{}, false, false, true
	}
	plain, ok := cipher.decrypt(value)
	if !ok {
		return windTermLogin{}, false, false, true
	}
	defer clear(plain)
	login, ok := parseWindTermLogin(plain)
	if !ok {
		return windTermLogin{}, false, false, true
	}
	return login, true, false, true
}

func parseWindTermLogin(data []byte) (windTermLogin, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return windTermLogin{}, false
	}
	var login windTermLogin
	if json.Unmarshal(trimmed, &login) != nil {
		return windTermLogin{}, false
	}
	return login, true
}

type windTermCipher struct {
	key, iv []byte
}

func newWindTermCipher(master []byte, fingerprint string) *windTermCipher {
	material := pbkdf2.Key(master, []byte(fingerprint), windTermPBKDF2Iterations, windTermDerivedLength, func() hash.Hash { return sha3.New512() })
	key := make([]byte, windTermAESKeyLength)
	iv := make([]byte, windTermAESIVLength)
	copy(key, material[:windTermAESKeyLength])
	copy(iv, material[windTermAESKeyLength:windTermDerivedLength])
	clear(material)
	return &windTermCipher{key: key, iv: iv}
}

func (codec *windTermCipher) clear() {
	clear(codec.key)
	clear(codec.iv)
}

func (codec *windTermCipher) decrypt(value string) ([]byte, bool) {
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, false
	}
	block, err := aes.NewCipher(codec.key)
	if err != nil {
		return nil, false
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, codec.iv).CryptBlocks(plain, ciphertext)
	padding := int(plain[len(plain)-1])
	if padding < 1 || padding > aes.BlockSize || padding > len(plain) {
		clear(plain)
		return nil, false
	}
	var expected [aes.BlockSize]byte
	for index := range padding {
		expected[index] = byte(padding)
	}
	if subtle.ConstantTimeCompare(plain[len(plain)-padding:], expected[:padding]) != 1 {
		clear(plain)
		return nil, false
	}
	return plain[:len(plain)-padding], true
}

// windTermGroup turns a WindTerm group into the "/" path Motty keeps. WindTerm
// separates nested folders with ">", so "A>B" is the folder B inside A. A
// backslash, which an older or hand-edited file may use, separates them too.
// Empty folders go, and a path deeper than maxGroupDepth keeps its innermost
// folders; it reports whether it cut.
func windTermGroup(group string) (string, bool) {
	group = strings.ReplaceAll(group, `\`, "/")
	group = strings.ReplaceAll(group, ">", "/")
	var folders []string
	for _, folder := range strings.Split(group, "/") {
		if folder = clean(folder, maxNameLength); folder != "" {
			folders = append(folders, folder)
		}
	}
	cut := len(folders) > maxGroupDepth
	if cut {
		folders = folders[len(folders)-maxGroupDepth:]
	}
	return strings.Join(folders, "/"), cut
}
