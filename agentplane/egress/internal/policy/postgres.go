package policy

import (
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

// PostgresRequest identifies the PostgreSQL connection before authentication.
type PostgresRequest struct {
	Host, Database, Username string
}

// PostgresAdmission is the unique granted credential and the endpoint it is allowed to reach.
// The password is sensitive and must never be logged or returned to the caller.
type PostgresAdmission struct {
	Binding         string
	Policy          string
	Credential      string
	CredentialUID   string
	Placeholder     string
	Password        string `json:"-"`
	Rule            int
	Port            int
	ClusterInternal bool
}

func (PostgresAdmission) String() string   { return "PostgresAdmission{redacted}" }
func (PostgresAdmission) GoString() string { return "PostgresAdmission{redacted}" }

// EvaluatePostgres requires a unique credential for the requested endpoint, role and database.
// A placeholder selects a credential only after this lookup: SCRAM does not reveal the password.
func (i *Index) EvaluatePostgres(caller reader.Identity, request PostgresRequest, known bool) (PostgresAdmission, decision.Reason) {
	var grants []reader.Grant[resources.Rule]
	if known {
		grants = i.Rules.KnownGrants(caller)
	} else {
		grants = i.Rules.Grants(caller)
	}
	if len(grants) == 0 {
		return PostgresAdmission{}, decision.NoBinding
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	var chosen PostgresAdmission
	matched := false
	for _, grant := range grants {
		for _, set := range grant.Sets {
			for _, numbered := range set.Rules {
				rule := numbered.Rule
				pg := rule.Postgres
				if pg == nil || !strings.EqualFold(pg.Host, request.Host) ||
					pg.Username != request.Username || !slices.Contains(pg.Databases, request.Database) || rule.CredentialRef == nil {
					continue
				}
				credential, ok := i.credentialFor(rule.CredentialRef)
				if !ok {
					return PostgresAdmission{}, decision.CredentialUnavailable
				}
				if _, ok := credential.Source.(resources.SecretKey); !ok {
					return PostgresAdmission{}, decision.CredentialUnavailable
				}
				if !slices.ContainsFunc(credential.Targets, func(target resources.Target) bool {
					_, ok := target.(resources.PostgresPassword)
					return ok
				}) {
					return PostgresAdmission{}, decision.CredentialUnavailable
				}
				password, ok := i.credentialValue(credential, Request{})
				if !ok {
					return PostgresAdmission{}, decision.CredentialUnavailable
				}
				if matched {
					if chosen.Credential != credential.Name || chosen.ClusterInternal != pg.ClusterInternal || chosen.Port != int(pg.Port) {
						return PostgresAdmission{}, decision.PlaceholderUnresolved
					}
					continue
				}
				chosen = PostgresAdmission{
					Binding: grant.Binding, Policy: set.Name, Rule: numbered.Number,
					Credential: credential.Name, CredentialUID: credential.UID, Placeholder: credential.Placeholder(), Password: password,
					Port: int(pg.Port), ClusterInternal: pg.ClusterInternal,
				}
				matched = true
			}
		}
	}
	if !matched {
		return PostgresAdmission{}, decision.NoRule
	}
	return chosen, ""
}
