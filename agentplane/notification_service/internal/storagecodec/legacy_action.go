package storagecodec

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionevent"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

type actionActorIdentity struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

type actionActorAccount struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func (a *actionActorAccount) UnmarshalJSON(data []byte) error {
	var wire struct {
		Namespace *string `json:"namespace"`
		Name      *string `json:"name"`
	}
	if err := Decode(data, &wire); err != nil {
		return err
	}
	if err := errors.Join(Required("namespace", wire.Namespace != nil), Required("name", wire.Name != nil)); err != nil {
		return err
	}
	*a = actionActorAccount{Namespace: *wire.Namespace, Name: *wire.Name}
	if a.Namespace == "" || a.Name == "" {
		return errors.New("a ServiceAccount needs a namespace and a name")
	}
	return nil
}

func ServiceAccountProto(a model.ServiceAccount) *identitypb.ServiceAccount {
	return &identitypb.ServiceAccount{Namespace: a.Namespace, Name: a.Name}
}

func ValidateActionActor(p *action_servicepb.Principal) error {
	return actionevent.ValidateActionActor(p)
}
