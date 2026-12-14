package volumebacking

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "volume-" + v.UID.String(), Namespace: namespace, Annotations: map[string]string{provisionAnnotation: token.String()}}, Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &v.StorageClass, VolumeMode: &mode, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *resource.NewQuantity(v.CapacityBytes, resource.BinarySI)}},
		}}
		key := client.ObjectKeyFromObject(pvc)
		err := writer.Create(ctx, pvc)
		if apierrors.IsAlreadyExists(err) {
			pvc = &corev1.PersistentVolumeClaim{}
			err = reader.Get(ctx, key, pvc)
		}
		if err != nil {
			return recordstore.ClaimPin{}, err
		}
		spec := pvc.Spec
		if pvc.UID == "" || client.ObjectKeyFromObject(pvc) != key || !pvc.DeletionTimestamp.IsZero() || len(pvc.OwnerReferences) != 0 ||
			pvc.Annotations[provisionAnnotation] != token.String() || spec.StorageClassName == nil || *spec.StorageClassName != v.StorageClass ||
			spec.VolumeMode == nil || *spec.VolumeMode != mode || spec.Resources.Requests.Storage().Value() != v.CapacityBytes ||
			len(spec.AccessModes) != 1 || spec.AccessModes[0] != corev1.ReadWriteOnce || spec.DataSource != nil || spec.DataSourceRef != nil {
			return recordstore.ClaimPin{}, recordstore.ErrVolumeConflict
		}
		return recordstore.ClaimPin{Namespace: namespace, Name: key.Name, UID: string(pvc.UID)}, nil
	})
}
