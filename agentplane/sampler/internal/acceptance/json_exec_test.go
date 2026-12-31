package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

func TestJSONExecRunsShellResumesAndRecovers(t *testing.T) {
	for _, dialect := range []samplerconfig.ResponsesDialect{
		samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD,
	} {
		t.Run(dialect.String(), func(t *testing.T) {
			h := newHarness(t, func(config *samplerconfig.Settings) {
				model := config.Models["test-model"]
				model.Responses.ApiDialect = dialect.Enum()
				model.ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
			})
			cwd := t.TempDir()
			writePNG(t, filepath.Join(cwd, "small.png"), 1, 1)
			t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
			sessionID := h.createSession(t, cwd)
			h.submitInput(t, sessionID, "json", "Run a shell command.")
			exchange := h.provider.next(t)
			if tools := exchange.tools(t); len(tools) != 1 || tools[0].Type != "function" || tools[0].Name != "exec" {
				t.Fatalf("offered tools = %+v, want the exec function alone", tools)
			}
			// The cell yields while its command waits for release.
			exchange.respond(functionCall(t, "json-exec", "exec", map[string]any{"yield_time_ms": 100, "max_output_tokens": 1000, "code": `text("before shell");
notify("shell notification");
const result = await tools.exec_command({cmd: "while [ ! -f release ]; do sleep 0.01; done; printf json-shell-output", yield_time_ms: 30000});
text("quoted argument: \"value\"");
text(result.output);`}))

			exchange = h.provider.next(t)
			running := strings.Join(exchange.toolOutput(t, "json-exec").parts, "\n")
			cellID := regexp.MustCompile(`Script running with cell ID ([A-Za-z0-9_:-]+)`).FindStringSubmatch(running)
			if cellID == nil {
				t.Fatalf("exec output %q names no running cell", running)
			}
			// notify() reaches the model once, as an asynchronous developer message.
			notifications := exchange.positions(func(item inputItem) bool {
				return item.Type == responses.ItemMessage && item.Role == string(responses.RoleDeveloper) && strings.Contains(string(item.Content), "shell notification")
			})
			if len(notifications) != 1 {
				t.Fatalf("shell notification messages at %v, want one", notifications)
			}
			release(t, cwd)
			exchange.respond(functionCall(t, "json-resume", "exec", map[string]any{"cell_id": cellID[1], "yield_time_ms": 30000, "max_output_tokens": 1000}))

			exchange = h.provider.next(t)
			resumed := strings.Join(exchange.toolOutput(t, "json-resume").parts, "\n")
			for _, want := range []string{"Script completed", `quoted argument: "value"`, "json-shell-output"} {
				if !strings.Contains(resumed, want) {
					t.Fatalf("resumed output %q lacks %q", resumed, want)
				}
			}
			exchange.respond(functionCall(t, "json-error", "exec", map[string]any{"code": `throw new Error("recoverable script error");`}))

			exchange = h.provider.next(t)
			if failed := strings.Join(exchange.toolOutput(t, "json-error").parts, "\n"); !strings.Contains(failed, "Script failed") || !strings.Contains(failed, "recoverable script error") {
				t.Fatalf("failed cell output = %q, want the script's error", failed)
			}
			exchange.respond(functionCall(t, "json-image", "exec", map[string]any{"code": `const viewed = await tools.view_image({path: "small.png"}); image(viewed);`}))

			exchange = h.provider.next(t)
			if images := exchange.toolOutput(t, "json-image").images; len(images) != 1 {
				t.Fatalf("image cell output has %d images, want one", len(images))
			}
			exchange.respond(message(t, "Recovered after the script error and saw the image."))
			h.assertTurnCompleted(t, sessionID, "json")
		})
	}
}
