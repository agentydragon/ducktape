package sandbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox/contract"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
)

// The labels of a box. The Action Service's Pod and pods/exec grants are namespace-wide and cannot say "only the
// boxes this Action made", so the boundary is here: every read, exec and delete selects on managedLabel and on the
// caller's exact Identity incarnation, and a Pod without those labels is not this surface's to act on.
const (
	labelPrefix      = "sandbox-actions.agentplane.allegedly.works/"
	managedLabel     = labelPrefix + "managed"
	identityLabel    = labelPrefix + "caller-identity"
	identityUIDLabel = labelPrefix + "caller-identity-uid"
	templateLabel    = labelPrefix + "template"
	nameLabel        = labelPrefix + "name"
	// credentialLabel is the credential ID a box was started with, which its record must still issue for the box to
	// be bound to it.
	credentialLabel           = labelPrefix + "credential"
	registrationUIDAnnotation = labelPrefix + "workload-credential-uid"
)

// defaultContainerAnnotation names the container `kubectl exec` runs in when none is named.
const defaultContainerAnnotation = "kubectl.kubernetes.io/default-container"

// egressSidecar is the egress sidecar's container, as agentplane/egress/sidecar_config.py names it.
const egressSidecar = "egress-sidecar"

// The box's SVID, mounted into its egress sidecar alone, where the command box templates' sidecar settings read it
// (cluster/cdk8s/agentplane/command_sandbox.py, `_SVID_DIR`).
const (
	svidVolume    = "workload-svid"
	svidMountPath = "/run/agentplane/workload-svid"
)

// defaultServiceAccount is the box's Kubernetes account. Its token automount is disabled, and templates may not
// project another ServiceAccount token.
const defaultServiceAccount = "default"

// Identity is an Identity incarnation of the policy namespace. Acting as it confers no authority over its boxes'
// lifecycle: nothing owns their records, so deleting the Identity revokes their credentials and deletes nothing. Its
// boxes run on the group namespace's default ServiceAccount, and a later Identity of the same name reaches none of
// them.
type Identity store.Identity

// UnavailableError is a request the inventory cannot carry out, in terms the caller can act on.
type UnavailableError struct {
	Message string
}

func (e *UnavailableError) Error() string { return e.Message }

// ForeignError is a Pod of the box's name that this surface did not create for the caller.
type ForeignError struct {
	Name string
}

func (e *ForeignError) Error() string {
	return fmt.Sprintf("a sandbox named %q exists and is not yours", e.Name)
}

// TemplateError is an offered template that exposes a ServiceAccount credential to the workload.
type TemplateError struct {
	Template string
	Problem  string
}

func (e *TemplateError) Error() string {
	return fmt.Sprintf("box template %q %s", e.Template, e.Problem)
}

// Info is the non-secret state of one box, as the API server reports its Pod.
type Info struct {
	Name     string `json:"name"`
	Template string `json:"template"`
	// Phase is absent until Kubernetes reports one. "Failed" is a box evicted from its node, which only dispose
	// and a new create recover.
	Phase *string `json:"phase"`
	// Reason and Message are the Pod's own, which Kubernetes sets when it stops the Pod: an evicted box's say what it
	// ran out of.
	Reason  *string `json:"reason"`
	Message *string `json:"message"`
	// Conditions are the Pod's, verbatim: "Ready" with status "True" is what exec requires, and until then that
	// condition says why.
	Conditions []Condition `json:"conditions"`
	CreatedAt  *time.Time  `json:"created_at"`
	NodeName   *string     `json:"node_name"`
	PodIPs     []string    `json:"pod_ips"`
}

// Condition is one condition of a box's Pod, as Kubernetes reports it.
type Condition struct {
	Type               string     `json:"type"`
	Status             string     `json:"status"`
	Reason             *string    `json:"reason"`
	Message            *string    `json:"message"`
	LastTransitionTime *time.Time `json:"last_transition_time"`
}

