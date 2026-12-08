package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type MockFinding struct {
	File     string
	Line     int
	Category string
	Detail   string
}

var allFindings []MockFinding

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

	goFiles := []string{}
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
		goFiles = append(goFiles, path)
		return nil
	})
	if walkErr != nil {
		scanErrors = append(scanErrors, walkErr)
	}

	fmt.Printf("🔍 Scanning %d Go files for mock/stub/fake/dummy/placeholder candidates...\n\n", len(goFiles))

	for _, f := range goFiles {
		scanFile(f)
	}

	// Deduplicate
	seen := map[string]bool{}
	unique := []MockFinding{}
	for _, f := range allFindings {
		key := fmt.Sprintf("%s:%d:%s", f.File, f.Line, f.Category)
		if !seen[key] {
			seen[key] = true
			unique = append(unique, f)
		}
	}
	allFindings = unique

	// Sort
	sort.Slice(allFindings, func(i, j int) bool {
		if allFindings[i].File != allFindings[j].File {
			return allFindings[i].File < allFindings[j].File
		}
		return allFindings[i].Line < allFindings[j].Line
	})

	// Summary
	catCount := map[string]int{}
	fileCats := map[string]map[string]bool{}
	for _, f := range allFindings {
		catCount[f.Category]++
		if fileCats[f.File] == nil {
			fileCats[f.File] = map[string]bool{}
		}
		fileCats[f.File][f.Category] = true
	}

	fmt.Printf("\nTOTAL FINDINGS: %d\n\n", len(allFindings))
	fmt.Println("=== BY CATEGORY ===")
	catOrder := []string{}
	for c := range catCount {
		catOrder = append(catOrder, c)
	}
	sort.Strings(catOrder)
	for _, c := range catOrder {
		fmt.Printf("  %s: %d\n", c, catCount[c])
	}

	fmt.Printf("\n=== AFFECTED FILES (%d) ===\n", len(fileCats))
	fileOrder := []string{}
	for f := range fileCats {
		fileOrder = append(fileOrder, f)
	}
	sort.Strings(fileOrder)
	for _, f := range fileOrder {
		cats := []string{}
		for c := range fileCats[f] {
			cats = append(cats, c)
		}
		fmt.Printf("  %s [%s]\n", f, strings.Join(cats, ","))
	}

	fmt.Printf("\n=== DETAILED FINDINGS ===\n\n")
	for _, f := range allFindings {
		fmt.Printf("[%s] %s:%d — %s\n", f.Category, f.File, f.Line, f.Detail)
	}
	finishScan()
}

func scanFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		scanErrors = append(scanErrors, err)
		return
	}

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, data, parser.ParseComments)
	if err != nil {
		scanErrors = append(scanErrors, err)
		return
	}
	scannedFiles++

	isTest := strings.HasSuffix(path, "_test.go")
	text := string(data)
	lines := strings.Split(text, "\n")

	// ===== PASS 1: All type declarations in test files =====
	typeDecls := map[string]*ast.TypeSpec{}
	allFuncs := map[string]*ast.FuncDecl{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GenDecl:
			for _, spec := range x.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					typeDecls[ts.Name.Name] = ts
				}
			}
		case *ast.FuncDecl:
			allFuncs[x.Name.Name] = x
		case *ast.InterfaceType:
			// Track interface methods for later matching
			if x.Methods != nil {
				for _, m := range x.Methods.List {
					if len(m.Names) > 0 {
						// Found an interface method
					}
				}
			}
		}
		return true
	})

	// ===== PASS 2: Check every type for mock/stub/fake naming =====
	for name, ts := range typeDecls {
		lower := strings.ToLower(name)
		_, isInterface := ts.Type.(*ast.InterfaceType)
		_, isStruct := ts.Type.(*ast.StructType)

		// Named mocks/stubs/fakes
		for _, kw := range []string{"mock", "stub", "fake", "dummy", "placeholder"} {
			if strings.Contains(lower, kw) {
				pos := fset.Position(ts.Pos())
				kind := "struct"
				if isInterface {
					kind = "interface"
				}
				cat := "MOCK_NAMED"
				if !isTest {
					cat = "MOCK_NAMED_PROD"
				}
				add(path, pos.Line, cat, fmt.Sprintf("type '%s' contains keyword '%s' (%s)", name, kw, kind))
			}
		}

		// test-prefixed types in test files that ARE structs (potential doubles)
		if isTest && isStruct && strings.HasPrefix(lower, "test") && name != "testing.T" {
			pos := fset.Position(ts.Pos())
			add(path, pos.Line, "TEST_NAMED_STRUCT", fmt.Sprintf("type '%s' — test-only struct (potential double)", name))
		}

		// Empty struct with methods = pure behavioral double
		if isStruct && isTest {
			st := ts.Type.(*ast.StructType)
			if st.Fields == nil || st.Fields.NumFields() == 0 {
				// Empty struct — need to check if it has methods
				hasMethods := false
				for fn, fd := range allFuncs {
					if fd.Recv != nil && len(fd.Recv.List) > 0 {
						recvType := getRecvType(fd.Recv)
						if recvType == name || recvType == "*"+name {
							hasMethods = true
							_ = fn
						}
					}
				}
				if hasMethods {
					pos := fset.Position(ts.Pos())
					add(path, pos.Line, "EMPTY_STRUCT_DOUBLE", fmt.Sprintf("type '%s' is empty struct with %d methods — pure behavioral double", name, countMethods(name, allFuncs)))
				}
			}
		}
	}

	// ===== PASS 3: Global function variables =====
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			return true
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				// Check if type is func(...)
				if vs.Type != nil {
					if _, ok := vs.Type.(*ast.FuncType); ok {
						pos := fset.Position(vs.Pos())
						cat := "FUNC_VAR"
						if !isTest {
							cat = "FUNC_VAR_PROD"
						}
						detail := fmt.Sprintf("var '%s' is a function type (overridable)", name.Name)
						if isTest && i < len(vs.Values) {
							if _, ok := vs.Values[i].(*ast.FuncLit); ok {
								detail = fmt.Sprintf("var '%s' = func literal (global override)", name.Name)
							}
						}
						if isTest {
							add(path, pos.Line, cat, detail)
						} else {
							add(path, pos.Line, cat, detail)
						}
					}
				}
				// Check if value is func literal
				if i < len(vs.Values) {
					if _, ok := vs.Values[i].(*ast.FuncLit); ok && vs.Type == nil {
						pos := fset.Position(vs.Pos())
						add(path, pos.Line, "FUNC_LITERAL_VAR", fmt.Sprintf("var '%s' assigned func literal", name.Name))
					}
				}
			}
		}
		return true
	})

	// ===== PASS 4: osExit assignments (test only) =====
	if isTest {
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, lhs := range assign.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok || id.Name != "osExit" {
					continue
				}
				if i < len(assign.Rhs) {
					if fn, ok := assign.Rhs[i].(*ast.FuncLit); ok {
						pos := fset.Position(assign.Pos())
						if fn.Body != nil && len(fn.Body.List) == 0 {
							add(path, pos.Line, "OSEXIT_BYPASS", "osExit = func() {} — bypasses real os.Exit")
						} else {
							add(path, pos.Line, "OSEXIT_OVERRIDE", "osExit replacement (bypasses production os.Exit)")
						}
					}
				}
			}
			return true
		})

		// runWithTimeoutFn / runWithTimeoutStrFn overrides
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, lhs := range assign.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				if id.Name != "runWithTimeoutFn" && id.Name != "runWithTimeoutStrFn" {
					continue
				}
				if i < len(assign.Rhs) {
					if fn, ok := assign.Rhs[i].(*ast.FuncLit); ok {
						pos := fset.Position(assign.Pos())
						// Check if body returns nil, nil
						if fn.Body != nil {
							for _, stmt := range fn.Body.List {
								if ret, ok := stmt.(*ast.ReturnStmt); ok {
									if len(ret.Results) == 2 {
										if id1, ok := ret.Results[0].(*ast.Ident); ok && id1.Name == "nil" {
											if id2, ok := ret.Results[1].(*ast.Ident); ok && id2.Name == "nil" {
												add(path, pos.Line, "TIMEOUT_BYPASS", fmt.Sprintf("%s returns nil, nil — bypasses real command execution", id.Name))
											}
										}
									}
								}
							}
						}
					}
				}
			}
			return true
		})
	}

	// ===== PASS 5: CheckOrigin always true =====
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
			if fn, ok := kv.Value.(*ast.FuncLit); ok {
				if fn.Body != nil && len(fn.Body.List) == 1 {
					if ret, ok := fn.Body.List[0].(*ast.ReturnStmt); ok {
						if len(ret.Results) == 1 {
							if id, ok := ret.Results[0].(*ast.Ident); ok && id.Name == "true" {
								pos := fset.Position(kv.Key.Pos())
								add(path, pos.Line, "CHECKORIGIN_BYPASS", "CheckOrigin always returns true — WS security bypass")
							}
						}
					}
				}
			}
		}
		return true
	})

	// ===== PASS 6: InsecureSkipVerify =====
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "InsecureSkipVerify" {
			return true
		}
		if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
			pos := fset.Position(kv.Key.Pos())
			add(path, pos.Line, "TLS_BYPASS", "InsecureSkipVerify = true — TLS security bypass")
		}
		return true
	})

	// ===== PASS 7: Manual text scan for patterns AST might miss =====
	if isTest {
		// Look for init() functions that set up test fixtures
		for _, fd := range allFuncs {
			if fd.Name.Name == "init" {
				pos := fset.Position(fd.Pos())
				add(path, pos.Line, "INIT_IN_TEST", "init() function in test file — may set up global mock state")
			}
		}
	}

	// Text patterns

	// "TODO:" in production code
	if !isTest && strings.Contains(text, "TODO:") {
		for i, line := range lines {
			if strings.Contains(line, "TODO:") {
				add(path, i+1, "TODO_PROD", "TODO in production code")
			}
		}
	}

	// _ = expr (silenced errors) in production code
	if !isTest {
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "_ = ") && strings.Contains(trimmed, "err") {
				add(path, i+1, "SILENCED_ERR", "silenced error: "+strings.TrimSpace(trimmed))
			}
		}
	}

	// ===== PASS 8: Check for test-only types that implement interfaces =====
	// Find types with method receivers — these implement interfaces
	if isTest {
		receiverTypes := map[string][]string{}
		for fn, fd := range allFuncs {
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				recvType := getRecvType(fd.Recv)
				receiverTypes[recvType] = append(receiverTypes[recvType], fn)
			}
		}

		for rt, methods := range receiverTypes {
			if strings.HasPrefix(strings.ToLower(rt), "test") ||
				strings.HasPrefix(strings.ToLower(rt), "mock") ||
				strings.HasPrefix(strings.ToLower(rt), "fake") ||
				strings.HasPrefix(strings.ToLower(rt), "plan") ||
				strings.HasPrefix(strings.ToLower(rt), "configurable") ||
				strings.HasPrefix(strings.ToLower(rt), "fault") {
				// Already caught by type naming checks
				continue
			}
			// Check if type is declared in this file
			if _, ok := typeDecls[rt]; ok {
				continue // Already covered
			}
			// Check for other test-only receiver patterns
			for _, kw := range []string{"double", "spy", "recorder", "harness", "fixture", "sim", "fake"} {
				if strings.Contains(strings.ToLower(rt), kw) {
					// Find the type declaration line
					if ts, ok := typeDecls[rt]; ok {
						pos := fset.Position(ts.Pos())
						add(path, pos.Line, "TEST_DOUBLE_RECEIVER", fmt.Sprintf("type '%s' with %d methods — test double pattern", rt, len(methods)))
					}
				}
			}
		}
	}

	// ===== PASS 9: Literal success candidates requiring control-flow review =====
	ast.Inspect(f, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		// Find CommandResult{Success: true, ...} in production code
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "Success" {
				continue
			}
			if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
				pos := fset.Position(cl.Pos())
				if !isTest {
					add(path, pos.Line, "SUCCESS_TRUE_PROD", "literal Success: true; result type and reachable failure paths require review")
				}
			}
		}
		return true
	})

	// ===== PASS 10: return nil, nil in production code (bypassed real work) =====
	if !isTest {
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "return nil, nil" {
				// Check context — is this a real error path or a bypass?
				add(path, i+1, "RETURN_NIL_NIL_PROD", "return nil, nil in production code (potential bypass of real work)")
			}
		}
	}

	// ===== PASS 12: Named types with "configurable" or similar (renamed mocks) =====
	for name, ts := range typeDecls {
		lower := strings.ToLower(name)
		for _, kw := range []string{"configurable", "bridge", "simulatable", "fakeable"} {
			if strings.Contains(lower, kw) {
				pos := fset.Position(ts.Pos())
				add(path, pos.Line, "RENAMED_DOUBLE", fmt.Sprintf("type '%s' contains '%s' — potentially renamed mock", name, kw))
			}
		}
	}

	// ===== PASS 13: Fixture data generators =====
	if isTest {
		for _, fd := range allFuncs {
			fname := fd.Name.Name
			lower := strings.ToLower(fname)
			if strings.HasPrefix(lower, "make") && fd.Type.Results != nil && len(fd.Type.Results.List) > 0 {
				add(path, fset.Position(fd.Pos()).Line, "FIXTURE_FACTORY", fmt.Sprintf("func '%s' returns %d values — fixture data generator", fname, len(fd.Type.Results.List)))
			}
			if strings.HasPrefix(lower, "new") && strings.HasPrefix(strings.ToLower(fname[3:]), "test") {
				add(path, fset.Position(fd.Pos()).Line, "TEST_FACTORY", fmt.Sprintf("func '%s' — test object factory", fname))
			}
		}
	}

	// ===== PASS 14: Var _ Interface = (*Type)(nil) — compile time checks =====
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			return true
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 {
				continue
			}
			if vs.Names[0].Name == "_" && len(vs.Values) == 1 {
				if _, ok := vs.Values[0].(*ast.CallExpr); ok {
					// This is var _ Interface = (*Type)(nil) — NOT a mock, skip
				}
			}
		}
		return true
	})

	// ===== PASS 15: Empty "cancel:" fields in test code =====
	if isTest {
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "cancel:") && strings.Contains(trimmed, "func()") {
				add(path, i+1, "NOOP_CANCEL", "cancel: func() {} — no-op context.CancelFunc (never cleans up)")
			}
		}
	}

	// ===== PASS 17: Empty test structs that match production interfaces =====
	// Already caught by TEST_NAMED_STRUCT above.

	// ===== PASS 18: Test helper strings/constants that look like placeholders =====
	// Already caught by naming above.
}

func add(file string, line int, cat, detail string) {
	allFindings = append(allFindings, MockFinding{
		File:     file,
		Line:     line,
		Category: cat,
		Detail:   detail,
	})
}

func getRecvType(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	field := recv.List[0]
	switch t := field.Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return "*" + id.Name
		}
	}
	return ""
}

func countMethods(typeName string, funcs map[string]*ast.FuncDecl) int {
	count := 0
	for _, fd := range funcs {
		if fd.Recv == nil {
			continue
		}
		rt := getRecvType(fd.Recv)
		if rt == typeName || rt == "*"+typeName {
			count++
		}
	}
	return count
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
