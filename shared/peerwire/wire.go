package peerwire

import (
	"encoding/binary"
	"encoding/hex"
)

func uvarint(buf []byte) (uint64, int) {
	return binary.Uvarint(buf)
}

func appendUvarint(out []byte, v uint64) []byte {
	return binary.AppendUvarint(out, v)
}

func appendBig(out []byte, v uint64, size int) []byte {
	for i := size - 1; i >= 0; i-- {
		out = append(out, byte(v>>(8*i)))
	}
	return out
}

func appendHex(out []byte, b []byte) []byte {
	return hex.AppendEncode(out, b)
}