// Inventory is every box one sandbox group owns, keyed by the Identity that asked for it. A box is a plain Pod
// stamped from a PodTemplate the group offers, running on the namespace's default ServiceAccount. Each box has a
// workload registration in PolicyService of its own name, subject its Identity, bound to the box's Pod: its egress
// sidecar presents that SVID. A registration is no Kubernetes object for garbage collection to follow, so boxes are
// disposed explicitly. The Identity's record has no owner: the box lives until it is disposed of, and deleting the
// Identity only revokes its credential.
type Inventory struct {
	binding     catalog.PodBinding
	client      kubernetes.Interface
	exec        Exec
	credentials requester.Lifecycle
	// execGrace is how long an exec may run past its script's timeout, which `timeout` enforces in the container,
	// before this side stops waiting and reports that the script timed out.
	execGrace time.Duration
	// issuance is how long create waits for a box's credential before reporting that it is still being issued.
	issuance time.Duration
}

func NewInventory(binding catalog.PodBinding, client kubernetes.Interface, exec Exec, credentials requester.Lifecycle) *Inventory {
	return &Inventory{
		binding: binding, client: client, exec: exec, credentials: credentials,
		execGrace: 15 * time.Second, issuance: 30 * time.Second,
	}
}

// Template is the Pod an offered template gives each box, read now: the image pins move under a running service.
// Every caller may read all of it, which is why a template references Secrets and never carries one.
func (i *Inventory) Template(ctx context.Context, name string) (*corev1.PodTemplateSpec, error) {
	if _, offered := i.binding.Templates[name]; !offered {
		return nil, &UnavailableError{fmt.Sprintf("unknown template %q; this deployment offers %s", name,
			strings.Join(slices.Sorted(maps.Keys(i.binding.Templates)), ", "))}
	}
	template, err := i.client.CoreV1().PodTemplates(i.binding.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if err := checkTemplate(name, &template.Template); err != nil {
		return nil, err
	}
	return &template.Template, nil
}

func checkTemplate(name string, template *corev1.PodTemplateSpec) error {
	spec := template.Spec
	if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
		return &TemplateError{name, "must set automountServiceAccountToken: false"}
	}
	// The box's SVID is mounted where this service puts it and nowhere else, so a template cannot claim it for the
	// workload by naming its volume.
	reserved := func(mount corev1.VolumeMount) bool {
		return mount.Name == svidVolume || mount.MountPath == svidMountPath
	}
	if slices.ContainsFunc(spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == svidVolume }) ||
		slices.ContainsFunc(slices.Concat(spec.InitContainers, spec.Containers), func(container corev1.Container) bool {
			return slices.ContainsFunc(container.VolumeMounts, reserved)
		}) {
		return &TemplateError{name, fmt.Sprintf("defines the reserved SVID volume %q or mount %q", svidVolume, svidMountPath)}
	}
	for _, volume := range spec.Volumes {
		if volume.Projected != nil && slices.ContainsFunc(volume.Projected.Sources,
			func(source corev1.VolumeProjection) bool { return source.ServiceAccountToken != nil }) {
			return &TemplateError{name, fmt.Sprintf("projects a ServiceAccount token in volume %q", volume.Name)}
		}
	}
	return nil
}

