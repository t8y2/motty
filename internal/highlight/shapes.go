package highlight

// The shapes are presets that find a form of text rather than a list of words:
// addresses, identifiers and times. Each has an expression, which is what the
// user sees and edits, and a scanner that finds exactly what the expression
// finds on an ASCII line without the allocations of the regexp package. The
// expressions are compiled case-insensitively, as every preset is, so the
// scanners fold case where the expressions name a letter.

// shape names the scanner of a preset; shapeNone is a rule without one.
type shape uint8

const (
	shapeNone shape = iota
	shapePrompt
	shapeQuad
	shapeURL
	shapeMAC
	shapeUUID
	shapeDateTime
)

const (
	// promptPattern is a shell prompt at the start of a line: a Unix user@host
	// prompt (bracketed or plain, with an optional environment prefix), a
	// PowerShell prompt (local or remote), or a Windows command prompt.
	promptPattern = `^(?:\([^()\s]+\) )*(?:\[[a-z0-9_][a-z0-9._-]*@[a-z0-9][a-z0-9._-]*(?:[: ][^\]\s]+)?\] ?[#$%>]|[a-z0-9_][a-z0-9._-]*@[a-z0-9][a-z0-9._-]*(?:[: ][^\s#$%>]+ ?[#$%>]|[#$%])|(?:\[[a-z0-9._-]+\]: )?ps(?: (?:[a-z][a-z0-9._-]*:\\|\\\\|[/~])(?:[^>\s]| [^>\s])*)?>|[a-z]:\\(?:[^>\s]| [^>\s])*>)\B`
	// quadPattern is an IPv4-shaped dotted quad.
	quadPattern = `\b\d{1,3}(\.\d{1,3}){3}\b`
	// urlPattern is a web, FTP or WebSocket address up to a space or a quote; a
	// final punctuation mark is the sentence's, not the address's.
	urlPattern = "\\b(?:https?|ftp|wss?)://[^\\s<>\"'`]*[^\\s<>\"'`.,;:!?)\\]}]"
	// macPattern is six pairs of hexadecimal digits, all apart by colons or all
	// by hyphens.
	macPattern = `\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b|\b[0-9a-f]{2}(?:-[0-9a-f]{2}){5}\b`
	// uuidPattern is the 8-4-4-4-12 form of a UUID.
	uuidPattern = `\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`
	// dateTimePattern is a date with an optional time of day, fraction and zone
	// (2026-11-29T10:11:12.345+08:00, 2026/11/29 10:11), or a time of day alone
	// with seconds (10:11:12), as logs print them.
	dateTimePattern = `\b\d{4}[-/]\d{2}[-/]\d{2}(?:[t ]\d{2}:\d{2}(?::\d{2}(?:[.,]\d+)?)?(?:z|[+-]\d{2}:?\d{2})?)?\b|\b\d{2}:\d{2}:\d{2}(?:[.,]\d+)?\b`
)

// markShape marks every match of the shape in line, leftmost first and without
// overlap, as FindAllIndex reports the expression's. shapePrompt is anchored at
// the start of the line; every other shape opens with \b before a word
// character, so a match can only start where a run of word characters does: the
// rest of a run is skipped, and a run is only tried when its first byte can
// open the shape.
func markShape(kind shape, line []byte, marks []Color, color Color) bool {
	if kind == shapePrompt {
		end := promptAt(line)
		if end <= 0 {
			return false
		}
		any := false
		for index := 0; index < end; index++ {
			if marks[index] == None {
				marks[index] = color
				any = true
			}
		}
		return any
	}
	any := false
	for at := 0; at < len(line); {
		if !isWord(line[at]) {
			at++
			continue
		}
		if opens(kind, line[at]) {
			if end := shapeAt(kind, line, at); end > at {
				for index := at; index < end; index++ {
					if marks[index] == None {
						marks[index] = color
						any = true
					}
				}
				at = end
				continue
			}
		}
		for at < len(line) && isWord(line[at]) {
			at++
		}
	}
	return any
}

// opens reports whether a match of the shape can start with the byte.
func opens(kind shape, value byte) bool {
	switch kind {
	case shapeQuad, shapeDateTime:
		return isDigit(value)
	case shapeMAC, shapeUUID:
		return isHex(value)
	case shapeURL:
		switch lowerASCII(value) {
		case 'h', 'f', 'w':
			return true
		}
	}
	return false
}

