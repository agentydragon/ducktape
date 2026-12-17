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
		response.Body = providerBody(response.Body, cancel)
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
	response.Body = providerBody(response.Body, cancel)
	return response, nil
}

type providerResponseBody struct {
	io.ReadCloser
	close func() error
}

func (b *providerResponseBody) Close() error { return b.close() }

func providerBody(body io.ReadCloser, cancel context.CancelFunc) io.ReadCloser {
	return &providerResponseBody{ReadCloser: body, close: sync.OnceValue(func() error {
		cancel()
		return body.Close()
	})}
}
