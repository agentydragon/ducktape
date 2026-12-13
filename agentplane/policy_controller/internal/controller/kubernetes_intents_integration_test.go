package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var errTargetUnavailable = errors.New("target unavailable")

type unavailableReader struct{ client.Reader }

func (unavailableReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errTargetUnavailable
}

func (unavailableReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errTargetUnavailable
}

type blockedReader struct {
	client.Reader
	started chan struct{}
	once    sync.Once
}

func (b *blockedReader) Get(ctx context.Context, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return ctx.Err()
}

func TestKubernetesIntentsRetryRevocationAndExpiry(t *testing.T) {
	ctx := t.Context()
	kube := kubeapiserver.StartForTest(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	api, err := client.New(kube.Config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	const policyNS = "policy"
	const accountsNS = "accounts"
	r := &Reconciler{
		Client: api, APIReader: api, Policies: store, PolicyNamespace: policyNS,
		AccountsNamespace: accountsNS, PolicySweepInterval: 5 * time.Second,
	}
	target := kubeapiserver.NewTestClient(t, api)
	for _, name := range []string{accountsNS, policyNS} {
		target.Create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	}
	target.Create(&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "read"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"list"},
	}}})

	recordMeta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: policyNS, Name: name, UID: types.UID(uuid.NewString()), Generation: 1}
	}
	account := &policyapi.ManagedServiceAccount{ObjectMeta: recordMeta("dynamic")}
	grant := &policyapi.ServiceAccountGrant{ObjectMeta: recordMeta("grant"), Spec: policyapi.ServiceAccountGrantSpec{
		ServiceAccount: policyapi.ServiceAccountTarget{Namespace: accountsNS, Name: account.Name},
	}}
	set := &policyapi.KubernetesRoleSet{ObjectMeta: recordMeta("reader"), Spec: policyapi.KubernetesRoleSetSpec{
		Rules: []policyapi.KubernetesRule{
			{Type: "role_binding", Role: &policyapi.RoleRef{Kind: "ClusterRole", Name: "read"}, Namespaces: []string{accountsNS}},
			{Type: "cluster_role_binding", ClusterRole: "read"},
		},
	}}
	insert := func(kind identitystore.PolicyKind, object metav1.Object) {
		t.Helper()
		data, err := json.Marshal(object)
		if err == nil {
			err = store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
				return tx.Insert(&identitystore.PolicyRecord{
					Kind: kind, Name: object.GetName(),
					UID: uuid.MustParse(string(object.GetUID())), Object: data,
				})
			})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(identitystore.Account, account)
	insert(identitystore.RoleSet, set)
	grant.Spec.RoleSetRefs = []policyapi.SetReference{{Name: set.Name, UID: string(set.UID)}}
	insert(identitystore.Grant, grant)
	now := time.Now()
	sweep := func() error {
		// Use a new worker on each pass, including retries, with no in-memory cleanup state.
		return (kubernetesIntentWorker{r}).reconcileTargets(ctx)
	}
	mustSweep := func() {
		t.Helper()
		if err := sweep(); err != nil {
			t.Fatal(err)
		}
	}
	useName := identitystore.AccountCredentialName(account.Name)
	// A separately owned credential must not be adopted or overwrite the generated policy.
	foreign := &egressapi.EgressCredential{ObjectMeta: recordMeta(useName)}
	insert(identitystore.Credential, foreign)
	if err := sweep(); err == nil || !strings.Contains(err.Error(), "not exclusively owned") {
		t.Fatalf("expected a foreign credential collision, got %v", err)
	}
	if _, err := store.Policy(ctx, identitystore.Set, useName); !errors.Is(err, identitystore.ErrPolicyNotFound) {
		t.Fatalf("collision published a policy set: %v", err)
	}
	if err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Credential, useName)
		if err != nil {
			return err
		}
		if record.UID.String() != string(foreign.UID) {
			return errors.New("foreign definition was overwritten")
		}
		return tx.Delete(record)
	}); err != nil {
		t.Fatal(err)
	}
	mustSweep()
	var sa corev1.ServiceAccount
	target.Get(accountsNS, account.Name, &sa)
	var credential egressapi.EgressCredential
	credentialRecord, err := store.Policy(ctx, identitystore.Credential, useName)
	if err != nil {
		t.Fatal(err)
	}
	if err := credentialRecord.Decode(&credential); err != nil {
		t.Fatal(err)
	}
	var useSet policyapi.PolicySet
	if err := r.readSet(ctx, client.ObjectKey{Namespace: policyNS, Name: useName}, &useSet); err != nil {
		t.Fatal(err)
	}
	if !r.ownsAccount(&sa, account) || !identitystore.OwnsAccountUse(&credential, account) || len(credential.OwnerReferences) != 1 ||
		len(useSet.Spec.Rules) != 1 || useSet.Spec.Rules[0].CredentialRef.Name != useName ||
		useSet.Spec.Rules[0].CredentialRef.UID != credentialRecord.UID.String() {
		t.Fatalf("managed account effects do not reference the requested incarnation")
	}
	bindings, err := r.natives(ctx, grantOwner, grant.Name)
	if err != nil || len(bindings) != 2 {
		t.Fatalf("want both bindings, got %d: %v", len(bindings), err)
	}
	source := credential.Spec.Source.KubernetesServiceAccount
	if source == nil || source.Namespace != accountsNS || source.Name != account.Name {
		t.Fatalf("managed definition points at the wrong account")
	}
	impersonating := rest.CopyConfig(kube.Config)
	impersonating.Impersonate.UserName = "system:serviceaccount:" + source.Namespace + ":" + source.Name
	standIn, err := client.New(impersonating, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	if err := standIn.List(ctx, &corev1.ConfigMapList{}, client.InNamespace(accountsNS)); err != nil {
		t.Fatalf("managed credential's account could not exercise granted access: %v", err)
	}

	var finalized client.Object
	for _, binding := range bindings {
		ref, subjects := nativeRoleAndSubjects(binding)
		if ref.Name != "read" || ref.Kind != "ClusterRole" || len(subjects) != 1 ||
			subjects[0] != (rbacv1.Subject{Kind: "ServiceAccount", Namespace: accountsNS, Name: account.Name}) {
			t.Fatalf("unexpected RBAC: %v, %v", ref, subjects)
		}
		if binding.GetNamespace() != "" {
			finalized = binding
		}
	}
	if finalized == nil {
		t.Fatal("missing namespaced binding")
	}
	finalized.SetFinalizers([]string{"test.example/hold"})
	target.Update(finalized)

	read := func(kind identitystore.PolicyKind, obj metav1.Object) identitystore.PolicyRecord {
		t.Helper()
		record, err := store.Policy(ctx, kind, obj.GetName())
		if err == nil {
			err = record.Decode(obj)
		}
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	edit := func(kind identitystore.PolicyKind, obj metav1.Object, change func()) {
		t.Helper()
		record := read(kind, obj)
		change()
		if err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
			return updatePolicyObject(tx, &record, obj)
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertGone := func(kind identitystore.PolicyKind, name string) {
		t.Helper()
		if _, err := store.Policy(ctx, kind, name); !errors.Is(err, identitystore.ErrPolicyNotFound) {
			t.Fatalf("%s %q: expected confirmed removal, got %v", kind, name, err)
		}
	}

	// A role-set deletion revokes both scopes. The row remains while a binding finalizer
	// delays actual removal, even after Kubernetes accepts DELETE.
	edit(identitystore.RoleSet, set, func() { set.SetDeletionTimestamp(&metav1.Time{Time: now}) })
	r.APIReader = unavailableReader{api}
	if err := sweep(); !errors.Is(err, errTargetUnavailable) {
		t.Fatalf("want target outage, got %v", err)
	}
	read(identitystore.RoleSet, set)
	r.APIReader = api
	mustSweep()
	read(identitystore.RoleSet, set)
	target.Get(finalized.GetNamespace(), finalized.GetName(), finalized)
	if finalized.GetDeletionTimestamp().IsZero() {
		t.Fatal("binding DELETE was not requested")
	}
	finalized.SetFinalizers(nil)
	target.Update(finalized)
	mustSweep()
	assertGone(identitystore.RoleSet, set.Name)

	// Re-create the role set, then expire the grant and account while the target is down.
	set.ObjectMeta = recordMeta(set.Name)
	insert(identitystore.RoleSet, set)
	mustSweep()
	if got, err := r.natives(ctx, grantOwner, grant.Name); err != nil || len(got) != 0 {
		t.Fatalf("same-name replacement inherited access: %d bindings, %v", len(got), err)
	}
	edit(identitystore.Grant, grant, func() {
		grant.Spec.RoleSets = []string{set.Name}
		grant.Spec.RoleSetUIDs = map[string]string{set.Name: string(set.UID)}
		grant.Spec.RoleSetRefs = nil
	})
	mustSweep()
	if got, err := r.natives(ctx, grantOwner, grant.Name); err != nil || len(got) != 0 {
		t.Fatalf("legacy map granted access: %d bindings, %v", len(got), err)
	}
	edit(identitystore.Grant, grant, func() {
		grant.Spec.RoleSetRefs = []policyapi.SetReference{{Name: set.Name, UID: string(set.UID)}}
	})
	mustSweep()
	if got, err := r.natives(ctx, grantOwner, grant.Name); err != nil || len(got) != 2 {
		t.Fatalf("explicit rebind did not restore both scopes: %d bindings, %v", len(got), err)
	}
	blocked := &blockedReader{Reader: api, started: make(chan struct{})}
	r.APIReader = blocked
	workerCtx, stopWorker := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- (kubernetesIntentWorker{r}).Start(workerCtx) }()
	workerStopped := false
	defer func() {
		stopWorker()
		if !workerStopped {
			<-done
		}
	}()
	select {
	case <-blocked.started:
	case <-time.After(time.Second):
		t.Fatal("target worker did not enter a request")
	}
	past := metav1.NewTime(now.Add(-time.Minute))
	edit(identitystore.Grant, grant, func() { grant.Spec.ExpiresAt = &past })
	edit(identitystore.Account, account, func() { account.Spec.ExpiresAt = &past })
	// Both deadlines must be persisted before the first target request returns.
	deadline := time.Now().Add(2 * time.Second)
	for {
		read(identitystore.Grant, grant)
		read(identitystore.Account, account)
		if grant.DeletionTimestamp != nil && account.DeletionTimestamp != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("target request blocked expiry in PostgreSQL")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopWorker()
	err = <-done
	workerStopped = true
	if err != nil {
		t.Fatal(err)
	}

	r.APIReader = unavailableReader{api}
	if err := sweep(); !errors.Is(err, errTargetUnavailable) {
		t.Fatalf("want failed cleanup, got %v", err)
	}
	read(identitystore.Account, account)
	read(identitystore.Grant, grant)
	assertGone(identitystore.Set, useName)
	target.Get(accountsNS, sa.Name, &sa)
	assertGone(identitystore.Credential, useName)

	r.APIReader = api
	mustSweep()
	mustSweep()
	assertGone(identitystore.Account, account.Name)
	assertGone(identitystore.Grant, grant.Name)
	for _, obj := range []client.Object{&sa} {
		if err := api.Get(ctx, client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
			t.Fatalf("%T %s still exists: %v", obj, obj.GetName(), err)
		}
	}
	if err := standIn.List(ctx, &corev1.ConfigMapList{}, client.InNamespace(accountsNS)); !apierrors.IsForbidden(err) {
		t.Fatalf("expired account retained access: %v", err)
	}
	if bindings, err := r.natives(ctx, grantOwner, grant.Name); err != nil || len(bindings) != 0 {
		t.Fatalf("expired grant left native RBAC: %v, %v", bindings, err)
	}
}