// shapeAt is the end of the match that starts at start, or -1 when none does.
func shapeAt(kind shape, line []byte, start int) int {
	if !boundary(line, start) {
		return -1 // every shape opens with \b
	}
	switch kind {
	case shapeQuad:
		return quadAt(line, start)
	case shapeURL:
		return urlAt(line, start)
	case shapeMAC:
		return macAt(line, start)
	case shapeUUID:
		return uuidAt(line, start)
	case shapeDateTime:
		if end := dateAt(line, start); end >= 0 {
			return end
		}
		return clockAt(line, start)
	}
	return -1
}

// boundary is \b at index: a word character on exactly one side.
func boundary(line []byte, index int) bool {
	before := index > 0 && isWord(line[index-1])
	after := index < len(line) && isWord(line[index])
	return before != after
}

// byteAt is the byte at index, or zero past either end.
func byteAt(line []byte, index int) byte {
	if index < 0 || index >= len(line) {
		return 0
	}
	return line[index]
}

func isDigit(value byte) bool { return value >= '0' && value <= '9' }

func isAlpha(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

func isAlphaNum(value byte) bool { return isDigit(value) || isAlpha(value) }

func isSpace(value byte) bool {
	switch value {
	case '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

func isIdentHost(value byte) bool {
	return isAlphaNum(value) || value == '.' || value == '_' || value == '-'
}

func isPromptSigil(value byte) bool {
	switch value {
	case '#', '$', '%', '>':
		return true
	}
	return false
}

// promptAt is promptPattern: an optional stack of (env) prefixes followed by a
// bracketed or plain user@host prompt, a PowerShell prompt, or a Windows
// command prompt, closed by \B so a sigil attached to a word is not mistaken
// for a prompt.
func promptAt(line []byte) int {
	at := skipEnvPrefixes(line, 0)
	end := -1
	if byteAt(line, at) == '[' {
		if matched := bracketPromptAt(line, at); matched >= 0 {
			end = matched
		} else {
			end = psPromptAt(line, at)
		}
	} else {
		if matched := unixPromptAt(line, at); matched >= 0 {
			end = matched
		} else if matched := psPromptAt(line, at); matched >= 0 {
			end = matched
		} else {
			end = cmdPromptAt(line, at)
		}
	}
	if end < 0 || boundary(line, end) {
		return -1
	}
	return end
}

// skipEnvPrefixes skips zero or more "(name) " prefixes such as "(venv) ".
func skipEnvPrefixes(line []byte, at int) int {
	for byteAt(line, at) == '(' {
		next := at + 1
		for next < len(line) && line[next] != '(' && line[next] != ')' && !isSpace(line[next]) {
			next++
		}
		if next == at+1 || byteAt(line, next) != ')' || byteAt(line, next+1) != ' ' {
			break
		}
		at = next + 2
	}
	return at
}

// scanUserHost scans user@host and returns the byte after host, or -1.
func scanUserHost(line []byte, start int) int {
	first := byteAt(line, start)
	if !isAlphaNum(first) && first != '_' {
		return -1
	}
	at := start + 1
	for at < len(line) && isIdentHost(line[at]) {
		at++
	}
	if byteAt(line, at) != '@' {
		return -1
	}
	at++
	if !isAlphaNum(byteAt(line, at)) {
		return -1
	}
	at++
	for at < len(line) && isIdentHost(line[at]) {
		at++
	}
	return at
}

func bracketPromptAt(line []byte, start int) int {
	if byteAt(line, start) != '[' {
		return -1
	}
	at := scanUserHost(line, start+1)
	if at < 0 {
		return -1
	}
	if sep := byteAt(line, at); sep == ':' || sep == ' ' {
		next := at + 1
		for next < len(line) && line[next] != ']' && !isSpace(line[next]) {
			next++
		}
		if next == at+1 {
			return -1
		}
		at = next
	}
	if byteAt(line, at) != ']' {
		return -1
	}
	at++
	if byteAt(line, at) == ' ' {
		at++
	}
	if !isPromptSigil(byteAt(line, at)) {
		return -1
	}
	return at + 1
}

func unixPromptAt(line []byte, start int) int {
	at := scanUserHost(line, start)
	if at < 0 {
		return -1
	}
	switch byteAt(line, at) {
	case ':', ' ':
		next := at + 1
		for next < len(line) && !isSpace(line[next]) && !isPromptSigil(line[next]) {
			next++
		}
		if next == at+1 {
			return -1
		}
		at = next
		if byteAt(line, at) == ' ' {
			at++
		}
		if !isPromptSigil(byteAt(line, at)) {
			return -1
		}
		return at + 1
	case '#', '$', '%':
		return at + 1
	}
	return -1
}

func psPromptAt(line []byte, start int) int {
	at := start
	if byteAt(line, at) == '[' {
		next := at + 1
		for next < len(line) && isIdentHost(line[next]) {
			next++
		}
		if next == at+1 || byteAt(line, next) != ']' || byteAt(line, next+1) != ':' || byteAt(line, next+2) != ' ' {
			return -1
		}
		at = next + 3
	}
	if !hasPrefixFold(line[at:], "ps") {
		return -1
	}
	at += 2
	if byteAt(line, at) == ' ' {
		at++
		switch next := byteAt(line, at); {
		case isAlpha(next):
			at++
			for at < len(line) && isIdentHost(line[at]) {
				at++
			}
			if byteAt(line, at) != ':' || byteAt(line, at+1) != '\\' {
				return -1
			}
			at += 2
		case next == '\\' && byteAt(line, at+1) == '\\':
			at += 2
		case next == '/' || next == '~':
			at++
		default:
			return -1
		}
		at = scanWinPathTail(line, at)
	}
	if byteAt(line, at) != '>' {
		return -1
	}
	return at + 1
}

func cmdPromptAt(line []byte, start int) int {
	if !isAlpha(byteAt(line, start)) || byteAt(line, start+1) != ':' || byteAt(line, start+2) != '\\' {
		return -1
	}
	at := scanWinPathTail(line, start+3)
	if byteAt(line, at) != '>' {
		return -1
	}
	return at + 1
}

// scanWinPathTail scans the rest of a PowerShell or CMD path up to '>',
// allowing single interior spaces (as in "C:\Program Files>") but stopping
// before a space followed by '>' or another whitespace byte.
func scanWinPathTail(line []byte, at int) int {
	for at < len(line) {
		value := line[at]
		if value == '>' {
			break
		}
		if !isSpace(value) {
			at++
			continue
		}
		if value == ' ' && at+1 < len(line) && line[at+1] != '>' && !isSpace(line[at+1]) {
			at += 2
			continue
		}
		break
	}
	return at
}

func isHex(value byte) bool {
	return isDigit(value) || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

// run reports whether count bytes from index all satisfy is.
func run(line []byte, index, count int, is func(byte) bool) bool {
	if index < 0 || index+count > len(line) {
		return false
	}
	for _, value := range line[index : index+count] {
		if !is(value) {
			return false
		}
	}
	return true
}

// digitsEnd is the end of the run of digits from index.
func digitsEnd(line []byte, index int) int {
	for index < len(line) && isDigit(line[index]) {
		index++
	}
	return index
}

// quadAt is quadPattern: four groups of one to three digits. A group of more
// digits has no shorter reading, since the byte after a shorter one is a digit
// where a dot or a boundary is needed.
func quadAt(line []byte, start int) int {
	end := start
	for group := 0; group < 4; group++ {
		next := digitsEnd(line, end)
		if digits := next - end; digits == 0 || digits > 3 {
			return -1
		}
		end = next
		if group < 3 {
			if byteAt(line, end) != '.' {
				return -1
			}
			end++
		}
	}
	if !boundary(line, end) {
		return -1
	}
	return end
}

// urlAt is urlPattern: a scheme, then the longest run of address bytes whose
// last one is not punctuation.
func urlAt(line []byte, start int) int {
	body := start + schemeLength(line[start:])
	if body == start {
		return -1
	}
	end := body
	for end < len(line) && !urlStop(line[end]) {
		end++
	}
	for end > body && urlTrail(line[end-1]) {
		end--
	}
	if end == body {
		return -1
	}
	return end
}

// schemeLength is the length of the scheme and :// that open text, in any case,
// or zero.
func schemeLength(text []byte) int {
	for _, scheme := range [...]string{"https://", "http://", "ftp://", "wss://", "ws://"} {
		if hasPrefixFold(text, scheme) {
			return len(scheme)
		}
	}
	return 0
}

// hasPrefixFold reports whether text opens with the lower-case ASCII prefix in
// any case.
func hasPrefixFold(text []byte, prefix string) bool {
	if len(text) < len(prefix) {
		return false
	}
	for index := 0; index < len(prefix); index++ {
		if lowerASCII(text[index]) != prefix[index] {
			return false
		}
	}
	return true
}

// urlStop is a byte an address does not hold: \s, the angle brackets and quotes.
func urlStop(value byte) bool {
	switch value {
	case '\t', '\n', '\f', '\r', ' ', '<', '>', '"', '\'', '`':
		return true
	}
	return false
}

// urlTrail is punctuation that may sit inside an address but not end it.
func urlTrail(value byte) bool {
	switch value {
	case '.', ',', ';', ':', '!', '?', ')', ']', '}':
		return true
	}
	return false
}

// macAt is macPattern: 17 bytes of fixed form, so there is no other reading.
func macAt(line []byte, start int) int {
	end := start + 17
	if end > len(line) || !isHex(line[start]) || !isHex(line[start+1]) {
		return -1
	}
	separator := line[start+2]
	if separator != ':' && separator != '-' {
		return -1
	}
	for group := 1; group < 6; group++ {
		at := start + 3*group
		if line[at-1] != separator || !isHex(line[at]) || !isHex(line[at+1]) {
			return -1
		}
	}
	if !boundary(line, end) {
		return -1
	}
	return end
}

// uuidAt is uuidPattern: 36 bytes of fixed form.
func uuidAt(line []byte, start int) int {
	at := start
	for group, size := range [...]int{8, 4, 4, 4, 12} {
		if group > 0 {
			if byteAt(line, at) != '-' {
				return -1
			}
			at++
		}
		if !run(line, at, size, isHex) {
			return -1
		}
		at += size
	}
	if !boundary(line, at) {
		return -1
	}
	return at
}

// dateAt is the date branch of dateTimePattern. Its optional parts are tried in
// the order the expression's greedy groups try them, each closed by \b, so the
// first that fits is the expression's match: with seconds and a fraction, with
// seconds, with neither; each with a Z zone, a numeric zone with and without
// its colon, or none; and last the date alone. A fraction is only ever its
// longest run of digits: a shorter one is followed by a digit, which neither a
// zone nor a boundary can follow.
func dateAt(line []byte, start int) int {
	at := start
	if !run(line, at, 4, isDigit) {
		return -1
	}
	at += 4
	for range 2 {
		if separator := byteAt(line, at); separator != '-' && separator != '/' {
			return -1
		}
		if !run(line, at+1, 2, isDigit) {
			return -1
		}
		at += 3
	}
	if mark := byteAt(line, at); (mark == 't' || mark == 'T' || mark == ' ') &&
		run(line, at+1, 2, isDigit) && byteAt(line, at+3) == ':' && run(line, at+4, 2, isDigit) {
		minutes := at + 6
		var ends [3]int
		count := 0
		if byteAt(line, minutes) == ':' && run(line, minutes+1, 2, isDigit) {
			seconds := minutes + 3
			if fraction := byteAt(line, seconds); (fraction == '.' || fraction == ',') && isDigit(byteAt(line, seconds+1)) {
				ends[count] = digitsEnd(line, seconds+1)
				count++
			}
			ends[count] = seconds
			count++
		}
		ends[count] = minutes
		count++
		for _, time := range ends[:count] {
			if end := zoneAt(line, time); end >= 0 {
				return end
			}
		}
	}
	if !boundary(line, at) {
		return -1
	}
	return at
}

// zoneAt is the optional zone after a time and the boundary that closes the
// match, or -1 when no reading of them fits.
func zoneAt(line []byte, at int) int {
	switch byteAt(line, at) {
	case 'z', 'Z':
		if boundary(line, at+1) {
			return at + 1
		}
	case '+', '-':
		if run(line, at+1, 2, isDigit) {
			hours := at + 3
			if byteAt(line, hours) == ':' && run(line, hours+1, 2, isDigit) && boundary(line, hours+3) {
				return hours + 3
			}
			if run(line, hours, 2, isDigit) && boundary(line, hours+2) {
				return hours + 2
			}
		}
	}
	if boundary(line, at) {
		return at
	}
	return -1
}

// clockAt is the time branch of dateTimePattern: hours, minutes and seconds,
// with an optional fraction.
func clockAt(line []byte, start int) int {
	if !run(line, start, 2, isDigit) || byteAt(line, start+2) != ':' || !run(line, start+3, 2, isDigit) ||
		byteAt(line, start+5) != ':' || !run(line, start+6, 2, isDigit) {
		return -1
	}
	seconds := start + 8
	if fraction := byteAt(line, seconds); (fraction == '.' || fraction == ',') && isDigit(byteAt(line, seconds+1)) {
		if end := digitsEnd(line, seconds+1); boundary(line, end) {
			return end
		}
	}
	if !boundary(line, seconds) {
		return -1
	}
	return seconds
}
