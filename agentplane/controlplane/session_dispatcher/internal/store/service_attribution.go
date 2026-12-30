package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
)

// ServiceCaller is an exact, method-admitted component. It carries no Kubernetes account.
type ServiceCaller struct{ SPIFFEID string }

func (ServiceCaller) isCaller() {}

// IdentityHostDelegation preserves the tool host without fabricating an Action receipt.
type IdentityHostDelegation struct{ ActorSPIFFEID string }

func (IdentityHostDelegation) isIdentityProof() {}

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
	if a.Action == nil && a.Identity != nil && a.Identity.GetUid() != "" && (a.ActorSPIFFEID == peertls.MCPEdgeURI || a.ActorSPIFFEID == peertls.CentralSamplerURI) {
		return nil
	}
	if (a.Identity == nil) != (a.Action == nil) {
		return errors.New("service delegation requires an Identity and Action together")
	}
	if a.Identity != nil && (a.Identity.GetUid() == "" || a.Action.RequestID == "" || a.Action.ExecutionID == "") {
		return errors.New("service delegation attribution is incomplete")
	}
	return nil
}

// recordedAttribution is the attribution columns a Session or Dispatch row records.
type recordedAttribution struct {
	identityUID, podName, podUID sql.NullString
	service                      serviceProof
}

func attributionColumns(recorded Attribution) (recordedAttribution, error) {
	var columns recordedAttribution
	switch a := recorded.(type) {
	case *IdentityAttribution:
		columns.identityUID = sql.NullString{String: a.Identity.GetUid(), Valid: true}
		if a.Pod != nil {
			columns.podName = sql.NullString{String: a.Pod.Name, Valid: true}
			columns.podUID = sql.NullString{String: a.Pod.UID, Valid: true}
		}
	case *ServiceAttribution:
		columns.service.actor = &a.ActorSPIFFEID
		if a.Identity != nil {
			var err error
			if columns.service.uid, err = parseUUID(a.Identity.Uid); err != nil {
				return columns, err
			}
			if a.Action == nil {
				return columns, nil
			}
			if columns.service.requestID, err = parseUUID(a.Action.RequestID); err != nil {
				return columns, err
			}
			if columns.service.executionID, err = parseUUID(a.Action.ExecutionID); err != nil {
				return columns, err
			}
		}
	}
	return columns, nil
}

func parseUUID(s string) (*uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("parse UUID %q: %w", s, err)
	}
	return &id, nil
}

// serviceProof is the service actor columns of a row, nil when NULL.
type serviceProof struct {
	actor                       *string
	uid, requestID, executionID *uuid.UUID
}

func (p serviceProof) attribution(existing Attribution) (Attribution, error) {
	if p.actor == nil {
		return existing, nil
	}
	if existing != nil {
		return nil, errors.New("service actor and workload attribution cannot coexist")
	}
	a := &ServiceAttribution{ActorSPIFFEID: *p.actor}
	if p.uid != nil {
		a.Identity = &identitypb.Identity{Uid: uuidText(p.uid)}
		if p.requestID != nil || p.executionID != nil {
			a.Action = &ActionCorrelation{RequestID: uuidText(p.requestID), ExecutionID: uuidText(p.executionID)}
		}
	}
	if err := validateServiceAttribution(a); err != nil {
		return nil, err
	}
	return a, nil
}
