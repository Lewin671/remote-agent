package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/i18n"
)

// usageProbeSource keys the probe's limits until a log names the account.
const usageProbeSource = "agy-usage-probe"

const (
	usageProbeTimeout   = 60 * time.Second
	maxUsageProbeStdout = 1 << 20 // 1 MiB
	maxUsageProbeStderr = 64 << 10
)

var (
	ErrUsageUnsupported = errors.New("agy /usage unsupported")
	ErrUsageNotLoggedIn = errors.New("agy not logged in")
	ErrUsageOutputLimit = errors.New("agy /usage output exceeded 1 MiB")
)

func quotaWindowMinutes(id, window string) int64 {
	switch id {
	case "gemini-5h", "3p-5h":
		return 300
	case "gemini-weekly", "gemini-argon-wtu-weekly", "3p-weekly":
		return 7 * 24 * 60
	}
	switch {
	case window == "5h" || strings.HasSuffix(id, "-5h"):
		return 300
	case window == "weekly" || strings.HasSuffix(id, "weekly"):
		return 7 * 24 * 60
	}
	return 0
}

// ParseUsageOutput parses the JSON output of `agy -p /usage --output-format json`.
// A missing remaining_fraction inside a valid bucket object with status=="SUCCESS"
// means 0 remaining (100% used), because proto3 JSON omits zero floats.
func ParseUsageOutput(raw []byte) (*pb.AgentQuota, error) {
	var in struct {
		Status   string          `json:"status"`
		Response string          `json:"response"`
		Error    json.RawMessage `json:"error"`
		Command  *struct {
			Name string `json:"name"`
			Data *struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []*struct {
						ID        string   `json:"id"`
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		if classified := classifyUsageText(string(raw)); classified != nil {
			return nil, classified
		}
		return nil, fmt.Errorf("decode agy usage json: %w", err)
	}
	if in.Status != "SUCCESS" {
		if classified := classifyUsageText(in.Response, string(in.Error)); classified != nil {
			return nil, classified
		}
		return nil, fmt.Errorf("agy /usage status %q", in.Status)
	}
	if in.Command == nil || in.Command.Name != "usage" {
		return nil, ErrUsageUnsupported
	}
	if in.Command.Data == nil || len(in.Command.Data.Groups) == 0 {
		return nil, errors.New("agy /usage returned no groups")
	}

	var windows []*pb.QuotaWindow
	for _, g := range in.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b == nil || b.ID == "" {
				continue
			}
			w := &pb.QuotaWindow{
				Name:          b.ID,
				WindowMinutes: quotaWindowMinutes(b.ID, b.Window),
			}
			if b.Remaining == nil {
				// proto3 JSON omits zero floats; exhausted buckets only include reset_time.
				used := 100.0
				w.UsedPercent = &used
			} else if !math.IsNaN(*b.Remaining) && !math.IsInf(*b.Remaining, 0) && *b.Remaining >= 0 && *b.Remaining <= 1 {
				used := (1 - *b.Remaining) * 100
				w.UsedPercent = &used
			}
			if b.ResetTime != "" {
				if reset, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil {
					w.ResetsAtMs = reset.UnixMilli()
				}
			}
			windows = append(windows, w)
		}
	}
	if len(windows) == 0 {
		return nil, errors.New("agy /usage returned no buckets")
	}
	return &pb.AgentQuota{
		Agent:   pb.Agent_AGENT_ANTIGRAVITY,
		State:   pb.QuotaState_QUOTA_STATE_OK,
		Windows: windows,
	}, nil
}

