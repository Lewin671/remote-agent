package devicesec

import (
	"bytes"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// Projection builds the unauthenticated routing header projection from h.
// The canonical Header is authenticated as the AEAD AAD.
func Projection(h Header) *v1.Header {
	return &v1.Header{
		Version:     Version,
		Kind:        v1.PayloadKind(h.Kind),
		MachineId:   h.Machine,
		SessionId:   h.Session,
		RequestId:   h.Request,
		Seq:         h.Seq,
		DeadlineMs:  int64(h.Deadline),
		Sender:      h.Sender,
		Compression: v1.Compression(h.Compression),
	}
}

// ToProtoEnvelope converts a canonical signed Ciphertext (Wire) to a wire v1.Envelope.
func ToProtoEnvelope(w Ciphertext) (*v1.Envelope, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	h, err := ParseHeader(w.Header)
	if err != nil {
		return nil, err
	}
	raw, err := proto.Marshal(Projection(h))
	if err != nil {
		return nil, err
	}
	return &v1.Envelope{
		Header:         raw,
		Nonce:          bytes.Clone(w.Nonce),
		Ciphertext:     bytes.Clone(w.Cipher),
		Signature:      bytes.Clone(w.Origin),
		SecurityHeader: bytes.Clone(w.Header),
	}, nil
}

// FromProtoEnvelopeBorrowedParsed validates unknown fields, header size and projection
// consistency, and wire constraints before returning a Ciphertext that borrows slices
// from env alongside the already-parsed Header. Callers must treat returned slices as
// immutable for as long as env is not mutated.
func FromProtoEnvelopeBorrowedParsed(env *v1.Envelope) (Ciphertext, Header, error) {
	// v1.Envelope has only bytes fields (no nested messages), so checking top-level
	// unknown fields is exact and avoids reflective Range walks.
	if env == nil || len(env.Header) > MaxHeaderBytes || len(env.ProtoReflect().GetUnknown()) != 0 {
		return Ciphertext{}, Header{}, ErrInvalid
	}
	raw := Ciphertext{
		Header: env.SecurityHeader,
		Nonce:  env.Nonce,
		Cipher: env.Ciphertext,
		Origin: env.Signature,
	}
	if err := raw.validate(); err != nil {
		return Ciphertext{}, Header{}, err
	}
	h, err := ParseHeader(raw.Header)
	if err != nil {
		return Ciphertext{}, Header{}, err
	}
	// v1.Header has only scalar/string fields (no nested messages), so unmarshal +
	// unknown-field length check + direct 9-field comparison is exact and avoids
	// allocating Projection(h) or invoking reflective proto.Equal.
	var projection v1.Header
	if proto.Unmarshal(env.Header, &projection) != nil || len(projection.ProtoReflect().GetUnknown()) != 0 ||
		projection.Version != Version ||
		projection.Kind != v1.PayloadKind(h.Kind) ||
		projection.MachineId != h.Machine ||
		projection.SessionId != h.Session ||
		projection.RequestId != h.Request ||
		projection.Seq != h.Seq ||
		projection.DeadlineMs != int64(h.Deadline) ||
		projection.Sender != h.Sender ||
		projection.Compression != v1.Compression(h.Compression) {
		return Ciphertext{}, Header{}, ErrUntrusted
	}
	return raw, h, nil
}

// FromProtoEnvelope validates unknown fields, header size and projection consistency,
// and wire constraints before returning an owned canonical Ciphertext (Wire).
func FromProtoEnvelope(env *v1.Envelope) (Ciphertext, error) {
	raw, _, err := FromProtoEnvelopeBorrowedParsed(env)
	if err != nil {
		return Ciphertext{}, err
	}
	return Ciphertext{
		Header: bytes.Clone(raw.Header),
		Nonce:  bytes.Clone(raw.Nonce),
		Cipher: bytes.Clone(raw.Cipher),
		Origin: bytes.Clone(raw.Origin),
	}, nil
}
