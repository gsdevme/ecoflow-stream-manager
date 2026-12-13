// Package archtest_test enforces the package import rules of
// docs/specs/08-device-control.md: every non-test Go file in the module may
// import only the internal packages its directory's row allows, and every
// directory holding such a file must have a row. Test files and the e2e
// suite are exempt; imports from outside the module are not checked.
package archtest_test

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// rules maps each package directory (module-relative, "/" separated) to the
// internal packages (module-relative) it may import; "*" allows any.
var rules = map[string][]string{
	"cmd":                              {"internal/cmd"},
	"internal/cmd":                     {"*"},
	"internal/buildinfo":               nil,
	"internal/config":                  nil,
	"internal/stream":                  nil,
	"internal/modbus":                  nil,
	"internal/mqtt":                    nil,
	"internal/control":                 nil,
	"internal/telemetry":               {"internal/stream"},
	"internal/telemetry/telemetrytest": {"internal/telemetry", "internal/stream", "internal/mockdevice"},
	"internal/mockdevice":              {"internal/stream"},
	"internal/poller":                  {"internal/stream", "internal/telemetry"},
	"internal/homeassistant":           {"internal/telemetry", "internal/stream"},
	"internal/publisher":               {"internal/homeassistant", "internal/telemetry"},
	"internal/server":                  {"internal/telemetry", "internal/stream"},
}

// skippedDirs are directory names the walk never enters, besides names that
// start with "." or "_".
var skippedDirs = []string{"bin", "dist", "testdata", "vendor"}

// TestPackageImportRules checks every non-test Go file under the module root
// against rules.
func TestPackageImportRules(t *testing.T) {
	root := moduleRoot(t)
	module := modulePath(t, root)
	imports := collectImports(t, root)
	if len(imports) == 0 {
		t.Fatal("found no non-test Go files under the module root")
	}
	for _, v := range violations(module, imports) {
		t.Error(v)
	}
}

// TestPackageImportRulesCatchViolation proves the checker reports a
// forbidden internal import, and only that.
func TestPackageImportRulesCatchViolation(t *testing.T) {
	const module = "example.com/mod"
	imports := map[string][]string{
		"internal/poller/poller.go": {
			"context",
			module + "/internal/stream",
			module + "/internal/telemetry",
			module + "/internal/modbus",
		},
		"internal/stream/table.go": {"fmt"},
	}
	want := []string{"internal/poller/poller.go: imports internal/modbus, not allowed for internal/poller"}
	if got := violations(module, imports); !slices.Equal(got, want) {
		t.Errorf("violations = %q, want %q", got, want)
	}
}

// TestPackageImportRulesCatchMissingRow proves a package with no row fails
// once, however many files it holds.
func TestPackageImportRulesCatchMissingRow(t *testing.T) {
	imports := map[string][]string{
		"internal/newpkg/a.go": nil,
		"internal/newpkg/b.go": {"fmt"},
	}
	want := []string{"package internal/newpkg has no import rule; add it to docs/specs/08-device-control.md and this table"}
	if got := violations("example.com/mod", imports); !slices.Equal(got, want) {
		t.Errorf("violations = %q, want %q", got, want)
	}
}

// violations checks imports, keyed by module-relative file path ("/"
// separated) with each file's import paths, against rules. It returns one
// message per package directory without a row and one per forbidden
// internal import, sorted.
func violations(module string, imports map[string][]string) []string {
	var out []string
	missing := map[string]bool{}
	for file, paths := range imports {
		dir := path.Dir(file)
		allowed, ok := rules[dir]
		if !ok {
			if !missing[dir] {
				missing[dir] = true
				out = append(out, fmt.Sprintf("package %s has no import rule; add it to docs/specs/08-device-control.md and this table", dir))
			}
			continue
		}
		for _, p := range paths {
			pkg, internal := strings.CutPrefix(p, module+"/")
			if !internal || slices.Contains(allowed, "*") || slices.Contains(allowed, pkg) {
				continue
			}
			out = append(out, fmt.Sprintf("%s: imports %s, not allowed for %s", file, pkg, dir))
		}
	}
	slices.Sort(out)
	return out
}

// moduleRoot walks up from the working directory to the directory holding
// go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("stat go.mod: %v", err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the working directory")
		}
		dir = parent
	}
}

// modulePath reads the module path from the module line of root's go.mod.
func modulePath(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}

// collectImports parses the imports of every non-test Go file under root,
// skipping hidden and underscore directories and skippedDirs, and returns
// them keyed by module-relative, "/" separated file path.
func collectImports(t *testing.T, root string) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	imports := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || slices.Contains(skippedDirs, name)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		paths := make([]string, 0, len(f.Imports))
		for _, spec := range f.Imports {
			ip, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: import %s: %w", rel, spec.Path.Value, err)
			}
			paths = append(paths, ip)
		}
		imports[filepath.ToSlash(rel)] = paths
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
	return imports
}
