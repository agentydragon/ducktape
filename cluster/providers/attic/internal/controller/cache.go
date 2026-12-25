package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agentydragon/ducktape/cluster/providers/attic/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/attic/internal/attic"
)

// ImmutableDriftError reports a setting that differs between the desired and
// the remote cache and that the provider never rewrites.
type ImmutableDriftError struct {
	Field  string
	Want   string
	Remote string
}

func (e *ImmutableDriftError) Error() string {
	return fmt.Sprintf("immutable Attic cache setting %s differs: want %q, remote has %q", e.Field, e.Want, e.Remote)
}

// ErrRemoteDeleteDisabled is returned by Delete when the provider is deployed
// without permission to destroy remote caches.
var ErrRemoteDeleteDisabled = errors.New("destroying Attic caches is disabled by the provider deployment")

type connector struct {
	kube        client.Client
	usage       *resource.ProviderConfigUsageTracker
	allowDelete bool
}

func (c *connector) Connect(ctx context.Context, cr *v1alpha1.Cache) (managed.TypedExternalClient[*v1alpha1.Cache], error) {
	if err := c.usage.Track(ctx, cr); err != nil {
		return nil, fmt.Errorf("track provider config usage: %w", err)
	}
	serverURL, signingKey, err := providerSettings(ctx, c.kube, cr.Namespace, cr.Spec.ProviderConfigReference)
	if err != nil {
		return nil, err
	}
	api, err := attic.NewClient(serverURL, signingKey)
	if err != nil {
		return nil, err
	}
	return &external{kube: c.kube, api: api, allowDelete: c.allowDelete}, nil
}

// Crossplane grants provider pods broad Secret RBAC. Do not let a managed
// resource use that privilege to read a Secret from another namespace.
func validateProviderCredentials(namespace string, credentials v1alpha1.ProviderCredentials) error {
	if credentials.Source != xpv2.CredentialsSourceSecret || credentials.SecretRef == nil || credentials.SecretRef.Namespace != namespace {
		return errors.New("provider credentials must be a Secret in the managed resource namespace")
	}
	return nil
}

func providerSettings(ctx context.Context, kube client.Client, namespace string, ref *xpv2.ProviderConfigReference) (string, []byte, error) {
	if ref == nil {
		return "", nil, errors.New("provider config reference is required")
	}
	var spec v1alpha1.ProviderConfigSpec
	switch ref.Kind {
	case v1alpha1.ProviderConfigKind:
		pc := &v1alpha1.ProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, pc); err != nil {
			return "", nil, fmt.Errorf("get ProviderConfig: %w", err)
		}
		spec = pc.Spec
	case v1alpha1.ClusterProviderConfigKind:
		pc := &v1alpha1.ClusterProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Name: ref.Name}, pc); err != nil {
			return "", nil, fmt.Errorf("get ClusterProviderConfig: %w", err)
		}
		spec = pc.Spec
	default:
		return "", nil, fmt.Errorf("unsupported provider config kind %q", ref.Kind)
	}
	if err := validateProviderCredentials(namespace, spec.Credentials); err != nil {
		return "", nil, err
	}
	signingKey, err := resource.CommonCredentialExtractor(ctx, spec.Credentials.Source, kube, spec.Credentials.CommonCredentialSelectors)
	if err != nil {
		return "", nil, fmt.Errorf("read provider credentials: %w", err)
	}
	if len(signingKey) == 0 {
		return "", nil, errors.New("provider credentials key is missing or empty")
	}
	return spec.ServerURL, signingKey, nil
}

type atticAPI interface {
	Get(context.Context, string) (*attic.CacheConfig, error)
	Create(context.Context, string, attic.CreateRequest) error
	Configure(context.Context, string, attic.Patch) error
	Delete(context.Context, string) error
}

type external struct {
	kube        client.Client
	api         atticAPI
	allowDelete bool
}

