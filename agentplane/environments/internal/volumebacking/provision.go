package volumebacking

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const provisionAnnotation = "agentplane.allegedly.works/volume-provision-id"

// Provision may recover an unconfirmed create only from our original allocation.
// Read directly from the API server: a cached object could already be gone.
func Provision(ctx context.Context, rows *recordstore.Store, reader client.Reader, writer client.Writer, namespace string, v recordstore.Volume) (*recordstore.ClaimPin, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return rows.EnsureClaim(ctx, v.UID, func(token uuid.UUID) (recordstore.ClaimPin, error) {
		mode := corev1.PersistentVolumeFilesystem
		if v.Layout.Type == templatespec.BlockFilesystem {
			mode = corev1.PersistentVolumeBlock
		}
		pvc := provisionedPVC(namespace, "volume-"+v.UID.String(), token.String(), v.StorageClass, v.CapacityBytes, mode)
		pvc, err := createOrRecover(ctx, reader, writer, pvc)
		if err != nil {
			return recordstore.ClaimPin{}, err
		}
		return recordstore.ClaimPin{Namespace: namespace, Name: pvc.Name, UID: string(pvc.UID)}, nil
	})
}
