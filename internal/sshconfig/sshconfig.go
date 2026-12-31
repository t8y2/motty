// Package sshconfig imports the statically evaluable subset of OpenSSH client
// configuration files.
package sshconfig

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxIncludeDepth = 16

// WarningCode identifies a configuration construct that could not be imported
// without changing or dynamically evaluating its meaning.
type WarningCode string

const (
	WarningDynamicValue         WarningCode = "dynamic_value"
	WarningIncludeCycle         WarningCode = "include_cycle"
	WarningIncludeDepth         WarningCode = "include_depth"
	WarningIncludeRead          WarningCode = "include_read"
	WarningInvalidPort          WarningCode = "invalid_port"
	WarningInvalidSyntax        WarningCode = "invalid_syntax"
	WarningUnsupportedDirective WarningCode = "unsupported_directive"
	WarningUnsupportedMatch     WarningCode = "unsupported_match"
)

// Warning describes one skipped or invalid construct. Path and Line identify
// the source configuration; Directive is lower-case when available.
type Warning struct {
	Code      WarningCode
	Path      string
	Line      int
	Directive string
	Detail    string
}

// JumpHost is one statically parsed ProxyJump hop.
type JumpHost struct {
	Host string
	User string
	Port uint16
}

// Host is one concrete Host alias and the statically evaluable values obtained
// for it. Port zero means unspecified. HostName remains empty when its first
// obtained value was dynamic and therefore unsafe to import.
type Host struct {
	Alias        string
	HostName     string
	User         string
	Port         uint16
	IdentityFile string
	Options      *ConnectionOptions
	// AcceptNewHostKeys is StrictHostKeyChecking: true for accept-new (and
	// for no or off, which are read as accept-new so that a changed key still
	// asks), false for yes or ask, nil when the file does not say.
	AcceptNewHostKeys *bool
	// HostKeyCheckingSet says the file itself sets StrictHostKeyChecking for
	// the host, rather than the value being made to ask.
	HostKeyCheckingSet bool
	ProxyJump          []JumpHost
	// ProxyCommand is the command line as written, its %-tokens left for the
	// connection to fill in. Empty when none applies, or when it is "none".
	ProxyCommand string
}

// Result contains imported concrete aliases in source order and non-fatal
// warnings encountered while reading the selected configuration graph.
type Result struct {
	Hosts    []Host
	Warnings []Warning
}

type directive struct {
	path string
	line int
	name string
	args []string
	// raw is the unsplit value of a ProxyCommand.
	raw string
	// scope, on a host directive, is every pattern list an alias must match for
	// the lines after it to apply: those of the Host blocks holding the Include
	// that read this file, then the Host line's own. An empty scope is global.
	scope [][]string
}

type parser struct {
	home string
	// includeDir is the directory relative Include paths resolve in: the
	// directory of the root configuration path as given, before symlinks are
	// resolved. OpenSSH looks for relative includes in ~/.ssh of a user config,
	// so a ~/.ssh/config symlinked into a dotfiles tree still finds config.d
	// beside the link, and nested includes resolve from the same place.
	includeDir string
	// noFiles says the caller handed over contents, so no Include is read.
	noFiles bool
	// docs holds every file read, by canonical path, in the order they were met.
	// A caller that edits them re-evaluates over the same documents.
	docs       map[string]*doc
	order      *[]string
	directives []directive
	// matchHostKeyChecking says a skipped Match section sets, or may set,
	// StrictHostKeyChecking or where host keys are looked up. It may apply to
	// any host and would come first, so no host is given accept-new: each one
	// asks.
	matchHostKeyChecking bool
	// unreadInclude says an Include was skipped: what it would set is not
	// known, so no host is given accept-new either.
	unreadInclude bool
	warnings      []Warning
	warningSeen   map[warningKey]struct{}
	aliases       []string
	aliasSeen     map[string]struct{}
	stack         map[string]struct{}
}

type warningKey struct {
	code      WarningCode
	path      string
	line      int
	directive string
	detail    string
}

