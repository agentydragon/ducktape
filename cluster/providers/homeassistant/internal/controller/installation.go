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

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
)

type connector struct {
	kube  client.Client
	usage *resource.ProviderConfigUsageTracker
}

func (c *connector) Connect(ctx context.Context, cr *v1alpha1.Installation) (managed.TypedExternalClient[*v1alpha1.Installation], error) {
	if err := c.usage.Track(ctx, cr); err != nil {
		return nil, fmt.Errorf("track provider config usage: %w", err)
	}
	settings, password, err := providerSettings(ctx, c.kube, cr.Namespace, cr.Spec.ProviderConfigReference)
	if err != nil {
		return nil, err
	}
	return &external{kube: c.kube, owner: session{base: settings.ServerURL, clientID: settings.ClientID}, password: string(password)}, nil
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

func SetupInstallation(mgr ctrl.Manager, o controller.Options) error {
	r := managed.NewReconciler(
		mgr, resource.ManagedKind(v1alpha1.InstallationGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Installation](&connector{
			kube:  mgr.GetClient(),
			usage: resource.NewProviderConfigUsageTracker(mgr.GetClient(), &v1alpha1.ProviderConfigUsage{}),
		}),
		managed.WithPollInterval(o.PollInterval),
		managed.WithManagementPolicies(),
	)
	return ctrl.NewControllerManagedBy(mgr).Named("homeassistant-installation").WithOptions(o.ForControllerRuntime()).For(&v1alpha1.Installation{}).Complete(r)
}

type external struct {
	kube     client.Client
	owner    session
	password string
	apply    func(context.Context) error
}

func (e *external) Disconnect(ctx context.Context) error { return e.owner.logout(ctx) }

// Unmanaging an installation must never remove HA data, users or token Secrets.
func (e *external) Delete(context.Context, *v1alpha1.Installation) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.Installation) (managed.ExternalObservation, error) {
	exists := managed.ExternalObservation{ResourceExists: true}
	if !cr.DeletionTimestamp.IsZero() {
		return exists, nil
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
		if obs.OwnerID != "" {
			return exists, errors.New("previously observed owner missing; refusing to bootstrap a replacement")
		}
		return managed.ExternalObservation{ResourceExists: false}, nil
	}
	if err = e.owner.login(ctx, p.OwnerUsername, e.password); err != nil {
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
	if err := e.planTokens(ctx, cr); err != nil {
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
	_, err := e.owner.request(ctx, "/api/onboarding/users", object{"name": p.OwnerDisplayName, "username": p.OwnerUsername, "password": e.password, "client_id": e.owner.clientID, "language": "en"}, &created)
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
	if e.apply == nil {
		return managed.ExternalUpdate{}, errors.New("no observed change to apply")
	}
	return managed.ExternalUpdate{}, e.apply(ctx)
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

func (e *external) planHTTP(ctx context.Context, h *v1alpha1.HTTPSettings, obs *v1alpha1.InstallationObservation) error {
	var current struct {
		Stable, Pending object
		Active          string `json:"active_config_type"`
	}
	if err := e.owner.command(ctx, "http/config", nil, &current); err != nil {
		return err
	}
	if current.Stable == nil {
		return errors.New("missing stable HTTP config")
	}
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
	if current.Pending != nil {
		if !matches(current.Pending, wanted) {
			return errors.New("conflicting pending HTTP configuration; refusing to overwrite")
		}
		if current.Active != "pending" {
			return errors.New("waiting for HA to activate pending HTTP configuration")
		}
		e.plan(obs, "http/promote", func(ctx context.Context) error { return e.owner.command(ctx, "http/config/promote", nil, nil) })
	} else if !matches(current.Stable, wanted) {
		// HA replaces the entire HTTP document. Preserve unmanaged fields.
		config := maps.Clone(current.Stable)
		for _, key := range []string{"created_at", "error", "error_message"} {
			delete(config, key)
		}
		maps.Copy(config, wanted)
		e.plan(obs, "http/configure", func(ctx context.Context) error {
			return e.owner.command(ctx, "http/config/configure", object{"config": config}, nil)
		})
	}
	return nil
}

func (e *external) planCore(ctx context.Context, cr *v1alpha1.Installation) error {
	p := cr.Spec.ForProvider
	wanted := object{"time_zone": p.TimeZone}
	if p.LocationSecret != "" {
		secret := &corev1.Secret{}
		if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: p.LocationSecret}, secret); err != nil {
			return err
		}
		for key, limit := range map[string]float64{"latitude": 90, "longitude": 180} {
			v, err := strconv.ParseFloat(string(secret.Data[key]), 64)
			if err != nil || math.IsNaN(v) || math.Abs(v) > limit {
				return fmt.Errorf("invalid %s in location Secret", key)
			}
			wanted[key] = v
		}
	}
	var current object
	if err := e.owner.command(ctx, "get_config", nil, &current); err != nil {
		return err
	}
	if !matches(current, wanted) {
		e.plan(&cr.Status.AtProvider, "core", func(ctx context.Context) error { return e.owner.command(ctx, "config/core/update", wanted, nil) })
	}
	return nil
}
