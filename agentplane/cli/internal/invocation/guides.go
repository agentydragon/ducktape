package invocation

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/guides"
)

// ReadGuide reads the shared service under the command's deadline.
func (a *Invocation) ReadGuide(name string) (guides.Guide, error) {
	base := a.Getenv("AGENTPLANE_DOCS_URL")
	if base == "" {
		return guides.Guide{}, UsageFailure("AGENTPLANE_DOCS_URL is required to read guides")
	}
	ctx, cancel := a.Deadline()
	defer cancel()
	guide, err := guides.Read(ctx, base, name)
	if errors.Is(err, guides.ErrUnknownGuide) {
		return guides.Guide{}, UsageFailure("unknown guide %q", name)
	}
	if err != nil {
		return guides.Guide{}, ClientFailure(ExitTransient, "UNAVAILABLE", "%v", err)
	}
	return guide, nil
}
