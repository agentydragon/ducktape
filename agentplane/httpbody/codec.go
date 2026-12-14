// Package httpbody compresses detached HTTP body fragments without changing
// the bytes that Sampler hashes and sends to History.
package httpbody

import (
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Format is the value of the payload_format column in both body tables.
type Format string

const (
	MaxBytes        = 1 << 20
	Identity Format = "identity"
	Zstd     Format = "zstd"
)

var encoder = sync.OnceValues(func() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(3)), zstd.WithEncoderConcurrency(1))
})

var decoder = sync.OnceValues(func() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxBytes), zstd.WithDecodeAllCapLimit(true))
})

// Encode returns one standalone zstd frame. Store the format and original
// byte count separately so readers can budget a page without decompressing it.
func Encode(payload []byte) ([]byte, error) {
	if len(payload) == 0 || len(payload) > MaxBytes {
		return nil, errors.New("invalid HTTP body fragment size")
	}
	w, err := encoder()
	if err != nil {
		return nil, err
	}
	return w.EncodeAll(payload, nil), nil
}

// Decode uses the database format, never the contents of the payload.
// The caller checks the original fragment against its journal digest.
func Decode(stored []byte, format Format, originalBytes int) ([]byte, error) {
	switch format {
	case Identity:
		if originalBytes != 0 || len(stored) == 0 || len(stored) > MaxBytes {
			return nil, errors.New("invalid uncompressed HTTP body fragment")
		}
		return stored, nil
	case Zstd:
		if originalBytes < 1 || originalBytes > MaxBytes {
			return nil, errors.New("invalid HTTP body fragment size")
		}
	default:
		return nil, fmt.Errorf("unsupported HTTP body format %q", format)
	}
	r, err := decoder()
	if err != nil {
		return nil, err
	}
	payload, err := r.DecodeAll(stored, make([]byte, 0, originalBytes))
	if err != nil {
		return nil, fmt.Errorf("decompress HTTP body fragment: %w", err)
	}
	if len(payload) != originalBytes {
		return nil, errors.New("HTTP body fragment size mismatch")
	}
	return payload, nil
}
