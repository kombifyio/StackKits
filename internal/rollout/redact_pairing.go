package rollout

import (
	"regexp"
	"strings"
)

// qrRedacted stands in a log for all rows of one QR code.
const qrRedacted = "<QR code redacted>"

// qrRowGlyphs is how many blocks one line needs to be read as a row of a QR code.
// The smallest code is 21 modules wide, with a filled corner on two sides.
const qrRowGlyphs = 8

var (
	// encodedSecret is a credential inside an address that is itself a
	// parameter: `…%23token%3D<value>`, also encoded more than once.
	encodedSecret = regexp.MustCompile(`(?i)((?:token|password|passwd|secret|credential|api[_-]?key|private[_-]?key)(?:%(?:25)*22)?%(?:25)*3[ad](?:%(?:25)*2[02])*)` +
		`(?:[^\s"'<>&,;%\\]|%(?:25)*(?:[013-9a-f][0-9a-f]|2[013-57-9abdef]))+`)
	// qrTail is the end of a line that holds nothing but blocks, blanks and colours.
	qrTail      = regexp.MustCompile(`(?:[\x{2580}-\x{259F}\x{00A0}\s]|\x1b\[[0-9;]*m)+$`)
	qrGlyph     = regexp.MustCompile(`[\x{2580}-\x{259F}]|\x1b\[(?:[0-9]+;)*(?:7|4[0-8]|10[0-7])(?:;[0-9]+)*m`)
	logLineTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\S+|\d{2}:\d{2}:\d{2}(?:[.,]\d+)?`)
)

// RedactPairing removes what a program prints so that a device can pair with it:
// the rows of a QR code, which one marker replaces, and a credential in an encoded
// address. A QR code spans lines, so a reader of a log calls this on the whole
// text before it takes the lines apart.
func RedactPairing(text string) string {
	if strings.IndexByte(text, '%') >= 0 {
		text = encodedSecret.ReplaceAllString(text, `${1}<redacted>`)
	}
	// Every block starts with \xe2\x96; a coloured blank with an escape.
	if !strings.Contains(text, "\xe2\x96") && !strings.Contains(text, "\x1b[") {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	inside, source := false, ""
	for line := range strings.SplitAfterSeq(text, "\n") {
		tail := qrTail.FindStringIndex(line)
		glyphs := 0
		if tail != nil {
			glyphs = len(qrGlyph.FindAllStringIndex(line[tail[0]:], qrRowGlyphs))
		}
		if glyphs == 0 {
			inside = false
			out.WriteString(line)
			continue
		}
		head := line[:tail[0]]
		from := logLineTime.ReplaceAllString(head, "")
		if inside && from == source {
			continue
		}
		if inside = glyphs == qrRowGlyphs; !inside {
			out.WriteString(line)
			continue
		}
		source = from
		out.WriteString(head)
		if head != "" {
			out.WriteByte(' ')
		}
		out.WriteString(qrRedacted)
		if strings.HasSuffix(line, "\n") {
			out.WriteByte('\n')
		}
	}
	return out.String()
}
