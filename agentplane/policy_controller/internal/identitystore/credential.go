package identitystore

import (
	"encoding/json"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Credential is the storage envelope. The spec is the PolicyService protobuf contract.
type CredentialObject struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec *policypb.EgressCredentialSpec
}

type credentialJSON struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              json.RawMessage `json:"spec"`
}

func (c CredentialObject) MarshalJSON() ([]byte, error) {
	spec, err := protojson.Marshal(c.Spec)
	if err != nil {
		return nil, err
	}
	return json.Marshal(credentialJSON{TypeMeta: c.TypeMeta, ObjectMeta: c.ObjectMeta, Spec: spec})
}

func (c *CredentialObject) UnmarshalJSON(data []byte) error {
	var envelope credentialJSON
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	spec := &policypb.EgressCredentialSpec{}
	if err := protojson.Unmarshal(envelope.Spec, spec); err != nil {
		return err
	}
	c.TypeMeta, c.ObjectMeta, c.Spec = envelope.TypeMeta, envelope.ObjectMeta, spec
	return nil
}

func (c *CredentialObject) DeepCopyObject() runtime.Object {
	copy := *c
	copy.ObjectMeta = *c.ObjectMeta.DeepCopy()
	if c.Spec != nil {
		copy.Spec = proto.CloneOf(c.Spec)
	}
	return &copy
}
