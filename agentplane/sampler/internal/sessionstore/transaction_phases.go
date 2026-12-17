package sessionstore

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
)

const (
	conversationLock = iota
	sessionLock
	contextRefs
	contextContentFetch
	contextRestore
	transactionPhaseCount
)

var transactionPhaseNames = [transactionPhaseCount]string{
	conversationLock:    "conversation_lock",
	sessionLock:         "session_lock",
	contextRefs:         "context_refs",
	contextContentFetch: "context_content_fetch",
	contextRestore:      "context_restore",
}

type transactionPhases [transactionPhaseCount]time.Duration

type transactionPhasesKey struct{}

func transactionPhasesFrom(ctx context.Context) *transactionPhases {
	phases, _ := ctx.Value(transactionPhasesKey{}).(*transactionPhases)
	return phases
}

func recordTransactionPhase(ctx context.Context, phase int, started time.Time) {
	if phases := transactionPhasesFrom(ctx); phases != nil {
		phases[phase] += time.Since(started)
	}
}

func queryLockedSession(ctx context.Context, tx *sql.Tx, query string, args ...any) (*Session, error) {
	started := time.Now()
	session, err := scanSession(tx.QueryRowContext(ctx, query, args...))
	recordTransactionPhase(ctx, sessionLock, started)
	return session, err
}

func (p *transactionPhases) recordContextReads(timing contentdb.ReadTiming) {
	p[contextRefs] += timing.ContextRefs
	p[contextContentFetch] += timing.ContentFetch
	// Reads are synchronous. The remaining time covers reference expansion,
	// native decoding and context assembly.
	p[contextRestore] += timing.Total - timing.ContextRefs - timing.ContentFetch
}

func (p *transactionPhases) logAttributes() []slog.Attr {
	var attrs []slog.Attr
	for phase, elapsed := range p {
		if elapsed > 0 {
			attrs = append(attrs, slog.Int64(transactionPhaseNames[phase]+"_ms", elapsed.Milliseconds()))
		}
	}
	return attrs
}

func (p *transactionPhases) recordMetrics(ctx context.Context, operation string, err error) {
	for phase, elapsed := range p {
		if elapsed > 0 {
			samplermetrics.ContextTransactionPhase(ctx, operation, transactionPhaseNames[phase], elapsed, err)
		}
	}
}
