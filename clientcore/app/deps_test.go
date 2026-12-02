package app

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

// The wasm core is strictly sans-IO (architecture.md §5): network, filesystem,
// wall clocks, ambient random sources, goroutine/lock primitives, SQLite,
// WebRTC, ConnectRPC, and daemon internal packages stay out of clientcore and
// shared. Pure standard computation packages and official protobuf-go runtime /
// generated schemas are permitted as controlled gateways.
func TestCoreWasmDependencies(t *testing.T) {
	const coreModule = "github.com/Lewin671/remote-agent/"

	// Never allowed anywhere in the ./cmd/corewasm transitive closure.
	isNeverInWasmClosure := func(imp string) bool {
		return imp == "net" ||
			strings.HasPrefix(imp, "net/") ||
			imp == "os/exec" ||
			imp == "regexp" ||
			imp == "context" ||
			imp == "crypto/ecdh" ||
			imp == "crypto/hpke" ||
			imp == "log" ||
			imp == "log/slog" ||
			imp == "google.golang.org/protobuf/encoding/protojson" ||
			strings.HasPrefix(imp, "golang.org/x/sync/") ||
			strings.HasPrefix(imp, "modernc.org/") ||
			strings.HasPrefix(imp, "github.com/pion/") ||
			strings.HasPrefix(imp, "connectrpc.com/") ||
			strings.HasPrefix(imp, coreModule+"internal") ||
			imp == coreModule+"gen/remoteagent/v1/remoteagentv1connect"
	}

	// Direct imports forbidden in non-test clientcore/** (excluding the thin
	// cmd/corewasm JS bridge) and shared/** packages.
	directForbidden := map[string]bool{
		"os": true, "os/exec": true, "path/filepath": true, "syscall": true, "time": true,
		"net": true, "regexp": true, "context": true,
		"sync": true, "sync/atomic": true, "unsafe": true,
		"crypto/rand": true, "crypto/ecdh": true, "crypto/hpke": true,
		"math/rand": true, "math/rand/v2": true, "math/big": true,
		"log": true, "log/slog": true, "runtime": true,
		coreModule + "gen/remoteagent/v1/remoteagentv1connect": true,
	}

	// Ambient/sensitive packages that clientcore/shared may only reach behind
	// explicit gateways in the transitive closure.
	closureSensitive := map[string]bool{
		"os": true, "path/filepath": true, "time": true, "syscall": true,
		"crypto/rand": true, "math/rand": true, "math/rand/v2": true, "math/big": true,
	}

	ed25519Gateways := map[string]bool{
		coreModule + "shared/peerwire":  true,
		coreModule + "shared/devicesec": true,
	}
	flateGateways := map[string]bool{
		coreModule + "shared/devicesec": true,
	}
	timeGateways := map[string]bool{
		coreModule + "clientcore/domain/schedule": true,
	}
	syncGateways := map[string]bool{
		coreModule + "clientcore/corebind": true,
	}
	protoGateways := map[string]bool{
		"google.golang.org/protobuf/proto":                   true,
		"google.golang.org/protobuf/reflect/protoreflect":    true,
		"google.golang.org/protobuf/runtime/protoimpl":       true,
		"google.golang.org/protobuf/runtime/protoiface":      true,
		"google.golang.org/protobuf/encoding/protowire":      true,
		"google.golang.org/protobuf/types/known/timestamppb": true,
		coreModule + "gen/remoteagent/v1":                    true,
		coreModule + "gen/remoteagent/core/v1":               true,
	}
	isCoreSansIOPkg := func(pkg string) bool {
		if pkg == coreModule+"clientcore/cmd/corewasm" {
			return false
		}
		return strings.HasPrefix(pkg, coreModule+"clientcore/") || strings.HasPrefix(pkg, coreModule+"shared/")
	}
	isDisallowedDirectImport := func(imp string) bool {
		return directForbidden[imp] ||
			strings.HasPrefix(imp, "os/") ||
			strings.HasPrefix(imp, "syscall/") ||
			strings.HasPrefix(imp, "golang.org/x/sync/") ||
			(strings.HasPrefix(imp, "google.golang.org/protobuf/") && !protoGateways[imp]) ||
			isNeverInWasmClosure(imp)
	}

	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}\t{{join .Imports \" \"}}", "./cmd/corewasm")
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	graph := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pkg, imports, _ := strings.Cut(line, "\t")
		graph[pkg] = strings.Fields(imports)
	}

	edImporters := map[string]bool{}
	flateImporters := map[string]bool{}
	for pkg, imports := range graph {
		for _, imp := range imports {
			if imp == "crypto/ed25519" {
				edImporters[pkg] = true
				if !ed25519Gateways[pkg] {
					t.Errorf("%s imports crypto/ed25519; only shared/peerwire and shared/devicesec may import it", pkg)
				}
			}
			if imp == "compress/flate" {
				if flateGateways[pkg] {
					flateImporters[pkg] = true
				} else if pkg != "compress/gzip" {
					t.Errorf("%s imports compress/flate; only shared/devicesec (and protobuf's compress/gzip) may import it", pkg)
				}
			}
			if isNeverInWasmClosure(imp) {
				t.Errorf("core wasm dependency %s imports forbidden package %s", pkg, imp)
			}
			if isCoreSansIOPkg(pkg) {
				if imp == "time" && timeGateways[pkg] {
					continue
				}
				if imp == "sync" && syncGateways[pkg] {
					continue
				}
				if isDisallowedDirectImport(imp) {
					t.Errorf("%s directly imports forbidden package %s", pkg, imp)
				}
			}
		}
	}
	for gw := range ed25519Gateways {
		if !edImporters[gw] {
			t.Fatalf("expected %s to import crypto/ed25519 in wasm build graph", gw)
		}
	}
	for gw := range flateGateways {
		if !flateImporters[gw] {
			t.Fatalf("expected %s to import compress/flate in wasm build graph", gw)
		}
	}

	// BFS every sans-IO clientcore/shared package in the wasm build without skipping crypto/internal/*.
	// Only five exact gateway boundaries are exempted from closureSensitive:
	//   1) shared/peerwire or shared/devicesec -> crypto/ed25519 (verified/seeded only; GenerateKey forbidden),
	//   2) shared/devicesec -> compress/flate (inflate-only; NewWriter forbidden),
	//   3) clientcore/domain/schedule -> time (pure calendar arithmetic; wall-clock/timer calls forbidden),
	//   4) crypto/internal/sysrand -> os, time (reached under Go 1.26 FIPS AES/HMAC/SHA256),
	//   5) exact protoGateways (proto, protoreflect, protoimpl, protoiface, protowire, timestamppb, gen/remoteagent/{v1,core/v1}).
	type step struct{ pkg, via string }
	var queue []step
	seen := map[string]bool{}
	for pkg := range graph {
		if isCoreSansIOPkg(pkg) {
			queue = append(queue, step{pkg, pkg})
			seen[pkg] = true
		}
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, imp := range graph[s.pkg] {
			if ed25519Gateways[s.pkg] && imp == "crypto/ed25519" {
				continue
			}
			if flateGateways[s.pkg] && imp == "compress/flate" {
				continue
			}
			if timeGateways[s.pkg] && imp == "time" {
				continue
			}
			if protoGateways[imp] {
				continue
			}
			if (s.pkg == "crypto/internal/sysrand" && (imp == "os" || imp == "time")) ||
				(s.pkg == "fmt" && imp == "os") {
				continue
			}
			if closureSensitive[imp] || strings.HasPrefix(imp, "os/") || isNeverInWasmClosure(imp) {
				t.Errorf("core wasm %s reaches %s via %s outside permitted gateways", s.via, imp, s.pkg)
			}
			if seen[imp] {
				continue
			}
			seen[imp] = true
			queue = append(queue, step{imp, s.via})
		}
	}
}

