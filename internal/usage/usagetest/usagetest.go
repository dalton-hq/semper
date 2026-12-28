// Package usagetest ties a tool's declared routes to the routes in its code
// (DECISIONS 183): every route string in a package's code must be a declared
// route or the start of one, and every declared route must start with a
// string in the code. A new route with no declaration fails its package's
// tests.
package usagetest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/usage"
)

// Files parses the Go files of the package in dir, not its tests.
func Files(t *testing.T, dir string) []*ast.File {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var out []*ast.File
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

// RouteLiterals returns the string literals in the code of the package in dir
// (not its tests) that start with one of prefixes, such as "/v1/".
func RouteLiterals(t *testing.T, dir string, prefixes ...string) []string {
	t.Helper()
	seen := map[string]bool{}
	for _, f := range Files(t, dir) {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			v, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, p := range prefixes {
				if v == strings.TrimSuffix(p, "/") || strings.HasPrefix(v, p) {
					seen[v] = true
				}
			}
			return true
		})
	}
	return slices.Sorted(func(yield func(string) bool) {
		for k := range seen {
			if !yield(k) {
				return
			}
		}
	})
}

// Path is a declared route's path: "GET /v1/runs/{id}" is "/v1/runs/{id}".
func Path(route string) string {
	_, p, _ := strings.Cut(route, " ")
	return p
}

// fixed is a route path up to its first {name}: "/v1/runs/{id}" is "/v1/runs/".
func fixed(path string) string {
	if i := strings.Index(path, "{"); i >= 0 {
		return path[:i]
	}
	return path
}

// CheckRoutes fails t when the routes in the code of the package in dir and
// the routes tool declares disagree. extra are route strings built elsewhere
// (a constant in another package) that the tool's code uses.
func CheckRoutes(t *testing.T, dir string, tool usage.Tool, prefixes []string, extra ...string) {
	t.Helper()
	code := append(RouteLiterals(t, dir, prefixes...), extra...)
	if len(code) == 0 {
		t.Fatalf("found no routes in %s: the scan is broken", dir)
	}
	var declared []string
	for k := range tool.Keys() {
		if p := Path(k); strings.HasPrefix(p, "/") {
			declared = append(declared, p)
		}
	}
	for _, c := range code {
		if !slices.ContainsFunc(declared, func(d string) bool { return d == c || strings.HasPrefix(d, c) && strings.HasSuffix(c, "/") }) {
			t.Errorf("%s calls %q, and no route in %s's Usage starts with it", dir, c, tool.ID)
		}
	}
	for _, d := range declared {
		if !slices.ContainsFunc(code, func(c string) bool {
			return c == d || fixed(d) == c || strings.HasPrefix(fixed(d), c) && strings.HasSuffix(c, "/")
		}) {
			t.Errorf("%s's Usage declares %q, and the code in %s has no such route", tool.ID, d, dir)
		}
	}
}
