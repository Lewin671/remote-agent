package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	daemonModulePrefix = "github.com/Lewin671/remote-agent/"
	daemonRootPkg      = daemonModulePrefix + "internal/daemon"
	daemonSubPrefix    = daemonRootPkg + "/"
)

type listedPkg struct {
	Dir          string   `json:"Dir"`
	ImportPath   string   `json:"ImportPath"`
	GoFiles      []string `json:"GoFiles"`
	Imports      []string `json:"Imports"`
	TestImports  []string `json:"TestImports"`
	XTestImports []string `json:"XTestImports"`
	Deps         []string `json:"Deps"`
}

func isForbiddenSubpackageImport(selfSubpkg, imp string) (string, bool) {
	if imp == daemonRootPkg {
		return "must not import parent package internal/daemon", true
	}
	if strings.HasPrefix(imp, daemonSubPrefix) {
		rest := strings.TrimPrefix(imp, daemonSubPrefix)
		targetSub := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			targetSub = rest[:i]
		}
		if targetSub != selfSubpkg {
			return fmt.Sprintf("must not import sibling daemon subpackage %q", targetSub), true
		}
	}
	forbiddenPrefixes := []struct {
		prefix string
		reason string
	}{
		{daemonModulePrefix + "internal/relay", "must not import internal/relay"},
		{daemonModulePrefix + "internal/server", "must not import internal/server"},
		{daemonModulePrefix + "cmd", "must not import cmd/..."},
		{daemonModulePrefix + "internal/codex", "must not import concrete CLI adapter internal/codex"},
		{daemonModulePrefix + "internal/claude", "must not import concrete CLI adapter internal/claude"},
		{daemonModulePrefix + "internal/antigravity", "must not import concrete CLI adapter internal/antigravity"},
	}
	for _, f := range forbiddenPrefixes {
		if imp == f.prefix || strings.HasPrefix(imp, f.prefix+"/") {
			return f.reason, true
		}
	}
	return "", false
}

func checkSubpackageImports(selfSubpkg string, directImports, transitiveDeps []string) []string {
	var errs []string
	seen := map[string]bool{}
	for _, imp := range directImports {
		if reason, bad := isForbiddenSubpackageImport(selfSubpkg, imp); bad {
			msg := fmt.Sprintf("subpackage %s directly imports %s (%s)", selfSubpkg, imp, reason)
			if !seen[msg] {
				seen[msg] = true
				errs = append(errs, msg)
			}
		}
	}
	for _, dep := range transitiveDeps {
		if reason, bad := isForbiddenSubpackageImport(selfSubpkg, dep); bad {
			msg := fmt.Sprintf("subpackage %s transitively depends on %s (%s)", selfSubpkg, dep, reason)
			if !seen[msg] {
				seen[msg] = true
				errs = append(errs, msg)
			}
		}
	}
	return errs
}

func checkSubpackageAST(selfSubpkg, filename string, f *ast.File) []string {
	var errs []string
	for _, spec := range f.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if reason, bad := isForbiddenSubpackageImport(selfSubpkg, imp); bad {
			errs = append(errs, fmt.Sprintf("%s imports %s (%s)", filename, imp, reason))
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := sel.Sel.Name
		if strings.HasPrefix(name, "Agent_AGENT_") && name != "Agent_AGENT_UNSPECIFIED" {
			errs = append(errs, fmt.Sprintf("%s references concrete CLI enum %s; keep CLI-specific behavior behind agent.Adapter or host interfaces", filename, name))
		}
		return true
	})
	return errs
}

func TestDaemonSubpackageDependencies(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", "./...")
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		t.Fatalf("go list -json ./...: %v\n%s", err, string(stderr))
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs []listedPkg
	for {
		var p listedPkg
		if err := dec.Decode(&p); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}

	foundSubs := map[string]bool{}
	fset := token.NewFileSet()
	for _, p := range pkgs {
		if !strings.HasPrefix(p.ImportPath, daemonSubPrefix) {
			continue
		}
		rest := strings.TrimPrefix(p.ImportPath, daemonSubPrefix)
		sub := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			sub = rest[:i]
		}
		foundSubs[sub] = true

		direct := make([]string, 0, len(p.Imports)+len(p.TestImports)+len(p.XTestImports))
		direct = append(direct, p.Imports...)
		direct = append(direct, p.TestImports...)
		direct = append(direct, p.XTestImports...)
		for _, msg := range checkSubpackageImports(sub, direct, p.Deps) {
			t.Error(msg)
		}

		for _, name := range p.GoFiles {
			path := filepath.Join(p.Dir, name)
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, msg := range checkSubpackageAST(sub, filepath.Join("internal/daemon", rest, name), f) {
				t.Error(msg)
			}
		}
	}

	for _, required := range []string{"schedules", "attachments", "settings"} {
		if !foundSubs[required] {
			t.Errorf("expected daemon feature subpackage %q to be checked, found %v", required, foundSubs)
		}
	}

	// Neutral shared leaf package internal/fsutil is explicitly allowed for
	// daemon feature subpackages and must itself depend only on stdlib so it
	// can never bridge state across sibling modules.
	fsutilCmd := exec.Command("go", "list", "-json", daemonModulePrefix+"internal/fsutil")
	fsutilOut, err := fsutilCmd.Output()
	if err != nil {
		t.Fatalf("go list internal/fsutil: %v", err)
	}
	var fsutilPkg listedPkg
	if err := json.Unmarshal(fsutilOut, &fsutilPkg); err != nil {
		t.Fatalf("decode internal/fsutil: %v", err)
	}
	for _, imp := range append(append([]string{}, fsutilPkg.Imports...), fsutilPkg.Deps...) {
		firstSeg, _, _ := strings.Cut(imp, "/")
		if strings.HasPrefix(imp, daemonModulePrefix) || strings.Contains(firstSeg, ".") {
			t.Errorf("neutral leaf package internal/fsutil must only import stdlib, found %s", imp)
		}
	}
}

