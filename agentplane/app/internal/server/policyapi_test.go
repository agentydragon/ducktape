package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
)

type policyRouteUpstream struct{}

func (policyRouteUpstream) ConnectProcedures() []string {
	return []string{policypb.PolicyService_WatchPolicyBindings_FullMethodName}
}

func (policyRouteUpstream) ForwardHTTP(w http.ResponseWriter, _ *http.Request, _ context.Context, _ string, _ string) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func TestPolicyRoutesAreConnectOnlyAndCallerProtected(t *testing.T) {
	authentication, err := auth.New(auth.Config{})
	if err != nil {
		t.Fatal(err)
	}
	server := newHTTPServer(authentication)
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{PolicyHTTP: policyRouteUpstream{}})
	handler := server.Handler(authentication)

	for _, request := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/upstream/policy" + policypb.PolicyService_WatchPolicyBindings_FullMethodName, http.StatusUnauthorized},
		{http.MethodGet, "/upstream/policy/v1/policy-bindings:watch", http.StatusNotFound},
		{http.MethodPost, "/upstream/policy/v1/identities/demo/policy-bindings", http.StatusNotFound},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(request.method, request.path, nil))
		if recorder.Code != request.want {
			t.Errorf("%s %s status = %d, want %d; body: %s", request.method, request.path, recorder.Code, request.want, recorder.Body.String())
		}
	}
}
