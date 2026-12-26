#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CORE_ROOT="$ROOT/clientcore"

# gomobile builds the bound package from a generated module that replaces
# clientcore with its directory, and Go records that directory in the
# library's build info even with -trimpath. Shipped libraries are entered
# through a neutral symlink so no checkout path (a CI runner's or a
# developer's) ends up in them; the hash keeps checkouts apart.
cd_published_core() {
  local link
  link="/tmp/remote-agent-core-$(printf '%s' "$ROOT" | shasum | cut -c1-8)"
  python3 - "$ROOT" "$link" <<'PY'
import os, sys, uuid

target, link = sys.argv[1], sys.argv[2]
try:
    if os.path.islink(link) and os.readlink(link) == target:
        sys.exit(0)
except OSError:
    pass

tmp = f"{link}.{os.getpid()}.{uuid.uuid4().hex[:8]}"
os.symlink(target, tmp)
try:
    os.replace(tmp, link)
except BaseException:
    try:
        os.unlink(tmp)
    except OSError:
        pass
    raise
PY
  cd "$link/clientcore"
}
OUT_ROOT="${RA_CORE_OUT:-$ROOT/build/core}"

usage() {
  echo "usage: $0 <android|android-host|ios|web|all>" >&2
  exit 2
}

if [[ $# -ne 1 ]]; then
  usage
fi

TARGET="$1"
CLEANUP_DIRS=()

cleanup() {
  local d
  for d in "${CLEANUP_DIRS[@]:-}"; do
    rm -rf "$d"
  done
}
trap cleanup EXIT

ensure_gomobile_tools() {
  if [[ -n "${CORE_TOOL_BIN:-}" ]]; then
    return
  fi
  local go_ver host_os host_arch mobile_ver tool_dir
  read -r go_ver host_os host_arch <<<"$(go env GOVERSION GOHOSTOS GOHOSTARCH | tr '\n' ' ')"
  mobile_ver="$(awk '$1 == "golang.org/x/mobile" { print $2; exit } $1 == "require" && $2 == "golang.org/x/mobile" { print $3; exit }' "$CORE_ROOT/go.mod")"
  tool_dir="$OUT_ROOT/.tools/${go_ver}-${mobile_ver:-unknown}-${host_os}-${host_arch}"
  if [[ ! -x "$tool_dir/gobind" || ! -x "$tool_dir/gomobile" ]]; then
    mkdir -p "$tool_dir"
    local stage
    stage="$(mktemp -d "$tool_dir/.stage.XXXXXX")"
    CLEANUP_DIRS+=("$stage")
    (cd "$CORE_ROOT" && go build -o "$stage/gobind" golang.org/x/mobile/cmd/gobind)
    (cd "$CORE_ROOT" && go build -o "$stage/gomobile" golang.org/x/mobile/cmd/gomobile)
    mv -f "$stage/gobind" "$tool_dir/gobind"
    mv -f "$stage/gomobile" "$tool_dir/gomobile"
    rm -rf "$stage"
  fi
  CORE_TOOL_BIN="$tool_dir"
  export PATH="$CORE_TOOL_BIN:$PATH"
}

find_java_home() {
  if [[ -n "${JAVA_HOME:-}" && -f "$JAVA_HOME/include/jni.h" ]]; then
    echo "$JAVA_HOME"
    return
  fi
  if [[ "$(uname -s)" == "Darwin" ]] && command -v /usr/libexec/java_home >/dev/null 2>&1; then
    local jh
    jh="$(/usr/libexec/java_home -v 17 2>/dev/null || /usr/libexec/java_home 2>/dev/null || true)"
    if [[ -n "$jh" && -f "$jh/include/jni.h" ]]; then
      echo "$jh"
      return
    fi
  fi
  if command -v javac >/dev/null 2>&1; then
    local jc jh
    jc="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$(command -v javac)")"
    jh="${jc%/bin/javac}"
    if [[ -f "$jh/include/jni.h" ]]; then
      echo "$jh"
      return
    fi
  fi
  echo "JDK with include/jni.h not found (set JAVA_HOME)" >&2
  exit 1
}

find_android_sdk() {
  local sdk="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
  if [[ ! -d "$sdk" ]]; then
    echo "Android SDK not found at $sdk" >&2
    exit 1
  fi
  export ANDROID_HOME="$sdk"
  export ANDROID_SDK_ROOT="$sdk"
  if [[ -z "${ANDROID_NDK_HOME:-}" && -d "$sdk/ndk" ]]; then
    local ndk
    ndk="$(ls -1 "$sdk/ndk" | sort -V | tail -n 1)"
    if [[ -n "$ndk" ]]; then
      export ANDROID_NDK_HOME="$sdk/ndk/$ndk"
    fi
  fi
}

core_output_current() {
  local ref="$1"
  [[ "${RA_CORE_FORCE:-0}" != "1" ]] || return 1
  [[ -s "$ref" ]] || return 1
  [[ "$ROOT/scripts/core/build.sh" -nt "$ref" ]] && return 1
  [[ "$ROOT/go.mod" -nt "$ref" ]] && return 1
  [[ "$ROOT/go.sum" -nt "$ref" ]] && return 1
  local newer
  newer="$(find "$CORE_ROOT" "$ROOT/shared" "$ROOT/gen" "$ROOT/proto" -type f \( -name '*.go' -o -name '*.proto' -o -name 'go.mod' -o -name 'go.sum' \) ! -name '*_test.go' -newer "$ref" | head -n 1)"
  [[ -z "$newer" ]]
}

# Disable inlining in our own packages (clientcore, gen, shared) while keeping
# stdlib, runtime, crypto/*, and circl/* inlined. On Web, Android, and
# android-host we also disable inlining in google.golang.org/protobuf/...
# (PROTO_GCFLAGS) and strip Go build IDs (-buildid=); go build accepts repeated
# -gcflags, and Android gomobile bind merges GOFLAGS with -gcflags (iOS gomobile
# overrides GOFLAGS=-tags=ios, so iOS stays on CORE_GCFLAGS).
CORE_GCFLAGS="github.com/Lewin671/remote-agent/...=-l"
PROTO_GCFLAGS="google.golang.org/protobuf/...=-l"

# Size ceilings for the shipped core libraries, first frozen at their
# 2026-12-04 size and raised on 2026-12-19 for the post-quantum primitives
# (docs/architecture.md, "体积与性能预算").
# Growing past one is a deliberate decision: shrink the core, or raise the
# number here in its own commit that says why.
WASM_BROTLI_BUDGET=4990000          # core.wasm, brotli quality 6 as measured below
ANDROID_ARM64_SO_BUDGET=16350000    # jni/arm64-v8a/libgojni.so in corebind.aar
IOS_ARM64_BUDGET=22300000           # ios-arm64 slice of Corebind.xcframework

# enforce_budget NAME ACTUAL BUDGET ARTIFACT: over budget removes ARTIFACT, so
# the next build cannot skip the check as up to date, and fails.
enforce_budget() {
  local name="$1" actual="$2" budget="$3" artifact="$4"
  if (( actual > budget )); then
    echo "error: $name is $actual bytes, over its $budget byte budget (scripts/core/build.sh)" >&2
    rm -rf "$artifact"
    exit 1
  fi
}

# Measure core.wasm after brotli (default quality 6, 24-bit window; set
# RA_BROTLI_QUALITY=11 for max-ratio comparison). Quality 11 on a 20+ MB wasm
# takes over a minute per build on CI runners while quality 6 runs in under a
# second and tracks size changes monotonically.
# web/scripts/report-first-paint-size.mjs reports the first-paint JS+CSS+wasm
# brotli total on every Web build, so moves into Core can be compared with the
# Web bundle reduction they bring.
check_wasm_size() {
  local wasm="$1" size quality="${RA_BROTLI_QUALITY:-6}"
  if ! command -v node >/dev/null 2>&1; then
    echo "node is needed to measure core.wasm" >&2
    rm -f "$wasm"
    exit 1
  fi
  size="$(node -e '
const zlib = require("zlib");
const data = require("fs").readFileSync(process.argv[1]);
const quality = Number(process.argv[2]);
const p = zlib.constants;
process.stdout.write(String(zlib.brotliCompressSync(data, { params: {
  [p.BROTLI_PARAM_QUALITY]: quality, [p.BROTLI_PARAM_LGWIN]: 24, [p.BROTLI_PARAM_SIZE_HINT]: data.length,
} }).length));
' "$wasm" "$quality")"
  WASM_BROTLI_SIZE="$size"
}

build_web() {
  local out="$OUT_ROOT/web"
  mkdir -p "$out"
  local goroot
  goroot="$(go env GOROOT)"
  local wasm_exec="$goroot/lib/wasm/wasm_exec.js"
  if [[ ! -f "$wasm_exec" ]]; then
    wasm_exec="$goroot/misc/wasm/wasm_exec.js"
  fi
  if [[ ! -f "$wasm_exec" ]]; then
    echo "wasm_exec.js not found under GOROOT=$goroot" >&2
    exit 1
  fi
  if core_output_current "$out/core.wasm" && [[ -f "$out/wasm_exec.js" ]] && cmp -s "$wasm_exec" "$out/wasm_exec.js"; then
    return 0
  fi
  local raw_tmp
  raw_tmp="$(mktemp "$out/.core.wasm.raw.XXXXXX")"
  CLEANUP_DIRS+=("$raw_tmp")
  (
    cd "$CORE_ROOT"
    GOOS=js GOARCH=wasm go build -trimpath -gcflags="$CORE_GCFLAGS" -gcflags="$PROTO_GCFLAGS" -ldflags="-s -w -buildid=" -o "$raw_tmp" ./cmd/corewasm
  )
  # Optional wasm-opt post-pass when binaryen is on PATH (RA_WASM_OPT=0 disables,
  # or pass an explicit level like RA_WASM_OPT=-Oz). Default -O1 cuts both raw
  # (-4.3%) and brotli (-0.7%) quickly; -Oz shrinks raw more (-14.5%) but slightly
  # grows brotli (+0.5%) and uses ~4x more CPU.
  local wasm_opt="${RA_WASM_OPT:-1}"
  local final_tmp="$raw_tmp"
  if [[ "$wasm_opt" != "0" ]] && command -v wasm-opt >/dev/null 2>&1; then
    local opt_level="-O1" opt_tmp
    if [[ "$wasm_opt" == -* ]]; then
      opt_level="$wasm_opt"
    fi
    opt_tmp="$(mktemp "$out/.core.wasm.opt.XXXXXX")"
    CLEANUP_DIRS+=("$opt_tmp")
    wasm-opt "$opt_level" \
      --enable-bulk-memory \
      --enable-sign-ext \
      --enable-mutable-globals \
      --enable-nontrapping-float-to-int \
      "$raw_tmp" -o "$opt_tmp"
    rm -f "$raw_tmp"
    final_tmp="$opt_tmp"
  fi
  chmod 0644 "$final_tmp"
  mv -f "$final_tmp" "$out/core.wasm"
  check_wasm_size "$out/core.wasm"
  enforce_budget core.wasm "$WASM_BROTLI_SIZE" "$WASM_BROTLI_BUDGET" "$out/core.wasm"
  cp -f "$wasm_exec" "$out/wasm_exec.js"
  echo "built web: $out/core.wasm ($WASM_BROTLI_SIZE bytes brotli; $out/wasm_exec.js)"
}

build_android() {
  local out="$OUT_ROOT/android"
  if core_output_current "$out/corebind.aar"; then
    return 0
  fi
  ensure_gomobile_tools
  find_android_sdk
  mkdir -p "$out"
  local host_cc="${CC:-}"
  if [[ -z "$host_cc" && "$(uname -s)" == "Darwin" && -x /usr/bin/clang ]]; then
    host_cc="/usr/bin/clang"
  fi
  (
    cd_published_core
    env ${host_cc:+CC="$host_cc"} \
      GOFLAGS="${GOFLAGS:+$GOFLAGS }-gcflags=$PROTO_GCFLAGS" \
      CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,-z,max-page-size=16384 -Wl,--pack-dyn-relocs=android" \
      "$CORE_TOOL_BIN/gomobile" bind \
      -target=android/arm64,android/amd64 \
      -androidapi=26 \
      -javapkg=io.github.lewin671.remoteagent \
      -trimpath \
      -gcflags="$CORE_GCFLAGS" \
      -ldflags="-s -w -buildid=" \
      -o "$out/corebind.aar" \
      ./corebind
  )
  # gomobile emits `-keep class <javapkg>.**`, which matches our entire app package.
  # Narrow it to the generated corebind package so R8 still shrinks :app and :core.
  python3 - "$out/corebind.aar" <<'PY'
import sys, zipfile, os, tempfile
aar = sys.argv[1]
fd, tmp = tempfile.mkstemp(dir=os.path.dirname(aar), suffix=".aar")
os.close(fd)
with zipfile.ZipFile(aar, "r") as src, zipfile.ZipFile(tmp, "w", compression=zipfile.ZIP_DEFLATED) as dst:
    for info in src.infolist():
        data = src.read(info.filename)
        if info.filename == "proguard.txt":
            text = data.decode("utf-8").replace(
                "-keep class io.github.lewin671.remoteagent.** { *; }",
                "-keep class io.github.lewin671.remoteagent.corebind.** { *; }",
            )
            data = text.encode("utf-8")
        dst.writestr(info, data)
os.chmod(tmp, 0o644)
os.replace(tmp, aar)
PY
  local so_size
  so_size="$(python3 -c 'import sys, zipfile; print(zipfile.ZipFile(sys.argv[1]).getinfo("jni/arm64-v8a/libgojni.so").file_size)' "$out/corebind.aar")"
  enforce_budget "arm64 libgojni.so" "$so_size" "$ANDROID_ARM64_SO_BUDGET" "$out/corebind.aar"
  echo "built android: $out/corebind.aar (arm64 libgojni.so $so_size bytes)"
}

build_android_host() {
  local java_home uname_s jni_os lib_name
  uname_s="$(uname -s)"
  case "$uname_s" in
    Darwin)
      jni_os="darwin"
      lib_name="libgojni.dylib"
      ;;
    Linux)
      jni_os="linux"
      lib_name="libgojni.so"
      ;;
    *)
      echo "unsupported host OS for android-host: $uname_s" >&2
      exit 1
      ;;
  esac
  local out="$OUT_ROOT/android-host"
  if core_output_current "$out/$lib_name"; then
    return 0
  fi
  ensure_gomobile_tools
  java_home="$(find_java_home)"
  if [[ ! -d "$java_home/include/$jni_os" ]]; then
    echo "JNI platform headers not found under $java_home/include/$jni_os" >&2
    exit 1
  fi

  local work
  work="$(mktemp -d "${TMPDIR:-/tmp}/ra-core-host.XXXXXX")"
  CLEANUP_DIRS+=("$work")

  (
    cd "$CORE_ROOT"
    "$CORE_TOOL_BIN/gobind" \
      -lang=go,java \
      -javapkg=io.github.lewin671.remoteagent \
      -outdir="$work/out" \
      ./corebind
  )

  python3 - "$work" "$ROOT" "$CORE_ROOT" <<'PY'
