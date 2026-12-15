package rpc

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

const (
	gmailPresentationFamily    = "gmail"
	grocyPresentationFamily    = "grocy"
	githubPresentationFamily   = "github"
	tanaPresentationFamily     = "tana"
	calendarPresentationFamily = "google_calendar"
)

// presentationOperation selects an operation by its reviewed contract, independent of
// the configured group and the upstream tool name.
func presentationOperation(contract, family string) string {
	operation, ok := strings.CutPrefix(contract, family+".")
	if !ok {
		return ""
	}
	return operation
}

// IntegrationPreviews binds operator lookups to the configured providers.
type IntegrationPreviews struct {
	GitHub         map[string]GitHubPreviewProvider
	GoogleCalendar map[string]CalendarPreviewProvider
	Gmail          map[string]GmailPreviewProvider
	Tana           map[string]TanaPreviewProvider
	Grocy          map[string]GrocyPreviewProvider
}

func (s *OperatorService) previewRequest(ctx context.Context, requestID string) (store.ActionRequest, error) {
	id, err := parseRequestID(requestID)
	if err != nil {
		return store.ActionRequest{}, err
	}
	return s.store.Get(ctx, id, grpcgate.Admitted(ctx).Principal)
}

// Read recorded, successful object results; the IDs never come from parameters to the summary RPC.
func recordedPreviewResult(receipt store.ActionRequest, result any) bool {
	if receipt.Execution == nil || receipt.Execution.State != store.ExecutionSucceeded {
		return false
	}
	var call struct {
		StructuredContent json.RawMessage
		Content           []struct{ Type, Text string }
		IsError           bool
	}
	if json.Unmarshal(receipt.Execution.Result, &call) != nil || call.IsError {
		return false
	}
	if call.StructuredContent != nil {
		return json.Unmarshal(call.StructuredContent, result) == nil
	}
	return len(call.Content) == 1 && call.Content[0].Type == "text" &&
		json.Unmarshal([]byte(call.Content[0].Text), result) == nil
}

var previewID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)

// A large receipt may contain more IDs. The caller shows the recorded ID for each omitted result.
func previewIDs(ids []string) []string {
	const limit = 8
	seen := make(map[string]bool, limit)
	selected := make([]string, 0, min(len(ids), limit))
	for _, id := range ids {
		if !seen[id] && previewID.MatchString(id) {
			seen[id] = true
			selected = append(selected, id)
			if len(selected) == limit {
				break
			}
		}
	}
	return selected
}
