package observation

import (
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // GitHub source validation shares a package name with the subscription model.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
)

// CheckRunStatus uses GitHub's CheckRunStatus vocabulary.
type CheckRunStatus string

const (
	CheckRunQueued     CheckRunStatus = "queued"
	CheckRunWaiting    CheckRunStatus = "waiting"
	CheckRunPending    CheckRunStatus = "pending"
	CheckRunRequested  CheckRunStatus = "requested"
	CheckRunInProgress CheckRunStatus = "in_progress"
	CheckRunCompleted  CheckRunStatus = "completed"
)

func (s CheckRunStatus) Valid() bool {
	switch s {
	case CheckRunQueued, CheckRunWaiting, CheckRunPending, CheckRunRequested, CheckRunInProgress, CheckRunCompleted:
		return true
	default:
		return false
	}
}

// IsCheckConclusion reports whether value is a conclusion GitHub gives a completed check run or workflow run.
func IsCheckConclusion(value string) bool {
	switch value {
	case "success", "failure", "neutral", "cancelled", "timed_out", "action_required", "stale", "skipped", "startup_failure":
		return true
	default:
		return false
	}
}

// CheckRun is one native check-run fact, whether first found by a webhook or by subscription repair.
type CheckRun struct {
	RepositoryID int64
	HeadSHA      string
	ID           int64
	AppID        int64
	Name         string
	Status       CheckRunStatus
	Conclusion   *string
	DetailsURL   string
	StartedAt    *time.Time
	CompletedAt  *time.Time
}

// CommitStatusState uses GitHub's CommitStatusState vocabulary.
type CommitStatusState string

const (
	CommitStatusError   CommitStatusState = "error"
	CommitStatusFailure CommitStatusState = "failure"
	CommitStatusPending CommitStatusState = "pending"
	CommitStatusSuccess CommitStatusState = "success"
)

func (s CommitStatusState) Valid() bool {
	switch s {
	case CommitStatusError, CommitStatusFailure, CommitStatusPending, CommitStatusSuccess:
		return true
	default:
		return false
	}
}

// CommitStatus is one native commit-status fact, whether first found by a webhook or by subscription repair.
type CommitStatus struct {
	RepositoryID int64
	SHA          string
	ID           int64
	Context      string
	State        CommitStatusState
	TargetURL    string
	// Description is the poster's short summary of the state; nil when GitHub has none.
	Description *string
	UpdatedAt   *time.Time
}

// NormalizeCheckRun validates and normalizes one native check-run fact.
func NormalizeCheckRun(run CheckRun) (CheckRun, error) {
	if run.RepositoryID <= 0 || !githubmodel.IsCommitSHA(run.HeadSHA) || run.ID <= 0 {
		return CheckRun{}, model.Invalid("check run must name a repository, commit SHA and ID")
	}
	if run.AppID < 0 {
		return CheckRun{}, model.Invalid("check run App ID must not be negative")
	}
	if err := model.CheckText("check run name", run.Name, 1, 512); err != nil {
		return CheckRun{}, err
	}
	if err := model.CheckText("check run details URL", run.DetailsURL, 0, 4096); err != nil {
		return CheckRun{}, err
	}
	if !run.Status.Valid() {
		return CheckRun{}, model.Invalid("check run status is invalid")
	}
	if run.Conclusion != nil {
		if err := model.CheckText("check run conclusion", *run.Conclusion, 1, 128); err != nil {
			return CheckRun{}, err
		}
		if run.Status != CheckRunCompleted {
			return CheckRun{}, model.Invalid("non-completed check run cannot have a conclusion")
		}
	}
	if run.Status == CheckRunCompleted && run.Conclusion == nil {
		return CheckRun{}, model.Invalid("completed check run must have a conclusion")
	}
	if run.StartedAt != nil {
		value := run.StartedAt.UTC().Truncate(time.Microsecond)
		run.StartedAt = &value
	}
	if run.CompletedAt != nil {
		value := run.CompletedAt.UTC().Truncate(time.Microsecond)
		run.CompletedAt = &value
	}
	return run, nil
}

// NormalizeCommitStatus validates and normalizes one native commit-status fact.
func NormalizeCommitStatus(status CommitStatus) (CommitStatus, error) {
	if status.RepositoryID <= 0 || !githubmodel.IsCommitSHA(status.SHA) || status.ID <= 0 {
		return CommitStatus{}, model.Invalid("commit status must name a repository, commit SHA and ID")
	}
	if err := model.CheckText("commit status context", status.Context, 1, 512); err != nil {
		return CommitStatus{}, err
	}
	if err := model.CheckText("commit status target URL", status.TargetURL, 0, 4096); err != nil {
		return CommitStatus{}, err
	}
	if status.Description != nil {
		if err := model.CheckText("commit status description", *status.Description, 1, 1024); err != nil {
			return CommitStatus{}, err
		}
	}
	if !status.State.Valid() {
		return CommitStatus{}, model.Invalid("commit status state is invalid")
	}
	if status.UpdatedAt != nil {
		value := status.UpdatedAt.UTC().Truncate(time.Microsecond)
		status.UpdatedAt = &value
	}
	return status, nil
}
