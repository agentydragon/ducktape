package controlplane

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Shadow audits workload intent without starting the manager, serving the
// Environment API, competing for a Lease or connecting to a Runtime.
func Shadow(ctx context.Context, namespace string, interval time.Duration, pageSize int32) error {
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	kubeVirt, err := servesKubeVirt(cfg)
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := kubevirtv1.AddToScheme(scheme); err != nil {
		return err
	}
	reader, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	rows, err := recordstore.OpenSnapshotReader(ctx, os.Getenv(databaseURLEnv))
	if err != nil {
		return err
	}
	defer rows.Close()
	for {
		err := scan(ctx, rows, reader, namespace, int64(pageSize), kubeVirt)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "Environment shadow scan incomplete", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

func scan(ctx context.Context, rows recordstore.SnapshotReader, reader client.Reader, namespace string, limit int64, kubeVirt bool) error {
	var after string
	var checked, incomplete int
	for {
		items, next, err := rows.List(ctx, namespace, after, limit)
		if err != nil {
			return err
		}
		for i := range items {
			sb := &items[i]
			decision, err := sandboxcontroller.ShadowWorkload(ctx, reader, rows, sb, kubeVirt)
			log := slog.With("environment_uid", sb.UID, "revision", sb.ResourceVersion)
			if err != nil {
				incomplete++
				log.WarnContext(ctx, "Environment shadow observation failed", "error", err)
				continue
			}
			checked++
			log.InfoContext(ctx, "Environment shadow workload", "decision", decision)
		}
		if next == "" {
			break
		}
		after = next
	}
	if incomplete != 0 {
		return fmt.Errorf("%d failed observations, %d checked", incomplete, checked)
	}
	slog.InfoContext(ctx, "Environment shadow scan complete", "checked", checked)
	return nil
}
