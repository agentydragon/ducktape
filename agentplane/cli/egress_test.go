package cli

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

// rulesWith is ProtoJSON for one rule that carries a credential with these targets.
func rulesWith(targets string) string {
	return fmt.Sprintf(`{"subject":{"namespace":"test-ns","name":"test-sandbox"},"policies":[{"name":"test-policy","rules":[
		{"hosts":["api.example.test"],"methods":{"values":["GET"]},"credential":{"name":"test-credential","description":"d","placeholder":"agentplane-credential-test-credential","targets":%s}},
		{"hosts":["open.example.test"],"credential":null}]}]}`, targets)
}

func TestRulesTextShowsHowToPresentTheCredential(t *testing.T) {
	const rule = "test-policy  api.example.test  GET  *  credential test-credential: send "
	const openRule = "test-policy  open.example.test  *  *"
	cases := []struct{ name, targets, want string }{
		{
			"scheme token", `[{"method":"METHOD_SCHEME_TOKEN","header":"Authorization","scheme":"Bearer"}]`,
			"Authorization: Bearer agentplane-credential-test-credential",
		},
		{
			"whole header value", `[{"method":"METHOD_WHOLE_VALUE","header":"X-Test-Key"}]`,
			"X-Test-Key: agentplane-credential-test-credential",
		},
		{
			"basic username", `[{"method":"METHOD_BASIC_USERNAME","header":"Authorization"}]`,
			"Authorization: Basic with the username agentplane-credential-test-credential",
		},
		{
			"basic password", `[{"method":"METHOD_BASIC_PASSWORD","header":"Authorization"}]`,
			"Authorization: Basic with the password agentplane-credential-test-credential",
		},
		{
			"basic whole", `[{"method":"METHOD_BASIC_WHOLE","header":"Authorization"}]`,
			"Authorization: Basic with the whole user:password agentplane-credential-test-credential",
		},
		{
			"JSON field", `[{"method":"METHOD_JSON_FIELD","field":"token"}]`,
			`the top-level JSON field "token" as agentplane-credential-test-credential`,
		},
		{
			"several targets are alternatives",
			`[{"method":"METHOD_SCHEME_TOKEN","header":"Authorization","scheme":"Bearer"},{"method":"METHOD_WHOLE_VALUE","header":"X-Test-Key"}]`,
			"Authorization: Bearer agentplane-credential-test-credential  or  X-Test-Key: agentplane-credential-test-credential",
		},
		{
			"a method from a newer service is named", `[{"method":99}]`,
			"99 agentplane-credential-test-credential (see --json)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rules := &egressrulespb.GetRulesResponse{}
			if err := protojson.Unmarshal([]byte(rulesWith(tc.targets)), rules); err != nil {
				t.Fatal(err)
			}
			stdout, err := rulesText(rules)
			want := "subject test-ns/test-sandbox\n" + rule + tc.want + "  d\n" + openRule
			if err != nil || strings.TrimSpace(stdout) != want {
				t.Errorf("stdout %q, error %v; want %q", stdout, err, want)
			}
		})
	}
}

func TestRulesTextNamesAnIdentityCaller(t *testing.T) {
	stdout, err := rulesText(&egressrulespb.GetRulesResponse{
		Caller:   &egressrulespb.GetRulesResponse_Identity{Identity: &identitypb.Identity{Name: "test-agent", Uid: "test-uid"}},
		Policies: []*egressrulespb.Policy{{Name: "test-policy", Rules: []*egressrulespb.Rule{{Hosts: []string{"open.example.test"}}}}},
	})
	if want := "identity  test-agent  test-uid\ntest-policy  open.example.test  *  *"; err != nil || strings.TrimSpace(stdout) != want {
		t.Errorf("stdout %q, error %v; want %q", stdout, err, want)
	}
}

func TestRulesTextShowsPostgresConnectionDetailsAndPasswordPlaceholder(t *testing.T) {
	rules := &egressrulespb.GetRulesResponse{
		Caller: &egressrulespb.GetRulesResponse_Subject{Subject: &identitypb.ServiceAccount{Namespace: "test-ns", Name: "db-reader"}},
		Policies: []*egressrulespb.Policy{{Name: "database", Rules: []*egressrulespb.Rule{{
			Postgres: &egressrulespb.PostgresRule{
				Host: "postgres.example.test", Port: 6432, Databases: []string{"application", "analytics"},
				Username: "app-reader", ClusterInternal: true,
			},
			Credential: &egressrulespb.Credential{
				Name: "db-reader", Placeholder: "agentplane-credential-db-reader", Description: "read-only database login",
				Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_POSTGRES_PASSWORD}},
			},
		}}}},
	}
	stdout, err := rulesText(rules)
	want := "subject test-ns/db-reader\ndatabase  postgres postgres.example.test:6432  databases \"application\",\"analytics\"  username \"app-reader\"  cluster-internal  credential db-reader: send PostgreSQL password agentplane-credential-db-reader  read-only database login"
	if err != nil || strings.TrimSpace(stdout) != want {
		t.Errorf("stdout %q, error %v; want %q", stdout, err, want)
	}
}

