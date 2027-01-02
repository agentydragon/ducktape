package providerio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Message is one provider event read from a socket at At, or the error that ended the reads.
type Message struct {
	Data []byte
	Err  error
	At   time.Time
}

// ReadMessages dispatches each socket message as ReadSSE dispatches an SSE event, through the terminal message
// or a message carrying an error. It records evidence in batches of the messages already received, so a fast
// stream is not one write per event. A channel that closes first is a truncated stream (io.EOF). It also returns
// when ctx ends; either way it leaves later messages unread. Messages feed the provider event metrics as ReadSSE's
// frames do, counted as received when taken from messages.
func ReadMessages(ctx context.Context, messages <-chan Message, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, api protocol.APIStyle, dispatch func(string, *Batch) error) error {
	var batch Batch
	if sink != nil {
		batch.metrics = samplermetrics.NewMessages(ctx)
		defer batch.metrics.Close()
	}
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
			select {
			case message, open = <-messages:
			case <-ctx.Done():
				return ProviderTransportError(ctx, ctx.Err())
			}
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
		if batch.metrics != nil {
			batch.metrics.Received(message.At)
		}
		if eventErr := dispatch(string(message.Data), &batch); eventErr != nil {
			if errors.Is(eventErr, ErrComplete) && hooks.ResponseComplete != nil {
				hooks.ResponseComplete()
			}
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
