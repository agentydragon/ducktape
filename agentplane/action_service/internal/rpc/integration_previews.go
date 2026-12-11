package rpc

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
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

type GrocyPreviewProvider interface {
	GrocyReferenceSummaries(context.Context, []string, map[string][]string) []*operator_action_servicepb.GrocyReferenceSummary
}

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

type GitHubPreviewProvider interface {
	GitHubLabelSummaries(context.Context, string, string, []string) []*operator_action_servicepb.GitHubLabelSummary
	GitHubPushFilesPreview(ctx context.Context, owner, repo, branch string, paths []string) *operator_action_servicepb.GetGitHubPushFilesPreviewResponse
}

type CalendarPreviewProvider interface {
	GoogleCalendarEventPreview(context.Context, string, string) *operator_action_servicepb.GoogleCalendarEventPreview
	GoogleCalendarSummary(context.Context, string) *operator_action_servicepb.GoogleCalendarSummary
}

type TanaPreviewProvider interface {
	TanaNodeSummaries(context.Context, []string) []*operator_action_servicepb.TanaNodeSummary
	TanaWorkspaceSummary(context.Context, string) *operator_action_servicepb.TanaWorkspaceSummary
}

// IntegrationPreviews binds operator lookups to the configured providers.
type IntegrationPreviews struct {
	GitHub         map[string]GitHubPreviewProvider
	GoogleCalendar map[string]CalendarPreviewProvider
	Gmail          map[string]GmailPreviewProvider
	Tana           map[string]TanaPreviewProvider
	Grocy          map[string]GrocyPreviewProvider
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

func (s *OperatorService) GetGitHubLabelSummaries(ctx context.Context, request *operator_action_servicepb.GetGitHubLabelSummariesRequest) (*operator_action_servicepb.GetGitHubLabelSummariesResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	if presentationOperation(receipt.PresentationContract, githubPresentationFamily) != "issue_write" {
		return nil, invalidRequest("request has no matching GitHub preview")
	}
	var args struct {
		Owner       string   `json:"owner"`
		Repo        string   `json:"repo"`
		Method      string   `json:"method"`
		IssueNumber int      `json:"issue_number"`
		Labels      []string `json:"labels"`
	}
	if json.Unmarshal(receipt.Arguments, &args) != nil || args.Method != "update" || args.IssueNumber < 1 || args.Owner == "" || args.Repo == "" {
		return nil, invalidRequest("invalid GitHub preview arguments")
	}
	response := &operator_action_servicepb.GetGitHubLabelSummariesResponse{}
	if provider := s.previews.GitHub[receipt.PresentationBindingID]; provider != nil {
		seen := make(map[string]bool)
		var names []string
		for _, name := range args.Labels {
			if name != "" && len(name) <= 256 && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
			if len(names) == 8 {
				break
			}
		}
		response.Labels = provider.GitHubLabelSummaries(ctx, args.Owner, args.Repo, names)
	}
	return response, nil
}

var githubRepositoryComponent = regexp.MustCompile(`^[A-Za-z0-9_.-]*[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

func (s *OperatorService) GetGitHubPushFilesPreview(ctx context.Context, request *operator_action_servicepb.GetGitHubPushFilesPreviewRequest) (*operator_action_servicepb.GetGitHubPushFilesPreviewResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	if presentationOperation(receipt.PresentationContract, githubPresentationFamily) != "push_files" {
		return nil, invalidRequest("request has no matching GitHub push preview")
	}
	empty := &operator_action_servicepb.GetGitHubPushFilesPreviewResponse{}
	provider := s.previews.GitHub[receipt.PresentationBindingID]
	if receipt.State != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING || provider == nil {
		return empty, nil
	}
	var args struct {
		Owner  string
		Repo   string
		Branch string
		Files  []struct{ Path, Content string }
	}
	if json.Unmarshal(receipt.Arguments, &args) != nil {
		return nil, invalidRequest("invalid GitHub push preview arguments")
	}
	if !githubRepositoryComponent.MatchString(args.Owner) || !githubRepositoryComponent.MatchString(args.Repo) ||
		!githubPreviewPath(args.Branch) {
		return empty, nil
	}
	// A duplicate path has no unambiguous proposed content. Limit the payload and the
	// number of provider calls even when the saved request contains a large push.
	counts := make(map[string]int)
	for _, file := range args.Files {
		counts[file.Path]++
	}
	paths := make([]string, 0, min(len(args.Files), 8))
	for _, file := range args.Files {
		if counts[file.Path] == 1 && githubPreviewPath(file.Path) && len(file.Content) <= 64*1024 && !strings.ContainsRune(file.Content, 0) {
			paths = append(paths, file.Path)
			if len(paths) == cap(paths) {
				break
			}
		}
	}
	if len(paths) == 0 {
		return empty, nil
	}
	preview := provider.GitHubPushFilesPreview(ctx, args.Owner, args.Repo, args.Branch, paths)
	if preview == nil {
		return empty, nil
	}
	current, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	if current.State != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING || current.Version != receipt.Version {
		return empty, nil
	}
	return preview, nil
}

// Keep preview targets literal across MCP and GitHub HTTP paths. Other saved targets still
// render as supplied and can be decided without a comparison.
func githubPreviewPath(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.HasPrefix(value, "/") &&
		!strings.HasPrefix(value, "../") && path.Clean(value) == value && !strings.ContainsAny(value, "\\?#%\x00")
}

func (s *OperatorService) GetTanaNodeSummaries(ctx context.Context, request *operator_action_servicepb.GetTanaNodeSummariesRequest) (*operator_action_servicepb.GetTanaNodeSummariesResponse, error) {
	recorded, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	operation := presentationOperation(recorded.PresentationContract, tanaPresentationFamily)
	if operation == "" {
		return nil, invalidRequest("request has no matching integration preview")
	}
	var args struct {
		NodeID          string   `json:"nodeId"`
		TargetNodeID    string   `json:"targetNodeId"`
		SourceParentID  string   `json:"sourceParentId"`
		ReferenceNodeID string   `json:"referenceNodeId"`
		ParentNodeID    string   `json:"parentNodeId"`
		WorkspaceID     string   `json:"workspaceId"`
		TagID           string   `json:"tagId"`
		TagIDs          []string `json:"tagIds"`
		ExtendsTagIDs   []string `json:"extendsTagIds"`
		SourceTagID     string   `json:"sourceTagId"`
		AttributeID     string   `json:"attributeId"`
		OptionID        string   `json:"optionId"`
		DoneMapping     struct {
			FieldID         string   `json:"fieldId"`
			CheckedValues   []string `json:"checkedValues"`
			UncheckedValues []string `json:"uncheckedValues"`
		} `json:"doneStateMapping"`
	}
	if json.Unmarshal(recorded.Arguments, &args) != nil {
		return nil, invalidRequest("request has invalid integration preview arguments")
	}

	var nodeIDs []string
	var workspaceID string
	switch operation {
	case "move_node":
		nodeIDs = []string{args.NodeID, args.TargetNodeID, args.SourceParentID, args.ReferenceNodeID}
	case "get_or_create_calendar_node", "list_tags":
		workspaceID = args.WorkspaceID
	case "read_node", "get_children", "open_node", "edit_node", "trash_node", "check_node", "uncheck_node":
		nodeIDs = []string{args.NodeID}
	case "import_tana_paste":
		nodeIDs = []string{args.ParentNodeID}
	case "tag":
		nodeIDs = append([]string{args.NodeID}, args.TagIDs...)
	case "get_tag_schema":
		nodeIDs = []string{args.TagID}
	case "create_tag":
		workspaceID = args.WorkspaceID
		nodeIDs = args.ExtendsTagIDs
	case "add_field_to_tag":
		nodeIDs = []string{args.TagID, args.SourceTagID}
	case "set_tag_checkbox":
		nodeIDs = []string{args.TagID, args.DoneMapping.FieldID}
		nodeIDs = append(nodeIDs, args.DoneMapping.CheckedValues...)
		nodeIDs = append(nodeIDs, args.DoneMapping.UncheckedValues...)
	case "set_field_content":
		nodeIDs = []string{args.NodeID, args.AttributeID}
	case "set_field_option":
		nodeIDs = []string{args.NodeID, args.AttributeID, args.OptionID}
	default:
		return nil, invalidRequest("request has no matching integration preview")
	}
	response := &operator_action_servicepb.GetTanaNodeSummariesResponse{}
	if provider := s.previews.Tana[recorded.PresentationBindingID]; provider != nil {
		// Keep both optional reads within the preview's overall deadline, including any partial result.
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var lookups sync.WaitGroup
		if previewID.MatchString(workspaceID) {
			lookups.Go(func() {
				response.Workspace = provider.TanaWorkspaceSummary(ctx, workspaceID)
			})
		}
		if ids := previewIDs(nodeIDs); len(ids) != 0 {
			lookups.Go(func() {
				response.Nodes = provider.TanaNodeSummaries(ctx, ids)
			})
		}
		lookups.Wait()
	}
	return response, nil
}

func (s *OperatorService) GetGoogleCalendarEventPreview(ctx context.Context, input *operator_action_servicepb.GetGoogleCalendarEventPreviewRequest) (*operator_action_servicepb.GetGoogleCalendarEventPreviewResponse, error) {
	request, err := s.previewRequest(ctx, input.GetRequestId())
	if err != nil {
		return nil, err
	}
	var args struct {
		CalendarID       json.RawMessage `json:"calendar_id"`
		EventID          string          `json:"event_id"`
		RecurringEventID string          `json:"recurring_event_id"`
	}
	operation := presentationOperation(request.PresentationContract, calendarPresentationFamily)
	if operation == "" || json.Unmarshal(request.Arguments, &args) != nil {
		return nil, invalidRequest("request has no matching Calendar preview")
	}
	var eventID string
	hasEvent := true
	switch operation {
	case "get_event", "update_event", "delete_event":
		eventID = args.EventID
	case "list_event_instances":
		eventID = args.RecurringEventID
	case "create_event", "list_events":
		hasEvent = false
	default:
		return nil, invalidRequest("request has no matching Calendar preview")
	}
	calendarID := "primary"
	if len(args.CalendarID) != 0 {
		var explicit *string
		if json.Unmarshal(args.CalendarID, &explicit) != nil || explicit == nil {
			return nil, invalidRequest("request has no valid calendar ID")
		}
		calendarID = *explicit
	}
	response := &operator_action_servicepb.GetGoogleCalendarEventPreviewResponse{}
	if (hasEvent && !previewID.MatchString(eventID)) || strings.TrimSpace(calendarID) == "" || len(calendarID) > 1024 {
		return nil, invalidRequest("request has no valid calendar or event ID")
	}
	provider := s.previews.GoogleCalendar[request.PresentationBindingID]
	if request.State != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING || provider == nil {
		return response, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var lookups sync.WaitGroup
	if calendarID != "primary" {
		lookups.Go(func() {
			response.Calendar = provider.GoogleCalendarSummary(ctx, calendarID)
		})
	}
	if hasEvent {
		lookups.Go(func() {
			response.Event = provider.GoogleCalendarEventPreview(ctx, calendarID, eventID)
		})
	}
	lookups.Wait()
	return response, nil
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