// ParseFile parses the explicitly selected OpenSSH client configuration file.
// Includes are resolved relative to the directory of the selected path, before
// symbolic links there are resolved, except paths beginning with ~, which are
// expanded from the current user's home directory.
func ParseFile(path string) (Result, error) {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return Result{}, fmt.Errorf("resolve SSH config: %w", err)
	}
	p := newParser(make(map[string]*doc), new([]string))
	p.includeDir = filepath.Dir(absolute)
	parsed, err := p.run(absolute)
	return parsed, err
}

// ParseContent parses configuration the caller already holds, as a page does
// when the browser hands over a picked file's bytes instead of a path. There
// is no file to follow an Include into, so each one that would read a file is
// reported as a warning; everything written in the contents is imported as
// usual.
func ParseContent(name string, data []byte) (Result, error) {
	// Use a synthetic path to identify the picked file in diagnostics.
	canonical := canonicalPath(filepath.Join("@picked", filepath.Base(name)))
	p := newParser(make(map[string]*doc), new([]string))
	p.noFiles = true
	p.docs[canonical] = newDoc(canonical, data, true, 0o600)
	if err := p.readFile(canonical, 0, nil); err != nil {
		return Result{}, fmt.Errorf("read SSH config: %w", err)
	}
	return p.result(), nil
}

func newParser(docs map[string]*doc, order *[]string) *parser {
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return &parser{
		home:        home,
		docs:        docs,
		order:       order,
		warningSeen: make(map[warningKey]struct{}),
		aliasSeen:   make(map[string]struct{}),
		stack:       make(map[string]struct{}),
	}
}

// run reads the configuration graph from path and evaluates every alias in it.
func (p *parser) run(path string) (Result, error) {
	if p.includeDir == "" {
		p.includeDir = filepath.Dir(path)
	}
	if err := p.readFile(path, 0, nil); err != nil {
		return Result{}, fmt.Errorf("read SSH config: %w", err)
	}
	return p.result(), nil
}

// result evaluates every alias met so far.
func (p *parser) result() Result {
	result := Result{Hosts: make([]Host, 0, len(p.aliases))}
	for _, alias := range p.aliases {
		result.Hosts = append(result.Hosts, p.evaluate(alias))
	}
	result.Warnings = p.warnings
	return result
}

// document is the file at a canonical path: the one already held (which may
// carry edits), or the one on disk.
func (p *parser) document(canonical string) (*doc, error) {
	if held, ok := p.docs[canonical]; ok {
		return held, nil
	}
	file, err := os.Open(canonical)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", canonical)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	loaded := newDoc(canonical, data, true, info.Mode().Perm())
	p.docs[canonical] = loaded
	*p.order = append(*p.order, canonical)
	return loaded, nil
}

// readFile reads the file at path as if its lines stood in place of the Include
// that names it, in the block whose scope is outer. As in OpenSSH, a Host or
// Match in the file ends with it.
func (p *parser) readFile(path string, depth int, outer [][]string) error {
	if depth > maxIncludeDepth {
		return fmt.Errorf("include depth exceeds %d", maxIncludeDepth)
	}
	canonical := canonicalPath(path)
	if _, exists := p.stack[canonical]; exists {
		return fmt.Errorf("include cycle through %s", canonical)
	}
	held, err := p.document(canonical)
	if err != nil {
		return err
	}
	p.stack[canonical] = struct{}{}
	defer delete(p.stack, canonical)

	scope, inMatch := outer, false
	for index, line := range held.lines {
		lineNumber := index + 1
		name, args, err := parseLine(line.text)
		if err != nil {
			p.warn(WarningInvalidSyntax, canonical, lineNumber, "", err.Error())
			continue
		}
		if name == "" {
			continue
		}
		switch name {
		case "match":
			p.warn(WarningUnsupportedMatch, canonical, lineNumber, name, "Match sections require runtime evaluation and were skipped")
			inMatch = true
			continue
		case "host":
			inMatch = false
			scope = append(slices.Clip(outer), args)
			d := directive{path: canonical, line: lineNumber, name: name, args: args, scope: scope}
			p.directives = append(p.directives, d)
			p.collectAliases(d)
			continue
		}
		if inMatch {
			// An Include here is not read, and may set it too.
			if name == "stricthostkeychecking" || name == "include" || hostKeyFileDirective(name) {
				p.matchHostKeyChecking = true
			}
			continue
		}
		if hostKeyFileDirective(name) {
			// Not read, but the hosts it applies to must not save keys unasked.
			p.directives = append(p.directives, directive{path: canonical, line: lineNumber, name: name, args: args})
		}
		if name == "include" {
			p.readIncludes(canonical, lineNumber, args, depth, scope)
			continue
		}
		if isSupportedDirective(name) {
			d := directive{path: canonical, line: lineNumber, name: name, args: args}
			if name == "proxycommand" {
				d.raw = rawValue(line.text)
			}
			p.directives = append(p.directives, d)
			continue
		}
		code := WarningUnsupportedDirective
		if isDynamicCommand(name) {
			code = WarningDynamicValue
		}
		p.warn(code, canonical, lineNumber, name, "directive is not safe or supported by offline import")
	}
	return nil
}

