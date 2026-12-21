package devicesec

import "bytes"

// PairTrustDescriptor is committed before the joiner's ephemeral key is known.
// It binds the immutable genesis anchor and the approver, not a mutable
// authority key.
func PairTrustDescriptor(p Pin, approver string) ([]byte, error) {
	if !deviceID(p.Account) || p.Domain == (Hash{}) || p.Genesis == (Hash{}) || !deviceID(approver) {
		return nil, ErrInvalid
	}
	e := Encoder{B: []byte("ra3/pair-trust\x00")}
	e.Str(p.Account)
	e.Raw(p.Domain[:])
	e.Raw(p.Genesis[:])
	e.Str(approver)
	return e.B, nil
}

// ParsePairTrustDescriptor reads the public descriptor bound by the pairing
// commitment and the SAS transcript. It carries no secret.
func ParsePairTrustDescriptor(b []byte) (Pin, string, error) {
	var p Pin
	e := Encoder{B: []byte("ra3/pair-trust\x00")}
	if len(e.B) > len(b) || !bytes.Equal(b[:len(e.B)], e.B) {
		return p, "", ErrInvalid
	}
	d := decoder{b: b[len(e.B):]}
	p.Account = d.str()
	p.Domain = d.hash()
	p.Genesis = d.hash()
	approver := d.str()
	if d.done() != nil || !deviceID(p.Account) || p.Domain == (Hash{}) || p.Genesis == (Hash{}) || !deviceID(approver) {
		return Pin{}, "", ErrInvalid
	}
	return p, approver, nil
}
