package lineage

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokQuotedIdent
	tokString
	tokNumber
	tokSymbol
	tokOp
)

type token struct {
	kind  tokKind
	val   string // identifier text (unquoted) or raw text for other kinds
	upper string // uppercase value for unquoted identifiers, else ""
	start int
	end   int
	pos   int // 1-based line:col for error messages
}

func (t token) isKeyword(kw string) bool {
	return t.kind == tokIdent && t.upper == kw
}

func (t token) isSymbol(s string) bool {
	return (t.kind == tokSymbol || t.kind == tokOp) && t.val == s
}

type lexResult struct {
	tokens []token
}

// lexSQL tokenizes SQL. It understands line comments, block comments, single
// quoted strings (with doubled quotes), PostgreSQL dollar-quoted strings,
// double-quoted identifiers, backtick identifiers and [bracket] identifiers.
func lexSQL(src string) (*lexResult, error) {
	var toks []token
	i := 0
	line, col := 1, 1
	n := len(src)

	advance := func(k int) {
		for j := 0; j < k && i < n; j++ {
			if src[i] == '\n' {
				line++
				col = 1
			} else {
				col++
			}
			i++
		}
	}
	posStr := func() string { return fmt.Sprintf("line %d, column %d", line, col) }

	for i < n {
		c := src[i]
		// Whitespace
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			advance(1)
			continue
		}
		// Line comment
		if c == '-' && i+1 < n && src[i+1] == '-' {
			for i < n && src[i] != '\n' {
				advance(1)
			}
			continue
		}
		// Block comment (supports nesting as PostgreSQL does)
		if c == '/' && i+1 < n && src[i+1] == '*' {
			startLine, startCol := line, col
			depth := 1
			advance(2)
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					advance(2)
				} else if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					advance(2)
				} else {
					advance(1)
				}
			}
			if depth > 0 {
				return nil, fmt.Errorf("unterminated block comment at line %d, column %d", startLine, startCol)
			}
			continue
		}
		start, startPos := i, fmt.Sprintf("%d:%d", line, col)
		_ = posStr
		// Prefixed strings: E'...', N'...', X'...', B'...'
		if (c == 'E' || c == 'e' || c == 'N' || c == 'n' || c == 'X' || c == 'x' || c == 'B' || c == 'b') && i+1 < n && src[i+1] == '\'' {
			escapes := c == 'E' || c == 'e'
			advance(1)
			if err := lexSingleQuoted(src, &i, &line, &col, escapes, startPos); err != nil {
				return nil, err
			}
			toks = append(toks, token{kind: tokString, val: src[start:i], start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Single-quoted string
		if c == '\'' {
			if err := lexSingleQuoted(src, &i, &line, &col, false, startPos); err != nil {
				return nil, err
			}
			toks = append(toks, token{kind: tokString, val: src[start:i], start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Dollar-quoted string or positional parameter
		if c == '$' {
			if tag, ok := dollarTag(src[i:]); ok {
				delim := src[i : i+len(tag)]
				// find closing delimiter after opening
				idx := strings.Index(src[i+len(delim):], delim)
				if idx < 0 {
					return nil, fmt.Errorf("unterminated dollar-quoted string at %s", startPos)
				}
				advance(len(delim) + idx + len(delim))
				toks = append(toks, token{kind: tokString, val: src[start:i], start: start, end: i, pos: startLineCol(startPos)})
				continue
			}
			// $1 parameter
			j := i + 1
			for j < n && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			if j > i+1 {
				advance(j - i)
				toks = append(toks, token{kind: tokNumber, val: src[start:i], start: start, end: i, pos: startLineCol(startPos)})
				continue
			}
			advance(1)
			toks = append(toks, token{kind: tokSymbol, val: "$", start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Double-quoted identifier
		if c == '"' {
			advance(1)
			var sb strings.Builder
			closed := false
			for i < n {
				if src[i] == '"' {
					if i+1 < n && src[i+1] == '"' {
						sb.WriteByte('"')
						advance(2)
						continue
					}
					advance(1)
					closed = true
					break
				}
				sb.WriteByte(src[i])
				advance(1)
			}
			if !closed {
				return nil, fmt.Errorf("unterminated quoted identifier at %s", startPos)
			}
			toks = append(toks, token{kind: tokQuotedIdent, val: sb.String(), start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Backtick identifier (MySQL / BigQuery)
		if c == '`' {
			advance(1)
			var sb strings.Builder
			closed := false
			for i < n {
				if src[i] == '`' {
					if i+1 < n && src[i+1] == '`' {
						sb.WriteByte('`')
						advance(2)
						continue
					}
					advance(1)
					closed = true
					break
				}
				sb.WriteByte(src[i])
				advance(1)
			}
			if !closed {
				return nil, fmt.Errorf("unterminated backtick identifier at %s", startPos)
			}
			toks = append(toks, token{kind: tokQuotedIdent, val: sb.String(), start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// [bracket] identifier (T-SQL). A '[' directly after an identifier or ')'
		// is an array subscript, not a quoted identifier.
		if c == '[' {
			subscript := false
			if len(toks) > 0 {
				prev := toks[len(toks)-1]
				if prev.kind == tokQuotedIdent || prev.isSymbol(")") || prev.kind == tokNumber ||
					(prev.kind == tokIdent && !keywords[prev.upper]) {
					subscript = true
				}
			}
			j := i + 1
			var sb strings.Builder
			closed := false
			for j < n && !subscript {
				if src[j] == ']' {
					if j+1 < n && src[j+1] == ']' {
						sb.WriteByte(']')
						j += 2
						continue
					}
					closed = true
					j++
					break
				}
				if src[j] == '\n' {
					break
				}
				sb.WriteByte(src[j])
				j++
			}
			if !subscript && closed && sb.Len() > 0 {
				advance(j - i)
				toks = append(toks, token{kind: tokQuotedIdent, val: sb.String(), start: start, end: i, pos: startLineCol(startPos)})
				continue
			}
			// Otherwise treat as a symbol (array subscript).
			advance(1)
			toks = append(toks, token{kind: tokSymbol, val: "[", start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Number
		if c >= '0' && c <= '9' || (c == '.' && i+1 < n && src[i+1] >= '0' && src[i+1] <= '9') {
			j := i
			for j < n && (src[j] >= '0' && src[j] <= '9' || src[j] == '.') {
				j++
			}
			if j < n && (src[j] == 'e' || src[j] == 'E') {
				k := j + 1
				if k < n && (src[k] == '+' || src[k] == '-') {
					k++
				}
				if k < n && src[k] >= '0' && src[k] <= '9' {
					for k < n && src[k] >= '0' && src[k] <= '9' {
						k++
					}
					j = k
				}
			}
			// hex literal 0x...
			if j == i+1 && (src[i] == '0') && j < n && (src[j] == 'x' || src[j] == 'X') {
				k := j + 1
				for k < n && isHex(src[k]) {
					k++
				}
				j = k
			}
			advance(j - i)
			toks = append(toks, token{kind: tokNumber, val: src[start:i], start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Identifier or keyword
		r, size := utf8.DecodeRuneInString(src[i:])
		if isIdentStart(r) {
			j := i + size
			for j < n {
				r2, sz := utf8.DecodeRuneInString(src[j:])
				if !isIdentPart(r2) {
					break
				}
				j += sz
			}
			advance(j - i)
			val := src[start:i]
			toks = append(toks, token{kind: tokIdent, val: val, upper: strings.ToUpper(val), start: start, end: i, pos: startLineCol(startPos)})
			continue
		}
		// Multi-character operators
		two := ""
		if i+1 < n {
			two = src[i : i+2]
		}
		three := ""
		if i+2 < n {
			three = src[i : i+3]
		}
		switch {
		case three == "->>" || three == "#>>":
			advance(3)
			toks = append(toks, token{kind: tokOp, val: three, start: start, end: i, pos: startLineCol(startPos)})
		case two == "::" || two == "<=" || two == ">=" || two == "<>" || two == "!=" || two == "||" || two == "->" || two == "#>" || two == ":=" || two == "=>" || two == "!~" || two == "~*" || two == "<<" || two == ">>" || two == "@>" || two == "<@":
			advance(2)
			toks = append(toks, token{kind: tokOp, val: two, start: start, end: i, pos: startLineCol(startPos)})
		default:
			advance(1)
			ch := src[start:i]
			if strings.ContainsAny(ch, "(),.;*+-/%=<>:?@&|^~!") || ch == "[" || ch == "]" || ch == "{" || ch == "}" {
				toks = append(toks, token{kind: tokOp, val: ch, start: start, end: i, pos: startLineCol(startPos)})
			} else {
				return nil, fmt.Errorf("unexpected character %q at %s", ch, startPos)
			}
		}
	}
	toks = append(toks, token{kind: tokEOF, start: n, end: n, pos: line})
	return &lexResult{tokens: toks}, nil
}

func startLineCol(s string) int {
	var l, c int
	fmt.Sscanf(s, "%d:%d", &l, &c)
	return l*100000 + c
}

func lexSingleQuoted(src string, i, line, col *int, escapes bool, startPos string) error {
	n := len(src)
	advance := func(k int) {
		for j := 0; j < k && *i < n; j++ {
			if src[*i] == '\n' {
				*line++
				*col = 1
			} else {
				*col++
			}
			*i++
		}
	}
	advance(1) // opening quote
	for *i < n {
		c := src[*i]
		if escapes && c == '\\' && *i+1 < n {
			advance(2)
			continue
		}
		if c == '\'' {
			if *i+1 < n && src[*i+1] == '\'' {
				advance(2)
				continue
			}
			advance(1)
			return nil
		}
		advance(1)
	}
	return fmt.Errorf("unterminated string literal at %s", startPos)
}

// dollarTag checks for $tag$ at the start of s.
func dollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	j := 1
	for j < len(s) {
		c := s[j]
		if c == '$' {
			return s[:j+1], true
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return "", false
		}
		if j == 1 && c >= '0' && c <= '9' {
			return "", false
		}
		j++
	}
	return "", false
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isIdentStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
