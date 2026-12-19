package devicesec

// Post-quantum key and signature sizes (ML-KEM-768, MLKEM768-X25519, ML-DSA-65).
const (
	MLKEM768SeedSize          = 64
	MLKEM768PublicKeySize     = 1184
	MLKEM768CiphertextSize    = 1088
	MLKEM768HybridPublicSize  = MLKEM768PublicKeySize + 32  // 1216 B: mlkemPub || x25519Pub
	MLKEM768HybridEncSize     = MLKEM768CiphertextSize + 32 // 1120 B: ctPQ || ctX25519
	MLDSA65SeedSize           = 32
	MLDSA65PublicKeySize      = 1952
	MLDSA65SignatureSize      = 3309
	MLDSA65MaxContextSize     = 255
	GrantAlgX25519            = 1
	GrantAlgMLKEM768X25519    = 2
)

// PQVerifyFunc verifies a FIPS 204 ML-DSA-65 signature over message with
// explicit context string.
type PQVerifyFunc func(publicKey, message []byte, context string, signature []byte) bool

var registeredPQVerifier PQVerifyFunc

// RegisterPQVerifier installs the ML-DSA-65 verifier used by VerifyMLDSA65.
// Callers must invoke this during package init (single-threaded before main),
// keeping shared/devicesec free of external cryptographic dependencies and sync.
func RegisterPQVerifier(fn PQVerifyFunc) {
	if fn != nil {
		registeredPQVerifier = fn
	}
}

// VerifyMLDSA65 verifies a FIPS 204 ML-DSA-65 signature. Fails closed when no
// verifier is registered or any input length is invalid.
func VerifyMLDSA65(publicKey, message []byte, context string, signature []byte) bool {
	if registeredPQVerifier == nil {
		return false
	}
	if len(publicKey) != MLDSA65PublicKeySize || len(signature) != MLDSA65SignatureSize || len(context) > MLDSA65MaxContextSize {
		return false
	}
	return registeredPQVerifier(publicKey, message, context, signature)
}
