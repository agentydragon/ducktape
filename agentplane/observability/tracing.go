// Package observability provides privacy-conscious OpenTelemetry tracing for Agentplane Go services.
package observability

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

const tracerName = "github.com/agentydragon/ducktape/agentplane/observability"

var traceContext = propagation.TraceContext{}

// Start creates a span with the Agentplane tracer.
func Start(ctx context.Context, name string, options ...trace.SpanStartOption) (context.Context, trace.Span) {
	return otel.Tracer(tracerName).Start(ctx, name, options...)
}

// End records only the operation outcome; it deliberately omits the error message, which may contain request data.
func End(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "operation failed")
	}
	span.End()
}

// Traceparent serializes the active W3C trace context for durable asynchronous work.
func Traceparent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	traceContext.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// WithTraceparent restores a W3C trace context saved with asynchronous work.
func WithTraceparent(ctx context.Context, value string) context.Context {
	if value == "" {
		return ctx
	}
	return traceContext.Extract(ctx, propagation.MapCarrier{"traceparent": value})
}

// GRPCServerOption instruments inbound gRPC calls and propagates W3C trace context.
func GRPCServerOption() grpc.ServerOption {
	return grpc.StatsHandler(otelgrpc.NewServerHandler())
}

// GRPCClientOptions adds trace propagation and method names on deadline errors to a service client's options.
// Interceptors supplied here run outside the deadline interceptors.
func GRPCClientOptions(transport credentials.TransportCredentials, options ...grpc.DialOption) []grpc.DialOption {
	options = append(options,
		grpc.WithTransportCredentials(transport),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
	)
	return append(options, rpcdeadline.LabelOptions()...)
}

// HTTPHandler instruments inbound HTTP requests without recording URLs, query strings, headers, or bodies.
func HTTPHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		ctx := traceContext.Extract(request.Context(), propagation.HeaderCarrier(request.Header))
		ctx, span := Start(
			ctx, "HTTP "+request.Method,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.request.method", request.Method)),
		)
		response := &statusWriter{ResponseWriter: writer}
		defer func() {
			code := response.status
			if code == 0 {
				code = http.StatusOK
			}
			span.SetAttributes(attribute.Int("http.response.status_code", code))
			if code >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, "server error")
			}
			span.End()
		}()
		instrumentedRequest := request.Clone(ctx)
		next.ServeHTTP(response, instrumentedRequest)
		if route := instrumentedRequest.Pattern; route != "" {
			if separator := strings.IndexByte(route, ' '); separator >= 0 {
				route = route[separator+1:]
			}
			span.SetAttributes(attribute.String("http.route", route))
		}
	})
}

// HTTPTransport instruments outbound HTTP requests without recording URLs, query strings, headers, or bodies.
func HTTPTransport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		ctx, span := Start(
			request.Context(), "HTTP "+request.Method,
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attribute.String("http.request.method", request.Method)),
		)
		outgoing := request.Clone(ctx)
		outgoing.Header = request.Header.Clone()
		if outgoing.Header == nil {
			outgoing.Header = make(http.Header)
		}
		traceContext.Inject(ctx, propagation.HeaderCarrier(outgoing.Header))
		response, err := next.RoundTrip(outgoing)
		if response != nil {
			span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
			if response.StatusCode >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, "server error")
			}
		} else if err != nil {
			span.SetStatus(codes.Error, "request failed")
		}
		span.End()
		return response, err
	})
}

// WrapHTTPTransport composes an existing transport wrapper with trace propagation for client-go.
func WrapHTTPTransport(wrap func(http.RoundTripper) http.RoundTripper) func(http.RoundTripper) http.RoundTripper {
	return func(next http.RoundTripper) http.RoundTripper {
		if wrap != nil {
			next = wrap(next)
		}
		return HTTPTransport(next)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("HTTP response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (w *statusWriter) Push(target string, options *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, options)
	}
	return http.ErrNotSupported
}

func (w *statusWriter) ReadFrom(reader io.Reader) (int64, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(reader)
	}
	return io.Copy(struct{ io.Writer }{w.ResponseWriter}, reader)
}
