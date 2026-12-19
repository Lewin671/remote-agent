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

	isAllowedCirclPkg := func(imp string) bool {
		return imp == "github.com/cloudflare/circl/sign/mldsa/mldsa65" ||
			imp == "github.com/cloudflare/circl/sign/mldsa/mldsa65/internal" ||
			imp == "github.com/cloudflare/circl/sign" ||
			imp == "github.com/cloudflare/circl/sign/internal/dilithium" ||
			strings.HasPrefix(imp, "github.com/cloudflare/circl/sign/internal/dilithium/") ||
			imp == "github.com/cloudflare/circl/sign/mldsa/internal/common" ||
			strings.HasPrefix(imp, "github.com/cloudflare/circl/sign/mldsa/internal/common/") ||
			imp == "github.com/cloudflare/circl/internal/sha3" ||
			imp == "github.com/cloudflare/circl/simd/keccakf1600"
	}

	// Never allowed anywhere in core transitive closures (wasm or native).
	isNeverInCoreClosure := func(imp string) bool {
		return imp == "net" ||
			strings.HasPrefix(imp, "net/") ||
			imp == "os/exec" ||
			imp == "regexp" ||
			imp == "context" ||
			imp == "crypto/tls" ||
			imp == "crypto/x509" ||
			imp == "database/sql" ||
			strings.HasPrefix(imp, "database/") ||
			imp == "plugin" ||
			imp == "testing" ||
			imp == "time/tzdata" ||
			imp == "log" ||
			strings.HasPrefix(imp, "log/") ||
			strings.HasPrefix(imp, "runtime/") ||
			imp == "google.golang.org/protobuf/encoding/protojson" ||
			strings.HasPrefix(imp, "golang.org/x/sync/") ||
			strings.HasPrefix(imp, "modernc.org/") ||
			strings.HasPrefix(imp, "github.com/pion/") ||
			strings.HasPrefix(imp, "connectrpc.com/") ||
			(strings.HasPrefix(imp, "github.com/cloudflare/circl/") && !isAllowedCirclPkg(imp)) ||
			strings.HasPrefix(imp, coreModule+"internal") ||
			imp == coreModule+"gen/remoteagent/v1/remoteagentv1connect"
	}

	// Direct imports forbidden in non-test clientcore/** (excluding the thin
	// cmd/corewasm JS bridge) and shared/** packages.
	directForbidden := map[string]bool{
		"os": true, "os/exec": true, "path/filepath": true, "syscall": true, "time": true, "time/tzdata": true,
		"net": true, "regexp": true, "context": true, "reflect": true,
		"sync": true, "sync/atomic": true, "unsafe": true,
		"crypto/rand": true, "crypto/ecdh": true, "crypto/hpke": true, "crypto/mlkem": true,
		"crypto/tls": true, "crypto/x509": true,
		"database/sql": true, "embed": true, "plugin": true, "testing": true,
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
		coreModule + "shared/devicesec":    true,
		coreModule + "clientcore/security": true,
	}
	timeGateways := map[string]bool{
		coreModule + "clientcore/domain/schedule": true,
	}
	syncGateways := map[string]bool{
		coreModule + "clientcore/corebind": true,
	}
	ecdhGateways := map[string]bool{
		coreModule + "clientcore/corebind": true,
	}
	circlGateways := map[string]bool{
		coreModule + "clientcore/pqverify": true,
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
			strings.HasPrefix(imp, "runtime/") ||
			strings.HasPrefix(imp, "golang.org/x/sync/") ||
			(strings.HasPrefix(imp, "google.golang.org/protobuf/") && !protoGateways[imp]) ||
			isNeverInCoreClosure(imp)
	}

	checkClosure := func(t *testing.T, label string, envExtra []string, targets []string, allowNativeCorebind bool) {
		t.Helper()
		args := append([]string{"list", "-deps", "-f", "{{.ImportPath}}\t{{join .Imports \" \"}}"}, targets...)
		cmd := exec.Command("go", args...)
		cmd.Dir = ".."
		if len(envExtra) > 0 {
			cmd.Env = append(os.Environ(), envExtra...)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s go list: %v", label, err)
		}
		graph := map[string][]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			pkg, imports, _ := strings.Cut(line, "\t")
			graph[pkg] = strings.Fields(imports)
		}

		edImporters := map[string]bool{}
		flateImporters := map[string]bool{}
		circlImporters := map[string]bool{}
		for pkg, imports := range graph {
			for _, imp := range imports {
				if imp == "crypto/ed25519" {
					edImporters[pkg] = true
					if !ed25519Gateways[pkg] && !(allowNativeCorebind && ecdhGateways[pkg]) {
						t.Errorf("%s: %s imports crypto/ed25519; only shared/peerwire and shared/devicesec (and native corebind) may import it", label, pkg)
					}
				}
				if imp == "compress/flate" {
					if flateGateways[pkg] {
						flateImporters[pkg] = true
					} else if pkg != "compress/gzip" {
						t.Errorf("%s: %s imports compress/flate; only shared/devicesec, clientcore/security (and protobuf's compress/gzip) may import it", label, pkg)
					}
				}
				if imp == "crypto/ecdh" {
					if !ecdhGateways[pkg] && pkg != "crypto/hpke" {
						t.Errorf("%s: %s imports crypto/ecdh outside permitted corebind/hpke gateway", label, pkg)
					}
				}
				if imp == "crypto/hpke" || imp == "crypto/mlkem" {
					if !ecdhGateways[pkg] && pkg != "crypto/hpke" {
						t.Errorf("%s: %s imports %s outside permitted corebind gateway", label, pkg, imp)
					}
				}
				if imp == "github.com/cloudflare/circl/sign/mldsa/mldsa65" {
					circlImporters[pkg] = true
					if !circlGateways[pkg] {
						t.Errorf("%s: %s imports mldsa65 outside permitted clientcore/pqverify gateway", label, pkg)
					}
				}
				if isNeverInCoreClosure(imp) {
					t.Errorf("%s dependency %s imports forbidden package %s", label, pkg, imp)
				}
				if isCoreSansIOPkg(pkg) {
					if imp == "time" && timeGateways[pkg] {
						continue
					}
					if imp == "sync" && syncGateways[pkg] {
						continue
					}
					if (imp == "crypto/ecdh" || imp == "crypto/hpke" || imp == "crypto/mlkem") && ecdhGateways[pkg] {
						continue
					}
					if isDisallowedDirectImport(imp) {
						t.Errorf("%s: %s directly imports forbidden package %s", label, pkg, imp)
					}
				}
			}
		}
		for gw := range ed25519Gateways {
			if !edImporters[gw] {
				t.Fatalf("%s: expected %s to import crypto/ed25519 in build graph", label, gw)
			}
		}
		if !flateImporters[coreModule+"shared/devicesec"] {
			t.Fatalf("%s: expected shared/devicesec to import compress/flate in build graph", label)
		}
		for gw := range circlGateways {
			if !circlImporters[gw] {
				t.Fatalf("%s: expected %s to import mldsa65 in build graph", label, gw)
			}
		}

		// BFS every sans-IO clientcore/shared package without skipping crypto/internal/*.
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
				if (ed25519Gateways[s.pkg] || (allowNativeCorebind && ecdhGateways[s.pkg])) && imp == "crypto/ed25519" {
					continue
				}
				if flateGateways[s.pkg] && imp == "compress/flate" {
					continue
				}
				if timeGateways[s.pkg] && imp == "time" {
					continue
				}
				if ecdhGateways[s.pkg] && (imp == "crypto/ecdh" || imp == "crypto/hpke" || imp == "crypto/mlkem") {
					continue
				}
				if circlGateways[s.pkg] && imp == "github.com/cloudflare/circl/sign/mldsa/mldsa65" {
					continue
				}
				if protoGateways[imp] {
					continue
				}
				if (s.pkg == "crypto/internal/sysrand" && (imp == "os" || imp == "time" || imp == "syscall")) ||
					(s.pkg == "fmt" && imp == "os") ||
					(s.pkg == "crypto/internal/fips140deps/time" && imp == "time") ||
					(allowNativeCorebind && ((s.pkg == "internal/syscall/unix" && imp == "syscall") ||
						(s.pkg == "time" && imp == "syscall"))) {
					continue
				}
				if closureSensitive[imp] || strings.HasPrefix(imp, "os/") || isNeverInCoreClosure(imp) {
					t.Errorf("%s %s reaches %s via %s outside permitted gateways", label, s.via, imp, s.pkg)
				}
				if seen[imp] {
					continue
				}
				seen[imp] = true
				queue = append(queue, step{imp, s.via})
			}
		}
	}

	t.Run("wasm", func(t *testing.T) {
		checkClosure(t, "core wasm", []string{"GOOS=js", "GOARCH=wasm"}, []string{"./cmd/corewasm"}, false)
	})
	t.Run("native", func(t *testing.T) {
		checkClosure(t, "core native", nil, []string{"./corebind", "./app", "./sync", "./transport", "./security", "./screens", "./domain/...", "./text"}, true)
	})
	t.Run("android", func(t *testing.T) {
		checkClosure(t, "core android", []string{"GOOS=android", "GOARCH=arm64", "CGO_ENABLED=0"}, []string{"./corebind"}, true)
	})
	t.Run("ios", func(t *testing.T) {
		checkClosure(t, "core ios", []string{"GOOS=ios", "GOARCH=arm64", "CGO_ENABLED=0"}, []string{"./corebind"}, true)
	})
}

