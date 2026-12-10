package proxy

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"google.golang.org/protobuf/proto"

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
					fmt.Fprintf(w, `{"user":{"id":%d}}`, id)
					return
				}
				if r.UserAgent() != "fixture-client" {
					t.Errorf("GitHub mutation User-Agent = %q, want the client value", r.UserAgent())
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
				Name: "scm", Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "scm", Key: "token"}}},
				Targets: []*egressrulespb.Target{
					{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")},
					{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")},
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
			send := func(port, method, path, payload string, basic bool, status int) {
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
				resp.Body.Close()
				if resp.StatusCode != status {
					t.Errorf("%s %s: status %d, want %d", method, path, resp.StatusCode, status)
				}
			}
			gitStatus, apiStatus := http.StatusForbidden, http.StatusForbidden
			wantHits, wantLookups := int64(1), int64(0)
			if tc.gates.GitSmartHTTP {
				gitStatus = http.StatusNoContent
				wantHits++
			}
			if tc.gates.GitHubAPI {
				apiStatus, wantLookups = http.StatusNoContent, 2
				wantHits += 3 // Two author lookups and the allowed mutation.
			}
			send(portOf(git), "GET", gitPath, "", true, gitStatus)
			send(portOf(api), "PATCH", prPath+"1", `{"title":"updated"}`, false, apiStatus)
			send(portOf(api), "PATCH", prPath+"2", `{"title":"updated"}`, false, http.StatusForbidden)
			send(portOf(api), "POST", "/graphql", "{}", false, http.StatusForbidden)
			send(portOf(api), "GET", "/other-read", "", false, http.StatusNoContent)
			if hits.Load() != wantHits || lookups.Load() != wantLookups {
				t.Errorf("upstream hits=%d lookups=%d, want %d and %d", hits.Load(), lookups.Load(), wantHits, wantLookups)
			}
		})
	}
}
