package reader

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// messageLimit is the CRD's maxLength for a condition message.
const messageLimit = 32768

// Condition statuses as PolicyService stores them.
const (
	conditionTrue  = "True"
	conditionFalse = "False"
)

// Condition is the condition a reader keeps on each PolicyBinding through PolicyService.
type Condition struct {
	// Type is the condition type, such as EnvironmentReady.
	Type string
	// Rules names the reader's rules in a ready condition's message, such as "action policies".
	Rules string
	// Reason is a ready condition's reason, such as Enforced.
	Reason string
}

// judge is the condition a binding's named sets give this reader: ready when every set exists and
// parses. The sets that do parse grant either way.
func judge[R any](c Condition, resolved Resolution[R]) *resourcepb.Condition {
	if len(resolved.Missing) == 0 && len(resolved.Refused) == 0 {
		if len(resolved.Sets) == 0 {
			return &resourcepb.Condition{Type: c.Type, Status: conditionFalse, Reason: resolution.PolicySetUnavailable, Message: "missing PolicySet references"}
		}
		return &resourcepb.Condition{
			Type: c.Type, Status: conditionTrue, Reason: c.Reason,
			Message: fmt.Sprintf("%s: %d", c.Rules, resolved.Rules()),
		}
	}
	var unavailable []string
	if len(resolved.Missing) > 0 {
		unavailable = append(unavailable, "missing PolicySets: "+strings.Join(resolved.Missing, ", "))
	}
	for _, refusal := range resolved.Refused {
		unavailable = append(unavailable, fmt.Sprintf("PolicySet %s refused: %s", refusal.Set, refusal.Reason))
	}
	message := strings.Join(unavailable, "; ")
	return &resourcepb.Condition{
		Type: c.Type, Status: conditionFalse, Reason: resolution.PolicySetUnavailable,
		Message: strings.ToValidUTF8(message[:min(len(message), messageLimit)], ""),
	}
}

// reportReadiness keeps the condition on the queued bindings until the queue shuts down. A binding
// is judged again whenever it or any PolicySet changes, and a write that fails is retried with
// backoff.
func (r *rules[R]) reportReadiness(ctx context.Context) {
	for {
		name, shutdown := r.queue.Get()
		if shutdown {
			return
		}
		if err := r.apply(ctx, name); err != nil {
			slog.Warn("PolicyBinding condition write failed", "binding", name, "condition", r.condition.Type, "error", err)
			r.queue.AddRateLimited(name)
		} else {
			r.queue.Forget(name)
		}
		r.queue.Done(name)
	}
}

// apply reports a changed condition fenced to the binding incarnation and generation it observed.
func (r *rules[R]) apply(ctx context.Context, name string) error {
	if err := r.watches.waitCurrent(ctx); err != nil {
		return err
	}
	r.index.mu.RLock()
	binding, found := r.index.bindings[name]
	resolved := r.index.catalog.ResolvePinned(binding.GetSpec().GetPolicySetRefs())
	r.index.mu.RUnlock()
	if !found {
		return nil
	}
	condition := judge(r.condition, resolved)
	for _, known := range binding.GetStatus().GetConditions() {
		if known.GetType() == condition.GetType() && known.GetObservedGeneration() == binding.GetGeneration() &&
			known.GetStatus() == condition.GetStatus() && known.GetReason() == condition.GetReason() && known.GetMessage() == condition.GetMessage() {
			return nil
		}
	}
	_, err := r.watches.policy.ReportPolicyBindingCondition(ctx, &policypb.ReportPolicyBindingConditionRequest{
		Name: binding.GetIdentity().GetName(), Uid: binding.GetIdentity().GetUid(), Generation: binding.GetGeneration(), Condition: condition,
	})
	// An update or removal has its own watch event. A condition for the old binding can be forgotten.
	switch status.Code(err) {
	case codes.NotFound, codes.Aborted:
		return nil
	default:
		return err
	}
}
