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
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

func runHandoffFixtureCommand(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "--fixture-import-workload-registrations" {
		return false, nil
	}
	if len(args) != 3 || args[1] == "" || args[2] == "" {
		return true, errors.New("expected exactly a fixture namespace and a live Sandbox probe name")
	}
	cfg, err := loadConfig()
	if err != nil {
		return true, err
	}
	return true, importFixtureRegistrations(cfg, args[1], args[2])
}

func importFixtureRegistrations(cfg config, namespace, name string) error {
	if namespace != "systest" || !slices.Equal(cfg.WorkloadNamespaces, []string{namespace}) {
		return errors.New("fixture import requires exactly one configured workload namespace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	kube, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	if err := workloadapi.AddToScheme(scheme); err != nil {
		return err
	}
	objects, err := client.New(kube, client.Options{Scheme: scheme})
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
