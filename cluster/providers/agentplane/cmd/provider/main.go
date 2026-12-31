package main

import (
	"log/slog"
	"os"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/identity"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/policy"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/policyservice"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/storagepool"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/volume"
	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctrl.SetLogger(logr.FromSlogHandler(log.Handler()))
	if err := run(); err != nil {
		log.Error("provider stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	settings, err := policyservice.Load()
	if err != nil {
		return err
	}
	policyService := settings.GetPolicyService()
	connection, err := policyservice.Dial(policyService.GetTarget(), policyService.GetTls())
	if err != nil {
		return err
	}
	defer connection.Close()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: ":8080"},
		HealthProbeBindAddress: ":8081",
	})
	if err != nil {
		return err
	}
	service := policypb.NewPolicyServiceClient(connection)
	if err := identity.Setup(mgr, service); err != nil {
		return err
	}
	if err := policy.Setup(mgr, service); err != nil {
		return err
	}
	if settings.GetStandingWorkloadRegistrations() {
		if err := policy.SetupStandingWorkloads(mgr, service); err != nil {
			return err
		}
	}
	if environmentService := settings.GetEnvironmentService(); environmentService != nil {
		environments, err := policyservice.Dial(environmentService.GetTarget(), environmentService.GetTls())
		if err != nil {
			return err
		}
		defer environments.Close()
		environmentClient := environmentpb.NewEnvironmentServiceClient(environments)
		if err := volume.Setup(mgr, environmentClient); err != nil {
			return err
		}
		if settings.GetStoragePools() {
			if err := storagepool.Setup(mgr, environmentClient); err != nil {
				return err
			}
		}
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}
