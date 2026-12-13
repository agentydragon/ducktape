package sessionclient

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SourceError is a fixed public error description. Backend messages and credentials are not copied.
type SourceError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// NewSourceError describes a failed backend read by its gRPC code alone. An error without a gRPC
// status, or with code Unknown, is reported as Unavailable.
func NewSourceError(err error) *SourceError {
	code := status.Code(err)
	if code == codes.Unknown {
		code = codes.Unavailable
	}
	message := "service unavailable"
	switch code {
	case codes.Canceled:
		message = "read canceled"
	case codes.DeadlineExceeded:
		message = "read deadline expired"
	case codes.NotFound:
		message = "not found"
	case codes.PermissionDenied, codes.Unauthenticated:
		message = "permission denied"
	case codes.InvalidArgument:
		message = "invalid request"
	case codes.DataLoss:
		message = "retained history has a gap"
	case codes.OutOfRange:
		message = "dispatch deletion coverage expired; resync required"
	}
	return &SourceError{Code: code.String(), Message: message}
}
