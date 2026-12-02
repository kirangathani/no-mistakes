package docsguard

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// jsKeywords never count as identifiers: a rename may not change them.
var jsKeywords = map[string]bool{
	"break": true, "case": true, "catch": true, "class": true, "const": true, "continue": true,
	"debugger": true, "default": true, "delete": true, "do": true, "else": true, "export": true,
	"extends": true, "finally": true, "for": true, "function": true, "if": true, "import": true,
	"in": true, "instanceof": true, "new": true, "return": true, "super": true, "switch": true,
	"this": true, "throw": true, "try": true, "typeof": true, "var": true, "void": true,
	"while": true, "with": true, "yield": true, "let": true, "static": true, "enum": true,
	"await": true, "async": true, "of": true, "null": true, "true": true, "false": true,
	"interface": true, "type": true, "implements": true, "public": true, "private": true,
	"protected": true, "readonly": true, "abstract": true, "declare": true, "namespace": true,
	"as": true, "from": true, "get": true, "set": true, "keyof": true, "satisfies": true,
}

// regexAfterKeyword lists keywords after which a slash starts a regex.
var regexAfterKeyword = map[string]bool{
	"return": true, "typeof": true, "case": true, "do": true, "else": true, "in": true,
	"instanceof": true, "new": true, "delete": true, "void": true, "throw": true,
	"yield": true, "await": true, "of": true,
}

// tokenizeJS returns JavaScript/TypeScript's comment-free token stream. It
// reads strings, template literals (with nested substitutions), and regex
// literals as single tokens so a comment marker inside them is never taken
// for a comment, and it fails rather than guess on unterminated input.
func tokenizeJS(src []byte) ([]token, error) {
	t := jsTokenizer{src: src}
	if err := t.run(); err != nil {
		return nil, err
	}
	return t.out, nil
}

type jsTokenizer struct {
	src []byte
	i   int
	out []token
	// nl is set when a line break (or a comment spanning lines) has been seen
	// since the last token; the next token carries it.
	nl bool
	// braces tracks open braces; true marks a template substitution's brace,
	// whose close resumes the template literal.
	braces []bool
}

func (t *jsTokenizer) errorf(format string, args ...any) error {
	return fmt.Errorf("cannot tokenize JavaScript at byte %d: %s", t.i, fmt.Sprintf(format, args...))
}

func (t *jsTokenizer) emit(text string, ident bool) {
	t.out = append(t.out, token{text: text, ident: ident, nl: t.nl})
	t.nl = false
}

// jsDirectiveMarkers mark comments that tools read as instructions; such a
// comment is kept as a token, so editing it is a code change.
var jsDirectiveMarkers = []string{
	"@ts-", "eslint", "prettier-ignore", "istanbul ", "c8 ", "#__PURE__", "@__PURE__",
	"@vite-ignore", "biome-ignore", "@jsx", "@flow", "jshint", "global ", "globals ",
	"webpack", "# sourceMappingURL", "@ sourceMappingURL", "<reference", "@refresh", "@license", "@preserve",
}

// directive keeps a comment as a token when it is a tool directive.
func (t *jsTokenizer) directive(comment string) {
	body := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(comment), "/*"))
	for _, marker := range jsDirectiveMarkers {
		if strings.HasPrefix(body, marker) || strings.Contains(body, " "+marker) {
			t.emit("comment:"+strings.TrimSpace(comment), false)
			return
		}
	}
}

// regexAllowed applies the standard heuristic: a slash starts a regex unless
// the previous token ends an expression.
func (t *jsTokenizer) regexAllowed() bool {
	i := len(t.out) - 1
	for i >= 0 && strings.HasPrefix(t.out[i].text, "comment:") {
		i--
	}
	if i < 0 {
		return true
	}
	prev := t.out[i].text
	switch prev {
	case ")", "]", "}":
		return false
	}
	r, _ := utf8.DecodeRuneInString(prev)
	if isJSIdentStart(r) || unicode.IsDigit(r) || r == '"' || r == '\'' || r == '`' {
		return regexAfterKeyword[prev]
	}
	return true
}