import glob, os, re, shutil, sys
work, repo_root, core_root = sys.argv[1], sys.argv[2], sys.argv[3]
gobind_dir = os.path.join(work, "out", "src", "gobind")

# Rename *_android.{go,c} so the host GOOS compiles them, while keeping *_android.h
# filenames intact because seq.h / corebind.h / universe.h include them by name.
for p in glob.glob(os.path.join(gobind_dir, "*_android.go")) + glob.glob(os.path.join(gobind_dir, "*_android.c")):
    os.rename(p, p.replace("_android.", "_host."))

seq_host_go = os.path.join(gobind_dir, "seq_host.go")
with open(seq_host_go, "r", encoding="utf-8") as f:
    text = f.read()
text = text.replace("//#cgo LDFLAGS: -llog\n", "")
with open(seq_host_go, "w", encoding="utf-8") as f:
    f.write(text)

seq_go = os.path.join(gobind_dir, "seq.go")
with open(seq_go, "r", encoding="utf-8") as f:
    text = f.read()
text = (
    text.replace("// #cgo android CFLAGS: -D__GOBIND_ANDROID__\n", "// #cgo CFLAGS: -D__GOBIND_ANDROID__\n")
        .replace("// #cgo darwin CFLAGS: -D__GOBIND_DARWIN__\n", "")
)
with open(seq_go, "w", encoding="utf-8") as f:
    f.write(text)

