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
	readspb.UnimplementedGitHubObservationsServiceServer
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

func (s *Server) GetBranch(ctx context.Context, req *readspb.GetBranchRequest) (*readspb.GetBranchResponse, error) {
	id, err := uuid.Parse(req.GetSubscriptionId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid watch ID")
	}
	r, err := sqlcdb.New(s.DB).BranchSnapshot(ctx, id, s.AppID)
	if err != nil {
		return nil, failed(ctx, err)
	}
	return &readspb.GetBranchResponse{Branch: &readspb.BranchSnapshot{Repository: r.FullName, Branch: r.SubjectKey, HeadSha: r.HeadSha, Freshness: s.freshness(r.LastSuccessAt, r.Healthy)}}, nil
}

func (s *Server) GetPullRequest(ctx context.Context, req *readspb.GetPullRequestRequest) (*readspb.GetPullRequestResponse, error) {
	id, err := uuid.Parse(req.GetSubscriptionId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid watch ID")
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, failed(ctx, err)
	}
	defer tx.Rollback()
	q := sqlcdb.New(tx)
	r, err := q.PRSnapshot(ctx, id, s.AppID)
	if err != nil {
		return nil, failed(ctx, err)
	}
	p := &readspb.PullRequestSnapshot{
		Repository: r.FullName, Number: r.Number, HeadSha: r.HeadSha, BaseSha: r.BaseSha,
		State: r.State, Mergeability: r.Mergeability, Freshness: s.freshness(r.LastSuccessAt, r.Healthy),
	}
	if err := s.resources(ctx, q, p, r.InstallationID, r.RepositoryID); err != nil {
		return nil, failed(ctx, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, failed(ctx, err)
	}
	return &readspb.GetPullRequestResponse{PullRequest: p}, nil
}

func (s *Server) resources(ctx context.Context, q *sqlcdb.Queries, p *readspb.PullRequestSnapshot, installation, repo int64) error {
	rows, err := q.EventStatus(ctx, sqlcdb.EventStatusParams{
		AppID:          int64(s.AppID),
		InstallationID: installation,
		RepositoryID:   repo,
		PrNumber:       int64(p.Number),
	})
	if err != nil {
		return err
	}

	for _, eventStatusRow := range rows {
		healthy := eventStatusRow.Healthy.Bool
		f := s.freshness(eventStatusRow.LastSuccessAt, healthy && p.Freshness.Fresh)
		switch eventStatusRow.Event {
		case "review":
			p.ReviewList = f
		case "check_run":
			p.CheckRuns = f
		case "status":
			p.CommitStatuses = f
		}
	}

	checks, err := q.CurrentChecks(ctx, sqlcdb.CurrentChecksParams{
		AppID:          int64(s.AppID),
		InstallationID: installation,
		RepositoryID:   repo,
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

	reviews, err := q.CurrentReviews(ctx, sqlcdb.CurrentReviewsParams{
		AppID:             int64(s.AppID),
		InstallationID:    installation,
		RepositoryID:      repo,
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
