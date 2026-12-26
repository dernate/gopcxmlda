package gopcxmlda

import (
	"fmt"
	"log"
	"strings"
	"unicode/utf8"
)

// maxLogTextBytes limits the error text in a single log entry. Much of it can be chosen
// by the server, which could otherwise fill the log with entries as long as a response.
const maxLogTextBytes = 8 << 10

// logError writes err to the standard logger as a single line. Its text can come from the
// server, so control characters in it are written as escapes, see logText: a line break
// can't start a line that looks like another log entry. This includes the line breaks
// that errors.Join puts between errors, which appear as \n.
func logError(err error, function string) {
	if err != nil {
		log.Printf("gopcxmlda error at %s: %s", function, logText(err.Error()))
	}
}

// logText returns text the way it is written to the log: control characters, the Unicode
// line and paragraph separators and invalid UTF-8 bytes as Go escapes, everything else as
// it is. Beyond maxLogTextBytes, counted with the escapes, it is cut between two
// characters or escapes, and the length of the whole text is given instead.
func logText(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		written := text[i : i+size]
		switch {
		case r == '\n':
			written = `\n`
		case r == '\r':
			written = `\r`
		case r == '\t':
			written = `\t`
		case r < 0x20, r == 0x7f, r == utf8.RuneError && size == 1:
			written = fmt.Sprintf(`\x%02x`, text[i])
		case r >= 0x80 && r <= 0x9f, r == '\u2028', r == '\u2029':
			written = fmt.Sprintf(`\u%04x`, r)
		}
		if b.Len()+len(written) > maxLogTextBytes {
			return b.String() + fmt.Sprintf("… (truncated, %d bytes)", len(text))
		}
		b.WriteString(written)
		i += size
	}
	return b.String()
}
