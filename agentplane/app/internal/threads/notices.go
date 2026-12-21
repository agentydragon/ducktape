package threads

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"
)

const MaxNoticePage = 100

var ErrNoticeCursor = errors.New("notice history cursor does not belong to this operator and Session")

type NoticeRevision struct {
	CommandID     string
	Version       int64
	OutcomeCursor int64
}

type NoticeAcknowledgement struct {
	NoticeRevision
	ID             int64
	AcknowledgedAt time.Time
}

func (s *Store) AcknowledgeNotice(ctx context.Context, scope OperatorScope, notice NoticeRevision) error {
	if notice.OutcomeCursor > 0 {
		err := sqlcdb.New(s.db).AckFailure(ctx, sqlcdb.AckFailureParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			CommandID:       notice.CommandID,
			OutcomeCursor:   notice.OutcomeCursor,
		})
		return err
	}
	err := sqlcdb.New(s.db).AckReceipt(ctx, sqlcdb.AckReceiptParams{
		ThreadID:        scope.ThreadID,
		OperatorIssuer:  scope.Issuer,
		OperatorSubject: scope.Subject,
		CommandID:       notice.CommandID,
		ReceiptVersion:  notice.Version,
	})
	return err
}

func (s *Store) FindNoticeAcknowledgements(ctx context.Context, scope OperatorScope, notices []NoticeRevision) ([]NoticeAcknowledgement, error) {
	if len(notices) == 0 || len(notices) > MaxNoticePage {
		return nil, fmt.Errorf("expected 1 to %d notice revisions", MaxNoticePage)
	}
	commands := make([]string, len(notices))
	versions := make([]int64, len(notices))
	outcomes := make([]int64, len(notices))
	for i, n := range notices {
		commands[i], versions[i], outcomes[i] = n.CommandID, n.Version, n.OutcomeCursor
	}
	rows, err := sqlcdb.New(s.db).FindNotices(ctx, sqlcdb.FindNoticesParams{
		ThreadID:        scope.ThreadID,
		OperatorIssuer:  scope.Issuer,
		OperatorSubject: scope.Subject,
		Commands:        commands,
		Versions:        versions,
		Outcomes:        outcomes,
	})
	if err != nil {
		return nil, err
	}
	var records []NoticeAcknowledgement
	for _, row := range rows {
		records = append(records, noticeRecord(row))
	}
	return records, nil
}

// ListNoticeAcknowledgements returns at most limit+1 records, newest insert first.
// The immutable ID distinguishes simultaneous acknowledgements across browser tabs.
func (s *Store) ListNoticeAcknowledgements(ctx context.Context, scope OperatorScope, before *int64, limit int) ([]NoticeAcknowledgement, error) {
	return s.listAcknowledgements(ctx, scope, before, limit, false)
}

func (s *Store) ListExecutionFailureAcknowledgements(ctx context.Context, scope OperatorScope, before *int64, limit int) ([]NoticeAcknowledgement, error) {
	return s.listAcknowledgements(ctx, scope, before, limit, true)
}

func (s *Store) listAcknowledgements(ctx context.Context, scope OperatorScope, before *int64, limit int, execution bool) ([]NoticeAcknowledgement, error) {
	if limit < 1 || limit > MaxNoticePage {
		return nil, fmt.Errorf("expected a page of 1 to %d notices", MaxNoticePage)
	}
	// Include the cursor record so we can verify its ownership in the same snapshot.
	// The token itself contains only its immutable row ID.
	rowLimit := limit + 1
	params := sqlcdb.ListNoticesParams{ThreadID: scope.ThreadID, OperatorIssuer: scope.Issuer, OperatorSubject: scope.Subject, Execution: execution}
	if before != nil {
		rowLimit++
		params.BeforeID, params.HasBefore = *before, true
	}
	params.PageSize = int32(rowLimit)
	rows, err := sqlcdb.New(s.db).ListNotices(ctx, params)
	if err != nil {
		return nil, err
	}
	var records []NoticeAcknowledgement
	for _, row := range rows {
		records = append(records, noticeRecord(sqlcdb.FindNoticesRow(row)))
	}
	if before != nil {
		if len(records) == 0 || records[0].ID != *before {
			return nil, ErrNoticeCursor
		}
		records = records[1:]
	}
	return records, nil
}

func noticeRecord(row sqlcdb.FindNoticesRow) NoticeAcknowledgement {
	return NoticeAcknowledgement{ID: row.AcknowledgementID, AcknowledgedAt: row.AcknowledgedAt, NoticeRevision: NoticeRevision{CommandID: row.CommandID, Version: row.ReceiptVersion, OutcomeCursor: row.OutcomeCursor}}
}
