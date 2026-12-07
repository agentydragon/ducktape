package diagnostics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRefusalBodyAndHead(t *testing.T) {
	refusal := Refusal{Source: Egress, Reason: Unavailable, Stage: DestinationConnect, Cause: ConnectionRefused}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteRefusal(w, http.StatusBadGateway, refusal)
	}))
	defer server.Close()
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodConnect} {
		t.Run(method, func(t *testing.T) {
			req, err := http.NewRequest(method, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusBadGateway || resp.Header.Get(Header) != Encode(refusal) {
				t.Fatalf("response = %v", resp)
			}
			if method == http.MethodHead {
				if len(body) != 0 {
					t.Fatalf("HEAD body = %q", body)
				}
			} else if !strings.Contains(string(body), "unavailable; stage: destination-connect; cause: connection-refused") {
				t.Fatalf("body = %q", body)
			}
		})
	}
}
