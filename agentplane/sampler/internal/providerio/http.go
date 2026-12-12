package providerio

import (
	"context"
	"io"
	"net/http"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Do records the response head before starting the idle clock or exposing
// body bytes. The caller owns status handling and closes the returned body.
func Do(client *http.Client, request *http.Request, requestIDHeader string, sink protocol.EvidenceSink, hooks protocol.ProviderHooks) (*http.Response, error) {
	ctx := request.Context()
	samplermetrics.RequestStart(ctx)
	response, err := client.Do(request)
	if err != nil {
		return nil, ProviderTransportError(ctx, err)
	}
	if sink == nil {
		return response, nil
	}
	head := protocol.HTTPResponseHead{
		HTTPStatus:        response.StatusCode,
		ProviderRequestID: response.Header.Get(requestIDHeader),
		ContentType:       response.Header.Get("Content-Type"),
	}
	if err := protocol.RecordProviderEvidence(ctx, sink, head, false); err != nil {
		response.Body.Close()
		return nil, err
	}
	if hooks.ResponseHeadRecorded != nil {
		hooks.ResponseHeadRecorded()
	}
	response.Body = capturedBody{Reader: response.Body, Closer: response.Body, ctx: ctx, sink: sink}
	return response, nil
}

// Capture raw reads before parsing, including incomplete SSE records and error bodies.
type capturedBody struct {
	io.Reader
	io.Closer
	ctx  context.Context
	sink protocol.EvidenceSink
}

func (b capturedBody) Read(buffer []byte) (int, error) {
	n, err := b.Reader.Read(buffer)
	if n > 0 {
		if e := protocol.RecordProviderEvidence(b.ctx, b.sink, protocol.WireBytes{Bytes: buffer[:n]}, false); e != nil {
			return 0, e
		}
	}
	return n, err
}
