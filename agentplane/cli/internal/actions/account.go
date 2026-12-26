package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"
)

var accountLabel = regexp.MustCompile("^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$")

func (a *commands) requestAccountCommand() *cobra.Command {
	var namespace, reason string
	var duration time.Duration
	cmd := &cobra.Command{
		Use:   "request-k8s-account ACCOUNT --namespace POLICY_NAMESPACE --duration 15m --reason TEXT",
		Short: "Request temporary use of a named Kubernetes account for the current Identity",
		Long:  "Submit a PolicyBinding for the existing k8s-account-ACCOUNT set through the Kubernetes approval Action. Expiry runs from submission. Check actions result, then egress rules for effective access.",
		Args:  cobra.ExactArgs(1),
		RunE: a.actionCommand(func(ctx context.Context, client action_servicepb.ActionServiceClient, args []string) error {
			if !accountLabel.MatchString(namespace) || !accountLabel.MatchString(args[0]) || strings.TrimSpace(reason) == "" || duration < time.Second {
				return invocation.UsageFailure("specify an account and policy namespace (DNS labels), a reason, and a duration of at least one second")
			}
			conn, err := a.ConnectGRPC("EGRESS_GRPC")
			if err != nil {
				return err
			}
			defer conn.Close()
			rules, err := egressrulespb.NewEgressRulesClient(conn).GetRules(ctx, &egressrulespb.GetRulesRequest{})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			id := rules.GetIdentity()
			if id.GetUid() == "" || id.GetName() == "" {
				return invocation.InvalidResponse("egress rules did not identify an Identity with a UID")
			}
			key := uuid.NewString()
			name := "temporary-" + key
			set := "k8s-account-" + args[0]
			expiry := time.Now().UTC().Add(duration).Format(time.RFC3339)
			resource, err := json.Marshal(map[string]any{
				"apiVersion": "agentplane.m.allegedly.works/v1alpha1", "kind": "PolicyBinding",
				"metadata": map[string]string{"name": name, "namespace": namespace},
				"spec": map[string]any{"forProvider": map[string]any{
					"subject":    map[string]any{"identity": map[string]string{"uid": id.GetUid()}},
					"policySets": []string{set}, "expiresAt": expiry,
				}},
			})
			if err != nil {
				return err
			}
			arguments, err := structpb.NewStruct(map[string]any{"resource": string(resource)})
			if err != nil {
				return err
			}
			description := fmt.Sprintf("Bind %s to %s (%s) until %s via %s/%s.\n%s", set, id.GetName(), id.GetUid(), expiry, namespace, name, reason)
			title := fmt.Sprintf("Use %s for %s", set, duration)
			// Never present a truncated set name as the account being approved.
			if len(title) > 60 {
				title = fmt.Sprintf("K8s account for %s (see details)", duration)
			}
			a.AnnounceKey(key)
			receipt, err := a.post(ctx, client, &action_servicepb.SubmitActionRequestRequest{
				IdempotencyKey: key, Action: &action_servicepb.ActionIdentity{Group: "kubernetes_admin", Name: "resources_create_or_update"},
				Title: title, Description: &description, Arguments: arguments,
			})
			if err != nil {
				return err
			}
			return a.printReceipt(receipt)
		}),
	}
	cmd.Flags().StringVar(&namespace, "namespace", "", "namespace of the account-use PolicySet")
	cmd.Flags().DurationVar(&duration, "duration", 0, "lifetime from submission")
	cmd.Flags().StringVar(&reason, "reason", "", "why this task needs the account")
	return cmd
}