func (p *parser) readIncludes(source string, line int, patterns []string, depth int, scope [][]string) {
	if len(patterns) == 0 {
		p.warn(WarningInvalidSyntax, source, line, "include", "Include requires at least one path")
		return
	}
	if depth >= maxIncludeDepth {
		p.unreadInclude = true
		p.warn(WarningIncludeDepth, source, line, "include", fmt.Sprintf("maximum include depth %d reached", maxIncludeDepth))
		return
	}
	if p.noFiles {
		p.unreadInclude = true
		p.warn(WarningIncludeRead, source, line, "include", "Include was not followed: only the given file is imported")
		return
	}
	for _, pattern := range patterns {
		if hasDynamicValue(pattern) {
			p.unreadInclude = true
			p.warn(WarningDynamicValue, source, line, "include", "dynamic Include path was skipped")
			continue
		}
		expanded, ok := expandTilde(pattern, p.home)
		if !ok {
			p.unreadInclude = true
			p.warn(WarningDynamicValue, source, line, "include", "Include path uses an unsupported home expansion")
			continue
		}
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(p.includeDir, expanded)
		}
		matches, err := filepath.Glob(filepath.Clean(expanded))
		if err != nil {
			p.unreadInclude = true
			p.warn(WarningInvalidSyntax, source, line, "include", err.Error())
			continue
		}
		if len(matches) == 0 {
			p.warn(WarningIncludeRead, source, line, "include", fmt.Sprintf("no files matched %q", pattern))
			continue
		}
		for _, match := range matches {
			canonical := canonicalPath(match)
			if _, exists := p.stack[canonical]; exists {
				p.warn(WarningIncludeCycle, source, line, "include", fmt.Sprintf("cycle through %s", canonical))
				continue
			}
			if err := p.readFile(canonical, depth+1, scope); err != nil {
				code := WarningIncludeRead
				if strings.Contains(err.Error(), "include depth") {
					code = WarningIncludeDepth
				}
				p.unreadInclude = true
				p.warn(code, source, line, "include", err.Error())
			}
			// The lines after the Include are back in the block that holds it.
			p.directives = append(p.directives, directive{path: source, line: line, name: "host", scope: scope})
		}
	}
}

func (p *parser) collectAliases(d directive) {
	for _, argument := range d.args {
		for _, pattern := range strings.Split(argument, ",") {
			if pattern == "" || pattern[0] == '!' || strings.ContainsAny(pattern, "*?%") || strings.Contains(pattern, "${") {
				continue
			}
			key := strings.ToLower(pattern)
			if _, exists := p.aliasSeen[key]; exists {
				continue
			}
			p.aliasSeen[key] = struct{}{}
			p.aliases = append(p.aliases, pattern)
		}
	}
}