// checkSansIOFile checks a single non-test Go AST from clientcore/ or shared/
// against sans-IO import, call, and language-primitive bans.
func checkSansIOFile(slash string, f *ast.File) []string {
	const coreModule = "github.com/Lewin671/remote-agent/"
	forbidden := map[string]bool{
		"os": true, "os/exec": true, "path/filepath": true, "syscall": true, "time": true, "time/tzdata": true,
		"net": true, "regexp": true, "context": true, "reflect": true,
		"sync": true, "sync/atomic": true, "unsafe": true,
		"crypto/rand": true, "crypto/ecdh": true, "crypto/hpke": true, "crypto/mlkem": true,
		"crypto/tls": true, "crypto/x509": true,
		"database/sql": true, "embed": true, "plugin": true, "testing": true,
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
		"crypto/ed25519":                                  {"GenerateKey"},
		"crypto/cipher":                                   {"NewGCMWithRandomNonce"},
		"compress/flate":                                  {"NewWriter", "NewWriterDict"},
		"github.com/cloudflare/circl/sign/mldsa/mldsa65":  {"GenerateKey"},
		"fmt":                                             {"Print", "Printf", "Println", "Scan", "Scanf", "Scanln"},
		"time":                                            {"Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker", "Local", "LoadLocation"},
		"google.golang.org/protobuf/types/known/timestamppb": {"Now"},
	}
	disallowedReasons := map[string]string{
		"crypto/ed25519":                                  "reads the global random source",
		"crypto/cipher":                                   "reads the global random source",
		"compress/flate":                                  "is forbidden in inflate-only sans-IO gateways",
		"github.com/cloudflare/circl/sign/mldsa/mldsa65":  "reads the global random source",
		"fmt":                                             "accesses process stdio",
		"time":                                            "accesses wall-clock time, timers, or host local timezone/zoneinfo",
		"google.golang.org/protobuf/types/known/timestamppb": "reads wall-clock time",
	}

	var errs []string
	names := map[string]string{}
	for _, spec := range f.Imports {
		imp, _ := strconv.Unquote(spec.Path.Value)
		if spec.Name != nil && spec.Name.Name == "." {
			errs = append(errs, slash+" uses forbidden dot-import for "+strconv.Quote(imp))
		}
		allowedGateway := (imp == "time" && strings.HasPrefix(slash, "../domain/schedule/")) ||
			imp == "crypto/ecdh" && (slash == "../corebind/crypto.go" || slash == "../corebind/crypto_pq.go") ||
			(imp == "crypto/hpke" || imp == "crypto/mlkem") && slash == "../corebind/crypto_pq.go" ||
			imp == "sync" && slash == "../corebind/core.go"
		if !allowedGateway && (forbidden[imp] ||
			strings.HasPrefix(imp, "os/") ||
			strings.HasPrefix(imp, "net/") ||
			strings.HasPrefix(imp, "syscall/") ||
			strings.HasPrefix(imp, "runtime/") ||
			strings.HasPrefix(imp, "database/") ||
			strings.HasPrefix(imp, "log/") ||
			strings.HasPrefix(imp, "golang.org/x/sync/") ||
			strings.HasPrefix(imp, "github.com/pion/") ||
			strings.HasPrefix(imp, "connectrpc.com/") ||
			strings.HasPrefix(imp, "modernc.org/") ||
			(strings.HasPrefix(imp, "google.golang.org/protobuf/") && !allowedProtoImports[imp]) ||
			strings.HasPrefix(imp, coreModule+"internal/") ||
			strings.HasPrefix(imp, coreModule+"clientcore/internal/test")) {
			errs = append(errs, slash+" imports forbidden package "+strconv.Quote(imp))
		}
		name := imp[strings.LastIndex(imp, "/")+1:]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		names[name] = imp
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.GoStmt:
			errs = append(errs, slash+" uses forbidden go statement (goroutines are forbidden in sans-IO core)")
		case *ast.ChanType:
			errs = append(errs, slash+" uses forbidden chan type (channels are forbidden in sans-IO core)")
		case *ast.SendStmt:
			errs = append(errs, slash+" uses forbidden channel send (channels are forbidden in sans-IO core)")
		case *ast.UnaryExpr:
			if node.Op == token.ARROW {
				errs = append(errs, slash+" uses forbidden channel receive (channels are forbidden in sans-IO core)")
			}
		case *ast.SelectStmt:
			errs = append(errs, slash+" uses forbidden select statement (channels/select are forbidden in sans-IO core)")
		case *ast.CallExpr:
			if id, ok := node.Fun.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
				errs = append(errs, slash+" calls forbidden builtin "+id.Name+" (writes to process stderr)")
			}
		case *ast.SelectorExpr:
			if x, ok := node.X.(*ast.Ident); ok {
				imp := names[x.Name]
				for _, bad := range disallowedCalls[imp] {
					if node.Sel.Name == bad {
						if imp == "compress/flate" && bad == "NewWriter" && slash == "../security/deflate.go" {
							continue
						}
						reason := disallowedReasons[imp]
						if reason == "" {
							reason = "is forbidden in sans-IO core"
						}
						errs = append(errs, slash+" uses "+imp+"."+bad+", which "+reason)
					}
				}
			}
		}
		return true
	})
	return errs
}

