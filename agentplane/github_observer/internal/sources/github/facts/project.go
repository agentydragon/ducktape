// Package facts builds the stable, compact payload retained for one GitHub webhook receipt.
package facts

import (
	"encoding/json"
	"errors"
)

// A field is either copied verbatim or projected as an object or array of objects.
// Keep leaf values as RawMessage so IDs never pass through float64.
type fields struct {
	values  []string
	objects map[string]fields
	arrays  map[string]fields
}

func (f fields) selectFrom(source map[string]json.RawMessage, out map[string]any) {
	for _, key := range f.values {
		if raw := source[key]; len(raw) > 0 && string(raw) != "null" {
			out[key] = raw
		}
	}
	for key, child := range f.objects {
		if value := child.project(source[key]); len(value) > 0 {
			out[key] = value
		}
	}
	for key, child := range f.arrays {
		var items []json.RawMessage
		if raw := source[key]; len(raw) == 0 || json.Unmarshal(raw, &items) != nil {
			continue
		}
		var result []map[string]any
		for _, item := range items {
			if value := child.project(item); len(value) > 0 {
				result = append(result, value)
			}
		}
		if len(result) > 0 {
			out[key] = result
		}
	}
}

func (f fields) project(raw json.RawMessage) map[string]any {
	var source map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &source) != nil || source == nil {
		return nil
	}
	out := make(map[string]any)
	f.selectFrom(source, out)
	return out
}

var (
	repository   = fields{values: []string{"id", "full_name"}}
	user         = fields{values: []string{"id", "login", "type"}}
	common       = fields{values: []string{"action"}, objects: map[string]fields{"repository": repository, "sender": user}}
	ref          = fields{values: []string{"sha", "ref"}, objects: map[string]fields{"repo": repository}}
	participants = map[string]fields{"labels": {values: []string{"name", "color", "description"}}, "assignees": user}
	pullRequest  = fields{
		values: []string{
			"id", "number", "title", "body", "state", "locked", "merged", "merged_at", "closed_at",
			"created_at", "updated_at", "html_url", "diff_url", "patch_url", "commits", "additions", "deletions", "changed_files",
		},
		objects: map[string]fields{"head": ref, "base": ref, "user": user},
		arrays:  participants,
	}
	issue = fields{
		values:  []string{"id", "number", "title", "body", "state", "locked", "created_at", "updated_at", "closed_at", "html_url"},
		objects: map[string]fields{"user": user, "pull_request": {values: []string{"url", "html_url", "diff_url", "patch_url"}}},
		arrays:  participants,
	}
	comment = fields{
		values: []string{
			"id", "body", "html_url", "created_at", "updated_at", "author_association", "path", "line", "original_line",
			"position", "original_position", "commit_id", "original_commit_id", "diff_hunk",
		},
		objects: map[string]fields{"user": user},
	}
	review = fields{
		values:  []string{"id", "body", "state", "commit_id", "submitted_at", "html_url", "author_association"},
		objects: map[string]fields{"user": user},
	}
	relatedPRs = map[string]fields{"pull_requests": {values: []string{"number"}, objects: map[string]fields{"head": ref}}}
	checkRun   = fields{
		values: []string{
			"id", "name", "head_sha", "status", "conclusion", "details_url", "external_id", "started_at", "completed_at",
			"created_at", "updated_at", "html_url",
		},
		objects: map[string]fields{
			"check_suite": {values: []string{"id", "head_branch", "head_sha"}},
			"app":         {values: []string{"id", "name", "slug"}},
			"output":      {values: []string{"title", "summary", "text"}},
		},
		arrays: relatedPRs,
	}
	checkSuite = fields{
		values: []string{
			"id", "head_branch", "head_sha", "status", "conclusion", "created_at", "updated_at",
			"latest_check_runs_count", "check_runs_url", "url",
		},
		arrays: relatedPRs,
	}
	workflowRun = fields{
		values: []string{
			"id", "name", "node_id", "head_branch", "head_sha", "run_number", "run_attempt", "event", "status", "conclusion",
			"created_at", "updated_at", "html_url", "jobs_url", "check_suite_id", "workflow_id", "display_title",
		},
		objects: map[string]fields{"head_repository": repository},
		arrays:  relatedPRs,
	}
	workflowJob = fields{
		values: []string{
			"id", "run_id", "run_url", "workflow_name", "head_branch", "head_sha", "run_attempt", "name", "status", "conclusion",
			"started_at", "completed_at", "created_at", "check_run_url", "labels", "runner_id", "runner_name",
			"runner_group_id", "runner_group_name",
		},
		arrays: map[string]fields{"steps": {values: []string{"number", "name", "status", "conclusion"}}},
	}
	author       = fields{values: []string{"name", "username"}}
	refChange    = fields{values: []string{"ref", "ref_type"}}
	installation = fields{
		objects: map[string]fields{"installation": {
			values:  []string{"id", "repository_selection"},
			objects: map[string]fields{"account": user},
		}},
		arrays: map[string]fields{"repositories_added": repository, "repositories_removed": repository},
	}
	events = map[string]fields{
		"pull_request":                {objects: map[string]fields{"pull_request": pullRequest}},
		"pull_request_review":         {objects: map[string]fields{"pull_request": pullRequest, "review": review}},
		"pull_request_review_comment": {objects: map[string]fields{"pull_request": pullRequest, "comment": comment}},
		"issues":                      {objects: map[string]fields{"issue": issue}},
		"issue_comment":               {objects: map[string]fields{"issue": issue, "comment": comment}},
		"check_run":                   {objects: map[string]fields{"check_run": checkRun}},
		"check_suite":                 {objects: map[string]fields{"check_suite": checkSuite}},
		"workflow_run":                {objects: map[string]fields{"workflow_run": workflowRun}},
		"workflow_job":                {objects: map[string]fields{"workflow_job": workflowJob}},
		"status": {
			values: []string{"sha", "name", "context", "state", "description", "target_url", "created_at", "updated_at"},
			arrays: map[string]fields{"branches": {
				values:  []string{"name"},
				objects: map[string]fields{"commit": {values: []string{"sha", "url"}}},
			}},
		},
		"push": {
			values: []string{"ref", "before", "after", "created", "deleted", "forced", "compare"},
			objects: map[string]fields{"head_commit": {
				values:  []string{"id", "tree_id", "distinct", "message", "timestamp", "url"},
				objects: map[string]fields{"author": author, "committer": author},
			}},
		},
		"create":                    refChange,
		"delete":                    refChange,
		"installation":              installation,
		"installation_repositories": installation,
	}
)

// IsInstallationEvent identifies webhook events that change installation access.
// They can arrive without a repository and invalidate grants before acknowledgement.
func IsInstallationEvent(event string) bool {
	return event == "installation" || event == "installation_repositories"
}

// Project returns the notification payload for a webhook body.
func Project(event string, raw []byte) (json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("GitHub webhook body is not a JSON object")
	}
	return ProjectObject(event, body)
}

// ProjectObject uses the exact-key object already decoded during webhook validation.
func ProjectObject(event string, body map[string]json.RawMessage) (json.RawMessage, error) {
	if body == nil {
		return nil, errors.New("GitHub webhook body is not a JSON object")
	}
	specific, ok := events[event]
	if !ok {
		return nil, errors.New("unsupported GitHub webhook event")
	}
	out := make(map[string]any)
	common.selectFrom(body, out)
	specific.selectFrom(body, out)
	return json.Marshal(out)
}
