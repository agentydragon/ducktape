package workloadprovisioner

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestCertificateReadinessEventFiltersAndTransitions(t *testing.T) {
	pending := workloadCertificate(false, true)
	ready := workloadCertificate(true, true)
	unrelatedReady := workloadCertificate(true, false)

	for _, test := range []struct {
		name string
		old  interface{}
		new  interface{}
		want bool
	}{
		{name: "ready add", new: ready, want: true},
		{name: "ready transition", old: pending, new: ready, want: true},
		{name: "other certificate", new: unrelatedReady},
		{name: "already ready update", old: ready, new: ready},
		{name: "pending update", old: pending, new: pending},
		{name: "wrong object", new: "certificate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := certificateReadinessEvent(test.old, test.new); got != test.want {
				t.Fatalf("certificateReadinessEvent() = %v, want %v", got, test.want)
			}
		})
	}
}

func workloadCertificate(ready, owned bool) *unstructured.Unstructured {
	certificate := issuer.NewCertificate()
	if owned {
		certificate.SetLabels(map[string]string{
			issuer.RecordUIDLabel:    "workload-uid",
			issuer.CredentialIDLabel: "credential-id",
		})
	}
	status := "False"
	if ready {
		status = "True"
	}
	certificate.Object["status"] = map[string]interface{}{
		"conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": status}},
	}
	return certificate
}
