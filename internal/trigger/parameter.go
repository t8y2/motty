package trigger

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Colors accepts iTerm2's {foreground,background} pair. A single color is a
// foreground shortcut for Highlight Text and a background for Highlight Line.
type Colors struct{ Foreground, Background *[3]uint8 }

func ParseColors(action Action, value string) (Colors, error) {
	var pair Colors
	value = strings.TrimSpace(value)
	parts := []string{value}
	if strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}") {
		parts = strings.Split(value[1:len(value)-1], ",")
	}
	if len(parts) < 1 || len(parts) > 2 {
		return pair, errors.New("invalid color pair")
	}
	for index, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		color, err := parseColor(part)
		if err != nil {
			return Colors{}, err
		}
		if index == 1 || len(parts) == 1 && action == HighlightLine {
			pair.Background = &color
		} else {
			pair.Foreground = &color
		}
	}
	if pair.Foreground == nil && pair.Background == nil {
		return pair, errors.New("enter at least one color")
	}
	return pair, nil
}

func parseColor(value string) ([3]uint8, error) {
	var rgb [3]uint8
	names := map[string]string{"black": "000000", "white": "ffffff", "red": "ff0000", "green": "00ff00", "blue": "0000ff", "yellow": "ffff00", "cyan": "00ffff", "magenta": "ff00ff", "orange": "ff8000", "purple": "800080", "gray": "808080"}
	value = strings.ToLower(value)
	if name, ok := names[value]; ok {
		value = name
	}
	value = strings.TrimPrefix(strings.TrimPrefix(value, "srgb:"), "#")
	if len(value) == 3 {
		value = strings.Repeat(value[0:1], 2) + strings.Repeat(value[1:2], 2) + strings.Repeat(value[2:3], 2)
	}
	if len(value) != 6 {
		return rgb, errors.New("use #rgb, #rrggbb or {foreground,background}")
	}
	for index := range rgb {
		channel, err := strconv.ParseUint(value[index*2:index*2+2], 16, 8)
		if err != nil {
			return rgb, errors.New("invalid hexadecimal color")
		}
		rgb[index] = uint8(channel)
	}
	return rgb, nil
}

func (colors Colors) ITermParameter() string {
	encode := func(color *[3]uint8) string {
		if color == nil {
			return ""
		}
		return fmt.Sprintf("%02x%02x%02x", color[0], color[1], color[2])
	}
	return "{" + encode(colors.Foreground) + "," + encode(colors.Background) + "}"
}

func ValidHyperlink(value string) bool {
	if len(value) > 2048 || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(value)
	return err == nil && u.Scheme != ""
}

// ValidateParameter validates values that can be checked before capture-group
// substitution. Dynamic values are checked again by the action dispatcher.
func ValidateParameter(action Action, value string) error {
	if !action.NeedsParameter() {
		return nil
	}
	if value == "" || len(value) > MaxText {
		return errors.New("enter a parameter up to 4096 bytes")
	}
	for index := 0; index+1 < len(value); index++ {
		if value[index] == '\\' && value[index+1] >= '0' && value[index+1] <= '9' {
			return nil
		}
	}
	switch action {
	case HighlightText, HighlightLine:
		_, err := ParseColors(action, value)
		return err
	case MakeHyperlink:
		if !ValidHyperlink(value) {
			return errors.New("enter an absolute URL")
		}
	}
	return nil
}
