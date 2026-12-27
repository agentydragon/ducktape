package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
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
	if err := e.owner.command(ctx, "config/auth/list", nil, &accounts); err != nil {
		return account{}, err
	}
	return readerAccount(accounts, cr.Spec.ForProvider.Username, cr.Status.AtProvider.UserID)
}

func (a account) confined() bool {
	return a.Local && slices.Equal(a.Groups, []string{readOnly})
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
	if user.Username == "" {
		e.apply = func(ctx context.Context) error { return e.createLogin(ctx, user.ID, cr.Spec.ForProvider.Username) }
	} else if !user.confined() {
		e.apply = func(ctx context.Context) error {
			return e.owner.typedCommand(ctx, haws.UpdateUser{UserID: user.ID, GroupIDs: &[]string{readOnly}, LocalOnly: new(true)}, nil)
		}
	} else {
		obs.ResourceUpToDate = true
		cr.Status.SetConditions(xpv2.Available())
	}
	return obs, nil
}

func (e *userClient) createLogin(ctx context.Context, id, name string) error {
	return e.owner.command(ctx, "config/auth_provider/homeassistant/create", object{"user_id": id, "username": name, "password": rand.Text()}, nil)
}

func (e *userClient) Create(ctx context.Context, cr *v1alpha1.User) (managed.ExternalCreation, error) {
	var created struct{ User account }
	username := cr.Spec.ForProvider.Username
	err := e.owner.command(ctx, "config/auth/create", object{"name": username, "group_ids": []string{readOnly}, "local_only": true}, &created)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	if created.User.ID == "" {
		return managed.ExternalCreation{}, errors.New("HA did not return a reader ID")
	}
	cr.Status.AtProvider.UserID = created.User.ID
	return managed.ExternalCreation{}, e.createLogin(ctx, created.User.ID, username)
}

func (e *userClient) Update(ctx context.Context, _ *v1alpha1.User) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.applyPlan(ctx)
}

func (*userClient) Delete(context.Context, *v1alpha1.User) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}
