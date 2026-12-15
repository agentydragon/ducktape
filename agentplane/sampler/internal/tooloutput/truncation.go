package tooloutput

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
)

// LossyUTF8 replaces each invalid byte with U+FFFD, as Rust String::from_utf8_lossy does for
// single-byte faults (Rust folds a truncated multi-byte prefix into one replacement).
func LossyUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		out.WriteRune(r)
		data = data[size:]
	}
	return out.String()
}

// TruncateExecOutput applies a model-requested token budget to collected process output.
// Codex rust-v0.162.1 core/src/tools/context.rs ExecCommandToolOutput::truncated_output_with_policy
// and utils/output-truncation/src/lib.rs formatted_truncate_text.
func TruncateExecOutput(output []byte, omittedBytes int, originalTokenCount int, maxTokens int) string {
	text := LossyUTF8(output)
	budget := maxTokens * approxBytesPerToken
	if omittedBytes == 0 {
		if len(text) <= budget {
			return text
		}
		return fmt.Sprintf("Warning: truncated output (original token count: %d)\nTotal output lines: %d\n\n%s",
			ApproxTokenCountBytes(len(text)), countLines(text), TruncateTextWithTokenBudget(text, maxTokens))
	}
	marker := outputbuffer.OmissionMarker(omittedBytes)
	if len(text) <= budget {
		if strings.Contains(text, marker) {
			return text
		}
		return marker + "\n" + text
	}
	truncated := TruncateTextWithTokenBudget(text, maxTokens)
	notice := ""
	if !strings.Contains(truncated, marker) {
		notice = marker + "\n"
	}
	return fmt.Sprintf("Warning: truncated output (original token count: %d)\n%s\n%s", originalTokenCount, notice, truncated)
}

// ApproxTokenCountBytes estimates tokens from a byte count using Codex's four-byte heuristic
// (rust-v0.162.1 utils/string/src/truncate.rs approx_tokens_from_byte_count; approx_token_count is
// this over len(text)).
func ApproxTokenCountBytes(byteCount int) int {
	return (byteCount + approxBytesPerToken - 1) / approxBytesPerToken
}

// BufferedEvidence records retained process bytes. Its zero value omits an unobserved buffer.
type BufferedEvidence struct {
	BufferedOutput       *string `json:"buffered_output,omitempty"`
	BufferedOutputBase64 *[]byte `json:"buffered_output_base64,omitempty"`
	BufferedBytes        *int    `json:"buffered_bytes,omitempty"`
	OmittedBytes         *int    `json:"omitted_bytes,omitempty"`
}

func CaptureBuffer(output *outputbuffer.Buffer) BufferedEvidence {
	if output == nil {
		return BufferedEvidence{}
	}
	buffered := output.RetainedBytes()
	if buffered == nil {
		buffered = []byte{} // JSON encodes observed empty bytes as "", not null.
	}
	return BufferedEvidence{
		BufferedOutput: new(LossyUTF8(buffered)), BufferedOutputBase64: &buffered,
		BufferedBytes: new(len(buffered)), OmittedBytes: new(output.OmittedBytes()),
	}
}
