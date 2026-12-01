// Package informer follows PolicyService rules and Kubernetes credentials, and reports the
// EgressReady condition the proxy keeps on each PolicyBinding through PolicyService.
package informer

import (
	"context"
	"errors"
	"log/slog"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	egressclient "github.com/agentydragon/ducktape/agentplane/egress/client/clientset/versioned"
	egressinformers "github.com/agentydragon/ducktape/agentplane/egress/client/informers/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	corev1 "k8s.io/api/core/v1"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// EgressReady is the condition this proxy keeps on each PolicyBinding.
var EgressReady = reader.Condition{Type: "EgressReady", Rules: "egress rules", Reason: "Enforced"}

// Config says what to watch.
type Config struct {
	Index         *policy.Index
	PolicyService policypb.PolicyServiceClient
	// RulesNamespace holds the PolicySets, PolicyBindings and EgressCredentials this proxy enforces.
	RulesNamespace string
	// CredentialsNamespace holds the Secrets those credentials read.
	CredentialsNamespace string
	// Identities is where the rules learn which Identity incarnations are live.
	Identities *identitycache.Cache
}

// Informer fills the Index from PolicyService and the API server, and reports EgressReady.
type Informer struct {
	index   *policy.Index
	watches *reader.Watches
}

// New returns an Informer that is idle until Run. The API server is reached only from Run.
func New(base *rest.Config, config Config) (*Informer, error) {
	watches := reader.NewWatches(config.Index.Health)
	kube := config.Index.Health.Config(base, watchhealth.KindByPath)
	credentials, err := egressclient.NewForConfig(kube)
	if err != nil {
		return nil, err
	}
	core, err := kubernetes.NewForConfig(kube)
	if err != nil {
		return nil, err
	}
	i := &Informer{index: config.Index, watches: watches}
	policyWatches, err := reader.WatchPolicy(watches, config.PolicyService, config.RulesNamespace, config.Identities)
	if err != nil {
		return nil, err
	}
	reader.WatchRules(policyWatches, config.Index.Rules, EgressReady)
	if err := errors.Join(
		reader.Watch(watches, policy.Credentials, egressinformers.NewTypedFilteredEgressCredentialInformer(credentials, config.RulesNamespace, 0, nil, nil), i.putCredential, i.index.DeleteCredential),
		reader.Watch(watches, policy.Secrets, coreinformers.NewTypedFilteredSecretInformer(core, config.CredentialsNamespace, 0, nil, nil), i.putSecret, i.index.DeleteSecret),
	); err != nil {
		return nil, err
	}
	return i, nil
}

// putCredential removes a credential this proxy cannot read, rather than keep the last one it could:
// a credential read wrongly is a placeholder forwarded raw or a secret sent where it should not go.
func (i *Informer) putCredential(credential *egressapi.EgressCredential) {
	parsed, err := resources.CredentialFromAPI(credential)
	if err != nil {
		slog.Warn("EgressCredential refused", "credential", credential.Name, "error", err)
		i.index.DeleteCredential(credential.Name)
		return
	}
	i.index.PutCredential(parsed)
}

func (i *Informer) putSecret(secret *corev1.Secret) {
	i.index.PutSecret(resources.SecretFromV1(secret))
}

// Run lists and watches until ctx is done; see reader.Watches.Run.
func (i *Informer) Run(ctx context.Context) { i.watches.Run(ctx) }
