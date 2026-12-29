package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maxTemplateKeyLength = 200

// templateWriter is the store an admitted template writer writes, and the writer's SPIFFE ID.
func (s *Service) templateWriter(ctx context.Context, name string, optional bool) (*recordstore.Store, string, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, "", err
	}
	caller, direct := admission.(auth.ServiceAdmission)
	if !direct || !s.templateWriters.Has(caller.Caller.SPIFFEID) {
		return nil, "", status.Error(codes.PermissionDenied, "caller cannot manage environment templates")
	}
	if (!optional || name != "") && len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, "", status.Error(codes.InvalidArgument, "template name must be a DNS subdomain")
	}
	return s.records, caller.Caller.SPIFFEID, nil
}

func (s *Service) GetEnvironmentTemplate(ctx context.Context, request *environmentpb.GetEnvironmentTemplateRequest) (*environmentpb.GetEnvironmentTemplateResponse, error) {
	records, caller, err := s.templateWriter(ctx, request.GetName(), false)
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
	records, caller, err := s.templateWriter(ctx, request.GetName(), false)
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
	records, _, err := s.templateWriter(ctx, request.GetName(), true)
	if err != nil {
		return nil, err
	}
	name, uid, err := templateTarget(ctx, records, request.GetName(), request.GetUid())
	if err != nil {
		return nil, err
	}
	spec, err := templateSpec(request.GetSpec())
	if err != nil {
		return nil, err
	}
	template, err := records.UpdateTemplate(ctx, name, uid, spec)
	if err != nil {
		return nil, templateError(ctx, err)
	}
	message, err := templateMessage(template)
	return &environmentpb.UpdateEnvironmentTemplateResponse{Template: message}, err
}

func (s *Service) DeleteEnvironmentTemplate(ctx context.Context, request *environmentpb.DeleteEnvironmentTemplateRequest) (*environmentpb.DeleteEnvironmentTemplateResponse, error) {
	records, _, err := s.templateWriter(ctx, request.GetName(), true)
	if err != nil {
		return nil, err
	}
	name, uid, err := templateTarget(ctx, records, request.GetName(), request.GetUid())
	if err != nil {
		return nil, err
	}
	if err := records.DeleteTemplate(ctx, name, uid); err != nil {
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

// templateSpec decodes a requested spec strictly and checks it can start an Environment.
func templateSpec(raw *structpb.Struct) (*templatespec.EnvironmentTemplateSpec, error) {
	if raw == nil {
		return nil, status.Error(codes.InvalidArgument, "spec is required")
	}
	encoded, err := protojson.Marshal(raw)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	var spec templatespec.EnvironmentTemplateSpec
	if err := decoder.Decode(&spec); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	if err := templatespec.ValidateTemplateSpec(&spec); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "spec: %v", err)
	}
	return &spec, nil
}

func templateMessage(template recordstore.Template) (*environmentpb.EnvironmentTemplate, error) {
	spec, err := resourceproto.Encode(template.Spec, &structpb.Struct{})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode template %q: %v", template.Name, err)
	}
	return &environmentpb.EnvironmentTemplate{Name: template.Name, Uid: template.UID.String(), Spec: spec}, nil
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

func templateTarget(ctx context.Context, records *recordstore.Store, name, raw string) (string, uuid.UUID, error) {
	uid, err := templateUID(raw)
	if err != nil || name != "" {
		return name, uid, err
	}
	t, err := records.TemplateByUID(ctx, uid.String())
	if err != nil {
		return "", uid, templateError(ctx, err)
	}
	return t.Name, uid, nil
}