shim_android = os.path.join(work, "shim", "android")
os.makedirs(shim_android, exist_ok=True)
with open(os.path.join(shim_android, "log.h"), "w", encoding="utf-8") as f:
    f.write(
        '#pragma once\n'
        '#include <stdio.h>\n'
        '#define ANDROID_LOG_INFO 4\n'
        '#define ANDROID_LOG_FATAL 7\n'
        '#define __android_log_print(prio, tag, ...) do { fprintf(stderr, "%s: ", tag); fprintf(stderr, __VA_ARGS__); fprintf(stderr, "\\n"); } while (0)\n'
    )

with open(os.path.join(core_root, "go.mod"), "r", encoding="utf-8") as f:
    core_gomod = f.read()
go_ver = re.search(r"^go\s+(\S+)", core_gomod, re.M).group(1)
mobile_ver = re.search(r"golang\.org/x/mobile\s+(\S+)", core_gomod).group(1)

mod_dir = os.path.join(work, "mod")
shutil.copytree(gobind_dir, os.path.join(mod_dir, "gobind"))
with open(os.path.join(mod_dir, "go.mod"), "w", encoding="utf-8") as f:
    f.write(
        f"module gobindhost\n\n"
        f"go {go_ver}\n\n"
        f"require (\n"
        f"\tgithub.com/Lewin671/remote-agent/clientcore v0.0.0\n"
        f"\tgolang.org/x/mobile {mobile_ver}\n"
        f")\n\n"
        f"replace (\n"
        f"\tgithub.com/Lewin671/remote-agent/clientcore => {core_root}\n"
        f"\tgithub.com/Lewin671/remote-agent => {repo_root}\n"
        f")\n"
    )
