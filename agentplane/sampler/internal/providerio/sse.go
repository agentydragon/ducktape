package providerio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ErrComplete tells the stream readers to commit the terminal frame before returning success.
var ErrComplete = errors.New("provider response complete")

type Batch struct {
	records   []protocol.EvidenceRecord
	metrics   *samplermetrics.Stream
	terminal  bool
	projected bool
}

func (b *Batch) Add(r protocol.EvidenceRecord, terminal json.RawMessage) {
	if b.metrics != nil {
		b.metrics.Parsed(terminal)
	}
	b.records = append(b.records, r)
}

// finish settles the last dispatch, whether it completed the response or failed to parse.
func (b *Batch) finish(ctx context.Context, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, api protocol.APIStyle, eventErr error) error {
	complete := errors.Is(eventErr, ErrComplete)
	if complete && hooks.ResponseComplete != nil {
		hooks.ResponseComplete()
	}
	b.terminal = api == protocol.APIStyleResponses && complete
	// Preserve the valid prefix on parse failure. A failed write takes precedence.
	if err := b.flush(ctx, sink, hooks); err != nil {
		return err
	}
	if complete {
		return nil
	}
	return eventErr
}

func (b *Batch) flush(ctx context.Context, sink protocol.EvidenceSink, hooks protocol.ProviderHooks) error {
	if err := protocol.RecordProviderBatch(ctx, sink, b.records); err != nil {
		return err
	}
	if b.metrics != nil {
		if b.terminal {
			b.metrics.TerminalCommitted()
		}
		for _, r := range b.records {
			b.metrics.Persisted(len(r.Observations) > 0)
			b.projected = b.projected || len(r.Observations) > 0
		}
	}
	for _, r := range b.records {
		if r.SemanticProgress && hooks.Progress != nil {
			if err := hooks.Progress(); err != nil {
				return err
			}
		}
	}
	clear(b.records)
	b.records = b.records[:0]
	return nil
}

// ReadSSE drains complete buffered events without waiting for a fuller batch.
// A split event may exceed the read buffer. Only the stream limit bounds it.
func ReadSSE(ctx context.Context, reader io.Reader, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, api protocol.APIStyle, dispatch func(string, *Batch) error) error {
	var batch Batch
	var stream *streamBody
	maxEvents, bufferBytes := hooks.BatchLimits()
	// HTTP streams can overlap one transport read with persistence of the previous
	// parsed batch. Direct transcript readers already own their bytes.
	if body, ok := reader.(*providerResponseBody); ok && sink != nil {
		bounded := newStreamLimitReader(body.ReadCloser, protocol.MaxProviderStreamBytes)
		batch.metrics = samplermetrics.NewStream(ctx, watchSSECompletion(bounded, api, hooks.ResponseComplete))
		defer batch.metrics.Close()
		stream = &streamBody{Reader: batch.metrics, close: body.Close}
		defer stream.stop()
		reader = stream
	} else {
		reader = watchSSECompletion(newStreamLimitReader(reader, protocol.MaxProviderStreamBytes), api, hooks.ResponseComplete)
	}
	lines := bufio.NewReaderSize(reader, bufferBytes)
	var data []string
	for {
		// ReadString may refill even when Buffered is nonzero.
		if len(batch.records) > 0 {
			buffered, _ := lines.Peek(lines.Buffered())
			if len(batch.records) >= maxEvents || bytes.IndexByte(buffered, '\n') < 0 {
				// Only overlap after first projection and a fully drained read.
				// A partial line may leave less space on refill. Never read past
				// an unparsed terminal, or past a read that already returned EOF.
				if stream != nil && batch.projected && len(buffered) == 0 && stream.err == nil {
					stream.start(lines.Size())
				}
				if err := batch.flush(ctx, sink, hooks); err != nil {
					return err
				}
			}
		}
		line, err := lines.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if value, ok := strings.CutPrefix(line, "data:"); ok {
				if api == protocol.APIStyleChatCompletions {
					value = strings.TrimPrefix(value, " ")
				} else {
					value = strings.TrimLeft(value, " \t")
				}
				data = append(data, value)
			} else if line == "" && len(data) > 0 {
				eventErr := dispatch(strings.Join(data, "\n"), &batch)
				data = nil
				if eventErr != nil {
					return batch.finish(ctx, sink, hooks, api, eventErr)
				}
			}
			if line == "" && batch.metrics != nil {
				batch.metrics.BeginBlock(lines.Buffered() > 0)
			}
		}
		if err != nil {
			if flushErr := batch.flush(ctx, sink, hooks); flushErr != nil {
				return flushErr
			}
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return ProviderTransportError(ctx, err)
		}
	}
}

