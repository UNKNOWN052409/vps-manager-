// Package graph derives repository boundaries and import edges from Go syntax.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Package struct {
	Path               string   `json:"path"`
	Directory          string   `json:"directory"`
	Files              []string `json:"files"`
	Imports            []string `json:"imports"`
	Importers          []string `json:"importers"`
	Bytes              int      `json:"bytes"`
	Lines              int      `json:"lines"`
	Main               bool     `json:"main"`
	NoExternalImporter bool     `json:"no_external_importer"`
}

type Report struct {
	Packages     []*Package        `json:"packages"`
	SourceHashes map[string]string `json:"source_hashes"`
}

func main() {
	rootFlag := flag.String("root", ".", "repository root")
	flag.Parse()
	root, err := filepath.Abs(*rootFlag)
	if err != nil {
		fail(err)
	}
	work, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		fail(err)
	}
	inUse := false
	var modules []string
	for _, line := range strings.Split(string(work), "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "//", 2)[0])
		if line == "use (" {
			inUse = true
			continue
		}
		if line == ")" {
			inUse = false
			continue
		}
		if inUse && line != "" {
			modules = append(modules, strings.Trim(line, "\""))
		}
	}
	if len(modules) == 0 {
		fail(fmt.Errorf("no workspace modules"))
	}
	packages := map[string]*Package{}
	imports := map[string]map[string]bool{}
	report := Report{SourceHashes: map[string]string{}}
	for _, module := range modules {
		moduleRoot := filepath.Join(root, module)
		manifest, err := os.ReadFile(filepath.Join(moduleRoot, "go.mod"))
		if err != nil {
			fail(err)
		}
		modulePath := ""
		for _, line := range strings.Split(string(manifest), "\n") {
			words := strings.Fields(line)
			if len(words) >= 2 && words[0] == "module" {
				modulePath = strings.Trim(words[1], "\"")
				break
			}
		}
		if modulePath == "" {
			fail(fmt.Errorf("module directive missing: %s", module))
		}
		err = filepath.WalkDir(moduleRoot, func(file string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if entry.Name() == ".git" || entry.Name() == "vendor" || entry.Name() == "node_modules" {
					return filepath.SkipDir
				}
				if file != moduleRoot {
					if _, err := os.Stat(filepath.Join(file, "go.mod")); err == nil {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !strings.HasSuffix(file, ".go") {
				return nil
			}
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, content, parser.ImportsOnly)
			if err != nil {
				return err
			}
			relativeDir, err := filepath.Rel(moduleRoot, filepath.Dir(file))
			if err != nil {
				return err
			}
			importPath := modulePath
			if relativeDir != "." {
				importPath += "/" + filepath.ToSlash(relativeDir)
			}
			relative, err := filepath.Rel(root, file)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			pkg := packages[importPath]
			if pkg == nil {
				directory, _ := filepath.Rel(root, filepath.Dir(file))
				pkg = &Package{Path: importPath, Directory: filepath.ToSlash(directory), Files: []string{}, Imports: []string{}, Importers: []string{}}
				packages[importPath] = pkg
				imports[importPath] = map[string]bool{}
			}
			pkg.Files = append(pkg.Files, relative)
			pkg.Bytes += len(content)
			pkg.Lines += strings.Count(string(content), "\n")
			pkg.Main = pkg.Main || parsed.Name.Name == "main"
			hash := sha256.Sum256(content)
			report.SourceHashes[relative] = hex.EncodeToString(hash[:])
			for _, spec := range parsed.Imports {
				target, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				imports[importPath][target] = true
			}
			return nil
		})
		if err != nil {
			fail(err)
		}
	}
	for name, pkg := range packages {
		for dependency := range imports[name] {
			pkg.Imports = append(pkg.Imports, dependency)
			if target := packages[dependency]; target != nil && dependency != name {
				target.Importers = append(target.Importers, name)
			}
		}
		sort.Strings(pkg.Imports)
		sort.Strings(pkg.Files)
	}
	for _, pkg := range packages {
		sort.Strings(pkg.Importers)
		pkg.NoExternalImporter = len(pkg.Importers) == 0 && !pkg.Main && strings.Contains(pkg.Path, "/internal/")
		report.Packages = append(report.Packages, pkg)
	}
	sort.Slice(report.Packages, func(i, j int) bool { return report.Packages[i].Path < report.Packages[j].Path })
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		fail(err)
	}
}

func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
