package transaction

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
)

// Operation is a closed set of transaction names safe for PostgreSQL and metric dimensions.
type Operation uint8

const (
	OperationOther Operation = iota
	OperationIngest
	OperationApplyReceipt
	OperationSubscribe
	OperationRefreshAcquire
	OperationRefreshComplete
	OperationPagePreparation
	OperationCheckpoint
	OperationCleanupPayloads
	OperationCleanup
	OperationSubscriptionClaim
	OperationSourceStatus
	OperationSourceSchedule
	OperationSubscriptionExpiry
	operationCount
)

func (operation Operation) String() string {
	switch operation {
	case OperationApplyReceipt:
		return "github.apply_receipt"
	case OperationIngest:
		return "github.ingest"
	case OperationSubscribe:
		return "subscription.subscribe"
	case OperationRefreshAcquire:
		return "github.refresh_acquire"
	case OperationRefreshComplete:
		return "github.refresh_complete"
	case OperationPagePreparation:
		return "github.page_prepare"
	case OperationCheckpoint:
		return "github.checkpoint"
	case OperationCleanupPayloads:
		return "github.cleanup_payloads"
	case OperationCleanup:
		return "github.cleanup"
	case OperationSubscriptionClaim:
		return "subscription.claim"
	case OperationSourceStatus:
		return "subscription.source_status"
	case OperationSourceSchedule:
		return "subscription.source_schedule"
	case OperationSubscriptionExpiry:
		return "subscription.expiry"
	default:
		return "other"
	}
}

// Phase is a closed set of GitHub transaction and matching phases.
type Phase uint8

const (
	PhasePRInvalidation Phase = iota
	PhaseReceipt
	PhaseWake
	PhaseRawMatching
	PhaseCheckpointWork
)

func (phase Phase) String() string {
	switch phase {
	case PhasePRInvalidation:
		return "pr_invalidation"
	case PhaseReceipt:
		return "receipt"
	case PhaseWake:
		return "wake"
	case PhaseRawMatching:
		return "raw_matching"
	case PhaseCheckpointWork:
		return "checkpoint"
	default:
		return "other"
	}
}

// EventFamily groups verified GitHub webhook events into a bounded metric dimension.
type EventFamily uint8

const (
	EventFamilyUnknown EventFamily = iota
	EventFamilyPullRequest
	EventFamilyPush
	EventFamilyIssue
	EventFamilyCI
	EventFamilyOther
)

func (family EventFamily) String() string {
	switch family {
	case EventFamilyPullRequest:
		return "pull_request"
	case EventFamilyPush:
		return "push"
	case EventFamilyIssue:
		return "issue"
	case EventFamilyCI:
		return "ci"
	case EventFamilyOther:
		return "other"
	default:
		return "unverified"
	}
}

// ReceiptStorageOutcome is the coordinator's result for storing one verified webhook receipt.
type ReceiptStorageOutcome uint8

const (
	ReceiptStorageNew ReceiptStorageOutcome = iota
	ReceiptStorageDuplicate
	ReceiptStorageError
)

func (outcome ReceiptStorageOutcome) String() string {
	switch outcome {
	case ReceiptStorageNew:
		return "new"
	case ReceiptStorageDuplicate:
		return "duplicate"
	default:
		return "storage_error"
	}
}

// Outcome describes whether the runner's transaction committed or rolled back.
type Outcome uint8

const (
	OutcomeCommitted Outcome = iota
	OutcomeRolledBack
	OutcomeFailed
)

func (outcome Outcome) String() string {
	switch outcome {
	case OutcomeCommitted:
		return "committed"
	case OutcomeRolledBack:
		return "rolled_back"
	default:
		return "failed"
	}
}

// RPCCode is a normalized gRPC status dimension; out-of-range codes map to unknown.
type RPCCode uint8

const (
	RPCOK RPCCode = iota
	RPCUnknown
	RPCCanceled
	RPCInvalidArgument
	RPCDeadlineExceeded
	RPCNotFound
	RPCAlreadyExists
	RPCPermissionDenied
	RPCResourceExhausted
	RPCFailedPrecondition
	RPCAborted
	RPCOutOfRange
	RPCUnauthenticated
	RPCInternal
	RPCUnavailable
	RPCDataLoss
	RPCUnimplemented
)

func RPCCodeFromGRPC(code codes.Code) RPCCode {
	switch code {
	case codes.OK:
		return RPCOK
	case codes.Canceled:
		return RPCCanceled
	case codes.InvalidArgument:
		return RPCInvalidArgument
	case codes.DeadlineExceeded:
		return RPCDeadlineExceeded
	case codes.NotFound:
		return RPCNotFound
	case codes.AlreadyExists:
		return RPCAlreadyExists
	case codes.PermissionDenied:
		return RPCPermissionDenied
	case codes.ResourceExhausted:
		return RPCResourceExhausted
	case codes.FailedPrecondition:
		return RPCFailedPrecondition
	case codes.Aborted:
		return RPCAborted
	case codes.OutOfRange:
		return RPCOutOfRange
	case codes.Unauthenticated:
		return RPCUnauthenticated
	case codes.Internal:
		return RPCInternal
	case codes.Unavailable:
		return RPCUnavailable
	case codes.DataLoss:
		return RPCDataLoss
	case codes.Unimplemented:
		return RPCUnimplemented
	default:
		return RPCUnknown
	}
}

