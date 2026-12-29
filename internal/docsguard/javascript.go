package docsguard

import (
	"bytes"
	"fmt"
	"path"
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
// for a comment, and it fails rather than guess on unterminated input. With
// jsx set it also reads JSX elements: tag names, attributes, and text are
// tokens (so "//" or "/*" in JSX text is text, not a comment), and each
// {expression} is tokenized as JavaScript.
func tokenizeJS(src []byte, jsx bool) ([]token, error) {
	t := jsTokenizer{src: src, jsx: jsx}
	if bytes.HasPrefix(src, []byte("#!")) {
		// A hashbang, valid only at byte 0, tells the system how to run the
		// file: the whole line is a token, so changing it is a code change.
		for t.i < len(src) && src[t.i] != '\n' {
			t.i++
		}
		t.emit(string(src[:t.i]), false)
	}
	if err := t.code(false); err != nil {
		return nil, err
	}
	for _, kind := range t.braces {
		if kind == braceTemplate {
			return nil, t.errorf("unterminated template substitution")
		}
	}
	return t.out, nil
}

// jsxFile reports whether p may hold JSX. Plain TypeScript (.ts, .mts, .cts)
// may not: there "<T>x" is a type assertion.
func jsxFile(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".ts", ".mts", ".cts":
		return false
	}
	return true
}

// Brace kinds on jsTokenizer.braces.
const (
	braceBlock    = iota // an ordinary { ... }
	braceTemplate        // a template substitution ${ ... }; its close resumes the template
	braceJSX             // a JSX {expression}; its close returns to the JSX
)

type jsTokenizer struct {
	src []byte
	i   int
	out []token
	// nl is set when a line break (or a comment spanning lines) has been seen
	// since the last token; the next token carries it.
	nl bool
	// braces tracks open braces by kind (braceBlock, braceTemplate, braceJSX).
	braces []int
	jsx    bool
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
	case ")", "]", "}", "++", "--":
		// A "++" or "--" before a slash or "<" is postfix: prefix use there
		// would be a syntax error.
		return false
	case ".":
		// "?.<T>(" is an optional call's type arguments.
		if i > 0 && t.out[i-1].text == "?" {
			return false
		}
	}
	r, _ := utf8.DecodeRuneInString(prev)
	if isJSIdentStart(r) || unicode.IsDigit(r) || r == '"' || r == '\'' || r == '`' {
		return regexAfterKeyword[prev]
	}
	return true
}

