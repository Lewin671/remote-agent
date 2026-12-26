package deviceauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// Prepare compresses and seals an uncompressed payload with a random nonce
// and no storage write.
func (e *Endpoint) Prepare(h devicesec.Header, sessionSeed, plain []byte) (devicesec.Ciphertext, error) {
	return e.prepare(h, sessionSeed, plain, true)
}

// PrepareUncompressed seals without compression, so the ciphertext's
// length depends only on the payload's length (a shared file's blocks).
func (e *Endpoint) PrepareUncompressed(h devicesec.Header, sessionSeed, plain []byte) (devicesec.Ciphertext, error) {
	return e.prepare(h, sessionSeed, plain, false)
}

func (e *Endpoint) prepare(h devicesec.Header, sessionSeed, plain []byte, compress bool) (devicesec.Ciphertext, error) {
	if h.Compression != 0 || len(plain) > devicesec.MaxCipherBytes-16 {
		return devicesec.Ciphertext{}, devicesec.ErrInvalid
	}
	// Compression can be CPU-intensive; keep it outside the endpoint gate.
	if compress && h.Purpose != devicesec.SessionKey && h.Purpose != devicesec.Image && h.Purpose.Kind() != 0 && len(plain) > 256 {
		if packed := pack(plain); packed != nil {
			plain, h.Compression = packed, 1
		}
	}

	var edPriv [ed25519.PrivateKeySize]byte
	var purposeKey [32]byte
	var secret [32]byte
	defer clear(edPriv[:])
	defer clear(purposeKey[:])
	defer clear(secret[:])

	e.mu.Lock()
	if e.closed || !e.data.Member || len(e.data.Secret) != 32 || len(e.cachedEdPriv) != ed25519.PrivateKeySize {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	head := chainHead(e.data)
	if !head.Core.IsPQ() {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	sh := e.cachedHeadHash
	if !e.cachedHeadHashOK {
		var err error
		sh, err = head.Hash()
		if err != nil {
			e.mu.Unlock()
			return devicesec.Ciphertext{}, devicesec.ErrUntrusted
		}
	}
	h.Account = e.data.Pin.Account
	h.Domain = e.data.Pin.Domain
	h.Epoch = head.Core.Epoch
	h.State = sh
	h.ContentEpoch = head.Core.ContentEpoch
	h.Sender = e.data.MemberID
	// Check the caller's scope before sealing, so a bad header
	// cannot seal for another scope.
	if h.ScopeWithHash(head, sh) != nil {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	copy(edPriv[:], e.cachedEdPriv)
	pkID := purposeKeyID{contentEpoch: h.ContentEpoch, purpose: h.Purpose}
	hasPurposeKey := false
	if pk, ok := e.cachedPurposeKeys[pkID]; ok && len(pk) == 32 {
		copy(purposeKey[:], pk)
		hasPurposeKey = true
	} else {
		copy(secret[:], e.data.Secret)
	}
	headEpoch := e.cachedHeadEpoch
	e.mu.Unlock()

	if !hasPurposeKey {
		derived, err := devicesec.DerivePurposeKey(secret[:], h)
		if err != nil {
			return devicesec.Ciphertext{}, err
		}
		copy(purposeKey[:], derived)
		e.mu.Lock()
		if !e.closed && e.cachedHeadEpoch == headEpoch {
			if e.cachedPurposeKeys == nil {
				e.cachedPurposeKeys = make(map[purposeKeyID][]byte, 8)
			}
			if _, exists := e.cachedPurposeKeys[pkID]; !exists {
				e.cachedPurposeKeys[pkID] = derived
				derived = nil
			}
		}
		e.mu.Unlock()
		if derived != nil {
			clear(derived)
		}
	}

	c, originMsg, err := devicesec.NewCiphertextWithPurposeKey(purposeKey[:], sessionSeed, h, plain, rand.Reader)
	if err != nil {
		return devicesec.Ciphertext{}, err
	}
	c.Origin = ed25519.Sign(ed25519.PrivateKey(edPriv[:]), originMsg)
	return c, nil
}

// Open opens a live or stored envelope. Live control envelopes additionally
// require the head lease to be valid and the envelope's content epoch to be
// the head's. Stored history is verified against its own state only.
func (e *Endpoint) Open(w devicesec.Wire, sessionSeed []byte, live bool, now uint64) (devicesec.Header, []byte, error) {
	h, plain, err := e.openAuthenticated(w, sessionSeed, live, now)
	if err != nil {
		return h, nil, err
	}
	if err := ValidateBody(h, plain); err != nil {
		return h, nil, err
	}
	return h, plain, nil
}

// Acceptance compares authenticated payload identity before business structure
// validation. Public history readers still use Open's full body checks.
func (e *Endpoint) openAuthenticated(w devicesec.Wire, sessionSeed []byte, live bool, now uint64) (devicesec.Header, []byte, error) {
	h, err := devicesec.ParseHeader(w.Header)
	if err != nil {
		return h, nil, err
	}

	var purposeKey [32]byte
	var secret []byte
	defer clear(purposeKey[:])
	defer func() { clear(secret) }()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return h, nil, ErrStorage
	}
	s, ok := e.data.States[h.Epoch]
	if !ok {
		e.mu.Unlock()
		return h, nil, ErrUnknown
	}
	effectiveNow := max(now, e.data.Floor)
	// A clock rolled back behind the persisted floor pauses remote control
	// until it catches up; viewing history and events keep working.
	if live && h.Purpose.Control() && (now+devicesec.MaxClockSkew < e.data.Floor || e.leaseValidLocked(effectiveNow) != nil) {
		e.mu.Unlock()
		return h, nil, devicesec.ErrStale
	}
	head := chainHead(e.data)
	stateHash, okHash := e.stateHashLocked(h.Epoch)
	if !okHash {
		e.mu.Unlock()
		return h, nil, devicesec.ErrInvalid
	}
	pin := e.data.Pin
	pkID := purposeKeyID{contentEpoch: h.ContentEpoch, purpose: h.Purpose}
	hasPurposeKey := false
	if h.Account == pin.Account && h.Domain == pin.Domain {
		if pk, ok := e.cachedPurposeKeys[pkID]; ok && len(pk) == 32 {
			copy(purposeKey[:], pk)
			hasPurposeKey = true
		}
	}
	if !hasPurposeKey {
		secret, err = e.contentSecretLocked(h.ContentEpoch)
		if err != nil {
			e.mu.Unlock()
			return h, nil, err
		}
	}
	headEpoch := e.cachedHeadEpoch
	e.mu.Unlock()

	if !hasPurposeKey {
		derived, err := devicesec.DerivePurposeKeyRaw(secret, pin.Account, pin.Domain, h.ContentEpoch, h.Purpose)
		if err != nil {
			return h, nil, err
		}
		copy(purposeKey[:], derived)
		e.mu.Lock()
		if !e.closed && e.cachedHeadEpoch == headEpoch && e.data.Pin == pin {
			if e.cachedPurposeKeys == nil {
				e.cachedPurposeKeys = make(map[purposeKeyID][]byte, 8)
			}
			if _, exists := e.cachedPurposeKeys[pkID]; !exists {
				e.cachedPurposeKeys[pkID] = derived
				derived = nil
			}
		}
		e.mu.Unlock()
		if derived != nil {
			clear(derived)
		}
	}

	// Body validation is the caller's: Open and AcceptWith apply it.
	return w.OpenParsedWithPurposeKey(purposeKey[:], sessionSeed, h, s, stateHash, head, live, effectiveNow)
}

// Accept uses process-local running coordination and durable at-most-once admission.
func (e *Endpoint) Accept(w devicesec.Wire, sessionSeed []byte, now uint64, fn func(devicesec.Header, []byte) (Completion, error)) ([]byte, error) {
	return e.AcceptWith(context.Background(), w, sessionSeed, now, AcceptOptions{}, fn)
}
