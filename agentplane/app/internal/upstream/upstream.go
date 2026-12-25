// Package upstream forwards app requests to backend services and Connect handlers.
package upstream

import (
	"context"
	"errors"
	"net/http"
	"unicode/utf8"
)

// HandlerUpstream relays a request to an in-process Connect handler, which carries it to its
// gRPC target without an HTTP hop. Only Accept, Content-Type, Connect-Protocol-Version and User-Agent
// pass through. Browser credentials and cookies never reach the handler. Responses expose only
// Content-Type from the Connect handler and force the app's cache and buffering headers.
type HandlerUpstream struct {
	handler http.Handler
}

// NewHandlerUpstream creates an adapter for a Connect handler.
func NewHandlerUpstream(handler http.Handler) *HandlerUpstream {
	return &HandlerUpstream{handler: handler}
}

// ForwardHTTP forwards the
// request-bound bearer as Authorization. The handler receives the caller's context so disconnect,
// session end and server drain cancel its gRPC call.
func (p *HandlerUpstream) ForwardHTTP(
	w http.ResponseWriter,
	request *http.Request,
	ctx context.Context,
	bearer string,
) error {
	if p == nil || p.handler == nil {
		return errors.New("Connect handler is not configured")
	}
	if request == nil || request.URL == nil {
		return errors.New("Connect request is not configured")
	}
	forwarded := request.Clone(ctx)
	forwarded.Header = make(http.Header)
	for _, name := range []string{"Accept", "Content-Type", "Connect-Protocol-Version", "User-Agent"} {
		value := request.Header.Get(name)
		if name == "User-Agent" {
			value = truncateRunes(value, 300)
		}
		if value != "" {
			forwarded.Header.Set(name, value)
		}
	}
	if bearer != "" {
		forwarded.Header.Set("Authorization", "Bearer "+bearer)
	}
	forwarded.Header.Set("Accept-Encoding", "identity")
	response := newFacadeResponseWriter(w)
	p.handler.ServeHTTP(response, forwarded)
	// A zero-byte protobuf reply can return without calling Write or WriteHeader.
	// Commit its filtered headers just as net/http commits an implicit 200 on return.
	response.WriteHeader(http.StatusOK)
	return nil
}

type facadeResponseWriter struct {
	underlying  http.ResponseWriter
	header      http.Header
	wroteHeader bool
}

// newFacadeResponseWriter keeps backend headers separate from the app's response headers.
func newFacadeResponseWriter(underlying http.ResponseWriter) http.ResponseWriter {
	filtered := &facadeResponseWriter{underlying: underlying, header: make(http.Header)}
	if _, ok := underlying.(http.Flusher); ok {
		return &flushingFacadeResponseWriter{facadeResponseWriter: filtered}
	}
	return filtered
}

func (w *facadeResponseWriter) Header() http.Header { return w.header }

func (w *facadeResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if values := w.header.Values("Content-Type"); len(values) > 0 {
		w.underlying.Header().Set("Content-Type", values[0])
	}
	w.underlying.Header().Set("Cache-Control", "no-store")
	w.underlying.Header().Set("X-Accel-Buffering", "no")
	w.underlying.WriteHeader(statusCode)
}

func (w *facadeResponseWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.underlying.Write(data)
}

func (w *facadeResponseWriter) Unwrap() http.ResponseWriter { return w.underlying }

type flushingFacadeResponseWriter struct {
	*facadeResponseWriter
}

func (w *flushingFacadeResponseWriter) Flush() { _ = w.FlushError() }

func (w *flushingFacadeResponseWriter) FlushError() error {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.underlying).Flush()
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	count := 0
	for index := range value {
		if count == limit {
			return value[:index]
		}
		count++
	}
	return value
}
