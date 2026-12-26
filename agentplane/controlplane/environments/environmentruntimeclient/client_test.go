package environmentruntimeclient

import "testing"

func TestExpandTarget(t *testing.T) {
	if got := ExpandTarget("test-proxy.{namespace}.svc:8082", "test-namespace"); got != "test-proxy.test-namespace.svc:8082" {
		t.Fatalf("target = %q", got)
	}
}
