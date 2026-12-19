package security

import (
	"bytes"
	"compress/flate"
	"io"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func deflateCompress(plain []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func deflateDecompress(compressed []byte, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = devicesec.MaxPairChainBytes
	}
	r := flate.NewReader(bytes.NewReader(compressed))
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, int64(maxBytes)+1))
	if err != nil {
		return nil, devicesec.ErrInvalid
	}
	if len(out) > maxBytes {
		return nil, devicesec.ErrInvalid
	}
	return out, nil
}
