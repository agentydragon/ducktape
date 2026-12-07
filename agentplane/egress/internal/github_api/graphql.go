package githubapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/httpsendpoint"
	"github.com/go-json-experiment/json/jsontext"
)

// These are the documents emitted by GitHub CLI 2.106.1 for pr ready
// and pr ready --undo when given an explicit PR number and repository.
const (
	pullRequestByNumber = `
	query PullRequestByNumber($owner: String!, $repo: String!, $pr_number: Int!) {
		repository(owner: $owner, name: $repo) {
			pullRequest(number: $pr_number) {id,number,state,isDraft}
		}
	}`
	markPullRequestReady      = `mutation PullRequestReadyForReview($input:MarkPullRequestReadyForReviewInput!){markPullRequestReadyForReview(input: $input){pullRequest{id}}}`
	convertPullRequestToDraft = `mutation ConvertPullRequestToDraft($input:ConvertPullRequestToDraftInput!){convertPullRequestToDraft(input: $input){pullRequest{id}}}`
	pullRequestIdentity       = `query AuthorizePullRequest($id: ID!) {
  node(id: $id) {
    __typename
    ... on PullRequest {
      repository { nameWithOwner }
      author {
        ... on User { databaseId }
        ... on Bot { databaseId }
      }
    }
  }
}`
)

// GraphQLScope holds one scoped PR edit grant for the credential used on the
// shared GraphQL endpoint. Read authorizes the CLI's PR lookup in this repository.
type GraphQLScope struct {
	Repository            string
	Read                  bool
	CredentialPrincipalID int64
}

// GraphQLPath maps a GitHub REST API root to its GraphQL endpoint.
func GraphQLPath(apiPath string) string {
	apiPath = strings.TrimRight(apiPath, "/")
	if prefix, enterprise := strings.CutSuffix(apiPath, "/api/v3"); enterprise {
		return prefix + "/api/graphql"
	}
	return apiPath + "/graphql"
}

// GraphQLLookup performs a proxy-generated identity query with the admitted
// credential and upstream transport.
type GraphQLLookup func(target url.URL, body []byte, out any) error

type graphQLRequest struct {
	Query     string                     `json:"query"`
	Variables map[string]json.RawMessage `json:"variables"`
}

// GraphQLRefusal describes a refusal with a fixed, client-safe message.
type GraphQLRefusal uint8

const (
	invalidGraphQLRequest GraphQLRefusal = iota + 1
	unsupportedGraphQLDocument
	invalidPRLookupVariables
	invalidDraftMutationVariables
	prLookupForbidden
	prVerificationFailed
	draftMutationForbidden
)

func (r GraphQLRefusal) Error() string {
	switch r {
	case invalidGraphQLRequest:
		return "Expected a single, uncompressed JSON GraphQL POST with query and variables."
	case unsupportedGraphQLDocument:
		return "Unsupported GitHub GraphQL document. Use GitHub CLI 2.106.1 with gh pr ready NUMBER --repo OWNER/REPO, optionally with --undo."
	case invalidPRLookupVariables:
		return "The GitHub CLI pull request lookup requires an explicit owner, repository and positive PR number."
	case invalidDraftMutationVariables:
		return "The GitHub CLI draft mutation accepts exactly one pullRequestId in input."
	case prLookupForbidden:
		return "The credential lacks pull request read access to the requested repository."
	case prVerificationFailed:
		return "Could not verify the pull request identity and author with GitHub."
	case draftMutationForbidden:
		return "Draft changes require a pull request in a granted repository authored by the credential's GitHub account."
	default:
		return "GitHub GraphQL request forbidden."
	}
}

