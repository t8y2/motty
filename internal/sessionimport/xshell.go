package sessionimport

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// xshellDefaultRDPPort is the port an RDP session uses when the .xsh names
// none, matching the Remote Desktop Manager import.
const xshellDefaultRDPPort = 3389

// ErrXshellUnlock is returned when the master password or Windows username and
// SID do not decrypt any saved Xshell session password. It never contains
// decrypted data.
var ErrXshellUnlock = errors.New("could not unlock the Xshell saved passwords")

// XshellUnlockKey carries the secret used to decrypt Xshell's saved session
// passwords: either Xshell's master password, or the Windows account name and
// SID that saved the sessions. When MasterPassword is non-empty it is used
// exclusively; otherwise UserName and SID are combined following Xshell 7/8
// (reverse(SID) + UserName) and Xshell 5.1/6 (UserName + SID).
type XshellUnlockKey struct {
	MasterPassword []byte
	UserName       string
	SID            string
}

type xshellRecord struct {
	name         string
	group        string
	source       string
	protocol     Protocol
	host         string
	port         int
	user         string
	notes        string
	hasKey       bool
	rawPassword  string
	legacyFixed  bool
	versionKnown bool
	skipped      bool
}

// XshellSessions holds one or more opened Xshell session files (.xsh,
// .xsession), exported archives (.xts or ZIP-packed .xsession), or Sessions
// folders. Read imports the connections without decrypting saved passwords;
// Unlock decrypts saved SSH and RDP passwords with Xshell's master password or
// the source Windows username and SID.
type XshellSessions struct {
	records      []xshellRecord
	warnings     []string
	hasEncrypted bool
}

// OpenXshell reads one or more Xshell session files (.xsh, .xsession),
// exported archives (.xts), or Sessions folders without decrypting saved
// passwords.
func OpenXshell(paths []string) (*XshellSessions, error) {
	if len(paths) == 0 {
		return nil, errors.New("no file was chosen")
	}
	source := &XshellSessions{}
	var failed []string
	for _, path := range paths {
		part, err := openXshellPath(path)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}
		source.merge(part)
	}
	if len(source.records) == 0 && len(failed) > 0 {
		if len(paths) == 1 {
			// Preserve the single-path error message without duplicating the file
			// name prefix, matching ParseXshell's existing contract.
			_, err := openXshellPath(paths[0])
			return nil, err
		}
		return nil, errors.New(strings.Join(failed, "; "))
	}
	for _, failure := range failed {
		source.warn("%s", failure)
	}
	return source, nil
}

// RequiresUnlock reports whether any importable SSH or RDP session in the
// opened files carries a saved password that requires a master password or
// Windows username and SID to decrypt.
func (source *XshellSessions) RequiresUnlock() bool {
	return source != nil && source.hasEncrypted
}

// Read returns the imported sessions without decrypting saved passwords.
func (source *XshellSessions) Read() (Result, error) {
	if source == nil {
		return Result{}, nil
	}
	result, _ := source.build(nil)
	return result, nil
}

// Unlock decrypts saved SSH and RDP session passwords with key and returns the
// sessions with their recovered passwords. Key material and decrypted buffers
// are cleared before returning and are never kept on the source.
func (source *XshellSessions) Unlock(key XshellUnlockKey) (Result, error) {
	if source == nil {
		return Result{}, nil
	}
	if !source.hasEncrypted {
		return source.Read()
	}
	candidates := xshellKeyCandidates(key)
	defer clearByteSlices(candidates)
	if len(candidates) == 0 {
		return Result{}, ErrXshellUnlock
	}
	result, decrypted := source.build(candidates)
	if decrypted == 0 {
		return Result{}, ErrXshellUnlock
	}
	return result, nil
}

// ParseXshell reads an Xshell session file (.xsh, .xsession), an exported
// archive of them (.xts), or a Sessions folder whose subfolders become groups.
// It reads the connection fields only; encrypted login passwords require
// OpenXshell and Unlock.
func ParseXshell(path string) (Result, error) {
	source, err := OpenXshell([]string{path})
	if err != nil {
		return Result{}, err
	}
	return source.Read()
}