func (code RPCCode) String() string {
	switch code {
	case RPCOK:
		return "ok"
	case RPCCanceled:
		return "canceled"
	case RPCInvalidArgument:
		return "invalid_argument"
	case RPCDeadlineExceeded:
		return "deadline_exceeded"
	case RPCNotFound:
		return "not_found"
	case RPCAlreadyExists:
		return "already_exists"
	case RPCPermissionDenied:
		return "permission_denied"
	case RPCResourceExhausted:
		return "resource_exhausted"
	case RPCFailedPrecondition:
		return "failed_precondition"
	case RPCAborted:
		return "aborted"
	case RPCOutOfRange:
		return "out_of_range"
	case RPCUnauthenticated:
		return "unauthenticated"
	case RPCInternal:
		return "internal"
	case RPCUnavailable:
		return "unavailable"
	case RPCDataLoss:
		return "data_loss"
	case RPCUnimplemented:
		return "unimplemented"
	default:
		return "unknown"
	}
}

type instruments struct {
	setup, lockHold, phase, matches, oldestOverdue                 metric.Float64Histogram
	transactions, matchDeliveries, rpcCodes, receiptStorage        metric.Int64Counter
	prRowsChanged, subscriptionsSelected, subscriptionsRescheduled metric.Int64Counter
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

var defaultMetrics = sync.OnceValue(func() *instruments {
	meter := otel.Meter("agentplane/notification_service/transaction")
	seconds := func(name, description string) metric.Float64Histogram {
		return must(meter.Float64Histogram(name, metric.WithDescription(description), metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60)))
	}
	count := func(name, description string) metric.Int64Counter {
		return must(meter.Int64Counter(name, metric.WithDescription(description)))
	}
	return &instruments{
		setup:                    seconds("agentplane_notifications_transaction_setup_seconds", "Client-observed setup through PostgreSQL transaction naming, before participant work."),
		lockHold:                 seconds("agentplane_notifications_github_lock_hold_seconds", "Client-observed GitHub advisory-lock hold through commit or rollback."),
		phase:                    seconds("agentplane_notifications_github_phase_seconds", "Client-observed duration of a GitHub transaction or matching phase."),
		oldestOverdue:            seconds("agentplane_notifications_worker_oldest_overdue_seconds", "Overdue age of the oldest claimable subscription when a worker claims source work."),
		matches:                  must(meter.Float64Histogram("agentplane_notifications_github_match_deliveries", metric.WithDescription("Number of deliveries returned by a GitHub matching query."), metric.WithUnit("{delivery}"), metric.WithExplicitBucketBoundaries(0, 1, 2, 4, 8, 16, 32, 64))),
		transactions:             count("agentplane_notifications_transactions_total", "Notification Service SQL transactions by operation and commit outcome."),
		matchDeliveries:          count("agentplane_notifications_github_matches_total", "GitHub matching queries by bounded event family and empty result."),
		receiptStorage:           count("agentplane_notifications_github_receipt_storage_total", "Coordinator outcomes for GitHub receipt storage by bounded event family."),
		rpcCodes:                 count("agentplane_notifications_mailbox_append_rpc_total", "Mailbox append RPC results by bounded gRPC status code."),
		prRowsChanged:            count("agentplane_notifications_github_pr_invalidation_rows_total", "PR subject rows invalidated by committed GitHub transactions."),
		subscriptionsSelected:    count("agentplane_notifications_github_wake_subscriptions_selected_total", "Subscriptions selected by committed GitHub wake transactions."),
		subscriptionsRescheduled: count("agentplane_notifications_github_wake_subscriptions_rescheduled_total", "Subscriptions moved to an earlier due time by committed GitHub wake transactions."),
	}
})

func operationOption(operation Operation) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("operation", operation.String()))
}

// RecordPhase records a bounded phase duration with its transaction or query operation.
func RecordPhase(ctx context.Context, operation Operation, phase Phase, elapsed time.Duration) {
	defaultMetrics().phase.Record(context.WithoutCancel(ctx), elapsed.Seconds(), metric.WithAttributes(
		attribute.String("operation", operation.String()), attribute.String("phase", phase.String())))
}

// RecordMatch records the number of deliveries found and whether the result was empty.
func RecordMatch(ctx context.Context, family EventFamily, count int) {
	metrics := defaultMetrics()
	outcome := "matched"
	if count == 0 {
		outcome = "empty"
	}
	attributes := metric.WithAttributes(attribute.String("event_family", family.String()), attribute.String("outcome", outcome))
	metrics.matchDeliveries.Add(context.WithoutCancel(ctx), 1, attributes)
	metrics.matches.Record(context.WithoutCancel(ctx), float64(count), metric.WithAttributes(attribute.String("event_family", family.String())))
}

// RecordReceiptStorage records the coordinator's final outcome for one receipt operation.
func RecordReceiptStorage(ctx context.Context, family EventFamily, outcome ReceiptStorageOutcome) {
	defaultMetrics().receiptStorage.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		attribute.String("event_family", family.String()), attribute.String("outcome", outcome.String())))
}

// RecordRPCCode records one mailbox append result with a closed gRPC status label.
func RecordRPCCode(ctx context.Context, code RPCCode) {
	defaultMetrics().rpcCodes.Add(context.WithoutCancel(ctx), 1,
		metric.WithAttributes(attribute.String("code", code.String())))
}

// RecordOldestOverdue records the overdue age of the oldest claimable source subscription at claim time.
func RecordOldestOverdue(ctx context.Context, elapsed time.Duration) {
	if elapsed < 0 {
		elapsed = 0
	}
	defaultMetrics().oldestOverdue.Record(context.WithoutCancel(ctx), elapsed.Seconds())
}
