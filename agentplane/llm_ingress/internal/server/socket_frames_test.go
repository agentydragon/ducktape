package server

import (
	"bytes"
	"encoding/binary"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

var testMaskKey = [4]byte{0x0f, 0xa1, 0x5c, 0x37}

// clientFrame is one masked client frame (RFC 6455 section 5.2).
func clientFrame(fin bool, opcode byte, payload string) []byte {
	first := opcode
	if fin {
		first |= 0x80
	}
	frame := []byte{first}
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n <= 0xFFFF:
		frame = binary.BigEndian.AppendUint16(append(frame, 0x80|126), uint16(n))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, 0x80|127), uint64(n))
	}
	frame = append(frame, testMaskKey[:]...)
	for i := range len(payload) {
		frame = append(frame, payload[i]^testMaskKey[i%4])
	}
	return frame
}

func textFrame(payload string) []byte { return clientFrame(true, opText, withRoutes(payload)) }

// relayedEnd is a socket's LiteLLM end, holding what the ingress forwarded.
type relayedEnd struct{ bytes.Buffer }

func (*relayedEnd) Close() error { return nil }

func checkedSocketFor(t *testing.T, mode llmingressconfig.RouteGrantMode) (*checkedSocket, *relayedEnd, *sdkmetric.ManualReader) {
	t.Helper()
	grants, reader := newTestRouteGrants(t, grantingView(true), mode)
	backend := &relayedEnd{}
	return grants.socket(t.Context(), backend, testCallerUID, nil), backend, reader
}

const grantedCreate = `{"type":"response.create","model":"$granted","input":[]}`

// Each message reaches LiteLLM whole once granted, however the client's bytes arrive; control frames pass
// at once, between a message's fragments too.
func TestSocketRelaysGrantedMessages(t *testing.T) {
	socket, backend, _ := checkedSocketFor(t, llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE)
	create := withRoutes(grantedCreate)
	first := clientFrame(false, opText, create[:20])
	ping := clientFrame(true, opPing, "keepalive")
	rest := clientFrame(true, opContinuation, create[20:])
	// Over 125 bytes, so its length takes the 16-bit form.
	long := textFrame(`{"type":"response.create","model":"$granted","input":"` + strings.Repeat("x", 150) + `"}`)
	interrupt := textFrame(`{"type":"response.interrupt","response_id":"resp_test"}`)
	steer := textFrame(`{"type":"response.steer","previous_response_id":"resp_fixture","input":"Use the updated fixture instruction."}`)
	closing := clientFrame(true, opClose, "\x03\xe8")
	stream := slices.Concat(first, ping, rest, steer, long, interrupt, closing)
	for i := range stream {
		if n, err := socket.Write(stream[i : i+1]); n != 1 || err != nil {
			t.Fatalf("write byte %d: %d, %v", i, n, err)
		}
	}
	if want := slices.Concat(ping, first, rest, steer, long, interrupt, closing); !bytes.Equal(backend.Bytes(), want) {
		t.Fatalf("relayed %x\nwant    %x", backend.Bytes(), want)
	}
}

// Enforcing, a message the grants refuse, or one the ingress cannot read, ends the socket; what came before
// it is still relayed.
func TestSocketStopsAtARefusedMessage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame []byte
	}{
		{name: "another route", frame: textFrame(`{"type":"response.create","model":"$other"}`)},
		{name: "no route", frame: textFrame(`{"type":"response.create","input":[]}`)},
		{name: "model given twice", frame: textFrame(`{"type":"response.create","model":"$granted","model":"$other"}`)},
		{name: "unknown message type", frame: textFrame(`{"type":"session.update","model":"$granted"}`)},
		{name: "binary message", frame: clientFrame(true, opBinary, withRoutes(grantedCreate))},
		{name: "unmasked frame", frame: []byte{0x81, 0x02, '{', '}'}},
		{name: "reserved bit", frame: func() []byte { f := textFrame(grantedCreate); f[0] |= 0x40; return f }()},
		{name: "fragmented control frame", frame: clientFrame(false, opPing, "")},
		{name: "continuation of no message", frame: clientFrame(true, opContinuation, "{}")},
		{name: "message interrupted by another", frame: slices.Concat(clientFrame(false, opText, "{"), textFrame(grantedCreate))},
		// The header alone is refused: the payload is never awaited.
		{name: "message over the size limit", frame: binary.BigEndian.AppendUint64([]byte{0x81, 0x80 | 127}, 1<<20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket, backend, _ := checkedSocketFor(t, llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE)
			granted := textFrame(grantedCreate)
			if _, err := socket.Write(slices.Concat(granted, tc.frame)); err == nil {
				t.Fatal("the socket relayed a refused message")
			}
			if !bytes.Equal(backend.Bytes(), granted) {
				t.Fatalf("relayed %x, want only the granted message %x", backend.Bytes(), granted)
			}
		})
	}
}

// Observing, every byte is relayed as sent. A frame the ingress cannot read ends inspection for the rest of
// the socket; it and each message the grants would refuse are counted.
func TestObservedSocketRelaysEverything(t *testing.T) {
	socket, backend, reader := checkedSocketFor(t, llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_OBSERVE)
	ungranted := textFrame(`{"type":"response.create","model":"$other"}`)
	stream := slices.Concat(ungranted, textFrame(grantedCreate), []byte{0x81, 0x02, '{', '}'}, ungranted)
	for _, chunk := range [][]byte{stream[:5], stream[5:]} {
		if n, err := socket.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("observed write: %d, %v", n, err)
		}
	}
	if !bytes.Equal(backend.Bytes(), stream) {
		t.Fatalf("relayed %x\nwant    %x", backend.Bytes(), stream)
	}
	want := map[string]int64{"not_granted enforced=false": 1, "unreadable enforced=false": 1}
	if got := refusalCounts(t, reader); !maps.Equal(got, want) {
		t.Fatalf("refusal counts = %v, want %v", got, want)
	}
}