// TestClientcoreNonTestImportsAndCalls enforces sans-IO import, ambient-RNG,
// wall-clock, and concurrency-primitive bans across all non-test production Go
// files in clientcore/ (excluding cmd/corewasm and internal/test) and shared/.
func TestClientcoreNonTestImportsAndCalls(t *testing.T) {
	roots := []string{"..", "../../shared"}
	var scannedShared int
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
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
			if strings.HasPrefix(slash, "../../shared/") {
				scannedShared++
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			for _, msg := range checkSansIOFile(slash, f) {
				t.Error(msg)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scannedShared == 0 {
		t.Fatal("expected TestClientcoreNonTestImportsAndCalls to scan shared/ Go files")
	}
}

func TestSansIOGuardrailRejectsViolations(t *testing.T) {
	cases := []struct {
		name      string
		slash     string
		src       string
		wantSub   string
		forbidSub string
	}{
		{
			name:    "go_stmt",
			slash:   "../sync/bad.go",
			src:     "package p\nfunc f() { go func() {}() }\n",
			wantSub: "forbidden go statement",
		},
		{
			name:    "chan_type",
			slash:   "../sync/bad.go",
			src:     "package p\nfunc f() { _ = make(chan int) }\n",
			wantSub: "forbidden chan type",
		},
		{
			name:    "select_stmt",
			slash:   "../sync/bad.go",
			src:     "package p\nfunc f() { select {} }\n",
			wantSub: "forbidden select statement",
		},
		{
			name:    "builtin_print",
			slash:   "../sync/bad.go",
			src:     "package p\nfunc f() { print(1) }\n",
			wantSub: "forbidden builtin print",
		},
		{
			name:    "builtin_println",
			slash:   "../../shared/linkcore/bad.go",
			src:     "package p\nfunc f() { println(1) }\n",
			wantSub: "forbidden builtin println",
		},
		{
			name:    "reflect_import",
			slash:   "../app/bad.go",
			src:     "package p\nimport \"reflect\"\nvar _ = reflect.TypeOf\n",
			wantSub: "forbidden package \"reflect\"",
		},
		{
			name:      "time_local",
			slash:     "../domain/schedule/bad.go",
			src:       "package p\nimport \"time\"\nvar _ = time.Local\n",
			wantSub:   "host local timezone",
			forbidSub: "global random source",
		},
		{
			name:      "fmt_println_accurate_message",
			slash:     "../app/bad.go",
			src:       "package p\nimport \"fmt\"\nfunc f() { fmt.Println(1) }\n",
			wantSub:   "accesses process stdio",
			forbidSub: "global random source",
		},
		{
			name:    "shared_ed25519_generate_key",
			slash:   "../../shared/devicesec/bad.go",
			src:     "package p\nimport \"crypto/ed25519\"\nfunc f() { _, _, _ = ed25519.GenerateKey(nil) }\n",
			wantSub: "reads the global random source",
		},
		{
			name:    "shared_flate_new_writer",
			slash:   "../../shared/devicesec/bad.go",
			src:     "package p\nimport \"compress/flate\"\nfunc f() { _, _ = flate.NewWriter(nil, 1) }\n",
			wantSub: "inflate-only",
		},
		{
			name:    "runtime_subpackage",
			slash:   "../sync/bad.go",
			src:     "package p\nimport \"runtime/debug\"\nvar _ = debug.Stack\n",
			wantSub: "forbidden package \"runtime/debug\"",
		},
		{
			name:    "database_sql",
			slash:   "../sync/bad.go",
			src:     "package p\nimport \"database/sql\"\nvar _ = sql.Open\n",
			wantSub: "forbidden package \"database/sql\"",
		},
		{
			name:    "third_party_pion",
			slash:   "../corebind/bad.go",
			src:     "package p\nimport _ \"github.com/pion/webrtc/v4\"\n",
			wantSub: "forbidden package \"github.com/pion/webrtc/v4\"",
		},
		{
			name:    "time_load_location_forbidden",
			slash:   "../domain/schedule/zone_load_native.go",
			src:     "package p\nimport \"time\"\nfunc f() { _, _ = time.LoadLocation(\"UTC\") }\n",
			wantSub: "time.LoadLocation",
		},
		{
			name:    "time_tzdata_forbidden",
			slash:   "../domain/schedule/zone_load_native.go",
			src:     "package p\nimport _ \"time/tzdata\"\n",
			wantSub: "forbidden package \"time/tzdata\"",
		},
		{
			name:    "chan_receive_expr",
			slash:   "../sync/bad.go",
			src:     "package p\nfunc f(c any) { _ = <-c }\n",
			wantSub: "forbidden channel receive",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parser.ParseFile(token.NewFileSet(), tc.slash, tc.src, 0)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			errs := checkSansIOFile(tc.slash, f)
			joined := strings.Join(errs, "\n")
			if !strings.Contains(joined, tc.wantSub) {
				t.Fatalf("expected violation containing %q, got %q", tc.wantSub, joined)
			}
			if tc.forbidSub != "" && strings.Contains(joined, tc.forbidSub) {
				t.Fatalf("unexpected misleading text %q in %q", tc.forbidSub, joined)
			}
		})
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
	const rootMod = "github.com/Lewin671/remote-agent/"
	const core = rootMod + "clientcore/"
	forbidden := map[string][]string{
		"text":      {"domain", "security", "transport", "sync", "screens", "app", "corebind", "cmd"},
		"domain":    {"security", "sync", "transport", "screens", "app", "corebind", "cmd"},
		"security":  {"sync", "transport", "screens", "app", "text", "corebind", "cmd"},
		"transport": {"sync", "screens", "app", "text", "corebind", "cmd"},
		"sync":      {"screens", "app", "text", "corebind", "cmd"},
		"screens":   {"app", "corebind", "cmd"},
		"app":       {"corebind", "cmd"},
		"corebind":  {"cmd"},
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

	// shared/ must never depend back on clientcore/ or internal/.
	sharedCmd := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Deps \" \"}}", "./shared/...")
	sharedCmd.Dir = "../.."
	sharedOut, err := sharedCmd.Output()
	if err != nil {
		t.Fatalf("go list shared: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(sharedOut)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := fields[0]
		for _, dep := range fields[1:] {
			if strings.HasPrefix(dep, core) || strings.HasPrefix(dep, rootMod+"internal/") || dep == rootMod+"internal" {
				t.Errorf("%s depends on %s (shared/ must stay independent of clientcore/ and internal/)", pkg, dep)
			}
		}
	}
}
