package rpc

import (
	"context"
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

type GmailPreviewProvider interface {
	GmailThreadSummaries(context.Context, []string) []*operator_action_servicepb.GmailThreadSummary
	GmailDraftSubjects(context.Context, []string) []*operator_action_servicepb.GmailResourceTitle
	GmailMessageSubjects(context.Context, []string) []*operator_action_servicepb.GmailResourceTitle
	GmailLabelNames(context.Context, []string) []*operator_action_servicepb.GmailResourceTitle
	GmailMailLabelNames(ctx context.Context, id string, thread bool, labelIDs []string) []*operator_action_servicepb.GmailResourceTitle
	GmailFilters(context.Context, []string) []*operator_action_servicepb.GmailFilterSummary
}

func (s *OperatorService) GetGmailThreadSummaries(ctx context.Context, request *operator_action_servicepb.GetGmailThreadSummariesRequest) (*operator_action_servicepb.GetGmailThreadSummariesResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	operation := presentationOperation(receipt.PresentationContract, gmailPresentationFamily)
	if operation == "" {
		return nil, invalidRequest("request has no matching integration preview")
	}
	var ids []string
	switch operation {
	case "threads_modify_labels", "drafts_create", "drafts_update", "threads_get":
		var args struct {
			ThreadIDs []string `json:"thread_ids"`
			ThreadID  string   `json:"thread_id"`
			ID        string   `json:"id"`
		}
		if json.Unmarshal(receipt.Arguments, &args) != nil {
			return nil, invalidRequest("invalid Gmail preview arguments")
		}
		switch operation {
		case "drafts_create", "drafts_update":
			ids = []string{args.ThreadID}
		case "threads_get":
			ids = []string{args.ID}
		default:
			ids = args.ThreadIDs
		}
	case "threads_list":
		var list struct {
			Threads []struct{ ID string }
		}
		if recordedPreviewResult(receipt, &list) {
			for _, thread := range list.Threads {
				ids = append(ids, thread.ID)
			}
		}
	default:
		return nil, invalidRequest("request has no matching integration preview")
	}
	response := &operator_action_servicepb.GetGmailThreadSummariesResponse{}
	if provider := s.previews.Gmail[receipt.PresentationBindingID]; provider != nil {
		response.Threads = provider.GmailThreadSummaries(ctx, previewIDs(ids))
	}
	return response, nil
}

func (s *OperatorService) GetGmailResourceSummaries(ctx context.Context, request *operator_action_servicepb.GetGmailResourceSummariesRequest) (*operator_action_servicepb.GetGmailResourceSummariesResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	operation := presentationOperation(receipt.PresentationContract, gmailPresentationFamily)
	if operation == "" {
		return nil, invalidRequest("request has no matching Gmail preview")
	}
	var args struct {
		ID       string   `json:"id"`
		DraftID  string   `json:"draft_id"`
		LabelID  string   `json:"label_id"`
		FilterID string   `json:"filter_id"`
		LabelIDs []string `json:"labelIds"`
		Action   struct {
			Add    []string `json:"addLabelIds"`
			Remove []string `json:"removeLabelIds"`
		}
	}
	if json.Unmarshal(receipt.Arguments, &args) != nil {
		return nil, invalidRequest("invalid Gmail preview arguments")
	}
	response := &operator_action_servicepb.GetGmailResourceSummariesResponse{}
	provider := s.previews.Gmail[receipt.PresentationBindingID]
	if provider == nil {
		return response, nil
	}
	pending := receipt.State == action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING
	switch operation {
	case "drafts_get":
		response.Drafts = provider.GmailDraftSubjects(ctx, previewIDs([]string{args.ID}))
	case "drafts_update", "drafts_delete":
		if pending {
			response.Drafts = provider.GmailDraftSubjects(ctx, previewIDs([]string{args.DraftID}))
		}
	case "drafts_list":
		var list struct {
			Drafts []struct{ ID string }
		}
		if recordedPreviewResult(receipt, &list) {
			ids := make([]string, 0, len(list.Drafts))
			for _, draft := range list.Drafts {
				ids = append(ids, draft.ID)
			}
			response.Drafts = provider.GmailDraftSubjects(ctx, previewIDs(ids))
		}
	case "messages_get", "threads_get":
		thread := operation == "threads_get"
		ids := gmailReadLabelIDs(receipt, args.ID, thread)
		if len(ids) != 0 {
			response.Labels = provider.GmailMailLabelNames(ctx, args.ID, thread, ids)
		} else if !thread {
			response.Messages = provider.GmailMessageSubjects(ctx, previewIDs([]string{args.ID}))
		}
	case "threads_list":
		response.Labels = provider.GmailLabelNames(ctx, previewIDs(args.LabelIDs))
	case "labels_get":
		response.Labels = provider.GmailLabelNames(ctx, previewIDs([]string{args.ID}))
	case "labels_patch", "labels_delete":
		if pending {
			response.Labels = provider.GmailLabelNames(ctx, previewIDs([]string{args.LabelID}))
		}
	case "filters_get":
		response.Filters = provider.GmailFilters(ctx, previewIDs([]string{args.ID}))
	case "filters_delete":
		if pending {
			response.Filters = provider.GmailFilters(ctx, previewIDs([]string{args.FilterID}))
		}
	case "filters_create":
		response.Labels = provider.GmailLabelNames(ctx, previewIDs(append(args.Action.Add, args.Action.Remove...)))
	default:
		return nil, invalidRequest("request has no matching Gmail preview")
	}
	return response, nil
}

// Gmail stores label IDs on messages. Only the exact read's saved result can authorize a lookup
// for one of those IDs, including all recorded messages for a thread.
func gmailReadLabelIDs(receipt store.ActionRequest, id string, thread bool) []string {
	if !previewID.MatchString(id) {
		return nil
	}
	type message struct {
		LabelIDs []string `json:"labelIds"`
	}
	var result struct {
		ID string
		message
		Messages []message
	}
	if !recordedPreviewResult(receipt, &result) || result.ID != id {
		return nil
	}
	messages := result.Messages
	if !thread {
		messages = []message{result.message}
	}
	var ids []string
	for _, message := range messages {
		for _, id := range message.LabelIDs {
			switch id {
			case "INBOX", "SPAM", "TRASH", "UNREAD", "STARRED", "IMPORTANT", "SENT", "DRAFT",
				"CATEGORY_PERSONAL", "CATEGORY_SOCIAL", "CATEGORY_PROMOTIONS", "CATEGORY_UPDATES", "CATEGORY_FORUMS":
				// These names are already available in the browser.
			default:
				ids = append(ids, id)
			}
		}
	}
	return previewIDs(ids)
}
