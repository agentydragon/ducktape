//go:build workload_handoff_fixture

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/workloadprovisioner"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const fixtureFenceDenial = "ValidatingAdmissionPolicy 'agentplane-workload-registration-fence' with binding " +
	"'agentplane-workload-registration-fence' denied request: Native workload registrations are frozen for the authority handoff."

// This binary is available only to the disposable k3s test. The normal production image links
// neither the import command nor this authority selector.
func enableHandoffFixture(service *policyrpc.Service) { service.EnableWorkloadAuthoritySelection() }

// Pin a native reconcile to the native epoch, including Certificate writes and cleanup.
func configureHandoffFixtureIssuer(r *issuer.Reconciler, store *identitystore.Store) {
	r.NativeAuthority = func(ctx context.Context, run func() error) error {
		authority, err := store.RegistrationAuthority(ctx)
		if err != nil {
			return err
		}
		if authority.Phase != "kubernetes" {
			return nil
		}
		err = store.WithNativeWorkloadAuthority(ctx, authority.Epoch, run)
		if errors.Is(err, identitystore.ErrRegistrationFenced) {
			return nil
		}
		return err
	}
}

func runHandoffFixtureCommand(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "--fixture-import-workload-registrations", "--fixture-transfer-workload-certificate", "--fixture-reconcile-workload-certificates":
	default:
		return false, nil
	}
	if len(args) != 3 || args[1] == "" || args[2] == "" {
		return true, errors.New("expected exactly a fixture namespace and a live Sandbox probe name")
	}
	cfg, err := loadConfig()
	if err != nil {
		return true, err
	}
	if args[0] == "--fixture-import-workload-registrations" {
		return true, importFixtureRegistrations(cfg, args[1], args[2])
	}
	return true, fixturePostgresCertificates(cfg, args[1], args[2], args[0] == "--fixture-transfer-workload-certificate")
}

func fixtureWorkloadClient(cfg config, namespace string) (client.Client, error) {
	if namespace != "systest" || !slices.Equal(cfg.WorkloadNamespaces, []string{namespace}) {
		return nil, errors.New("fixture handoff requires exactly one configured workload namespace")
	}
	kube, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{workloadapi.AddToScheme, corev1.AddToScheme} {
		if err := register(scheme); err != nil {
			return nil, err
		}
	}
	return client.New(kube, client.Options{Scheme: scheme})
}

func importFixtureRegistrations(cfg config, namespace, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	objects, err := fixtureWorkloadClient(cfg, namespace)
	if err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: namespace, Name: name}
	var probe workloadapi.WorkloadCredential
	if err := objects.Get(ctx, key, &probe); err != nil {
		return err
	}
	if probe.Status.CredentialID == "" || !probe.DeletionTimestamp.IsZero() {
		return errors.New("fixture continuity probe has no live issued credential")
	}
	desired := probe.DeepCopy()
	if desired.Annotations == nil {
		desired.Annotations = map[string]string{}
	}
	desired.Annotations["agentplane.allegedly.works/handoff-fence-probe"] = "dry-run"
	err = objects.Patch(ctx, desired, client.MergeFrom(&probe), client.DryRunAll)
	// A validation with no explicit reason defaults to Invalid. Authorization failures
	// can also be Forbidden, so require the exact policy and binding denial in both cases.
	if (!apierrors.IsForbidden(err) && !apierrors.IsInvalid(err)) || !strings.Contains(err.Error(), fixtureFenceDenial) {
		return fmt.Errorf("fixture handoff did not observe its admission fence: %v", err)
	}
	var snapshot workloadapi.WorkloadCredentialList
	if err := objects.List(ctx, &snapshot, client.InNamespace(namespace)); err != nil {
		return err
	}
	records := make([]*workloadapi.WorkloadCredential, 0, len(snapshot.Items))
	probePresent := false
	for i := range snapshot.Items {
		record := &snapshot.Items[i]
		records = append(records, record)
		if record.Name == name && record.UID == probe.UID && record.Status.CredentialID == probe.Status.CredentialID {
			probePresent = true
		}
	}
	if !probePresent || snapshot.ResourceVersion == "" || snapshot.Continue != "" {
		return errors.New("fixture snapshot was incomplete or lost the live continuity probe")
	}
	store, err := identitystore.Open(ctx, cfg.DatabaseURL, cfg.DatabaseMaxConnections)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, snapshot.ResourceVersion, records); err != nil {
		return err
	}
	phase, err := store.RegistrationAuthority(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("%s epoch=%d\n", phase.Phase, phase.Epoch)
	return nil
}

// The cold fixture runs a single replacement provisioner pass at a time. A successful
// transfer requires a PostgreSQL snapshot matching the live native owner. The native
// issuer was already fenced by the import transaction and cannot run after it.
func fixturePostgresCertificates(cfg config, namespace, name string, transfer bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	objects, err := fixtureWorkloadClient(cfg, namespace)
	if err != nil {
		return err
	}
	store, err := identitystore.Open(ctx, cfg.DatabaseURL, cfg.DatabaseMaxConnections)
	if err != nil {
		return err
	}
	defer store.Close()
	records, err := policyrpc.OpenPostgresIssuerRecords(ctx, store)
	if err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: namespace, Name: name}
	record, err := records.Get(ctx, key)
	if err != nil {
		return err
	}
	if record.Status.CredentialID == "" || record.Spec.Binding == nil ||
		!equality.Semantic.DeepEqual(record.Spec.Binding, record.Status.AcceptedBinding) {
		return errors.New("fixture Certificate requires a live accepted database registration")
	}
	if transfer {
		var native workloadapi.WorkloadCredential
		if err := objects.Get(ctx, key, &native); err != nil {
			return err
		}
		if native.UID != record.UID || !native.DeletionTimestamp.IsZero() ||
			!equality.Semantic.DeepEqual(native.Spec, record.Spec) || !equality.Semantic.DeepEqual(native.Status, record.Status) {
			return errors.New("native registration no longer matches the database snapshot")
		}
	}
	if err := workloadprovisioner.ReconcileOnce(ctx, records, []string{namespace}, objects, objects, cfg.WorkloadIssuer); err != nil {
		return err
	}
	reconciled, err := records.Get(ctx, key)
	if err != nil {
		return err
	}
	if reconciled.UID != record.UID || reconciled.Status.CredentialID != record.Status.CredentialID ||
		reconciled.Status.SecretName != record.Status.SecretName || reconciled.Status.URI != record.Status.URI ||
		!meta.IsStatusConditionTrue(reconciled.Status.Conditions, "Ready") {
		return errors.New("replacement issuer did not reconcile the same Certificate as ready")
	}
	if transfer {
		if err := issuer.HandoffCertificateOwner(ctx, objects, record, cfg.WorkloadIssuer); err != nil {
			return err
		}
		fmt.Printf("transferred %s\n", record.UID)
	}
	return nil
}
