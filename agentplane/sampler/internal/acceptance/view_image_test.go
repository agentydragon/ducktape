package acceptance

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
)

// writePNG writes a solid red PNG and returns its bytes.
func writePNG(t *testing.T, path string, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		for y := range height {
			picture.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestViewImageReadsExecutorFileAndPreparesCellImage(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	file := writePNG(t, filepath.Join(cwd, "oversized.png"), 3000, 1000)
	if err := os.WriteFile(filepath.Join(cwd, "notes.txt"), []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionID := h.createSession(t, cwd)
	h.submitInput(t, sessionID, "view-image", "Look at the image.")
	h.provider.next(t).respond(customToolCall("view-image", "exec", `const viewed = await tools.view_image({environment_uid: "test-environment-uid", path: "oversized.png"});
text(viewed.detail);
image(viewed);
for (const path of ["missing.png", "notes.txt"]) {
  try {
    await tools.view_image({environment_uid: "test-environment-uid", path});
  } catch {
    text(`+"`rejected ${path}`"+`);
  }
}`))
	exchange := h.provider.next(t)
	output := exchange.toolOutput(t, "view-image")
	// The first part is the cell's status header.
	if texts := output.parts[1:]; !slices.Equal(texts, []string{"high", "rejected missing.png", "rejected notes.txt"}) {
		t.Fatalf("cell texts = %q", texts)
	}
	if len(output.images) != 1 {
		t.Fatalf("cell output has %d images, want one", len(output.images))
	}
	encoded, ok := strings.CutPrefix(output.images[0], "data:image/png;base64,")
	if !ok {
		t.Fatalf("image URL %.40q is not a base64 PNG", output.images[0])
	}
	shown, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	// 3000x1000 exceeds high detail's 2048-pixel bound; the aspect ratio is kept.
	if size, err := png.DecodeConfig(bytes.NewReader(shown)); err != nil || size.Width != 2048 || size.Height != 683 {
		t.Fatalf("shown image %dx%d err=%v, want 2048x683", size.Width, size.Height, err)
	}
	exchange.respond(message(t, "Seen."))
	h.assertTurnCompleted(t, sessionID, "view-image")

	// Read evidence keeps digests, not the file's bytes.
	fileBase64 := []byte(base64.StdEncoding.EncodeToString(file))
	for _, intent := range storetest.Intents(t, h.store, h.conversationID(t, sessionID)) {
		for _, payload := range intent.Payloads {
			if bytes.Contains(payload, file) || bytes.Contains(payload, fileBase64) {
				t.Fatalf("%s intent records the image file", intent.Kind)
			}
		}
	}
}
