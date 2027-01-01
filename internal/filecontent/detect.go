package filecontent

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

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
	candidates, err := chardet.NewTextDetector().DetectAll(detectionSample(data, sampleBytes))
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

// detectionSample keeps the initial sample when it contains non-ASCII bytes,
// because the detector uses the surrounding language to score single-byte
// encodings. If plain ASCII fills the sample, collect lines with non-ASCII
// bytes from later in the file. Line feeds are safe boundaries in the
// supported encodings.
func detectionSample(data []byte, limit int) []byte {
	head := data[:min(len(data), limit)]
	nonASCII := func(b byte) bool { return b >= utf8.RuneSelf }
	if len(data) <= limit || slices.ContainsFunc(head, nonASCII) {
		return head
	}

	sample := make([]byte, 0, limit)
	for line := range bytes.Lines(data) {
		start := slices.IndexFunc(line, nonASCII)
		if start < 0 {
			continue
		}
		room := limit - len(sample)
		if len(line) > room {
			// The first byte above ASCII always starts a character, so the
			// plain start of a very long line can be left out.
			line = line[start:]
		}
		sample = append(sample, line[:min(len(line), room)]...)
		if len(sample) == limit {
			break
		}
	}
	return sample
}
