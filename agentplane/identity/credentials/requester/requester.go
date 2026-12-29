// Package requester is how an owner asks for the credential one of its workloads runs with. It
// writes the owner's workload registration and reads back what the workload-identity component
// issued; it never creates a Certificate.
package requester

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"k8s.io/apimachinery/pkg/types"
)

// Requester declares the credential one owner's workload runs with and reports what is issued.
// The Environment Controller and the Action Service call it through PolicyService.
type Requester interface {
	// Ensure creates or updates the owner's registration and returns its current status:
	// pending until cert-manager is Ready, then the credential ID, URI and Secret name to mount.
	// Binding names the incarnation (Pod or VMI) the owner accepts, or none for a standing
	// workload. A credential ID lives exactly as long as the binding it was accepted for: when
	// Binding leaves it, the component mints a fresh ID, and never otherwise.
	Ensure(ctx context.Context, request Request) (Credential, error)
	// Revoke ends the owner's registration; the next request presenting it fails.
	Revoke(ctx context.Context, owner Owner) error
}

// Snapshot is the owner-visible lifecycle state, not evidence that a peer was authenticated.
type Snapshot struct {
	ResourceVersion string
	UID             types.UID
	Subject         registration.Identity
	CredentialID    string
	RequestedPodUID types.UID
}

// Inspector returns nil for an absent, replaced or foreign record. Availability errors propagate.
type Inspector interface {
	Inspect(context.Context, Owner) (*Snapshot, error)
}

type Lifecycle interface {
	Requester
	Inspector
}

// An Action box can be inspected or revoked by caller UID alone. Check
// the stored holder on the same snapshot as the Pod and credential pins.
func (owner Owner) matchesHolder(stored registration.Holder) bool {
	box, ok := owner.Holder.(registration.ActionBox)
	if !ok || box.Caller.Name != "" {
		return stored == owner.Holder
	}
	actual, ok := stored.(registration.ActionBox)
	return ok && box.Caller.UID != "" && actual.Caller.UID == box.Caller.UID
}

// InspectRecord projects a record only for its exact owner.
func InspectRecord(record *registration.Registration, owner Owner) *Snapshot {
	if record == nil || (owner.ExpectedUID != "" && uidOf(*record) != owner.ExpectedUID) || !owner.matchesHolder(record.Holder) {
		return nil
	}
	result := &Snapshot{ResourceVersion: versionOf(*record), UID: uidOf(*record), CredentialID: record.Status.CredentialID, Subject: record.Subject}
	if pod, ok := record.Binding.(registration.Pod); ok {
		result.RequestedPodUID = pod.UID
	}
	return result
}

func uidOf(record registration.Registration) types.UID { return types.UID(record.UID.String()) }

func versionOf(record registration.Registration) string {
	return strconv.FormatInt(record.Revision, 10)
}

// Owner is whose a registration is: the record is Namespace/Name, and Holder is how the
// requester tells that record from another's. An Environment's record takes the Environment's name
// (ForEnvironment); an owner of several workloads names each record after its workload, as the Action
// Service names a box's after the box. A record of the name held by a gone Environment of the same
// name is a predecessor's, which Ensure revokes; any other holder's is never adopted or revoked.
type Owner struct {
	Namespace, Name string
	Holder          registration.Holder
	// ExpectedUID pins operations on a record already observed by its owner.
	ExpectedUID types.UID
	// ExpectedVersion also fences changes to an existing registration.
	ExpectedVersion string
	// ExpectedPodUID and ExpectedCredentialID pin an Action box revocation to the Pod and
	// credential it started with. They are checked against the same record snapshot that is
	// conditionally revoked. Both are empty for other workload owners.
	ExpectedPodUID       types.UID
	ExpectedCredentialID string
}

// ForEnvironment names the Environment as the holder of the record of its own name.
func ForEnvironment(namespace, name string, uid types.UID) Owner {
	return Owner{Namespace: namespace, Name: name, Holder: registration.Environment{Name: name, UID: uid}}
}

// ErrRecordChanged means the observed incarnation or its credential is gone.
var ErrRecordChanged = errors.New("workload credential changed")

// Request is what an owner asks for.
type Request struct {
	RequireAbsent bool
	// ExpectedCredentialID optionally fences acceptance to the ID delivered to the workload.
	ExpectedCredentialID string
	// RequireExisting forbids creating an already-bound registration. WaitForGC never deletes
	// the registration of a different Environment incarnation, even if the live owner was read.
	RequireExisting, WaitForGC bool
	Owner                      Owner
	Subject                    registration.Identity
	Binding                    registration.Binding
}

