package mcpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/guides"
)

func TestGuideToolReadsServiceWithoutActionBackend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/egress/credentials.md" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("# Credentials"))
	}))
	defer server.Close()
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(nil, noWatch), Options{MaxWaitSeconds: 30, DocsURL: server.URL, DocsTimeout: time.Second}).connect(t, callerToken)
	result := callTool(t, session, "get_guide", `{"name":"egress/credentials"}`)
	if result.IsError {
		t.Fatal(text(t, result))
	}
	var got guides.Guide
	if err := json.Unmarshal([]byte(text(t, result)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "egress/credentials" || got.Markdown != "# Credentials" {
		t.Fatalf("guide = %#v", got)
	}
	if !reflect.DeepEqual(decoded(t, result.StructuredContent), decoded(t, got)) {
		t.Error("structured result differs from text")
	}
	rpcs, callers := recorder.recorded()
	if operations, _ := withoutCatalogRPC(rpcs, callers); len(operations) != 0 {
		t.Errorf("guide called Action APIs: %v", operations)
	}
}

func TestGuideNamesCannotSelectFilesOrURLs(t *testing.T) {
	for _, name := range []string{"", "../llms.txt", "session_delegation.md", "https://example.com/guide.md"} {
		result, err := (&tools{}).getGuide(t.Context(), getGuideInput{Name: name})
		var refusal toolError
		if result != nil || !errors.As(err, &refusal) {
			t.Errorf("get_guide(%q) = %v, %v", name, result, err)
		}
	}
}
