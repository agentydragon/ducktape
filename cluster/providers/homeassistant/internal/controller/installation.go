package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
)

type connector[M resource.ModernManaged] struct {
	wrap  func(*external) managed.TypedExternalClient[M]
	kube  client.Client
	usage *resource.ProviderConfigUsageTracker
}

func (c *connector[M]) Connect(ctx context.Context, cr M) (managed.TypedExternalClient[M], error) {
	// All three resources orphan on removal. Let Crossplane release the finalizer
	// even when HA, its provider config or its credentials are gone.
	if !cr.GetDeletionTimestamp().IsZero() {
		return c.wrap(&external{}), nil
	}
	if err := c.usage.Track(ctx, cr); err != nil {
		return nil, fmt.Errorf("track provider config usage: %w", err)
	}
	settings, password, err := providerSettings(ctx, c.kube, cr.GetNamespace(), cr.GetProviderConfigReference())
	if err != nil {
		return nil, err
	}
	return c.wrap(&external{kube: c.kube, username: settings.OwnerUsername, credentialSecret: settings.Credentials.SecretRef.Name, owner: session{base: settings.ServerURL, clientID: settings.ClientID}, password: string(password)}), nil
}

// Crossplane grants provider pods broad Secret RBAC. Do not let a managed
// resource use that privilege to read a Secret from another namespace.
func validateProviderCredentials(namespace string, credentials v1alpha1.ProviderCredentials) error {
	if credentials.Source != xpv2.CredentialsSourceSecret || credentials.SecretRef == nil || credentials.SecretRef.Namespace != namespace {
		return errors.New("provider credentials must be a Secret in the managed resource namespace")
	}
	return nil
}

func providerSettings(ctx context.Context, kube client.Client, namespace string, ref *xpv2.ProviderConfigReference) (*v1alpha1.ProviderConfigSpec, []byte, error) {
	if ref == nil {
		return nil, nil, errors.New("provider config reference is required")
	}
	var spec v1alpha1.ProviderConfigSpec
	switch ref.Kind {
	case v1alpha1.ProviderConfigKind:
		pc := &v1alpha1.ProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, pc); err != nil {
			return nil, nil, fmt.Errorf("get ProviderConfig: %w", err)
		}
		spec = pc.Spec
	case v1alpha1.ClusterProviderConfigKind:
		pc := &v1alpha1.ClusterProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Name: ref.Name}, pc); err != nil {
			return nil, nil, fmt.Errorf("get ClusterProviderConfig: %w", err)
		}
		spec = pc.Spec
	default:
		return nil, nil, fmt.Errorf("unsupported provider config kind %q", ref.Kind)
	}
	if err := validateProviderCredentials(namespace, spec.Credentials); err != nil {
		return nil, nil, err
	}
	password, err := resource.CommonCredentialExtractor(ctx, spec.Credentials.Source, kube, spec.Credentials.CommonCredentialSelectors)
	if err != nil {
		return nil, nil, fmt.Errorf("read provider credentials: %w", err)
	}
	if len(password) == 0 {
		return nil, nil, errors.New("provider credentials key is missing or empty")
	}
	return &spec, password, nil
}

func SetupResources(mgr ctrl.Manager, o controller.Options) error {
	if err := setupResource(mgr, o, &v1alpha1.Installation{}, v1alpha1.InstallationGroupVersionKind, func(e *external) managed.TypedExternalClient[*v1alpha1.Installation] { return e }); err != nil {
		return err
	}
	if err := setupResource(mgr, o, &v1alpha1.User{}, v1alpha1.UserGroupVersionKind, func(e *external) managed.TypedExternalClient[*v1alpha1.User] { return &userClient{e} }); err != nil {
		return err
	}
	return setupResource(mgr, o, &v1alpha1.LongLivedAccessToken{}, v1alpha1.LongLivedAccessTokenGroupVersionKind, func(e *external) managed.TypedExternalClient[*v1alpha1.LongLivedAccessToken] { return &tokenClient{e} })
}

