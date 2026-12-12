package protocol

import (
	"context"
	"io"
	"unicode/utf8"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

const (
	DisplayBytes           = 256 * 1024
	MaxProviderStreamBytes = 64 * 1024 * 1024
)

type EvidenceRecord struct {
	Payload          ProviderEvidence
	SemanticProgress bool
	Observations     []*eventpb.Event
}

// EvidenceSink persists an ordered nonempty batch and all its observations atomically.
// When any record carries semantic progress, the same transaction renews the attempt lease.
// A failure stops stream processing and leaves dispatch acknowledgement unresolved.
type EvidenceSink interface {
	RecordBatch(ctx context.Context, records []EvidenceRecord) error
}

func RecordProviderEvidence(ctx context.Context, sink EvidenceSink, evidence ProviderEvidence, semanticProgress bool, observations ...*eventpb.Event) error {
	return RecordProviderBatch(ctx, sink, []EvidenceRecord{{Payload: evidence, SemanticProgress: semanticProgress, Observations: observations}})
}

func RecordProviderBatch(ctx context.Context, sink EvidenceSink, records []EvidenceRecord) error {
	if sink == nil || len(records) == 0 {
		return nil
	}
	if err := sink.RecordBatch(ctx, records); err != nil {
		return &ProviderEvidencePersistenceError{Cause: err}
	}
	return nil
}

// ProviderEvidence is a JSON evidence payload; its type determines its boundary.
type ProviderEvidence interface {
	Kind() eventpb.ExecutionProgress_Kind
}

// WireBytes are raw transport bytes, base64 in JSON so split UTF-8 sequences survive.
type WireBytes struct {
	Bytes []byte `json:"bytes"`
}

func (WireBytes) Kind() eventpb.ExecutionProgress_Kind {
	return eventpb.ExecutionProgress_KIND_PROVIDER_WIRE
}

// HTTPResponseHead is the status and identity of a provider HTTP response.
type HTTPResponseHead struct {
	ContentType       string `json:"content_type"`
	HTTPStatus        int    `json:"http_status"`
	ProviderRequestID string `json:"provider_request_id"`
}

func (HTTPResponseHead) Kind() eventpb.ExecutionProgress_Kind {
	return eventpb.ExecutionProgress_KIND_PROVIDER_HTTP
}

// CaptureReader retains transport bytes before parsing, including incomplete SSE records.
// JSON represents []byte as base64, preserving split UTF-8 sequences without replacement.
type CaptureReader struct {
	Reader   io.Reader
	Context  context.Context
	Evidence EvidenceSink
}

func (r CaptureReader) Read(buffer []byte) (int, error) {
	n, err := r.Reader.Read(buffer)
	if n > 0 {
		if e := RecordProviderEvidence(r.Context, r.Evidence, WireBytes{Bytes: buffer[:n]}, false); e != nil {
			return 0, e
		}
	}
	return n, err
}

func DisplayText(value string) string {
	encoded := []byte(value)
	if len(encoded) <= DisplayBytes {
		return value
	}
	cut := encoded[:DisplayBytes]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut) + "\n[Display truncated; full content is retained in source boundary records.]"
}
