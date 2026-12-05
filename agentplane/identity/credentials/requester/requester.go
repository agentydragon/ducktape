// Package requester is how an owner asks for the credential one of its workloads runs with. It
// writes the owner's WorkloadCredential and reads back what the workload-identity component issued;
// it never creates a Certificate.
package requester

import (
	"context"
	"errors"
	"fmt"
	"maps"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Requester declares the credential one owner's workload runs with and reports what is issued.
// The Sandbox Controller and the Action Service call it; cdk8s renders the same object for Flux.
type Requester interface {
	// Ensure creates or updates the owner's WorkloadCredential and returns its current status:
	// pending until cert-manager is Ready, then the credential ID, URI and Secret name to mount.
	// Binding names the incarnation (Pod or VMI UID) the owner accepts, or none for a standing
	// workload. A credential ID lives exactly as long as the binding it was accepted for: when
	// Binding leaves it, the component mints a fresh ID, and never otherwise.
	Ensure(ctx context.Context, request Request) (Credential, error)
	// Revoke deletes the owner's WorkloadCredential; the next request presenting it fails.
	Revoke(ctx context.Context, owner Owner) error
}

// Snapshot is the owner-visible lifecycle state, not evidence that a peer was authenticated.
type Snapshot struct {
	UID             types.UID
	Subject         Identity
	CredentialID    string
	RequestedPodUID types.UID
	Deleting        bool
}

// Inspector returns nil for an absent, replaced or foreign record. Availability errors propagate.
type Inspector interface {
	Inspect(context.Context, Owner) (*Snapshot, error)
}

type Lifecycle interface {
	Requester
	Inspector
}

// InspectRecord projects a native or imported record only for its exact owner.
func InspectRecord(record *workloadapi.WorkloadCredential, owner Owner) *Snapshot {
	if record == nil || (owner.ExpectedUID != "" && record.UID != owner.ExpectedUID) || !holds(record, owner.Holder) {
		return nil
	}
	result := &Snapshot{UID: record.UID, CredentialID: record.Status.CredentialID, Deleting: !record.DeletionTimestamp.IsZero()}
	if subject := record.Spec.Subject.Identity; subject != nil {
		result.Subject = Identity{Name: subject.Name, UID: subject.UID}
	}
	if binding := record.Spec.Binding; binding != nil {
		result.RequestedPodUID = binding.PodUID
	}
	return result
}

// Identity names an Identity in the policy namespace by name and UID.
type Identity struct {
	Name string
	UID  types.UID
}

// Binding is the incarnation an owner accepts. A nil Binding is none.
type Binding interface{ isBinding() }

// Pod binds a Pod incarnation, including a Firecracker launcher Pod; it is also the caller's Pod.
type Pod struct {
	Name string
	UID  types.UID
}

// VMI binds a KubeVirt VirtualMachineInstance incarnation. Launcher, its virt-launcher Pod, is the
// caller's Pod; it is named once KubeVirt has created it, and stays for the VMI's life.
type VMI struct {
	UID      types.UID
	Launcher *Pod
}

func (Pod) isBinding() {}
func (VMI) isBinding() {}

// Owner is whose a WorkloadCredential is: the record is Namespace/Name, and Holder is how the
// requester tells that record from another's. A Sandbox's record takes the Sandbox's name
// (ForSandbox); an owner of several workloads names each record after its workload, as the Action
// Service names a box's after the box.
type Owner struct {
	Namespace, Name string
	Holder          Holder
	// ExpectedUID pins operations on a record already observed by its owner.
	ExpectedUID types.UID
	// ExpectedPodUID and ExpectedCredentialID pin an Action box revocation to the Pod and
	// credential it started with. They are checked against the same record snapshot that is
	// conditionally deleted. Both are empty for other workload owners.
	ExpectedPodUID       types.UID
	ExpectedCredentialID string
}

// Holder is a Sandbox or Unowned.
type Holder interface{ isHolder() }

// Sandbox is the Sandbox whose workload the record is for. The requester writes the Sandbox's name
// and UID labels on the record and no owner reference, since a Sandbox need not be a Kubernetes
// object: the record lives until the Sandbox's teardown revokes it. A record labelled for another
// Sandbox of the same name is a gone predecessor's, which Ensure deletes.
type Sandbox struct {
	Name string
	UID  types.UID
}

// sandboxOf returns the Sandbox a record is for, or nil for any other record. A record that also
// carries UnownedLabel is neither holder's.
func sandboxOf(record *workloadapi.WorkloadCredential) *Sandbox {
	name, uid, ok := record.Sandbox()
	if !ok || record.Labels[UnownedLabel] != "" {
		return nil
	}
	return &Sandbox{Name: name, UID: uid}
}

func (s Sandbox) labels() map[string]string {
	return map[string]string{sandboxapi.SandboxLabel: s.Name, sandboxapi.SandboxUIDLabel: string(s.UID)}
}

// Unowned is a record no object owns, which lives until it is revoked. The requester writes Labels
// and UnownedLabel on the record, and a record of the name with no owner references or Sandbox
// labels that carries all of them is the owner's; any other is another's, never adopted or deleted,
// whatever happened to its owner.
type Unowned struct{ Labels map[string]string }

func (Sandbox) isHolder() {}
func (Unowned) isHolder() {}

// UnownedLabel marks a record an Unowned owner requested.
const UnownedLabel = "agentplane.allegedly.works/unowned-workload-credential"

// ActionBoxLabels identify an ownerless box by the exact delegated Identity.
func ActionBoxLabels(name, uid string) map[string]string {
	return map[string]string{
		ActionBoxIdentityLabel:    name,
		ActionBoxIdentityUIDLabel: uid,
	}
}

// ForSandbox names the Sandbox as the holder of the record of its own name.
func ForSandbox(namespace, name string, uid types.UID) Owner {
	return Owner{Namespace: namespace, Name: name, Holder: Sandbox{Name: name, UID: uid}}
}

// Request is what an owner asks for.
// ErrRecordChanged means the observed incarnation or its credential is gone.
var ErrRecordChanged = errors.New("workload credential changed")

type Request struct {
	// ExpectedCredentialID optionally fences acceptance to the ID delivered to the workload.
	ExpectedCredentialID string
	// RequireExisting forbids creating an already-bound registration. WaitForGC never deletes
	// the registration of a different Sandbox incarnation, even if the live owner was read.
	RequireExisting, WaitForGC bool
	Owner                      Owner
	Subject                    Identity
	Binding                    Binding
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

// Records is the requester's storage contract. Implementations must fence writes to
// the UID and version in the observed record.
type Records interface {
	Get(context.Context, types.NamespacedName) (*workloadapi.WorkloadCredential, error)
	Create(context.Context, *workloadapi.WorkloadCredential) error
	Update(context.Context, *workloadapi.WorkloadCredential) error
	Delete(context.Context, *workloadapi.WorkloadCredential) error
}

type requester struct{ records Records }

type nativeRecords struct {
	reader client.Reader
	writer client.Writer
}

func NativeRecords(reader client.Reader, writer client.Writer) (Records, error) {
	if reader == nil || writer == nil {
		return nil, errors.New("WorkloadCredential reader and writer are required")
	}
	return nativeRecords{reader: reader, writer: writer}, nil
}

func (n nativeRecords) Get(ctx context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	record := new(workloadapi.WorkloadCredential)
	return record, n.reader.Get(ctx, key, record)
}

func (n nativeRecords) Create(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.writer.Create(ctx, record)
}

func (n nativeRecords) Update(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.writer.Update(ctx, record)
}

func (n nativeRecords) Delete(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.writer.Delete(ctx, record, client.Preconditions{UID: &record.UID, ResourceVersion: &record.ResourceVersion})
}

func (r *requester) Inspect(ctx context.Context, owner Owner) (*Snapshot, error) {
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	record, err := r.records.Get(ctx, types.NamespacedName{Namespace: owner.Namespace, Name: owner.Name})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read WorkloadCredential %s/%s: %w", owner.Namespace, owner.Name, err)
	}
	return InspectRecord(record, owner), nil
}

// ForRecords is the requester over records. PolicyService serves its workload writers with it over its
// registration store; owners elsewhere reach that through NewPolicyService.
func ForRecords(records Records) Lifecycle { return &requester{records: records} }

// New returns a native Requester. The reader must read the API server directly.
func New(reader client.Reader, writer client.Writer) (Lifecycle, error) {
	records, err := NativeRecords(reader, writer)
	if err != nil {
		return nil, err
	}
	return ForRecords(records), nil
}

func (r *requester) Ensure(ctx context.Context, request Request) (Credential, error) {
	spec, err := specFor(request)
	if err != nil {
		return nil, err
	}
	owner := request.Owner
	key := types.NamespacedName{Namespace: owner.Namespace, Name: owner.Name}
	record, err := r.records.Get(ctx, key)
	if apierrors.IsNotFound(err) {
		if request.RequireExisting || owner.ExpectedUID != "" || request.ExpectedCredentialID != "" {
			return nil, ErrRecordChanged
		}
		record = &workloadapi.WorkloadCredential{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Spec: spec}
		switch holder := owner.Holder.(type) {
		case Sandbox:
			record.Labels = holder.labels()
		case Unowned:
			record.Labels = maps.Clone(holder.Labels)
			record.Labels[UnownedLabel] = "true"
		}
		if err := r.records.Create(ctx, record); err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create WorkloadCredential %s: %w", key, err)
		}
		return Pending{Reason: "Requested", Message: fmt.Sprintf("WorkloadCredential %s is waiting for issuance", key)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read WorkloadCredential %s: %w", key, err)
	}
	if (owner.ExpectedUID != "" && record.UID != owner.ExpectedUID) ||
		(request.ExpectedCredentialID != "" && record.Status.CredentialID != request.ExpectedCredentialID) {
		return nil, ErrRecordChanged
	}
	if !record.DeletionTimestamp.IsZero() {
		return Pending{Reason: "RecordDeleting", Message: fmt.Sprintf("WorkloadCredential %s is being deleted", key)}, nil
	}
	if !holds(record, owner.Holder) {
		if holder, ok := owner.Holder.(Sandbox); ok && !request.WaitForGC {
			if prior := sandboxOf(record); prior != nil && prior.Name == holder.Name {
				// An earlier Sandbox of the same name is gone, since this one holds the name now,
				// and its record was left behind.
				if err := r.records.Delete(ctx, record); err != nil && !apierrors.IsNotFound(err) {
					return nil, fmt.Errorf("delete predecessor's WorkloadCredential %s: %w", key, err)
				}
				return Pending{Reason: "PredecessorDeleting", Message: fmt.Sprintf("WorkloadCredential %s belonged to an earlier Sandbox and is being deleted", key)}, nil
			}
		}
		return Pending{Reason: "RecordConflict", Message: fmt.Sprintf("WorkloadCredential %s belongs to another owner", key)}, nil
	}
	respec := !equality.Semantic.DeepEqual(record.Spec, spec)
	// CLEANUP(added 2026-12-05): Remove with WorkloadCredential.Sandbox's owner reference branch. A
	// record written with its Sandbox's owner reference takes the Sandbox's labels instead, so
	// deleting a Sandbox custom resource no longer deletes it.
	holder, isSandbox := owner.Holder.(Sandbox)
	relabel := isSandbox && len(record.OwnerReferences) != 0
	if relabel {
		record.OwnerReferences = nil
		if record.Labels == nil {
			record.Labels = map[string]string{}
		}
		maps.Copy(record.Labels, holder.labels())
	}
	if respec || relabel {
		record.Spec = spec
		if err := r.records.Update(ctx, record); err != nil {
			if apierrors.IsConflict(err) {
				return Pending{Reason: "RecordUpdating", Message: fmt.Sprintf("WorkloadCredential %s changed while being updated", key)}, nil
			}
			return nil, fmt.Errorf("update WorkloadCredential %s: %w", key, err)
		}
	}
	if respec {
		return Pending{Reason: "Requested", Message: fmt.Sprintf("WorkloadCredential %s is waiting for issuance", key)}, nil
	}
	return credentialOf(record), nil
}

func (r *requester) Revoke(ctx context.Context, owner Owner) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: owner.Namespace, Name: owner.Name}
	record, err := r.records.Get(ctx, key)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read WorkloadCredential %s: %w", key, err)
	}
	if (owner.ExpectedUID != "" && record.UID != owner.ExpectedUID) || !holds(record, owner.Holder) {
		if owner.ExpectedPodUID != "" {
			return ErrRecordChanged
		}
		return nil
	}
	if owner.ExpectedPodUID != "" {
		binding := record.Spec.Binding
		if record.Status.CredentialID != owner.ExpectedCredentialID ||
			(binding != nil && binding.PodUID != owner.ExpectedPodUID) {
			return ErrRecordChanged
		}
	}
	if err := r.records.Delete(ctx, record); err != nil && !apierrors.IsNotFound(err) {
		if apierrors.IsConflict(err) {
			return fmt.Errorf("%w: delete WorkloadCredential %s: %v", ErrRecordChanged, key, err)
		}
		return fmt.Errorf("delete WorkloadCredential %s: %w", key, err)
	}
	return nil
}

