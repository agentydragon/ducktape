package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maxTemplateKeyLength = 200

var templateMethods = []string{
	environmentpb.EnvironmentService_GetEnvironmentTemplate_FullMethodName,
	environmentpb.EnvironmentService_CreateEnvironmentTemplate_FullMethodName,
	environmentpb.EnvironmentService_UpdateEnvironmentTemplate_FullMethodName,
	environmentpb.EnvironmentService_DeleteEnvironmentTemplate_FullMethodName,
}

// WithTemplateWriters admits the services that manage templates, such as the Crossplane provider applying their
// declarations.
func WithTemplateWriters(methods auth.Methods, writers []string) (auth.Methods, error) {
	return methods.WithServiceCallers(templateMethods, writers)
}

// templateWriter is the store an admitted template writer writes, and the writer's SPIFFE ID. New requires the store
// whenever writers are configured.
func (s *Service) templateWriter(ctx context.Context, name string) (*recordstore.Store, string, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, "", err
	}
	caller, direct := admission.(auth.ServiceAdmission)
	if !direct || !s.templateWriters.Has(caller.Caller.SPIFFEID) {
		return nil, "", status.Error(codes.PermissionDenied, "caller cannot manage environment templates")
	}
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, "", status.Error(codes.InvalidArgument, "template name must be a DNS subdomain")
	}
	return s.records, caller.Caller.SPIFFEID, nil
}

func (s *Service) GetEnvironmentTemplate(ctx context.Context, request *environmentpb.GetEnvironmentTemplateRequest) (*environmentpb.GetEnvironmentTemplateResponse, error) {
	records, caller, err := s.templateWriter(ctx, request.GetName())
	if err != nil {
		return nil, err
	}
	var template recordstore.Template
	if key := request.GetCreateIdempotencyKey(); key != "" {
		template, err = records.TemplateCreatedBy(ctx, request.GetName(), recordstore.TemplateCreateKey{Caller: caller, Key: key})
	} else {
		template, err = records.Template(ctx, request.GetName())
	}
	if err != nil {
		return nil, templateError(ctx, err)
	}
	message, err := templateMessage(template)
	return &environmentpb.GetEnvironmentTemplateResponse{Template: message}, err
}

func (s *Service) CreateEnvironmentTemplate(ctx context.Context, request *environmentpb.CreateEnvironmentTemplateRequest) (*environmentpb.CreateEnvironmentTemplateResponse, error) {
	records, caller, err := s.templateWriter(ctx, request.GetName())
	if err != nil {
		return nil, err
	}
	spec, err := templateSpec(request.GetSpec())
	if err != nil {
		return nil, err
	}
	var key *recordstore.TemplateCreateKey
	if raw := request.GetIdempotencyKey(); raw != "" {
		if utf8.RuneCountInString(raw) > maxTemplateKeyLength {
			return nil, status.Errorf(codes.InvalidArgument, "idempotency key must be 1 to %d characters", maxTemplateKeyLength)
		}
		key = &recordstore.TemplateCreateKey{Caller: caller, Key: raw}
	}
	template, err := records.CreateTemplate(ctx, request.GetName(), spec, key)
	if err != nil {
		return nil, templateError(ctx, err)
	}
	message, err := templateMessage(template)
	return &environmentpb.CreateEnvironmentTemplateResponse{Template: message}, err
}

func (s *Service) UpdateEnvironmentTemplate(ctx context.Context, request *environmentpb.UpdateEnvironmentTemplateRequest) (*environmentpb.UpdateEnvironmentTemplateResponse, error) {
	records, _, err := s.templateWriter(ctx, request.GetName())
	if err != nil {
		return nil, err
	}
	uid, err := templateUID(request.GetUid())
	if err != nil {
		return nil, err
	}
	spec, err := templateSpec(request.GetSpec())
	if err != nil {
		return nil, err
	}
	template, err := records.UpdateTemplate(ctx, request.GetName(), uid, spec)
	if err != nil {
		return nil, templateError(ctx, err)
	}
	message, err := templateMessage(template)
	return &environmentpb.UpdateEnvironmentTemplateResponse{Template: message}, err
}

func (s *Service) DeleteEnvironmentTemplate(ctx context.Context, request *environmentpb.DeleteEnvironmentTemplateRequest) (*environmentpb.DeleteEnvironmentTemplateResponse, error) {
	records, _, err := s.templateWriter(ctx, request.GetName())
	if err != nil {
		return nil, err
	}
	uid, err := templateUID(request.GetUid())
	if err != nil {
		return nil, err
	}
	if err := records.DeleteTemplate(ctx, request.GetName(), uid); err != nil {
		return nil, templateError(ctx, err)
	}
	return &environmentpb.DeleteEnvironmentTemplateResponse{}, nil
}

func templateUID(raw string) (uuid.UUID, error) {
	uid, err := uuid.Parse(raw)
	if err != nil || uid == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "uid must be a nonzero UUID")
	}
	return uid, nil
}

// templateSpec decodes a requested spec strictly and checks it can start a Sandbox.
func templateSpec(raw *structpb.Struct) (*sandboxapi.SandboxTemplateSpec, error) {
	if raw == nil {
		return nil, status.Error(codes.InvalidArgument, "spec is required")
	}
	encoded, err := protojson.Marshal(raw)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	var spec sandboxapi.SandboxTemplateSpec
	if err := decoder.Decode(&spec); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	if err := sandboxapi.ValidateTemplateSpec(&spec); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	return &spec, nil
}

func templateMessage(template recordstore.Template) (*environmentpb.EnvironmentTemplate, error) {
	encoded, err := json.Marshal(template.Spec)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode template %q: %v", template.Name, err)
	}
	var spec structpb.Struct
	if err := protojson.Unmarshal(encoded, &spec); err != nil {
		return nil, status.Errorf(codes.Internal, "encode template %q: %v", template.Name, err)
	}
	return &environmentpb.EnvironmentTemplate{Name: template.Name, Uid: template.UID.String(), Spec: &spec}, nil
}

func templateError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.Is(err, recordstore.ErrTemplateNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, recordstore.ErrTemplateExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, recordstore.ErrTemplateReplaced):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		slog.ErrorContext(ctx, "environment template store failed", "error", err)
		return status.Error(codes.Unavailable, "environment templates are unavailable")
	}
}
