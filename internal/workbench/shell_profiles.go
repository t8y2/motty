package workbench

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"motty/internal/i18n"
	"motty/internal/sshconn"
)

const (
	maxShellProfiles     = 128
	maxShellProfileName  = 80
	maxHostShellProfiles = 8
)

var (
	errShellRCNotRegular       = errors.New("shell profile path is not a regular file")
	errShellRCUnsupportedShell = errors.New("shell profiles require remote bash or zsh")
	errShellRCUnavailable      = errors.New("shell profiles require command sessions")
	errShellEnvNothingToLoad   = errors.New("shell profiles produced no runnable script")
)

type shellProfileSource uint8

const (
	shellProfileInline shellProfileSource = iota
	shellProfileLocalFile
)

func (source shellProfileSource) String() string {
	if source == shellProfileLocalFile {
		return "file"
	}
	return "inline"
}

func shellProfileSourceFromString(raw string) (shellProfileSource, bool) {
	switch strings.TrimSpace(raw) {
	case "", "inline":
		return shellProfileInline, true
	case "file":
		return shellProfileLocalFile, true
	default:
		return shellProfileInline, false
	}
}

type shellProfile struct {
	ID        string
	Name      string
	Source    shellProfileSource
	Env       string
	Script    string
	confirmed bool
}

type savedShellProfile struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Env    string `json:"env,omitempty"`
	Script string `json:"script,omitempty"`
}

func freshShellProfileID(taken func(string) bool) string {
	for {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			panic("workbench: no randomness for a shell profile id: " + err.Error())
		}
		if id := "sprof_" + hex.EncodeToString(random[:]); !taken(id) {
			return id
		}
	}
}

func normalizeLF(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
}

func normalizeShellProfileEnv(raw string) string {
	return strings.Trim(normalizeLF(raw), "\n")
}

func shellProfileFingerprint(source shellProfileSource, env, script string) string {
	sum := sha256.Sum256([]byte(source.String() + "\x00" + normalizeShellProfileEnv(env) + "\x00" + normalizeLF(script)))
	return hex.EncodeToString(sum[:])
}

func renderShellProfilePayload(env string, script []byte) (rawSize int, body []byte, ok bool) {
	if strings.ContainsRune(env, 0) || bytes.IndexByte(script, 0) >= 0 {
		return 0, nil, false
	}
	var buf bytes.Buffer
	if env != "" {
		vars, envOK := parseHostSetEnv(env)
		if !envOK {
			return 0, nil, false
		}
		keys := make([]string, 0, len(vars))
		for k := range vars {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			buf.WriteString("export ")
			buf.WriteString(k)
			buf.WriteByte('=')
			buf.WriteString(shellQuotePOSIX(vars[k]))
			buf.WriteByte('\n')
		}
	}
	if len(script) > 0 {
		norm := bytes.ReplaceAll(script, []byte("\r\n"), []byte("\n"))
		norm = bytes.ReplaceAll(norm, []byte("\r"), []byte("\n"))
		buf.Write(norm)
	}
	rawSize = buf.Len()
	if rawSize > 0 && buf.Bytes()[rawSize-1] != '\n' {
		buf.WriteByte('\n')
	}
	return rawSize, buf.Bytes(), true
}

func validShellProfileContent(source shellProfileSource, env, script string) bool {
	if source == shellProfileLocalFile {
		script = ""
	}
	rawSize, _, ok := renderShellProfilePayload(env, []byte(script))
	return ok && rawSize <= sshconn.MaxUserRCSize
}

func decodeShellProfiles(saved []savedShellProfile) []shellProfile {
	var profiles []shellProfile
	for _, entry := range saved {
		source, ok := shellProfileSourceFromString(entry.Source)
		name := cleanSnippetText(entry.Name, maxShellProfileName)
		if !ok || entry.ID == "" || !validCatalogID(entry.ID) || name == "" || len(profiles) >= maxShellProfiles ||
			slices.ContainsFunc(profiles, func(have shellProfile) bool { return have.ID == entry.ID }) {
			continue
		}
		env := normalizeShellProfileEnv(entry.Env)
		script := normalizeLF(entry.Script)
		if source == shellProfileLocalFile {
			script = ""
		}
		if !validShellProfileContent(source, env, script) {
			continue
		}
		profiles = append(profiles, shellProfile{
			ID: entry.ID, Name: name, Source: source, Env: env, Script: script,
		})
	}
	return profiles
}