// ParseXshellLaunch reads one .xsh session for the one-shot bastion launch that
// Motty was handed through its file association. Unlike the import path it also
// recovers the login password a bastion wrote for Xshell to use on its own (see
// xshellLoginPassword), so the caller can connect without asking. That password
// is used for this one connection and never saved. A folder or archive still
// opens as an import: only a single session file is a launch.
func ParseXshellLaunch(path string) (Result, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Result{}, err
	}
	if info.IsDir() || isXshellArchiveFile(path) {
		return ParseXshell(path)
	}
	text, err := readFile(path)
	if err != nil {
		return Result{}, err
	}
	var result Result
	record, err := parseXshellRecord(text, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), "", filepath.Base(path))
	if err != nil {
		return result, err
	}
	if record.skipped {
		result.Skipped++
		return result, nil
	}
	if record.hasKey {
		result.Keys++
	}
	password := ""
	if record.protocol == SSH && record.rawPassword != "" {
		password = xshellLoginPassword(record.legacyFixed, record.versionKnown, record.rawPassword)
	}
	result.add(Entry{
		Name: record.name, Group: record.group, Protocol: record.protocol,
		Host: record.host, Port: record.port, User: record.user, Password: password,
		Notes: record.notes, Source: record.source,
	})
	return result, nil
}

func (source *XshellSessions) warn(format string, args ...any) {
	if len(source.warnings) < 64 {
		source.warnings = append(source.warnings, fmt.Sprintf(format, args...))
	}
}

func (source *XshellSessions) merge(other *XshellSessions) {
	if other == nil {
		return
	}
	source.records = append(source.records, other.records...)
	for _, warning := range other.warnings {
		source.warn("%s", warning)
	}
	source.hasEncrypted = source.hasEncrypted || other.hasEncrypted
}

func (source *XshellSessions) addRecord(record xshellRecord) {
	source.records = append(source.records, record)
	if !record.skipped && record.rawPassword != "" &&
		(record.protocol == SSH || record.protocol == RDP) &&
		xshellHasUsableHost(record.host) &&
		!(record.versionKnown && record.legacyFixed) {
		source.hasEncrypted = true
	}
}

func (source *XshellSessions) build(candidates [][]byte) (Result, int) {
	var result Result
	for _, warning := range source.warnings {
		result.warn("%s", warning)
	}
	decrypted := 0
	undecrypted := 0
	for _, record := range source.records {
		if record.skipped {
			result.Skipped++
			continue
		}
		if record.hasKey {
			result.Keys++
		}
		password := ""
		if len(candidates) > 0 && record.rawPassword != "" &&
			(record.protocol == SSH || record.protocol == RDP) &&
			xshellHasUsableHost(record.host) {
			if plain, ok := decryptXshellRecordPassword(record, candidates); ok {
				password = plain
				decrypted++
			} else {
				undecrypted++
			}
		}
		result.add(Entry{
			Name: record.name, Group: record.group, Protocol: record.protocol,
			Host: record.host, Port: record.port, User: record.user, Password: password,
			Notes: record.notes, Source: record.source,
		})
	}
	if len(candidates) > 0 && decrypted > 0 && undecrypted > 0 {
		result.warn("Xshell: %d saved passwords could not be decrypted", undecrypted)
	}
	return result, decrypted
}

func openXshellPath(path string) (*XshellSessions, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return openXshellFolder(path)
	}
	if isXshellArchiveFile(path) {
		return openXshellArchive(path)
	}
	text, err := readFile(path)
	if err != nil {
		return nil, err
	}
	record, err := parseXshellRecord(text, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), "", filepath.Base(path))
	if err != nil {
		return nil, err
	}
	source := &XshellSessions{}
	source.addRecord(record)
	return source, nil
}

func isXshellSessionExt(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".xsh") || strings.EqualFold(ext, ".xsession")
}

func isXshellArchiveFile(path string) bool {
	if strings.EqualFold(filepath.Ext(path), ".xts") {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var header [4]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return false
	}
	return bytes.Equal(header[:], []byte{'P', 'K', 0x03, 0x04}) ||
		bytes.Equal(header[:], []byte{'P', 'K', 0x05, 0x06}) ||
		bytes.Equal(header[:], []byte{'P', 'K', 0x07, 0x08})
}

