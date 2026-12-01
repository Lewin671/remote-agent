// Package shared holds the sans-IO Go code that both the daemon (main module)
// and clientcore compile. This test is its only file at the root.
package shared

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/Lewin671/remote-agent/"

// allowed lists every external or standard library package a shared production
// file may import directly. A non-empty value restricts it to those shared
// packages. Anything that reads clocks, draws randomness, runs goroutines,
// locks, or does network/filesystem I/O stays out; see forbidden.
// io is allowed for its interfaces only (a caller-injected entropy Reader).
var allowed = map[string][]string{
	"bytes":                                           nil,
	"cmp":                                             nil,
	"encoding/binary":                                 nil,
	"encoding/hex":                                    nil,
	"encoding/json":                                   nil,
	"errors":                                          nil,
	"fmt":                                             nil,
	"io":                                              nil,
	"math":                                            nil,
	"math/bits":                                       nil,
	"reflect":                                         nil,
	"slices":                                          nil,
	"sort":                                            nil,
	"strconv":                                         nil,
	"strings":                                         nil,
	"unicode":                                         nil,
	"unicode/utf8":                                    nil,
	"crypto/aes":                                      nil,
	"crypto/cipher":                                   nil,
	"crypto/ed25519":                                  nil,
	"crypto/hkdf":                                     nil,
	"crypto/hmac":                                     nil,
	"crypto/sha256":                                   nil,
	"compress/flate":                                  {"shared/devicesec"},
	"google.golang.org/protobuf/encoding/protowire":   nil,
	"google.golang.org/protobuf/proto":                {"shared/devicesec", "shared/sessionproj"},
	"google.golang.org/protobuf/reflect/protoreflect": {"shared/devicesec"},
	module + "gen/remoteagent/v1":                     {"shared/devicesec", "shared/sessionproj"},
}

// forbidden documents why the sans-IO / ambient-authority candidates are excluded;
// the test also fails if one of them is ever added to allowed.
var forbidden = []string{
	"os", "os/exec", "path/filepath", "syscall", "time", "net", "regexp", "context",
	"sync", "sync/atomic", "unsafe",
	"crypto/rand", "crypto/ecdh", "crypto/hpke",
	"math/rand", "math/rand/v2", "math/big",
	"log", "log/slog", "runtime",
	"google.golang.org/protobuf/encoding/protojson",
	"google.golang.org/protobuf/encoding/prototext",
	module + "gen/remoteagent/v1/remoteagentv1connect",
}

// Packages that may appear in the transitive closure only behind a gateway.
// crypto/ed25519 imports crypto/rand for key generation, compress/flate is
// inflate-only, and protobuf-go reaches os/time via internal detrand/registry;
// shared code calls none of those ambient paths (see disallowedCalls).
var sensitive = []string{
	"crypto/rand", "math/rand", "math/rand/v2", "math/big",
	"time", "os", "os/exec", "syscall",
	"net", "regexp", "context",
	"crypto/ecdh", "crypto/hpke", "log", "log/slog",
}

// gateways may bring sensitive packages in; the value restricts the importer.
var gateways = map[string][]string{
	"crypto/ed25519":                                  nil,
	"compress/flate":                                  {"shared/devicesec"},
	"google.golang.org/protobuf/encoding/protowire":   nil,
	"google.golang.org/protobuf/proto":                {"shared/devicesec", "shared/sessionproj"},
	"google.golang.org/protobuf/reflect/protoreflect": {"shared/devicesec"},
	module + "gen/remoteagent/v1":                     {"shared/devicesec", "shared/sessionproj"},
}

// disallowedCalls read the process-global random source or allocate stateful
// writers even though their package is allowed.
var disallowedCalls = map[string][]string{
	"crypto/ed25519": {"GenerateKey"},
	"crypto/cipher":  {"NewGCMWithRandomNonce"},
	"compress/flate": {"NewWriter", "NewWriterDict"},
	"fmt":            {"Print", "Printf", "Println", "Scan", "Scanf", "Scanln"},
	"google.golang.org/protobuf/types/known/timestamppb": {"Now"},
}

func isNeverInClosure(imp string) bool {
	return imp == "net" ||
		strings.HasPrefix(imp, "net/") ||
		imp == "os/exec" ||
		imp == "crypto/ecdh" ||
		imp == "crypto/hpke" ||
		strings.HasPrefix(imp, "modernc.org/") ||
		strings.HasPrefix(imp, "github.com/pion/") ||
		strings.HasPrefix(imp, "connectrpc.com/") ||
		strings.HasPrefix(imp, module+"internal/") ||
		strings.HasPrefix(imp, module+"clientcore/") ||
		imp == module+"gen/remoteagent/v1/remoteagentv1connect"
}

