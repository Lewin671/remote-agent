//go:build js && wasm

package corebind

import (
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// OpenNotifyStart dispatches a SecurityOpenNotifyEvent directly without
// requiring the Web Service Worker to bundle protobuf schemas or runtimes.
func (c *Core) OpenNotifyStart(
	nowMs int64,
	recordBlob, rawEnvelope []byte,
	expectedKind int32,
	sessionID, machineID, tag, eventKey, fallbackBody string,
) (*corev1.EffectBatch, error) {
	if c == nil {
		return nil, errNilCore
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner == nil {
		return nil, errNilCore
	}
	fb := fallbackBody
	return c.inner.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{
			Security: &corev1.SecurityEvent{
				Event: &corev1.SecurityEvent_SecurityOpenNotify{
					SecurityOpenNotify: &corev1.SecurityOpenNotifyEvent{
						OpId:         1,
						RecordBlob:   recordBlob,
						RawEnvelope:  rawEnvelope,
						NowMs:        nowMs,
						SessionId:    sessionID,
						Tag:          tag,
						MachineId:    machineID,
						ExpectedKind: v1.NotifyKind(expectedKind),
						EventKey:     eventKey,
						FallbackBody: &fb,
					},
				},
			},
		},
	}), nil
}

// OpenNotifyKeyAgreed dispatches a SecurityKeyAgreedEvent directly for the
// Web Service Worker push-notification decryption flow.
func (c *Core) OpenNotifyKeyAgreed(nowMs int64, opID uint64, shared []byte, errMsg string) (*corev1.EffectBatch, error) {
	if c == nil {
		return nil, errNilCore
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner == nil {
		return nil, errNilCore
	}
	return c.inner.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{
			Security: &corev1.SecurityEvent{
				Event: &corev1.SecurityEvent_SecurityKeyAgreed{
					SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{
						OpId:   opID,
						Shared: shared,
						Error:  errMsg,
					},
				},
			},
		},
	}), nil
}