// Observe complete frames as the transport buffers them, even when the parser is
// waiting for evidence from the preceding batch to commit.
func watchSSECompletion(reader io.Reader, api protocol.APIStyle, complete func()) io.Reader {
	if complete == nil {
		return reader
	}
	return &completionReader{Reader: reader, api: api, complete: complete}
}

type completionReader struct {
	io.Reader
	api        protocol.APIStyle
	complete   func()
	line, data []byte
}

func (r *completionReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	for input := p[:n]; r.complete != nil && len(input) != 0; {
		line, remaining, more := bytes.Cut(input, []byte{'\n'})
		input = remaining
		if !more {
			r.line = append(r.line, line...)
			break
		}
		if len(r.line) != 0 {
			line = append(r.line, line...)
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if len(r.data) != 0 {
				r.data = append(r.data, '\n')
			}
			r.data = append(r.data, value...)
		} else if len(line) == 0 {
			if IsCompletionFrame(r.api, r.data) {
				r.complete()
				r.complete = nil
			}
			r.data = r.data[:0]
		}
		r.line = r.line[:0]
	}
	return n, err
}

// IsCompletionFrame recognizes a terminal success marker without projecting any output.
func IsCompletionFrame(api protocol.APIStyle, frame []byte) bool {
	var terminal string
	switch api {
	case protocol.APIStyleChatCompletions:
		return bytes.Equal(bytes.TrimSpace(frame), []byte("[DONE]"))
	case protocol.APIStyleAnthropicMessages:
		terminal = "message_stop"
	case protocol.APIStyleResponses:
		terminal = "response.completed"
	default:
		return false
	}
	if !bytes.Contains(frame, []byte(terminal)) {
		return false
	}
	var event struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(frame, &event) == nil && event.Type == terminal
}

// streamLimitReader fails a stream that exceeds its limit as malformed provider output.
// io.LimitReader would end it with plain io.EOF, which providers classify as a transient early end,
// so a deterministic runaway output would be resampled. It reads one byte past the limit so a
// stream ending exactly at the limit still succeeds.
type streamLimitReader struct {
	reader    io.Reader
	limit     int64
	remaining int64
}

func newStreamLimitReader(reader io.Reader, limit int64) *streamLimitReader {
	return &streamLimitReader{reader: reader, limit: limit, remaining: limit}
}

func (l *streamLimitReader) Read(p []byte) (int, error) {
	if int64(len(p)) > l.remaining+1 {
		p = p[:l.remaining+1]
	}
	n, err := l.reader.Read(p)
	if int64(n) > l.remaining {
		n, l.remaining = int(l.remaining), 0
		return n, &protocol.ProviderFailure{
			Kind:    protocol.ProviderFailureMalformedOutput,
			Message: fmt.Sprintf("provider stream exceeded the %d MiB limit", l.limit>>20),
		}
	}
	l.remaining -= int64(n)
	return n, err
}

// streamBody overlaps one HTTP read with the previous parsed batch's write.
// Only the reader goroutine touches the transport until ready closes. The
// parser consumes the buffer after the previous batch commits.
type streamBody struct {
	io.Reader
	close  func() error
	buffer []byte
	ready  chan struct{}
	n      int
	err    error
}

func (s *streamBody) start(size int) {
	if s.buffer == nil {
		s.buffer = make([]byte, size)
	}
	ready := make(chan struct{})
	s.ready = ready
	go func() {
		s.n, s.err = s.Reader.Read(s.buffer)
		close(ready)
	}()
}

func (s *streamBody) Read(p []byte) (int, error) {
	if s.ready == nil {
		n, err := s.Reader.Read(p)
		s.err = err
		return n, err
	}
	<-s.ready
	s.ready = nil
	// start is only called at an empty bufio buffer, so the entire read fits.
	return copy(p, s.buffer[:s.n]), s.err
}

func (s *streamBody) stop() {
	if s.ready != nil {
		// A write or progress hook failed. Cancel the transport and join the
		// reader before releasing its metrics or returning to the caller.
		_ = s.close()
		<-s.ready
	}
}