func openXshellArchive(path string) (*XshellSessions, error) {
	source := &XshellSessions{}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("not an Xshell export: %v", err)
	}
	defer archive.Close()
	var total uint64
	for _, member := range archive.File {
		if member.FileInfo().IsDir() || !isXshellSessionExt(member.Name) {
			continue
		}
		name := member.Name
		if !utf8.ValidString(name) {
			decoded, ok := decodeGB18030Verified([]byte(name))
			if !ok {
				source.warn("%s: unsupported member name encoding", filepath.Base(path))
				continue
			}
			name = decoded
		}
		total += member.UncompressedSize64
		if member.UncompressedSize64 > MaxFileSize || total > maxArchiveSize {
			source.warn("%s: too large; the rest of the archive was not read", filepath.Base(path))
			break
		}
		file, err := member.Open()
		if err != nil {
			source.warn("%s: %v", member.Name, err)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
		file.Close()
		if err != nil || len(data) > MaxFileSize {
			source.warn("%s: unreadable", member.Name)
			continue
		}
		slashed := strings.ReplaceAll(name, `\`, "/")
		group, base := "", slashed
		if at := strings.LastIndexByte(slashed, '/'); at >= 0 {
			group, base = strings.Trim(slashed[:at], "/"), slashed[at+1:]
		}
		record, err := parseXshellRecord(decode(data), strings.TrimSuffix(base, filepath.Ext(base)), group, name)
		if err != nil {
			source.warn("%s: %v", name, err)
			continue
		}
		source.addRecord(record)
	}
	return source, nil
}

// openXshellFolder reads the .xsh and .xsession files under an Xshell Sessions
// folder, descending into its subfolders. Each folder becomes a group, the same
// way the folders inside an .xts export do, so the imported hosts keep the tree
// the user saved them in.
func openXshellFolder(root string) (*XshellSessions, error) {
	var (
		source    = &XshellSessions{}
		files     int
		totalSize uint64
		shortened bool
	)
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			source.warn("%s: %v", filepath.Base(path), err)
			return nil
		}
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if !isXshellSessionExt(entry.Name()) {
			return nil
		}
		if len(source.records) >= MaxEntries {
			source.warn("%s: more than %d sessions; the rest were not read", filepath.Base(root), MaxEntries)
			return filepath.SkipAll
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			totalSize += uint64(info.Size())
			if totalSize > maxArchiveSize {
				source.warn("%s: too large; the rest of the folder was not read", filepath.Base(root))
				return filepath.SkipAll
			}
		}
		relative, relativeErr := filepath.Rel(root, path)
		if relativeErr != nil {
			relative = entry.Name()
		}
		relative = filepath.ToSlash(relative)
		group, cut := xshellGroup(filepath.ToSlash(filepath.Dir(relative)))
		shortened = shortened || cut
		text, readErr := readFile(path)
		if readErr != nil {
			source.warn("%s: %v", relative, readErr)
			return nil
		}
		files++
		name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		record, parseErr := parseXshellRecord(text, name, group, relative)
		if parseErr != nil {
			source.warn("%s: %v", relative, parseErr)
			return nil
		}
		source.addRecord(record)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if files == 0 {
		return nil, errors.New("not an Xshell Sessions folder: it holds no .xsh session files")
	}
	if shortened {
		source.warn("%s: folders nested more than %d levels deep were shortened", filepath.Base(root), maxGroupDepth)
	}
	return source, nil
}

func parseXshellRecord(text, name, group, source string) (xshellRecord, error) {
	file := parseINI(text)
	connection, ok := file.section("CONNECTION")
	if !ok || connection.values["host"] == "" && connection.values["protocol"] == "" {
		return xshellRecord{}, errors.New("not an Xshell session: it has no [CONNECTION] section")
	}
	port, _ := strconv.Atoi(connection.values["port"])
	// The session's description is [CONNECTION] Description; the one in
	// [SessionInfo] and [Information] is the format's fixed label.
	notes := xshellText(connection.values["description"])
	legacyFixed, versionKnown := xshellUsesLegacyFixedKey(file)
	record := xshellRecord{
		name:         name,
		group:        group,
		source:       source,
		host:         connection.values["host"],
		port:         port,
		notes:        notes,
		legacyFixed:  legacyFixed,
		versionKnown: versionKnown,
	}
	switch protocol := strings.ToUpper(connection.values["protocol"]); protocol {
	case "", "SSH", "SSH2":
		// SSH2 is the name some clients write for the same protocol.
		record.protocol = SSH
		if auth, ok := file.section("CONNECTION:AUTHENTICATION"); ok {
			record.user = auth.values["username"]
			// Bastion clients often put a placeholder such as fake_rsa in UserKey;
			// that is not a private key file to import or to fail a login for.
			if key := auth.values["userkey"]; key != "" && !IsPlaceholderKey(key) {
				record.hasKey = true
			}
			record.rawPassword = strings.TrimSpace(auth.values["password"])
		}
	case "TELNET":
		record.protocol = Telnet
	case "RDP":
		// Xshell saves RDP sessions the same way it saves terminal ones; the
		// account it signs in as, if any, sits in the shared authentication
		// section. A saved port is kept, and a missing one falls back to RDP's
		// default port as the Remote Desktop Manager import does.
		record.protocol = RDP
		if auth, ok := file.section("CONNECTION:AUTHENTICATION"); ok {
			record.user = auth.values["username"]
			record.rawPassword = strings.TrimSpace(auth.values["password"])
		}
		if record.port == 0 {
			record.port = xshellDefaultRDPPort
		}
	default:
		record.skipped = true
	}
	return record, nil
}

func xshellHasUsableHost(host string) bool {
	cleaned := clean(host, 255)
	return cleaned != "" && !strings.ContainsAny(cleaned, " \t/\\")
}

// xshellKeyCandidates derives the raw key-material strings to try for Xshell
// SHA-256 + RC4 decryption:
//   - Master password: SHA256(masterPassword)
//   - Windows user + SID (Xshell 7/8, matching Xpass): SHA256(reverse(SID) + userName)
//   - Windows user + SID (Xshell 5.1/6): SHA256(userName + SID)
func xshellKeyCandidates(key XshellUnlockKey) [][]byte {
	if len(key.MasterPassword) > 0 {
		master := make([]byte, len(key.MasterPassword))
		copy(master, key.MasterPassword)
		return [][]byte{master}
	}
	userName := strings.TrimSpace(key.UserName)
	sid := strings.TrimSpace(key.SID)
	if userName == "" || sid == "" {
		return nil
	}
	reversedSID := reverseString(sid)
	var users []string
	if idx := strings.LastIndexByte(userName, '\\'); idx >= 0 {
		if short := strings.TrimSpace(userName[idx+1:]); short != "" {
			users = append(users, short)
		}
	}
	users = append(users, userName)
	candidates := make([][]byte, 0, len(users)*2)
	for _, user := range users {
		candidates = append(candidates, []byte(reversedSID+user))
		candidates = append(candidates, []byte(user+sid))
	}
	return candidates
}

func clearByteSlices(slices [][]byte) {
	for index := range slices {
		clear(slices[index])
	}
}

func decryptXshellRecordPassword(record xshellRecord, candidates [][]byte) (string, bool) {
	for _, candidate := range candidates {
		if plain, ok := decryptXshellRC4SHA256(candidate, record.rawPassword); ok {
			return plain, true
		}
	}
	if record.versionKnown && record.legacyFixed {
		if encrypted, ok := decodeXshellBase64(record.rawPassword); ok {
			if plain, ok := netSarangLegacyDecrypt(encrypted); ok {
				return plain, true
			}
		}
	}
	return "", false
}

// decryptXshellRC4SHA256 decrypts an Xshell 5.1+ / 6 / 7 / 8 password value:
// base64(RC4(SHA256(keyMaterial), plaintext) || SHA256(plaintext)). The
// trailing 32-byte SHA-256 digest authenticates the decrypted plaintext.
func decryptXshellRC4SHA256(keyMaterial []byte, raw string) (string, bool) {
	decoded, ok := decodeXshellBase64(strings.TrimSpace(raw))
	if !ok || len(decoded) <= sha256.Size {
		return "", false
	}
	ciphertext := decoded[:len(decoded)-sha256.Size]
	expectedHash := decoded[len(decoded)-sha256.Size:]

	key := sha256.Sum256(keyMaterial)
	defer clear(key[:])

	cipher, err := rc4.NewCipher(key[:])
	if err != nil {
		return "", false
	}
	plain := make([]byte, len(ciphertext))
	defer clear(plain)
	cipher.XORKeyStream(plain, ciphertext)

	actualHash := sha256.Sum256(plain)
	if subtle.ConstantTimeCompare(actualHash[:], expectedHash) != 1 {
		return "", false
	}
	if utf8.Valid(plain) {
		return string(plain), true
	}
	if gb, ok := decodeGB18030Verified(plain); ok {
		return gb, true
	}
	return strings.ToValidUTF8(string(plain), ""), true
}

func reverseString(input string) string {
	runes := []rune(input)
	for left, right := 0, len(runes)-1; left < right; left, right = left+1, right-1 {
		runes[left], runes[right] = runes[right], runes[left]
	}
	return string(runes)
}

// xshellText decodes an Xshell session value. Line breaks and tabs inside a
// value, such as a multiline session description, are written as \n, \r and
// \t escapes; a literal backslash is \\. Any other backslash is kept as it is.
func xshellText(value string) string {
	if !strings.ContainsRune(value, '\\') {
		return value
	}
	var out strings.Builder
	out.Grow(len(value))
	for index := 0; index < len(value); index++ {
		if value[index] != '\\' || index+1 >= len(value) {
			out.WriteByte(value[index])
			continue
		}
		index++
		switch value[index] {
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case '\\':
			out.WriteByte('\\')
		default:
			out.WriteByte('\\')
			out.WriteByte(value[index])
		}
	}
	return out.String()
}

// xshellLoginPassword recovers the login password an .xsh carries, for the
// one-shot bastion launch. A bastion writes a legacy session (its
// [Information] MajorVersion is below 5.1) whose password Xshell decrypts with a
// fixed key (see netSarangLegacyDecrypt); some write it in the clear. A modern
// session (>= 5.1) keys the password to the source user's SID or master
// password, which one-shot launch does not prompt for, so nothing is returned
// and the connection asks as before.
func xshellLoginPassword(legacy, known bool, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if known && !legacy {
		return ""
	}
	// A legacy session usually stores base64 of the fixed-key RC4 ciphertext.
	if encrypted, ok := decodeXshellBase64(raw); ok {
		if plain, ok := netSarangLegacyDecrypt(encrypted); ok {
			return plain
		}
	}
	// Not ciphertext this key decrypts: a bastion that writes the password in the
	// clear. A value that decrypts to garbage is offered as-is rather than the
	// ciphertext, because a bastion's file is the credential it just issued.
	if isPrintableSecret(raw) {
		return raw
	}
	return ""
}

// xshellUsesLegacyFixedKey reports whether the session format encrypts the
// login password with Xshell's pre-5.1 fixed key. A modern file names its
// version in [SessionInfo] Version; a bastion's legacy file names
// [Information] MajorVersion and MinorVersion. known is false when the file
// declares no version at all.
func xshellUsesLegacyFixedKey(file ini) (legacy, known bool) {
	if info, ok := file.section("SESSIONINFO"); ok {
		if version, err := strconv.ParseFloat(strings.TrimSpace(info.values["version"]), 64); err == nil {
			return version < 5.1, true
		}
	}
	if info, ok := file.section("INFORMATION"); ok {
		major, err := strconv.Atoi(strings.TrimSpace(info.values["majorversion"]))
		if err == nil {
			minor, _ := strconv.Atoi(strings.TrimSpace(info.values["minorversion"]))
			if major != 5 {
				return major < 5, true
			}
			return minor < 1, true
		}
	}
	return false, false
}

// netSarangLegacyDecrypt decrypts Xshell's pre-5.1 session password: RC4 with
// the fixed MD5 key over the ciphertext. It reports ok only when the plaintext
// is printable text, so a value that was not in fact this ciphertext is not
// mistaken for a password. The key is the one NetSarang used for Xshell below
// 5.1; Xftp uses a sibling key and is not read here.
func netSarangLegacyDecrypt(ciphertext []byte) (string, bool) {
	key := md5.Sum([]byte("!X@s#h$e%l^l&"))
	cipher, err := rc4.NewCipher(key[:])
	if err != nil {
		return "", false
	}
	plain := make([]byte, len(ciphertext))
	cipher.XORKeyStream(plain, ciphertext)
	if !isPrintableSecretBytes(plain) {
		return "", false
	}
	return string(plain), true
}

// decodeXshellBase64 decodes a session value as standard base64, with or
// without padding. ok is false when the value has characters outside the base64
// alphabet, which is how plain-text password values are told from ciphertext.
func decodeXshellBase64(value string) ([]byte, bool) {
	if decoded, err := base64.StdEncoding.DecodeString(value); err == nil {
		return decoded, true
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(value); err == nil {
		return decoded, true
	}
	return nil, false
}

func isPrintableSecret(value string) bool { return isPrintableSecretBytes([]byte(value)) }

func isPrintableSecretBytes(value []byte) bool {
	if len(value) == 0 || len(value) > 256 || !utf8.Valid(value) {
		return false
	}
	for _, r := range string(value) {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// IsLoopbackHost reports whether host is this computer: 127.0.0.1, ::1 or
// localhost. Bastion clients write those into one-shot tunnel session files.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

// IsPlaceholderKey reports a UserKey name that is not a real private key file.
// Bastion-generated .xsh files often use fake_rsa (and similar) as a stand-in.
func IsPlaceholderKey(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	lower := strings.ToLower(name)
	return lower == "fake_rsa" || strings.HasPrefix(lower, "fake_")
}

// xshellGroup turns the folders between the chosen root and a session file into
// the "/" path the other imports use. The root itself is not a group.
func xshellGroup(relativeDir string) (string, bool) {
	if relativeDir == "" || relativeDir == "." {
		return "", false
	}
	folders := strings.Split(relativeDir, "/")
	titles := make([]string, 0, len(folders))
	for _, folder := range folders {
		if folder = clean(folder, maxNameLength); folder != "" {
			titles = append(titles, folder)
		}
	}
	cut := len(titles) > maxGroupDepth
	if cut {
		titles = titles[len(titles)-maxGroupDepth:]
	}
	return strings.Join(titles, "/"), cut
}