// ProbeUsage runs `agy -p /usage --output-format json` in a private temporary
// directory, blocking browser OAuth popups and keeping the process group bounded.
// The account is read from the log this very run writes, so it is the login
// that answered, even after the user switched accounts outside remote-agent.
func (a *Adapter) ProbeUsage(ctx context.Context) (*pb.AgentQuota, error) {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()

	bin := a.Bin()
	if bin == "" {
		return nil, exec.ErrNotFound
	}

	before := cliLogNames(a.LogDir())
	timeout := a.usageTimeout
	if timeout <= 0 {
		timeout = usageProbeTimeout
	}
	parentCtx := ctx
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "ra-agy-usage-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	shimDir := filepath.Join(tmpDir, "bin")
	if err := os.MkdirAll(shimDir, 0o700); err != nil {
		return nil, err
	}
	browserMarker := filepath.Join(tmpDir, ".browser-opened")
	browserFIFO := filepath.Join(tmpDir, ".browser-signal")
	var notLoggedIn atomic.Bool
	fifoLine := ""
	if err := syscall.Mkfifo(browserFIFO, 0o600); err == nil {
		if fifo, err := os.OpenFile(browserFIFO, os.O_RDWR, 0); err == nil {
			// Open read-write so the shim never blocks if the probe is gone (no reader) and lingers.
			fifoLine = "\nprintf '1' 1<> " + shellQuote(browserFIFO) + " 2>/dev/null || true"
			watchDone := make(chan struct{})
			go func() {
				defer close(watchDone)
				var b [1]byte
				if n, rerr := fifo.Read(b[:]); rerr == nil && n == 1 && b[0] == '1' {
					notLoggedIn.Store(true)
					cancel()
				}
			}()
			defer func() {
				_, _ = fifo.Write([]byte{'0'})
				<-watchDone
				_ = fifo.Close()
			}()
		}
	}
	shimScript := "#!/bin/sh\n: > " + shellQuote(browserMarker) + fifoLine + "\nexit 1\n"
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(shimDir, name), []byte(shimScript), 0o700); err != nil {
			return nil, err
		}
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer devNull.Close()

	cmd := exec.CommandContext(ctx, bin, "-p", "/usage", "--output-format", "json")
	cmd.Dir = tmpDir
	cmd.Stdin = devNull
	cmd.Env = usageProbeEnv(a.execEnv(), shimDir, filepath.Join(shimDir, "open"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr limitedBuffer
	stderr.max = maxUsageProbeStderr
	stderr.onWrite = func(current string) {
		if !notLoggedIn.Load() && errors.Is(classifyUsageText(current), ErrUsageNotLoggedIn) {
			notLoggedIn.Store(true)
			cancel()
		}
	}
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("agy binary not found: %w", err)
		}
		return nil, err
	}
	pgid := cmd.Process.Pid
	defer func() {
		// Reap/terminate any stray subprocesses in the probe's process group only.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}()

	raw, readErr := io.ReadAll(io.LimitReader(stdout, maxUsageProbeStdout+1))
	if len(raw) > maxUsageProbeStdout {
		cancel()
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		_ = cmd.Wait()
		return nil, ErrUsageOutputLimit
	}
	waitErr := cmd.Wait()

	if parentErr := parentCtx.Err(); parentErr != nil {
		return nil, parentErr
	}
	if notLoggedIn.Load() {
		return nil, ErrUsageNotLoggedIn
	}
	if _, statErr := os.Stat(browserMarker); statErr == nil {
		return nil, ErrUsageNotLoggedIn
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			if own := newestNewCLILog(a.LogDir(), before); own != "" && logIndicatesNotLoggedIn(own) {
				return nil, ErrUsageNotLoggedIn
			}
		}
		return nil, ctxErr
	}
	if readErr != nil {
		return nil, readErr
	}

	if len(bytes.TrimSpace(raw)) > 0 {
		q, parseErr := ParseUsageOutput(raw)
		if parseErr == nil {
			if own := newestNewCLILog(a.LogDir(), before); own != "" {
				a.observeAccountFingerprint(ExtractLogEmailFingerprint(own))
			}
			fp, plan, _ := a.Account()
			q.Account = fp
			q.Plan = plan
			if fp != "" {
				q.Login = pb.QuotaLogin_QUOTA_LOGIN_SUBSCRIPTION
			}
			a.OrderQuotaWindows(q.Windows)
			return q, nil
		}
		if errors.Is(parseErr, ErrUsageNotLoggedIn) || errors.Is(parseErr, ErrUsageUnsupported) {
			return nil, parseErr
		}
		if classified := classifyUsageText(stderr.String()); classified != nil {
			return nil, classified
		}
		return nil, parseErr
	}

	if classified := classifyUsageText(stderr.String()); classified != nil {
		return nil, classified
	}
	if waitErr != nil {
		return nil, waitErr
	}
	return nil, errors.New("agy /usage returned empty output")
}

// ProbeSourceID implements agent.UsageProbeSource.
func (a *Adapter) ProbeSourceID() string { return usageProbeSource }

// QuotaWaitingDetail implements agent.QuotaWaitingNote.
func (a *Adapter) QuotaWaitingDetail() string { return i18n.QuotaAgyWaiting("zh-CN") }

// ClassifyProbeError implements agent.UsageProbeSource.
func (a *Adapter) ClassifyProbeError(err error) (reasonClass, detail string) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", i18n.QuotaAgyProbeTimeout("zh-CN")
	case errors.Is(err, ErrUsageNotLoggedIn):
		return "not_logged_in", i18n.QuotaAgyProbeNotLoggedIn("zh-CN")
	case errors.Is(err, ErrUsageUnsupported):
		return "unsupported", i18n.QuotaAgyProbeUnsupported("zh-CN")
	case errors.Is(err, ErrUsageOutputLimit):
		return "output_too_large", i18n.QuotaAgyProbeFailed("zh-CN")
	default:
		return "failed", i18n.QuotaAgyProbeFailed("zh-CN")
	}
}