// Credential is the outcome of Ensure: Pending or Issued.
type Credential interface{ isCredential() }

// Pending means the component has not issued for the record's current spec yet, or cannot. Reason
// and Message say why, for the owner's own conditions.
type Pending struct{ Reason, Message string }

// Issued is the credential the component issued for the record's current spec.
type Issued struct {
	ID, URI, SecretName string
	// Accepted is true when the request's binding is the one the component accepted for ID.
	Accepted bool
}

func (Pending) isCredential() {}
func (Issued) isCredential()  {}

// Records is the requester's storage contract. Implementations fence Update and Revoke to the
// UID and Revision of the record they are given, and fail with registration.ErrChanged otherwise.
type Records interface {
	// Get fails with registration.ErrNotFound when no live record has the name.
	Get(ctx context.Context, namespace, name string) (registration.Registration, error)
	// Create stores an unissued record with a fresh UID; registration.ErrExists if the name is taken.
	Create(ctx context.Context, record registration.Registration) error
	Update(ctx context.Context, record registration.Registration) error
	Revoke(ctx context.Context, record registration.Registration) error
}

type requester struct{ records Records }

func (r *requester) Inspect(ctx context.Context, owner Owner) (*Snapshot, error) {
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	record, err := r.records.Get(ctx, owner.Namespace, owner.Name)
	if errors.Is(err, registration.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workload registration %s/%s: %w", owner.Namespace, owner.Name, err)
	}
	return InspectRecord(&record, owner), nil
}

// ForRecords is the requester over records. PolicyService serves its workload writers with it over its
// registration store; owners elsewhere reach that through NewPolicyService.
func ForRecords(records Records) Lifecycle { return &requester{records: records} }

func (r *requester) Ensure(ctx context.Context, request Request) (Credential, error) {
	if err := checkRequest(request); err != nil {
		return nil, err
	}
	owner := request.Owner
	key := owner.Namespace + "/" + owner.Name
	record, err := r.records.Get(ctx, owner.Namespace, owner.Name)
	if errors.Is(err, registration.ErrNotFound) {
		if request.RequireExisting || owner.ExpectedUID != "" || request.ExpectedCredentialID != "" {
			return nil, ErrRecordChanged
		}
		err := r.records.Create(ctx, registration.Registration{
			Namespace: owner.Namespace, Name: owner.Name, Holder: owner.Holder, Subject: request.Subject, Binding: request.Binding,
		})
		if err != nil && !errors.Is(err, registration.ErrExists) {
			return nil, fmt.Errorf("create workload registration %s: %w", key, err)
		}
		return Pending{Reason: "Requested", Message: fmt.Sprintf("workload registration %s is waiting for issuance", key)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workload registration %s: %w", key, err)
	}
	if request.RequireAbsent || (owner.ExpectedVersion != "" && (versionOf(record) != owner.ExpectedVersion || uidOf(record) != owner.ExpectedUID)) {
		return Pending{Reason: "RecordUpdating", Message: "registration changed after inspection"}, nil
	}
	if (owner.ExpectedUID != "" && uidOf(record) != owner.ExpectedUID) ||
		(request.ExpectedCredentialID != "" && record.Status.CredentialID != request.ExpectedCredentialID) {
		return nil, ErrRecordChanged
	}
	if record.Holder != owner.Holder {
		if holder, ok := owner.Holder.(registration.Environment); ok && !request.WaitForGC {
			if prior, ok := record.Holder.(registration.Environment); ok && prior.Name == holder.Name {
				// An earlier Environment of the same name is gone, since this one holds the name now,
				// and its record was left behind.
				if err := r.records.Revoke(ctx, record); err != nil && !errors.Is(err, registration.ErrNotFound) {
					return nil, fmt.Errorf("revoke predecessor's workload registration %s: %w", key, err)
				}
				return Pending{Reason: "PredecessorDeleting", Message: fmt.Sprintf("workload registration %s belonged to an earlier Environment and is being revoked", key)}, nil
			}
		}
		return Pending{Reason: "RecordConflict", Message: fmt.Sprintf("workload registration %s belongs to another owner", key)}, nil
	}
	if record.Subject != request.Subject || !registration.SameBinding(record.Binding, request.Binding) {
		record.Subject, record.Binding = request.Subject, request.Binding
		if err := r.records.Update(ctx, record); err != nil {
			if errors.Is(err, registration.ErrChanged) {
				return Pending{Reason: "RecordUpdating", Message: fmt.Sprintf("workload registration %s changed while being updated", key)}, nil
			}
			return nil, fmt.Errorf("update workload registration %s: %w", key, err)
		}
		return Pending{Reason: "Requested", Message: fmt.Sprintf("workload registration %s is waiting for issuance", key)}, nil
	}
	return credentialOf(record)
}

func (r *requester) Revoke(ctx context.Context, owner Owner) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	key := owner.Namespace + "/" + owner.Name
	record, err := r.records.Get(ctx, owner.Namespace, owner.Name)
	if errors.Is(err, registration.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read workload registration %s: %w", key, err)
	}
	if owner.ExpectedVersion != "" && (versionOf(record) != owner.ExpectedVersion || uidOf(record) != owner.ExpectedUID) {
		return ErrRecordChanged
	}
	if (owner.ExpectedUID != "" && uidOf(record) != owner.ExpectedUID) || !owner.matchesHolder(record.Holder) {
		if owner.ExpectedPodUID != "" {
			return ErrRecordChanged
		}
		return nil
	}
	if owner.ExpectedPodUID != "" && (record.Status.CredentialID != owner.ExpectedCredentialID ||
		(record.Binding != nil && record.Binding.Incarnation() != registration.PodIncarnation{UID: owner.ExpectedPodUID})) {
		return ErrRecordChanged
	}
	if err := r.records.Revoke(ctx, record); err != nil && !errors.Is(err, registration.ErrNotFound) {
		if errors.Is(err, registration.ErrChanged) {
			return fmt.Errorf("%w: revoke workload registration %s: %v", ErrRecordChanged, key, err)
		}
		return fmt.Errorf("revoke workload registration %s: %w", key, err)
	}
	return nil
}

