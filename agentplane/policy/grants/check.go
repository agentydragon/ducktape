package grants

import (
	"errors"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
)

// Check guards the authorization boundary, including nested selectors.
func Check(g *pb.Grant) error {
	if g.GetPermission() == nil {
		return errors.New("missing permission")
	}
	return protorange.Range(g.ProtoReflect(), checkConstraint)
}

// CheckBinding rejects constraints an older reader cannot enforce, even inside a pin or selector.
func CheckBinding(spec *pb.PolicyBindingSpec) error {
	if spec == nil {
		return errors.New("missing binding spec")
	}
	return protorange.Range(spec.ProtoReflect(), checkConstraint)
}

func checkConstraint(path protopath.Values) error {
	last := path.Index(-1)
	if last.Step.Kind() == protopath.UnknownAccessStep {
		return errors.New("unrecognized grant constraint")
	}
	field := last.Step.FieldDescriptor()
	if last.Step.Kind() == protopath.ListIndexStep {
		field = path.Index(-2).Step.FieldDescriptor()
	}
	if field != nil && field.Enum() != nil && (!field.IsList() || last.Step.Kind() == protopath.ListIndexStep) && field.Enum().Values().ByNumber(last.Value.Enum()) == nil {
		return errors.New("unrecognized grant operation")
	}
	return nil
}

func Credential(g *pb.Grant) *pb.CredentialRef {
	switch p := g.GetPermission().(type) {
	case *pb.Grant_Http:
		return p.Http.GetCredentialRef()
	case *pb.Grant_Git:
		return p.Git.GetCredentialRef()
	case *pb.Grant_Github:
		return p.Github.GetCredentialRef()
	case *pb.Grant_Postgres:
		return p.Postgres.GetCredentialRef()
	default:
		return nil
	}
}
