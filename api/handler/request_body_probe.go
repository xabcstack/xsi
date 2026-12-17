package handler

import "bytes"

// hasEscapedLetter reports whether a JSON document writes an ASCII letter or
// underscore as a \u00XX escape. A document that does not spells every name
// made of those characters literally, so searching its bytes for a quoted
// name finds every member and value so named.
func hasEscapedLetter(doc []byte) bool {
	for rest := doc; ; {
		i := bytes.IndexByte(rest, '\\')
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
		if len(rest) >= 4 && rest[0] == 'u' && rest[1] == '0' && rest[2] == '0' && rest[3] >= '4' && rest[3] <= '7' {
			return true
		}
	}
}