func credentialOf(record registration.Registration) (Credential, error) {
	status := record.Status
	if status.ObservedGeneration != record.Generation || status.Ready == nil {
		return Pending{Reason: "Requested", Message: fmt.Sprintf("workload registration %s is waiting for issuance", record.Name)}, nil
	}
	if !status.Ready.True {
		return Pending{Reason: status.Ready.Reason, Message: status.Ready.Message}, nil
	}
	uri, err := record.URI()
	if err != nil {
		return nil, fmt.Errorf("workload registration %s/%s: %w", record.Namespace, record.Name, err)
	}
	return Issued{
		ID: status.CredentialID, URI: uri, SecretName: status.SecretName,
		Accepted: record.Binding != nil && status.Accepted == record.Binding.Incarnation(),
	}, nil
}

func checkRequest(request Request) error {
	if err := checkOwner(request.Owner); err != nil {
		return err
	}
	if box, ok := request.Owner.Holder.(registration.ActionBox); ok && box.Caller.Name == "" {
		return errors.New("an Action box needs a resolved caller name to register")
	}
	if request.Subject.Name == "" || request.Subject.UID == "" {
		return errors.New("a workload registration needs a pinned Identity subject")
	}
	switch binding := request.Binding.(type) {
	case nil, registration.Pod:
	case registration.VMI:
		if binding.Launcher != nil && (binding.Launcher.Name == "" || binding.Launcher.UID == "") {
			return errors.New("a VMI's launcher Pod needs its name and UID")
		}
	default:
		return fmt.Errorf("unknown binding %T", request.Binding)
	}
	return nil
}

func checkOwner(owner Owner) error {
	if owner.Namespace == "" || owner.Name == "" {
		return errors.New("a workload registration owner needs a record namespace and name")
	}
	if (owner.ExpectedPodUID == "") != (owner.ExpectedCredentialID == "") ||
		(owner.ExpectedPodUID != "" && owner.ExpectedUID == "") {
		return errors.New("an exact box revocation needs its registration UID, Pod UID, and credential ID")
	}
	switch holder := owner.Holder.(type) {
	case registration.Environment:
		if holder.Name == "" || holder.UID == "" {
			return errors.New("an Environment holder needs the Environment's name and UID")
		}
	case registration.ActionBox:
		if holder.Caller.UID == "" {
			return errors.New("an Action box holder needs its caller UID")
		}
	case registration.Standing:
		if holder.DeclarationUID == "" {
			return errors.New("a standing holder needs its declaration UID")
		}
	default:
		return fmt.Errorf("unknown holder %T", owner.Holder)
	}
	return nil
}
