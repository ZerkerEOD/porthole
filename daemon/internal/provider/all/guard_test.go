package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// Code shared by every provider must not name one: it asks the Provider
// interface or its capabilities. This test fails when a provider's name
// appears as a string in the session registry, the server or the command
// line, where a new provider would then need its own branch.
func TestSharedCodeNamesNoProvider(t *testing.T) {
	// Files allowed to name a provider, with the reason.
	allowed := map[string]string{
		"internal/core/accounts.go": "the account view has two keys older than the provider layer",
	}
	names := map[string]bool{}
	for _, p := range provider.All() {
		names[p.Name()] = true
	}
	if len(names) == 0 {
		t.Fatal("no providers registered")
	}
	root := filepath.Join("..", "..", "..")
	used := map[string]bool{}
	for _, dir := range []string{"internal/core", "internal/server", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				// "claude" and key prefixes such as "claude:".
				if !names[strings.TrimSuffix(val, ":")] {
					return true
				}
				if _, ok := allowed[rel]; ok {
					used[rel] = true
					return true
				}
				t.Errorf("%s names the provider %q; use the Provider interface or provider.Caps", fset.Position(lit.Pos()), val)
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel := range allowed {
		if !used[rel] {
			t.Errorf("%s no longer names a provider; remove it from the allowed list", rel)
		}
	}
}