func credentialOf(record *workloadapi.WorkloadCredential) Credential {
	status := record.Status
	if status.ObservedGeneration != record.Generation {
		return Pending{Reason: "Requested", Message: fmt.Sprintf("WorkloadCredential %s is waiting for issuance", record.Name)}
	}
	ready := meta.FindStatusCondition(status.Conditions, workloadapi.ConditionReady)
	if ready == nil {
		return Pending{Reason: "Requested", Message: fmt.Sprintf("WorkloadCredential %s is waiting for issuance", record.Name)}
	}
	if ready.Status != metav1.ConditionTrue {
		return Pending{Reason: ready.Reason, Message: ready.Message}
	}
	return Issued{
		ID: status.CredentialID, URI: status.URI, SecretName: status.SecretName,
		Accepted: record.Spec.Binding != nil && equality.Semantic.DeepEqual(status.AcceptedBinding, record.Spec.Binding),
	}
}

func specFor(request Request) (workloadapi.WorkloadCredentialSpec, error) {
	if err := checkOwner(request.Owner); err != nil {
		return workloadapi.WorkloadCredentialSpec{}, err
	}
	if request.Subject.Name == "" {
		return workloadapi.WorkloadCredentialSpec{}, errors.New("a WorkloadCredential needs an Identity subject")
	}
	var spec workloadapi.WorkloadCredentialSpec
	spec.Subject.Identity = &workloadapi.IdentitySubject{Name: request.Subject.Name, UID: request.Subject.UID}
	switch binding := request.Binding.(type) {
	case nil:
	case Pod:
		spec.Binding = &workloadapi.Binding{PodUID: binding.UID}
		spec.Pod = &workloadapi.PodRef{Name: binding.Name, UID: binding.UID}
	case VMI:
		spec.Binding = &workloadapi.Binding{VMIUID: binding.UID}
		if binding.Launcher != nil {
			spec.Pod = &workloadapi.PodRef{Name: binding.Launcher.Name, UID: binding.Launcher.UID}
		}
	default:
		return workloadapi.WorkloadCredentialSpec{}, fmt.Errorf("unknown binding %T", request.Binding)
	}
	return spec, nil
}