// code tokenizes JavaScript until the end of input or, when inJSX, until the
// brace closing the JSX {expression} it was called for.
func (t *jsTokenizer) code(inJSX bool) error {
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
		case c == '<' && t.i+1 < len(t.src) && t.src[t.i+1] == '<':
			// "<<" is one token, so its second "<" is not read as a JSX tag.
			t.emit("<<", false)
			t.i += 2
		case c == '<' && t.jsx && t.regexAllowed() && t.jsxStarts():
			if err := t.element(); err != nil {
				return err
			}
		case c == '{':
			t.braces = append(t.braces, braceBlock)
			t.emit("{", false)
			t.i++
		case c == '}':
			kind := braceBlock
			if n := len(t.braces); n > 0 {
				kind = t.braces[n-1]
				t.braces = t.braces[:n-1]
			}
			if kind == braceTemplate {
				t.i++
				if err := t.template("}"); err != nil {
					return err
				}
				continue
			}
			t.emit("}", false)
			t.i++
			if kind == braceJSX {
				return nil
			}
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
			case (c == '+' || c == '-') && t.i+1 < len(t.src) && t.src[t.i+1] == c:
				// "++" and "--" are one token, so regexAllowed can tell a
				// postfix "x++ < y" from "x + +y".
				t.emit(string(t.src[t.i:t.i+2]), false)
				t.i += 2
			default:
				t.emit(string(t.src[t.i:t.i+size]), false)
				t.i += size
			}
		}
	}
	if inJSX {
		return t.errorf("unterminated JSX expression")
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
				t.braces = append(t.braces, braceTemplate)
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
func jsFunctionDeclarations(src []byte, jsx bool) []string {
	toks, err := tokenizeJS(src, jsx)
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

// jsxStarts reports whether the "<" at t.i, in a position where an
// expression may start, opens a JSX element rather than a TSX generic arrow
// function's type parameters (<T,> or <T extends U>).
func (t *jsTokenizer) jsxStarts() bool {
	j := skipSpaces(t.src, t.i+1)
	if j < len(t.src) && t.src[j] == '>' {
		return true
	}
	word, j := readWord(t.src, j)
	if word == "" {
		return false
	}
	j = skipSpaces(t.src, j)
	if j < len(t.src) && t.src[j] == ',' {
		return false
	}
	if next, k := readWord(t.src, j); next == "extends" {
		k = skipSpaces(t.src, k)
		return k < len(t.src) && t.src[k] == '='
	}
	return true
}

func skipSpaces(src []byte, j int) int {
	for j < len(src) && strings.IndexByte(" \t\n\r\f\v", src[j]) >= 0 {
		j++
	}
	return j
}

func readWord(src []byte, j int) (string, int) {
	start := j
	for j < len(src) {
		r, size := utf8.DecodeRune(src[j:])
		if !isJSIdentPart(r) {
			break
		}
		j += size
	}
	return string(src[start:j]), j
}

// jsxSpace skips whitespace and comments inside a JSX tag. Line breaks there
// have no meaning, so they do not mark the next token.
func (t *jsTokenizer) jsxSpace() error {
	for t.i < len(t.src) {
		switch c := t.src[t.i]; {
		case strings.IndexByte(" \t\n\r\f\v", c) >= 0:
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
			start := t.i
			t.i = end + 2
			t.directive(string(t.src[start:t.i]))
		default:
			return nil
		}
	}
	return nil
}

// jsxName reads a JSX tag or attribute name (a, my-el, svg:rect, Foo.Bar),
// or "" when none starts at t.i. plain is set for a bare identifier, which a
// function rename may change like any other use of the name.
func (t *jsTokenizer) jsxName() (name string, plain bool) {
	start := t.i
	plain = true
	for t.i < len(t.src) {
		r, size := utf8.DecodeRune(t.src[t.i:])
		if r == '-' || r == ':' || r == '.' {
			plain = false
		} else if !isJSIdentPart(r) || (t.i == start && !isJSIdentStart(r)) {
			break
		}
		t.i += size
	}
	name = string(t.src[start:t.i])
	return name, plain && name != "" && !jsKeywords[name]
}

// element reads a JSX element or fragment starting at the "<" at t.i.
func (t *jsTokenizer) element() error {
	t.emit("<", false)
	t.i++
	if err := t.jsxSpace(); err != nil {
		return err
	}
	name, plain := t.jsxName()
	if name != "" {
		t.emit(name, plain)
		if err := t.jsxSpace(); err != nil {
			return err
		}
		if t.i < len(t.src) && t.src[t.i] == '<' {
			if err := t.typeArguments(); err != nil {
				return err
			}
		}
	}
	for {
		if err := t.jsxSpace(); err != nil {
			return err
		}
		if t.i >= len(t.src) {
			return t.errorf("unterminated JSX tag")
		}
		c := t.src[t.i]
		r, _ := utf8.DecodeRune(t.src[t.i:])
		switch {
		case c == '/' && t.i+1 < len(t.src) && t.src[t.i+1] == '>' && name != "":
			t.emit("/>", false)
			t.i += 2
			return nil
		case c == '>':
			t.emit(">", false)
			t.i++
			return t.children(name)
		case c == '{' && name != "":
			if err := t.jsxExpression(); err != nil {
				return err
			}
		case isJSIdentStart(r) && name != "":
			attr, _ := t.jsxName()
			t.emit(attr, false)
			if err := t.jsxSpace(); err != nil {
				return err
			}
			if t.i < len(t.src) && t.src[t.i] == '=' {
				t.emit("=", false)
				t.i++
				if err := t.jsxSpace(); err != nil {
					return err
				}
				if err := t.attributeValue(); err != nil {
					return err
				}
			}
		default:
			return t.errorf("unexpected %q in JSX tag", string(r))
		}
	}
}

// typeArguments reads a JSX element's type arguments (<Table<Row> ...>), from
// the "<" at t.i to its matching ">", as tokens. It accepts only what type
// arguments hold - names, strings, and type punctuation - and fails on
// anything else.
func (t *jsTokenizer) typeArguments() error {
	depth := 0
	for {
		if err := t.jsxSpace(); err != nil {
			return err
		}
		if t.i >= len(t.src) {
			return t.errorf("unterminated JSX type arguments")
		}
		c := t.src[t.i]
		r, size := utf8.DecodeRune(t.src[t.i:])
		switch {
		case c == '"' || c == '\'':
			if err := t.quoted(c); err != nil {
				return err
			}
			continue
		case isJSIdentStart(r) || unicode.IsDigit(r):
			word, j := readWord(t.src, t.i)
			t.emit(word, !jsKeywords[word])
			t.i = j
			continue
		case c == '=' && t.i+1 < len(t.src) && t.src[t.i+1] == '>':
			t.emit("=>", false)
			t.i += 2
			continue
		case c == '<':
			depth++
		case c == '>':
			depth--
		case strings.IndexByte("[](){},.:;|&?", c) < 0:
			return t.errorf("unexpected %q in JSX type arguments", string(r))
		}
		t.emit(string(t.src[t.i:t.i+size]), false)
		t.i += size
		if depth == 0 {
			return nil
		}
	}
}

func (t *jsTokenizer) attributeValue() error {
	if t.i >= len(t.src) {
		return t.errorf("missing JSX attribute value")
	}
	switch q := t.src[t.i]; q {
	case '"', '\'':
		// JSX attribute strings have no escapes and may span lines.
		end := bytes.IndexByte(t.src[t.i+1:], q)
		if end < 0 {
			return t.errorf("unterminated JSX attribute string")
		}
		t.emit(string(t.src[t.i:t.i+end+2]), false)
		t.i += end + 2
		return nil
	case '{':
		return t.jsxExpression()
	case '<':
		return t.element()
	}
	return t.errorf("unexpected %q as a JSX attribute value", string(t.src[t.i]))
}

// jsxExpression reads a JSX {expression} (or {...spread}, or a {/* comment */}
// container) as JavaScript.
func (t *jsTokenizer) jsxExpression() error {
	t.braces = append(t.braces, braceJSX)
	t.emit("{", false)
	t.i++
	return t.code(true)
}

// children reads an element's children up to and including its closing tag,
// which must name the same element.
func (t *jsTokenizer) children(name string) error {
	for t.i < len(t.src) {
		switch t.src[t.i] {
		case '{':
			if err := t.jsxExpression(); err != nil {
				return err
			}
		case '<':
			j := skipSpaces(t.src, t.i+1)
			if j >= len(t.src) || t.src[j] != '/' {
				if err := t.element(); err != nil {
					return err
				}
				continue
			}
			t.emit("</", false)
			t.i = j + 1
			if err := t.jsxSpace(); err != nil {
				return err
			}
			closing, plain := t.jsxName()
			if closing != name {
				return t.errorf("closing tag </%s> does not match <%s>", closing, name)
			}
			if closing != "" {
				t.emit(closing, plain)
			}
			if err := t.jsxSpace(); err != nil {
				return err
			}
			if t.i >= len(t.src) || t.src[t.i] != '>' {
				return t.errorf("unterminated JSX closing tag")
			}
			t.emit(">", false)
			t.i++
			return nil
		default:
			start := t.i
			for t.i < len(t.src) && t.src[t.i] != '{' && t.src[t.i] != '<' {
				t.i++
			}
			text := string(t.src[start:t.i])
			// JSX drops whitespace-only text that spans lines.
			if strings.TrimSpace(text) != "" || !strings.ContainsAny(text, "\n\r") {
				t.emit("jsxtext:"+text, false)
			}
		}
	}
	return t.errorf("unterminated JSX element <%s>", name)
}
