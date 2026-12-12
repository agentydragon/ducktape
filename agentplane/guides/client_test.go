package guides

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadUsesServiceAndRejectsUnsafePaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/egress/credentials.md" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("# credentials"))
	}))
	defer server.Close()
	guide, err := Read(context.Background(), server.URL, "/egress/credentials.md")
	if err != nil || guide.Markdown != "# credentials" {
		t.Fatalf("guide = %#v, %v", guide, err)
	}
	for _, name := range []string{"/../index.md", "https://example.com/", "/egress/../x.md", "/a%2fb.md", "/healthz", "/a.md?x", "/a.md#x", "//host/x.md", "index.md", ""} {
		if _, err := Read(context.Background(), server.URL, name); !errors.Is(err, ErrUnknownGuide) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := Read(context.Background(), server.URL, "/missing.md"); !errors.Is(err, ErrUnknownGuide) {
		t.Fatalf("missing: %v", err)
	}
}
