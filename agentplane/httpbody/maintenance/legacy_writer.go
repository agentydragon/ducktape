package maintenance

import (
	"errors"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ParseLegacySamplerWriter pins a historical ServiceAccount incarnation. An
// explicitly empty value must fail before it can select the ordinary scan.
func ParseLegacySamplerWriter(value string) (*identitypb.ServiceAccountIdentity, error) {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || len(validation.IsDNS1123Label(parts[0])) != 0 ||
		len(validation.IsDNS1123Subdomain(parts[1])) != 0 || !canonicaluuid.Valid(parts[2]) {
		return nil, errors.New("expected legacy ServiceAccount namespace/name/uid with a canonical nonzero UUID")
	}
	return &identitypb.ServiceAccountIdentity{
		Account: &identitypb.ServiceAccount{Namespace: parts[0], Name: parts[1]}, Uid: parts[2],
	}, nil
}
