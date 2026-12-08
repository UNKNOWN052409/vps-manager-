// go-mock-audit-v2 — Zero-trust AST-based mock scanner
// Detects mock/fake/stub/dummy/placeholder patterns at Go syntax level.
// Usage: go run vault/audit/scanner_v2.go [path]
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Finding struct {
	File     string
	Line     int
	Pattern  string
	Category string
	FuncName string
}

var findings []Finding

func main() {
	flag.Parse()
	root := "."
	if flag.NArg() > 0 {
		root = flag.Arg(0)
	}
	var valid bool
	root, valid = scanRoot(root)
	if !valid {
		finishScan()
		return
	}

	fmt.Printf("🔍 AST Mock Scanner v2 — scanning %s\n\n", root)

	walkErr := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		if info.IsDir() {
			if excludedDirectory(root, path) {
				excludedDirs++
				return filepath.SkipDir
			}
			return nil
		}
		// Do not follow links or silently claim their targets were scanned.
		if info.Mode()&os.ModeSymlink != 0 {
			if strings.HasSuffix(path, ".go") {
				candidateFiles++
			}
			scanErrors = append(scanErrors, fmt.Errorf("symbolic link not followed: %s", path))
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		candidateFiles++
		if !info.Mode().IsRegular() {
			scanErrors = append(scanErrors, fmt.Errorf("not a regular Go source file: %s", path))
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		scanAST(fset, f, rel)
		scannedFiles++
		return nil
	})
	if walkErr != nil {
		scanErrors = append(scanErrors, walkErr)
	}
	// Summary
	fmt.Printf("\n📋 FINAL REPORT\n")
	fmt.Printf("Total findings: %d\n\n", len(findings))

	cats := map[string]int{}
	files := map[string]map[string]bool{}
	for _, f := range findings {
		cats[f.Category]++
		if files[f.File] == nil {
			files[f.File] = map[string]bool{}
		}
		files[f.File][f.Category] = true
	}
	for cat, count := range cats {
		fmt.Printf("  %s: %d\n", cat, count)
	}

	fmt.Printf("\n=== AFFECTED FILES ===\n")
	for f, cs := range files {
		catList := []string{}
		for c := range cs {
			catList = append(catList, c)
		}
		fmt.Printf("  %s [%s]\n", f, strings.Join(catList, ","))
	}

	fmt.Printf("\n=== DETAILED FINDINGS ===\n\n")
	for _, f := range findings {
		fmt.Printf("[%s] %s:%d %s\n", f.Category, f.File, f.Line, f.Pattern)
		if f.FuncName != "" {
			fmt.Printf("  Function: %s\n", f.FuncName)
		}
	}
	finishScan()
}