shutil.copy(os.path.join(core_root, "go.sum"), os.path.join(mod_dir, "go.sum"))
PY

  mkdir -p "$out"
  local host_cc="${CC:-}"
  if [[ -z "$host_cc" && "$uname_s" == "Darwin" && -x /usr/bin/clang ]]; then
    host_cc="/usr/bin/clang"
  fi
  local cflags="-Wno-incompatible-pointer-types -I$work/shim -I$java_home/include -I$java_home/include/$jni_os"
  (
    cd "$work/mod"
    # Prefer offline tidy from the local module cache; fall back to normal tidy
    # when CI restores a Go cache that omits transitive test-only deps (e.g. go-cmp).
    GOPROXY=off go mod tidy 2>/dev/null || go mod tidy
    env CGO_ENABLED=1 ${host_cc:+CC="$host_cc"} CGO_CFLAGS="${CGO_CFLAGS:-} $cflags" \
      go build -trimpath -gcflags="$CORE_GCFLAGS" -gcflags="$PROTO_GCFLAGS" -ldflags="-s -w -buildid=" -buildmode=c-shared -o "$work/$lib_name" ./gobind
  )
  cp -f "$work/$lib_name" "$out/$lib_name"
  echo "built android-host: $out/$lib_name"
}

ios_up_to_date() {
  local xcf="$1"
  local plist="$xcf/Info.plist"
  core_output_current "$plist" || return 1
  [[ -f "$xcf/ios-arm64/Corebind.framework/Corebind" ]] || return 1
  [[ -f "$xcf/ios-arm64-simulator/Corebind.framework/Corebind" ]] || return 1
  [[ -f "$xcf/macos-arm64/Corebind.framework/Corebind" ]] || return 1
}

