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
		if _, err := tokenizeJS([]byte(src), false); err == nil {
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

const tsxBefore = `// Page renders the dashboard.
import { useState } from "react";

const pick = <T,>(xs: T[]): T => xs[0];
const first = <T extends object>(x: T) => x;
const slug = /^[a-z]+\/[a-z]+$/i; // an ordinary regex

export function Page({ items }: { items: Item[] }) {
  const [n, setN] = useState<number>(0);
  const ok = n < items.length && items.length > 0;
  const el = document.body?.closest?.<HTMLElement>("li");
  let i = 0;
  if (i++ < n) i--;
  return (
    <div className="mb-8 flex" data-x='a/b'>
      {/* a comment inside JSX */}
      <h1 className="page-title">
        {n > 0 ? ` + "`Welcome, ${n}`" + ` : "Dashboard"}
      </h1>
      <p>Don't divide by zero: 1/2 // not a comment /* nor this */</p>
      <>
        <Item.Row {...items[0]} onClick={() => setN(n + 1)} />
        <br/>
        <Table<Row> rows={items} />
        {items.map((it) => (
          <span key={it.id}>{it.name}</span>
        ))}
      </>
    </div>
  );
}
`

func TestCheck_TSXCommentEditsPassAndCodeEditsAreRefused(t *testing.T) {
	for _, src := range []string{tsxBefore} {
		if _, err := tokenizeJS([]byte(src), true); err != nil {
			t.Fatalf("valid TSX did not tokenize: %v", err)
		}
	}
	allowed := map[string]Change{
		"line comment":   modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "// an ordinary regex", "// matches owner/name", 1)),
		"jsx comment":    modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "a comment inside JSX", "the heading follows", 1)),
		"leading banner": modified("page.jsx", tsxBefore, strings.Replace(tsxBefore, "renders the dashboard", "renders the home dashboard", 1)),
	}
	for name, change := range allowed {
		t.Run("allows "+name, func(t *testing.T) {
			if result := Check([]Change{change}); !result.OK() {
				t.Fatalf("comment edit refused: %s", result.Error())
			}
		})
	}
	refused := map[string]Change{
		"jsx text":            modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "Don't divide", "Do not divide", 1)),
		"text after //":       modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "// not a comment", "// not a remark", 1)),
		"text inside /*":      modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "nor this", "nor that", 1)),
		"attribute value":     modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, `"page-title"`, `"title"`, 1)),
		"single-quoted attr":  modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, `'a/b'`, `'a/c'`, 1)),
		"attribute name":      modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "data-x=", "data-y=", 1)),
		"embedded expression": modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "setN(n + 1)", "setN(n + 2)", 1)),
		"template in jsx":     modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "Welcome, ", "Hello, ", 1)),
		"tag name":            modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "<br/>", "<hr/>", 1)),
		"comparison":          modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "n < items.length", "n <= items.length", 1)),
		"generic":             modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "useState<number>", "useState<string>", 1)),
		"regex body":          modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "[a-z]+$", "[a-z]*$", 1)),
		"comment to code":     modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "{/* a comment inside JSX */}", "{n}", 1)),
		"optional call type":  modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "<HTMLElement>", "<HTMLDivElement>", 1)),
		"postfix comparison":  modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "i++ < n", "i++ <= n", 1)),
		"jsx type argument":   modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "<Table<Row>", "<Table<Item>", 1)),
		"element added":       modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "<br/>", "<br/><br/>", 1)),
		"text added":          modified("page.tsx", tsxBefore, strings.Replace(tsxBefore, "</h1>", "</h1>\n      Hi", 1)),
	}
	for name, change := range refused {
		t.Run("refuses "+name, func(t *testing.T) {
			if result := Check([]Change{change}); result.OK() {
				t.Fatal("a code change in TSX was allowed")
			}
		})
	}
}

func TestTokenizeJS_JSXFailsClosedOnUnreadableInput(t *testing.T) {
	for _, src := range []string{
		"const a = <div>text",
		"const a = <div></span>;",
		"const a = <div className=\"x>;",
		"const a = <div>{x</div>;",
		"const a = <div {...p} @>;",
		"const a = <Table<Row @> />;",
		"const a = <Table<Row />;",
	} {
		if _, err := tokenizeJS([]byte(src), true); err == nil {
			t.Fatalf("tokenized %q", src)
		}
	}
}

func TestTokenizeJS_PlainTypeScriptKeepsTypeAssertions(t *testing.T) {
	if jsxFile("a.ts") || jsxFile("a.mts") || !jsxFile("a.tsx") || !jsxFile("a.jsx") || !jsxFile("a.js") {
		t.Fatal("jsxFile misclassified an extension")
	}
	if _, err := tokenizeJS([]byte("const n = <number>x / 2;\n"), false); err != nil {
		t.Fatalf("a .ts type assertion did not tokenize: %v", err)
	}
}

// A hashbang on the first line is an instruction to the system: it reads as
// one token, so comments beside it may change and the line itself may not.
func TestCheck_Hashbang(t *testing.T) {
	src := "#!/usr/bin/env node\n// runs the job\nrun();\n"
	if result := Check([]Change{modified("run.mjs", src, strings.Replace(src, "runs the job", "starts the job", 1))}); !result.OK() {
		t.Fatalf("a comment edit below a hashbang was refused: %s", result.Error())
	}
	for name, after := range map[string]string{
		"edited":        strings.Replace(src, "node", "deno", 1),
		"removed":       strings.TrimPrefix(src, "#!/usr/bin/env node\n"),
		"not on byte 0": "\n" + src,
	} {
		if result := Check([]Change{modified("run.mjs", src, after)}); result.OK() {
			t.Errorf("hashbang %s: allowed", name)
		}
	}
}

func TestCheck_LeftShiftIsNotJSX(t *testing.T) {
	src := "let n = 0; // the sum\nn |= (d & 31) << shift;\nn <<= k;\nconst v = <b>{1 <<k}</b>;\n"
	if result := Check([]Change{modified("a.mjs", src, strings.Replace(src, "the sum", "the total", 1))}); !result.OK() {
		t.Fatalf("a comment edit beside a left shift was refused: %s", result.Error())
	}
	if result := Check([]Change{modified("a.mjs", src, strings.Replace(src, "31) << shift", "31) < shift", 1))}); result.OK() {
		t.Fatal("a left shift changed to a comparison was allowed")
	}
}