// CheckTemplates reads every offered template once, when the service starts: one that is missing or exposes a
// credential to the workload is a deployment defect, and refusing to start names it where a caller would only meet
// it as a box that cannot be created.
func (i *Inventory) CheckTemplates(ctx context.Context) error {
	for _, name := range slices.Sorted(maps.Keys(i.binding.Templates)) {
		// The API server's errors name the template, as TemplateError does.
		if _, err := i.Template(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// objectName is a box's Pod's name: the same for the same Identity and name, so creating a box twice reaches the
// same Pod.
func objectName(caller Identity, name string) string {
	object := caller.Name + "-" + name
	return strings.TrimRight(object[:min(len(object), 63)], "-")
}

// callerLabels pin a box to the exact Identity incarnation whose delegation authorized it.
func callerLabels(caller Identity) map[string]string {
	return map[string]string{identityLabel: caller.Name, identityUIDLabel: caller.UID}
}

// callers reports whether a box's labels name the caller's exact Identity incarnation.
func callers(boxLabels map[string]string, caller Identity) bool {
	want := callerLabels(caller)
	for _, key := range []string{identityLabel, identityUIDLabel} {
		if boxLabels[key] != want[key] {
			return false
		}
	}
	return true
}

func boxLabels(caller Identity, name, template string) map[string]string {
	labels := map[string]string{managedLabel: "true", templateLabel: template, nameLabel: name}
	maps.Copy(labels, callerLabels(caller))
	return labels
}

// pod is the caller's box of that name, or nil. A same-named Pod this surface did not create for the caller is a
// ForeignError rather than adopted or reported absent.
func (i *Inventory) pod(ctx context.Context, caller Identity, name string) (*corev1.Pod, error) {
	pod, err := i.client.CoreV1().Pods(i.binding.Namespace).Get(ctx, objectName(caller, name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if pod.Labels[managedLabel] != "true" || !callers(pod.Labels, caller) {
		return nil, &ForeignError{name}
	}
	return pod, nil
}

// Create starts the caller's box if it has none by that name, and reports where it got to. It returns once the Pod
// exists rather than once it is ready: an image pull can outlast the Execution's lease, so waiting here would
// report an unknown outcome for a box that is fine. Get is how a caller follows one to ready. A new box waits for its
// credential first, which its Pod must name when it is created.
//
// An existing box of that name is returned as it stands, whatever template it was created from: deciding that its
// shape is wrong is the caller's, and Dispose is how it acts on that.
func (i *Inventory) Create(ctx context.Context, caller Identity, name, template string) (Info, error) {
	box, err := i.Template(ctx, template)
	if err != nil {
		return Info{}, err
	}
	existing, err := i.pod(ctx, caller, name)
	switch {
	case err != nil:
		return Info{}, err
	case existing == nil:
		if err := i.stamp(ctx, caller, name, template, box); err != nil {
			return Info{}, err
		}
	case existing.Labels[templateLabel] != template:
		slog.Info("sandbox exists from another template; returning it as it stands",
			"name", name, "template", existing.Labels[templateLabel])
	}
	pod, err := i.pod(ctx, caller, name)
	if err != nil {
		return Info{}, err
	}
	if pod == nil {
		return Info{}, &UnavailableError{fmt.Sprintf("sandbox %q disappeared as it was created", name)}
	}
	// Also a box another replica stamped and may not have lived to bind.
	if err := i.bind(ctx, caller, pod); err != nil {
		return Info{}, err
	}
	return info(pod), nil
}

// credentialOwner is the request for a box's credential, whose record takes the box's name and names the exact
// Identity incarnation. The box holds it by its caller, which tells it from a same-named successor's.
func credentialOwner(namespace string, caller Identity, name string) requester.Request {
	return requester.Request{
		Owner:   requester.Owner{Namespace: namespace, Name: objectName(caller, name), Holder: boxHolder(caller)},
		Subject: callerIdentity(caller),
	}
}

func callerIdentity(caller Identity) registration.Identity {
	return registration.Identity{Name: caller.Name, UID: types.UID(caller.UID)}
}

func boxHolder(caller Identity) registration.ActionBox {
	return registration.ActionBox{Caller: callerIdentity(caller)}
}

// issue waits until the box's record issues an unbound credential, the one a new Pod starts with: a record still
// bound to an earlier Pod of the name mints a fresh one. It reports false if a box of the name appeared meanwhile,
// another replica's, whose credential the next unbound request would revoke.
func (i *Inventory) issue(ctx context.Context, caller Identity, request requester.Request, name string) (requester.Issued, bool, error) {
	var issued requester.Issued
	var pending requester.Pending
	appeared := false
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, i.issuance, true, func(ctx context.Context) (bool, error) {
		switch pod, err := i.pod(ctx, caller, name); {
		case err != nil:
			return false, err
		case pod != nil:
			appeared = true
			return true, nil
		}
		credential, err := i.credentials.Ensure(ctx, request)
		if err != nil {
			return false, err
		}
		switch credential := credential.(type) {
		case requester.Issued:
			issued = credential
			return true, nil
		case requester.Pending:
			pending = credential
			return false, nil
		default:
			return false, fmt.Errorf("unknown credential %T", credential)
		}
	})
	if wait.Interrupted(err) && ctx.Err() == nil {
		return requester.Issued{}, false, &UnavailableError{fmt.Sprintf("the credential of sandbox %q is still being issued (%s: %s); create it again",
			name, pending.Reason, pending.Message)}
	}
	return issued, !appeared, err
}

func (i *Inventory) stamp(ctx context.Context, caller Identity, name, templateName string, template *corev1.PodTemplateSpec) error {
	request := credentialOwner(i.binding.Namespace, caller, name)
	issued, fresh, err := i.issue(ctx, caller, request, name)
	if err != nil || !fresh {
		return err
	}
	record, err := i.credentials.Inspect(ctx, request.Owner)
	if err != nil {
		return err
	}
	if record == nil || record.CredentialID != issued.ID {
		return &UnavailableError{fmt.Sprintf("the credential of sandbox %q changed as it was created; create it again", name)}
	}
	spec := *template.Spec.DeepCopy()
	spec.ServiceAccountName = defaultServiceAccount
	withCredential(&spec, issued.SecretName)
	podLabels := maps.Clone(template.Labels)
	if podLabels == nil {
		podLabels = map[string]string{}
	}
	maps.Copy(podLabels, boxLabels(caller, name, templateName))
	podLabels[credentialLabel] = issued.ID
	// The registration's exact UID keeps later bind and revoke requests fenced to the registration that stamped
	// this Pod.
	podAnnotations := maps.Clone(template.Annotations)
	if podAnnotations == nil {
		podAnnotations = make(map[string]string)
	}
	podAnnotations[registrationUIDAnnotation] = string(record.UID)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        objectName(caller, name),
			Labels:      podLabels,
			Annotations: podAnnotations,
		},
		// TODO(sandbox-lifetime): a forgotten box keeps its share of the namespace's quota until someone disposes of
		// it. Expire boxes nobody has exec'd into for a while. An Identity box's record left behind by a Pod
		// deleted out of band is not collected either, and blocks a same-named successor's create until it times out.
		Spec: spec,
	}
	_, err = i.client.CoreV1().Pods(i.binding.Namespace).Create(ctx, pod, metav1.CreateOptions{})
	var refusal apierrors.APIStatus
	if !errors.As(err, &refusal) {
		return err
	}
	switch status := refusal.Status(); status.Code {
	case 409:
		// Another replica stamped the same box; its Pod is as good as this one.
		return nil
	case 403, 422:
		return &UnavailableError{fmt.Sprintf("the API server refused sandbox %q (%d %s): %s", name, status.Code, status.Reason, status.Message)}
	}
	return err
}

// withCredential mounts the credential's Secret into the egress sidecar, which presents it; no other container sees
// it. A box without a sidecar has nothing that could present it.
func withCredential(spec *corev1.PodSpec, secretName string) {
	mount := corev1.VolumeMount{Name: svidVolume, MountPath: svidMountPath, ReadOnly: true}
	mounted := false
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for n := range containers {
			if containers[n].Name == egressSidecar {
				containers[n].VolumeMounts = append(containers[n].VolumeMounts, mount)
				mounted = true
			}
		}
	}
	if !mounted {
		return
	}
	// Readable by the sidecar's group, the Pod's fsGroup.
	mode := int32(0o440)
	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: svidVolume,
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName:  secretName,
			Items:       []corev1.KeyToPath{{Key: corev1.TLSCertKey, Path: corev1.TLSCertKey}, {Key: corev1.TLSPrivateKeyKey, Path: corev1.TLSPrivateKeyKey}},
			DefaultMode: &mode,
		}},
	})
}

