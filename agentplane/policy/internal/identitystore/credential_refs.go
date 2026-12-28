package identitystore

import (
	"errors"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
)

var ErrCredentialReference = errors.New("EgressCredential reference could not be resolved")

// PinPolicySetCredentials resolves new references under the transaction that protects the
// policy catalog. An update that omits a previously stored pin cannot rebind it.
func (p *PolicyTx) PinPolicySetCredentials(spec, previous *resourcepb.PolicySetSpec) error {
	prior := make(map[string]map[string]struct{})
	for _, rule := range previous.GetGrants() {
		if ref := grants.Credential(rule); ref != nil {
			if prior[ref.GetName()] == nil {
				prior[ref.GetName()] = make(map[string]struct{})
			}
			prior[ref.GetName()][ref.GetUid()] = struct{}{}
		}
	}
	resolved := make(map[string]string)
	for _, rule := range spec.GetGrants() {
		ref := grants.Credential(rule)
		if ref == nil {
			continue
		}
		pins := prior[ref.Name]
		if ref.Uid == "" {
			if _, missing := pins[""]; missing || len(pins) > 1 {
				return fmt.Errorf("%w: supply an explicit UID for %q", ErrCredentialReference, ref.Name)
			}
			for uid := range pins {
				ref.Uid = uid
			}
		}
		if _, retained := pins[ref.Uid]; retained || ref.Uid == resolution.UnresolvedCredentialUID {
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
		if ref.Uid != "" && ref.Uid != live {
			return fmt.Errorf("%w: UID %s for %q is no longer current", ErrCredentialReference, ref.Uid, ref.Name)
		}
		ref.Uid = live
	}
	return nil
}
