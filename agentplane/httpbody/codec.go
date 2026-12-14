// Package httpbody stores detached Sampler HTTP response fragments. Journal
// hashes, replay and RPCs always use the original boundary payload.
package httpbody

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	// MaxBytes is Sampler's boundary fragment limit, including the JSON wrapper.
	MaxBytes = 1 << 20

	// Each tag identifies the input to a single dictionary-free zstd frame.
	// A read split across boundary fragments may have only part of the wrapper.
	wireV1     byte = 1
	verbatimV1 byte = 2
	prefix          = `{"bytes":"`
	suffix          = `"}`
)

var encoder = sync.OnceValues(func() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(3)), zstd.WithEncoderConcurrency(1))
})

var decoder = sync.OnceValues(func() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxBytes), zstd.WithDecodeAllCapLimit(true))
})

// Encode compresses every nonempty fragment. Store len(payload) alongside the
// result so readers can budget the rehydrated bytes without decompressing them.
func Encode(payload []byte) ([]byte, error) {
	if len(payload) == 0 || len(payload) > MaxBytes {
		return nil, errors.New("invalid HTTP body fragment size")
	}
	w, err := encoder()
	if err != nil {
		return nil, err
	}
	// Only strip the canonical WireBytes wrapper. Strict rejects nonzero pad
	// bits, and the length check rejects line breaks ignored by Go's decoder.
	if len(payload) > len(prefix)+len(suffix) && bytes.HasPrefix(payload, []byte(prefix)) && bytes.HasSuffix(payload, []byte(suffix)) {
		text := payload[len(prefix) : len(payload)-len(suffix)]
		raw, err := base64.StdEncoding.Strict().AppendDecode(nil, text)
		if err == nil && base64.StdEncoding.EncodedLen(len(raw)) == len(text) {
			return w.EncodeAll(raw, []byte{wireV1}), nil
		}
	}
	return w.EncodeAll(payload, []byte{verbatimV1}), nil
}

// Decode reconstructs the exact boundary bytes. The caller checks the journal
// digest. A zero originalBytes denotes a pre-codec row with NULL original_bytes.
// Never sniff the payload, since legacy fragments can start with any byte.
func Decode(stored []byte, originalBytes int) ([]byte, error) {
	if originalBytes == 0 {
		if len(stored) == 0 || len(stored) > MaxBytes {
			return nil, errors.New("invalid legacy HTTP body fragment size")
		}
		return stored, nil
	}
	if originalBytes < 0 || originalBytes > MaxBytes || len(stored) < 2 {
		return nil, errors.New("invalid HTTP body fragment header")
	}
	limit := originalBytes
	switch stored[0] {
	case wireV1:
		n := originalBytes - len(prefix) - len(suffix)
		if n <= 0 || n%4 != 0 {
			return nil, errors.New("invalid HTTP body wrapper size")
		}
		limit = base64.StdEncoding.DecodedLen(n)
	case verbatimV1:
	default:
		return nil, fmt.Errorf("unsupported HTTP body fragment encoding %d", stored[0])
	}

	r, err := decoder()
	if err != nil {
		return nil, err
	}
	raw, err := r.DecodeAll(stored[1:], make([]byte, 0, limit))
	if err != nil {
		return nil, fmt.Errorf("decompress HTTP body fragment: %w", err)
	}
	if stored[0] == wireV1 {
		if base64.StdEncoding.EncodedLen(len(raw)) != originalBytes-len(prefix)-len(suffix) {
			return nil, errors.New("HTTP body wrapper size mismatch")
		}
		payload := append(make([]byte, 0, originalBytes), prefix...)
		payload = base64.StdEncoding.AppendEncode(payload, raw)
		return append(payload, suffix...), nil
	}
	if len(raw) != originalBytes {
		return nil, errors.New("HTTP body fragment size mismatch")
	}
	return raw, nil
}
