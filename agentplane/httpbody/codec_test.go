package httpbody

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestStandaloneZstdFrame(t *testing.T) {
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	random := make([]byte, MaxBytes)
	r := rand.New(rand.NewPCG(7, 13))
	for i := range random {
		random[i] = byte(r.Uint32())
	}
	for _, payload := range [][]byte{
		{0},
		{0, 0xff},
		[]byte("hello"), []byte(`{"bytes":"aGVsbG8="}`),
		[]byte(`{"bytes":"Y`), []byte(`Q=="}`), random, bytes.Repeat([]byte{0}, MaxBytes),
	} {
		stored, err := Encode(payload)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := reader.DecodeAll(stored, nil)
		if err != nil || !bytes.Equal(raw, payload) {
			t.Fatalf("unexpected zstd contents for %d-byte fragment: %v", len(payload), err)
		}
		got, err := Decode(stored, Zstd, len(payload))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("round trip of %d-byte fragment: %v", len(payload), err)
		}
	}
}

func TestFormatAndSizeAreExplicit(t *testing.T) {
	for _, payload := range [][]byte{nil, make([]byte, MaxBytes+1)} {
		if _, err := Encode(payload); err == nil {
			t.Fatalf("encoded invalid %d-byte fragment", len(payload))
		}
	}
	stored, err := Encode([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decode(stored, Identity, 0); err != nil || !bytes.Equal(got, stored) {
		t.Fatalf("legacy payload mistaken for a compressed row: %v", err)
	}
	large, err := Encode(make([]byte, MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data   []byte
		format Format
		size   int
	}{
		{nil, Identity, 0},
		{stored, Identity, 5},
		{nil, Zstd, 1},
		{stored, Zstd, -1},
		{stored, Zstd, 0},
		{stored, Zstd, MaxBytes + 1},
		{stored[:1], Zstd, 5},
		{stored[:len(stored)-1], Zstd, 5},
		{stored, Zstd, 4},
		{stored, Zstd, 6},
		{stored, "unknown", 5},
		{large, Zstd, 1},
	} {
		if _, err := Decode(tc.data, tc.format, tc.size); err == nil {
			t.Errorf("accepted %q fragment of length %d, declared size %d", tc.format, len(tc.data), tc.size)
		}
	}
}
