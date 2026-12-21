// Package snapshot serves read-only observations to Actions, never live GitHub requests.
package snapshot

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	readspb.UnimplementedGitHubObservationsServer
	DB     *sql.DB
	AppID  int64
	MaxAge time.Duration
}

func failed(ctx context.Context, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.NotFound, "no readable observation")
	}
	slog.ErrorContext(ctx, "read GitHub observation", "error", err)
	return status.Error(codes.Internal, "cannot read observation")
}

func (s *Server) freshness(at sql.NullTime, healthy bool) *readspb.Freshness {
	f := &readspb.Freshness{}
	if at.Valid {
		ms := at.Time.UnixMilli()
		f.CheckedAtUnixMillis = &ms
		f.Fresh = healthy && time.Since(at.Time) < s.MaxAge
	}
	return f
}

func (s *Server) GetBranch(ctx context.Context, req *readspb.Watch) (*readspb.BranchSnapshot, error) {
	id, err := uuid.Parse(req.GetSubscriptionId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid watch ID")
	}
	b := new(readspb.BranchSnapshot)
	var checked sql.NullTime
	var healthy bool
	r, err := sqlcdb.New(s.DB).BranchSnapshot(ctx, sqlcdb.BranchSnapshotParams{ID: id, Column2: s.AppID})
	b.Repository, b.Branch, b.HeadSha = r.FullName, r.SubjectKey, r.HeadSha
	checked, healthy = r.LastSuccessAt, r.Healthy
	if err != nil {
		return nil, failed(ctx, err)
	}
	b.Freshness = s.freshness(checked, healthy)
	return b, nil
}

func (s *Server) GetPullRequest(ctx context.Context, req *readspb.Watch) (*readspb.PullRequestSnapshot, error) {
	id, err := uuid.Parse(req.GetSubscriptionId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid watch ID")
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, failed(ctx, err)
	}
	defer tx.Rollback()
	p := new(readspb.PullRequestSnapshot)
	var checked sql.NullTime
	var healthy bool
	var installation, repo int64
	r, err := sqlcdb.New(tx).PRSnapshot(ctx, sqlcdb.PRSnapshotParams{ID: id, Column2: s.AppID})
	p.Repository, repo, installation, p.Number, p.HeadSha, p.BaseSha, p.State, p.Mergeability = r.FullName, r.RepositoryID, r.InstallationID, r.Number, r.HeadSha, r.BaseSha, r.State, r.Mergeability
	checked, healthy = r.LastSuccessAt, r.Healthy
	if err != nil {
		return nil, failed(ctx, err)
	}
	p.Freshness = s.freshness(checked, healthy)
	if err := s.resources(ctx, tx, p, installation, repo); err != nil {
		return nil, failed(ctx, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, failed(ctx, err)
	}
	return p, nil
}

func (s *Server) resources(ctx context.Context, tx *sql.Tx, p *readspb.PullRequestSnapshot, installation, repo int64) error {
	rows, err := sqlcdb.New(tx).EventStatus(ctx, sqlcdb.EventStatusParams{
		AppID:          int64(s.AppID),
		InstallationID: int64(installation),
		RepositoryID:   int64(repo),
		Column4:        int64(p.Number),
	})
	if err != nil {
		return err
	}

	for _, eventStatusRow := range rows {
		var event string
		var at sql.NullTime
		var healthy bool
		event = eventStatusRow.Event
		at = eventStatusRow.LastSuccessAt
		healthy = eventStatusRow.Column3.Bool
		f := s.freshness(at, healthy && p.Freshness.Fresh)
		switch event {
		case "review":
			p.ReviewList = f
		case "check_run":
			p.CheckRuns = f
		case "status":
			p.CommitStatuses = f
		}
	}

	checks, err := sqlcdb.New(tx).CurrentChecks(ctx, sqlcdb.CurrentChecksParams{
		AppID:          int64(s.AppID),
		InstallationID: int64(installation),
		RepositoryID:   int64(repo),
		HeadSha:        p.HeadSha,
	})
	if err != nil {
		return err
	}

	for _, currentChecksRow := range checks {
		c := new(readspb.Check)
		c.Event = currentChecksRow.Event
		c.Key = currentChecksRow.EntityKey
		c.Name = string(currentChecksRow.CheckNameBytes)
		c.Status = currentChecksRow.CheckStatus
		c.Conclusion = currentChecksRow.CheckConclusion
		p.Checks = append(p.Checks, c)
	}

	reviews, err := sqlcdb.New(tx).CurrentReviews(ctx, sqlcdb.CurrentReviewsParams{
		AppID:             int64(s.AppID),
		InstallationID:    int64(installation),
		RepositoryID:      int64(repo),
		PullRequestNumber: int64(p.Number),
	})
	if err != nil {
		return err
	}

	for _, currentReviewsRow := range reviews {
		r := new(readspb.Review)
		r.Id = currentReviewsRow.EntityID
		r.ReviewerId = currentReviewsRow.ReviewerID.Int64
		r.State = *currentReviewsRow.ReviewState
		r.CommitSha = currentReviewsRow.CommitSha
		p.Reviews = append(p.Reviews, r)
	}
	return nil
}
