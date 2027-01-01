package sourceadapter

import (
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
)

// Subscribe holds the immutable creation parameters stored with a subscription.
type Subscribe struct {
	Source       githubmodel.Source
	LifetimeDays int64
}

// Validate checks common creation fields and delegates source-owned validation.
func (s Subscribe) Validate() error {
	if s.LifetimeDays < 1 || s.LifetimeDays > 30 {
		return model.Invalid("lifetime_days must be 1 to 30")
	}
	return s.Source.Validate()
}
