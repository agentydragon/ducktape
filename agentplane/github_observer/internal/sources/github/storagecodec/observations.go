package storagecodec

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
)

func Timestamp(t time.Time) *string { return new(t.Format(time.RFC3339Nano)) }
func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return Timestamp(*t)
}

func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func line(v *int) *int64 {
	if v == nil {
		return nil
	}
	return new(int64(*v))
}

func reviewer(v *observation.Reviewer) *storagepb.Reviewer {
	if v == nil {
		return nil
	}
	return &storagepb.Reviewer{Id: &v.ID, Login: &v.Login}
}

func CheckRun(v observation.CheckRun) *storagepb.CheckRun {
	return &storagepb.CheckRun{
		RepositoryId: &v.RepositoryID, HeadSha: &v.HeadSHA, Id: &v.ID, AppId: optional(v.AppID),
		Name: &v.Name, Status: new(string(v.Status)), Conclusion: v.Conclusion, DetailsUrl: &v.DetailsURL,
		StartedAt: optionalTime(v.StartedAt), CompletedAt: optionalTime(v.CompletedAt),
	}
}

func CommitStatus(v observation.CommitStatus) *storagepb.CommitStatus {
	return &storagepb.CommitStatus{
		RepositoryId: &v.RepositoryID, Sha: &v.SHA, Id: &v.ID,
		Context: &v.Context, State: new(string(v.State)), TargetUrl: &v.TargetURL, Description: v.Description, UpdatedAt: optionalTime(v.UpdatedAt),
	}
}

func Lifecycle(v observation.PRLifecycle) *storagepb.Lifecycle {
	return &storagepb.Lifecycle{PullRequestNumber: &v.PullRequestNumber, State: new(string(v.State)), HeadSha: &v.HeadSHA, BaseRef: &v.BaseRef, Action: v.Action}
}

func Review(number int64, v observation.Review) *storagepb.Review {
	return &storagepb.Review{PullRequestNumber: &number, Id: &v.ID, Reviewer: reviewer(&v.Reviewer), State: new(string(v.State)), CommitSha: &v.CommitSHA, SubmittedAt: optionalTime(v.SubmittedAt), Body: &v.Body, HtmlUrl: &v.HTMLURL, Action: v.Action}
}

func Comment(number int64, v observation.Comment, at time.Time) *storagepb.Comment {
	return &storagepb.Comment{
		PullRequestNumber: &number, Id: &v.ID, User: reviewer(v.User), CreatedAt: Timestamp(v.CreatedAt), UpdatedAt: Timestamp(v.UpdatedAt),
		Body: &v.Body, HtmlUrl: &v.HTMLURL, Path: optional(v.Path), Line: line(v.Line), OriginalLine: line(v.OriginalLine), StartLine: line(v.StartLine), OriginalStartLine: line(v.OriginalStartLine),
		Position: line(v.Position), OriginalPosition: line(v.OriginalPosition), CommitSha: optional(v.CommitSHA), OriginalCommitSha: optional(v.OriginalCommitSHA),
		DiffHunk: optional(v.DiffHunk), Side: optional(v.Side), StartSide: optional(v.StartSide), SubjectType: optional(v.SubjectType), InReplyToId: v.InReplyToID, ObservedAt: Timestamp(at),
	}
}
