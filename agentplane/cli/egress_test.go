package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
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
	response      *egressrulespb.GetRulesResponse
	authorization []string
	err           error
}

func (f *egressFake) GetRules(ctx context.Context, _ *egressrulespb.GetRulesRequest) (*egressrulespb.GetRulesResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.authorization = md.Get("authorization")
	return f.response, f.err
}

func newEgressFake(t *testing.T) (*egressFake, string) {
	t.Helper()
	for _, variable := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(variable, "")
	}
	server := grpc.NewServer()
	fake := &egressFake{response: &egressrulespb.GetRulesResponse{}}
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
	if code != 0 || decodeObject(t, output)["subject"] == nil || strings.Join(fake.authorization, ",") != "Bearer "+testCredential {
		t.Fatalf("exit %d, output %q, stderr %q, authorization %v", code, output, stderr, fake.authorization)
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
		{[]string{"egress", "guide"}, "# Agentplane egress"},
		{[]string{"egress", "guide", "credentials"}, "# Use credentials through the proxy"},
	} {
		code, stdout, stderr := invoke(nil, tc.args...)
		if code != 0 || !strings.Contains(stdout, tc.want) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, stdout, stderr)
		}
	}
	code, _, _ := invoke(nil, "egress", "guide", "unknown")
	if code != 2 {
		t.Errorf("unknown guide: exit %d, want 2", code)
	}
}