// AuthorizeGraphQL returns the original request body after checking the exact
// CLI document, its variables, and the scope of the PR it targets.
func AuthorizeGraphQL(req *http.Request, endpoint *url.URL, scopes map[GraphQLScope]struct{}, lookup GraphQLLookup) ([]byte, error) {
	if !httpsendpoint.MatchesOrigin(endpoint, req.URL) || req.Method != http.MethodPost ||
		req.URL.EscapedPath() != GraphQLPath(endpoint.Path) || req.URL.RawQuery != "" || req.URL.ForceQuery ||
		req.Body == nil || len(req.Header.Values("Content-Encoding")) != 0 {
		return nil, invalidGraphQLRequest
	}
	contentTypes := req.Header.Values("Content-Type")
	if len(contentTypes) != 1 {
		return nil, invalidGraphQLRequest
	}
	mediaType, _, err := mime.ParseMediaType(contentTypes[0])
	if err != nil || mediaType != "application/json" {
		return nil, invalidGraphQLRequest
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, maxPRBody+1))
	if err != nil || len(raw) > maxPRBody || !jsontext.Value(raw).IsValid() {
		return nil, invalidGraphQLRequest
	}
	// Check the keys exactly. The JSON validator above rejects duplicate keys
	// at every depth before we make any authorization decision about the body.
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope) != 2 {
		return nil, invalidGraphQLRequest
	}
	var query graphQLRequest
	if err := json.Unmarshal(envelope["query"], &query.Query); err != nil {
		return nil, invalidGraphQLRequest
	}
	if err := json.Unmarshal(envelope["variables"], &query.Variables); err != nil {
		return nil, invalidGraphQLRequest
	}
	switch query.Query {
	case pullRequestByNumber:
		if err := authorizeGraphQLPRRead(query.Variables, scopes); err != nil {
			return nil, err
		}
	case markPullRequestReady, convertPullRequestToDraft:
		if err := authorizeGraphQLDraftWrite(*req.URL, query.Variables, scopes, lookup); err != nil {
			return nil, err
		}
	default:
		return nil, unsupportedGraphQLDocument
	}
	return raw, nil
}

func authorizeGraphQLPRRead(variables map[string]json.RawMessage, scopes map[GraphQLScope]struct{}) error {
	var owner, repo string
	var number int32
	if len(variables) != 3 || json.Unmarshal(variables["owner"], &owner) != nil ||
		json.Unmarshal(variables["repo"], &repo) != nil || json.Unmarshal(variables["pr_number"], &number) != nil ||
		number <= 0 || !repositoryName.MatchString(owner+"/"+repo) {
		return invalidPRLookupVariables
	}
	for scope := range scopes {
		if scope.Read && strings.EqualFold(scope.Repository, owner+"/"+repo) {
			return nil
		}
	}
	return prLookupForbidden
}

func authorizeGraphQLDraftWrite(target url.URL, variables map[string]json.RawMessage, scopes map[GraphQLScope]struct{}, lookup GraphQLLookup) error {
	var input map[string]string
	if len(variables) != 1 || json.Unmarshal(variables["input"], &input) != nil || len(input) != 1 || input["pullRequestId"] == "" {
		return invalidDraftMutationVariables
	}
	if lookup == nil {
		return prVerificationFailed
	}
	id, err := json.Marshal(input["pullRequestId"])
	if err != nil {
		return err
	}
	body, err := json.Marshal(graphQLRequest{Query: pullRequestIdentity, Variables: map[string]json.RawMessage{"id": id}})
	if err != nil {
		return err
	}
	var result struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Node struct {
				TypeName   string `json:"__typename"`
				Repository struct {
					NameWithOwner string `json:"nameWithOwner"`
				} `json:"repository"`
				Author struct {
					DatabaseID int64 `json:"databaseId"`
				} `json:"author"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := lookup(target, body, &result); err != nil || len(result.Errors) != 0 || result.Data.Node.TypeName != "PullRequest" {
		return prVerificationFailed
	}
	node := result.Data.Node
	if node.Author.DatabaseID <= 0 {
		return prVerificationFailed
	}
	for scope := range scopes {
		if strings.EqualFold(scope.Repository, node.Repository.NameWithOwner) && node.Author.DatabaseID == scope.CredentialPrincipalID {
			return nil
		}
	}
	return draftMutationForbidden
}
