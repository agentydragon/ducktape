package rpc

import (
	"io"
	"net/http"

	"buf.build/go/protovalidate"
	pb "github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CLEANUP(added 2027-01-02): remove when no running Environment has an
// AGENTPLANE_DOCS_URL CLI and the deployed MCP Edge uses DocsService.
func (s *Service) LegacyHTTP() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if req.URL.Path == "/healthz" {
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		request := &pb.GetGuideRequest{Path: req.URL.Path}
		if request.GetPath() == "" || protovalidate.Validate(request) != nil {
			http.NotFound(w, req)
			return
		}
		result, err := s.GetGuide(req.Context(), request)
		switch status.Code(err) {
		case codes.OK:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if req.Method != http.MethodHead {
				_, _ = io.WriteString(w, result.GetMarkdown())
			}
		case codes.NotFound:
			http.NotFound(w, req)
		default:
			http.Error(w, "could not read published guide", http.StatusInternalServerError)
		}
	})
}