// bind accepts pod as the incarnation of the credential it was started with: the first binding after a fresh ID
// accepts that ID. Only the record that owns the Pod, still issuing the Pod's credential and bound to no other Pod,
// is bound; binding one that has since rotated would accept an ID the Pod does not hold.
func (i *Inventory) bind(ctx context.Context, caller Identity, pod *corev1.Pod) error {
	request := credentialOwner(i.binding.Namespace, caller, pod.Labels[nameLabel])
	pin := i.boxRecordUID(pod)
	if pin == "" {
		return nil
	}
	request.Owner.ExpectedUID = pin
	record, err := i.credentials.Inspect(ctx, request.Owner)
	if err != nil {
		return err
	}
	if record == nil || record.CredentialID != pod.Labels[credentialLabel] ||
		(record.RequestedPodUID != "" && record.RequestedPodUID != pod.UID) {
		return nil
	}
	request.Binding = registration.Pod{Name: pod.Name, UID: pod.UID}
	request.ExpectedCredentialID = pod.Labels[credentialLabel]
	_, err = i.credentials.Ensure(ctx, request)
	if errors.Is(err, requester.ErrRecordChanged) {
		return nil
	}
	return err
}

// Get is the caller's box of that name.
func (i *Inventory) Get(ctx context.Context, caller Identity, name string) (Info, error) {
	pod, err := i.pod(ctx, caller, name)
	if err != nil {
		return Info{}, err
	}
	if pod == nil {
		return Info{}, &UnavailableError{fmt.Sprintf("no sandbox named %q; create it first", name)}
	}
	return info(pod), nil
}

