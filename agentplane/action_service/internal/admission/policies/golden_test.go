package policies

import (
	_ "embed"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies/goldenpb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/github_observer/publicrepo"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

// golden.json contains the policy package's Go-owned parsing and evaluation contract vectors.
//
//go:embed golden.json
var goldenJSON []byte

func loadGolden(t *testing.T) *goldenpb.Golden {
	t.Helper()
	var vectors goldenpb.Golden
	if err := protojson.Unmarshal(goldenJSON, &vectors); err != nil {
		t.Fatal(err)
	}
	return &vectors
}

func fixtureAction(action *action_servicepb.ActionIdentity) store.ActionIdentity {
	return store.ActionIdentity{Group: action.Group, Name: action.Name}
}

func TestGrantsParseAccordingToFixture(t *testing.T) {
	vectors := loadGolden(t).Grants
	for name, vector := range vectors {
		t.Run(name, func(t *testing.T) {
			got := goldenpb.ParseCase_OUTCOME_ACCEPTED
			if _, err := ParseRule(vector.Grant, time.Second); err != nil {
				got = goldenpb.ParseCase_OUTCOME_REFUSED
			}
			if got != vector.Outcome {
				t.Errorf("fixture says %s; Go got %s", vector.Outcome, got)
			}
		})
	}
}

func evaluationArguments(t *testing.T, vector *goldenpb.EvaluationCase) map[string]any {
	t.Helper()
	if args := vector.GetArguments(); args != nil {
		return args.AsMap()
	}
	decoded, err := jsonschema.UnmarshalJSON(strings.NewReader(vector.GetArgumentsJson()))
	if err != nil {
		t.Fatal(err)
	}
	return decoded.(map[string]any)
}

func TestPoliciesEvaluateAccordingToFixture(t *testing.T) {
	vectors := loadGolden(t).Evaluations
	for name, vector := range vectors {
		t.Run(name, func(t *testing.T) {
			var got *goldenpb.EvaluationOutcome
			if policy, err := ParseRule(vector.Grant, time.Second); err != nil {
				refused := "refused: " + err.Error()
				got = &goldenpb.EvaluationOutcome{Result: &goldenpb.EvaluationOutcome_Raised{Raised: refused}}
			} else {
				got = outcomeOf(policy.evaluate(t.Context(), fixtureAction(vector.Action), nil, evaluationArguments(t, vector), fakeGitHub(t, vector.Visibility)))
			}
			want := vector.Outcome
			if vector.Grant.GetAutoApprove().GetArgumentSchema() != nil {
				// Validator prose can change between versions; the fixture still requires the same outcome kind.
				if want.GetNotMatched() != "" && got.GetNotMatched() != "" || want.GetRaised() != "" && got.GetRaised() != "" {
					return
				}
			}
			if !proto.Equal(want, got) {
				t.Errorf("fixture says\n%s\nGo got\n%s", protojson.Format(want), protojson.Format(got))
			}
		})
	}
}

func TestProviderDecidesAccordingToFixture(t *testing.T) {
	for name, vector := range loadGolden(t).Decisions {
		t.Run(name, func(t *testing.T) {
			var bindings []Binding
			for _, binding := range vector.Bindings {
				resolved := Binding{Namespace: vector.Namespace, Name: binding.Name, ResourceVersion: binding.ResourceVersion}
				for _, set := range binding.PolicySets {
					parsed := PolicySet{Namespace: vector.Namespace, Name: set.Name, Generation: set.Generation}
					for number, grant := range set.Spec.Grants {
						if grant.GetAutoApprove() == nil {
							continue
						}
						policy, err := ParseRule(grant, time.Second)
						if err != nil {
							t.Fatalf("grants[%d]: %v", number, err)
						}
						parsed.Policies = append(parsed.Policies, reader.NumberedRule[Policy]{Number: number, Rule: policy})
					}
					resolved.PolicySets = append(resolved.PolicySets, parsed)
				}
				bindings = append(bindings, resolved)
			}
			provider := NewProvider(fakeGitHub(t, vector.Visibility))
			got := &goldenpb.DecisionOutcome{}
			switch decision := provider.Decide(t.Context(), bindings, fixtureAction(vector.Action), nil, vector.Arguments.AsMap()).(type) {
			case Allow:
				if err := decision.Vote.Validate(); err != nil {
					t.Fatal(err)
				}
				if decision.Vote.Verdict != store.VerdictAllow {
					t.Fatalf("unexpected verdict: %v", decision.Vote.Verdict)
				}
				policy := decision.Vote.Policy
				evidence, err := policy.Evidence.Proto()
				if err != nil {
					t.Fatal(err)
				}
				got.Result = &goldenpb.DecisionOutcome_Allow{Allow: &action_servicepb.PolicyDecision{ReasonCode: policy.ReasonCode, ReasonDescription: policy.ReasonDescription, Evidence: evidence}}
			case NoOpinion:
				got.Result = &goldenpb.DecisionOutcome_NoOpinion{NoOpinion: decision.ReasonDescription}
			}
			if !proto.Equal(got, vector.Outcome) {
				t.Errorf("fixture says\n%s\nGo got\n%s", protojson.Format(vector.Outcome), protojson.Format(got))
			}
		})
	}
}

func outcomeOf(outcome Outcome) *goldenpb.EvaluationOutcome {
	got := &goldenpb.EvaluationOutcome{}
	switch outcome := outcome.(type) {
	case Matched:
		match := &goldenpb.EvaluationOutcome_Match{Explanation: outcome.Explanation}
		if repo := outcome.Repository; repo != nil {
			match.Repository = &action_servicepb.MatchedRepository{Owner: repo.Owner, Repository: repo.Repository, ConfirmedPublic: repo.ConfirmedPublic}
		}
		got.Result = &goldenpb.EvaluationOutcome_Matched{Matched: match}
	case NotMatched:
		got.Result = &goldenpb.EvaluationOutcome_NotMatched{NotMatched: outcome.Reason}
	}
	return got
}

// fakeGitHub stands in for GitHub's unauthenticated repository endpoint, confirming only named fixture repositories.
func fakeGitHub(t *testing.T, visibility *goldenpb.Visibility) Visibility {
	t.Helper()
	confirmed := sets.New[[2]string]()
	for _, pair := range visibility.Public {
		confirmed.Insert([2]string{fold(pair.Owner), fold(pair.Repository)})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if visibility.Unavailable {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, path, _ := strings.Cut(r.URL.EscapedPath(), "/repos/")
		escapedOwner, escapedRepository, _ := strings.Cut(path, "/")
		owner, ownerErr := url.PathUnescape(escapedOwner)
		repository, repositoryErr := url.PathUnescape(escapedRepository)
		if ownerErr != nil || repositoryErr != nil {
			t.Errorf("path %s: %v %v", r.URL.EscapedPath(), ownerErr, repositoryErr)
		}
		if !confirmed.Has([2]string{fold(owner), fold(repository)}) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := w.Write([]byte(`{"private": false}`)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	visibilityService, err := publicrepo.NewVisibility(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return visibilityService
}