func TestDaemonDependencyGuardRejectsViolations(t *testing.T) {
	importCases := []struct {
		name       string
		subpkg     string
		direct     []string
		transitive []string
		wantSubstr string
	}{
		{
			name:       "parent internal/daemon direct",
			subpkg:     "schedules",
			direct:     []string{daemonRootPkg},
			wantSubstr: "internal/daemon",
		},
		{
			name:       "sibling subpackage direct",
			subpkg:     "attachments",
			direct:     []string{daemonSubPrefix + "schedules"},
			wantSubstr: `sibling daemon subpackage "schedules"`,
		},
		{
			name:       "sibling subpackage transitive",
			subpkg:     "settings",
			transitive: []string{daemonSubPrefix + "attachments"},
			wantSubstr: `sibling daemon subpackage "attachments"`,
		},
		{
			name:       "internal/relay",
			subpkg:     "schedules",
			direct:     []string{daemonModulePrefix + "internal/relay"},
			wantSubstr: "internal/relay",
		},
		{
			name:       "internal/server",
			subpkg:     "attachments",
			transitive: []string{daemonModulePrefix + "internal/server/store"},
			wantSubstr: "internal/server",
		},
		{
			name:       "cmd package",
			subpkg:     "settings",
			direct:     []string{daemonModulePrefix + "cmd/remote-agent"},
			wantSubstr: "cmd/...",
		},
		{
			name:       "concrete codex adapter",
			subpkg:     "schedules",
			direct:     []string{daemonModulePrefix + "internal/codex"},
			wantSubstr: "internal/codex",
		},
		{
			name:       "concrete claude adapter",
			subpkg:     "attachments",
			direct:     []string{daemonModulePrefix + "internal/claude"},
			wantSubstr: "internal/claude",
		},
		{
			name:       "concrete antigravity adapter",
			subpkg:     "settings",
			direct:     []string{daemonModulePrefix + "internal/antigravity"},
			wantSubstr: "internal/antigravity",
		},
	}

	for _, tc := range importCases {
		t.Run(tc.name, func(t *testing.T) {
			errs := checkSubpackageImports(tc.subpkg, tc.direct, tc.transitive)
			if len(errs) == 0 {
				t.Fatalf("expected violation for %s, got none", tc.name)
			}
			if !slices.ContainsFunc(errs, func(s string) bool { return strings.Contains(s, tc.wantSubstr) }) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSubstr, errs)
			}
		})
	}

	t.Run("allowed imports pass", func(t *testing.T) {
		errs := checkSubpackageImports("settings",
			[]string{"context", daemonModulePrefix + "internal/agent", daemonSubPrefix + "settings/sub"},
			[]string{daemonModulePrefix + "gen/remoteagent/v1"},
		)
		if len(errs) != 0 {
			t.Fatalf("expected allowed imports to pass, got %v", errs)
		}
	})

	fset := token.NewFileSet()
	t.Run("AST rejects concrete CLI enum", func(t *testing.T) {
		src := `package settings
import pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
var _ = pb.Agent_AGENT_CLAUDE
`
		f, err := parser.ParseFile(fset, "bad.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		errs := checkSubpackageAST("settings", "bad.go", f)
		if len(errs) == 0 || !strings.Contains(errs[0], "Agent_AGENT_CLAUDE") {
			t.Fatalf("expected Agent_AGENT_CLAUDE rejection, got %v", errs)
		}
	})

	t.Run("AST allows Agent_AGENT_UNSPECIFIED", func(t *testing.T) {
		src := `package settings
import pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
var _ = pb.Agent_AGENT_UNSPECIFIED
`
		f, err := parser.ParseFile(fset, "ok.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if errs := checkSubpackageAST("settings", "ok.go", f); len(errs) != 0 {
			t.Fatalf("expected Agent_AGENT_UNSPECIFIED to be allowed, got %v", errs)
		}
	})
}