// TestClientcoreNonTestImportsAndCalls enforces sans-IO import and ambient-RNG /
// wall-clock call bans across all non-test production Go files in clientcore
// (including gomobile-only files not compiled under GOOS=js).
func TestClientcoreNonTestImportsAndCalls(t *testing.T) {
	const coreModule = "github.com/Lewin671/remote-agent/"
	forbidden := map[string]bool{
		"os": true, "os/exec": true, "path/filepath": true, "syscall": true, "time": true,
		"net": true, "regexp": true, "context": true,
		"sync": true, "sync/atomic": true, "unsafe": true,
		"crypto/rand": true, "crypto/ecdh": true, "crypto/hpke": true,
		"math/rand": true, "math/rand/v2": true, "math/big": true,
		"log": true, "log/slog": true, "runtime": true,
		coreModule + "gen/remoteagent/v1/remoteagentv1connect": true,
	}
	allowedProtoImports := map[string]bool{
		"google.golang.org/protobuf/proto":                   true,
		"google.golang.org/protobuf/reflect/protoreflect":    true,
		"google.golang.org/protobuf/runtime/protoimpl":       true,
		"google.golang.org/protobuf/runtime/protoiface":      true,
		"google.golang.org/protobuf/encoding/protowire":      true,
		"google.golang.org/protobuf/types/known/timestamppb": true,
	}
	disallowedCalls := map[string][]string{
		"crypto/ed25519": {"GenerateKey"},
		"crypto/cipher":  {"NewGCMWithRandomNonce"},
		"compress/flate": {"NewWriter", "NewWriterDict"},
		"fmt":            {"Print", "Printf", "Println", "Scan", "Scanf", "Scanln"},
		"time":           {"Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker"},
		"google.golang.org/protobuf/types/known/timestamppb": {"Now"},
	}

	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		slash := filepath.ToSlash(path)
		if strings.HasPrefix(slash, "../cmd/corewasm/") || strings.HasPrefix(slash, "../internal/test/") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		names := map[string]string{}
		for _, spec := range f.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			if spec.Name != nil && spec.Name.Name == "." {
				t.Errorf("%s uses forbidden dot-import for %q", slash, imp)
			}
			allowedGateway := (imp == "time" || imp == "time/tzdata") && strings.HasPrefix(slash, "../domain/schedule/") ||
				imp == "crypto/ecdh" && slash == "../corebind/crypto.go" ||
				imp == "sync" && slash == "../corebind/core.go"
			if !allowedGateway && (forbidden[imp] ||
				strings.HasPrefix(imp, "os/") ||
				strings.HasPrefix(imp, "net/") ||
				strings.HasPrefix(imp, "syscall/") ||
				strings.HasPrefix(imp, "golang.org/x/sync/") ||
				(strings.HasPrefix(imp, "google.golang.org/protobuf/") && !allowedProtoImports[imp]) ||
				strings.HasPrefix(imp, coreModule+"internal/") ||
				strings.HasPrefix(imp, coreModule+"clientcore/internal/test")) {
				t.Errorf("%s imports forbidden package %q", slash, imp)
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
						t.Errorf("%s uses %s.%s, which reads the global random source", slash, names[x.Name], bad)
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
}

// The direct-path engine is sans-IO (architecture.md, 分层): it imports only
// shared code, domain rules and pure standard packages that neither read clocks,
// draw randomness, start goroutines, nor log.
func TestTransportImports(t *testing.T) {
	const module = "github.com/Lewin671/remote-agent/"
	std := map[string]bool{
		"bytes": true, "cmp": true, "errors": true, "fmt": true,
		"math": true, "slices": true, "sort": true, "strconv": true,
		"strings": true, "unicode/utf8": true,
	}
	cmd := exec.Command("go", "list", "-f", "{{join .Imports \" \"}}", "./transport/...")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if !std[dep] && !strings.HasPrefix(dep, module+"shared/") && !strings.HasPrefix(dep, module+"clientcore/domain/") {
			t.Errorf("clientcore/transport imports %s", dep)
		}
	}
}

// Core layers depend only downward: app → screens → sync / transport →
// domain → wire (architecture.md, 分层). transport sits beside sync: sync and
// app may use it, it uses neither. Deps covers non-test imports only, so tests
// may still reach across layers.
func TestCoreLayerDependencies(t *testing.T) {
	const core = "github.com/Lewin671/remote-agent/clientcore/"
	forbidden := map[string][]string{
		"sync":      {"screens", "app", "text"},
		"transport": {"sync", "screens", "app", "text"},
		"security":  {"sync", "transport", "screens", "app", "text"},
		"domain":    {"security", "sync", "transport", "screens", "app"},
		"screens":   {"app"},
	}
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Deps \" \"}}", "./...")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	inLayer := func(pkg, layer string) bool {
		return pkg == core+layer || strings.HasPrefix(pkg, core+layer+"/")
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := fields[0]
		for layer, banned := range forbidden {
			if !inLayer(pkg, layer) {
				continue
			}
			for _, dep := range fields[1:] {
				for _, upper := range banned {
					if inLayer(dep, upper) {
						t.Errorf("%s depends on %s", strings.TrimPrefix(pkg, core), strings.TrimPrefix(dep, core))
					}
				}
			}
		}
	}
}
