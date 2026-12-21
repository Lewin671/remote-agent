package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The relay only forwards and stores ciphertext (AGENTS.md, docs/scope.md §4).
// These rules keep content keys and decryption out of the server's production
// code; tests may simulate clients freely.

// forbiddenServerImports hold content keys or client/daemon state.
var forbiddenServerImports = []string{
	"github.com/Lewin671/remote-agent/internal/deviceauth",
	"github.com/Lewin671/remote-agent/internal/daemon",
	"github.com/Lewin671/remote-agent/internal/relay",
	"github.com/Lewin671/remote-agent/internal/remoteclient",
	"github.com/Lewin671/remote-agent/clientcore",
}

// allowedE2E lists the e2e helpers the server may call: identities, header
// checks and signature verification. Adding one is a deliberate review that
// it neither derives a content key nor opens a sealed body.
var allowedE2E = map[string]bool{
	"AccountDeletionMessage": true,
	"AccountID":              true,
	"DeviceID":               true,
	"Expect":                 true,
	"VerifyLogin":            true,
	"VerifyPairApproval":     true,
	"VerifyRegistration":     true,
	"Version":                true,
	"VersionPQ":              true,
}

// forbiddenDevicesecPrefixes name devicesec helpers that decrypt, derive
// content or purpose keys, or build key grants.
var forbiddenDevicesecPrefixes = []string{"Open", "Derive", "HPKEOpen", "BuildGrant"}

func TestServerNeverHandlesContentKeys(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		problems = append(problems, serverPrivacyProblems(t, name)...)
	}
	if checked == 0 {
		t.Fatal("no production files checked")
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// The server binary must not pull those packages in transitively either.
func TestServerBinaryAvoidsContentKeyPackages(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../../cmd/remote-agent-server").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, bad := range forbiddenServerImports {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("remote-agent-server depends on %s", dep)
			}
		}
	}
}

func serverPrivacyProblems(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	aliases := map[string]string{} // local name -> "e2e" | "devicesec"
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range forbiddenServerImports {
			if path == bad || strings.HasPrefix(path, bad+"/") {
				problems = append(problems, name+": imports "+path)
			}
		}
		var kind string
		switch path {
		case "github.com/Lewin671/remote-agent/internal/e2e":
			kind = "e2e"
		case "github.com/Lewin671/remote-agent/shared/devicesec":
			kind = "devicesec"
		default:
			continue
		}
		local := kind
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == "_" || local == "." {
			problems = append(problems, name+": imports "+path+" as "+local)
			continue
		}
		aliases[local] = kind
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch aliases[id.Name] {
		case "e2e":
			if !allowedE2E[sel.Sel.Name] {
				problems = append(problems, name+": uses e2e."+sel.Sel.Name)
			}
		case "devicesec":
			for _, prefix := range forbiddenDevicesecPrefixes {
				if strings.HasPrefix(sel.Sel.Name, prefix) {
					problems = append(problems, name+": uses devicesec."+sel.Sel.Name)
				}
			}
		}
		return true
	})
	return problems
}