func normalizeHostShellProfiles(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(ids), maxHostShellProfiles))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || !validCatalogID(id) || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
		if len(out) >= maxHostShellProfiles {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (catalog *hostCatalog) shellProfileByID(id string) (shellProfile, bool) {
	if id == "" {
		return shellProfile{}, false
	}
	index := slices.IndexFunc(catalog.shellProfiles, func(entry shellProfile) bool { return entry.ID == id })
	if index < 0 {
		return shellProfile{}, false
	}
	return catalog.shellProfiles[index], true
}

func (catalog *hostCatalog) shellProfileUses(id string) int {
	if id == "" {
		return 0
	}
	count := 0
	for _, host := range catalog.hosts {
		if slices.Contains(host.ShellProfiles, id) {
			count++
		}
	}
	return count
}

func (state *State) saveShellProfiles(saved *savedState) {
	validSources := make(map[string]shellProfileSource, len(state.shellProfiles))
	for _, entry := range state.shellProfiles {
		validSources[entry.ID] = entry.Source
		saved.ShellProfiles = append(saved.ShellProfiles, savedShellProfile{
			ID: entry.ID, Name: entry.Name, Source: entry.Source.String(), Env: entry.Env, Script: entry.Script,
		})
		if entry.confirmed {
			if saved.ShellProfileApprovals == nil {
				saved.ShellProfileApprovals = make(map[string]string)
			}
			saved.ShellProfileApprovals[entry.ID] = shellProfileFingerprint(entry.Source, entry.Env, entry.Script)
		}
	}
	for id, rawPath := range state.shellProfileLocalFiles {
		source, ok := validSources[id]
		if !ok || source != shellProfileLocalFile {
			continue
		}
		if path := strings.TrimSpace(rawPath); validLocalRCPath(path) {
			if saved.ShellProfileLocalFiles == nil {
				saved.ShellProfileLocalFiles = make(map[string]string)
			}
			saved.ShellProfileLocalFiles[id] = path
		}
	}
}

func (state *State) restoreShellProfiles(saved savedState) {
	state.shellProfiles = decodeShellProfiles(saved.ShellProfiles)
	localFiles := make(map[string]string)
	for i := range state.shellProfiles {
		p := &state.shellProfiles[i]
		if p.Source == shellProfileLocalFile {
			if rawPath := strings.TrimSpace(saved.ShellProfileLocalFiles[p.ID]); validLocalRCPath(rawPath) {
				localFiles[p.ID] = rawPath
			}
		}
		if saved.ShellProfileApprovals[p.ID] == shellProfileFingerprint(p.Source, p.Env, p.Script) {
			p.confirmed = true
		} else if p.Source == shellProfileLocalFile && strings.TrimSpace(p.Env) == "" && localFiles[p.ID] != "" {
			// Choosing a local file on this computer with no synced env acts as local approval.
			p.confirmed = true
		}
	}
	state.shellProfileLocalFiles = localFiles
}

func validLocalRCPath(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if !filepath.IsAbs(value) && !strings.HasPrefix(value, "~/") {
		return false
	}
	for _, char := range value {
		if char < ' ' || char == '\x7f' {
			return false
		}
	}
	return true
}

func resolveLocalRCPath(value string) string {
	value = strings.TrimSpace(value)
	if rest, ok := strings.CutPrefix(value, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			value = filepath.Join(home, rest)
		}
	}
	return filepath.Clean(value)
}

func readLocalRCFile(rawPath string) ([]byte, error) {
	if !validLocalRCPath(rawPath) {
		return nil, errShellRCNotRegular
	}
	resolved := resolveLocalRCPath(rawPath)
	statInfo, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !statInfo.Mode().IsRegular() {
		return nil, errShellRCNotRegular
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errShellRCNotRegular
	}
	if info.Size() > sshconn.MaxUserRCSize {
		return nil, sshconn.ErrUserRCTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, sshconn.MaxUserRCSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > sshconn.MaxUserRCSize {
		return nil, sshconn.ErrUserRCTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, sshconn.ErrUserRCInvalid
	}
	if len(data) == 0 {
		return nil, nil
	}
	return data, nil
}

func shellProfileReadErrorText(m i18n.ShellProfileMessages, err error) string {
	switch {
	case errors.Is(err, errShellRCNotRegular):
		return m.ErrorFileNotRegular
	case errors.Is(err, sshconn.ErrUserRCTooLarge):
		return m.ErrorTooLarge
	case errors.Is(err, sshconn.ErrUserRCInvalid):
		return m.ErrorBinary
	default:
		return fmt.Sprintf(m.ErrorReadFmt, err)
	}
}

func shellQuotePOSIX(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func cleanEnvContextValue(value string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == '\x7f' {
			return -1
		}
		return r
	}, value)
}

type shellEnvSnapshotEntry struct {
	id        string
	name      string
	source    shellProfileSource
	env       string
	script    string
	localPath string
	confirmed bool
	missing   bool
}

type shellEnvSnapshot struct {
	label    string
	group    string
	tags     string
	color    string
	browser  bool
	messages i18n.ShellProfileMessages
	entries  []shellEnvSnapshotEntry
}

