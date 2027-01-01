package recordstore

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/google/uuid"
)

type VolumePageEntry struct {
	Volume         Volume
	Claim          *ClaimPin
	EnvironmentUID string
	Deleting       bool
}

func (s *Store) VolumePage(ctx context.Context, after uuid.UUID, limit int) ([]VolumePageEntry, string, error) {
	rows, err := s.queries.VolumePage(ctx, after, int32(limit+1))
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].UID.String()
	}
	page := make([]VolumePageEntry, 0, len(rows))
	for _, row := range rows {
		purpose, err := parsePurpose(row.Purpose)
		if err != nil {
			return nil, "", err
		}
		entry := VolumePageEntry{
			Volume: Volume{
				UID: row.UID, PoolUID: row.PoolUID, IdentityUID: row.IdentityUID,
				Purpose: purpose, Layout: environmentapi.VolumeLayout{Type: environmentapi.VolumeLayoutType(row.Layout), Filesystem: row.Filesystem},
				PoolStorageClass: row.StorageClass, CapacityBytes: row.CapacityBytes,
			},
			EnvironmentUID: row.EnvironmentUID, Deleting: row.Deleting,
		}
		if row.ClaimUID != nil {
			entry.Claim = &ClaimPin{Namespace: *row.Namespace, Name: *row.Name, UID: *row.ClaimUID}
		}
		page = append(page, entry)
	}
	return page, next, nil
}
