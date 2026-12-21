// Package snapshot serves read-only observations to Actions, never live GitHub requests.
package snapshot

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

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

// A watch is a selector, not authority. Check the exact current installation
// grant and the observation in one database snapshot, including resource lists.
const watched = `
 FROM subscription s
 JOIN github_repository r ON r.repository_id=s.github_repository_id
 JOIN github_repository_access a ON (a.app_id,a.installation_id,a.repository_id)=(s.github_app_id,s.github_installation_id,r.repository_id)
 JOIN github_installation i ON (i.app_id,i.installation_id,i.generation)=(a.app_id,a.installation_id,a.validated_installation_generation)
 JOIN github_subject u ON (u.repository_id,u.kind,u.subject_key)=(r.repository_id,s.github_subject_kind,s.github_subject_key)
`
const live = ` WHERE s.id=$1 AND s.github_app_id=$2 AND s.expires_at>now() AND a.error IS NULL AND a.valid_until>now() `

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
	err = s.DB.QueryRowContext(ctx, `SELECT r.full_name,u.subject_key,b.head_sha,u.last_success_at,
 u.error IS NULL AND (u.next_attempt IS NULL OR u.next_attempt>now())`+watched+`
 JOIN github_branch_observation b ON b.repository_id=r.repository_id AND b.app_id=a.app_id AND b.branch_name=u.subject_key
 `+live+` AND u.kind='branch'`, id, s.AppID).Scan(&b.Repository, &b.Branch, &b.HeadSha, &checked, &healthy)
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
	err = tx.QueryRowContext(ctx, `SELECT r.full_name,r.repository_id,a.installation_id,p.number,p.head_sha,p.base_sha,p.state,p.mergeability,
 u.last_success_at,u.error IS NULL AND (u.next_attempt IS NULL OR u.next_attempt>now())`+watched+`
 JOIN github_pull_request p ON p.repository_id=r.repository_id AND p.number::text=u.subject_key
 `+live+` AND u.kind='pull_request'`, id, s.AppID).Scan(&p.Repository, &repo, &installation, &p.Number, &p.HeadSha, &p.BaseSha, &p.State, &p.Mergeability, &checked, &healthy)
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
	args := []any{s.AppID, installation, repo, p.Number}
	rows, err := tx.QueryContext(ctx, `
 SELECT event,last_success_at,error IS NULL AND (next_attempt IS NULL OR next_attempt>now())
 FROM github_commit_refresh WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3 AND subject_key=$4::bigint::text AND subject_kind='pull_request'
 UNION ALL
 SELECT 'review',last_success_at,error IS NULL AND (next_attempt IS NULL OR next_attempt>now())
 FROM github_review_refresh WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3 AND subject_key=$4::bigint::text AND subject_kind='pull_request'`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event string
		var at sql.NullTime
		var healthy bool
		if err := rows.Scan(&event, &at, &healthy); err != nil {
			return err
		}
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
	if err := rows.Err(); err != nil {
		return err
	}
	checks, err := tx.QueryContext(ctx, `SELECT event,entity_key,coalesce(check_name_bytes,convert_to(check_name,'UTF8'),''::bytea),coalesce(check_status,commit_state,''),coalesce(check_conclusion,'')
 FROM github_commit_current WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3 AND head_sha=$4
 ORDER BY event,entity_key`, s.AppID, installation, repo, p.HeadSha)
	if err != nil {
		return err
	}
	defer checks.Close()
	for checks.Next() {
		c := new(readspb.Check)
		if err := checks.Scan(&c.Event, &c.Key, &c.Name, &c.Status, &c.Conclusion); err != nil {
			return err
		}
		p.Checks = append(p.Checks, c)
	}
	if err := checks.Err(); err != nil {
		return err
	}
	reviews, err := tx.QueryContext(ctx, `SELECT entity_id,reviewer_id,review_state,coalesce(commit_sha,'')
 FROM github_pr_state_current WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3 AND pull_request_number=$4
 AND event='pull_request_review' ORDER BY entity_id`, args...)
	if err != nil {
		return err
	}
	defer reviews.Close()
	for reviews.Next() {
		r := new(readspb.Review)
		if err := reviews.Scan(&r.Id, &r.ReviewerId, &r.State, &r.CommitSha); err != nil {
			return err
		}
		p.Reviews = append(p.Reviews, r)
	}
	return reviews.Err()
}
