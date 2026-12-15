package providerio

import (
	"context"
	"io"
	"net/http"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Do records the response head before starting the idle clock or exposing
// body bytes. The caller owns status handling and closes the returned body.
func Do(client *http.Client, request *http.Request, requestIDHeader string, sink protocol.EvidenceSink, hooks protocol.ProviderHooks) (*http.Response, error) {
	ctx := request.Context()
	for name, value := range hooks.ExtraHeaders {
		if _, exists := request.Header[http.CanonicalHeaderKey(name)]; exists {
			return nil, protocol.ErrInvalid
		}
		request.Header.Set(name, value)
	}
	samplermetrics.RequestStart(ctx)
	// A failed evidence write may need to interrupt an overlapping body read.
	transportCtx, cancel := context.WithCancel(ctx)
	response, err := client.Do(request.WithContext(transportCtx))
	if err != nil {
		cancel()
		return nil, ProviderTransportError(ctx, err)
	}
	if sink == nil {
		response.Body = cancelOnCloseReadCloser{ReadCloser: response.Body, cancel: cancel}
		return response, nil
	}
	head := protocol.HTTPResponseHead{
		HTTPStatus:        response.StatusCode,
		ProviderRequestID: response.Header.Get(requestIDHeader),
		ContentType:       response.Header.Get("Content-Type"),
	}
	if err := protocol.RecordProviderEvidence(ctx, sink, head, false); err != nil {
		cancel()
		response.Body.Close()
		return nil, err
	}
	if hooks.ResponseHeadRecorded != nil {
		hooks.ResponseHeadRecorded()
	}
	body := response.Body
	response.Body = capturedBody{Reader: body, ctx: ctx, sink: sink, omitWireCapture: hooks.OmitHTTPBodyCapture, close: sync.OnceValue(func() error {
		cancel()
		return body.Close()
	})}
	return response, nil
}

// Capture raw reads before parsing, including incomplete SSE records and error bodies.
type capturedBody struct {
	io.Reader
	close           func() error
	ctx             context.Context
	sink            protocol.EvidenceSink
	omitWireCapture bool
}

func (b capturedBody) Close() error { return b.close() }

func (b capturedBody) Read(buffer []byte) (int, error) {
	n, err := b.Reader.Read(buffer)
	if n > 0 && !b.omitWireCapture {
		if e := protocol.RecordProviderEvidence(b.ctx, b.sink, protocol.WireBytes{Bytes: buffer[:n]}, false); e != nil {
			return 0, e
		}
	}
	return n, err
}
