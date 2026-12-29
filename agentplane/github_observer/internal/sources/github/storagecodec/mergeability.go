package storagecodec

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
)

type MergeabilityPayload struct {
	Repository           string                     `json:"repository"`
	PullRequestNumber    int64                      `json:"pullRequestNumber"`
	BaseRef              string                     `json:"baseRef"`
	HeadSHA              string                     `json:"headSha"`
	BaseSHA              string                     `json:"baseSha"`
	PreviousMergeability observation.MergeableState `json:"previousMergeability"`
	Mergeability         observation.MergeableState `json:"mergeability"`
	ObservedAt           time.Time                  `json:"observedAt"`
	MergeCommit          *observation.MergeCommit   `json:"mergeCommit,omitempty"`
}
