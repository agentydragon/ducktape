package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type refreshToken struct {
	ID, Type   string
	ClientName string `json:"client_name"`
	Current    bool   `json:"is_current"`
}

type tokenClient struct{ *external }

func (e *tokenClient) Observe(ctx context.Context, cr *v1alpha1.LongLivedAccessToken) (managed.ExternalObservation, error) {
	obs := managed.ExternalObservation{ResourceExists: true}
	if !cr.DeletionTimestamp.IsZero() {
		return managed.ExternalObservation{}, nil
	}
	cr.Status.SetConditions(xpv2.Unavailable())
	p := cr.Spec.ForProvider
	if p.Owner == (p.UserRef != nil) || p.SecretName == e.credentialSecret {
		return obs, errors.New("invalid token holder or destination")
	}
	// Two declarations must not take turns revoking the same client or overwriting one Secret.
	var peers v1alpha1.LongLivedAccessTokenList
	if err := e.kube.List(ctx, &peers, client.InNamespace(cr.Namespace)); err != nil {
		return obs, err
	}
	for _, other := range peers.Items {
		if other.Name == cr.Name {
			continue
		}
		q := other.Spec.ForProvider
		if p.SecretName == q.SecretName || (p.ClientName == q.ClientName && reflect.DeepEqual(cr.Spec.ProviderConfigReference, other.Spec.ProviderConfigReference) && reflect.DeepEqual(p.UserRef, q.UserRef)) {
			return obs, fmt.Errorf("token conflicts with %s", other.Name)
		}
	}
	id, err := e.loginOwner(ctx)
	if err != nil {
		return obs, err
	}
	var reader account
	var user v1alpha1.User
	if p.UserRef != nil {
		if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: p.UserRef.Name}, &user); err != nil {
			return obs, err
		}
		if !user.DeletionTimestamp.IsZero() || !reflect.DeepEqual(user.Spec.ProviderConfigReference, cr.Spec.ProviderConfigReference) {
			return obs, errors.New("expected a live User with the same provider config")
		}
		reader, err = e.reader(ctx, &user)
		if err != nil {
			return obs, err
		}
		if reader.ID == "" || reader.ID != user.Status.AtProvider.UserID || reader.Username == "" || !reader.confined() {
			return obs, errors.New("waiting for the referenced read-only User")
		}
		id = reader.ID
	}
	if prev := cr.Status.AtProvider.UserID; prev != "" && id != prev {
		return obs, errors.New("token holder changed")
	}
	cr.Status.AtProvider.UserID = id
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: cr.Namespace, Name: p.SecretName}
	if err := e.kube.Get(ctx, key, secret); apierrors.IsNotFound(err) {
		secret.Namespace, secret.Name = key.Namespace, key.Name
		secret.Type = corev1.SecretTypeOpaque
	} else if err != nil {
		return obs, err
	} else if secret.Type != corev1.SecretTypeOpaque || len(secret.Data) > 1 || (len(secret.Data) == 1 && secret.Data["token"] == nil) {
		return obs, errors.New("expected a dedicated Opaque token Secret")
	}
	if token := string(secret.Data["token"]); token != "" {
		valid, err := e.validToken(ctx, token, id, p.ClientName)
		if err != nil {
			return obs, err
		}
		if valid {
			cr.Status.SetConditions(xpv2.Available())
			obs.ResourceUpToDate = true
			return obs, nil
		}
	}
	if secret.Immutable != nil && *secret.Immutable {
		return obs, fmt.Errorf("token Secret %s is immutable", secret.Name)
	}
	e.apply = func(ctx context.Context) error {
		// Minting as a reader requires a temporary password. Respect the User's own policy too.
		policies := user.Spec.ManagementPolicies
		if p.UserRef != nil && (user.Annotations["crossplane.io/paused"] == "true" || (!slices.Contains(policies, xpv2.ManagementActionAll) && !slices.Contains(policies, xpv2.ManagementActionUpdate))) {
			return errors.New("minting requires Update permission on the read-only User")
		}
		return e.mint(ctx, p, secret, reader)
	}
	obs.ResourceExists = secret.ResourceVersion != ""
	return obs, nil
}

func (e *tokenClient) Create(ctx context.Context, _ *v1alpha1.LongLivedAccessToken) (managed.ExternalCreation, error) {
	return managed.ExternalCreation{}, e.applyPlan(ctx)
}

func (e *tokenClient) Update(ctx context.Context, _ *v1alpha1.LongLivedAccessToken) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.applyPlan(ctx)
}

func (*tokenClient) Delete(context.Context, *v1alpha1.LongLivedAccessToken) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) validToken(ctx context.Context, token, id, clientName string) (bool, error) {
	s := session{base: e.owner.base, access: token}
	status, err := s.request(ctx, "/api/", nil, nil)
	if status == 401 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	me, err := s.current(ctx)
	if err != nil {
		return false, err
	}
	if me.ID != id {
		return false, errors.New("token belongs to a different Home Assistant user")
	}
	var tokens []refreshToken
	if err := s.command(ctx, "auth/refresh_tokens", nil, &tokens); err != nil {
		return false, err
	}
	for _, t := range tokens {
		if t.Current && t.Type == "long_lived_access_token" && t.ClientName == clientName {
			return true, nil
		}
	}
	return false, errors.New("valid token does not match the managed HA client name")
}

func (e *external) mint(ctx context.Context, t v1alpha1.LongLivedAccessTokenParameters, secret *corev1.Secret, reader account) error {
	holder := &e.owner
	if t.UserRef != nil {
		password := rand.Text()
		if err := e.owner.command(ctx, "config/auth_provider/homeassistant/admin_change_password", object{"user_id": reader.ID, "password": password}, nil); err != nil {
			return err
		}
		holder = &session{base: e.owner.base, clientID: e.owner.clientID}
		if err := holder.login(ctx, reader.Username, password); err != nil {
			return err
		}
		defer holder.logout(ctx)
		me, err := holder.current(ctx)
		if err != nil {
			return err
		}
		if me.Owner || me.ID != reader.ID {
			return errors.New("unexpected read-only identity")
		}
	}
	// HA rejects duplicate client names. Only revoke this user's stale token
	// for the exact managed client; preserve normal sessions and other clients.
	var tokens []refreshToken
	if err := holder.command(ctx, "auth/refresh_tokens", nil, &tokens); err != nil {
		return err
	}
	for _, old := range tokens {
		if old.Type == "long_lived_access_token" && old.ClientName == t.ClientName {
			if err := holder.command(ctx, "auth/delete_refresh_token", object{"refresh_token_id": old.ID}, nil); err != nil {
				return err
			}
		}
	}
	var value string
	if err := holder.typedCommand(ctx, haws.CreateLongLivedAccessToken{ClientName: t.ClientName, Lifespan: 3650}, &value); err != nil {
		return err
	}
	if value == "" {
		return errors.New("empty HA access token")
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	secret.Data["token"] = []byte(value)
	if secret.ResourceVersion == "" {
		return e.kube.Create(ctx, secret)
	}
	return e.kube.Update(ctx, secret)
}