func (t *jsTokenizer) run() error {
	for t.i < len(t.src) {
		c := t.src[t.i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			if c == '\n' || c == '\r' {
				t.nl = true
			}
			t.i++
		case c == '/' && t.i+1 < len(t.src) && t.src[t.i+1] == '/':
			start := t.i
			for t.i < len(t.src) && t.src[t.i] != '\n' {
				t.i++
			}
			t.directive(string(t.src[start:t.i]))
		case c == '/' && t.i+1 < len(t.src) && t.src[t.i+1] == '*':
			end := indexFrom(t.src, t.i+2, "*/")
			if end < 0 {
				return t.errorf("unterminated block comment")
			}
			comment := string(t.src[t.i : end+2])
			if strings.ContainsAny(comment, "\n\r") {
				t.nl = true
			}
			t.i = end + 2
			t.directive(comment)
		case c == '"' || c == '\'':
			if err := t.quoted(c); err != nil {
				return err
			}
		case c == '`':
			t.i++
			if err := t.template("`"); err != nil {
				return err
			}
		case c == '/' && t.regexAllowed():
			if err := t.regex(); err != nil {
				return err
			}
		case c == '{':
			t.braces = append(t.braces, false)
			t.emit("{", false)
			t.i++
		case c == '}':
			if n := len(t.braces); n > 0 && t.braces[n-1] {
				t.braces = t.braces[:n-1]
				t.i++
				if err := t.template("}"); err != nil {
					return err
				}
				continue
			}
			if n := len(t.braces); n > 0 {
				t.braces = t.braces[:n-1]
			}
			t.emit("}", false)
			t.i++
		default:
			r, size := utf8.DecodeRune(t.src[t.i:])
			switch {
			case isJSIdentStart(r):
				start := t.i
				t.i += size
				for t.i < len(t.src) {
					r, size = utf8.DecodeRune(t.src[t.i:])
					if !isJSIdentPart(r) {
						break
					}
					t.i += size
				}
				word := string(t.src[start:t.i])
				t.emit(word, !jsKeywords[word])
			case unicode.IsDigit(r) || (r == '.' && t.i+1 < len(t.src) && t.src[t.i+1] >= '0' && t.src[t.i+1] <= '9'):
				start := t.i
				for t.i < len(t.src) && (isJSIdentPart(rune(t.src[t.i])) || t.src[t.i] == '.') {
					t.i++
				}
				t.emit(string(t.src[start:t.i]), false)
			default:
				t.emit(string(t.src[t.i:t.i+size]), false)
				t.i += size
			}
		}
	}
	for _, template := range t.braces {
		if template {
			return t.errorf("unterminated template substitution")
		}
	}
	return nil
}

func (t *jsTokenizer) quoted(q byte) error {
	start := t.i
	t.i++
	for t.i < len(t.src) {
		switch t.src[t.i] {
		case '\\':
			t.i += 2
			continue
		case q:
			t.i++
			t.emit(string(t.src[start:t.i]), false)
			return nil
		case '\n':
			return t.errorf("unterminated string")
		}
		t.i++
	}
	return t.errorf("unterminated string")
}

// template consumes a template literal chunk up to its closing backtick or the
// next substitution. prefix records which delimiter opened the chunk so the
// emitted text keeps chunk boundaries.
func (t *jsTokenizer) template(prefix string) error {
	start := t.i
	for t.i < len(t.src) {
		switch t.src[t.i] {
		case '\\':
			t.i += 2
			continue
		case '`':
			t.emit(prefix+string(t.src[start:t.i])+"`", false)
			t.i++
			return nil
		case '$':
			if t.i+1 < len(t.src) && t.src[t.i+1] == '{' {
				t.emit(prefix+string(t.src[start:t.i])+"${", false)
				t.i += 2
				t.braces = append(t.braces, true)
				return nil
			}
		}
		t.i++
	}
	return t.errorf("unterminated template literal")
}

func (t *jsTokenizer) regex() error {
	start := t.i
	t.i++
	inClass := false
	for t.i < len(t.src) {
		switch t.src[t.i] {
		case '\\':
			t.i += 2
			continue
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '\n':
			return t.errorf("unterminated regular expression")
		case '/':
			if !inClass {
				t.i++
				for t.i < len(t.src) && isJSIdentPart(rune(t.src[t.i])) {
					t.i++
				}
				t.emit(string(t.src[start:t.i]), false)
				return nil
			}
		}
		t.i++
	}
	return t.errorf("unterminated regular expression")
}

func indexFrom(src []byte, from int, needle string) int {
	for i := from; i+len(needle) <= len(src); i++ {
		if string(src[i:i+len(needle)]) == needle {
			return i
		}
	}
	return -1
}

func isJSIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isJSIdentPart(r rune) bool {
	return isJSIdentStart(r) || unicode.IsDigit(r)
}

// jsFunctionDeclarations names the functions src declares: `function name`,
// `const|let|var name = ` followed by a function or arrow form, and class or
// object methods `name(` at the start of a member.
func jsFunctionDeclarations(src []byte) []string {
	toks, err := tokenizeJS(src)
	if err != nil {
		return nil
	}
	var names []string
	text := func(i int) string {
		if i < 0 || i >= len(toks) {
			return ""
		}
		return toks[i].text
	}
	for i, tok := range toks {
		if !tok.ident {
			continue
		}
		switch {
		case text(i-1) == "function":
			names = append(names, tok.text)
		case (text(i-1) == "const" || text(i-1) == "let" || text(i-1) == "var") && text(i+1) == "=":
			switch next := text(i + 2); {
			case next == "function", next == "async", next == "(":
				names = append(names, tok.text)
			case i+3 < len(toks) && toks[i+2].ident && text(i+3) == "=":
				// const name = param => ...: "=" then ">" as separate tokens.
				if text(i+4) == ">" {
					names = append(names, tok.text)
				}
			}
		case text(i+1) == "(":
			switch prev := text(i - 1); prev {
			case "{", "}", ";", "static", "async", "public", "private", "protected", "get", "set", "override":
				names = append(names, tok.text)
			}
		}
	}
	return names
}