build_ios() {
  local out="$OUT_ROOT/ios"
  local xcf="$out/Corebind.xcframework"
  if ios_up_to_date "$xcf"; then
    return 0
  fi
  if [[ -z "${CC:-}" && -x /usr/bin/clang ]]; then
    export CC=/usr/bin/clang
  fi
  ensure_gomobile_tools
  mkdir -p "$out"
  rm -rf "$xcf"
  (
    cd_published_core
    "$CORE_TOOL_BIN/gomobile" bind \
      -target=ios/arm64,iossimulator/arm64,macos/arm64 \
      -iosversion=17.0 \
      -trimpath \
      -gcflags="$CORE_GCFLAGS" \
      -ldflags="-s -w" \
      -o "$xcf" \
      ./corebind
  )
  local slice_size
  slice_size="$(wc -c < "$xcf/ios-arm64/Corebind.framework/Corebind" | tr -d ' ')"
  enforce_budget "ios-arm64 Corebind" "$slice_size" "$IOS_ARM64_BUDGET" "$xcf"
  echo "built ios: $xcf (ios-arm64 slice $slice_size bytes)"
}

case "$TARGET" in
  web)
    build_web
    ;;
  android)
    build_android
    ;;
  android-host)
    build_android_host
    ;;
  ios)
    build_ios
    ;;
  all)
    build_web
    build_android
    build_ios
    ;;
  *)
    usage
    ;;
esac
