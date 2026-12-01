package direct

import (
	"strings"
	"sync/atomic"

	"github.com/pion/logging"
)

// SDK logging is unconditionally disabled, including PION_LOG_* environment
// overrides. Application diagnostics contain aggregate counters/reasons only.
type silentLogger struct{}

func (silentLogger) NewLogger(string) logging.LeveledLogger { return silentLogger{} }
func (silentLogger) Trace(string)                           {}
func (silentLogger) Tracef(string, ...any)                  {}
func (silentLogger) Debug(string)                           {}
func (silentLogger) Debugf(string, ...any)                  {}
func (silentLogger) Info(string)                            {}
func (silentLogger) Infof(string, ...any)                   {}
func (silentLogger) Warn(string)                            {}
func (silentLogger) Warnf(string, ...any)                   {}
func (silentLogger) Error(string)                           {}
func (silentLogger) Errorf(string, ...any)                  {}

// iceDrops counts the connectivity-check messages Pion's ICE agent throws away.
// A controlling agent whose checks are all answered from an unexpected source
// never selects a pair, and Pion only says why in a log line, so the path keeps
// a count per kind (the format string only, never its address arguments).
type iceDrops struct {
	unknownSrc, asym, badResp, unknownTx, badReq, roleConflict atomic.Int64
}

var iceDropKinds = []struct {
	prefix string
	field  func(*iceDrops) *atomic.Int64
}{
	{"Discard success message from (%s), no such remote", func(d *iceDrops) *atomic.Int64 { return &d.unknownSrc }},
	{"Discard message: transaction source and destination does not match", func(d *iceDrops) *atomic.Int64 { return &d.asym }},
	{"Discard success response with broken integrity", func(d *iceDrops) *atomic.Int64 { return &d.badResp }},
	{"Discard success response from (%s), unknown TransactionID", func(d *iceDrops) *atomic.Int64 { return &d.unknownTx }},
	{"Discard message from (%s), unknown TransactionID", func(d *iceDrops) *atomic.Int64 { return &d.unknownTx }},
	{"Discard request with", func(d *iceDrops) *atomic.Int64 { return &d.badReq }},
	{"Received role conflict error", func(d *iceDrops) *atomic.Int64 { return &d.roleConflict }},
}

func (d *iceDrops) note(format string) {
	for _, k := range iceDropKinds {
		if strings.HasPrefix(format, k.prefix) {
			k.field(d).Add(1)
			return
		}
	}
}

// countingLoggerFactory stays silent like silentLogger, except that the ICE
// agent's messages are matched against iceDropKinds and counted.
type countingLoggerFactory struct{ drops *iceDrops }

func (f countingLoggerFactory) NewLogger(scope string) logging.LeveledLogger {
	if scope == "ice" {
		return countingLogger{drops: f.drops}
	}
	return silentLogger{}
}

type countingLogger struct {
	silentLogger
	drops *iceDrops
}

func (l countingLogger) Debugf(format string, _ ...any) { l.drops.note(format) }
func (l countingLogger) Warnf(format string, _ ...any)  { l.drops.note(format) }
