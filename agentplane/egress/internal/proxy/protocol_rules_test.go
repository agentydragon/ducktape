package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
)

func TestProtocolFeatureGates(t *testing.T) {
	const (
		prPath  = "/repos/example/project/pulls/"
		gitPath = "/project.git/info/refs?service=git-upload-pack"
	)
	for _, tc := range []struct {
		name  string
		gates FeatureGates
	}{
		{name: "both off"},
		{name: "git only", gates: FeatureGates{GitSmartHTTP: true}},
		{name: "github only", gates: FeatureGates{GitHubAPI: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t)
			var hits, lookups atomic.Int64
			git, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.UserAgent() != "fixture-client" {
					t.Errorf("Git upstream User-Agent = %q, want the client value", r.UserAgent())
				}
				_, pass, ok := r.BasicAuth()
				if !ok || pass != "fixture-token" {
					t.Error("Git server did not receive the substituted credential")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			api, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.URL.Path == "/other-read" {
					if r.Header.Get("Authorization") != "Bearer fixture-token" {
						t.Error("ordinary route did not receive the substituted credential")
					}
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("X-HTTP-Method-Override") != "" {
					t.Error("GitHub server did not receive the expected authorization and sanitized headers")
				}
				if r.Method == http.MethodGet {
					if r.UserAgent() != "Agentplane-Egress" {
						t.Errorf("GitHub author lookup User-Agent = %q, want the proxy value", r.UserAgent())
					}
					lookups.Add(1)
					id := 42
					if r.URL.Path == prPath+"2" {
						id = 57
					}
					number := strings.TrimPrefix(r.URL.Path, prPath)
					fmt.Fprintf(w, `{"number":%s,"user":{"id":%d},"node_id":%q,"base":{"repo":{"full_name":"example/project"}}}`,
						number, id, "PR_fixture_"+number)
					return
				}
				if r.UserAgent() != "fixture-client" {
					t.Errorf("GitHub mutation User-Agent = %q, want the client value", r.UserAgent())
				}
				if r.URL.Path == "/graphql" {
					var body struct {
						Query     string
						Variables struct {
							Input struct{ PullRequestID string }
						}
					}
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("expected a GraphQL POST")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					draft := strings.Contains(body.Query, "convertPullRequestToDraft(input: $input)")
					field := "markPullRequestReadyForReview"
					if draft {
						field = "convertPullRequestToDraft"
					}
					if !strings.Contains(body.Query, field+"(input: $input) { pullRequest { isDraft } }") {
						t.Error("unexpected GraphQL mutation")
					}
					switch body.Variables.Input.PullRequestID {
					case "PR_fixture_1":
						fmt.Fprintf(w, `{"data":{"%s":{"pullRequest":{"isDraft":%t}}}}`, field, draft)
					case "PR_fixture_3":
						io.WriteString(w, `{"errors":[{"message":"fixture upstream detail"}],"data":{"markPullRequestReadyForReview":{"pullRequest":{"isDraft":false}}}}`)
					default:
						t.Error("mutation did not use the authorized lookup's node ID")
						w.WriteHeader(http.StatusBadRequest)
					}
					return
				}
				if r.Method != http.MethodPatch || r.URL.Path != prPath+"1" {
					t.Error("unauthorized API operation reached the upstream")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != `{"title":"updated"}` {
					t.Error("unexpected PR update body")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			origin := func(port string) string { return "https://" + fixtureHost + ":" + port }
			credential := resources.Credential{
				Name: "scm", Source: resources.SecretKey{Name: "scm", Key: "token"},
				Targets: []resources.Target{
					resources.BasicPassword{Header: "Authorization"},
					resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"},
				},
			}
			l.index.PutCredential(credential)
			l.index.PutSecret(resources.NewSecret("scm", map[string]string{"token": "fixture-token"}))
			ref := &v1alpha1.CredentialRef{Name: credential.Name}
			l.allow(
				v1alpha1.Rule{
					Type: resources.GitSmartHTTPRuleType, CredentialRef: ref,
					GitSmartHTTP: &v1alpha1.GitSmartHTTPRule{
						RepositoryURL: origin(portOf(git)) + "/project.git", Fetch: true,
					},
				},
				v1alpha1.Rule{
					Type: resources.GitHubAPIRuleType, CredentialRef: ref,
					GitHubAPI: &v1alpha1.GitHubAPIRule{
						APIBaseURL: origin(portOf(api)), Repository: "example/project", CredentialPrincipalID: "42",
						PullRequests: &v1alpha1.GitHubPullRequestRule{Edit: &v1alpha1.GitHubPRAuthor{Author: "credentialPrincipal"}},
					},
				},
				// A regular HTTP rule can independently use the same credential.
				v1alpha1.Rule{
					Type: resources.EgressRuleType, Hosts: []string{fixtureHost},
					Paths: []string{"/other-read"}, Methods: []string{"GET"}, CredentialRef: ref,
				},
			)
			l.options.FeatureGates = tc.gates
			l.options.GitHubAuthorTimeout = time.Second * 5
			l.start(t, "127.0.0.1:0")
			send := func(port, method, path, payload string, basic bool, status int) string {
				t.Helper()
				_, client := l.tunnel(t, port, true)
				var body io.Reader
				if payload != "" {
					body = strings.NewReader(payload)
				}
				req, err := http.NewRequestWithContext(bounded(t), method, origin(port)+path, body)
				if err != nil {
					t.Fatal(err)
				}
				if basic {
					req.SetBasicAuth("x-access-token", credential.Placeholder())
				} else {
					req.Header.Set("Authorization", "Bearer "+credential.Placeholder())
					req.Header.Set("Content-Type", "application/json")
				}
				req.Header.Set("X-HTTP-Method-Override", "DELETE")
				req.Header.Set("User-Agent", "fixture-client")
				resp, err := client.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != status {
					t.Errorf("%s %s: status %d, want %d", method, path, resp.StatusCode, status)
				}
				response, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return string(response)
			}
			gitStatus, apiStatus := http.StatusForbidden, http.StatusForbidden
			draftStatus, draftErrorStatus := http.StatusForbidden, http.StatusForbidden
			wantHits, wantLookups := int64(1), int64(0)
			if tc.gates.GitSmartHTTP {
				gitStatus = http.StatusNoContent
				wantHits++
			}
			if tc.gates.GitHubAPI {
				apiStatus, wantLookups = http.StatusNoContent, 6
				draftStatus, draftErrorStatus = http.StatusOK, http.StatusBadGateway
				wantHits += wantLookups + 4 // One metadata edit and three GraphQL mutations.
			}
			send(portOf(git), "GET", gitPath, "", true, gitStatus)
			send(portOf(api), "PATCH", prPath+"1", `{"title":"updated"}`, false, apiStatus)
			send(portOf(api), "PATCH", prPath+"2", `{"title":"updated"}`, false, http.StatusForbidden)
			for _, draft := range []bool{true, false} {
				body := fmt.Sprintf(`{"draft":%t}`, draft)
				if got := send(portOf(api), "PATCH", prPath+"1", body, false, draftStatus); draftStatus == http.StatusOK && got != body {
					t.Errorf("draft response = %q, want %q", got, body)
				}
			}
			send(portOf(api), "PATCH", prPath+"2", `{"draft":false}`, false, http.StatusForbidden)
			send(portOf(api), "PATCH", prPath+"1", `{"draft":false,"title":"mixed"}`, false, http.StatusForbidden)
			if got := send(portOf(api), "PATCH", prPath+"3", `{"draft":false}`, false, draftErrorStatus); strings.Contains(got, "fixture upstream detail") {
				t.Error("response exposed the GraphQL error body")
			}
			send(portOf(api), "POST", "/graphql", "{}", false, http.StatusForbidden)
			send(portOf(api), "GET", "/other-read", "", false, http.StatusNoContent)
			if hits.Load() != wantHits || lookups.Load() != wantLookups {
				t.Errorf("upstream hits=%d lookups=%d, want %d and %d", hits.Load(), lookups.Load(), wantHits, wantLookups)
			}
		})
	}
}