// ScanLogs implements agent.UsageProbeSource: it stamps agy's per-run logs by
// name, time and size only and never reads them.
func (a *Adapter) ScanLogs(prev agent.LogSnapshot) (snap agent.LogSnapshot, changed bool) {
	snap = agent.LogSnapshot{}
	logDir := a.LogDir()
	if logDir == "" {
		return snap, false
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return snap, false
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "cli-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		st := agent.LogStamp{ModTime: info.ModTime(), Size: info.Size()}
		snap[name] = st
		if prev != nil {
			if old, ok := prev[name]; !ok || !old.ModTime.Equal(st.ModTime) || old.Size != st.Size {
				changed = true
			}
		}
	}
	return snap, changed
}

// cliLogNames lists agy's per-run log files.
func cliLogNames(dir string) map[string]bool {
	names := map[string]bool{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.HasPrefix(n, "cli-") && strings.HasSuffix(n, ".log") {
			names[n] = true
		}
	}
	return names
}

// newestNewCLILog returns the newest log file that is not in before: the
// probe's own (another agy starting at the same moment is the same login).
func newestNewCLILog(dir string, before map[string]bool) string {
	var newest string
	var newestAt time.Time
	for n := range cliLogNames(dir) {
		if before[n] {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		if newest == "" || info.ModTime().After(newestAt) {
			newest, newestAt = n, info.ModTime()
		}
	}
	if newest == "" {
		return ""
	}
	return filepath.Join(dir, newest)
}

const maxUsageLogLine = 1 << 20

// scanLogLines iterates lines from r without aborting on lines longer than
// maxUsageLogLine (unlike bufio.Scanner's ErrTooLong). Oversized lines are
// truncated to maxUsageLogLine and the remainder of that line is drained.
func scanLogLines(r io.Reader, visit func(line string) bool) {
	br := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	for {
		buf = buf[:0]
		discard := false
		for {
			chunk, err := br.ReadSlice('\n')
			if !discard {
				if len(buf)+len(chunk) > maxUsageLogLine {
					rem := maxUsageLogLine - len(buf)
					if rem > 0 {
						buf = append(buf, chunk[:rem]...)
					}
					discard = true
				} else {
					buf = append(buf, chunk...)
				}
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if len(buf) > 0 {
				line := strings.TrimRight(string(buf), "\r\n")
				if !visit(line) {
					return
				}
			}
			if err != nil {
				return
			}
			break
		}
	}
}

// ExtractLogEmailFingerprint reads only the `applyAuthResult: email=...` line
// from an agy CLI log file and returns its hashed account fingerprint.
func ExtractLogEmailFingerprint(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var fingerprint string
	scanLogLines(f, func(line string) bool {
		idx := strings.Index(line, "applyAuthResult:")
		if idx < 0 {
			return true
		}
		rest := line[idx+len("applyAuthResult:"):]
		eIdx := strings.Index(rest, "email=")
		if eIdx < 0 {
			return true
		}
		val := rest[eIdx+len("email="):]
		if cut := strings.IndexAny(val, ", \t\r\n)"); cut >= 0 {
			val = val[:cut]
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if val != "" {
			fingerprint = EmailFingerprint(val)
			return false
		}
		return true
	})
	return fingerprint
}

// logIndicatesNotLoggedIn checks a probe's own cli-*.log for explicit
// interactive OAuth / unauthenticated markers after a timeout.
func logIndicatesNotLoggedIn(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	notLoggedIn := false
	scanLogLines(f, func(line string) bool {
		if strings.Contains(line, "triggering interactive OAuth") ||
			strings.Contains(line, "starting OAuth flow") ||
			strings.Contains(line, "You are not logged into Antigravity") {
			notLoggedIn = true
			return false
		}
		return true
	})
	return notLoggedIn
}

func classifyUsageText(parts ...string) error {
	combined := strings.ToLower(strings.Join(parts, "\n"))
	if combined == "" {
		return nil
	}
	for _, needle := range []string{
		"not logged in",
		"not signed in",
		"login required",
		"authentication required",
		"unauthenticated",
		"unauthorized",
		"please sign in",
		"please log in",
	} {
		if strings.Contains(combined, needle) {
			return ErrUsageNotLoggedIn
		}
	}
	for _, needle := range []string{
		"unknown command",
		"unknown slash command",
		"unrecognized command",
		"unsupported command",
		"no such command",
	} {
		if strings.Contains(combined, needle) {
			return ErrUsageUnsupported
		}
	}
	return nil
}

func usageProbeEnv(base []string, shimDir, browserPath string) []string {
	if len(base) == 0 {
		base = os.Environ()
	}
	var out []string
	var curPath string
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "PATH":
			curPath = v
		case "BROWSER", "AGY_CLI_DISABLE_AUTO_UPDATE":
			continue
		default:
			out = append(out, kv)
		}
	}
	if curPath == "" {
		out = append(out, "PATH="+shimDir)
	} else {
		out = append(out, "PATH="+shimDir+string(os.PathListSeparator)+curPath)
	}
	out = append(out, "BROWSER="+browserPath, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

type limitedBuffer struct {
	buf     bytes.Buffer
	max     int
	onWrite func(current string)
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
		if l.onWrite != nil {
			l.onWrite(l.buf.String())
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}