// egressFake records the actual gRPC metadata received from the CLI.
type egressFake struct {
	egressrulespb.UnimplementedEgressRulesServer
	response *egressrulespb.GetRulesResponse
	unaryLog
	err error
}

func (f *egressFake) GetRules(_ context.Context, _ *egressrulespb.GetRulesRequest) (*egressrulespb.GetRulesResponse, error) {
	return f.response, f.err
}

func newEgressFake(t *testing.T) (*egressFake, string) {
	t.Helper()
	for _, variable := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(variable, "")
	}
	fake := &egressFake{response: &egressrulespb.GetRulesResponse{}}
	server := fake.newServer()
	egressrulespb.RegisterEgressRulesServer(server, fake)
	address := grpcserver.Serve(t, server)
	return fake, "http://" + address
}

func TestEgressRulesUsesGRPCAndDisplaysTheResponse(t *testing.T) {
	fake, endpoint := newEgressFake(t)
	if err := protojson.Unmarshal([]byte(rulesWith(`[]`)), fake.response); err != nil {
		t.Fatal(err)
	}
	code, output, stderr := invoke(egressEnv(endpoint), "egress", "rules", "--json")
	if code != 0 || decodeObject(t, output)["subject"] == nil || strings.Join(fake.authorization(), ",") != "Bearer "+testCredential {
		t.Fatalf("exit %d, output %q, stderr %q, authorization %v", code, output, stderr, fake.authorization())
	}
	code, output, _ = invoke(egressEnv(endpoint), "egress", "rules")
	if code != 0 || !strings.Contains(output, "api.example.test") {
		t.Errorf("exit %d, output %q", code, output)
	}
	fake.response.Policies = nil
	code, output, _ = invoke(egressEnv(endpoint), "egress", "rules", "--json")
	if code != 0 || !strings.Contains(output, `"policies":[]`) {
		t.Errorf("empty rules: exit %d, output %q", code, output)
	}
	fake.err = status.Error(codes.PermissionDenied, "refused")
	code, _, _ = invoke(egressEnv(endpoint), "egress", "rules")
	if code != invocation.ExitRefused {
		t.Errorf("refusal exit %d", code)
	}
}

func TestEgressGuidesAreAvailableWithoutServiceConfiguration(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"guide", "/egress/credentials.md"}, "/egress/credentials.md"},
	} {
		code, stdout, stderr := invoke(guideEnv(t), tc.args...)
		if code != 0 || !strings.Contains(stdout, tc.want) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, stdout, stderr)
		}
	}
	code, _, _ := invoke(guideEnv(t), "guide", "/egress/unknown.md")
	if code != 2 {
		t.Errorf("unknown guide: exit %d, want 2", code)
	}
}

func TestAccountRequestPinsCurrentIdentityWithDeadline(t *testing.T) {
	e, endpoint := newEgressFake(t)
	fake, actions := newActionFake(t)
	env := actionsEnv(actions)
	maps.Copy(env, egressEnv(endpoint))
	account := strings.Repeat("a", 56) + "-reader"
	args := []string{"actions", "request-k8s-account", account, "--namespace", "policies", "--duration", "15m", "--reason", "inspect logs", "--json"}
	if code, _, _ := invoke(env, args...); code == 0 {
		t.Fatal("missing identity accepted")
	}
	e.response.Caller = &egressrulespb.GetRulesResponse_Identity{Identity: &identitypb.Identity{Name: "agent", Uid: "test-uid"}}
	before := time.Now().Add(15 * time.Minute).Truncate(time.Second)
	fake.submit = func(_ context.Context, r *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.SubmitActionRequestResponse, error) {
		if r.Action.Group != "kubernetes_admin" || r.Action.Name != "resources_create_or_update" {
			t.Errorf("wrong action %v", r.Action)
		}
		if len(r.Title) > 60 || !strings.Contains(r.GetDescription(), "k8s-account-"+account) || !strings.Contains(r.Title, "see details") {
			t.Errorf("long account not identified clearly: %q %q", r.Title, r.GetDescription())
		}
		resource := decodeObject(t, r.Arguments.Fields["resource"].GetStringValue())
		spec := resource["spec"].(map[string]any)["forProvider"].(map[string]any)
		id := spec["subject"].(map[string]any)["identity"].(map[string]any)
		sets := spec["policySets"].([]any)
		expires, err := time.Parse(time.RFC3339, spec["expiresAt"].(string))
		if resource["kind"] != "PolicyBinding" || resource["metadata"].(map[string]any)["namespace"] != "policies" || id["uid"] != "test-uid" || len(sets) != 1 || sets[0] != "k8s-account-"+account || err != nil || expires.Before(before) || expires.After(time.Now().Add(15*time.Minute)) {
			t.Errorf("unexpected request %v", resource)
		}
		return &action_servicepb.SubmitActionRequestResponse{ActionRequest: submittedReceipt(r)}, nil
	}
	if code, _, stderr := invoke(env, args...); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}
