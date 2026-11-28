package jsplugin

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// findForbiddenSyntax lexes JavaScript source and reports the first forbidden
// async, await, or import keyword token outside comments, strings, template
// text, regex literals, property accesses, and object literal keys.
func findForbiddenSyntax(source string) string {
	const (
		parenNormal byte = iota
		parenControl
		parenFor
	)
	n := len(source)
	i := 0
	exprAllowed := true
	prevDot := false
	prevText := ""
	prevColonExpr := false
	prevControlKind := parenNormal
	pendingFuncClassExpr := false
	ternaryDepth := 0
	var templateBraceStack []int
	var braceExprStack []bool
	var parenStack []byte

	isExprBraceStart := func() bool {
		if pendingFuncClassExpr {
			return true
		}
		if prevText == ":" {
			return prevColonExpr
		}
		switch prevText {
		case "=", "(", "[", ",", "?", "??", "+", "-", "*", "/", "%", "&", "|", "^", "!", "~", "<", ">", "...", "${",
			"return", "throw", "yield", "await", "typeof", "void", "delete", "new", "in", "of", "instanceof", "default":
			return true
		default:
			return false
		}
	}

	scanTemplate := func() {
		for i < n {
			ch := source[i]
			if ch == '\\' {
				if i+2 < n && source[i+1] == '\r' && source[i+2] == '\n' {
					i += 3
				} else if i+1 < n {
					_, sz := utf8.DecodeRuneInString(source[i+1:])
					i += 1 + sz
				} else {
					i++
				}
				continue
			}
			if ch == '`' {
				i++
				exprAllowed = false
				prevDot = false
				prevText = "`"
				prevColonExpr = false
				prevControlKind = parenNormal
				return
			}
			if ch == '$' && i+1 < n && source[i+1] == '{' {
				i += 2
				templateBraceStack = append(templateBraceStack, 0)
				exprAllowed = true
				prevDot = false
				prevText = "${"
				prevColonExpr = false
				prevControlKind = parenNormal
				return
			}
			_, sz := utf8.DecodeRuneInString(source[i:])
			i += sz
		}
	}

	for i < n {
		r, size := utf8.DecodeRuneInString(source[i:])
		// Whitespace (including NBSP U+00A0, BOM U+FEFF, LS U+2028, PS U+2029, and Unicode Zs)
		if isJSWhitespaceRune(r) {
			i += size
			continue
		}
		ch := source[i]
		// Line comment (terminated by LF, CR, U+2028, or U+2029)
		if ch == '/' && i+1 < n && source[i+1] == '/' {
			i += 2
			for i < n {
				lr, lsz := utf8.DecodeRuneInString(source[i:])
				if isJSLineTerminator(lr) {
					break
				}
				i += lsz
			}
			continue
		}
		// Block comment
		if ch == '/' && i+1 < n && source[i+1] == '*' {
			i += 2
			for i+1 < n && !(source[i] == '*' && source[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			continue
		}
		// String literal
		if ch == '\'' || ch == '"' {
			quote := ch
			i++
			for i < n {
				c := source[i]
				if c == '\\' {
					if i+2 < n && source[i+1] == '\r' && source[i+2] == '\n' {
						i += 3
					} else if i+1 < n {
						_, sz := utf8.DecodeRuneInString(source[i+1:])
						i += 1 + sz
					} else {
						i++
					}
					continue
				}
				if c == quote || c == '\n' || c == '\r' {
					i++
					break
				}
				_, sz := utf8.DecodeRuneInString(source[i:])
				i += sz
			}
			exprAllowed = false
			prevDot = false
			prevText = "str"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Template literal
		if ch == '`' {
			i++
			scanTemplate()
			continue
		}
		// Regex literal vs division operator
		if ch == '/' {
			if exprAllowed {
				i++
				inClass := false
				for i < n {
					cr, csz := utf8.DecodeRuneInString(source[i:])
					if isJSLineTerminator(cr) {
						break
					}
					if cr == '\\' {
						if i+1 < n {
							nr, nsz := utf8.DecodeRuneInString(source[i+1:])
							if !isJSLineTerminator(nr) {
								i += 1 + nsz
								continue
							}
						}
						i++
						continue
					}
					if cr == '[' {
						inClass = true
						i++
						continue
					}
					if cr == ']' {
						inClass = false
						i++
						continue
					}
					if cr == '/' && !inClass {
						i++
						for i < n && isASCIIAlpha(source[i]) {
							i++
						}
						break
					}
					i += csz
				}
				exprAllowed = false
				prevDot = false
				prevText = "regex"
				prevColonExpr = false
				prevControlKind = parenNormal
				continue
			}
			i++
			if i < n && source[i] == '=' {
				i++
			}
			exprAllowed = true
			prevDot = false
			prevText = "/"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Numeric literal (including leading dot like .5)
		if isASCIIDigit(ch) || (ch == '.' && i+1 < n && isASCIIDigit(source[i+1])) {
			i = scanJSNumber(source, i)
			exprAllowed = false
			prevDot = false
			prevText = "num"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Identifier or keyword (including \uXXXX and \u{XXXXX} escapes)
		if isJSIdentStartRune(r) || (ch == '\\' && i+1 < n && source[i+1] == 'u') {
			ident, nextIdx := scanJSIdentifier(source, i)
			if nextIdx == i {
				i += size
				exprAllowed = true
				prevDot = false
				prevText = string(r)
				prevColonExpr = false
				prevControlKind = parenNormal
				continue
			}
			i = nextIdx
			if ident == "async" || ident == "await" || ident == "import" {
				isObjectKey := (prevText == "{" || prevText == ",") && peekNextSignificantByte(source, i) == ':'
				if !prevDot && !isObjectKey {
					return ident
				}
			}
			if prevDot {
				exprAllowed = false
				prevControlKind = parenNormal
			} else {
				if ident == "function" || ident == "class" {
					pendingFuncClassExpr = isExprBraceStart()
				}
				if ident == "of" {
					exprAllowed = len(parenStack) > 0 && parenStack[len(parenStack)-1] == parenFor
				} else {
					exprAllowed = isJSExprPrefixKeyword(ident)
				}
				switch ident {
				case "for":
					prevControlKind = parenFor
				case "if", "while", "with":
					prevControlKind = parenControl
				default:
					prevControlKind = parenNormal
				}
			}
			prevDot = false
			prevColonExpr = false
			prevText = ident
			continue
		}
		// Spread operator (...) vs member access (.)
		if ch == '.' {
			if i+2 < n && source[i+1] == '.' && source[i+2] == '.' {
				i += 3
				exprAllowed = true
				prevDot = false
				prevText = "..."
				prevColonExpr = false
				prevControlKind = parenNormal
				continue
			}
			i++
			exprAllowed = true
			prevDot = true
			prevText = "."
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Optional chaining (?.) vs ternary (?)
		if ch == '?' {
			if i+1 < n && source[i+1] == '.' && (i+2 >= n || !isASCIIDigit(source[i+2])) {
				i += 2
				exprAllowed = true
				prevDot = true
				prevText = "?."
				prevColonExpr = false
				prevControlKind = parenNormal
				continue
			}
			if i+1 < n && source[i+1] == '?' {
				i += 2
				if i < n && source[i] == '=' {
					i++
				}
				exprAllowed = true
				prevDot = false
				prevText = "??"
				prevColonExpr = false
				prevControlKind = parenNormal
				continue
			}
			i++
			ternaryDepth++
			exprAllowed = true
			prevDot = false
			prevText = "?"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Colon (distinguish object/ternary value from switch/label colon)
		if ch == ':' {
			inObj := len(braceExprStack) > 0 && braceExprStack[len(braceExprStack)-1]
			isExprColon := inObj
			if ternaryDepth > 0 {
				ternaryDepth--
				isExprColon = true
			}
			i++
			exprAllowed = true
			prevDot = false
			prevText = ":"
			prevColonExpr = isExprColon
			prevControlKind = parenNormal
			continue
		}
		// Braces (tracking expression-vs-block and template expression nesting)
		if ch == '{' {
			isExpr := isExprBraceStart()
			pendingFuncClassExpr = false
			braceExprStack = append(braceExprStack, isExpr)
			if len(templateBraceStack) > 0 {
				templateBraceStack[len(templateBraceStack)-1]++
			}
			i++
			exprAllowed = true
			prevDot = false
			prevText = "{"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		if ch == '}' {
			if len(templateBraceStack) > 0 {
				top := len(templateBraceStack) - 1
				if templateBraceStack[top] == 0 {
					templateBraceStack = templateBraceStack[:top]
					i++
					scanTemplate()
					continue
				}
				templateBraceStack[top]--
			}
			isExpr := false
			if len(braceExprStack) > 0 {
				isExpr = braceExprStack[len(braceExprStack)-1]
				braceExprStack = braceExprStack[:len(braceExprStack)-1]
			}
			i++
			exprAllowed = !isExpr
			prevDot = false
			prevText = "}"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Parentheses (tracking control-flow headers so if (x) /re/ is a regex)
		if ch == '(' {
			parenStack = append(parenStack, prevControlKind)
			i++
			exprAllowed = true
			prevDot = false
			prevText = "("
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		if ch == ')' {
			kind := parenNormal
			if len(parenStack) > 0 {
				kind = parenStack[len(parenStack)-1]
				parenStack = parenStack[:len(parenStack)-1]
			}
			i++
			exprAllowed = kind != parenNormal
			prevDot = false
			prevText = ")"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		if ch == ']' {
			i++
			exprAllowed = false
			prevDot = false
			prevText = "]"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		if (ch == '+' || ch == '-') && i+1 < n && source[i+1] == ch {
			i += 2
			exprAllowed = false
			prevDot = false
			prevText = source[i-2 : i]
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		// Arrow (=>)
		if ch == '=' && i+1 < n && source[i+1] == '>' {
			i += 2
			exprAllowed = true
			prevDot = false
			prevText = "=>"
			prevColonExpr = false
			prevControlKind = parenNormal
			continue
		}
		if ch == ';' {
			pendingFuncClassExpr = false
		}
		// Any other operator, punctuator, or non-identifier Unicode rune
		i += size
		exprAllowed = true
		prevDot = false
		prevText = string(r)
		prevColonExpr = false
		prevControlKind = parenNormal
	}
	return ""
}

func isJSLineTerminator(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029'
}

func isJSWhitespaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '\f' || r == '\v' ||
		r == '\u00A0' || r == '\uFEFF' || r == '\u2028' || r == '\u2029' ||
		unicode.Is(unicode.Zs, r) || unicode.IsSpace(r)
}

func isASCIIAlpha(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func isASCIIDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

func isJSIdentStartRune(r rune) bool {
	if r < utf8.RuneSelf {
		return isASCIIAlpha(byte(r)) || r == '_' || r == '$'
	}
	if isJSWhitespaceRune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.Is(unicode.Nl, r)
}

func isJSIdentPartRune(r rune) bool {
	if r < utf8.RuneSelf {
		return isASCIIAlpha(byte(r)) || isASCIIDigit(byte(r)) || r == '_' || r == '$'
	}
	if isJSWhitespaceRune(r) {
		return false
	}
	if r == '\u200C' || r == '\u200D' {
		return true
	}
	return unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) ||
		unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) ||
		unicode.Is(unicode.Nd, r) || unicode.Is(unicode.Pc, r)
}

func isJSExprPrefixKeyword(ident string) bool {
	switch ident {
	case "return", "throw", "case", "in", "instanceof", "typeof", "void",
		"delete", "new", "yield", "await", "else", "do", "default":
		return true
	default:
		return false
	}
}

func scanJSNumber(source string, i int) int {
	n := len(source)
	for i < n {
		c := source[i]
		if (c == 'e' || c == 'E') && i+1 < n && (source[i+1] == '+' || source[i+1] == '-') {
			i += 2
			continue
		}
		if isASCIIDigit(c) || isASCIIAlpha(c) || c == '.' || c == '_' {
			i++
			continue
		}
		break
	}
	return i
}

func parseJSUnicodeEscape(source string, i int) (rune, int, bool) {
	n := len(source)
	if i+1 >= n || source[i] != '\\' || source[i+1] != 'u' {
		return 0, i, false
	}
	if i+2 < n && source[i+2] == '{' {
		end := strings.IndexByte(source[i+3:], '}')
		if end <= 0 || end > 8 {
			return 0, i, false
		}
		cp, err := strconv.ParseUint(source[i+3:i+3+end], 16, 32)
		if err != nil || cp > unicode.MaxRune {
			return 0, i, false
		}
		return rune(cp), i + 3 + end + 1, true
	}
	if i+6 <= n {
		cp, err := strconv.ParseUint(source[i+2:i+6], 16, 32)
		if err != nil {
			return 0, i, false
		}
		return rune(cp), i + 6, true
	}
	return 0, i, false
}

func scanJSIdentifier(source string, i int) (string, int) {
	n := len(source)
	start := i
	var b strings.Builder
	hasEscape := false
	first := true
	for i < n {
		if source[i] == '\\' && i+1 < n && source[i+1] == 'u' {
			cp, nextIdx, ok := parseJSUnicodeEscape(source, i)
			if !ok {
				break
			}
			if first && !isJSIdentStartRune(cp) {
				break
			}
			if !first && !isJSIdentPartRune(cp) {
				break
			}
			if !hasEscape {
				hasEscape = true
				b.WriteString(source[start:i])
			}
			b.WriteRune(cp)
			i = nextIdx
			first = false
			continue
		}
		r, sz := utf8.DecodeRuneInString(source[i:])
		if first {
			if !isJSIdentStartRune(r) {
				break
			}
			first = false
		} else if !isJSIdentPartRune(r) {
			break
		}
		if hasEscape {
			b.WriteRune(r)
		}
		i += sz
	}
	if !hasEscape {
		return source[start:i], i
	}
	return b.String(), i
}

func peekNextSignificantByte(source string, i int) byte {
	n := len(source)
	for i < n {
		r, sz := utf8.DecodeRuneInString(source[i:])
		if isJSWhitespaceRune(r) {
			i += sz
			continue
		}
		ch := source[i]
		if ch == '/' && i+1 < n && source[i+1] == '/' {
			i += 2
			for i < n {
				lr, lsz := utf8.DecodeRuneInString(source[i:])
				if isJSLineTerminator(lr) {
					break
				}
				i += lsz
			}
			continue
		}
		if ch == '/' && i+1 < n && source[i+1] == '*' {
			i += 2
			for i+1 < n && !(source[i] == '*' && source[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				return 0
			}
			continue
		}
		return ch
	}
	return 0
}
