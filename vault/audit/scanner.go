// go-mock-audit scans readable, parseable .go files for mock/stub/fake/dummy/placeholder patterns.
// It reports lexical review candidates; it does not prove mocked behavior.
// Usage: go run vault/audit/scanner.go [path]
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

type Finding struct {
	File     string
	Line     int
	Pattern  string
	Category string
	Snippet  string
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

	fmt.Printf("🔍 Zero-Trust Mock Scanner — scanning %s\n\n", root)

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
		data, err := os.ReadFile(path)
		if err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		if _, err := parser.ParseFile(token.NewFileSet(), path, data, parser.AllErrors); err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			scanErrors = append(scanErrors, err)
			return nil
		}
		scanFile(rel, data)
		scannedFiles++
		return nil
	})
	if walkErr != nil {
		scanErrors = append(scanErrors, walkErr)
	}
	fmt.Printf("\n📋 REPORT\n")
	fmt.Printf("Total findings: %d\n\n", len(findings))

	// Group by category
	cats := map[string]int{}
	for _, f := range findings {
		cats[f.Category]++
	}
	for cat, count := range cats {
		fmt.Printf("  %s: %d\n", cat, count)
	}

	fmt.Printf("\n=== DETAILED FINDINGS ===\n\n")
	for _, f := range findings {
		fmt.Printf("[%s] %s:%d\n", f.Category, f.File, f.Line)
		fmt.Printf("  Pattern: %s\n", f.Pattern)
		fmt.Printf("  Snippet: %s\n", f.Snippet)
		fmt.Println()
	}
	finishScan()
}

func scanFile(path string, data []byte) {
	lines := bytes.Split(data, []byte("\n"))
	rel := path

	// CAT A: Named mock/stub/fake/dummy types
	for i, line := range lines {
		text := strings.TrimSpace(string(line))
		ln := i + 1

		// Check type definitions
		if strings.HasPrefix(text, "type ") && strings.Contains(text, "struct") {
			for _, kw := range []string{"mock", "stub", "fake", "dummy", "placeholder"} {
				if hasWord(text, kw) {
					add(rel, ln, "CAT-A", "named type: "+kw, text)
				}
			}
		}

		// CAT B: Global var function — var X = func... or var X func...
		if strings.HasPrefix(text, "var ") && (strings.Contains(text, "func(") || strings.Contains(text, "= func")) {
			add(rel, ln, "CAT-B", "global func var", text)
		}

		// CAT C: Success: true
		if strings.Contains(text, "Success: true") || strings.Contains(text, "Success:true") {
			// Check if it's conditional (has if before)
			hasIf := false
			for j := i - 3; j < i; j++ {
				if j >= 0 && strings.Contains(string(lines[j]), "if ") {
					hasIf = true
					break
				}
			}
			if !hasIf {
				// Check if it's inside a test-only function
				// We still flag it — test or not, rule.md forbids fake success
				ctx := getContext(lines, i, 2)
				add(rel, ln, "CAT-C", "literal Success:true candidate; control-flow review required", ctx)
			}
		}

		// CAT D: return nil, nil
		if strings.Contains(text, "return nil, nil") {
			add(rel, ln, "CAT-D", "return nil, nil", text)
		}

		// CAT E: func() {} (no-op)
		if strings.Contains(text, "func() {}") || strings.Contains(text, "func(){}") {
			add(rel, ln, "CAT-E", "no-op func() {}", text)
		}

		// CAT F: osExit override
		if strings.Contains(text, "osExit") && strings.Contains(text, "func()") {
			add(rel, ln, "CAT-F", "osExit override", text)
		}

		// CAT G: Hardcoded secrets
		for _, secret := range []string{"changeme", "CHANGEME", "placeholder_token", "PLACEHOLDER_TOKEN"} {
			if strings.Contains(text, secret) && !strings.HasPrefix(text, "//") {
				add(rel, ln, "CAT-G", "hardcoded secret: "+secret, text)
			}
		}

		// CAT H: CheckOrigin always true
		if strings.Contains(text, "CheckOrigin") && strings.Contains(text, "return true") {
			add(rel, ln, "CAT-H", "CheckOrigin always true", text)
		}

		// CAT I: TODO in non-test production code
		if strings.Contains(text, "TODO") && !strings.HasSuffix(path, "_test.go") {
			if strings.Contains(text, "TODO:") || strings.Contains(text, "TODO(") {
				add(rel, ln, "CAT-I", "TODO in prod code", text)
			}
		}

		// CAT J: return true (unconditional — might indicate mock)
		if strings.TrimSpace(text) == "return true" {
			// Check if preceded by if
			hasIf := false
			for j := i - 2; j < i; j++ {
				if j >= 0 && strings.Contains(string(lines[j]), "if ") {
					hasIf = true
					break
				}
			}
			if !hasIf {
				funcMatch := false
				for j := i - 5; j < i; j++ {
					if j >= 0 && strings.Contains(string(lines[j]), "func ") {
						funcMatch = true
						break
					}
				}
				if funcMatch {
					add(rel, ln, "CAT-J", "unconditional return true", text)
				}
			}
		}

		// CAT K: _ = ... (silence errors in production code)
		if strings.Contains(text, "_ = ") && !strings.HasSuffix(path, "_test.go") {
			if strings.Contains(text, "err") || strings.Contains(text, "error") {
				add(rel, ln, "CAT-K", "silenced error in prod", text)
			}
		}

		// CAT L: RegisterNode or similar with empty capabilities test helper
		if strings.HasPrefix(text, "func ") && strings.HasSuffix(path, "_test.go") {
			if strings.Contains(text, "return []interface{}{") {
				add(rel, ln, "CAT-L", "test double returning hardcoded interface slice", text)
			}
		}

		// CAT M: .SkipVerify = true or InsecureSkipVerify = true
		if strings.Contains(text, "SkipVerify") && strings.Contains(text, "true") && !strings.HasPrefix(strings.TrimSpace(text), "//") {
			add(rel, ln, "CAT-M", "SkipVerify=true", text)
		}

		// CAT N: Any var _ Interface = (*Type)(nil) — compile-time check, not a mock
		// Skipped — this is valid Go pattern
	}
}

func hasWord(s, word string) bool {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, word)
	if idx == -1 {
		return false
	}
	// Check word boundary
	if idx > 0 && isAlpha(lower[idx-1]) {
		return false
	}
	end := idx + len(word)
	if end < len(lower) && isAlpha(lower[end]) {
		return false
	}
	return true
}

func isAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func add(file string, line int, cat, pattern, snippet string) {
	// Clean snippet
	snippet = strings.TrimSpace(snippet)
	if len(snippet) > 100 {
		snippet = snippet[:100] + "..."
	}
	findings = append(findings, Finding{
		File:     file,
		Line:     line,
		Category: cat,
		Pattern:  pattern,
		Snippet:  snippet,
	})
}

func getContext(lines [][]byte, center, radius int) string {
	var ctx []string
	for i := center - radius; i <= center+radius; i++ {
		if i >= 0 && i < len(lines) {
			ctx = append(ctx, strings.TrimSpace(string(lines[i])))
		}
	}
	return strings.Join(ctx, " | ")
}

func init() {
	// Try parsing each file to catch syntax-level issues
	_ = token.NewFileSet()
	_ = parser.ParseFile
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
