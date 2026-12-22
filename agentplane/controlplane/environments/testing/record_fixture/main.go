// Command record_fixture lets Python test controllers write through the Environments store.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

type request struct {
	Operation, Namespace, Name, IdentityUID string
	Patch                                   json.RawMessage
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := recordstore.Open(ctx, os.Getenv("ENVIRONMENTS_TEST_DATABASE_URL"), 2)
	if err != nil {
		return err
	}
	defer store.Close()
	for {
		sb, err := req.apply(ctx, store)
		if errors.Is(err, recordstore.ErrChanged) {
			continue
		}
		if apierrors.IsNotFound(err) {
			return json.NewEncoder(os.Stdout).Encode(nil)
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(sb)
	}
}

func (r request) apply(ctx context.Context, s *recordstore.Store) (*sandboxapi.Sandbox, error) {
	if r.Operation == "create" {
		sb := new(sandboxapi.Sandbox)
		sb.Namespace, sb.Name = r.Namespace, r.Name
		if err := json.Unmarshal(r.Patch, &sb.Spec); err != nil {
			return nil, err
		}
		if err := r.pin(sb, "", ""); err != nil {
			return nil, err
		}
		return sb, s.Create(ctx, sb)
	}
	sb, err := s.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: r.Name})
	if err != nil {
		return nil, err
	}
	switch r.Operation {
	case "get":
		return sb, nil
	case "delete":
		return sb, s.RequestDeletion(ctx, sb)
	case "spec":
		var name, uid string
		if ref := sb.Spec.Identity; ref != nil {
			name, uid = ref.Name, ref.UID
		}
		template := sb.Spec.TemplateUID
		if err := patch(&sb.Spec, r.Patch); err != nil {
			return nil, err
		}
		sb.Spec.TemplateUID = template
		if err := r.pin(sb, name, uid); err != nil {
			return nil, err
		}
		return sb, s.WriteSpec(ctx, sb)
	case "status":
		if err := patch(&sb.Status, r.Patch); err != nil {
			return nil, err
		}
		return sb, s.WriteStatus(ctx, sb)
	default:
		return nil, errors.New("unknown fixture operation")
	}
}

// Identity UIDs and template UIDs live outside the JSON view.
func (r request) pin(sb *sandboxapi.Sandbox, name, uid string) error {
	ref := sb.Spec.Identity
	if ref == nil {
		if r.IdentityUID != "" {
			return errors.New("identity UID requires a name")
		}
		return nil
	}
	if r.IdentityUID != "" {
		ref.UID = r.IdentityUID
	} else if ref.Name == name {
		ref.UID = uid
	}
	return nil
}

// Apply RFC 7386 without converting integer fields to float64.
func patch[T any](dest *T, change json.RawMessage) error {
	raw, err := json.Marshal(dest)
	if err != nil {
		return err
	}
	merged, err := merge(raw, change)
	if err != nil {
		return err
	}
	var next T
	if err := json.Unmarshal(merged, &next); err != nil {
		return err
	}
	*dest = next
	return nil
}

func merge(raw, change json.RawMessage) (json.RawMessage, error) {
	if len(change) == 0 || change[0] != '{' {
		return change, nil
	}
	obj := map[string]json.RawMessage{}
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
	}
	var changes map[string]json.RawMessage
	if err := json.Unmarshal(change, &changes); err != nil {
		return nil, err
	}
	for k, v := range changes {
		if string(v) == "null" {
			delete(obj, k)
			continue
		}
		value, err := merge(obj[k], v)
		if err != nil {
			return nil, err
		}
		obj[k] = value
	}
	return json.Marshal(obj)
}
