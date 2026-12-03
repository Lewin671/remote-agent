package sync

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestRelayRpcPathCoversEveryMethod(t *testing.T) {
	if got := security.RelayRpcPath(corev1.RelayRpcMethod_RELAY_RPC_METHOD_UNSPECIFIED); got != "" {
		t.Fatalf("UNSPECIFIED must map to empty path, got %q", got)
	}
	seen := make(map[string]corev1.RelayRpcMethod)
	for num, name := range corev1.RelayRpcMethod_name {
		if num == 0 {
			continue
		}
		m := corev1.RelayRpcMethod(num)
		p := security.RelayRpcPath(m)
		if !strings.HasPrefix(p, "/") {
			t.Errorf("%s (%d) missing path: got %q", name, num, p)
			continue
		}
		if prev, dup := seen[p]; dup {
			t.Errorf("duplicate path %q for %s and %s", p, prev, m)
		}
		seen[p] = m
	}
	if len(seen) < 33 {
		t.Fatalf("expected at least 33 mapped methods, got %d", len(seen))
	}
	if got := security.RelayRpcPath(corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ); got != "/healthz" {
		t.Fatalf("HEALTHZ path = %q, want /healthz", got)
	}
	if got := security.RelayRpcPath(corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD); got != "/remoteagent.v1.ClientService/Forward" {
		t.Fatalf("FORWARD path = %q", got)
	}
}

func TestConnectCodeFromNameAllCodes(t *testing.T) {
	cases := []struct {
		name string
		want int32
	}{
		{"canceled", security.ConnectCodeCanceled},
		{"unknown", security.ConnectCodeUnknown},
		{"invalid_argument", security.ConnectCodeInvalidArgument},
		{"deadline_exceeded", security.ConnectCodeDeadlineExceeded},
		{"not_found", security.ConnectCodeNotFound},
		{"already_exists", security.ConnectCodeAlreadyExists},
		{"permission_denied", security.ConnectCodePermissionDenied},
		{"resource_exhausted", security.ConnectCodeResourceExhausted},
		{"failed_precondition", security.ConnectCodeFailedPrecondition},
		{"aborted", security.ConnectCodeAborted},
		{"out_of_range", security.ConnectCodeOutOfRange},
		{"unimplemented", security.ConnectCodeUnimplemented},
		{"internal", security.ConnectCodeInternal},
		{"unavailable", security.ConnectCodeUnavailable},
		{"data_loss", security.ConnectCodeDataLoss},
		{"unauthenticated", security.ConnectCodeUnauthenticated},
		{" FAILED_PRECONDITION ", security.ConnectCodeFailedPrecondition},
	}
	for _, tc := range cases {
		got, ok := security.ConnectCodeFromName(tc.name)
		if !ok || got != tc.want {
			t.Errorf("ConnectCodeFromName(%q) = (%d, %v), want (%d, true)", tc.name, got, ok, tc.want)
		}
	}
	if _, ok := security.ConnectCodeFromName("bogus"); ok {
		t.Fatalf("expected bogus connect code to fail lookup")
	}
}

func TestConnectCodeFromHTTPStatusFallbacks(t *testing.T) {
	cases := []struct {
		status int32
		want   int32
	}{
		{307, security.ConnectCodeUnknown},
		{400, security.ConnectCodeInvalidArgument},
		{401, security.ConnectCodeUnauthenticated},
		{403, security.ConnectCodePermissionDenied},
		{404, security.ConnectCodeNotFound},
		{408, security.ConnectCodeDeadlineExceeded},
		{409, security.ConnectCodeAborted},
		{412, security.ConnectCodeFailedPrecondition},
		{418, security.ConnectCodeUnknown},
		{429, security.ConnectCodeResourceExhausted},
		{499, security.ConnectCodeCanceled},
		{500, security.ConnectCodeInternal},
		{502, security.ConnectCodeUnavailable},
		{503, security.ConnectCodeUnavailable},
		{504, security.ConnectCodeDeadlineExceeded},
		{599, security.ConnectCodeInternal},
	}
	for _, tc := range cases {
		if got := security.ConnectCodeFromHTTPStatus(tc.status); got != tc.want {
			t.Errorf("ConnectCodeFromHTTPStatus(%d) = %d, want %d", tc.status, got, tc.want)
		}
	}
}