func (p *parser) evaluate(alias string) Host {
	host := Host{Alias: alias}
	active := true
	// ProxyJump and ProxyCommand compete: whichever comes first decides, as in
	// OpenSSH.
	var hostNameSet, userSet, portSet, identitySet, proxySet bool
	var intervalSet, countSet, identitiesOnlySet, connectTimeoutSet, hostKeyCheckingSet bool
	// hostKeyFiles says the host's keys are looked up in files, or under a
	// name, of its own, which a check for an unknown host would have to read.
	var hostKeyFiles bool
	for _, d := range p.directives {
		if d.name == "host" {
			active = true
			for _, patterns := range d.scope {
				active = active && matchPatternList(patterns, alias)
			}
			continue
		}
		if !active {
			continue
		}
		if hostKeyFileDirective(d.name) {
			hostKeyFiles = true
			continue
		}
		switch d.name {
		case "hostname":
			if hostNameSet {
				continue
			}
			hostNameSet = true
			value, ok := p.singleValue(d)
			// HostName takes %h, the alias, and %% (ssh_config(5), TOKENS):
			// neither needs a connection to work out.
			if ok && !p.rejectDynamic(d, strings.NewReplacer("%%", "", "%h", "").Replace(value)) {
				host.HostName = strings.NewReplacer("%%", "%", "%h", alias).Replace(value)
			}
		case "user":
			if userSet {
				continue
			}
			userSet = true
			value, ok := p.singleValue(d)
			if ok && !p.rejectDynamic(d, value) {
				host.User = value
			}
		case "port":
			if portSet {
				continue
			}
			portSet = true
			value, ok := p.singleValue(d)
			if !ok {
				continue
			}
			port, err := parsePort(value)
			if err != nil {
				p.warn(WarningInvalidPort, d.path, d.line, d.name, err.Error())
				continue
			}
			host.Port = port
		case "identityfile":
			value, ok := p.singleValue(d)
			if !ok || p.rejectDynamic(d, value) {
				identitySet = true
				continue
			}
			expanded, ok := expandTilde(value, p.home)
			if !ok {
				identitySet = true
				p.warn(WarningDynamicValue, d.path, d.line, d.name, "IdentityFile uses an unsupported home expansion")
				continue
			}
			// "none" names no file. It stays among the options, where it
			// keeps the connection from offering the default keys.
			if strings.EqualFold(expanded, "none") {
				expanded = "none"
			} else if !identitySet {
				identitySet = true
				host.IdentityFile = expanded
			}
			if host.Options == nil {
				host.Options = &ConnectionOptions{}
			}
			host.Options.IdentityFiles = append(host.Options.IdentityFiles, expanded)
		case "connecttimeout":
			if connectTimeoutSet {
				continue
			}
			connectTimeoutSet = true
			value, ok := p.singleValue(d)
			if !ok {
				continue
			}
			number, err := parseNonnegativeOption(value, true)
			if err != nil {
				p.warn(WarningInvalidSyntax, d.path, d.line, d.name, err.Error())
				continue
			}
			if host.Options == nil {
				host.Options = &ConnectionOptions{}
			}
			host.Options.ConnectTimeout = &number
		case "serveraliveinterval", "serveralivecountmax", "identitiesonly":
			seen := &intervalSet
			if d.name == "serveralivecountmax" {
				seen = &countSet
			} else if d.name == "identitiesonly" {
				seen = &identitiesOnlySet
			}
			if *seen {
				continue
			}
			*seen = true
			value, ok := p.singleValue(d)
			if !ok {
				continue
			}
			if d.name == "identitiesonly" {
				var enabled bool
				switch strings.ToLower(value) {
				case "yes", "true":
					enabled = true
				case "no", "false":
				default:
					p.warn(WarningInvalidSyntax, d.path, d.line, d.name, "expected yes or no")
					continue
				}
				if host.Options == nil {
					host.Options = &ConnectionOptions{}
				}
				host.Options.IdentitiesOnly = &enabled
				continue
			}
			number, err := parseNonnegativeOption(value, d.name == "serveraliveinterval")
			if err != nil {
				p.warn(WarningInvalidSyntax, d.path, d.line, d.name, err.Error())
				continue
			}
			if host.Options == nil {
				host.Options = &ConnectionOptions{}
			}
			if d.name == "serveraliveinterval" {
				host.Options.ServerAliveInterval = &number
			} else {
				host.Options.ServerAliveCountMax = &number
			}
		case "stricthostkeychecking":
			if hostKeyCheckingSet {
				continue
			}
			hostKeyCheckingSet, host.HostKeyCheckingSet = true, true
			// A value OpenSSH would read some other way, or not at all, asks.
			value, ok := p.singleValue(d)
			if !ok {
				value = "ask"
			}
			var accept bool
			switch strings.ToLower(value) {
			case "accept-new", "no", "off", "false":
				accept = true
			case "yes", "ask", "true":
			default:
				p.warn(WarningInvalidSyntax, d.path, d.line, d.name, "expected yes, ask, accept-new, no or off")
			}
			host.AcceptNewHostKeys = &accept
		case "proxycommand":
			if proxySet {
				continue
			}
			proxySet = true
			if d.raw == "" {
				p.warn(WarningInvalidSyntax, d.path, d.line, d.name, "directive requires a command")
				continue
			}
			if !strings.EqualFold(d.raw, "none") {
				host.ProxyCommand = d.raw
			}
		case "proxyjump":
			if proxySet {
				continue
			}
			proxySet = true
			value, ok := p.singleValue(d)
			if !ok || p.rejectDynamic(d, value) || strings.EqualFold(value, "none") {
				continue
			}
			jumps, err := parseProxyJump(value)
			if err != nil {
				p.warn(WarningInvalidSyntax, d.path, d.line, d.name, err.Error())
				continue
			}
			host.ProxyJump = jumps
		}
	}
	if p.matchHostKeyChecking || hostKeyFiles || p.unreadInclude {
		ask := false
		host.AcceptNewHostKeys = &ask
	}
	if !hostNameSet {
		host.HostName = alias
	}
	return host
}

