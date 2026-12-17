package x11

import (
	_ "embed"
	"strconv"
	"strings"
)

// rgbText is the X11 color database. Clients look names up through
// LookupColor and AllocNamedColor, so the server has to know the same names
// Xorg does; Tk, for example, fails startup on any rgb.txt name it cannot
// resolve against the server.
//
//go:embed data/rgb.txt
var rgbText string

// colorNames maps an X11 color name, normalized to lowercase without
// whitespace, to its 24-bit RGB value.
var colorNames = parseColorTable(rgbText)

func parseColorTable(text string) map[string]uint32 {
	table := make(map[string]uint32, 800)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '!' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		r, errR := strconv.Atoi(fields[0])
		g, errG := strconv.Atoi(fields[1])
		b, errB := strconv.Atoi(fields[2])
		if errR != nil || errG != nil || errB != nil {
			continue
		}
		name := normalizeColorName(strings.Join(fields[3:], ""))
		table[name] = uint32(r)<<16 | uint32(g)<<8 | uint32(b)
	}
	return table
}

// normalizeColorName lowercases a color name and drops whitespace: rgb.txt
// lists both "ghost white" and "GhostWhite", and clients send either form.
func normalizeColorName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == ' ' || c == '\t':
			continue
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// parseColorName parses a color specification the way XParseColor does: an
// X11 color name from rgb.txt, a "#" prefixed hexadecimal value with 1 to 4
// digits per component, or an "rgb:" value with 1 to 4 hex digits per
// component. It returns 24-bit RGB.
func parseColorName(name string) (uint32, bool) {
	normalized := normalizeColorName(name)
	if c, ok := colorNames[normalized]; ok {
		return c, true
	}
	if strings.HasPrefix(normalized, "#") {
		hex := normalized[1:]
		if len(hex)%3 != 0 || len(hex) < 3 || len(hex) > 12 {
			return 0, false
		}
		digits := len(hex) / 3
		r, okR := parseColorComponent(hex[:digits])
		g, okG := parseColorComponent(hex[digits : digits*2])
		b, okB := parseColorComponent(hex[digits*2:])
		if !okR || !okG || !okB {
			return 0, false
		}
		return uint32(r)<<16 | uint32(g)<<8 | uint32(b), true
	}
	if strings.HasPrefix(normalized, "rgb:") {
		parts := strings.Split(normalized[len("rgb:"):], "/")
		if len(parts) != 3 || len(parts[0]) == 0 || len(parts[0]) > 4 || len(parts[1]) == 0 || len(parts[1]) > 4 || len(parts[2]) == 0 || len(parts[2]) > 4 {
			return 0, false
		}
		r, okR := parseColorComponent(parts[0])
		g, okG := parseColorComponent(parts[1])
		b, okB := parseColorComponent(parts[2])
		if !okR || !okG || !okB {
			return 0, false
		}
		return uint32(r)<<16 | uint32(g)<<8 | uint32(b), true
	}
	return 0, false
}

// parseColorComponent scales 1 to 4 hexadecimal digits to an 8-bit channel,
// replicating the high bits as XParseColor does.
func parseColorComponent(digits string) (uint8, bool) {
	v, err := strconv.ParseUint(digits, 16, 16)
	if err != nil {
		return 0, false
	}
	switch len(digits) {
	case 1:
		return uint8(v * 0x11), true
	case 2:
		return uint8(v), true
	case 3:
		return uint8(v >> 4), true
	case 4:
		return uint8(v >> 8), true
	}
	return 0, false
}