func TestSharedImportsOnlyAllowedPackages(t *testing.T) {
	for _, p := range forbidden {
		if _, ok := allowed[p]; ok {
			t.Fatalf("%s is both allowed and forbidden", p)
		}
	}
	packages := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		dir := filepath.ToSlash(filepath.Join("shared", filepath.Dir(path)))
		packages[dir] = true
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		names := map[string]string{} // local name -> import path
		for _, spec := range f.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			if spec.Name != nil && spec.Name.Name == "." {
				t.Errorf("%s uses forbidden dot-import for %q", filepath.ToSlash(filepath.Join("shared", path)), imp)
			}
			if !importAllowed(allowed, dir, imp) {
				t.Errorf("%s imports %q", filepath.ToSlash(filepath.Join("shared", path)), imp)
			}
			name := imp[strings.LastIndex(imp, "/")+1:]
			if spec.Name != nil {
				name = spec.Name.Name
			}
			names[name] = imp
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok {
				for _, bad := range disallowedCalls[names[x.Name]] {
					if sel.Sel.Name == bad {
						t.Errorf("%s uses %s.%s, which reads the global random source", filepath.ToSlash(filepath.Join("shared", path)), names[x.Name], bad)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"shared/peerwire", "shared/linkcore", "shared/devicesec", "shared/sessionproj"} {
		if !packages[want] {
			t.Errorf("guard did not see %s", want)
		}
	}
}

// Transitive dependencies, for the host and for the wasm core: a sensitive
// package may be reachable only through a gateway, and network/DB/WebRTC/Connect
// packages may never appear anywhere in the closure.
func TestSharedTransitiveDependenciesPassOnlyThroughGateways(t *testing.T) {
	for _, target := range [][]string{nil, {"GOOS=js", "GOARCH=wasm"}} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}\t{{join .Imports \" \"}}", "./...")
		cmd.Env = append(os.Environ(), target...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list %v: %v", target, err)
		}
		graph := map[string][]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			pkg, imports, _ := strings.Cut(line, "\t")
			graph[pkg] = strings.Fields(imports)
			for _, imp := range graph[pkg] {
				if isNeverInClosure(imp) {
					t.Errorf("%v: %s imports forbidden closure package %s", target, pkg, imp)
				}
			}
		}
		// Walk from every shared package without entering permitted gateways.
		type step struct{ pkg, via string }
		var queue []step
		seen := map[string]bool{}
		for pkg := range graph {
			if strings.HasPrefix(pkg, module+"shared/") {
				queue = append(queue, step{pkg, pkg})
				seen[pkg] = true
			}
		}
		for len(queue) > 0 {
			s := queue[0]
			queue = queue[1:]
			importer := strings.TrimPrefix(s.pkg, module)
			for _, imp := range graph[s.pkg] {
				if seen[imp] {
					continue
				}
				if _, gate := gateways[imp]; gate && strings.HasPrefix(s.pkg, module+"shared/") && importAllowed(gateways, importer, imp) {
					continue
				}
				// Go's FIPS crypto core (DRBG, entropy) sits under every allowed
				// crypto package and reaches os/time through crypto/internal/sysrand.
				// Shared code cannot import it; disallowedCalls blocks the APIs
				// that would draw from it.
				if strings.HasPrefix(imp, "crypto/internal/") || (s.pkg == "fmt" && imp == "os") {
					continue
				}
				seen[imp] = true
				queue = append(queue, step{imp, s.via})
				for _, bad := range sensitive {
					if imp == bad {
						t.Errorf("%v: %s reaches %s via %s, not through a gateway", target, s.via, imp, s.pkg)
					}
				}
				if strings.HasPrefix(imp, module) && !strings.HasPrefix(imp, module+"shared/") {
					t.Errorf("%v: %s reaches %s", target, s.via, imp)
				}
			}
		}
	}
}

func importAllowed(list map[string][]string, dir, imp string) bool {
	if strings.HasPrefix(imp, module+"shared/") {
		return true
	}
	only, ok := list[imp]
	if !ok {
		return false
	}
	if len(only) == 0 {
		return true
	}
	for _, d := range only {
		if dir == d || strings.HasPrefix(dir, d+"/") {
			return true
		}
	}
	return false
}
