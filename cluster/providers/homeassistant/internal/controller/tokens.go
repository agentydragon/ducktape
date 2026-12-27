package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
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

type refreshToken struct {
	ID, Type   string
	ClientName string `json:"client_name"`
	Current    bool   `json:"is_current"`
}

// Only adopt the requested local login. An interrupted create can also leave
// a user without credentials; never attach a login to an unrelated account.
func readerAccount(accounts []account, name string) (account, error) {
	var user account
	for _, a := range accounts {
		if !strings.EqualFold(a.Username, name) && a.Name != name {
			continue
		}
		if user.ID != "" || a.ID == "" || a.Owner || a.System || !a.Active || (a.Username != name && !(a.Username == "" && len(a.Credentials) == 0 && a.Local && slices.Equal(a.Groups, []string{readOnly}))) {
			return account{}, fmt.Errorf("conflicting or inactive read-only account %q", name)
		}
		user = a
	}
	return user, nil
}

func (e *external) planTokens(ctx context.Context, cr *v1alpha1.Installation) error {
	p := cr.Spec.ForProvider
	if len(p.Tokens) == 0 {
		return nil
	}
	var accounts []account
	if err := e.owner.command(ctx, "config/auth/list", nil, &accounts); err != nil {
		return err
	}
	obs := &cr.Status.AtProvider
	seen := map[string]bool{}
	for _, t := range p.Tokens {
		if seen[t.SecretName] || t.SecretName == p.LocationSecret {
			return errors.New("duplicate token Secret reference")
		}
		seen[t.SecretName] = true
		var reader account
		id := obs.OwnerID
		if t.ReadOnlyUser != "" {
			var err error
			reader, err = readerAccount(accounts, t.ReadOnlyUser)
			if err != nil {
				return err
			}
			id = reader.ID
			if id != "" && (!reader.Local || !slices.Equal(reader.Groups, []string{readOnly})) {
				e.plan(obs, "permissions/"+t.ReadOnlyUser, func(ctx context.Context) error {
					return e.owner.command(ctx, "config/auth/update", object{"user_id": reader.ID, "group_ids": []string{readOnly}, "local_only": true}, nil)
				})
			}
		}
		secret := &corev1.Secret{}
		key := types.NamespacedName{Namespace: cr.Namespace, Name: t.SecretName}
		err := e.kube.Get(ctx, key, secret)
		if apierrors.IsNotFound(err) {
			secret.Namespace, secret.Name = key.Namespace, key.Name
			secret.Type = corev1.SecretTypeOpaque
		} else if err != nil {
			return err
		}
		if token := string(secret.Data["token"]); token != "" {
			valid, err := e.validToken(ctx, token, id, t.ClientName)
			if err != nil {
				return err
			}
			if valid {
				continue
			}
		}
		if secret.Immutable != nil && *secret.Immutable {
			return fmt.Errorf("token Secret %s is immutable", secret.Name)
		}
		e.plan(obs, "token/"+t.ClientName, func(ctx context.Context) error { return e.mint(ctx, t, secret, reader) })
	}
	return nil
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

func (e *external) mint(ctx context.Context, t v1alpha1.AccessToken, secret *corev1.Secret, reader account) error {
	holder := &e.owner
	if t.ReadOnlyUser != "" {
		if reader.ID == "" {
			var created struct{ User account }
			err := e.owner.command(ctx, "config/auth/create", object{"name": t.ReadOnlyUser, "group_ids": []string{readOnly}, "local_only": true}, &created)
			if err != nil {
				return err
			}
			if created.User.ID == "" {
				return errors.New("HA did not return a reader ID")
			}
			reader = created.User
		}
		// The reader's password exists for this mint only. A healthy token never needs this path.
		password := rand.Text()
		args := object{"user_id": reader.ID, "password": password}
		op := "admin_change_password"
		if reader.Username == "" {
			op = "create"
			args["username"] = t.ReadOnlyUser
		}
		if err := e.owner.command(ctx, "config/auth_provider/homeassistant/"+op, args, nil); err != nil {
			return err
		}
		holder = &session{base: e.owner.base, clientID: e.owner.clientID}
		if err := holder.login(ctx, t.ReadOnlyUser, password); err != nil {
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
	if err := holder.command(ctx, "auth/long_lived_access_token", object{"client_name": t.ClientName, "lifespan": 3650}, &value); err != nil {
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