func (p *parser) singleValue(d directive) (string, bool) {
	if len(d.args) != 1 || d.args[0] == "" {
		p.warn(WarningInvalidSyntax, d.path, d.line, d.name, "directive requires exactly one non-empty value")
		return "", false
	}
	return d.args[0], true
}

func (p *parser) rejectDynamic(d directive, value string) bool {
	if !hasDynamicDirectiveValue(d.name, value) {
		return false
	}
	p.warn(WarningDynamicValue, d.path, d.line, d.name, "token or command expansion cannot be evaluated offline")
	return true
}

func (p *parser) warn(code WarningCode, path string, line int, directive, detail string) {
	key := warningKey{code: code, path: path, line: line, directive: directive, detail: detail}
	if _, exists := p.warningSeen[key]; exists {
		return
	}
	p.warningSeen[key] = struct{}{}
	p.warnings = append(p.warnings, Warning{Code: code, Path: path, Line: line, Directive: directive, Detail: detail})
}

func parsePort(value string) (uint16, error) {
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil || port == 0 {
		return 0, fmt.Errorf("invalid port %q", value)
	}
	return uint16(port), nil
}

func parseProxyJump(value string) ([]JumpHost, error) {
	parts := strings.Split(value, ",")
	jumps := make([]JumpHost, 0, len(parts))
	for _, part := range parts {
		if part == "" || strings.ContainsAny(part, " \t\r\n") {
			return nil, fmt.Errorf("invalid ProxyJump value %q", value)
		}
		jump, err := parseJumpHost(part)
		if err != nil {
			return nil, err
		}
		jumps = append(jumps, jump)
	}
	return jumps, nil
}

func parseJumpHost(value string) (JumpHost, error) {
	// A hop can also be an ssh URI, ssh://[user@]host[:port] (ssh_config(5),
	// ProxyJump). OpenSSH percent-decodes its user and reads + as a space.
	if rest, ok := strings.CutPrefix(value, "ssh://"); ok {
		jump, err := parseUserHostPort(rest)
		if err != nil || jump.User == "" {
			return jump, err
		}
		if jump.User, err = url.QueryUnescape(jump.User); err != nil {
			return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
		}
		return jump, nil
	}
	return parseUserHostPort(value)
}

