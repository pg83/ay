package main

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"os"
	"strings"
)

var rawReadFuncs = map[string]bool{
	"buildScriptTable":        true,
	"confFile":                true,
	"confProtoHeaderEpilogue": true,
	"confProtoPlugin":         true,
	"confRoot":                true,
	"loadAutoincludeIndex":    true,
	"loadBlacklist":           true,
	"loadIsolatedProjects":    true,
	"loadLicenseConf":         true,
	"mergeToolchainFiles":     true,
	"peerPolicies":            true,
	"readJSONObject":          true,
	"readLocalYmake":          true,
	"readYaConf":              true,
	"readYaConfToolchains":    true,
	"sysinclRecords":          true,
	"toolchainFormulaValue":   true,
	"treePluginMacro":         true,
}

var rawReadMethods = map[string]string{"read": "fs", "readPath": "fs", "readFile": "backend", "testPathReadError": "backend"}

func rawReadCall(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)

	if !ok {
		return ""
	}

	owner, ok := rawReadMethods[sel.Sel.Name]

	if !ok {
		return ""
	}

	switch x := sel.X.(type) {
	case *ast.Ident:
		if x.Name == owner {
			return owner + "." + sel.Sel.Name
		}
	case *ast.SelectorExpr:
		if x.Sel.Name == owner {
			return owner + "." + sel.Sel.Name
		}
	}

	return ""
}

func lintRawReads(path string) bool {
	if strings.HasPrefix(baseName(path), "tree") {
		return false
	}

	fset := gotoken.NewFileSet()
	src := throw2(os.ReadFile(path))
	f := throw2(goparser.ParseFile(fset, path, src, goparser.SkipObjectResolution))
	bad := false

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)

		if !ok || fn.Body == nil || rawReadFuncs[fn.Name.Name] {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if what := rawReadCall(call); what != "" {
					fmt.Fprintf(os.Stderr, "refac lint: raw-read: %s:%d: %s in %s; source text is read through facts, raw reads belong to build/ loaders\n", path, fset.Position(call.Pos()).Line, what, fn.Name.Name)

					bad = true
				}
			}

			return true
		})
	}

	return bad
}
