package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Exit statuses. Those below 11 are shared by every command group; docs/agent_cli.md owns the meanings.
const (
	ExitRefused          = 1
	ExitUsage            = 2
	ExitTransient        = 3
	ExitConflict         = 4
	ExitNotFound         = 5
	ExitDeadline         = 10
	ExitDenied           = 11
	ExitFailed           = 12
	ExitCancelled        = 13
	ExitExecutionUnknown = 14
	ExitTooLate          = 16
	ExitAlreadyFinished  = 17
)

// Who refused a call.
const (
	sourceGRPC   = "grpc"
	sourceClient = "client"
)

// ErrInterrupted means SIGINT or SIGTERM ended the command; the exit status is 128 plus the signal.
var ErrInterrupted = errors.New("interrupted")

// Outcome is a nonzero exit whose answer the command has already printed on stdout.
type Outcome int

func (o Outcome) Error() string { return fmt.Sprintf("exit status %d", int(o)) }

// ExitWith ends a command with status code; 0 is success.
func ExitWith(code int) error {
	if code == 0 {
		return nil
	}
	return Outcome(code)
}

// APIError is the error envelope's body. Common absent fields are null; lifecycle details appear
// only when the resume backend supplies them.
type APIError struct {
	Code              string          `json:"code"`
	Message           string          `json:"message"`
	Source            string          `json:"source"`
	HTTPStatus        *int            `json:"http_status"`
	Reason            *string         `json:"reason"`
	RetryAfterSeconds *int            `json:"retry_after_seconds"`
	ResumeEligibility json.RawMessage `json:"resume_eligibility,omitempty"`
	WakeAssessment    json.RawMessage `json:"wake_assessment,omitempty"`
}

type Envelope struct {
	Error APIError `json:"error"`
}

// Failure is a command that did not get its answer: the envelope for stderr and the exit status.
type Failure struct {
	APIError
	Exit int
}

func (f *Failure) Error() string {
	return fmt.Sprintf("%s: %s", f.Code, f.Message)
}

func GRPCFailure(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ErrInterrupted
	}
	st, ok := status.FromError(err)
	if !ok {
		return ClientFailure(ExitTransient, "UNAVAILABLE", "%v", err)
	}
	grpcCode := st.Code().String()
	if name, ok := code.Code_name[int32(st.Code())]; ok {
		grpcCode = name
	}
	f := &Failure{APIError: APIError{Code: grpcCode, Message: st.Message(), Source: sourceGRPC}}
	if f.Message == "" {
		f.Message = grpcCode
	}

	switch st.Code() {
	case codes.NotFound:
		f.Exit = ExitNotFound
	case codes.AlreadyExists, codes.Aborted:
		f.Exit = ExitConflict
	case codes.ResourceExhausted, codes.Unavailable, codes.DeadlineExceeded, codes.Canceled:
		f.Exit = ExitTransient
	case codes.InvalidArgument, codes.Unauthenticated, codes.PermissionDenied, codes.FailedPrecondition, codes.OutOfRange:
		f.Exit = ExitRefused
	default:
		f.Exit = ExitRefused
	}
	for _, detail := range st.Details() {
		if retry, ok := detail.(*errdetails.RetryInfo); ok && retry.GetRetryDelay() != nil {
			seconds := max(0, int(math.Ceil(retry.GetRetryDelay().AsDuration().Seconds())))
			f.RetryAfterSeconds = &seconds
		}
	}
	return f
}

func ClientFailure(Exit int, code, format string, args ...any) *Failure {
	return &Failure{Exit: Exit, APIError: APIError{Code: code, Message: fmt.Sprintf(format, args...), Source: sourceClient}}
}

func UsageFailure(format string, args ...any) *Failure {
	return ClientFailure(ExitUsage, "INVALID_ARGUMENT", format, args...)
}

func InvalidResponse(format string, args ...any) *Failure {
	return ClientFailure(ExitRefused, "INTERNAL", "unusable response: "+format, args...)
}
