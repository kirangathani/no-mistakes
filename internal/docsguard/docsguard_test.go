package docsguard

import (
	"strings"
	"testing"
)

func modified(p, before, after string) Change {
	return Change{OldPath: p, Path: p, Before: []byte(before), After: []byte(after)}
}

const goBefore = `package x

// Add sums two numbers.
func Add(a, b int) int {
	return a + b // plain sum
}

func (s *Server) handle() error { return nil }

func use() int { return Add(1, 2) }
`

const tsBefore = `// helpers
export function formatName(user: User): string {
  const url = /https?:\/\/[^/]+/; // a regex, then a comment
  const tag = ` + "`a ${b} //c`" + `; // the // inside the template is not a comment
  return user.first + " " + user.last; /* trailing */
}
const total = (xs: number[]) => xs.reduce((a, b) => a + b, 0);
`

func TestCheck_AllowsCommentAndDocEdits(t *testing.T) {
	result := Check([]Change{
		modified("README.md", "# old\n", "# new\n"),
		{Path: "docs/new-page.md", After: []byte("new\n")},
		modified("x.go", goBefore, strings.ReplaceAll(goBefore, "// plain sum", "// returns the sum of a and b")),
		modified("a.ts", tsBefore, strings.Replace(tsBefore, "/* trailing */", "/* full name, first then last */", 1)),
	})
	if !result.OK() {
		t.Fatalf("comment and doc edits refused: %s", result.Error())
	}
	if len(result.Renames) != 0 {
		t.Fatalf("comment edits reported renames: %v", result.Renames)
	}
}

func TestCheck_RefusesAnyCodeChange(t *testing.T) {
	cases := map[string]Change{
		"go operator":          modified("x.go", goBefore, strings.Replace(goBefore, "a + b //", "a - b //", 1)),
		"go literal":           modified("x.go", goBefore, strings.Replace(goBefore, "Add(1, 2)", "Add(1, 3)", 1)),
		"ts string":            modified("a.ts", tsBefore, strings.Replace(tsBefore, `" "`, `"-"`, 1)),
		"ts regex body":        modified("a.ts", tsBefore, strings.Replace(tsBefore, `[^/]+`, `[^/]*`, 1)),
		"ts template":          modified("a.ts", tsBefore, strings.Replace(tsBefore, "${b}", "${c}", 1)),
		"code added":           {Path: "new.go", After: []byte("package x\n")},
		"code deleted":         {OldPath: "x.go", Before: []byte(goBefore)},
		"unverifiable file":    modified("script.py", "x = 1  # c\n", "x = 1  # d\n"),
		"non-test file moved":  {OldPath: "x.go", Path: "y.go", Before: []byte(goBefore), After: []byte(goBefore)},
		"variable renamed":     modified("a.ts", tsBefore, strings.ReplaceAll(tsBefore, "url", "pattern")),
		"partial func rename":  modified("x.go", goBefore, strings.Replace(goBefore, "func Add(", "func Sum(", 1)),
		"code hidden after //": modified("a.ts", tsBefore, strings.Replace(tsBefore, "+ b, 0)", "+ b, 1)", 1)),
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			if result := Check([]Change{change}); result.OK() {
				t.Fatalf("code change was allowed")
			}
		})
	}
}

func TestCheck_AllowsAConsistentFunctionRenameAcrossFiles(t *testing.T) {
	caller := "package y\n\nfunc call() int { return x.Add(3, 4) }\n"
	result := Check([]Change{
		modified("x.go", goBefore, strings.ReplaceAll(goBefore, "Add", "Sum")),
		modified("y.go", caller, strings.ReplaceAll(caller, "Add", "Sum")),
	})
	if !result.OK() {
		t.Fatalf("consistent function rename refused: %s", result.Error())
	}
	if result.Renames["Add"] != "Sum" || len(result.Renames) != 1 {
		t.Fatalf("renames = %v, want Add -> Sum", result.Renames)
	}
}

func TestCheck_AllowsATSFunctionRenameAndATestFileMove(t *testing.T) {
	test := "import { formatName } from './a';\ntest('formats', () => expect(formatName(u)).toBe('a b'));\n"
	result := Check([]Change{
		modified("a.ts", tsBefore, strings.ReplaceAll(tsBefore, "formatName", "fullName")),
		{OldPath: "a.test.ts", Path: "name.test.ts", Before: []byte(test), After: []byte(strings.ReplaceAll(test, "formatName", "fullName"))},
	})
	if !result.OK() {
		t.Fatalf("function rename with test move refused: %s", result.Error())
	}
	if result.Renames["formatName"] != "fullName" {
		t.Fatalf("renames = %v", result.Renames)
	}
}

func TestCheck_RefusesARenameThatCollapsesTwoNames(t *testing.T) {
	src := "package x\n\nfunc A() {}\nfunc B() {}\nfunc use() { A(); B() }\n"
	after := strings.ReplaceAll(strings.ReplaceAll(src, "A", "C"), "B", "C")
	if result := Check([]Change{modified("x.go", src, after)}); result.OK() {
		t.Fatal("two functions renamed to one name were allowed")
	}
}

func TestTokenizeJS_FailsClosedOnUnterminatedInput(t *testing.T) {
	for _, src := range []string{"const a = 'x;\n", "/* open", "const t = `a ${b", "x = /abc\n"} {
		if _, err := tokenizeJS([]byte(src)); err == nil {
			t.Fatalf("tokenized %q", src)
		}
	}
}

// A comment the toolchain reads as an instruction, a line break that changes
// JavaScript's semicolon insertion, a cgo preamble, and a functional .txt file
// are code, not documentation.
func TestCheck_RefusesCommentsThatAreCode(t *testing.T) {
	goBuild := "//go:build linux\n\npackage x\n"
	cgo := "package x\n\n// #include <stdio.h>\nimport \"C\"\n"
	ts := "function f() {\n  return x;\n}\n"
	cases := map[string]Change{
		"go:build edited":     modified("x.go", goBuild, strings.Replace(goBuild, "linux", "darwin", 1)),
		"cgo preamble edited": modified("c.go", cgo, strings.Replace(cgo, "stdio.h", "stdlib.h", 1)),
		"ts-ignore added":     modified("a.ts", ts, strings.Replace(ts, "  return x;", "  // @ts-ignore\n  return x;", 1)),
		"eslint disable":      modified("a.ts", ts, "/* eslint-disable */\n"+ts),
		"ASI changed":         modified("a.ts", ts, strings.Replace(ts, "return x;", "return\n  x;", 1)),
		"requirements.txt":    modified("requirements.txt", "flask==2\n", "flask==3\n"),
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			if result := Check([]Change{change}); result.OK() {
				t.Fatal("a code-bearing edit passed as documentation")
			}
		})
	}
	// An ordinary comment next to a directive is still free to change.
	plain := "//go:build linux\n\n// Package x does a thing.\npackage x\n"
	if result := Check([]Change{modified("x.go", plain, strings.Replace(plain, "does a thing", "does another thing", 1))}); !result.OK() {
		t.Fatalf("an ordinary comment beside a directive was refused: %s", result.Error())
	}
}
