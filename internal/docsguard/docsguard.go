// Package docsguard decides, mechanically, whether a set of file edits stays
// inside what the Document step may touch: documentation files, code comments,
// function names, and test-file names. Anything else is refused, and anything
// it cannot verify is refused too (fail closed).
//
// A code file passes when its comment-free token stream is unchanged (a comment
// edit), or when the only differences are identifiers renamed consistently
// across every edited file, each renamed identifier being declared as a function
// in the edited files (a function rename). A file move passes only for a test
// file whose content passes the same check. Go is tokenized with go/scanner;
// JavaScript and TypeScript with this package's tokenizer.
package docsguard

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Change is one file's edit. OldPath is "" for an added file and Path is ""
// for a deleted one; both are set (and may differ) for a modified or moved
// file. Before and After are the full contents.
type Change struct {
	OldPath, Path string
	Before, After []byte
}

// Refusal names a file the Document step may not have changed this way.
type Refusal struct {
	Path   string
	Reason string
}

// Result is the verdict over a change set.
type Result struct {
	// Renames maps each renamed function identifier to its new name. A
	// non-empty map means the caller must run the repository's checks.
	Renames map[string]string
	// Refused lists every edit outside the Document step's remit.
	Refused []Refusal
	// CodeFiles are the code files whose comments or names changed.
	CodeFiles []string
}

// OK reports whether every edit is allowed.
func (r Result) OK() bool { return len(r.Refused) == 0 }

// Error renders the refusals as one message.
func (r Result) Error() string {
	parts := make([]string, 0, len(r.Refused))
	for _, refusal := range r.Refused {
		parts = append(parts, refusal.Path+": "+refusal.Reason)
	}
	return "docs edits may not change code: " + strings.Join(parts, "; ")
}

var docExtensions = map[string]bool{
	".md": true, ".mdx": true, ".markdown": true, ".rst": true, ".adoc": true,
}

// IsDocFile reports whether a path is a documentation file the Document step
// may add, edit, or delete freely.
func IsDocFile(p string) bool {
	return docExtensions[strings.ToLower(path.Ext(p))]
}

type language int

const (
	langUnknown language = iota
	langGo
	langJS
)

func languageOf(p string) language {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return langGo
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		return langJS
	}
	return langUnknown
}

// isTestFile reports whether a path is a test file by its language's
// convention.
func isTestFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch languageOf(p) {
	case langGo:
		return strings.HasSuffix(base, "_test.go")
	case langJS:
		for _, marker := range []string{".test.", ".spec."} {
			if strings.Contains(base, marker) {
				return true
			}
		}
		return strings.Contains("/"+p, "/__tests__/")
	}
	return false
}

// token is one lexical token. ident is true for identifiers (never keywords),
// which are the only tokens a rename may change. nl records a line break
// before the token where line breaks change meaning (JavaScript's automatic
// semicolon insertion). Ordinary comments are not tokens; directive comments
// (//go:build, @ts-ignore, eslint-disable, ...) are, so editing one is a code
// change.
type token struct {
	text  string
	ident bool
	nl    bool
}

func tokenize(p string, src []byte) ([]token, error) {
	switch languageOf(p) {
	case langGo:
		return tokenizeGo(src)
	case langJS:
		return tokenizeJS(src, jsxFile(p))
	}
	return nil, fmt.Errorf("no comment-aware check for this file type")
}

type pending struct {
	path          string
	before, after []token
}

// Check classifies every change. It never reads the filesystem.
func Check(changes []Change) Result {
	var result Result
	var pairs []pending
	refuse := func(p, reason string) {
		result.Refused = append(result.Refused, Refusal{Path: p, Reason: reason})
	}
	for _, c := range changes {
		display := c.Path
		if display == "" {
			display = c.OldPath
		}
		switch {
		case c.OldPath != "" && c.Path != "" && c.OldPath == c.Path:
			if IsDocFile(c.Path) {
				continue
			}
		case c.OldPath != "" && c.Path != "":
			if IsDocFile(c.OldPath) && IsDocFile(c.Path) {
				continue
			}
			if !isTestFile(c.OldPath) || !isTestFile(c.Path) || languageOf(c.OldPath) != languageOf(c.Path) {
				refuse(display, "only a test file may be moved or renamed")
				continue
			}
		case c.OldPath == "":
			if IsDocFile(c.Path) {
				continue
			}
			refuse(display, "only documentation files may be added")
			continue
		default:
			if IsDocFile(c.OldPath) {
				continue
			}
			refuse(display, "only documentation files may be deleted")
			continue
		}
		before, err := tokenize(c.OldPath, c.Before)
		if err != nil {
			refuse(display, err.Error())
			continue
		}
		after, err := tokenize(c.Path, c.After)
		if err != nil {
			refuse(display, err.Error())
			continue
		}
		pairs = append(pairs, pending{path: display, before: before, after: after})
	}

	declared := map[string]bool{}
	for _, c := range changes {
		if c.OldPath == "" || IsDocFile(c.OldPath) {
			continue
		}
		for _, name := range functionDeclarations(c.OldPath, c.Before) {
			declared[name] = true
		}
	}

	forward := map[string]string{}
	backward := map[string]string{}
	kept := map[string]bool{}
	for _, p := range pairs {
		if len(p.before) != len(p.after) {
			refuse(p.path, "changes code, not only comments or names")
			continue
		}
		ok := true
		for i := range p.before {
			b, a := p.before[i], p.after[i]
			if b == a {
				if b.ident {
					kept[b.text] = true
				}
				continue
			}
			if !b.ident || !a.ident || b.nl != a.nl {
				ok = false
				break
			}
			if prev, seen := forward[b.text]; seen && prev != a.text {
				ok = false
				break
			}
			if prev, seen := backward[a.text]; seen && prev != b.text {
				ok = false
				break
			}
			forward[b.text], backward[a.text] = a.text, b.text
		}
		if !ok {
			refuse(p.path, "changes code, not only comments or names")
			continue
		}
		result.CodeFiles = append(result.CodeFiles, p.path)
	}
	for old, renamed := range forward {
		switch {
		case !declared[old]:
			refuse(old, fmt.Sprintf("renames %s to %s, which is not a function declared in the edited files", old, renamed))
		case kept[old]:
			refuse(old, fmt.Sprintf("renames %s to %s in some places but not others", old, renamed))
		}
	}
	if len(forward) > 0 && result.OK() {
		result.Renames = forward
	}
	sort.Strings(result.CodeFiles)
	sort.Slice(result.Refused, func(i, j int) bool { return result.Refused[i].Path < result.Refused[j].Path })
	return result
}

func functionDeclarations(p string, src []byte) []string {
	switch languageOf(p) {
	case langGo:
		return goFunctionDeclarations(src)
	case langJS:
		return jsFunctionDeclarations(src, jsxFile(p))
	}
	return nil
}
