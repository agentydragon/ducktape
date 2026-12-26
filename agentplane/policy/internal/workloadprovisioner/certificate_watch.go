package workloadprovisioner

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	toolscache "k8s.io/client-go/tools/cache"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
)

// CertificateReadinessWatcher wakes the inventory driver when cert-manager reports that one of
// the issuer's workload Certificates became Ready. The inventory driver remains responsible for
// checking registration ownership and the issued Secret before it reports credentials as ready.
type CertificateReadinessWatcher struct {
	cache ctrlcache.Cache
	wake  chan<- struct{}
}

// NewCertificateReadinessWatcher watches only the Certificate kind already cached by the manager.
// wake should be buffered so informer callbacks can coalesce events without blocking.
func NewCertificateReadinessWatcher(kubeCache ctrlcache.Cache, wake chan<- struct{}) (*CertificateReadinessWatcher, error) {
	if kubeCache == nil || wake == nil || cap(wake) == 0 {
		return nil, errors.New("the workload Certificate readiness watcher requires a cache and a buffered wake channel")
	}
	return &CertificateReadinessWatcher{cache: kubeCache, wake: wake}, nil
}

func (*CertificateReadinessWatcher) NeedLeaderElection() bool { return false }

func (w *CertificateReadinessWatcher) Start(ctx context.Context) error {
	informer, err := w.cache.GetInformer(ctx, issuer.NewCertificate())
	if err != nil {
		return err
	}
	registration, err := informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if certificateReadinessEvent(nil, obj) {
				w.signal()
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if certificateReadinessEvent(oldObj, newObj) {
				w.signal()
			}
		},
	})
	if err != nil {
		return err
	}
	<-ctx.Done()
	return informer.RemoveEventHandler(registration)
}

func (w *CertificateReadinessWatcher) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func certificateReadinessEvent(oldObject, newObject interface{}) bool {
	oldReady := ownedReadyCertificate(oldObject)
	newReady := ownedReadyCertificate(newObject)
	return newReady && !oldReady
}

func ownedReadyCertificate(object interface{}) bool {
	certificate, ok := object.(*unstructured.Unstructured)
	if !ok {
		return false
	}
	if !certificate.GetDeletionTimestamp().IsZero() {
		return false
	}
	labels := certificate.GetLabels()
	if labels[issuer.RecordUIDLabel] == "" || labels[issuer.CredentialIDLabel] == "" {
		return false
	}
	return issuer.CertificateReady(certificate)
}
