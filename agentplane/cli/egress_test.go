package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

// rulesWith is ProtoJSON for one rule that carries a credential with these targets.
func rulesWith(targets string) string {
	return fmt.Sprintf(`{"identity":{"name":"test-agent","uid":"test-uid"},"policies":[{"name":"test-policy","rules":[
		{"hosts":["api.example.test"],"methods":{"values":["GET"]},"credential":{"name":"test-credential","description":"d","placeholder":"agentplane-credential-test-credential","targets":%s}},
		{"hosts":["open.example.test"],"credential":null}]}]}`, targets)
}

// egressFake records the actual gRPC metadata received from the CLI.
type egressFake struct {
	egressrulespb.UnimplementedEgressRulesServiceServer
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
	egressrulespb.RegisterEgressRulesServiceServer(server, fake)
	address := grpcserver.Serve(t, server)
	return fake, "http://" + address
}

func TestEgressRulesUsesGRPCAndDisplaysTheResponse(t *testing.T) {
	fake, endpoint := newEgressFake(t)
	if err := protojson.Unmarshal([]byte(rulesWith(`[]`)), fake.response); err != nil {
		t.Fatal(err)
	}
	code, output, stderr := invoke(egressEnv(endpoint), "egress", "rules")
	if code != 0 || decodeObject(t, output)["identity"] == nil || strings.Join(fake.authorization(), ",") != "Bearer "+testCredential {
		t.Fatalf("exit %d, output %q, stderr %q, authorization %v", code, output, stderr, fake.authorization())
	}
	fake.response.Policies = nil
	code, output, _ = invoke(egressEnv(endpoint), "egress", "rules")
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