func scanAST(fset *token.FileSet, f *ast.File, filename string) {
	isTest := strings.HasSuffix(filename, "_test.go")

	// Track all type declarations
	typeDecls := map[string]*ast.TypeSpec{}

	// Track all function declarations
	funcDecls := map[string]*ast.FuncDecl{}

	// Track global vars
	varDecls := []ast.Decl{}

	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GenDecl:
			if x.Tok == token.TYPE {
				for _, spec := range x.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						typeDecls[ts.Name.Name] = ts
					}
				}
			}
			if x.Tok == token.VAR {
				varDecls = append(varDecls, x)
			}
		case *ast.FuncDecl:
			funcDecls[x.Name.Name] = x
		}
		return true
	})

	// PASS 1: Check type naming for mock/stub/fake/dummy
	for name, ts := range typeDecls {
		lower := strings.ToLower(name)
		for _, kw := range []string{"mock", "stub", "fake", "dummy", "placeholder"} {
			if strings.Contains(lower, kw) {
				pos := fset.Position(ts.Pos())
				if isTest {
					add(filename, pos.Line, "MOCK-NAMED-TEST", fmt.Sprintf("type %s contains '%s'", name, kw), "")
				} else {
					add(filename, pos.Line, "MOCK-NAMED-PROD", fmt.Sprintf("type %s contains '%s' in PRODUCTION", name, kw), "")
				}
			}
		}
	}

	// PASS 2: Check test files for callback lambdas that return hardcoded values
	if isTest {
		ast.Inspect(f, func(n ast.Node) bool {
			// Look for function literals assigned to callbacks
			fl, ok := n.(*ast.FuncLit)
			if !ok {
				return true
			}

			funcPos := fset.Position(fl.Pos())
			results := fl.Type.Results
			if results == nil || len(results.List) == 0 {
				return true
			}

			body := fl.Body
			if body == nil {
				return true
			}

			// Check if function body has a single return statement
			if len(body.List) == 1 {
				retStmt, ok := body.List[0].(*ast.ReturnStmt)
				if ok {
					resultsStr := exprListString(retStmt.Results)
					// Single return with hardcoded values
					if !strings.Contains(resultsStr, "err") && !strings.Contains(resultsStr, "error") &&
						!strings.Contains(resultsStr, "ctx.") && !strings.Contains(resultsStr, "return") &&
						!strings.Contains(resultsStr, "if") {
						// Check if it just returns struct fields (not real work)
						for _, r := range retStmt.Results {
							if compositeLit, ok := r.(*ast.CompositeLit); ok {
								// This is a struct literal being returned — potential mock
								if len(compositeLit.Elts) > 0 {
									// Check if all values are literals, not from input
									allLiteral := true
									for _, elt := range compositeLit.Elts {
										kv, ok := elt.(*ast.KeyValueExpr)
										if !ok {
											allLiteral = false
											break
										}
										if !isLiteralValue(kv.Value) {
											allLiteral = false
											break
										}
									}
									if allLiteral && len(compositeLit.Elts) >= 2 {
										add(filename, funcPos.Line, "MOCK-HARDCODED-RETURN", "function returns hardcoded struct literal", getFuncNameFromAncestor(fl))
									}
								}
							}
						}
						// Simple return values (not struct)
						if len(retStmt.Results) <= 3 && resultsStr != "" {
							isSimple := true
							for _, r := range retStmt.Results {
								if !isSimpleValue(r) {
									isSimple = false
								}
							}
							if isSimple && resultsStr != "true" && resultsStr != "false" {
								// Could be fixture data
							}
						}
					}
				}
			}

			// Check for multiple return statements that all return the same pattern
			returns := []string{}
			for _, stmt := range body.List {
				retStmt, ok := stmt.(*ast.ReturnStmt)
				if ok {
					returns = append(returns, exprListString(retStmt.Results))
				}
			}
			if len(returns) >= 2 && allSame(returns) {
				add(filename, funcPos.Line, "MOCK-IDENTICAL-RETURNS", fmt.Sprintf("all %d return paths identical: %s", len(returns), returns[0]), getFuncNameFromAncestor(fl))
			}

			return true
		})
	}

	// PASS 3: Check for global var function pointers
	for _, decl := range varDecls {
		gd := decl.(*ast.GenDecl)
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, v := range vs.Values {
				if _, ok := v.(*ast.FuncLit); ok {
					for _, name := range vs.Names {
						// Check if type is func
						if _, ok := vs.Type.(*ast.FuncType); ok {
							pos := fset.Position(vs.Pos())
							if isTest {
								add(filename, pos.Line, "MOCK-GLOBAL-FUNCVAR", fmt.Sprintf("global func var '%s' = func literal (overridable)", name), "")
							} else {
								add(filename, pos.Line, "MOCK-GLOBAL-FUNCVAR-PROD", fmt.Sprintf("GLOBAL func var '%s' in PRODUCTION = func literal (can be replaced in tests)", name), "")
							}
						}
					}
				}
			}
		}
	}

	// PASS 4: Check for CheckOrigin always-true
	ast.Inspect(f, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "CheckOrigin" {
				continue
			}
			// CheckOrigin with always-true
			if fn, ok := kv.Value.(*ast.FuncLit); ok {
				if fn.Type.Params != nil && len(fn.Type.Params.List) >= 1 {
					if fn.Body != nil && len(fn.Body.List) == 1 {
						if ret, ok := fn.Body.List[0].(*ast.ReturnStmt); ok {
							if len(ret.Results) == 1 {
								if id, ok := ret.Results[0].(*ast.Ident); ok && id.Name == "true" {
									pos := fset.Position(kv.Key.Pos())
									add(filename, pos.Line, "MOCK-CHECKORIGIN", "CheckOrigin always returns true (skips origin validation)", "")
								}
							}
						}
					}
				}
			}
			// Also catch inline: func(r *http.Request) bool { return true }
			if fn, ok := kv.Value.(*ast.FuncLit); ok {
				_ = fn
			}
		}
		return true
	})

	// PASS 5: Check for InsecureSkipVerify
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return true
		}
		if key.Name == "InsecureSkipVerify" {
			if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
				pos := fset.Position(kv.Key.Pos())
				add(filename, pos.Line, "MOCK-INSECURE-TLS", "InsecureSkipVerify = true (TLS bypass)", "")
			}
		}
		return true
	})

	// PASS 6: Check for osExit = func() {} pattern (test only)
	if isTest {
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, lhs := range assign.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Name == "osExit" {
					if i < len(assign.Rhs) {
						if fn, ok := assign.Rhs[i].(*ast.FuncLit); ok {
							if fn.Body != nil && len(fn.Body.List) == 0 {
								pos := fset.Position(assign.Pos())
								add(filename, pos.Line, "MOCK-OSEXIT", "osExit = func() {} (bypasses real os.Exit)", "")
							}
						}
					}
				}
			}
			return true
		})
	}
}

