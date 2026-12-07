package githubapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	markReadyQuery = `mutation MarkReady($input: MarkPullRequestReadyForReviewInput!) {
  markPullRequestReadyForReview(input: $input) { pullRequest { isDraft } }
}`
	convertToDraftQuery = `mutation ConvertToDraft($input: ConvertPullRequestToDraftInput!) {
  convertPullRequestToDraft(input: $input) { pullRequest { isDraft } }
}`
)

// DraftChange is a proxy-generated GraphQL write and its expected result.
type DraftChange struct {
	URL      url.URL
	draft    bool
	mutation string
}

func draftMutation(target url.URL, apiPath, nodeID string, draft bool) (AuthorizedRequest, error) {
	query, mutation := markReadyQuery, "markPullRequestReadyForReview"
	if draft {
		query, mutation = convertToDraftQuery, "convertPullRequestToDraft"
	}
	// GitHub Enterprise Server uses /api/v3 for REST and /api/graphql for GraphQL.
	apiPath = strings.TrimRight(apiPath, "/")
	target.Path = apiPath + "/graphql"
	if prefix, enterprise := strings.CutSuffix(apiPath, "/api/v3"); enterprise {
		target.Path = prefix + "/api/graphql"
	}
	target.RawPath = ""
	body, err := json.Marshal(struct {
		Query     string                       `json:"query"`
		Variables map[string]map[string]string `json:"variables"`
	}{
		Query: query, Variables: map[string]map[string]string{"input": {"pullRequestId": nodeID}},
	})
	return AuthorizedRequest{Body: body, Draft: &DraftChange{URL: target, draft: draft, mutation: mutation}}, err
}

// TranslateResponse verifies the GraphQL result and returns the draft state
// as JSON through the typed PR endpoint.
func (d DraftChange) TranslateResponse(resp *http.Response) error {
	if resp.StatusCode != http.StatusOK {
		return errors.New("GitHub draft mutation did not succeed")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPRBody+1))
	if err != nil || len(raw) > maxPRBody {
		return errors.New("GitHub draft mutation response unavailable")
	}
	var result struct {
		Errors []json.RawMessage `json:"errors"`
		Data   map[string]struct {
			PullRequest struct {
				IsDraft *bool `json:"isDraft"`
			} `json:"pullRequest"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Errors) != 0 {
		return errors.New("invalid GitHub draft mutation response")
	}
	state := result.Data[d.mutation].PullRequest.IsDraft
	if state == nil || *state != d.draft {
		return errors.New("GitHub draft mutation did not return the requested state")
	}
	body, err := json.Marshal(struct {
		Draft bool `json:"draft"`
	}{Draft: *state})
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header = http.Header{
		"Content-Type":   {"application/json"},
		"Content-Length": {strconv.Itoa(len(body))},
	}
	resp.TransferEncoding, resp.Trailer = nil, nil
	return nil
}
