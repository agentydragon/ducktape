package reader

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// messageLimit is the CRD's maxLength for a condition message.
const messageLimit = 32768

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
func judge[R any](c Condition, resolution Resolution[R]) metav1.Condition {
	if len(resolution.Missing) == 0 && len(resolution.Refused) == 0 {
		if len(resolution.Sets) == 0 {
			return metav1.Condition{Type: c.Type, Status: metav1.ConditionFalse, Reason: policyapi.PolicySetUnavailable, Message: "missing PolicySet references"}
		}
		return metav1.Condition{
			Type: c.Type, Status: metav1.ConditionTrue, Reason: c.Reason,
			Message: fmt.Sprintf("%s: %d", c.Rules, resolution.Rules()),
		}
	}
	var unavailable []string
	if len(resolution.Missing) > 0 {
		unavailable = append(unavailable, "missing PolicySets: "+strings.Join(resolution.Missing, ", "))
	}
	for _, refusal := range resolution.Refused {
		unavailable = append(unavailable, fmt.Sprintf("PolicySet %s refused: %s", refusal.Set, refusal.Reason))
	}
	message := strings.Join(unavailable, "; ")
	return metav1.Condition{
		Type: c.Type, Status: metav1.ConditionFalse, Reason: policyapi.PolicySetUnavailable,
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
	resolved := r.index.catalog.ResolvePinned(binding.Spec.PolicySetRefs)
	r.index.mu.RUnlock()
	if !found {
		return nil
	}
	condition := judge(r.condition, resolved)
	known := meta.FindStatusCondition(binding.Status.Conditions, condition.Type)
	if known != nil && known.ObservedGeneration == binding.Generation && known.Status == condition.Status &&
		known.Reason == condition.Reason && known.Message == condition.Message {
		return nil
	}
	_, err := r.watches.policy.ReportPolicyBindingCondition(ctx, &policypb.ReportPolicyBindingConditionRequest{
		Name: binding.Name, Uid: string(binding.UID), Generation: binding.Generation,
		Condition: &resourcepb.Condition{
			Type: condition.Type, Status: string(condition.Status), Reason: condition.Reason, Message: condition.Message,
		},
	})
	// An update or removal has its own watch event. A condition for the old binding can be forgotten.
	switch status.Code(err) {
	case codes.NotFound, codes.Aborted:
		return nil
	default:
		return err
	}
}