func setupResource[M resource.ModernManaged](mgr ctrl.Manager, o controller.Options, cr M, kind schema.GroupVersionKind, wrap func(*external) managed.TypedExternalClient[M]) error {
	r := managed.NewReconciler(
		mgr, resource.ManagedKind(kind),
		managed.WithTypedExternalConnector[M](&connector[M]{wrap: wrap, kube: mgr.GetClient(), usage: resource.NewProviderConfigUsageTracker(mgr.GetClient(), &v1alpha1.ProviderConfigUsage{})}),
		managed.WithPollInterval(o.PollInterval),
		// HA creates synchronously. A deletion immediately after creation must
		// release the finalizer instead of waiting for eventual consistency.
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
	return ctrl.NewControllerManagedBy(mgr).Named("homeassistant-" + strings.ToLower(kind.Kind)).WithOptions(o.ForControllerRuntime()).For(cr).Complete(r)
}

type external struct {
	kube                                 client.Client
	owner                                session
	username, password, credentialSecret string
	apply                                func(context.Context) error
}

func (e *external) Disconnect(ctx context.Context) error { return e.owner.logout(ctx) }

// Unmanaging an installation must never remove HA data, users or token Secrets.
func (e *external) Delete(context.Context, *v1alpha1.Installation) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.Installation) (managed.ExternalObservation, error) {
	exists := managed.ExternalObservation{ResourceExists: true}
	if !cr.DeletionTimestamp.IsZero() {
		return managed.ExternalObservation{}, nil
	}
	cr.Status.SetConditions(xpv2.Unavailable())
	p := cr.Spec.ForProvider
	obs := &cr.Status.AtProvider
	obs.Drift = nil
	e.apply = nil
	steps, err := e.owner.pending(ctx)
	if err != nil {
		return exists, err
	}
	obs.PendingSteps = steps
	if slices.Contains(steps, "user") {
		if p.OwnerDisplayName == "" {
			return exists, errors.New("owner bootstrap requires ownerDisplayName")
		}
		if obs.OwnerID != "" {
			return exists, errors.New("previously observed owner missing; refusing to bootstrap a replacement")
		}
		return managed.ExternalObservation{ResourceExists: false}, nil
	}
	if err = e.owner.login(ctx, e.username, e.password); err != nil {
		return exists, fmt.Errorf("owner login: %w", err)
	}
	if err = e.verify(ctx, obs); err != nil {
		return exists, err
	}
	if len(steps) > 0 {
		e.apply = func(ctx context.Context) error { return e.complete(ctx, steps) }
		return exists, nil
	}

	// Plan from HA on every observation. Never mutate HA or Secrets in Observe.
	// Finish HTTP changes before other writes since they can restart the server.
	if p.HTTP != nil {
		if err := e.planHTTP(ctx, p.HTTP, obs); err != nil {
			return exists, err
		}
	}
	if err := e.planCore(ctx, cr); err != nil {
		return exists, err
	}
	if e.apply == nil {
		exists.ResourceUpToDate = true
		cr.Status.SetConditions(xpv2.Available())
	}
	return exists, nil
}

func (e *external) verify(ctx context.Context, obs *v1alpha1.InstallationObservation) error {
	me, err := e.owner.current(ctx)
	if err != nil {
		return err
	}
	if !me.Owner || (obs.OwnerID != "" && me.ID != obs.OwnerID) {
		return errors.New("OwnerMismatch: authenticated user is not the expected Home Assistant owner; refusing changes")
	}
	obs.OwnerID = me.ID
	return nil
}

func (e *external) Create(ctx context.Context, cr *v1alpha1.Installation) (managed.ExternalCreation, error) {
	var created struct {
		Code string `json:"auth_code"`
	}
	p := cr.Spec.ForProvider
	_, err := e.owner.request(ctx, "/api/onboarding/users", object{"name": p.OwnerDisplayName, "username": e.username, "password": e.password, "client_id": e.owner.clientID, "language": "en"}, &created)
	if err == nil {
		err = e.owner.exchange(ctx, created.Code)
	}
	if err == nil {
		err = e.verify(ctx, &cr.Status.AtProvider)
	}
	if err == nil {
		err = e.complete(ctx, cr.Status.AtProvider.PendingSteps)
	}
	return managed.ExternalCreation{}, err
}

func (e *external) complete(ctx context.Context, steps []string) error {
	for _, step := range []string{"core_config", "integration", "analytics"} {
		if !slices.Contains(steps, step) {
			continue
		}
		args := object{}
		if step == "integration" {
			args = object{"client_id": e.owner.clientID, "redirect_uri": e.owner.clientID}
		}
		if _, err := e.owner.request(ctx, "/api/onboarding/"+step, args, nil); err != nil {
			return err
		}
	}
	return nil
}

func (e *external) Update(ctx context.Context, _ *v1alpha1.Installation) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.applyPlan(ctx)
}

func (e *external) applyPlan(ctx context.Context) error {
	if e.apply == nil {
		return errors.New("no observed change to apply")
	}
	return e.apply(ctx)
}

