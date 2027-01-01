package sourceadapter

import (
	"errors"
	"fmt"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	githubstoragecodec "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const GitHubProvider = "github"

// PrepareSubscription validates and encodes the creation before taking any locks.
func PrepareSubscription(creation Subscribe, access githubstate.AccessKey) (PreparedSubscription, error) {
	if err := creation.Validate(); err != nil {
		return PreparedSubscription{}, err
	}
	if access.AppID <= 0 || access.InstallationID <= 0 || access.RepositoryID <= 0 {
		return PreparedSubscription{}, model.Invalid("GitHub access names an App, installation and repository above 0")
	}
	subject, err := githubstate.NewSubjectKey(access.RepositoryID, creation.Source.Subject)
	if err != nil {
		return PreparedSubscription{}, err
	}
	github, err := githubstoragecodec.EncodeSubscriptionSource(creation.Source)
	if err != nil {
		return PreparedSubscription{}, err
	}
	encoded, err := proto.Marshal(&storagepb.SubscriptionCreation{
		LifetimeDays: creation.LifetimeDays, Github: github,
	})
	if err != nil {
		return PreparedSubscription{}, err
	}
	return PreparedSubscription{CreationProto: encoded, source: creation.Source, access: access, subject: subject}, nil
}

func decodeSubscriptionCreation(data []byte, provider string) (Subscribe, error) {
	if provider != GitHubProvider {
		return Subscribe{}, fmt.Errorf("unexpected stored subscription provider %q", provider)
	}
	var stored storagepb.SubscriptionCreation
	if err := proto.Unmarshal(data, &stored); err != nil {
		return Subscribe{}, err
	}
	if stored.GetGithub() == nil {
		return Subscribe{}, errors.New("GitHub subscription source is required")
	}
	github, err := githubstoragecodec.DecodeSubscriptionSource(stored.GetGithub())
	if err != nil {
		return Subscribe{}, err
	}
	creation := Subscribe{LifetimeDays: stored.GetLifetimeDays(), Source: github}
	if err := creation.Validate(); err != nil {
		return Subscribe{}, err
	}
	return creation, nil
}

// DecodeStoredSubscriptionCreation checks the relational discriminator and typed protobuf.
func DecodeStoredSubscriptionCreation(id uuid.UUID, typed []byte, provider string) (Subscribe, error) {
	creation, err := decodeSubscriptionCreation(typed, provider)
	if err != nil {
		return Subscribe{}, fmt.Errorf("subscription %s typed creation: %w", id, err)
	}
	return creation, nil
}
