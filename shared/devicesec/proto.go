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

// FromProtoEnvelope validates unknown fields, header size and projection consistency,
// and wire constraints before returning a canonical Ciphertext (Wire).
func FromProtoEnvelope(env *v1.Envelope) (Ciphertext, error) {
	if env == nil || len(env.Header) > MaxHeaderBytes || HasUnknownFields(env) {
		return Ciphertext{}, ErrInvalid
	}
	raw := Ciphertext{
		Header: env.SecurityHeader,
		Nonce:  env.Nonce,
		Cipher: env.Ciphertext,
		Origin: env.Signature,
	}
	if err := raw.validate(); err != nil {
		return Ciphertext{}, err
	}
	h, err := ParseHeader(raw.Header)
	if err != nil {
		return Ciphertext{}, err
	}
	var projection v1.Header
	if UnmarshalKnown(env.Header, &projection) != nil || !proto.Equal(&projection, Projection(h)) {
		return Ciphertext{}, ErrUntrusted
	}
	return Ciphertext{
		Header: bytes.Clone(raw.Header),
		Nonce:  bytes.Clone(raw.Nonce),
		Cipher: bytes.Clone(raw.Cipher),
		Origin: bytes.Clone(raw.Origin),
	}, nil
}