func (e *external) plan(obs *v1alpha1.InstallationObservation, field string, apply func(context.Context) error) {
	obs.Drift = append(obs.Drift, field)
	if e.apply == nil {
		e.apply = apply
	}
}

func matches(remote, wanted object) bool {
	for k, v := range wanted {
		if !reflect.DeepEqual(remote[k], v) {
			return false
		}
	}
	return true
}

// Exclude HA's runtime metadata from comparisons and writes.
func httpSettings(document object) object {
	config := maps.Clone(document)
	for _, key := range []string{"created_at", "error", "error_message"} {
		delete(config, key)
	}
	return config
}

func (e *external) planHTTP(ctx context.Context, h *v1alpha1.HTTPSettings, obs *v1alpha1.InstallationObservation) error {
	// Normalize typed lists and integers to the representation decoded from JSON.
	data, err := json.Marshal(object{
		"server_host": h.ServerHost, "server_port": h.ServerPort, "trusted_proxies": h.TrustedProxies,
		"cors_allowed_origins": h.CorsAllowedOrigins, "use_x_forwarded_for": h.UseXForwardedFor,
		"ip_ban_enabled": h.IPBanEnabled, "login_attempts_threshold": h.LoginAttemptsThreshold,
		"use_x_frame_options": h.UseXFrameOptions,
	})
	if err != nil {
		return err
	}
	var wanted object
	if err = json.Unmarshal(data, &wanted); err != nil {
		return err
	}
	for k, v := range wanted {
		if v == nil {
			delete(wanted, k)
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	var current struct {
		Stable, Pending object
		Active          string `json:"active_config_type"`
	}
	if err := e.owner.command(ctx, haws.GetHTTPConfig{}, &current); err != nil {
		return err
	}
	if current.Stable == nil {
		return errors.New("missing stable HTTP config")
	}
	// HA promotes the entire document. Only promote a change from the stable
	// settings to exactly the configuration we would have submitted.
	config := httpSettings(current.Stable)
	maps.Copy(config, wanted)
	if current.Pending != nil {
		if matches(current.Stable, wanted) && matches(current.Pending, wanted) {
			return nil
		}
		if !reflect.DeepEqual(httpSettings(current.Pending), config) {
			return errors.New("conflicting pending HTTP configuration; refusing to overwrite")
		}
		if current.Active != "pending" {
			return errors.New("waiting for HA to activate pending HTTP configuration")
		}
		e.plan(obs, "http/promote", func(ctx context.Context) error { return e.owner.command(ctx, haws.PromoteHTTP{}, nil) })
	} else if !matches(current.Stable, wanted) {
		// HA replaces the entire HTTP document. Preserve unmanaged fields.
		e.plan(obs, "http/configure", func(ctx context.Context) error {
			return e.owner.command(ctx, haws.ConfigureHTTP{Config: config}, nil)
		})
	}
	return nil
}

func differs[T comparable](current, wanted *T) bool {
	return wanted != nil && (current == nil || *current != *wanted)
}

func coordinate(secret *corev1.Secret, key string, limit float64) (*float64, error) {
	v, err := strconv.ParseFloat(string(secret.Data[key]), 64)
	if err != nil || math.IsNaN(v) || math.Abs(v) > limit {
		return nil, fmt.Errorf("invalid %s in location Secret", key)
	}
	return &v, nil
}

func (e *external) planCore(ctx context.Context, cr *v1alpha1.Installation) error {
	p := cr.Spec.ForProvider
	var wanted haws.UpdateCore
	if p.TimeZone != "" {
		wanted.TimeZone = &p.TimeZone
	}
	if p.LocationSecret != "" {
		secret := &corev1.Secret{}
		if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: p.LocationSecret}, secret); err != nil {
			return err
		}
		var err error
		if wanted.Latitude, err = coordinate(secret, "latitude", 90); err != nil {
			return err
		}
		if wanted.Longitude, err = coordinate(secret, "longitude", 180); err != nil {
			return err
		}
	}
	if wanted == (haws.UpdateCore{}) {
		return nil
	}
	var current haws.UpdateCore
	if err := e.owner.command(ctx, haws.GetConfig{}, &current); err != nil {
		return err
	}
	if differs(current.TimeZone, wanted.TimeZone) || differs(current.Latitude, wanted.Latitude) || differs(current.Longitude, wanted.Longitude) {
		e.plan(&cr.Status.AtProvider, "core", func(ctx context.Context) error { return e.owner.command(ctx, wanted, nil) })
	}
	return nil
}
