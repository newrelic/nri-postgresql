package performancemetrics

import (
	"errors"
	"strings"
)

var errUnsafeExplainQuery = errors.New("query text is not a single explainable statement")

// explainableKeywords are the statement types accepted as the target of EXPLAIN.
// EXPLAIN without ANALYZE only plans the statement, so DML is safe to include.
var explainableKeywords = map[string]struct{}{
	"SELECT": {}, "WITH": {}, "VALUES": {}, "TABLE": {},
	"INSERT": {}, "UPDATE": {}, "DELETE": {}, "MERGE": {},
}

// buildExplainQuery returns "EXPLAIN (FORMAT JSON) <text>" only if text is exactly one
// explainable statement. The text originates from pg_stat_activity/pg_stat_monitor and is
// controlled by any database user, and lib/pq sends it via the simple query protocol,
// which would run semicolon-separated statements under the monitoring role.
func buildExplainQuery(text string) (string, error) {
	stmt, err := singleStatement(text)
	if err != nil {
		return "", err
	}
	return "EXPLAIN (FORMAT JSON) " + stmt, nil
}

// singleStatement validates that text holds one statement beginning with an allowed keyword and
// returns it without a trailing semicolon. It is deliberately conservative: anything it cannot
// confidently tokenize (unterminated literals or comments) is rejected.
func singleStatement(text string) (string, error) {
	n := len(text)
	i := 0
	start := -1 // index of first token after leading whitespace/comments
	end := 0    // end of statement content (exclusive), excluding trailing ';'
	seenSemicolon := false

	for i < n {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < n && text[i+1] == '-':
			for i < n && text[i] != '\n' && text[i] != '\r' {
				i++
			}
		case c == '/' && i+1 < n && text[i+1] == '*':
			j, ok := skipBlockComment(text, i)
			if !ok {
				return "", errUnsafeExplainQuery
			}
			i = j
		case c == ';':
			seenSemicolon = true
			i++
		default:
			if seenSemicolon {
				return "", errUnsafeExplainQuery // content after a statement terminator
			}
			if start < 0 {
				start = i
				if !startsWithAllowedKeyword(text[i:]) {
					return "", errUnsafeExplainQuery
				}
			}
			j, ok := skipToken(text, i)
			if !ok {
				return "", errUnsafeExplainQuery
			}
			i = j
			end = i
		}
	}
	if start < 0 {
		return "", errUnsafeExplainQuery
	}
	return text[start:end], nil
}

// startsWithAllowedKeyword reports whether s begins, after any opening parentheses and
// whitespace, with an explainable keyword. Parenthesized selects such as
// "(SELECT 1) UNION (SELECT 2)" are valid statements. Parentheses never end a statement, so
// skipping them cannot hide a terminator from the checks in singleStatement.
func startsWithAllowedKeyword(s string) bool {
	k := 0
	for k < len(s) && (s[k] == '(' || s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '\r' || s[k] == '\f' || s[k] == '\v') {
		k++
	}
	return hasAllowedKeyword(s[k:])
}

func hasAllowedKeyword(s string) bool {
	k := 0
	for k < len(s) && (s[k] >= 'a' && s[k] <= 'z' || s[k] >= 'A' && s[k] <= 'Z') {
		k++
	}
	_, ok := explainableKeywords[strings.ToUpper(s[:k])]
	return ok && (k == len(s) || !isIdentChar(s[k]))
}

func isIdentChar(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// skipBlockComment returns the index after the (nestable) comment starting at i.
func skipBlockComment(s string, i int) (int, bool) {
	depth := 0
	for i < len(s) {
		switch {
		case s[i] == '/' && i+1 < len(s) && s[i+1] == '*':
			depth++
			i += 2
		case s[i] == '*' && i+1 < len(s) && s[i+1] == '/':
			depth--
			i += 2
			if depth == 0 {
				return i, true
			}
		default:
			i++
		}
	}
	return 0, false
}

// skipToken advances over one non-whitespace, non-comment, non-';' token starting at i,
// consuming whole quoted constructs so semicolons inside them are ignored.
func skipToken(s string, i int) (int, bool) {
	switch c := s[i]; {
	case c == '\'':
		// Backslash escapes apply only to E'...' strings; treat them so when preceded by E/e
		// that is not part of a longer identifier.
		escape := i > 0 && (s[i-1] == 'E' || s[i-1] == 'e') && (i == 1 || !isIdentChar(s[i-2]))
		return skipQuoted(s, i, '\'', escape)
	case c == '"':
		return skipQuoted(s, i, '"', false)
	case c == '$':
		if tagEnd := dollarTagEnd(s, i); tagEnd > 0 {
			tag := s[i : tagEnd+1]
			idx := strings.Index(s[tagEnd+1:], tag)
			if idx < 0 {
				return 0, false
			}
			return tagEnd + 1 + idx + len(tag), true
		}
		return i + 1, true
	default:
		return i + 1, true
	}
}

// dollarTagEnd returns the index of the closing '$' of a dollar-quote opening tag at i, or -1.
func dollarTagEnd(s string, i int) int {
	if i > 0 && isIdentChar(s[i-1]) {
		return -1 // e.g. $1 parameter or identifier containing '$'
	}
	for j := i + 1; j < len(s); j++ {
		switch {
		case s[j] == '$':
			return j
		case j == i+1 && s[j] >= '0' && s[j] <= '9':
			return -1 // positional parameter such as $1
		case !isIdentChar(s[j]) || s[j] == '$':
			return -1
		}
	}
	return -1
}

// oddBackslashRunBefore reports whether the run of backslashes ending just before index j
// (not reaching below lo) has odd length.
func oddBackslashRunBefore(s string, lo, j int) bool {
	n := 0
	for k := j - 1; k >= lo && s[k] == '\\'; k-- {
		n++
	}
	return n%2 == 1
}

func skipQuoted(s string, i int, quote byte, backslashEscapes bool) (int, bool) {
	for j := i + 1; j < len(s); j++ {
		switch {
		case backslashEscapes && s[j] == '\\':
			j++
		case s[j] == quote:
			// In a plain '...' literal, `\'` closes the string when standard_conforming_strings
			// is on (the default) but is an escaped quote when it is off. The two readings
			// disagree about where the literal ends, so refuse rather than guess.
			if quote == '\'' && !backslashEscapes && oddBackslashRunBefore(s, i+1, j) {
				return 0, false
			}
			if j+1 < len(s) && s[j+1] == quote {
				j++ // doubled quote
				continue
			}
			return j + 1, true
		}
	}
	return 0, false
}
