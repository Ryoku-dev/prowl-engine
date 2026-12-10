package extract

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// jsStringLiteral decodes an ECMAScript string literal. Unpaired surrogates
// cannot be represented losslessly as UTF-8 symbol names and are rejected.
func jsStringLiteral(s string) (string, bool) {
	if len(s) < 2 || (s[0] != '\'' && s[0] != '"') || s[len(s)-1] != s[0] {
		return "", false
	}
	var out strings.Builder
	var pending rune
	emit := func(r rune) bool {
		if pending != 0 {
			if r < 0xdc00 || r > 0xdfff {
				return false
			}
			out.WriteRune(utf16.DecodeRune(pending, r))
			pending = 0
			return true
		}
		if r >= 0xd800 && r <= 0xdbff {
			pending = r
			return true
		}
		if r >= 0xdc00 && r <= 0xdfff {
			return false
		}
		out.WriteRune(r)
		return true
	}
	body := s[1 : len(s)-1]
	for i := 0; i < len(body); {
		r, n := utf8.DecodeRuneInString(body[i:])
		if r == utf8.RuneError && n == 1 {
			return "", false
		}
		i += n
		if r != '\\' {
			if r == '\n' || r == '\r' || r == rune(s[0]) || !emit(r) {
				return "", false
			}
			continue
		}
		if i == len(body) {
			return "", false
		}
		c, n := utf8.DecodeRuneInString(body[i:])
		if c == utf8.RuneError && n == 1 {
			return "", false
		}
		i += n
		switch c {
		case '\n', '\u2028', '\u2029':
			continue
		case '\r':
			if i < len(body) && body[i] == '\n' {
				i++
			}
			continue
		case 'b':
			r = '\b'
		case 'f':
			r = '\f'
		case 'n':
			r = '\n'
		case 'r':
			r = '\r'
		case 't':
			r = '\t'
		case 'v':
			r = '\v'
		case '0':
			if i < len(body) && body[i] >= '0' && body[i] <= '9' {
				return "", false
			}
			r = 0
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			return "", false
		case 'x', 'u':
			count := 2
			if c == 'u' {
				count = 4
			}
			if c == 'u' && i < len(body) && body[i] == '{' {
				end := strings.IndexByte(body[i+1:], '}')
				if end < 0 || end == 0 {
					return "", false
				}
				end += i + 1
				v, err := strconv.ParseUint(body[i+1:end], 16, 32)
				if err != nil || v > utf8.MaxRune {
					return "", false
				}
				r = rune(v)
				i = end + 1
			} else {
				if i+count > len(body) {
					return "", false
				}
				v, err := strconv.ParseUint(body[i:i+count], 16, 32)
				if err != nil {
					return "", false
				}
				r = rune(v)
				i += count
			}
		default:
			r = c
		}
		if !emit(r) {
			return "", false
		}
	}
	if pending != 0 {
		return "", false
	}
	return out.String(), true
}