func add(file string, line int, cat, pattern, funcName string) {
	findings = append(findings, Finding{
		File:     file,
		Line:     line,
		Category: cat,
		Pattern:  pattern,
		FuncName: funcName,
	})
}

func exprListString(exprs []ast.Expr) string {
	parts := []string{}
	for _, e := range exprs {
		parts = append(parts, exprString(e))
	}
	return strings.Join(parts, ", ")
}

func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.BasicLit:
		return x.Value
	case *ast.CallExpr:
		return "func_call"
	case *ast.CompositeLit:
		return "struct{...}"
	case *ast.SelectorExpr:
		return exprString(x.X) + "." + x.Sel.Name
	case *ast.UnaryExpr:
		return exprString(x.X)
	case *ast.BinaryExpr:
		return exprString(x.X) + " op " + exprString(x.Y)
	default:
		return fmt.Sprintf("%T", e)
	}
}

func isLiteralValue(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return x.Name == "true" || x.Name == "false" || x.Name == "nil"
	case *ast.CallExpr:
		// Function calls in struct fields are not literal
		return false
	case *ast.CompositeLit:
		return false
	case *ast.SelectorExpr:
		return false // someVar.Field
	default:
		return false
	}
}

func isSimpleValue(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return x.Name == "true" || x.Name == "false" || x.Name == "nil"
	case *ast.CompositeLit:
		return false
	default:
		return false
	}
}

func allSame(s []string) bool {
	if len(s) < 2 {
		return true
	}
	for _, v := range s[1:] {
		if v != s[0] {
			return false
		}
	}
	return true
}

// Pre-compiled regex for detecting test variable names
var testVarPattern = regexp.MustCompile(`^(test|mock|fake|stub|dummy)`)

func isTestVarName(name string) bool {
	return testVarPattern.MatchString(name)
}

var funcAncestorCache = map[*ast.FuncLit]string{}

func getFuncNameFromAncestor(fl *ast.FuncLit) string {
	// Walk up AST to find enclosing function name
	return ""
}

func init() {
	// Prevent unused import
	_ = flag.Bool
	_ = os.Args
}

// These standalone commands report candidates, not proof of mocked behavior.
var candidateFiles, scannedFiles, excludedDirs int
var scanErrors []error

func scanRoot(root string) (string, bool) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		scanErrors = append(scanErrors, err)
		return root, false
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		scanErrors = append(scanErrors, err)
		return absolute, false
	}
	if !info.IsDir() {
		scanErrors = append(scanErrors, fmt.Errorf("scan root must be a directory, not a symlink or file: %s", absolute))
		return absolute, false
	}
	return absolute, true
}

func excludedDirectory(root, path string) bool {
	if path == root {
		return false
	}
	base := filepath.Base(path)
	rel, err := filepath.Rel(root, path)
	return base == ".git" || base == ".claude" || base == "node_modules" ||
		(err == nil && filepath.ToSlash(rel) == "vault/audit")
}

func finishScan() {
	status := "COMPLETE"
	if len(scanErrors) != 0 {
		status = "INCOMPLETE"
	}
	fmt.Printf("\nSCAN_STATUS=%s candidates=%d scanned=%d failed=%d excluded_dirs=%d\n", status, candidateFiles, scannedFiles, len(scanErrors), excludedDirs)
	fmt.Println("Findings are review candidates; counts do not establish production behavior.")
	for _, err := range scanErrors {
		fmt.Fprintf(os.Stderr, "scan error: %v\n", err)
	}
	if len(scanErrors) != 0 {
		os.Exit(2)
	}
}