func parseUserHostPort(value string) (JumpHost, error) {
	jump := JumpHost{}
	hostPort := value
	if at := strings.LastIndexByte(value, '@'); at >= 0 {
		if at == 0 || at == len(value)-1 {
			return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
		}
		jump.User = value[:at]
		hostPort = value[at+1:]
	}
	if strings.HasPrefix(hostPort, "[") {
		end := strings.IndexByte(hostPort, ']')
		if end < 2 {
			return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
		}
		jump.Host = hostPort[1:end]
		rest := hostPort[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
				return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
			}
			port, err := parsePort(rest[1:])
			if err != nil {
				return JumpHost{}, err
			}
			jump.Port = port
		}
		return jump, nil
	}
	colonCount := strings.Count(hostPort, ":")
	if colonCount == 1 {
		host, portText, _ := strings.Cut(hostPort, ":")
		if host == "" || portText == "" {
			return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
		}
		port, err := parsePort(portText)
		if err != nil {
			return JumpHost{}, err
		}
		jump.Host = host
		jump.Port = port
	} else {
		jump.Host = hostPort
		if colonCount > 1 && net.ParseIP(hostPort) == nil {
			return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
		}
	}
	if jump.Host == "" {
		return JumpHost{}, fmt.Errorf("invalid ProxyJump hop %q", value)
	}
	return jump, nil
}

func expandTilde(path, home string) (string, bool) {
	if path == "~" {
		return home, home != ""
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home == "" {
			return "", false
		}
		return filepath.Join(home, path[2:]), true
	}
	if strings.HasPrefix(path, "~") {
		return "", false
	}
	return path, true
}

func canonicalPath(path string) string {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved
	}
	return absolute
}

func hasDynamicValue(value string) bool {
	return strings.Contains(value, "%") || strings.Contains(value, "${") || strings.Contains(value, "$(") || strings.Contains(value, "`")
}

func hasDynamicDirectiveValue(name, value string) bool {
	if strings.EqualFold(name, "proxyjump") {
		return hasProxyJumpDynamicValue(value)
	}
	return hasDynamicValue(value)
}

func hasProxyJumpDynamicValue(value string) bool {
	for _, hop := range strings.Split(value, ",") {
		rest, ok := strings.CutPrefix(hop, "ssh://")
		if !ok {
			if hasDynamicValue(hop) {
				return true
			}
			continue
		}
		if at := strings.LastIndexByte(rest, '@'); at > 0 {
			decoded, err := url.QueryUnescape(rest[:at])
			if err != nil || hasDynamicValue(decoded) || hasDynamicValue(rest[at+1:]) {
				return true
			}
			continue
		}
		if hasDynamicValue(rest) {
			return true
		}
	}
	return false
}

// hostKeyFileDirective reports whether name says where, or under which name,
// OpenSSH looks a host's key up.
func hostKeyFileDirective(name string) bool {
	switch name {
	case "userknownhostsfile", "globalknownhostsfile", "hostkeyalias", "knownhostscommand":
		return true
	default:
		return false
	}
}

func isSupportedDirective(name string) bool {
	switch name {
	case "hostname", "user", "port", "identityfile", "proxyjump", "proxycommand", "connecttimeout", "serveraliveinterval", "serveralivecountmax", "identitiesonly",
		"stricthostkeychecking":
		return true
	default:
		return false
	}
}

// rawValue is everything after a directive's name and its separator, unsplit,
// which is how OpenSSH reads a ProxyCommand: its quotes and backslashes belong
// to the command.
func rawValue(line string) string {
	line = strings.TrimLeft(line, " \t")
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(strings.TrimLeft(line[end:], " \t="))
}

func isDynamicCommand(name string) bool {
	switch name {
	case "knownhostscommand", "localcommand", "remotecommand":
		return true
	default:
		return false
	}
}