// List is every box of the caller's.
func (i *Inventory) List(ctx context.Context, caller Identity) ([]Info, error) {
	selector := labels.Set{managedLabel: "true"}
	maps.Copy(selector, callerLabels(caller))
	pods, err := i.client.CoreV1().Pods(i.binding.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(selector).String(),
	})
	if err != nil {
		return nil, err
	}
	boxes := make([]Info, 0, len(pods.Items))
	for n := range pods.Items {
		// The selector cannot say that the other kind's labels are absent.
		if callers(pods.Items[n].Labels, caller) {
			boxes = append(boxes, info(&pods.Items[n]))
		}
	}
	return boxes, nil
}

// Box is one box and the Identity incarnation that created it.
type Box struct {
	Caller Identity
	Info
}

// Boxes is every box of every Identity, for the operator: Identity deletion deletes no box, so a box can outlive its
// caller. Dispose with a box's Caller acts on it as on any other. A box from before boxes were keyed by Identity is
// not listed.
func (i *Inventory) Boxes(ctx context.Context) ([]Box, error) {
	pods, err := i.client.CoreV1().Pods(i.binding.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(labels.Set{managedLabel: "true"}).String(),
	})
	if err != nil {
		return nil, err
	}
	boxes := make([]Box, 0, len(pods.Items))
	for n := range pods.Items {
		pod := &pods.Items[n]
		caller := Identity{Name: pod.Labels[identityLabel], UID: pod.Labels[identityUIDLabel]}
		if caller.Name != "" && caller.UID != "" {
			boxes = append(boxes, Box{Caller: caller, Info: info(pod)})
		}
	}
	return boxes, nil
}

