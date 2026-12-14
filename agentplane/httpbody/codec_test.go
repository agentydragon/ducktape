package httpbody

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestWireRepresentation(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 13))
	for _, size := range []int{1, 2, 3, 4096, (MaxBytes - len(prefix) - len(suffix)) / 4 * 3} {
		raw := make([]byte, size)
		for i := range raw {
			raw[i] = byte(r.Uint32())
		}
		payload, err := json.Marshal(struct {
			Bytes []byte `json:"bytes"`
		}{Bytes: raw})
		if err != nil {
			t.Fatal(err)
		}
		checkRoundTrip(t, payload, wireV1, raw)
	}
}

func TestVerbatimFragments(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte(`{"bytes":"Y`), []byte(`Q=="}`), []byte(`{"bytes":""}`),
		[]byte(`{"bytes": "YQ=="}`), []byte(`{"bytes":"YR=="}`),
		[]byte("{\"bytes\":\"YQ==\r\n\"}"), []byte(`{"bytes":"not-base64"}`),
		[]byte(`{"bytes":"\u0000\ud800"}`),
		{0, 0xff},
		bytes.Repeat([]byte{0}, MaxBytes),
	} {
		checkRoundTrip(t, payload, verbatimV1, payload)
	}
}

func checkRoundTrip(t *testing.T, payload []byte, tag byte, expected []byte) {
	t.Helper()
	stored, err := Encode(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) < 2 || stored[0] != tag {
		t.Fatalf("wrong storage encoding for %d-byte fragment", len(payload))
	}
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	raw, err := reader.DecodeAll(stored[1:], nil)
	if err != nil || !bytes.Equal(raw, expected) {
		t.Fatalf("unexpected zstd contents for %d-byte fragment: %v", len(payload), err)
	}
	got, err := Decode(stored, len(payload))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("round trip of %d-byte fragment: %v", len(payload), err)
	}
}

func TestLegacyAndInvalidFragments(t *testing.T) {
	for _, payload := range [][]byte{nil, make([]byte, MaxBytes+1)} {
		if _, err := Encode(payload); err == nil {
			t.Fatalf("encoded invalid %d-byte fragment", len(payload))
		}
	}
	stored, err := Encode([]byte(`{"bytes":"YQ=="}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decode(stored, 0); err != nil || !bytes.Equal(got, stored) {
		t.Fatalf("legacy payload mistaken for a compressed row: %v", err)
	}
	large, err := Encode(make([]byte, MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data []byte
		size int
	}{
		{nil, 0},
		{nil, 1},
		{stored, -1},
		{stored, MaxBytes + 1},
		{stored[:1], 16},
		{stored[:len(stored)-1], 16},
		{stored, 12},
		{stored, 15},
		{stored, 20},
		{append([]byte{99}, stored[1:]...), 16},
		{large, 1},
	} {
		if _, err := Decode(tc.data, tc.size); err == nil {
			t.Errorf("accepted invalid fragment of length %d, declared size %d", len(tc.data), tc.size)
		}
	}
}
