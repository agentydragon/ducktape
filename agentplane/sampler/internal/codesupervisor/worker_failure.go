package codesupervisor

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var errMissingCallResult = errors.New("stored call result has no outcome")

// CallbackFailureMessage identifies the structured log record used by the outage fixture.
const CallbackFailureMessage = "Code Mode worker callback failed"

// callbackFailure keeps safe facts from the first fatal callback. Driver error text
// can contain SQL, request data, or connection parameters.
type callbackFailure struct {
	operation   string
	dbOperation string
	budget      time.Duration
	backendPID  int
	sqlstate    string
	cause       string
	err         error
}

func newCallbackFailure(operation string, budget time.Duration, err error) *callbackFailure {
	f := &callbackFailure{operation: operation, budget: budget, err: err}
	var transaction *postgres.NamedTransactionError
	if errors.As(err, &transaction) {
		f.dbOperation, f.backendPID = transaction.Operation, transaction.BackendPID
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		f.sqlstate = state.SQLState()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		f.cause = "deadline exceeded"
	case errors.Is(err, context.Canceled):
		f.cause = "operation canceled"
	case errors.Is(err, lease.ErrLost):
		f.cause = "cell lease lost"
	case errors.Is(err, errMissingCallResult):
		f.cause = errMissingCallResult.Error()
	case errors.Is(err, driver.ErrBadConn), errors.Is(err, sql.ErrConnDone):
		f.cause = "PostgreSQL connection closed"
	case errors.Is(err, sql.ErrTxDone):
		f.cause = "PostgreSQL transaction already finished"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		f.cause = "unexpected end of callback input"
	case status.Code(err) != codes.Unknown:
		f.cause = "callback RPC returned " + status.Code(err).String()
	case f.dbOperation != "" || f.sqlstate != "":
		f.cause = "PostgreSQL operation failed"
	default:
		f.cause = "callback operation failed"
	}
	return f
}

func (f *callbackFailure) Unwrap() error { return f.err }

func (f *callbackFailure) Error() string {
	msg := fmt.Sprintf("%s: %s", f.operation, f.cause)
	if f.dbOperation != "" {
		msg += " (PostgreSQL operation " + f.dbOperation + ")"
	}
	if f.budget > 0 {
		msg += ", database operation budget " + f.budget.String()
	}
	if f.sqlstate != "" {
		msg += ", SQLSTATE " + f.sqlstate
	}
	if f.backendPID != 0 {
		msg += fmt.Sprintf(", PostgreSQL backend PID %d", f.backendPID)
	}
	return msg
}

func (r *workerRPC) callbackError(operation string, cause error) error {
	if r.host.ctx.Err() != nil {
		return status.Error(codes.Canceled, "worker is stopping")
	}
	r.failOnce.Do(func() {
		failure := newCallbackFailure(operation, r.host.limits.GetDbOperationTimeout().AsDuration(), cause)
		slog.Warn(CallbackFailureMessage, "cell_id", r.host.cell.ID,
			"operation", failure.operation, "cause", failure.cause, "grpc_code", codes.Unavailable.String(),
			"db_operation", failure.dbOperation, "db_operation_budget", failure.budget.String(),
			"sqlstate", failure.sqlstate, "pg_backend_pid", failure.backendPID)
		// Do not let the worker retry an operation that may have committed.
		r.cancel(failure)
	})
	return r.callbackStatus("worker callback failed")
}

func (r *workerRPC) callbackStatus(message string) error {
	if failure, ok := context.Cause(r.ctx).(*callbackFailure); ok {
		message += ": " + failure.Error()
	}
	return status.Error(codes.Unavailable, message)
}

func (r *workerRPC) callbackInterruption() *codemodepb.Finished {
	if _, ok := context.Cause(r.ctx).(*callbackFailure); ok {
		result := interrupted(codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST)
		result.Error = r.callbackStatus("worker callback failed").Error()
		return result
	}
	return nil
}
