package daemon

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestAdapterBoundary ensures daemon production files depend only on
// internal/agent rather than concrete CLI packages or per-CLI enum branches;
// registry.go is the sole assembly point that wires RegisteredAgents.
func TestAdapterBoundary(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	const internalPrefix = "github.com/Lewin671/remote-agent/internal/"
	sharedRegistryImports := map[string]bool{
		internalPrefix + "agent":      true,
		internalPrefix + "usagestats": true,
	}

	fset := token.NewFileSet()
	regFile, err := parser.ParseFile(fset, "registry.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse registry.go: %v", err)
	}
	var forbiddenImports []string
	for _, imp := range regFile.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("registry.go: unquote import %s: %v", imp.Path.Value, err)
		}
		if strings.HasPrefix(path, internalPrefix) && !sharedRegistryImports[path] {
			forbiddenImports = append(forbiddenImports, path)
		}
	}
	if len(forbiddenImports) != len(RegisteredAgents) {
		t.Fatalf("derived %d concrete CLI imports %v from registry.go, want %d matching RegisteredAgents", len(forbiddenImports), forbiddenImports, len(RegisteredAgents))
	}

	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		if name == "registry.go" {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: unquote import %s: %v", name, imp.Path.Value, err)
			}
			for _, bad := range forbiddenImports {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					pos := fset.Position(imp.Pos())
					t.Errorf("%s:%d: forbidden concrete CLI import %q outside registry.go", pos.Filename, pos.Line, path)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if ok && strings.HasPrefix(id.Name, "Agent_AGENT_") && id.Name != "Agent_AGENT_UNSPECIFIED" {
				pos := fset.Position(id.Pos())
				t.Errorf("%s:%d: forbidden concrete CLI branch %s outside registry.go", pos.Filename, pos.Line, id.Name)
			}
			return true
		})
	}
	if checked < 5 {
		t.Fatalf("expected to inspect daemon production files, checked %d", checked)
	}
}
