package providerio

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Message is one provider event read from a socket, or the error that ended the reads.
type Message struct {
	Data []byte
	Err  error
}

// ReadMessages dispatches each socket message as ReadSSE dispatches an SSE event. It records evidence in
// batches of the messages already received, so a fast stream is not one write per event. messages closes
// after the terminal message or the message carrying an error; a channel closed before either is a
// truncated stream (io.EOF).
func ReadMessages(ctx context.Context, messages <-chan Message, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, api protocol.APIStyle, dispatch func(string, *Batch) error) error {
	var batch Batch
	maxEvents, _ := hooks.BatchLimits()
	var total int64
	for {
		var message Message
		var open bool
		select {
		case message, open = <-messages:
		default:
			if err := batch.flush(ctx, sink, hooks); err != nil {
				return err
			}
			message, open = <-messages
		}
		if !open || message.Err != nil {
			if err := batch.flush(ctx, sink, hooks); err != nil {
				return err
			}
			if !open {
				return io.EOF
			}
			return ProviderTransportError(ctx, message.Err)
		}
		if total += int64(len(message.Data)); total > protocol.MaxProviderStreamBytes {
			if err := batch.flush(ctx, sink, hooks); err != nil {
				return err
			}
			return &protocol.ProviderFailure{
				Kind:    protocol.ProviderFailureMalformedOutput,
				Message: fmt.Sprintf("provider stream exceeded the %d MiB limit", protocol.MaxProviderStreamBytes>>20),
			}
		}
		if eventErr := dispatch(string(message.Data), &batch); eventErr != nil {
			batch.terminal = api == protocol.APIStyleResponses && errors.Is(eventErr, ErrComplete)
			// Preserve the valid prefix on parse failure. A failed write takes precedence.
			if err := batch.flush(ctx, sink, hooks); err != nil {
				return err
			}
			if errors.Is(eventErr, ErrComplete) {
				return nil
			}
			return eventErr
		}
		if len(batch.records) >= maxEvents {
			if err := batch.flush(ctx, sink, hooks); err != nil {
				return err
			}
		}
	}
}
