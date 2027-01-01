package rpc

import (
	"context"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

// SamplerAdmin exposes compaction and session recovery under a separate service grant.
type SamplerAdmin struct {
	sampleradminpb.UnimplementedSamplerAdminServiceServer
	Sampler
}

func (s *SamplerAdmin) Compact(ctx context.Context, r *sampleradminpb.CompactRequest) (*sampleradminpb.CompactResponse, error) {
	entry, err := s.command(ctx, sampleradminpb.SamplerAdminService_Compact_FullMethodName, r.GetSessionId(), &commandpb.Command{
		CommandId: r.GetCommandId(), Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}},
	})
	return &sampleradminpb.CompactResponse{Admission: entry}, err
}

func (s *SamplerAdmin) RecoverSession(ctx context.Context, r *sampleradminpb.RecoverSessionRequest) (*sampleradminpb.RecoverSessionResponse, error) {
	ctx, cancel, principal, err := s.admitted(ctx, sampleradminpb.SamplerAdminService_RecoverSession_FullMethodName)
	defer cancel()
	if err != nil {
		return nil, err
	}
	session, err := s.Store.RecoverSession(ctx, r.GetSessionId(), principal, r.GetExpectedCursor(), r.GetOperatorNote(), r.GetReplacementIncarnationUid())
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	description, err := sessionstore.Describe(session)
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	return &sampleradminpb.RecoverSessionResponse{Session: description}, nil
}

var _ sampleradminpb.SamplerAdminServiceServer = (*SamplerAdmin)(nil)
