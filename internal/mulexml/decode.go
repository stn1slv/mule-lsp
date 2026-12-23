package mulexml

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
)

var declaredEncoding = regexp.MustCompile(`^<\?xml[^>]*?\sencoding\s*=\s*["']([A-Za-z0-9._-]+)["']`)

// Decode turns the bytes of a file into text. It reads the encodings that
// expat reads without help: UTF-8, UTF-16 with a byte order mark, ISO-8859-1
// and US-ASCII. Another encoding is ErrNotAnalysed, not a defect of the file.
func Decode(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		return string(data[3:]), nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		return decodeUTF16(data[2:], binary.LittleEndian), nil
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		return decodeUTF16(data[2:], binary.BigEndian), nil
	}
	match := declaredEncoding.FindSubmatch(data)
	if match == nil {
		return string(data), nil
	}
	switch name := strings.ToLower(string(match[1])); name {
	case "utf-8", "us-ascii":
		return string(data), nil
	case "iso-8859-1":
		var text strings.Builder
		for _, b := range data {
			text.WriteRune(rune(b))
		}
		return text.String(), nil
	default:
		return "", fmt.Errorf("%w: the encoding %s", ErrNotAnalysed, name)
	}
}

func decodeUTF16(data []byte, order binary.ByteOrder) string {
	units := make([]uint16, 0, len(data)/2)
	for ; len(data) >= 2; data = data[2:] {
		units = append(units, order.Uint16(data))
	}
	return string(utf16.Decode(units))
}

// Position is a place in a text as LSP counts it: both numbers start at 0, and
// Character counts UTF-16 code units.
type Position struct{ Line, Character int }

// Position converts a byte offset of the text.
func (d *Document) Position(offset int) Position {
	line := d.line(offset)
	return Position{Line: line, Character: utf16Len(d.Text[d.lines[line]:offset])}
}

// Offset converts a position to a byte offset. A position after the end of its
// line is the end of that line.
func (d *Document) Offset(at Position) int {
	if at.Line < 0 {
		return 0
	}
	if at.Line >= len(d.lines) {
		return len(d.Text)
	}
	start, end := d.lineBounds(at.Line)
	units := 0
	for index, r := range d.Text[start:end] {
		if units >= at.Character {
			return start + index
		}
		units += utf16.RuneLen(r)
	}
	return end
}

func (d *Document) lineBounds(line int) (start, end int) {
	start, end = d.lines[line], len(d.Text)
	if line+1 < len(d.lines) {
		end = d.lines[line+1] - 1
	}
	return start, end
}

func utf16Len(text string) int {
	units := 0
	for _, r := range text {
		units += utf16.RuneLen(r)
	}
	return units
}
