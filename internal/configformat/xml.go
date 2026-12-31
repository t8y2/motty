package configformat

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// Use the decoder for structure, but copy the original tokens so namespace
// prefixes, entity spelling, attributes and self-closing tags survive.
func formatXML(src string, indentWidth int) (string, error) {
	src = normalizeLineEndings(src)
	if strings.TrimSpace(src) == "" {
		return src, nil
	}
	// The editor decodes files into UTF-8 before formatting, while an XML
	// declaration keeps the file's original encoding; accept it as decoded.
	decoder := xml.NewDecoder(strings.NewReader(src))
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	fail := func(message string) (string, error) {
		line, column := decoder.InputPos()
		return "", &FormatError{Line: line, Column: column, Message: message}
	}

	type element struct {
		source, output int // positions immediately after the opening tag
		preserve       bool
	}
	var stack []element
	var out bytes.Buffer
	root := false
	blankLines := 0
	indent := strings.Repeat(" ", indentWidth)
	for {
		start := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(err.Error())
		}
		end := int(decoder.InputOffset())
		raw := src[start:end]
		switch token.(type) {
		case xml.CharData:
			// Check the source, not decoded data: even a whitespace-only
			// CDATA section or character reference must stay intact.
			if strings.Trim(raw, " \t\n") != "" {
				if len(stack) == 0 {
					return fail("text outside the XML root element")
				}
				stack[len(stack)-1].preserve = true
			} else {
				blankLines = max(0, strings.Count(raw, "\n")-1)
			}
			continue
		case xml.EndElement:
			parent := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			// Text can follow a child. Undo speculative indentation for
			// mixed content, protected subtrees and whitespace-only leaves.
			if parent.preserve || parent.output == out.Len() {
				out.Truncate(parent.output)
				out.WriteString(src[parent.source:end])
				blankLines = 0
				continue
			}
		}
		for range blankLines {
			out.WriteByte('\n')
		}
		blankLines = 0
		if out.Len() != 0 {
			out.WriteByte('\n')
			for range stack {
				out.WriteString(indent)
			}
		}
		out.WriteString(raw)
		if tag, ok := token.(xml.StartElement); ok {
			if len(stack) == 0 {
				if root {
					return fail("multiple XML root elements")
				}
				root = true
			}
			if len(stack) >= 256 {
				return fail("XML nesting too deep to indent")
			}
			frame := element{source: end, output: out.Len()}
			for _, attr := range tag.Attr {
				if attr.Name.Space == "http://www.w3.org/XML/1998/namespace" && attr.Name.Local == "space" && attr.Value == "preserve" {
					frame.preserve = true
				}
			}
			stack = append(stack, frame)
		}
	}
	if !root {
		return fail("missing XML root element")
	}
	out.WriteByte('\n')
	return out.String(), nil
}