func TestNormalizeRelayRpcResultConnectJSONAndBase64Details(t *testing.T) {
	detail := &v1.RelayErrorDetail{
		Reason:             v1.RelayErrorReason_RELAY_ERROR_REASON_PROTOCOL_MISMATCH,
		ServerRelayVersion: 17,
	}
	rawBytes, err := proto.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	unpadded := base64.RawStdEncoding.EncodeToString(rawBytes)
	urlSafeWithWs := " " + base64.RawURLEncoding.EncodeToString(rawBytes) + `\n`

	body := `{"code":"failed_precondition","message":"relay version mismatch","details":[` +
		`{"type":"remoteagent.v1.RelayErrorDetail","value":"` + unpadded + `"},` +
		`{"type":"remoteagent.v1.RelayErrorDetail","value":"` + urlSafeWithWs + `"},` +
		`{"type":"ignored.bad","value":"!!!"},` +
		`{"type":"","value":"` + unpadded + `"}` +
		`]}`

	ev := &corev1.RelayRpcResultEvent{
		OpId:         42,
		HttpStatus:   412,
		ContentType:  "application/json; charset=utf-8",
		RawErrorBody: []byte(body),
		RelayEpoch:   "epoch-7",
	}
	got := security.NormalizeRelayRpcResult(ev)
	if got.OpId != 42 || got.RelayEpoch != "epoch-7" {
		t.Fatalf("unexpected envelope fields: %+v", got)
	}
	if got.ConnectCode != security.ConnectCodeFailedPrecondition {
		t.Fatalf("connectCode = %d, want %d", got.ConnectCode, security.ConnectCodeFailedPrecondition)
	}
	if got.DiagnosticMessage != "relay version mismatch" {
		t.Fatalf("diagnosticMessage = %q", got.DiagnosticMessage)
	}
	if len(got.ErrorDetails) != 2 {
		t.Fatalf("expected 2 valid details, got %d", len(got.ErrorDetails))
	}
	for i, d := range got.ErrorDetails {
		if d.TypeName != "remoteagent.v1.RelayErrorDetail" || !bytes.Equal(d.Value, rawBytes) {
			t.Errorf("detail[%d] mismatch: %+v", i, d)
		}
	}

	// Non-primitive JSON fields must not fail decoding; valid details still pass through.
	malformed := `{"code":{"nested":1},"message":["bad"],"details":["not-an-object",{"type":{},"value":[]},{"type":123,"value":true},{"type":"remoteagent.v1.RelayErrorDetail","value":"` + unpadded + `"}]}`
	gotMalformed := security.NormalizeRelayRpcResult(&corev1.RelayRpcResultEvent{
		OpId:         43,
		HttpStatus:   412,
		ContentType:  "application/json",
		RawErrorBody: []byte(malformed),
	})
	if gotMalformed.ConnectCode != security.ConnectCodeFailedPrecondition {
		t.Fatalf("malformed fallback code = %d, want %d", gotMalformed.ConnectCode, security.ConnectCodeFailedPrecondition)
	}
	if gotMalformed.DiagnosticMessage != "HTTP 412" {
		t.Fatalf("malformed fallback message = %q, want HTTP 412", gotMalformed.DiagnosticMessage)
	}
	if len(gotMalformed.ErrorDetails) != 1 || !bytes.Equal(gotMalformed.ErrorDetails[0].Value, rawBytes) {
		t.Fatalf("malformed details = %+v", gotMalformed.ErrorDetails)
	}

	// Non-JSON HTML proxy error falls back cleanly to HTTP status.
	gotHTML := security.NormalizeRelayRpcResult(&corev1.RelayRpcResultEvent{
		OpId:         44,
		HttpStatus:   502,
		ContentType:  "text/html",
		RawErrorBody: []byte("<html>502 Bad Gateway</html>"),
	})
	if gotHTML.ConnectCode != security.ConnectCodeUnavailable || gotHTML.DiagnosticMessage != "HTTP 502" || len(gotHTML.ErrorDetails) != 0 {
		t.Fatalf("html fallback = %+v", gotHTML)
	}

	// Already-decoded transport errors and 2xx responses pass through untouched.
	okEv := &corev1.RelayRpcResultEvent{OpId: 45, HttpStatus: 200, ResponseBytes: []byte("ok")}
	if security.NormalizeRelayRpcResult(okEv) != okEv {
		t.Fatalf("200 OK should pass through unchanged")
	}
	netEv := &corev1.RelayRpcResultEvent{OpId: 46, ConnectCode: security.ConnectCodeDeadlineExceeded, NetworkError: true, DiagnosticMessage: "timeout"}
	if security.NormalizeRelayRpcResult(netEv) != netEv {
		t.Fatalf("pre-decoded transport error should pass through unchanged")
	}
}

