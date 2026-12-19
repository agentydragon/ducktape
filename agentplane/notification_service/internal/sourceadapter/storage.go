package sourceadapter

import (
	"database/sql"
	"errors"
	"fmt"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	githubstoragecodec "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/storagepb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const (
	actionsProvider = "actions"
	githubProvider  = "github"
)

// PrepareSubscription validates the creation of subscription id and its authorization before
// taking any locks. Even a replay requires matching authorization.
func PrepareSubscription(id uuid.UUID, creation Subscribe, authorization Authorization) (PreparedSubscription, error) {
	if err := creation.Validate(); err != nil {
		return PreparedSubscription{}, err
	}
	// The previous release requires session_id. See the CLEANUP at watchrow.Insert.
	stored := &storagepb.SubscriptionCreation{SessionId: "dispatcher:" + id.String(), LifetimeDays: creation.LifetimeDays}
	var prepared PreparedSubscription
	switch source := creation.Source.(type) {
	case ActionsSource:
		if _, ok := authorization.(ActionsAuthorization); !ok {
			return PreparedSubscription{}, errors.New("an Action subscription needs Action authorization")
		}
		prepared.SourceProvider = actionsProvider
		prepared.actionsAfterSequence = sql.NullInt64{Int64: source.AfterSequence, Valid: true}
		stored.Source = &storagepb.SubscriptionCreation_Actions{Actions: &storagepb.ActionsSource{
			RequestId: source.RequestID[:], AfterSequence: source.AfterSequence,
		}}
	case GitHubSource:
		authorized, ok := authorization.(GitHubAuthorization)
		if !ok {
			return PreparedSubscription{}, errors.New("a GitHub subscription is bound to the access it was authorized under")
		}
		access := authorized.Access
		if access.AppID <= 0 || access.InstallationID <= 0 || access.RepositoryID <= 0 {
			return PreparedSubscription{}, model.Invalid("GitHub access names an App, installation and repository above 0")
		}
		subject, err := githubstate.NewSubjectKey(access.RepositoryID, source.Subject)
		if err != nil {
			return PreparedSubscription{}, err
		}
		github, err := githubstoragecodec.EncodeSubscriptionSource(source.Source)
		if err != nil {
			return PreparedSubscription{}, err
		}
		prepared.SourceProvider = githubProvider
		prepared.github = &githubSubscription{source: source, access: access, subject: subject}
		stored.Source = &storagepb.SubscriptionCreation_Github{Github: github}
	default:
		return PreparedSubscription{}, fmt.Errorf("unsupported subscription source %T", creation.Source)
	}
	encoded, err := proto.Marshal(stored)
	if err != nil {
		return PreparedSubscription{}, err
	}
	prepared.CreationProto = encoded
	return prepared, nil
}

func decodeSubscriptionCreation(data []byte, provider string) (Subscribe, error) {
	var stored storagepb.SubscriptionCreation
	if err := proto.Unmarshal(data, &stored); err != nil {
		return Subscribe{}, err
	}
	creation := Subscribe{LifetimeDays: stored.GetLifetimeDays()}
	var storedProvider string
	switch source := stored.GetSource().(type) {
	case *storagepb.SubscriptionCreation_Actions:
		if source.Actions == nil {
			return Subscribe{}, errors.New("actions source is required")
		}
		requestID, err := uuid.FromBytes(source.Actions.GetRequestId())
		if err != nil {
			return Subscribe{}, fmt.Errorf("actions request_id: %w", err)
		}
		storedProvider = actionsProvider
		creation.Source = WrapActionsSource(model.ActionsSource{RequestID: requestID, AfterSequence: source.Actions.GetAfterSequence()})
	case *storagepb.SubscriptionCreation_Github:
		github, err := githubstoragecodec.DecodeSubscriptionSource(source.Github)
		if err != nil {
			return Subscribe{}, err
		}
		storedProvider = githubProvider
		creation.Source = WrapGitHubSource(github)
	default:
		return Subscribe{}, errors.New("subscription source is required")
	}
	if err := creation.Validate(); err != nil {
		return Subscribe{}, err
	}
	if storedProvider != provider {
		return Subscribe{}, fmt.Errorf("typed subscription source provider %q does not match stored discriminator %q", storedProvider, provider)
	}
	return creation, nil
}

// DecodeStoredSubscriptionCreation checks the relational discriminator against the typed protobuf.
func DecodeStoredSubscriptionCreation(id uuid.UUID, typed []byte, provider string) (Subscribe, error) {
	creation, err := decodeSubscriptionCreation(typed, provider)
	if err != nil {
		return Subscribe{}, fmt.Errorf("subscription %s typed creation: %w", id, err)
	}
	return creation, nil
}
