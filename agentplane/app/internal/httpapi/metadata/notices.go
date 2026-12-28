package metadata

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	metadatastore "github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type NoticeStore interface {
	AcknowledgeNotice(context.Context, metadatastore.SessionScope, metadatastore.NoticeRevision) error
	FindNoticeAcknowledgements(context.Context, metadatastore.SessionScope, []metadatastore.NoticeRevision) ([]metadatastore.NoticeAcknowledgement, error)
	ListNoticeAcknowledgements(context.Context, metadatastore.SessionScope, *int64, int) ([]metadatastore.NoticeAcknowledgement, error)
	ListExecutionFailureAcknowledgements(context.Context, metadatastore.SessionScope, *int64, int) ([]metadatastore.NoticeAcknowledgement, error)
}

func noticeRevision(n *apppb.CommandNoticeRevision) (metadatastore.NoticeRevision, error) {
	id := n.GetCommandId()
	receipt, outcome := n.GetReceiptVersion(), n.GetOutcomeCursor()
	if id == "" || len(id) > 1024 || !utf8.ValidString(id) || strings.ContainsRune(id, 0) ||
		(n.ReceiptVersion == nil) == (n.OutcomeCursor == nil) || (receipt <= 0 && outcome <= 0) {
		return metadatastore.NoticeRevision{}, status.Error(codes.InvalidArgument, "A notice requires a command ID of 1 to 1024 bytes and exactly one positive receipt version or outcome cursor")
	}
	return metadatastore.NoticeRevision{CommandID: id, Version: receipt, OutcomeCursor: outcome}, nil
}

func (h *Handler) AcknowledgeCommandNotice(ctx context.Context, request *apppb.AcknowledgeCommandNoticeRequest) (*apppb.AcknowledgeCommandNoticeResponse, error) {
	n, err := noticeRevision(request.GetNotice())
	if err != nil {
		return nil, err
	}
	scope, err := h.sessionScope(ctx, request.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := h.store.AcknowledgeNotice(ctx, scope, n); err != nil {
		return nil, noticeStorageError(err)
	}
	return &apppb.AcknowledgeCommandNoticeResponse{}, nil
}

func (h *Handler) BatchGetCommandNoticeAcknowledgements(ctx context.Context, request *apppb.BatchGetCommandNoticeAcknowledgementsRequest) (*apppb.BatchGetCommandNoticeAcknowledgementsResponse, error) {
	if len(request.GetNotices()) == 0 || len(request.GetNotices()) > metadatastore.MaxNoticePage {
		return nil, status.Errorf(codes.InvalidArgument, "Expected 1 to %d notices", metadatastore.MaxNoticePage)
	}
	notices := make([]metadatastore.NoticeRevision, 0, len(request.GetNotices()))
	for _, n := range request.GetNotices() {
		notice, err := noticeRevision(n)
		if err != nil {
			return nil, err
		}
		notices = append(notices, notice)
	}
	scope, err := h.sessionScope(ctx, request.GetSessionId())
	if err != nil {
		return nil, err
	}
	rows, err := h.store.FindNoticeAcknowledgements(ctx, scope, notices)
	if err != nil {
		return nil, noticeStorageError(err)
	}
	return &apppb.BatchGetCommandNoticeAcknowledgementsResponse{Acknowledgements: noticeAcknowledgements(rows)}, nil
}

func (h *Handler) ListCommandNoticeAcknowledgements(ctx context.Context, request *apppb.ListCommandNoticeAcknowledgementsRequest) (*apppb.ListCommandNoticeAcknowledgementsResponse, error) {
	size := request.GetPageSize()
	if size > metadatastore.MaxNoticePage {
		return nil, status.Errorf(codes.InvalidArgument, "Page size exceeds %d", metadatastore.MaxNoticePage)
	}
	if size == 0 {
		size = 25
	}
	size = min(size, h.noticePageSize)
	scope, err := h.sessionScope(ctx, request.GetSessionId())
	if err != nil {
		return nil, err
	}
	var before *int64
	list := h.store.ListNoticeAcknowledgements
	prefix := ""
	if request.GetExecutionFailures() {
		list = h.store.ListExecutionFailureAcknowledgements
		prefix = "execution:"
	}
	if token := request.GetPageToken(); token != "" {
		var ok bool
		token, ok = strings.CutPrefix(token, prefix)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, "Invalid notice history page token")
		}
		// A positive int64 is at most 19 decimal digits.
		if len(token) > base64.RawURLEncoding.EncodedLen(19) {
			return nil, status.Error(codes.InvalidArgument, "Invalid notice history page token")
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		n, parseErr := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || parseErr != nil || n <= 0 {
			return nil, status.Error(codes.InvalidArgument, "Invalid notice history page token")
		}
		before = &n
	}
	rows, err := list(ctx, scope, before, int(size))
	if errors.Is(err, metadatastore.ErrNoticeCursor) {
		return nil, status.Error(codes.InvalidArgument, "Invalid notice history page token for this operator and Session")
	}
	if err != nil {
		return nil, noticeStorageError(err)
	}
	var next *string
	if len(rows) > int(size) {
		rows = rows[:size]
		token := prefix + base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(rows[len(rows)-1].ID, 10)))
		next = &token
	}
	return &apppb.ListCommandNoticeAcknowledgementsResponse{Acknowledgements: noticeAcknowledgements(rows), NextPageToken: next}, nil
}

func noticeAcknowledgements(rows []metadatastore.NoticeAcknowledgement) []*apppb.CommandNoticeAcknowledgement {
	var result []*apppb.CommandNoticeAcknowledgement
	for _, r := range rows {
		notice := &apppb.CommandNoticeRevision{CommandId: r.CommandID}
		if r.OutcomeCursor > 0 {
			notice.OutcomeCursor = &r.OutcomeCursor
		} else {
			notice.ReceiptVersion = &r.Version
		}
		result = append(result, &apppb.CommandNoticeAcknowledgement{
			Notice:         notice,
			AcknowledgedAt: timestamppb.New(r.AcknowledgedAt),
		})
	}
	return result
}

func noticeStorageError(err error) error {
	slog.Error("Command notice acknowledgement storage failed", "error", err)
	return status.Error(codes.Internal, "Command notice acknowledgement storage unavailable")
}
