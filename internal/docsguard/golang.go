package docsguard

import (
	"fmt"
	"go/scanner"
	gotoken "go/token"
	"strings"
)

// goDirectivePrefixes mark comments the toolchain reads as instructions.
var goDirectivePrefixes = []string{"//go:", "//line ", "/*line ", "// +build", "//export ", "//nolint", "//lint:"}

// tokenizeGo returns Go's token stream without ordinary comments. An automatic
// semicolon and an explicit one read the same. Directive comments stay in the
// stream, and in a cgo file (import "C") every comment does, because the cgo
// preamble is C source.
func tokenizeGo(src []byte) ([]token, error) {
	var s scanner.Scanner
	fset := gotoken.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var scanErr error
	s.Init(file, src, func(pos gotoken.Position, msg string) {
		if scanErr == nil {
			scanErr = fmt.Errorf("cannot tokenize Go source at %s: %s", pos, msg)
		}
	}, scanner.ScanComments)
	type raw struct {
		tok gotoken.Token
		lit string
	}
	var raws []raw
	cgo := false
	for {
		_, tok, lit := s.Scan()
		if tok == gotoken.EOF {
			break
		}
		if tok == gotoken.STRING && lit == `"C"` && len(raws) > 0 && raws[len(raws)-1].tok == gotoken.IMPORT {
			cgo = true
		}
		raws = append(raws, raw{tok, lit})
	}
	var out []token
	for _, r := range raws {
		tok, lit := r.tok, r.lit
		switch {
		case tok == gotoken.COMMENT:
			if cgo || isGoDirective(lit) {
				out = append(out, token{text: "comment:" + lit})
			}
		case tok == gotoken.SEMICOLON:
			out = append(out, token{text: ";"})
		case tok == gotoken.IDENT:
			out = append(out, token{text: lit, ident: true})
		case tok.IsLiteral():
			out = append(out, token{text: tok.String() + ":" + lit})
		default:
			out = append(out, token{text: tok.String()})
		}
	}
	if scanErr != nil {
		return nil, scanErr
	}
	return out, nil
}

func isGoDirective(comment string) bool {
	for _, prefix := range goDirectivePrefixes {
		if strings.HasPrefix(comment, prefix) {
			return true
		}
	}
	return false
}

// goFunctionDeclarations names every top-level function and method declared
// in src. A function literal has no name and is never returned.
func goFunctionDeclarations(src []byte) []string {
	toks, err := tokenizeGo(src)
	if err != nil {
		return nil
	}
	var names []string
	for i := 0; i+1 < len(toks); i++ {
		// A declaration starts a statement; a function literal never does.
		if toks[i].text != "func" || (i > 0 && toks[i-1].text != ";" && !strings.HasPrefix(toks[i-1].text, "comment:")) {
			continue
		}
		j := i + 1
		if toks[j].text == "(" {
			depth := 0
			for ; j < len(toks); j++ {
				switch toks[j].text {
				case "(":
					depth++
				case ")":
					depth--
				}
				if depth == 0 {
					break
				}
			}
			j++
		}
		if j < len(toks) && toks[j].ident {
			names = append(names, toks[j].text)
		}
	}
	return names
}
