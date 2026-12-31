package main

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var (
	now          = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	roamingTaint = corev1.Taint{Key: roamingTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule}
)

func node(name string, ready corev1.ConditionStatus, taints ...corev1.Taint) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.NodeSpec{Taints: taints},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}},
		},
	}
}

func lease(name string, renewedAgo time.Duration) *coordinationv1.Lease {
	renewed := metav1.NewMicroTime(now.Add(-renewedAgo))
	duration := int32(40)
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: nodeLeaseNamespace, Name: name},
		Spec:       coordinationv1.LeaseSpec{RenewTime: &renewed, LeaseDurationSeconds: &duration},
	}
}

func reconcileNode(t *testing.T, c client.Client, name string) (*corev1.Node, reconcile.Result) {
	t.Helper()
	r := &Reconciler{Client: c, Now: func() time.Time { return now }}
	result, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got corev1.Node
	if err := c.Get(context.Background(), types.NamespacedName{Name: name}, &got); err != nil {
		t.Fatal(err)
	}
	return &got, result
}

func TestReconcile(t *testing.T) {
	for _, tc := range []struct {
		name        string
		objects     []client.Object
		wantTainted bool
		// Zero means no timed requeue: a Lease or Node event is what wakes the node next.
		wantRequeue time.Duration
	}{
		{
			name:        "roaming node whose kubelet never renewed a Lease is marked out of service",
			objects:     []client.Object{node("laptop", corev1.ConditionUnknown, roamingTaint)},
			wantTainted: true,
		},
		{
			name:        "silence below the threshold waits until it would be reached",
			objects:     []client.Object{node("laptop", corev1.ConditionUnknown, roamingTaint), lease("laptop", 4*time.Minute)},
			wantRequeue: time.Minute,
		},
		{
			name:        "stale Lease on a node still reported Ready waits for the lifecycle controller",
			objects:     []client.Object{node("laptop", corev1.ConditionTrue, roamingTaint), lease("laptop", 6*time.Minute)},
			wantRequeue: readyRecheck,
		},
		{
			name:        "a Lease renewed minutes ago leaves the taint (hysteresis)",
			objects:     []client.Object{node("laptop", corev1.ConditionUnknown, roamingTaint, outOfServiceTaint), lease("laptop", 2*time.Minute)},
			wantTainted: true,
		},
		{
			name:    "a node without the roaming taint is never marked",
			objects: []client.Object{node("server", corev1.ConditionUnknown), lease("server", time.Hour)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.objects[0].GetName()
			c := fake.NewClientBuilder().WithObjects(tc.objects...).Build()
			got, result := reconcileNode(t, c, name)
			if tainted := hasTaint(got.Spec.Taints, outOfServiceTaint.Key); tainted != tc.wantTainted {
				t.Errorf("out-of-service taint present = %v, want %v (taints %v)", tainted, tc.wantTainted, got.Spec.Taints)
			}
			if value, present := got.Labels[offlineLabel]; present != tc.wantTainted || (present && value != "true") {
				t.Errorf("offline label = %q, present = %v, want offline = %v", value, present, tc.wantTainted)
			}
			if result.RequeueAfter != tc.wantRequeue {
				t.Errorf("RequeueAfter = %v, want %v", result.RequeueAfter, tc.wantRequeue)
			}
		})
	}
}

func TestOutOfServiceTaintAcrossLeaseRenewal(t *testing.T) {
	unreachable := corev1.Taint{Key: corev1.TaintNodeUnreachable, Effect: corev1.TaintEffectNoExecute}
	laptop := node("laptop", corev1.ConditionUnknown, roamingTaint, unreachable)
	laptop.Labels = map[string]string{"kubernetes.io/hostname": laptop.Name}
	heartbeat := lease(laptop.Name, time.Hour)
	c := fake.NewClientBuilder().WithObjects(laptop, heartbeat).Build()

	got, result := reconcileNode(t, c, laptop.Name)
	index := slices.IndexFunc(got.Spec.Taints, func(t corev1.Taint) bool { return t.Key == corev1.TaintNodeOutOfService })
	if index < 0 {
		t.Fatalf("stale node missing out-of-service taint: %v", got.Spec.Taints)
	}
	if taint := got.Spec.Taints[index]; taint.Effect != corev1.TaintEffectNoExecute || taint.TimeAdded == nil || result.RequeueAfter != 0 {
		t.Fatalf("stale node taint = %+v, requeue = %v", taint, result.RequeueAfter)
	}

	if !maps.Equal(got.Labels, map[string]string{"kubernetes.io/hostname": laptop.Name, offlineLabel: "true"}) {
		t.Fatalf("stale node labels = %v", got.Labels)
	}

	renewed := metav1.NewMicroTime(now)
	heartbeat.Spec.RenewTime = &renewed
	if err := c.Update(context.Background(), heartbeat); err != nil {
		t.Fatal(err)
	}
	got, result = reconcileNode(t, c, laptop.Name)
	if !maps.Equal(got.Labels, laptop.Labels) {
		t.Errorf("after renewal labels = %v, want %v", got.Labels, laptop.Labels)
	}
	if len(got.Spec.Taints) != 2 || !slices.Contains(got.Spec.Taints, roamingTaint) || !slices.Contains(got.Spec.Taints, unreachable) || result.RequeueAfter != 0 {
		t.Errorf("after renewal taints = %v, requeue = %v", got.Spec.Taints, result.RequeueAfter)
	}
}

func TestRepairOfflineLabel(t *testing.T) {
	added := metav1.NewTime(now.Add(-time.Hour))
	taint := outOfServiceTaint
	taint.TimeAdded = &added
	laptop := node("laptop", corev1.ConditionUnknown, roamingTaint, taint)
	laptop.Labels = map[string]string{offlineLabel: "false"}
	c := fake.NewClientBuilder().WithObjects(laptop).Build()

	got, _ := reconcileNode(t, c, laptop.Name)
	if got.Labels[offlineLabel] != "true" || len(got.Spec.Taints) != 2 || !got.Spec.Taints[1].TimeAdded.Equal(&added) {
		t.Fatalf("repair changed taint or missed label: labels %v, taints %v", got.Labels, got.Spec.Taints)
	}
	again, _ := reconcileNode(t, c, laptop.Name)
	if again.ResourceVersion != got.ResourceVersion {
		t.Errorf("already marked node was patched again")
	}
}

func TestRemoveOrphanedOfflineLabel(t *testing.T) {
	laptop := node("laptop", corev1.ConditionTrue, roamingTaint)
	laptop.Labels = map[string]string{offlineLabel: "true"}
	c := fake.NewClientBuilder().WithObjects(laptop, lease(laptop.Name, time.Second)).Build()
	got, result := reconcileNode(t, c, laptop.Name)
	if _, present := got.Labels[offlineLabel]; present || result.RequeueAfter != staleAfter-time.Second {
		t.Errorf("active node labels = %v, requeue = %v", got.Labels, result.RequeueAfter)
	}
}

func TestDoNotLabelNonRoamingNodeUnderMaintenance(t *testing.T) {
	server := node("server", corev1.ConditionUnknown, outOfServiceTaint)
	c := fake.NewClientBuilder().WithObjects(server).Build()
	got, _ := reconcileNode(t, c, server.Name)
	if _, present := got.Labels[offlineLabel]; present || !slices.Equal(got.Spec.Taints, server.Spec.Taints) {
		t.Errorf("non-roaming node changed: labels %v, taints %v", got.Labels, got.Spec.Taints)
	}
}
