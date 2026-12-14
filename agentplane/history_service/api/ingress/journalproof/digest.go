// Package journalproof defines the shared Sampler and History journal digest.
package journalproof

import (
	"crypto/sha256"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
)

// DigestV1 covers one complete entry, including unknown fields and opaque
// payloads. Callers must supply the journal entry before body rehydration.
func DigestV1(entry *eventlogpb.EventEntry) ([]byte, error) {
	wire, err := proto.MarshalOptions{Deterministic: true}.MarshalAppend([]byte("agentplane.EventEntry.v1\x00"), entry)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(wire)
	return sum[:], nil
}