func (state *State) buildShellEnvSnapshot(host Host) shellEnvSnapshot {
	if fresh, ok := state.hostByID(host.ID); ok && host.ID != 0 {
		host = fresh
	}
	snap := shellEnvSnapshot{
		label:    host.Label,
		group:    host.Group,
		tags:     strings.Join(splitHostTags(host), ","),
		color:    host.Color,
		browser:  browserPlatform(),
		messages: state.messages.ShellProfiles,
	}
	for _, id := range normalizeHostShellProfiles(host.ShellProfiles) {
		profile, ok := state.shellProfileByID(id)
		if !ok {
			snap.entries = append(snap.entries, shellEnvSnapshotEntry{id: id, missing: true})
			continue
		}
		snap.entries = append(snap.entries, shellEnvSnapshotEntry{
			id:        profile.ID,
			name:      profile.Name,
			source:    profile.Source,
			env:       profile.Env,
			script:    profile.Script,
			localPath: state.shellProfileLocalFiles[profile.ID],
			confirmed: profile.confirmed,
		})
	}
	return snap
}

func assembleShellEnvScripts(snap shellEnvSnapshot) ([][]byte, []string) {
	m := snap.messages
	var warnings []string
	var profileScripts [][]byte
	userTotal := 0
	wireTotal := 0
	for _, entry := range snap.entries {
		if entry.missing {
			warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.id, m.WarnMissingProfile))
			continue
		}
		if entry.source == shellProfileLocalFile && snap.browser {
			warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.WarnWebLocalFile))
			continue
		}
		if !entry.confirmed {
			if entry.source == shellProfileLocalFile && entry.localPath == "" && strings.TrimSpace(entry.env) == "" {
				warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.WarnMissingFile))
			} else {
				warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.WarnNeedsReview))
			}
			continue
		}
		var scriptBytes []byte
		if entry.source == shellProfileLocalFile {
			if entry.localPath == "" {
				warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.WarnMissingFile))
				continue
			}
			data, err := readLocalRCFile(entry.localPath)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, shellProfileReadErrorText(m, err)))
				continue
			}
			scriptBytes = data
		} else if entry.script != "" {
			if strings.ContainsRune(entry.script, 0) {
				warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.ErrorBinary))
				continue
			}
			scriptBytes = []byte(entry.script)
		}

		rawSize, body, ok := renderShellProfilePayload(entry.env, scriptBytes)
		if !ok {
			if entry.env != "" {
				if _, envOK := parseHostSetEnv(entry.env); !envOK {
					warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.ErrorEnv))
					continue
				}
			}
			warnings = append(warnings, fmt.Sprintf(m.WarnSkippedFmt, entry.name, m.ErrorBinary))
			continue
		}
		if len(body) > 0 {
			userTotal += rawSize
			wireTotal += len(body)
			profileScripts = append(profileScripts, body)
		}
	}
	if len(profileScripts) == 0 {
		return nil, warnings
	}
	var ctxBuf bytes.Buffer
	ctxBuf.WriteString("export MOTTY_HOST_LABEL=")
	ctxBuf.WriteString(shellQuotePOSIX(cleanEnvContextValue(snap.label)))
	ctxBuf.WriteString(" MOTTY_HOST_GROUP=")
	ctxBuf.WriteString(shellQuotePOSIX(cleanEnvContextValue(snap.group)))
	ctxBuf.WriteString(" MOTTY_HOST_TAGS=")
	ctxBuf.WriteString(shellQuotePOSIX(cleanEnvContextValue(snap.tags)))
	ctxBuf.WriteString(" MOTTY_HOST_COLOR=")
	ctxBuf.WriteString(shellQuotePOSIX(cleanEnvContextValue(snap.color)))
	ctxBuf.WriteByte('\n')
	contextScript := ctxBuf.Bytes()

	if userTotal > sshconn.MaxUserRCSize || len(contextScript)+wireTotal > sshconn.MaxUserRCUploadSize {
		warnings = append(warnings, m.WarnCombinedTooLarge)
		return nil, warnings
	}
	scripts := make([][]byte, 0, 1+len(profileScripts))
	scripts = append(scripts, contextScript)
	scripts = append(scripts, profileScripts...)
	return scripts, warnings
}

func (state *State) wantsShellEnvInjection(session *Session) bool {
	if session == nil || session.isLocal() || session.containerCommand != "" || session.mcpOwner != "" {
		return false
	}
	host := state.sessionEffectiveHost(session)
	return !state.shellIntegrationOff &&
		!host.NoShellIntegration &&
		host.isSSH() &&
		!host.bootTerminal() &&
		!host.interactiveOnly() &&
		len(host.ShellProfiles) > 0
}
