package security

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

var relayRpcPaths = map[corev1.RelayRpcMethod]string{
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:    "/remoteagent.v1.ClientService/GetSecurityStates",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:     "/remoteagent.v1.ClientService/PutSecurityState",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PIN_SECURITY_DOMAIN:    "/remoteagent.v1.ClientService/PinSecurityDomain",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_CREATE_PAIRING:         "/remoteagent.v1.PairingService/CreatePairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING:           "/remoteagent.v1.PairingService/PeekPairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_JOIN_PAIRING:           "/remoteagent.v1.PairingService/JoinPairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_REVEAL_PAIRING:         "/remoteagent.v1.PairingService/RevealPairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_APPROVE_PAIRING:        "/remoteagent.v1.PairingService/ApprovePairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING:            "/remoteagent.v1.PairingService/GetPairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_CANCEL_PAIRING:         "/remoteagent.v1.PairingService/CancelPairing",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE: "/remoteagent.v1.RecoveryService/GetRecoveryChallenge",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CONTEXT:   "/remoteagent.v1.RecoveryService/GetRecoveryContext",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_SUBMIT_RECOVERY:        "/remoteagent.v1.RecoveryService/SubmitRecovery",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_COMPLETE_RECOVERY:      "/remoteagent.v1.RecoveryService/CompleteRecovery",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_MACHINE_RECORDS: "/remoteagent.v1.ClientService/DeleteMachineRecords",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:         "/remoteagent.v1.ClientService/DeleteAccount",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:          "/remoteagent.v1.AuthService/GetChallenge",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:                  "/remoteagent.v1.AuthService/Login",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SIGNUP_CHALLENGE:   "/remoteagent.v1.AuthService/GetSignupChallenge",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE:        "/remoteagent.v1.AuthService/RegisterDevice",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META:        "/remoteagent.v1.ClientService/PutDeviceMeta",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:           "/remoteagent.v1.ClientService/ListDevices",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:          "/remoteagent.v1.ClientService/ListMachines",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS:      "/remoteagent.v1.ClientService/GetAccountPrefs",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS:      "/remoteagent.v1.ClientService/PutAccountPrefs",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:   "/remoteagent.v1.ClientService/ListRemoteSessions",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS:             "/remoteagent.v1.ClientService/GetEvents",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD:                "/remoteagent.v1.ClientService/Forward",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_IMAGE:              "/remoteagent.v1.ClientService/GetImage",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PUSH_KEY:           "/remoteagent.v1.ClientService/GetPushKey",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION:  "/remoteagent.v1.ClientService/SetPushSubscription",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET:        "/remoteagent.v1.ClientService/SetPushTarget",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_PQ_KEYS:     "/remoteagent.v1.ClientService/PutDevicePQKeys",
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ:                "/healthz",
}

// RelayRpcPath returns the canonical HTTP/Connect path for a RelayRpcMethod.
func RelayRpcPath(method corev1.RelayRpcMethod) string {
	return relayRpcPaths[method]
}

var connectNameToCode = map[string]int32{
	"canceled":            ConnectCodeCanceled,
	"unknown":             ConnectCodeUnknown,
	"invalid_argument":    ConnectCodeInvalidArgument,
	"deadline_exceeded":   ConnectCodeDeadlineExceeded,
	"not_found":           ConnectCodeNotFound,
	"already_exists":      ConnectCodeAlreadyExists,
	"permission_denied":   ConnectCodePermissionDenied,
	"resource_exhausted":  ConnectCodeResourceExhausted,
	"failed_precondition": ConnectCodeFailedPrecondition,
	"aborted":             ConnectCodeAborted,
	"out_of_range":        ConnectCodeOutOfRange,
	"unimplemented":       ConnectCodeUnimplemented,
	"internal":            ConnectCodeInternal,
	"unavailable":         ConnectCodeUnavailable,
	"data_loss":           ConnectCodeDataLoss,
	"unauthenticated":     ConnectCodeUnauthenticated,
}

// ConnectCodeFromName maps a canonical snake_case Connect error code name to its numeric code.
func ConnectCodeFromName(name string) (int32, bool) {
	code, ok := connectNameToCode[strings.ToLower(strings.TrimSpace(name))]
	return code, ok
}

// ConnectCodeFromHTTPStatus maps an HTTP error status code to a fallback ConnectRPC status code.
func ConnectCodeFromHTTPStatus(status int32) int32 {
	switch status {
	case 400:
		return ConnectCodeInvalidArgument
	case 401:
		return ConnectCodeUnauthenticated
	case 403:
		return ConnectCodePermissionDenied
	case 404:
		return ConnectCodeNotFound
	case 408, 504:
		return ConnectCodeDeadlineExceeded
	case 409:
		return ConnectCodeAborted
	case 412:
		return ConnectCodeFailedPrecondition
	case 429:
		return ConnectCodeResourceExhausted
	case 499:
		return ConnectCodeCanceled
	case 502, 503:
		return ConnectCodeUnavailable
	default:
		if status >= 500 && status <= 599 {
			return ConnectCodeInternal
		}
		return ConnectCodeUnknown
	}
}

func decodeConnectDetailBase64(raw string) ([]byte, bool) {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '-':
			b.WriteByte('+')
		case '_':
			b.WriteByte('/')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := b.String()
	if cleaned == "" {
		return nil, false
	}
	if rem := len(cleaned) % 4; rem != 0 {
		cleaned += strings.Repeat("=", 4-rem)
	}
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil || len(decoded) == 0 {
		return nil, false
	}
	return decoded, true
}

// RpcErrorDetail is a decoded Connect error detail entry extracted from raw HTTP JSON.
type RpcErrorDetail struct {
	TypeName string
	Value    []byte
}

