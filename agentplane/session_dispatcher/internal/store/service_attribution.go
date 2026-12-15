package store

import (
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// ServiceCaller is an exact, method-admitted component. It carries no Kubernetes account.
type ServiceCaller struct{ SPIFFEID string }

func (ServiceCaller) isCaller() {}

// IdentityServiceDelegation proves an effective Identity through a service certificate and Action envelope.
type IdentityServiceDelegation struct {
	ActorSPIFFEID string
	Action        ActionCorrelation
}

func (IdentityServiceDelegation) isIdentityProof() {}

// ServiceAttribution retains certificate actor proof independently of the effective Identity.
// An absent Identity denotes the component's own direct authority.
type ServiceAttribution struct {
	ActorSPIFFEID string
	Identity      *identitypb.Identity
	Action        *ActionCorrelation
}

func (*ServiceAttribution) isAttribution() {}

func validateServiceAttribution(a *ServiceAttribution) error {
	if err := auth.ValidateServiceCallers([]string{a.ActorSPIFFEID}); err != nil {
		return err
	}
	if (a.Identity == nil) != (a.Action == nil) {
		return errors.New("service delegation requires an Identity and Action together")
	}
	if a.Identity != nil && (a.Identity.GetName() == "" || a.Identity.GetUid() == "" || a.Action.RequestID == "" || a.Action.ExecutionID == "") {
		return errors.New("service delegation attribution is incomplete")
	}
	return nil
}

// attributionValues follows the workload, then service column order in both INSERTs.
func attributionValues(recorded Attribution) []any {
	values := identityAttributionValues(recorded)
	a, ok := recorded.(*ServiceAttribution)
	if !ok {
		return append(values, nil, nil, nil, nil, nil)
	}
	if a.Identity == nil {
		return append(values, a.ActorSPIFFEID, nil, nil, nil, nil)
	}
	return append(values, a.ActorSPIFFEID, a.Identity.Name, a.Identity.Uid, a.Action.RequestID, a.Action.ExecutionID)
}

type serviceProof struct {
	actor, name, uid, requestID, executionID sql.NullString
}

func (p serviceProof) attribution(existing Attribution) (Attribution, error) {
	if !p.actor.Valid {
		return existing, nil
	}
	if existing != nil {
		return nil, errors.New("service actor and workload attribution cannot coexist")
	}
	a := &ServiceAttribution{ActorSPIFFEID: p.actor.String}
	if p.name.Valid {
		a.Identity = &identitypb.Identity{Name: p.name.String, Uid: p.uid.String}
		a.Action = &ActionCorrelation{RequestID: p.requestID.String, ExecutionID: p.executionID.String}
	}
	if err := validateServiceAttribution(a); err != nil {
		return nil, err
	}
	return a, nil
}
