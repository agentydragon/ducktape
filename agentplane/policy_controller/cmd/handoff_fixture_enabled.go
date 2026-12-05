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
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

const fixtureFenceDenial = "ValidatingAdmissionPolicy 'agentplane-workload-registration-fence' with binding " +
	"'agentplane-workload-registration-fence' denied request: Native workload registrations are frozen for the authority handoff."

// This binary is available only to the disposable k3s test. The normal production image links
// neither the import command nor this authority selector.
func enableHandoffFixture(service *policyrpc.Service) { service.EnableWorkloadAuthoritySelection() }

// Use the same manager lease for both issuers and the authority row to select exactly one.
func configureHandoffFixtureIssuer(cfg config, mgr manager.Manager, r *issuer.Reconciler, store *identitystore.Store, interval time.Duration) error {
	if !slices.Equal(cfg.WorkloadNamespaces, []string{"systest"}) {
		return errors.New("fixture handoff requires only the systest workload namespace")
	}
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
	open := func(ctx context.Context) (workloadprovisioner.AuthorityRecords, error) {
		records, err := policyrpc.OpenPostgresIssuerRecords(ctx, store)
		if errors.Is(err, identitystore.ErrRegistrationFenced) {
			return nil, nil
		}
		return records, err
	}
	worker, err := workloadprovisioner.NewDriver(open, interval, nil, cfg.WorkloadNamespaces, mgr.GetClient(), mgr.GetAPIReader(), cfg.WorkloadIssuer)
	if err != nil {
		return err
	}
	return mgr.Add(worker)
}

func runHandoffFixtureCommand(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "--fixture-import-workload-registrations", "--fixture-transfer-workload-certificate":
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
	return true, transferFixtureCertificate(cfg, args[1], args[2])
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
	if err := workloadapi.AddToScheme(scheme); err != nil {
		return nil, err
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

// Native retirement is explicit even though issuance now runs continuously. Transfer only
// metadata for the imported Certificate, whose original registration remains fenced.
func transferFixtureCertificate(cfg config, namespace, name string) error {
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
		!equality.Semantic.DeepEqual(record.Spec.Binding, record.Status.AcceptedBinding) ||
		!meta.IsStatusConditionTrue(record.Status.Conditions, workloadapi.ConditionReady) {
		return errors.New("fixture Certificate requires a ready, accepted database registration")
	}
	var native workloadapi.WorkloadCredential
	if err := objects.Get(ctx, key, &native); err != nil {
		return err
	}
	if native.UID != record.UID || !native.DeletionTimestamp.IsZero() ||
		!equality.Semantic.DeepEqual(native.Spec, record.Spec) ||
		!equality.Semantic.DeepEqual(native.Status.AcceptedBinding, record.Status.AcceptedBinding) ||
		native.Status.CredentialID != record.Status.CredentialID || native.Status.URI != record.Status.URI ||
		native.Status.SecretName != record.Status.SecretName {
		return errors.New("native registration no longer matches the database snapshot")
	}
	if err := records.WithAuthority(ctx, func() error {
		return issuer.HandoffCertificateOwner(ctx, objects, record, cfg.WorkloadIssuer)
	}); err != nil {
		return err
	}
	fmt.Printf("transferred %s\n", record.UID)
	return nil
}
