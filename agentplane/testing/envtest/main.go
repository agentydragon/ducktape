package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func main() {
	if err := run(); err != nil {
		log.Printf("envtest server: %v", err)
		os.Exit(1)
	}
}

func run() (resultErr error) {
	flags := flag.NewFlagSet("envtest", flag.ContinueOnError)
	assets := flags.String("assets", "", "directory containing kube-apiserver, etcd, and kubectl")
	kubeconfig := flags.String("kubeconfig", "", "path to create the kubeconfig after the API server is ready")
	if err := flags.Parse(os.Args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *assets == "" {
		return fmt.Errorf("--assets is required")
	}
	if *kubeconfig == "" {
		return fmt.Errorf("--kubeconfig is required")
	}
	if err := os.Setenv("KUBEBUILDER_ASSETS", *assets); err != nil {
		return fmt.Errorf("set pinned envtest asset directory: %w", err)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	// etcd's data lives on tmpfs. Even with envtest's --unsafe-no-fsync, etcd's writes wait out the
	// executor disk's multi-second write stalls on RBE, and a controller whose Lease renewal outlasts
	// its renew deadline exits.
	etcdData, err := os.MkdirTemp("/dev/shm", "agentplane-envtest-etcd-")
	if err != nil {
		return fmt.Errorf("create etcd data directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(etcdData); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove etcd data directory: %w", err))
		}
	}()

	environment := &envtest.Environment{
		ControlPlane:             envtest.ControlPlane{Etcd: &envtest.Etcd{DataDir: etcdData}},
		BinaryAssetsDirectory:    *assets,
		DownloadBinaryAssets:     false,
		AttachControlPlaneOutput: true,
		UseExistingCluster:       new(false),
	}
	if _, err := environment.Start(); err != nil {
		if stopErr := environment.Stop(); stopErr != nil {
			return errors.Join(fmt.Errorf("start envtest control plane: %w", err), fmt.Errorf("stop partially started control plane: %w", stopErr))
		}
		return fmt.Errorf("start envtest control plane: %w", err)
	}
	defer func() {
		if err := environment.Stop(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("stop envtest control plane: %w", err))
		}
	}()

	if ctx.Err() != nil {
		return nil
	}
	if err := writeKubeConfig(*kubeconfig, environment.KubeConfig); err != nil {
		return fmt.Errorf("write ready envtest kubeconfig: %w", err)
	}

	<-ctx.Done()
	return nil
}

func writeKubeConfig(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".envtest-kubeconfig-*")
	if err != nil {
		return fmt.Errorf("create temporary kubeconfig: %w", err)
	}
	temporaryPath := file.Name()
	defer os.Remove(temporaryPath)

	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write temporary kubeconfig: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync temporary kubeconfig: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temporary kubeconfig: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("publish kubeconfig atomically: %w", err)
	}
	return nil
}