func checkOwner(owner Owner) error {
	if owner.Namespace == "" || owner.Name == "" {
		return errors.New("a WorkloadCredential owner needs a record namespace and name")
	}
	if (owner.ExpectedPodUID == "") != (owner.ExpectedCredentialID == "") ||
		(owner.ExpectedPodUID != "" && owner.ExpectedUID == "") {
		return errors.New("an exact box revocation needs its registration UID, Pod UID, and credential ID")
	}
	switch holder := owner.Holder.(type) {
	case Sandbox:
		if holder.Name == "" || holder.UID == "" {
			return errors.New("a Sandbox holder needs the Sandbox's name and UID")
		}
	case Unowned:
		if len(holder.Labels) == 0 {
			return errors.New("an unowned record needs the labels that tell it from another's")
		}
		for _, label := range []string{UnownedLabel, sandboxapi.SandboxLabel, sandboxapi.SandboxUIDLabel} {
			if _, reserved := holder.Labels[label]; reserved {
				return fmt.Errorf("label %s is the requester's", label)
			}
		}
	default:
		return fmt.Errorf("unknown holder %T", owner.Holder)
	}
	return nil
}

// holds reports whether record is the one holder requested.
func holds(record *workloadapi.WorkloadCredential, holder Holder) bool {
	switch holder := holder.(type) {
	case Sandbox:
		sandbox := sandboxOf(record)
		return sandbox != nil && *sandbox == holder
	case Unowned:
		if len(record.OwnerReferences) != 0 || record.Labels[UnownedLabel] != "true" || record.Labels[sandboxapi.SandboxUIDLabel] != "" {
			return false
		}
		for key, value := range holder.Labels {
			if record.Labels[key] != value {
				return false
			}
		}
		return true
	default:
		panic(fmt.Sprintf("unknown holder %T", holder))
	}
}
