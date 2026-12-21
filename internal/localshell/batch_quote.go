package localshell

import "strings"

// batchMetaChars are the characters cmd.exe gives a meaning of its own on the
// command line. A caret before each makes it literal once cmd.exe has read the
// caret. A tab is included because it separates arguments beside a space.
const batchMetaChars = "()[]%!^\"`<>&|;, *\t"

// escapeBatchMeta puts a caret before every character cmd.exe would otherwise
// read as syntax.
func escapeBatchMeta(value string) string {
	var escaped strings.Builder
	for i := 0; i < len(value); i++ {
		if strings.IndexByte(batchMetaChars, value[i]) >= 0 {
			escaped.WriteByte('^')
		}
		escaped.WriteByte(value[i])
	}
	return escaped.String()
}

// escapeBatchArgument quotes one argument for a batch script run by cmd.exe.
// cmd.exe does not read the Windows argv quoting rules on its own: it needs a
// CRT-escaped argument whose command characters are caret-escaped as well, so
// spaces, quotes, ampersands and parentheses reach the script as text.
func escapeBatchArgument(value string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	slashes := 0
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			slashes++
			quoted.WriteByte('\\')
		case '"':
			// Every backslash before a quote belongs to the quote; double the
			// run and escape the quote itself.
			quoted.WriteString(strings.Repeat(`\`, slashes))
			quoted.WriteString(`\"`)
			slashes = 0
		default:
			slashes = 0
			quoted.WriteByte(value[i])
		}
	}
	// Backslashes before the closing quote are part of the value: double them.
	if slashes > 0 {
		quoted.WriteString(strings.Repeat(`\`, slashes))
	}
	quoted.WriteByte('"')
	return escapeBatchMeta(quoted.String())
}

// batchCommandLine is the command line that runs script with the interpreter.
// cmd.exe reads the line itself rather than through the usual argv rules: /d
// skips AutoRun, /v:off keeps ! literal, and /s makes it strip the outer pair
// of quotes and run what is inside. The script and its arguments are escaped
// for that reading, so a path or argument with spaces or cmd syntax arrives as
// one value and nothing beside it is run as a second command.
func batchCommandLine(interpreter, script string, programArgs, userArgs []string) string {
	var line strings.Builder
	interpreter = strings.Trim(strings.TrimSpace(interpreter), `"`)
	if strings.ContainsAny(interpreter, " \t") {
		interpreter = `"` + interpreter + `"`
	}
	line.WriteString(interpreter)
	line.WriteString(` /d /v:off /s /c "`)
	line.WriteString(escapeBatchMeta(script))
	for _, arg := range programArgs {
		line.WriteByte(' ')
		line.WriteString(escapeBatchArgument(arg))
	}
	for _, arg := range userArgs {
		line.WriteByte(' ')
		line.WriteString(escapeBatchArgument(arg))
	}
	line.WriteByte('"')
	return line.String()
}