// Changes signals, coalesced, each change to any box's Pod until ctx ends. It follows a watch of the Pods, which the
// API server ends from time to time, from a fresh list each time, and signals once that watch has started, since a
// change before then is not otherwise seen: a reader of Boxes after the first signal misses nothing.
func (i *Inventory) Changes(ctx context.Context) <-chan struct{} {
	changes := make(chan struct{}, 1)
	signal := func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}
	pods := i.client.CoreV1().Pods(i.binding.Namespace)
	selector := labels.SelectorFromSet(labels.Set{managedLabel: "true"}).String()
	go func() {
		_ = streaming.FollowSnapshots(ctx, func(ctx context.Context) (bool, error) {
			listed, err := pods.List(ctx, metav1.ListOptions{LabelSelector: selector})
			if err != nil {
				return false, err
			}
			watcher, err := pods.Watch(ctx, metav1.ListOptions{LabelSelector: selector, ResourceVersion: listed.ResourceVersion})
			if err != nil {
				return false, err
			}
			defer watcher.Stop()
			signal()
			for event := range watcher.ResultChan() {
				if event.Type == watch.Error {
					return true, apierrors.FromObject(event.Object)
				}
				signal()
			}
			return true, errors.New("the API server ended the watch")
		}, func(err error) {
			slog.Warn("box Pod watch ended; following it again", "namespace", i.binding.Namespace, "error", err)
		})
	}()
	return changes
}

// Dispose revokes the caller's box's credential and deletes the box; false when it had none to delete. The
// credential goes first, so the box's SVID stops authenticating before its Pod has stopped.
func (i *Inventory) Dispose(ctx context.Context, caller Identity, name string) (bool, error) {
	pod, err := i.pod(ctx, caller, name)
	if err != nil || pod == nil {
		return false, err
	}
	if err := i.revoke(ctx, caller, pod); err != nil {
		return false, err
	}
	err = i.client.CoreV1().Pods(i.binding.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if apierrors.IsConflict(err) {
		current, getErr := i.client.CoreV1().Pods(i.binding.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) || (getErr == nil && current.UID != pod.UID) {
			return false, nil
		}
		if getErr != nil {
			return false, getErr
		}
	}
	return err == nil, err
}

// revoke deletes the record pod runs under, if it still does: a record of the name that does not own pod is another
// box's.
func (i *Inventory) revoke(ctx context.Context, caller Identity, pod *corev1.Pod) error {
	pin := i.boxRecordUID(pod)
	if pin == "" {
		return nil
	}
	// Disposal may have waited while another replica or an out-of-band caller replaced the Pod.
	// Never touch a replacement's registration. If the old Pod is already gone, its pinned record
	// can still be revoked below before the UID-preconditioned Pod delete reports it gone.
	current, err := i.pod(ctx, caller, pod.Labels[nameLabel])
	if err != nil {
		return err
	}
	if current != nil && current.UID != pod.UID {
		return nil
	}
	owner := requester.Owner{
		Namespace: pod.Namespace, Name: pod.Name, ExpectedUID: pin,
		ExpectedPodUID: pod.UID, ExpectedCredentialID: pod.Labels[credentialLabel],
		Holder: boxHolder(caller),
	}
	record, err := i.credentials.Inspect(ctx, owner)
	if err != nil {
		return err
	}
	if record == nil {
		return nil
	}
	if !boxRecordMatches(record, owner, caller) {
		current, err := i.pod(ctx, caller, pod.Labels[nameLabel])
		if err != nil {
			return err
		}
		if current != nil && current.UID != pod.UID {
			return nil
		}
		return requester.ErrRecordChanged
	}
	if err := i.credentials.Revoke(ctx, owner); !errors.Is(err, requester.ErrRecordChanged) {
		return err
	}
	// A failed conditional delete can mean either a concurrent write on this registration or a
	// replacement. Never retry against a newly observed registration, and do not delete this Pod
	// while its still-current registration has moved to another credential or binding.
	record, err = i.credentials.Inspect(ctx, owner)
	if err != nil {
		return err
	}
	if record == nil {
		return nil
	}
	current, err = i.pod(ctx, caller, pod.Labels[nameLabel])
	if err != nil {
		return err
	}
	if current != nil && current.UID != pod.UID {
		return nil
	}
	return requester.ErrRecordChanged
}

func boxRecordMatches(record *requester.Snapshot, owner requester.Owner, caller Identity) bool {
	return record != nil && record.UID == owner.ExpectedUID && record.Subject == callerIdentity(caller) &&
		record.CredentialID == owner.ExpectedCredentialID &&
		(record.RequestedPodUID == "" || record.RequestedPodUID == owner.ExpectedPodUID)
}

// boxRecordUID is the registration the Pod was stamped for, or empty for a Pod that names none.
func (i *Inventory) boxRecordUID(pod *corev1.Pod) types.UID {
	value := pod.Annotations[registrationUIDAnnotation]
	if !canonicaluuid.Valid(value) {
		return ""
	}
	return types.UID(value)
}

// Run runs script in the caller's box, which must be ready. The caps are this group's at most: submission already
// refuses past them, and a request another replica admitted under other caps, across a settings roll, is still held
// to these.
func (i *Inventory) Run(ctx context.Context, caller Identity, name string, run Script) (ExecResult, error) {
	pod, err := i.pod(ctx, caller, name)
	if err != nil {
		return ExecResult{}, err
	}
	if pod == nil {
		return ExecResult{}, &UnavailableError{fmt.Sprintf("no sandbox named %q; create it first", name)}
	}
	ready := readiness(pod)
	if ready == nil || ready.Status != corev1.ConditionTrue {
		said := "Kubernetes has not said why"
		if ready != nil {
			said = cmp.Or(ready.Message, ready.Reason, said)
		}
		return ExecResult{}, &UnavailableError{fmt.Sprintf("sandbox %q is not ready (%s)", name, said)}
	}
	run.TimeoutSeconds = min(run.TimeoutSeconds, i.binding.MaxTimeoutSeconds)
	run.MaxOutputBytes = min(run.MaxOutputBytes, i.binding.MaxOutputBytes)
	return run.in(ctx, i.exec, types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}, workloadContainer(pod), i.execGrace)
}

