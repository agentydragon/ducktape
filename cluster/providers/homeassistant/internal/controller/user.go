package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const readOnly = "system-read-only"

type account struct {
	ID, Name, Username string
	Groups             []string `json:"group_ids"`
	Owner              bool     `json:"is_owner"`
	System             bool     `json:"system_generated"`
	Active             bool     `json:"is_active"`
	Local              bool     `json:"local_only"`
	Credentials        []object
}

// Only adopt the requested local login. An interrupted create can also leave
// a user without credentials; never attach a login to an unrelated account.
func readerAccount(accounts []account, name, recordedID string) (account, error) {
	var user account
	for _, a := range accounts {
		if !strings.EqualFold(a.Username, name) && a.Name != name {
			continue
		}
		recovering := a.ID == recordedID && a.Username == "" && len(a.Credentials) == 0 && a.confined()
		if user.ID != "" || a.ID == "" || a.Owner || a.System || !a.Active || (a.Username != name && !recovering) {
			return account{}, fmt.Errorf("conflicting or inactive read-only account %q", name)
		}
		user = a
	}
	return user, nil
}

type userClient struct{ *external }

func (e *external) loginOwner(ctx context.Context) (string, error) {
	if err := e.owner.login(ctx, e.username, e.password); err != nil {
		return "", err
	}
	me, err := e.owner.current(ctx)
	if err != nil {
		return "", err
	}
	if !me.Owner || me.ID == "" {
		return "", errors.New("expected Home Assistant owner")
	}
	return me.ID, nil
}

func (e *external) reader(ctx context.Context, cr *v1alpha1.User) (account, error) {
	var accounts []account
	if err := e.owner.command(ctx, haws.ListUsers{}, &accounts); err != nil {
		return account{}, err
	}
	return readerAccount(accounts, cr.Spec.ForProvider.Username, cr.Status.AtProvider.UserID)
}

func (a account) confined() bool {
	return a.Local && slices.Equal(a.Groups, []string{readOnly})
}

type loginPassword struct {
	value, version string
}

func (e *external) readerPassword(ctx context.Context, cr *v1alpha1.User) (loginPassword, error) {
	ref := cr.Spec.ForProvider.PasswordSecretRef
	if ref == nil || ref.Name == "" || ref.Key == "" || ref.Name == e.credentialSecret {
		return loginPassword{}, errors.New("a dedicated reader passwordSecretRef is required")
	}
	var secret corev1.Secret
	if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: ref.Name}, &secret); err != nil {
		return loginPassword{}, fmt.Errorf("read reader password Secret: %w", err)
	}
	if len(secret.Data[ref.Key]) == 0 {
		return loginPassword{}, errors.New("reader password key is missing or empty")
	}
	return loginPassword{value: string(secret.Data[ref.Key]), version: ref.Name + "/" + ref.Key + "@" + secret.ResourceVersion}, nil
}

func (e *userClient) Observe(ctx context.Context, cr *v1alpha1.User) (managed.ExternalObservation, error) {
	obs := managed.ExternalObservation{ResourceExists: true}
	if !cr.DeletionTimestamp.IsZero() {
		return managed.ExternalObservation{}, nil
	}
	cr.Status.SetConditions(xpv2.Unavailable())
	if _, err := e.loginOwner(ctx); err != nil {
		return obs, err
	}
	// Two User resources must not set competing passwords on the same account.
	var peers v1alpha1.UserList
	if err := e.kube.List(ctx, &peers, client.InNamespace(cr.Namespace)); err != nil {
		return obs, err
	}
	for _, other := range peers.Items {
		if other.Name == cr.Name || !reflect.DeepEqual(other.Spec.ProviderConfigReference, cr.Spec.ProviderConfigReference) {
			continue
		}
		if strings.EqualFold(other.Spec.ForProvider.Username, cr.Spec.ForProvider.Username) {
			return obs, fmt.Errorf("reader conflicts with %s", other.Name)
		}
	}
	user, err := e.reader(ctx, cr)
	if err != nil {
		return obs, err
	}
	if id := cr.Status.AtProvider.UserID; id != "" && id != user.ID {
		return obs, errors.New("previously observed reader missing or replaced")
	}
	if user.ID == "" {
		return managed.ExternalObservation{}, nil
	}
	cr.Status.AtProvider.UserID = user.ID
	if !user.confined() {
		e.apply = func(ctx context.Context) error {
			return e.owner.command(ctx, haws.UpdateUser{UserID: user.ID, GroupIDs: &[]string{readOnly}, LocalOnly: new(true)}, nil)
		}
		return obs, nil
	}
	if user.Username == "" || cr.Spec.ForProvider.PasswordSecretRef != nil {
		password, err := e.readerPassword(ctx, cr)
		if err != nil {
			return obs, err
		}
		if user.Username == "" || cr.Status.AtProvider.AppliedPasswordVersion != password.version {
			e.apply = func(ctx context.Context) error { return e.applyPassword(ctx, cr, password, user.Username == "") }
			return obs, nil
		}
	} else {
		cr.Status.AtProvider.AppliedPasswordVersion = ""
	}
	obs.ResourceUpToDate = true
	cr.Status.SetConditions(xpv2.Available())
	return obs, nil
}

func (e *userClient) applyPassword(ctx context.Context, cr *v1alpha1.User, password loginPassword, create bool) error {
	id := cr.Status.AtProvider.UserID
	var req commandRequest = haws.ChangePassword{UserID: id, Password: password.value}
	if create {
		req = haws.CreateLogin{UserID: id, Username: cr.Spec.ForProvider.Username, Password: password.value}
	}
	if err := e.owner.command(ctx, req, nil); err != nil {
		return err
	}
	cr.Status.AtProvider.AppliedPasswordVersion = password.version
	return nil
}

func (e *userClient) Create(ctx context.Context, cr *v1alpha1.User) (managed.ExternalCreation, error) {
	password, err := e.readerPassword(ctx, cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	var created struct{ User account }
	username := cr.Spec.ForProvider.Username
	err = e.owner.command(ctx, haws.CreateUser{Name: username, GroupIDs: &[]string{readOnly}, LocalOnly: new(true)}, &created)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	if created.User.ID == "" {
		return managed.ExternalCreation{}, errors.New("HA did not return a reader ID")
	}
	cr.Status.AtProvider.UserID = created.User.ID
	return managed.ExternalCreation{}, e.applyPassword(ctx, cr, password, true)
}

func (e *userClient) Update(ctx context.Context, _ *v1alpha1.User) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.applyPlan(ctx)
}

func (*userClient) Delete(context.Context, *v1alpha1.User) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}
