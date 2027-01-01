package resolution

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
)

// CheckVolumePoolUIDs requires pool pins that can be matched by their canonical, nonzero UUID.
func CheckVolumePoolUIDs(uids []string) error {
	for _, uid := range uids {
		if !canonicaluuid.Valid(uid) {
			return errors.New("storage pool UIDs must be canonical nonzero UUIDs")
		}
	}
	return nil
}
