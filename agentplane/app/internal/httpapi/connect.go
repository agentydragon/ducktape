package httpapi

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"
	"google.golang.org/grpc/status"
)

// ConnectError preserves gRPC status codes and public messages across the browser boundary.
func ConnectError(err error) error {
	st := status.Convert(err)
	result := connect.NewError(connect.Code(st.Code()), errors.New(st.Message()))
	// Pass packed Any values through even if App does not link the detail's schema.
	for _, packed := range st.Proto().GetDetails() {
		detail, err := connect.NewErrorDetail(packed)
		if err == nil {
			result.AddDetail(detail)
		}
	}
	return result
}

// RegisterUnary adapts a typed RPC to the browser's Connect protocol.
func RegisterUnary[Req, Res any](server RouteRegistrar, procedure string, call func(context.Context, *Req) (*Res, error), operatorOnly bool) {
	handler := connect.NewUnaryHandler(procedure, func(ctx context.Context, request *connect.Request[Req]) (*connect.Response[Res], error) {
		response, err := call(ctx, request.Msg)
		if err != nil {
			return nil, ConnectError(err)
		}
		return connect.NewResponse(response), nil
	}, connect.WithRequireConnectProtocolHeader())
	server.RegisterRawRoute("POST /upstream/app"+procedure, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		handler.ServeHTTP(w, r)
	}), operatorOnly)
}