// NormalizedRelayRpcResult is the Core-internal representation of a RelayRpcResultEvent
// after normalizing structured transport_error_kind and raw HTTP/Connect error bodies.
type NormalizedRelayRpcResult struct {
	OpID               uint64
	ResponseBytes      []byte
	RelayEpoch         string
	ConnectCode        int32
	ErrorDetails       []RpcErrorDetail
	NetworkError       bool
	UnresolvedHost     bool
	DiagnosticMessage  string
	HTTPStatus         int32
	TransportErrorKind corev1.RelayTransportErrorKind
}

// ParseConnectErrorBody decodes a Connect HTTP error response (status + optional Connect JSON body
// with code, message, and base64-encoded protobuf details) into canonical Connect metadata.
func ParseConnectErrorBody(
	httpStatus int32,
	contentType string,
	body []byte,
	fallbackMsg string,
) (code int32, msg string, details []RpcErrorDetail) {
	code = ConnectCodeFromHTTPStatus(httpStatus)
	msg = fallbackMsg
	if msg == "" {
		msg = "HTTP " + strconv.Itoa(int(httpStatus))
	}
	if len(body) == 0 {
		return code, msg, nil
	}
	ctLower := strings.ToLower(contentType)
	if ctLower != "" && !strings.Contains(ctLower, "json") && !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return code, msg, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return code, msg, nil
	}
	if rawCode, ok := obj["code"]; ok {
		var codeStr string
		if json.Unmarshal(rawCode, &codeStr) == nil {
			if mapped, ok := ConnectCodeFromName(codeStr); ok {
				code = mapped
			}
		}
	}
	if rawMsg, ok := obj["message"]; ok {
		var msgStr string
		if json.Unmarshal(rawMsg, &msgStr) == nil && msgStr != "" {
			msg = msgStr
		}
	}
	if rawDetails, ok := obj["details"]; ok {
		var list []json.RawMessage
		if json.Unmarshal(rawDetails, &list) == nil {
			for _, itemRaw := range list {
				var item map[string]json.RawMessage
				if json.Unmarshal(itemRaw, &item) != nil || item == nil {
					continue
				}
				var typeName, rawVal string
				if json.Unmarshal(item["type"], &typeName) != nil || typeName == "" {
					continue
				}
				if json.Unmarshal(item["value"], &rawVal) != nil || rawVal == "" {
					continue
				}
				if val, ok := decodeConnectDetailBase64(rawVal); ok {
					details = append(details, RpcErrorDetail{
						TypeName: typeName,
						Value:    val,
					})
				}
			}
		}
	}
	return code, msg, details
}

// NormalizeRelayRpcResult normalizes structured transport_error_kind and raw HTTP
// error metadata (http_status + content_type + raw_error_body) into canonical
// ConnectCode, NetworkError, UnresolvedHost, DiagnosticMessage, and ErrorDetails.
func NormalizeRelayRpcResult(ev *corev1.RelayRpcResultEvent) *NormalizedRelayRpcResult {
	if ev == nil {
		return nil
	}
	if ev.TransportErrorKind != corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NONE {
		var code int32
		var networkErr, unresolvedHost bool
		var defaultMsg string
		switch ev.TransportErrorKind {
		case corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_CANCELED:
			code = ConnectCodeCanceled
			defaultMsg = "canceled"
		case corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT:
			code = ConnectCodeDeadlineExceeded
			networkErr = true
			defaultMsg = "connection timed out"
		case corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_DNS_UNRESOLVED:
			code = ConnectCodeUnavailable
			networkErr = true
			unresolvedHost = true
			defaultMsg = "unresolved host"
		case corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK:
			code = ConnectCodeUnavailable
			networkErr = true
			defaultMsg = "network error"
		case corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT:
			code = ConnectCodeInvalidArgument
			defaultMsg = "invalid argument"
		default:
			code = ConnectCodeUnknown
			defaultMsg = "unknown error"
		}
		msg := ev.DiagnosticMessage
		if msg == "" {
			msg = defaultMsg
		}
		return &NormalizedRelayRpcResult{
			OpID:               ev.OpId,
			ResponseBytes:      ev.ResponseBytes,
			RelayEpoch:         ev.RelayEpoch,
			ConnectCode:        code,
			NetworkError:       networkErr,
			UnresolvedHost:     unresolvedHost,
			DiagnosticMessage:  msg,
			HTTPStatus:         ev.HttpStatus,
			TransportErrorKind: ev.TransportErrorKind,
		}
	}
	if ev.HttpStatus != 0 && (ev.HttpStatus < 200 || ev.HttpStatus >= 300) {
		code, msg, details := ParseConnectErrorBody(ev.HttpStatus, ev.ContentType, ev.RawErrorBody, ev.DiagnosticMessage)
		return &NormalizedRelayRpcResult{
			OpID:               ev.OpId,
			ResponseBytes:      ev.ResponseBytes,
			RelayEpoch:         ev.RelayEpoch,
			ConnectCode:        code,
			ErrorDetails:       details,
			DiagnosticMessage:  msg,
			HTTPStatus:         ev.HttpStatus,
			TransportErrorKind: ev.TransportErrorKind,
		}
	}
	return &NormalizedRelayRpcResult{
		OpID:               ev.OpId,
		ResponseBytes:      ev.ResponseBytes,
		RelayEpoch:         ev.RelayEpoch,
		DiagnosticMessage:  ev.DiagnosticMessage,
		HTTPStatus:         ev.HttpStatus,
		TransportErrorKind: ev.TransportErrorKind,
	}
}