// diff returns the in-place changes that make remote match the desired
// parameters, or an *ImmutableDriftError when remote differs in a setting the
// provider does not change.
func diff(want v1alpha1.CacheParameters, remote *attic.CacheConfig) (attic.Patch, error) {
	if remote.StoreDir != want.StoreDir {
		return attic.Patch{}, &ImmutableDriftError{Field: "storeDir", Want: want.StoreDir, Remote: remote.StoreDir}
	}
	var patch attic.Patch
	if remote.IsPublic != want.IsPublic {
		patch.IsPublic = &want.IsPublic
	}
	if remote.Priority != want.Priority {
		patch.Priority = &want.Priority
	}
	if !sameSet(remote.UpstreamCacheKeyNames, want.UpstreamCacheKeyNames) {
		patch.UpstreamCacheKeyNames = &want.UpstreamCacheKeyNames
	}
	return patch, nil
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

func patchIsEmpty(p attic.Patch) bool {
	return p.IsPublic == nil && p.Priority == nil && p.UpstreamCacheKeyNames == nil
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.Cache) (managed.ExternalObservation, error) {
	name := meta.GetExternalName(cr)
	if name == "" {
		return managed.ExternalObservation{}, errors.New("crossplane.io/external-name is required")
	}
	remote, err := e.api.Get(ctx, name)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	if remote == nil {
		cr.Status.AtProvider = v1alpha1.CacheObservation{}
		return managed.ExternalObservation{ResourceExists: false}, nil
	}
	cr.Status.AtProvider = v1alpha1.CacheObservation{
		PublicKey:           remote.PublicKey,
		SubstituterEndpoint: remote.SubstituterEndpoint,
		APIEndpoint:         remote.APIEndpoint,
	}
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	patch, err := diff(cr.Spec.ForProvider, remote)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	upToDate := patchIsEmpty(patch)
	if upToDate {
		cr.Status.SetConditions(xpv2.Available())
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

func (e *external) Create(ctx context.Context, cr *v1alpha1.Cache) (managed.ExternalCreation, error) {
	request := attic.CreateRequest{
		IsPublic:              cr.Spec.ForProvider.IsPublic,
		StoreDir:              cr.Spec.ForProvider.StoreDir,
		Priority:              cr.Spec.ForProvider.Priority,
		UpstreamCacheKeyNames: cr.Spec.ForProvider.UpstreamCacheKeyNames,
	}
	if ref := cr.Spec.ForProvider.KeypairSecretRef; ref != nil {
		secret := &corev1.Secret{}
		if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: ref.Name}, secret); err != nil {
			return managed.ExternalCreation{}, fmt.Errorf("read keypair Secret: %w", err)
		}
		keypair := strings.TrimSpace(string(secret.Data[ref.Key]))
		if keypair == "" {
			return managed.ExternalCreation{}, errors.New("keypair Secret key is missing or empty")
		}
		request.Keypair = &keypair
	}
	// The next observation reads back the public key and the endpoints.
	return managed.ExternalCreation{}, e.api.Create(ctx, meta.GetExternalName(cr), request)
}

func (e *external) Update(ctx context.Context, cr *v1alpha1.Cache) (managed.ExternalUpdate, error) {
	name := meta.GetExternalName(cr)
	remote, err := e.api.Get(ctx, name)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	if remote == nil {
		return managed.ExternalUpdate{}, errors.New("Attic cache is no longer present")
	}
	patch, err := diff(cr.Spec.ForProvider, remote)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	if patchIsEmpty(patch) {
		return managed.ExternalUpdate{}, nil
	}
	return managed.ExternalUpdate{}, e.api.Configure(ctx, name, patch)
}

func (e *external) Delete(ctx context.Context, cr *v1alpha1.Cache) (managed.ExternalDelete, error) {
	if !e.allowDelete {
		return managed.ExternalDelete{}, ErrRemoteDeleteDisabled
	}
	return managed.ExternalDelete{}, e.api.Delete(ctx, meta.GetExternalName(cr))
}

func (e *external) Disconnect(context.Context) error { return nil }

// SetupCache registers the Cache controller. allowDelete is the deployment's
// decision whether a Cache whose management policies include Delete may destroy
// the remote cache and its stored objects.
func SetupCache(mgr ctrl.Manager, o controller.Options, allowDelete bool) error {
	r := managed.NewReconciler(
		mgr, resource.ManagedKind(v1alpha1.CacheGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Cache](&connector{
			kube:        mgr.GetClient(),
			usage:       resource.NewProviderConfigUsageTracker(mgr.GetClient(), &v1alpha1.ProviderConfigUsage{}),
			allowDelete: allowDelete,
		}),
		managed.WithPollInterval(o.PollInterval),
		managed.WithManagementPolicies(),
	)
	return ctrl.NewControllerManagedBy(mgr).Named("attic-cache").WithOptions(o.ForControllerRuntime()).For(&v1alpha1.Cache{}).Complete(r)
}
