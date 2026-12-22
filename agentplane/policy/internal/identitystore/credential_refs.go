package identitystore

import (
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
)

var ErrCredentialReference = errors.New("EgressCredential reference could not be resolved")

// PinPolicySetCredentials resolves new references under the transaction that protects the
// policy catalog. An update that omits a previously stored pin cannot rebind it.
func (p *PolicyTx) PinPolicySetCredentials(spec, previous *policyapi.PolicySetSpec) error {
	prior := make(map[string]map[string]struct{})
	if previous != nil {
		for _, rule := range previous.Rules {
			if ref := rule.CredentialRef; ref != nil {
				if prior[ref.Name] == nil {
					prior[ref.Name] = make(map[string]struct{})
				}
				prior[ref.Name][ref.UID] = struct{}{}
			}
		}
	}
	resolved := make(map[string]string)
	for _, rule := range spec.Rules {
		ref := rule.CredentialRef
		if ref == nil {
			continue
		}
		pins := prior[ref.Name]
		if ref.UID == "" {
			if _, missing := pins[""]; missing || len(pins) > 1 {
				return fmt.Errorf("%w: supply an explicit UID for %q", ErrCredentialReference, ref.Name)
			}
			for uid := range pins {
				ref.UID = uid
			}
		}
		if _, retained := pins[ref.UID]; retained || ref.UID == resolution.UnresolvedCredentialUID {
			continue
		}

		live, ok := resolved[ref.Name]
		if !ok {
			record, err := p.Policy(Credential, ref.Name)
			switch {
			case err == nil:
				live = record.UID.String()
			case errors.Is(err, ErrPolicyNotFound):
				live = resolution.UnresolvedCredentialUID
			default:
				return err
			}
			resolved[ref.Name] = live
		}
		if ref.UID != "" && ref.UID != live {
			return fmt.Errorf("%w: UID %s for %q is no longer current", ErrCredentialReference, ref.UID, ref.Name)
		}
		ref.UID = live
	}
	return nil
}
