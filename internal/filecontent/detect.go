package filecontent

import (
	"bytes"
	"errors"
	"strings"

	"github.com/saintfish/chardet"
)

// DecodeDocument first looks for Unicode, then tries the configured host
// encoding, and finally uses statistical detection for unmarked legacy text.
func DecodeDocument(data []byte, preferred string, limit int) (Text, error) {
	text, err := Decode(data, "", limit)
	if !errors.Is(err, ErrChooseEncoding) {
		return text, err
	}
	if preferred != "" {
		if decoded, err := Decode(data, preferred, limit); err == nil {
			return decoded, nil
		}
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Text{}, ErrChooseEncoding
	}
	return detectLegacyText(data, limit)
}

func detectLegacyText(data []byte, limit int) (Text, error) {
	// The detector ranks a bounded sample. Its scores are heuristic, so
	// require both a strong signal and a clear lead over competing charsets.
	const (
		sampleBytes  = 32 << 10
		minScore     = 80
		minScoreLead = 15
	)
	candidates, err := chardet.NewTextDetector().DetectAll(data[:min(len(data), sampleBytes)])
	if err != nil || candidates[0].Confidence < minScore ||
		(len(candidates) > 1 && candidates[0].Confidence-candidates[1].Confidence < minScoreLead) {
		return Text{}, ErrChooseEncoding
	}
	var name string
	switch label := strings.ToUpper(candidates[0].Charset); label {
	case "GB-18030":
		// The detector groups GBK and GB18030. Preserve GBK's repertoire
		// when possible; GB18030 is needed for its four-byte characters.
		if decoded, err := Decode(data, "GBK", limit); err == nil {
			return decoded, nil
		}
		name = "GB18030"
	case "BIG5":
		name = "Big5"
	case "SHIFT_JIS":
		name = "Shift_JIS"
	case "WINDOWS-1252":
		name = "Windows-1252"
	case "EUC-JP", "EUC-KR", "ISO-8859-1", "KOI8-R":
		name = label
	default:
		return Text{}, ErrChooseEncoding
	}
	// A guess is only useful if the entire file is valid text and saves
	// back to its original bytes. Leave unsupported or invalid data to
	// the existing chooser.
	decoded, err := Decode(data, name, limit)
	if err != nil {
		return Text{}, ErrChooseEncoding
	}
	return decoded, nil
}
