package storage

import (
	"bytes"
	"crypto/sha256"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
)

// httpBodyBoundary selects provider HTTP response fragments. These are the
// only event payloads History canonicalizes; all other boundary records retain
// their original representation.
func httpBodyBoundary(entry *eventlogpb.EventEntry) *eventpb.BoundaryRecord {
	boundary := entry.GetEvent().GetBoundaryRecord()
	if boundary == nil || boundary.GetBoundary() != "provider_wire" || boundary.GetDirection() != "received" {
		return nil
	}
	return boundary
}

// canonicalHTTPBodyEntry converts provider HTTP bytes to their immutable
// digest reference. It is applied on ingress and reads so old producers and
// historical inline rows cannot persist or return raw provider bodies.
func canonicalHTTPBodyEntry(entry *eventlogpb.EventEntry) (*eventlogpb.EventEntry, error) {
	boundary := httpBodyBoundary(entry)
	if boundary == nil {
		return entry, nil
	}
	payload, digest := boundary.GetPayload(), boundary.GetHttpBodySha256()
	if len(digest) != 0 && len(digest) != sha256.Size {
		return nil, conflict("invalid HTTP body SHA-256 at %d", entry.GetCursor())
	}
	if len(payload) == 0 {
		return entry, nil
	}
	computed := sha256.Sum256(payload)
	if len(digest) != 0 && !bytes.Equal(digest, computed[:]) {
		return nil, conflict("HTTP body SHA-256 mismatch at %d", entry.GetCursor())
	}
	reference := proto.CloneOf(entry)
	record := reference.GetEvent().GetBoundaryRecord()
	record.Payload, record.HttpBodySha256 = nil, computed[:]
	return reference, nil
}

// canonicalizeHTTPBodyEntries redacts legacy inline provider bodies only at a
// History read boundary. Internal journal verification continues to inspect
// the original stored entries.
func canonicalizeHTTPBodyEntries(entries []*eventlogpb.EventEntry) error {
	for i, entry := range entries {
		canonical, err := canonicalHTTPBodyEntry(entry)
		if err != nil {
			return err
		}
		entries[i] = canonical
	}
	return nil
}

// Replaying an inline event after it has been canonicalized is equivalent to
// replaying its digest-only reference. Every other field must match exactly.
func sameHTTPBodyReplay(stored, incoming *eventlogpb.EventEntry) bool {
	if httpBodyBoundary(stored) == nil || httpBodyBoundary(incoming) == nil {
		return false
	}
	left, err := canonicalHTTPBodyEntry(stored)
	if err != nil {
		return false
	}
	right, err := canonicalHTTPBodyEntry(incoming)
	return err == nil && proto.Equal(left, right)
}
