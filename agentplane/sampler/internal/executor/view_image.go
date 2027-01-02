package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/google/uuid"
)

const (
	// Deviation: upstream reads whole files with fs/readFile. Its base64 reply exceeds the
	// Environment Runtime relay's 1 MiB message bound for files above ~750 KiB, so reads use fs/readBlock.
	viewImageBlockBytes = 512 * 1024
)

// Codex rust-v0.162.1 core/src/tools/handlers/view_image.rs VIEW_IMAGE_INVALID_MESSAGE
const viewImageInvalidMessage = "unable to process image: invalid or unsupported image data"

// Codex rust-v0.162.1 core/src/tools/handlers/view_image.rs ViewImageArgs. Upstream also accepts
// environment_id; the sampler has one environment, so like other unknown fields it is ignored.
type viewImageInput struct {
	Path   *string `json:"path"`
	Detail *string `json:"detail"`
}

// Codex rust-v0.162.1 core/src/tools/handlers/view_image.rs ViewImageOutput::code_mode_result.
// The image URL holds the file's bytes unchanged; observe prepares images the cell emits.
type ViewImageResult struct {
	ImageURL string `json:"image_url"`
	Detail   string `json:"detail"`
}

// Evidence records a digest instead of the data URL, which the conversation retains if the
// cell emits it.
func (r *ViewImageResult) Evidence() *intentrecord.ViewedImage {
	return &intentrecord.ViewedImage{ImageUrl: omittedDataURL(r.ImageURL), Detail: r.Detail}
}

func omittedDataURL(url string) string {
	digest := sha256.Sum256([]byte(url))
	return fmt.Sprintf("<image data URL omitted: %d bytes, sha256:%s>", len(url), hex.EncodeToString(digest[:]))
}

// Codex rust-v0.162.1 core/src/tools/handlers/view_image.rs ViewImageHandler::handle_call.
func (e *Executor) viewImage(ctx context.Context, arguments json.RawMessage) (*ViewImageResult, error) {
	var args viewImageInput
	if err := decodeFunctionArguments("view_image", arguments, &args); err != nil {
		return nil, err
	}
	if args.Path == nil {
		return nil, missingField("path")
	}
	if args.Detail != nil && *args.Detail != "high" && *args.Detail != "original" {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf(
			"view_image.detail only supports `high` or `original`; omit `detail` for default high resized behavior, got `%s`", *args.Detail,
		)}
	}
	path := *args.Path
	if !filepath.IsAbs(path) {
		cwd, err := e.commandDirectory(ctx)
		if err != nil {
			return nil, err
		}
		path = filepath.Join(cwd, path)
	}
	metadata, err := operationValue(e.transport.GetMetadata(ctx, &executorpb.GetFileMetadataRequest{Path: fileURI(path)}))
	if rejected := transport.FindFailure(err, transport.FailureRejected); rejected != nil {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("unable to locate image at `%s`: %s", path, rejected.RejectionMessage)}
	} else if err != nil {
		return nil, err
	}
	if !metadata.IsFile {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("image path `%s` is not a file", path)}
	}
	if metadata.Size > uint64(e.budgets.ViewImageBytes) {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("image at `%s` is %d bytes; view_image reads at most %d bytes", path, metadata.Size, e.budgets.ViewImageBytes)}
	}
	data, err := e.readFile(ctx, path)
	if rejected := transport.FindFailure(err, transport.FailureRejected); rejected != nil {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("unable to read image at `%s`: %s", path, rejected.RejectionMessage)}
	} else if err != nil {
		return nil, err
	}
	// Reject non-images before their bytes reach the cell; valid bytes pass through unchanged.
	// internal/promptimage registers upstream's decoder set.
	_, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, &toolcontract.Rejection{Message: viewImageInvalidMessage}
	}
	// Original detail needs model support the sampler cannot see; upstream then returns high.
	return &ViewImageResult{ImageURL: "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data), Detail: "high"}, nil
}

// readFile streams a file through fs/open and fs/readBlock, journaling block digests rather than
// contents.
func (e *Executor) readFile(ctx context.Context, path string) ([]byte, error) {
	// Codex rust-v0.162.1 exec-server/src/remote_file_stream.rs open: a simple UUID fits the
	// server's 32-byte handle limit.
	handle := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := operationValue(e.transport.OpenFile(ctx, &executorpb.OpenFileRequest{HandleId: handle, Path: fileURI(path)})); err != nil {
		return nil, err
	}
	data, err := e.readBlocks(ctx, handle)
	_, closeErr := operationValue(e.transport.CloseFile(ctx, &executorpb.CloseFileRequest{HandleId: handle}))
	if rejected := transport.FindFailure(closeErr, transport.FailureRejected); rejected != nil {
		// Upstream also ignores close failures; the rejection is journaled.
		slog.Warn("exec-server rejected fs/close", "handle", handle, "error", closeErr)
	} else if err == nil {
		err = closeErr
	}
	return data, err
}

func (e *Executor) readBlocks(ctx context.Context, handle string) ([]byte, error) {
	var data []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		block, err := operationValue(e.transport.ReadBlock(ctx, &executorpb.ReadFileRequest{HandleId: handle, Offset: uint64(len(data)), Length: viewImageBlockBytes}))
		if err != nil {
			return nil, err
		}
		if len(block.Data) > viewImageBlockBytes {
			return nil, fmt.Errorf("fs/readBlock returned %d bytes; requested at most %d", len(block.Data), viewImageBlockBytes)
		}
		if len(block.Data) > e.budgets.ViewImageBytes-len(data) {
			return nil, &toolcontract.Rejection{Message: fmt.Sprintf("image grew past %d bytes while being read", e.budgets.ViewImageBytes)}
		}
		data = append(data, block.Data...)
		if block.Eof {
			return data, nil
		}
		if len(block.Data) == 0 {
			return nil, errors.New("fs/readBlock returned an empty non-terminal block")
		}
	}
}
