package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
)

// These are the reads and writes of shared GitHub state a reconcile makes between its calls to GitHub, each in a
// short transaction of its own: no lock is held while GitHub is called.

// SubjectState is the refresh state a match of a subject is made under.
type SubjectState struct {
	// Generation moves on when an event invalidates the subject.
	Generation int64
	// LastSuccessAt is when the subject was last refreshed, nil while it never was.
	LastSuccessAt *time.Time
	// RetryAt is an explicit pending follow-up, such as mergeability settling or a failed refresh.
	RetryAt *time.Time
	// RetryAfterFailure says RetryAt retries a failed refresh rather than waiting for mergeability.
	RetryAfterFailure bool
	// PullRequestState is empty until a pull request has been observed.
	PullRequestState githubmodel.PullRequestState
}

// Subject reads the refresh state of the subject.
func (g *State) Subject(ctx context.Context, key SubjectKey) (SubjectState, error) {
	row, err := loadRefresh(ctx, g.db, key)
	if err != nil {
		return SubjectState{}, err
	}
	state := SubjectState{Generation: row.generation}
	if row.lastSuccessAt.Valid {
		state.LastSuccessAt = utc(row.lastSuccessAt.Time)
	}
	if row.nextAttempt.Valid {
		state.RetryAt = utc(row.nextAttempt.Time)
		state.RetryAfterFailure = row.errorMessage.Valid
	}
	if key.Kind != "pull_request" {
		return state, nil
	}
	number, err := strconv.ParseInt(key.Key, 10, 64)
	if err != nil {
		return SubjectState{}, fmt.Errorf("pull request subject %q: %w", key.Key, err)
	}
	subjectRow, err := sqlcdb.New(g.db).Subject(ctx, int64(key.RepositoryID), int64(number))
	prState := githubmodel.PullRequestState(subjectRow)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SubjectState{}, err
	}
	state.PullRequestState = prState
	return state, nil
}

// RepositoryName is the name last seen for the repository.
func (g *State) RepositoryName(ctx context.Context, repositoryID int64) (string, error) {
	name, err := sqlcdb.New(g.db).RepositoryName(ctx, int64(repositoryID))
	if err != nil {
		return "", fmt.Errorf("github_repository %d: %w", repositoryID, err)
	}
	return name, nil
}

// Grant records the installation's access to the repository, and the installation and the repository with it,
// unless they are known. The grant is not valid until it is refreshed.
func (g *State) Grant(ctx context.Context, key AccessKey, repositoryName string) error {
	return g.runner.RunNamed(ctx, transaction.OperationSubscribe, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		return GrantTx(ctx, tx, key, repositoryName)
	})
}

// GrantTx writes the rows of a grant that are not there. The caller holds the GitHub lock.
func GrantTx(ctx context.Context, tx transaction.Tx, key AccessKey, repositoryName string) error {
	if err := ensureInstallation(ctx, tx, key.AppID, key.InstallationID); err != nil {
		return err
	}
	if err := ensureRepository(ctx, tx, key.RepositoryID, repositoryName); err != nil {
		return err
	}
	return tx.Queries.GrantAccess(ctx, sqlcdb.GrantAccessParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.RepositoryID),
	})
}

func ensureInstallation(ctx context.Context, tx transaction.Tx, appID, installationID int64) error {
	return tx.Queries.EnsureInstallation(ctx, int64(appID), int64(installationID))
}

// Only a successful access refresh may rename a known repository.
func ensureRepository(ctx context.Context, tx transaction.Tx, repositoryID int64, name string) error {
	return tx.Queries.EnsureRepository(ctx, int64(repositoryID), name)
}

// SubjectGenerationTx reads the generation fenced by a recorded source page in its publication transaction.
func SubjectGenerationTx(ctx context.Context, tx transaction.Tx, key SubjectKey) (int64, error) {
	generation, err := tx.Queries.SubjectGeneration(ctx, sqlcdb.SubjectGenerationParams{
		RepositoryID: int64(key.RepositoryID),
		Kind:         key.Kind,
		SubjectKey:   key.Key,
	})
	if err != nil {
		return 0, fmt.Errorf("github_subject %+v: %w", key, err)
	}
	return generation, nil
}
