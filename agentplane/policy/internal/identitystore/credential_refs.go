package identitystore

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
)

var ErrCredentialReference = errors.New("EgressCredential reference could not be resolved")

// CheckPolicySetCredentials checks new UIDs under the transaction protecting the
// catalog. A retained pin can remain stale; a same-name replacement never satisfies it.
func (p *PolicyTx) CheckPolicySetCredentials(spec, previous *resourcepb.PolicySetSpec) error {
	type pin struct{ uid, name string }
	checked := make(map[pin]bool)
	for _, rule := range previous.GetGrants() {
		if ref := grants.Credential(rule); ref != nil {
			checked[pin{ref.Uid, ref.Name}] = true
		}
	}
	for _, rule := range spec.GetGrants() {
		ref := grants.Credential(rule)
		if ref == nil {
			continue
		}
		uid, err := canonicaluuid.ParseCanonical(ref.Uid)
		if err != nil {
			return fmt.Errorf("%w: invalid UID", ErrCredentialReference)
		}
		key := pin{ref.Uid, ref.Name}
		if checked[key] {
			continue
		}
		record, err := p.PolicyByUID(Credential, uid)
		if err != nil && !errors.Is(err, ErrPolicyNotFound) {
			return err
		}
		// Older providers still send a name alongside the UID.
		if err != nil || ref.Name != "" && ref.Name != record.Name {
			return fmt.Errorf("%w: UID %s is not current", ErrCredentialReference, ref.Uid)
		}
		checked[key] = true
	}
	return nil
}