func readiness(pod *corev1.Pod) *corev1.PodCondition {
	for n := range pod.Status.Conditions {
		if pod.Status.Conditions[n].Type == contract.ReadyCondition {
			return &pod.Status.Conditions[n]
		}
	}
	return nil
}

// workloadContainer is the container commands run in, by the rule `kubectl exec` follows: the one the Pod names as
// its default, else its first.
func workloadContainer(pod *corev1.Pod) string {
	if container := pod.Annotations[defaultContainerAnnotation]; container != "" {
		return container
	}
	return pod.Spec.Containers[0].Name
}

func info(pod *corev1.Pod) Info {
	conditions := make([]Condition, len(pod.Status.Conditions))
	for n, condition := range pod.Status.Conditions {
		conditions[n] = Condition{
			Type:               string(condition.Type),
			Status:             string(condition.Status),
			Reason:             optional(condition.Reason),
			Message:            optional(condition.Message),
			LastTransitionTime: optionalTime(condition.LastTransitionTime),
		}
	}
	addresses := make([]string, len(pod.Status.PodIPs))
	for n, address := range pod.Status.PodIPs {
		addresses[n] = address.IP
	}
	return Info{
		Name:       pod.Labels[nameLabel],
		Template:   pod.Labels[templateLabel],
		Phase:      optional(string(pod.Status.Phase)),
		Reason:     optional(pod.Status.Reason),
		Message:    optional(pod.Status.Message),
		Conditions: conditions,
		CreatedAt:  optionalTime(pod.CreationTimestamp),
		NodeName:   optional(pod.Spec.NodeName),
		PodIPs:     addresses,
	}
}

// optional is s, or nil for the empty string a Kubernetes field holds when it is not set.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// optionalTime is t in UTC, as the API server wrote it, or nil when it is not set.
func optionalTime(t metav1.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return new(t.UTC())
}