func TestSyncEngineEmitsPathAndDecodesRawHttpErrorBody(t *testing.T) {
	eng := NewEngine()
	prev, ctx := eng.BeginStep()
	opID := eng.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD,
		"tok",
		10_000,
		"att-1",
		[]byte{1, 2},
		&pendingRelayRpc{kind: relayRpcForward, requestID: "req-1", attemptID: "att-1", epoch: "ep-1"},
	)
	res := eng.EndStep(prev, ctx)
	var rpcEff *corev1.RelayRpcEffect
	for _, eff := range res.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.OpId == opID {
			rpcEff = r
			break
		}
	}
	if rpcEff == nil {
		t.Fatalf("expected RelayRpcEffect for op %d", opID)
	}
	if rpcEff.Path != "/remoteagent.v1.ClientService/Forward" {
		t.Fatalf("RelayRpcEffect.Path = %q, want /remoteagent.v1.ClientService/Forward", rpcEff.Path)
	}

	// Simulate raw HTTP 503 response carrying Connect JSON + NotForwarded detail.
	nfBytes, err := proto.Marshal(&v1.NotForwarded{
		AttemptId:  "att-1",
		RelayEpoch: "ep-1",
		Reason:     "machine_offline",
	})
	if err != nil {
		t.Fatal(err)
	}
	errJSON := `{"code":"unavailable","message":"offline","details":[{"type":"remoteagent.v1.NotForwarded","value":"` + base64.RawStdEncoding.EncodeToString(nfBytes) + `"}]}`
	rawEv := &corev1.RelayRpcResultEvent{
		OpId:         opID,
		HttpStatus:   503,
		ContentType:  "application/json",
		RawErrorBody: []byte(errJSON),
		RelayEpoch:   "ep-1",
	}
	norm := security.NormalizeRelayRpcResult(rawEv)
	nf, ok := parseNotForwardedDetail(norm.ErrorDetails, "att-1", "ep-1")
	if !ok || nf.Reason != "machine_offline" {
		t.Fatalf("expected parsed NotForwarded detail, got ok=%v nf=%+v", ok, nf)
	}
}

func TestNormalizeRelayRpcResultTransportErrorKinds(t *testing.T) {
	cases := []struct {
		name           string
		kind           corev1.RelayTransportErrorKind
		diag           string
		wantCode       int32
		wantNetwork    bool
		wantUnresolved bool
		wantDiag       string
	}{
		{
			name:        "canceled default",
			kind:        corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_CANCELED,
			wantCode:    security.ConnectCodeCanceled,
			wantNetwork: false,
			wantDiag:    "canceled",
		},
		{
			name:        "timeout default",
			kind:        corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
			wantCode:    security.ConnectCodeDeadlineExceeded,
			wantNetwork: true,
			wantDiag:    "connection timed out",
		},
		{
			name:           "dns unresolved default",
			kind:           corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_DNS_UNRESOLVED,
			wantCode:       security.ConnectCodeUnavailable,
			wantNetwork:    true,
			wantUnresolved: true,
			wantDiag:       "unresolved host",
		},
		{
			name:        "network with custom diagnostic",
			kind:        corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			diag:        "connection reset",
			wantCode:    security.ConnectCodeUnavailable,
			wantNetwork: true,
			wantDiag:    "connection reset",
		},
		{
			name:        "invalid input with custom diagnostic",
			kind:        corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT,
			diag:        "missing relay server",
			wantCode:    security.ConnectCodeInvalidArgument,
			wantNetwork: false,
			wantDiag:    "missing relay server",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := security.NormalizeRelayRpcResult(&corev1.RelayRpcResultEvent{
				OpId:               77,
				RelayEpoch:         "ep-t",
				TransportErrorKind: tc.kind,
				DiagnosticMessage:  tc.diag,
			})
			if got.OpId != 77 || got.RelayEpoch != "ep-t" || got.TransportErrorKind != tc.kind {
				t.Fatalf("envelope mismatch: %+v", got)
			}
			if got.ConnectCode != tc.wantCode || got.NetworkError != tc.wantNetwork || got.UnresolvedHost != tc.wantUnresolved || got.DiagnosticMessage != tc.wantDiag {
				t.Fatalf("got code=%d net=%v unresolved=%v diag=%q, want code=%d net=%v unresolved=%v diag=%q",
					got.ConnectCode, got.NetworkError, got.UnresolvedHost, got.DiagnosticMessage,
					tc.wantCode, tc.wantNetwork, tc.wantUnresolved, tc.wantDiag)
			}
			if !isRelayRpcError(got) {
				t.Fatalf("expected isRelayRpcError=true for %v", tc.kind)
			}
		})
	}
}

func TestSyncEngineEmitRelayRpcAlwaysSetsPositiveTimeout(t *testing.T) {
	eng := NewEngine()
	prev, ctx := eng.BeginStep()
	opID := eng.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES,
		"tok",
		0,
		"",
		nil,
		&pendingRelayRpc{kind: relayRpcDevices},
	)
	res := eng.EndStep(prev, ctx)
	for _, eff := range res.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.OpId == opID {
			if r.TimeoutMs != relayRpcDefaultTimeoutMs {
				t.Fatalf("TimeoutMs = %d, want %d", r.TimeoutMs, relayRpcDefaultTimeoutMs)
			}
			return
		}
	}
	t.Fatalf("expected RelayRpcEffect for op %d", opID)
}
