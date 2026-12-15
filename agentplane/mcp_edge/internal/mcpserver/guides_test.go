package mcpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/guides"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
)

func TestGuideToolReadsServiceWithoutActionBackend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.md" {
			_, _ = w.Write([]byte("# Guides"))
			return
		}
		if r.URL.Path != "/egress/credentials.md" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("# Credentials"))
	}))
	defer server.Close()
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(nil, noWatch), Options{MaxWaitSeconds: 30, DocsURL: server.URL, DocsTimeout: time.Second}).connect(t, callerToken)
	index := callTool(t, session, "get_guide", `{}`)
	var root guides.Guide
	if err := json.Unmarshal([]byte(text(t, index)), &root); err != nil || root.Path != "/index.md" || root.Markdown != "# Guides" {
		t.Fatalf("default guide = %#v, %v", root, err)
	}
	result := callTool(t, session, "get_guide", `{"path":"/egress/credentials.md"}`)
	if result.IsError {
		t.Fatal(text(t, result))
	}
	var got guides.Guide
	if err := json.Unmarshal([]byte(text(t, result)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/egress/credentials.md" || got.Markdown != "# Credentials" {
		t.Fatalf("guide = %#v", got)
	}
	jsonassert.SameMarshaledValue(t, "structured guide", result.StructuredContent, got)
	rpcs, callers := recorder.recorded()
	if operations, _ := withoutCatalogRPC(rpcs, callers); len(operations) != 0 {
		t.Errorf("guide called Action APIs: %v", operations)
	}
}

func TestGuideRejectsInvalidPaths(t *testing.T) {
	for _, name := range []string{"/../index.md", "//example.com/p.md", "session_delegation.md", "https://example.com/guide.md"} {
		result, err := (&tools{}).getGuide(t.Context(), getGuideInput{Path: name})
		var refusal toolError
		if result != nil || !errors.As(err, &refusal) {
			t.Errorf("get_guide(%q) = %v, %v", name, result, err)
		}
	}
}
